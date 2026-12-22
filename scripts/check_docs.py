#!/usr/bin/env python3
"""Check documentation index coverage, relative links/anchors, and UTF-8 byte budgets."""
import argparse
import re
import sys
from pathlib import Path
from urllib.parse import unquote

ROOT = Path(__file__).resolve().parents[1]

AGENTS_BYTE_BUDGET = 25_000
DEFAULT_DOC_BYTE_BUDGET = 110_000
DOC_BYTE_BUDGETS = {
    "acceptance-notes.md": 65_000,
    "architecture.md": 145_000,
    "design-system.md": 80_000,
    "design-components.md": 140_000,
}

# Matches Markdown links [label](target) while skipping image links ![alt](...) when handled by caller,
# or checking both since local image targets should also resolve to existing files.
LINK_RE = re.compile(r"\[[^\]]*\]\(([^)\n]+)\)")
HEADING_RE = re.compile(r"^(#{1,6})\s+(.*)$")
HTML_ANCHOR_RE = re.compile(r'<a\s+[^>]*\b(?:id|name)=["\']([^"\']+)["\']')
INLINE_CODE_RE = re.compile(r"(`+)(?:(?!\1).)*\1")
EXTERNAL_PREFIXES = ("http://", "https://", "mailto:")


def strip_inline_code(line: str) -> str:
    return INLINE_CODE_RE.sub("", line)


def iter_non_fenced_lines(text: str):
    """Yield (1-based lineno, line) outside fenced code blocks."""
    fence_char = None
    fence_len = 0
    for lineno, line in enumerate(text.splitlines(), 1):
        stripped = line.lstrip()
        if fence_char is None:
            if stripped.startswith("```") or stripped.startswith("~~~"):
                ch = stripped[0]
                n = len(stripped) - len(stripped.lstrip(ch))
                if n >= 3:
                    fence_char = ch
                    fence_len = n
                    continue
            yield lineno, line
        else:
            if stripped.startswith(fence_char * fence_len) and stripped.strip(fence_char).strip() == "":
                fence_char = None
                fence_len = 0


def parse_link_target(raw: str) -> str:
    target = raw.strip()
    if target.startswith("<"):
        end = target.find(">")
        if end != -1:
            return target[1:end].strip()
    # Strip optional title: path "title" or path 'title'
    parts = target.split(None, 1)
    return parts[0] if parts else ""


def extract_links(text: str):
    """Yield (lineno, target) for all non-external Markdown links outside code."""
    for lineno, line in iter_non_fenced_lines(text):
        cleaned = strip_inline_code(line)
        for match in LINK_RE.finditer(cleaned):
            target = parse_link_target(match.group(1))
            if not target or target.startswith(EXTERNAL_PREFIXES):
                continue
            yield lineno, target


def slugify_heading(heading: str) -> str:
    """Compute GitHub-style Markdown heading anchor slug."""
    s = heading.strip().lower()
    s = re.sub(r"\[([^\]]+)\]\([^)]+\)", r"\1", s)
    s = s.replace("`", "")
    out = []
    for ch in s:
        if ch == " " or ch == "-":
            out.append("-")
        elif ch.isalnum() or ch == "_":
            out.append(ch)
    return "".join(out)


def extract_anchors(path: Path) -> set[str]:
    anchors: set[str] = set()
    counts: dict[str, int] = {}
    text = path.read_text(encoding="utf-8")
    for _, line in iter_non_fenced_lines(text):
        for aid in HTML_ANCHOR_RE.findall(line):
            anchors.add(aid)
        m = HEADING_RE.match(line)
        if m:
            slug = slugify_heading(m.group(2))
            if slug in counts:
                counts[slug] += 1
                anchors.add(f"{slug}-{counts[slug]}")
            else:
                counts[slug] = 0
                anchors.add(slug)
    return anchors


def top_level_docs(root: Path) -> list[Path]:
    docs_dir = root / "docs"
    if not docs_dir.is_dir():
        return []
    return sorted(p for p in docs_dir.iterdir() if p.is_file() and p.suffix == ".md")


def check_index(root: Path) -> list[str]:
    errors: list[str] = []
    readme = root / "docs" / "README.md"
    if not readme.is_file():
        return ["missing docs/README.md"]
    linked: set[Path] = set()
    for _, target in extract_links(readme.read_text(encoding="utf-8")):
        file_part, _, _ = target.partition("#")
        if not file_part:
            continue
        resolved = (readme.parent / unquote(file_part)).resolve()
        linked.add(resolved)
    for doc in top_level_docs(root):
        if doc.name == "README.md":
            continue
        if doc.resolve() not in linked:
            errors.append(f"docs/README.md does not link to docs/{doc.name}")
    return errors


def check_links(root: Path) -> list[str]:
    errors: list[str] = []
    root_resolved = root.resolve()
    files: list[Path] = []
    agents = root / "AGENTS.md"
    if agents.is_file():
        files.append(agents)
    files.extend(top_level_docs(root))

    anchor_cache: dict[Path, set[str]] = {}

    def get_anchors(path: Path) -> set[str]:
        rp = path.resolve()
        if rp not in anchor_cache:
            anchor_cache[rp] = extract_anchors(rp)
        return anchor_cache[rp]

    acceptance_path = (root / "docs" / "acceptance-notes.md").resolve()
    archive_dir = root / "docs" / "archive"
    acceptance_archives = (
        sorted(archive_dir.glob("acceptance-notes-*.md")) if archive_dir.is_dir() else []
    )

    for src in files:
        rel_src = src.relative_to(root).as_posix()
        text = src.read_text(encoding="utf-8")
        for lineno, target in extract_links(text):
            file_part, has_hash, raw_anchor = target.partition("#")
            if file_part:
                resolved = (src.parent / unquote(file_part)).resolve()
            else:
                resolved = src.resolve()
            try:
                resolved.relative_to(root_resolved)
            except ValueError:
                errors.append(f"{rel_src}:{lineno}: link escapes repository root: {target}")
                continue
            if not resolved.exists():
                errors.append(f"{rel_src}:{lineno}: broken relative link: {target}")
                continue
            if has_hash and raw_anchor and resolved.is_file() and resolved.suffix == ".md":
                anchor = unquote(raw_anchor)
                anchors = get_anchors(resolved)
                if anchor not in anchors:
                    # Historical acceptance records archived out of docs/acceptance-notes.md
                    # remain valid fallback targets for acceptance-notes.md#anchor links.
                    if resolved == acceptance_path and any(
                        anchor in get_anchors(arc) for arc in acceptance_archives
                    ):
                        continue
                    errors.append(f"{rel_src}:{lineno}: broken anchor link: {target}")
    return errors


def check_budgets(root: Path) -> list[str]:
    errors: list[str] = []
    agents = root / "AGENTS.md"
    if agents.is_file():
        size = agents.stat().st_size
        if size > AGENTS_BYTE_BUDGET:
            errors.append(
                f"AGENTS.md exceeds UTF-8 byte budget: {size} > {AGENTS_BYTE_BUDGET}"
            )
    for doc in top_level_docs(root):
        limit = DOC_BYTE_BUDGETS.get(doc.name, DEFAULT_DOC_BYTE_BUDGET)
        size = doc.stat().st_size
        if size > limit:
            errors.append(
                f"docs/{doc.name} exceeds UTF-8 byte budget: {size} > {limit}"
            )
    return errors


def check_all(root: Path = ROOT) -> list[str]:
    errors: list[str] = []
    errors.extend(check_index(root))
    errors.extend(check_links(root))
    errors.extend(check_budgets(root))
    return errors


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, default=ROOT, help="Repository root directory")
    args = parser.parse_args(argv)
    errors = check_all(args.root)
    if errors:
        for err in errors:
            print(f"error: {err}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
