#!/usr/bin/env python3
"""Verify that gen/remoteagent matches a clean `buf generate --template buf.gen.yaml` run.

Regenerates into a fresh temporary directory and compares every generated file
under gen/remoteagent/ (catching both stale leftover files and content drift)
without mutating the working tree.
"""
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[2]
PROTO_CFG = ROOT / "buf.gen.yaml"
REPO_GEN = ROOT / "gen" / "remoteagent"


def collect_files(base: Path) -> dict[str, bytes]:
    if not base.exists():
        return {}
    out: dict[str, bytes] = {}
    for p in sorted(base.rglob("*")):
        if p.is_file():
            out[p.relative_to(base).as_posix()] = p.read_bytes()
    return out


def main() -> int:
    for tool in ("buf", "protoc-gen-go", "protoc-gen-connect-go"):
        if not shutil.which(tool):
            print(f"check_proto_gen.py: `{tool}` is not installed", file=sys.stderr)
            return 1
    raw_cfg = PROTO_CFG.read_text(encoding="utf-8")
    if "out: gen" not in raw_cfg:
        print("check_proto_gen.py: unexpected buf.gen.yaml (missing `out: gen`)", file=sys.stderr)
        return 1

    with tempfile.TemporaryDirectory(prefix="ra-proto-gen-", dir="/tmp") as tmp:
        tmp_dir = Path(tmp)
        tmp_out = tmp_dir / "gen"
        tmp_out.mkdir()
        tmp_cfg = tmp_dir / "buf.gen.yaml"
        tmp_cfg.write_text(raw_cfg.replace("out: gen", f"out: {tmp_out}"), encoding="utf-8")

        res = subprocess.run(
            ["buf", "generate", "--template", str(tmp_cfg)],
            cwd=ROOT,
            capture_output=True,
            text=True,
        )
        if res.returncode != 0:
            print("check_proto_gen.py: buf generate failed:", file=sys.stderr)
            if res.stdout:
                print(res.stdout, file=sys.stderr)
            if res.stderr:
                print(res.stderr, file=sys.stderr)
            return res.returncode

        want = collect_files(tmp_out / "remoteagent")
        have = collect_files(REPO_GEN)

        extra = sorted(set(have) - set(want))
        missing = sorted(set(want) - set(have))
        changed = sorted(k for k in (set(have) & set(want)) if have[k] != want[k])

        if not extra and not missing and not changed:
            print(f"check_proto_gen.py: OK ({len(want)} generated files match clean buf.gen.yaml)")
            return 0

        print("check_proto_gen.py: gen/remoteagent is out of sync with buf.gen.yaml!", file=sys.stderr)
        for k in extra:
            print(f"  stale file (not generated): gen/remoteagent/{k}", file=sys.stderr)
        for k in missing:
            print(f"  missing file:               gen/remoteagent/{k}", file=sys.stderr)
        for k in changed:
            print(f"  drifted file:               gen/remoteagent/{k}", file=sys.stderr)
        print("Re-run: rm -rf gen/remoteagent && buf generate --template buf.gen.yaml", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
