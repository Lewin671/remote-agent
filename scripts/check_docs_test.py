"""Unit tests for scripts/check_docs.py."""
import importlib.util
import io
import tempfile
import unittest
from contextlib import redirect_stderr
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent / "check_docs.py"
_spec = importlib.util.spec_from_file_location("check_docs", SCRIPT)
check_docs = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(check_docs)


def write_tree(root: Path, files: dict[str, str]):
    for rel, content in files.items():
        path = root / rel
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content, encoding="utf-8")


class CheckDocsTest(unittest.TestCase):
    def test_valid_repo_passes(self):
        with tempfile.TemporaryDirectory(prefix="check-docs-") as tmp:
            root = Path(tmp)
            write_tree(
                root,
                {
                    "AGENTS.md": "# Repo\nSee [guide](docs/guide.md#usage-section).\n",
                    "docs/README.md": (
                        "# Docs\n"
                        "- [guide.md](guide.md)\n"
                        "- [acceptance-notes.md](acceptance-notes.md)\n"
                    ),
                    "docs/guide.md": (
                        "# Guide\n\n## Usage Section\n\n"
                        "See [external](https://example.com) and [archive](archive/acceptance-notes-old.md#old-entry).\n"
                        "Inline `[fake](missing.md)` is ignored.\n"
                        "```md\n[also-fake](nope.md)\n```\n"
                    ),
                    "docs/acceptance-notes.md": "# Acceptance\n\n## Current\n",
                    "docs/archive/acceptance-notes-old.md": (
                        "# Old\n\n## Old Entry\n\n" + ("x" * 200_000) + "\n"
                    ),
                },
            )
            self.assertEqual(check_docs.check_all(root), [])
            self.assertEqual(check_docs.main(["--root", str(root)]), 0)

    def test_unindexed_doc_fails(self):
        with tempfile.TemporaryDirectory(prefix="check-docs-") as tmp:
            root = Path(tmp)
            write_tree(
                root,
                {
                    "AGENTS.md": "# Repo\n",
                    "docs/README.md": "# Docs\n",
                    "docs/orphan.md": "# Orphan\n",
                },
            )
            errors = check_docs.check_index(root)
            self.assertEqual(errors, ["docs/README.md does not link to docs/orphan.md"])

    def test_broken_link_and_anchor_fail_while_code_ignored(self):
        with tempfile.TemporaryDirectory(prefix="check-docs-") as tmp:
            root = Path(tmp)
            write_tree(
                root,
                {
                    "AGENTS.md": (
                        "# Repo\n"
                        "Good: [a](docs/a.md#section-1)\n"
                        "Bad file: [b](docs/missing.md)\n"
                        "Bad anchor: [c](docs/a.md#no-such-heading)\n"
                        "Inline code: `[ignored](docs/nope.md)`\n"
                        "```\n[fenced](docs/nope2.md)\n```\n"
                    ),
                    "docs/README.md": "# Docs\n[a](a.md)\n",
                    "docs/a.md": "# A\n\n## Section 1\n",
                },
            )
            errors = check_docs.check_links(root)
            self.assertEqual(
                errors,
                [
                    "AGENTS.md:3: broken relative link: docs/missing.md",
                    "AGENTS.md:4: broken anchor link: docs/a.md#no-such-heading",
                ],
            )

    def test_acceptance_anchor_falls_back_to_archive(self):
        with tempfile.TemporaryDirectory(prefix="check-docs-") as tmp:
            root = Path(tmp)
            write_tree(
                root,
                {
                    "AGENTS.md": "# Repo\n",
                    "docs/README.md": "# Docs\n[acc](acceptance-notes.md)\n[notes](notes.md)\n",
                    "docs/acceptance-notes.md": "# Acc\n\n## Recent\n",
                    "docs/archive/acceptance-notes-through-2026-11.md": (
                        "# Archive\n\n<a id=\"legacy-id\"></a>\n## 历史记录\n"
                    ),
                    "docs/notes.md": (
                        "# Notes\n"
                        "[ok1](acceptance-notes.md#历史记录)\n"
                        "[ok2](acceptance-notes.md#legacy-id)\n"
                        "[bad](acceptance-notes.md#missing-anchor)\n"
                    ),
                },
            )
            errors = check_docs.check_links(root)
            self.assertEqual(
                errors,
                ["docs/notes.md:4: broken anchor link: acceptance-notes.md#missing-anchor"],
            )

    def test_byte_budgets_enforced_and_archive_exempt(self):
        with tempfile.TemporaryDirectory(prefix="check-docs-") as tmp:
            root = Path(tmp)
            write_tree(
                root,
                {
                    "AGENTS.md": "a" * (check_docs.AGENTS_BYTE_BUDGET + 1),
                    "docs/README.md": "# Docs\n[acc](acceptance-notes.md)\n[other](other.md)\n",
                    "docs/acceptance-notes.md": "b" * (check_docs.DOC_BYTE_BUDGETS["acceptance-notes.md"] + 1),
                    "docs/other.md": "c" * (check_docs.DEFAULT_DOC_BYTE_BUDGET + 1),
                    "docs/archive/huge.md": "z" * 600_000,
                },
            )
            errors = check_docs.check_budgets(root)
            self.assertEqual(len(errors), 3)
            self.assertTrue(any("AGENTS.md" in e for e in errors))
            self.assertTrue(any("docs/acceptance-notes.md" in e for e in errors))
            self.assertTrue(any("docs/other.md" in e for e in errors))
            stderr = io.StringIO()
            with redirect_stderr(stderr):
                self.assertEqual(check_docs.main(["--root", str(root)]), 1)
            self.assertIn("AGENTS.md", stderr.getvalue())


if __name__ == "__main__":
    unittest.main()
