#!/usr/bin/env python3
"""Refuses to publish files that name our own deployment or carry a key.

Usage: scripts/public_scan.py [--release TAG DIST] PATH...

Everything handed to the public repository goes through this first: the
release's files and that repository's own pages. Archives and the APK are
read member by member, and text is looked for in UTF-16 as well, which is
how an APK stores its resources. Files are also refused by name, and with
--release a packaged release must be exactly the files a release has.

This repository is public, so what names our own deployment is not listed
here: those terms come from RA_PUBLIC_DENY, one per line (an Actions secret
in CI), or when it is unset from ~/.config/remote-agent/public-deny. Without
them nothing is publishable, and a finding names such a term only by number.
"""
import concurrent.futures
import gzip
import io
import os
import re
import sys
import tarfile
import zipfile
from pathlib import Path

# A CI runner's paths, keys, and the official site of this project.
DENIED = [
    "remote-agent.top",
    "/home/runner/",
    "PRIVATE KEY-----",
    "RA_SETUP_TOKEN=[A-Za-z0-9_-]{8,}",
]


def private_terms():
    """Our hosts, addresses and machines, from outside the repository."""
    text = os.environ.get("RA_PUBLIC_DENY")
    if text is None:
        file = Path.home() / ".config/remote-agent/public-deny"
        text = file.read_text() if file.is_file() else ""
    return [t.strip() for t in text.splitlines() if t.strip() and not t.strip().startswith("#")]


PRIVATE = private_terms()
PATTERNS = [(term, re.compile(term.encode(), re.I)) for term in DENIED]
PATTERNS += [(term, re.compile(term.encode("utf-16-le"), re.I)) for term in DENIED if term.isascii() and not re.search(r"[\[{]", term)]
for i, term in enumerate(PRIVATE, 1):
    PATTERNS += [(f"private term {i}", re.compile(re.escape(term.encode(enc)), re.I)) for enc in ("utf-8", "utf-16-le")]
_PATTERNS_SNAPSHOT = tuple(PATTERNS)
# Fast ASCII-lowercase substring matchers equivalent to bytes re.I patterns:
# literal terms use C-level `in` on data.lower(); regex terms gate on their
# required lowercase literal prefix before running the regex.
_FAST_LITERALS = []
_FAST_REGEXES = []
for _term in DENIED:
    if re.search(r"[\[{]", _term):
        _prefix = re.split(r"[\[{]", _term, maxsplit=1)[0].encode().lower()
        _FAST_REGEXES.append((_term, _prefix, re.compile(_term.encode(), re.I)))
    else:
        _FAST_LITERALS.append((_term, _term.encode().lower()))
        if _term.isascii():
            _FAST_LITERALS.append((_term, _term.encode("utf-16-le").lower()))
for _i, _term in enumerate(PRIVATE, 1):
    for _enc in ("utf-8", "utf-16-le"):
        _FAST_LITERALS.append((f"private term {_i}", _term.encode(_enc).lower()))


# Files that have no place in a release, whatever they contain: settings and
# state of a deployment, keys, and what a build leaves beside its output.
UNWANTED = re.compile(
    r"(^|/)(\.env(\..*)?|account\.json|google-services\.json|signing\.properties|fcm-service-account\.json|\.DS_Store|\._[^/]*)$"
    r"|\.(db|db-wal|db-shm|sqlite|jks|keystore|pem|p12|key|log|map)$", re.I)


def members(path, data):
    """What is wrong with an archive's list of members, by name alone."""
    if data[:2] == b"\x1f\x8b":
        with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as t:
            entries = [(m.name, m.isfile() or m.isdir()) for m in t.getmembers()]
    elif data[:4] == b"PK\x03\x04":
        with zipfile.ZipFile(path) as z:
            entries = [(name, True) for name in z.namelist()]
    else:
        return
    for name, plain in entries:
        if name.startswith("/") or ".." in name.split("/"):
            yield name, "a path outside the archive"
        elif not plain:
            yield name, "a link or special file"
        elif UNWANTED.search(name):
            yield name, "a file that is never published"


LC_CODE_SIGNATURE = 0x1D


def code_signature(data, base=0):
    """(start, end) of a 64-bit Mach-O's code signature, or None.

    The Developer ID signature names its holder on purpose: that identity is
    published by signing, so the scan skips this one region and still reads
    the rest of the binary.
    """
    if data[base:base + 4] != b"\xcf\xfa\xed\xfe":
        return None
    ncmds = int.from_bytes(data[base + 16:base + 20], "little")
    at = base + 32
    for _ in range(ncmds):
        cmd = int.from_bytes(data[at:at + 4], "little")
        size = int.from_bytes(data[at + 4:at + 8], "little")
        if size < 8:
            return None
        if cmd == LC_CODE_SIGNATURE:
            off = int.from_bytes(data[at + 8:at + 12], "little")
            length = int.from_bytes(data[at + 12:at + 16], "little")
            return base + off, base + off + length
        at += size
    return None


def without_signatures(tar_stream):
    """A tar stream with each member's Mach-O code signature blanked."""
    out = bytearray(tar_stream)
    with tarfile.open(fileobj=io.BytesIO(tar_stream), mode="r:") as t:
        for m in t.getmembers():
            if m.isfile():
                region = code_signature(out, m.offset_data)
                if region and region[1] <= m.offset_data + m.size:
                    out[region[0]:region[1]] = bytes(region[1] - region[0])
    return bytes(out)


def blobs(path):
    """The file's bytes, and what is packed inside it."""
    data = path.read_bytes()
    region = code_signature(data)
    yield "", data if not region else data[:region[0]] + bytes(region[1] - region[0]) + data[region[1]:]
    if data[:2] == b"\x1f\x8b":
        # A tar's headers (owner names) are scanned along with its members.
        yield "(unpacked)", without_signatures(gzip.decompress(data))
    elif data[:4] == b"PK\x03\x04":
        with zipfile.ZipFile(path) as z:
            for info in z.infolist():
                yield info.filename, info.filename.encode() + b"\n" + z.read(info)


def _check_member_entry(name, plain):
    if name.startswith("/") or ".." in name.split("/"):
        return name, "a path outside the archive"
    if not plain:
        return name, "a link or special file"
    if UNWANTED.search(name):
        return name, "a file that is never published"
    return None


def _match_terms(data, use_fast):
    seen = set()
    hits = []
    if use_fast:
        low = data.lower()
        for term, needle in _FAST_LITERALS:
            if term not in seen and needle in low:
                seen.add(term)
                hits.append(term)
        for term, prefix, pattern in _FAST_REGEXES:
            if term not in seen and (not prefix or prefix in low) and pattern.search(data):
                seen.add(term)
                hits.append(term)
        return hits
    for term, pattern in PATTERNS:
        if term not in seen and pattern.search(data):
            seen.add(term)
            hits.append(term)
    return hits


def _scan_file(file, root, use_fast):
    file_str = str(file)
    found = []
    seen = set()

    def add(member, term):
        item = (file_str, member, term)
        if item not in seen:
            seen.add(item)
            found.append(item)

    # By name first: a file of a deployment is refused whatever it says.
    if UNWANTED.search(file.name if file == root else file.relative_to(root).as_posix()):
        add("", "a file that is never published")
    data = file.read_bytes()
    region = code_signature(data)
    top_data = data if not region else data[:region[0]] + bytes(region[1] - region[0]) + data[region[1]:]
    for term in _match_terms(top_data, use_fast):
        add("", term)
    if data[:2] == b"\x1f\x8b":
        # Single gzip decompression and single tar walk for both member validation
        # and Mach-O code-signature blanking.
        raw_tar = gzip.decompress(data)
        out = bytearray(raw_tar)
        with tarfile.open(fileobj=io.BytesIO(raw_tar), mode="r:") as t:
            for m in t.getmembers():
                issue = _check_member_entry(m.name, m.isfile() or m.isdir())
                if issue is not None:
                    add(issue[0], issue[1])
                if m.isfile():
                    sig = code_signature(out, m.offset_data)
                    if sig and sig[1] <= m.offset_data + m.size:
                        out[sig[0]:sig[1]] = bytes(sig[1] - sig[0])
        for term in _match_terms(bytes(out), use_fast):
            add("(unpacked)", term)
    elif data[:4] == b"PK\x03\x04":
        with zipfile.ZipFile(io.BytesIO(data)) as z:
            for info in z.infolist():
                issue = _check_member_entry(info.filename, True)
                if issue is not None:
                    add(issue[0], issue[1])
                payload = info.filename.encode() + b"\n" + z.read(info)
                for term in _match_terms(payload, use_fast):
                    add(info.filename, term)
    return found


def scan(paths):
    """(file, member, term) for everything found under paths."""
    # Without our own terms a scan would pass what it exists to stop.
    found = [] if PRIVATE else [("", "", "no private terms: set RA_PUBLIC_DENY or write ~/.config/remote-agent/public-deny")]
    use_fast = tuple(PATTERNS) == _PATTERNS_SNAPSHOT
    for root in map(Path, paths):
        entries = [root] if not root.is_dir() else sorted(p for p in root.rglob("*") if ".git" not in p.relative_to(root).parts[:1])
        files = []
        for entry in entries:
            # A link is published as the name of what it points at, or as its contents.
            if entry.is_symlink():
                found.append((str(entry), "", "a link"))
            elif entry.is_file():
                files.append(entry)
        if len(files) <= 1:
            for file in files:
                found.extend(_scan_file(file, root, use_fast))
        else:
            workers = min(os.cpu_count() or 4, len(files))
            with concurrent.futures.ThreadPoolExecutor(max_workers=workers) as pool:
                for file_hits in pool.map(lambda f: _scan_file(f, root, use_fast), files):
                    found.extend(file_hits)
    return found


TARGETS = ("darwin-arm64", "darwin-amd64", "linux-arm64", "linux-amd64")
# What a build adds to the files of web/public: the page, its headers, the
# not-found page, the notices, and scripts and styles named with the hash of
# their content.
WEB_BUILT = {"sw.js", "index.html", "_headers", "404.html", "licenses/THIRD_PARTY_NOTICES.txt"}
WEB_ASSET = re.compile(r"assets/[\w.-]+-[\w-]{8}\.(js|css|wasm)")


def web_files(public=None):
    """The files every web archive holds: web/public as it is here, and what a build adds."""
    public = Path(public) if public is not None else Path(__file__).resolve().parents[1] / "web" / "public"
    return WEB_BUILT | {p.relative_to(public).as_posix() for p in public.rglob("*") if p.is_file() and p.name != ".DS_Store"}


def release(tag, dist, web_public=None):
    """What is wrong with a packaged release as a whole: its files are exactly
    the ones a release has, and each archive holds exactly what belongs in it."""
    daemon = {"remote-agent", "remote-agent-service", "THIRD_PARTY_NOTICES.txt"}
    server = {"remote-agent-server", "Dockerfile", ".dockerignore", "compose.yaml", "stun.compose.yaml", "Caddyfile", "env.example", "THIRD_PARTY_NOTICES.txt"}
    archives = {f"remote-agent-{tag}-{t}": daemon for t in TARGETS}
    archives |= {f"remote-agent-server-{tag}-{t}": server for t in TARGETS if t.startswith("linux")}
    archives[f"remote-agent-web-{tag}"] = None
    expected = {name + ".tar.gz" for name in archives} | {f"remote-agent-{tag}.apk", "SHA256SUMS", "latest.properties"}
    present = {p.name for p in Path(dist).iterdir()}
    found = [(str(Path(dist) / name), "", "not a file of a release") for name in sorted(present - expected)]
    found += [(str(Path(dist) / name), "", "missing from the release") for name in sorted(expected - present)]
    for name, contents in archives.items():
        file = Path(dist) / (name + ".tar.gz")
        if not file.is_file():
            continue
        with tarfile.open(file, "r:gz") as t:
            inside = {m.name for m in t.getmembers() if not m.isdir()}
        if not all(m.startswith(name + "/") for m in inside):
            found.append((str(file), "", "files outside its one directory"))
            continue
        inside = {m[len(name) + 1:] for m in inside}
        if contents is None:
            fixed = web_files(web_public)
            assets = {m for m in inside if WEB_ASSET.fullmatch(m)}
            wrong = sorted((inside - assets) ^ fixed) + ([] if assets else ["assets/"])
        else:
            wrong = sorted(inside ^ contents)
        found += [(str(file), m, "not what this archive holds") for m in wrong]
    return found


def main():
    args = sys.argv[1:]
    found = []
    # --release TAG DIR: also check DIR as that release, complete and exact.
    if args[:1] == ["--release"] and len(args) >= 3:
        found = release(args[1], args[2])
        args = args[2:]
    if not args or args[0].startswith("-"):
        sys.exit(__doc__)
    missing = [p for p in args if not Path(p).exists()]
    if missing:
        sys.exit("Nothing to scan at: " + ", ".join(missing))
    found += scan(args)
    source = Path(__file__).resolve().parents[1] / "i18n"
    if source.is_dir():
        found += scan([source])
    for file, member, term in found:
        print(f"{file}{' › ' + member if member else ''}: {term}", file=sys.stderr)
    if found:
        sys.exit("Not publishable: remove what is listed above")


if __name__ == "__main__":
    main()
