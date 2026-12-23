import importlib.util
from pathlib import Path
import tempfile
import unittest

spec = importlib.util.spec_from_file_location("palette", Path(__file__).with_name("palette.py"))
palette = importlib.util.module_from_spec(spec)
spec.loader.exec_module(palette)


class PaletteTests(unittest.TestCase):
    def test_contrast_passes_every_palette_and_scheme(self):
        self.assertEqual(palette.check(), 0)

    def test_checked_in_outputs_are_up_to_date(self):
        self.assertEqual(palette.generate(palette.ROOT, check_only=True), 0)

    def test_generate_check_detects_missing_and_modified_outputs(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            self.assertEqual(palette.generate(root, check_only=True), 1)
            self.assertEqual(palette.generate(root, check_only=False), 0)
            self.assertEqual(palette.generate(root, check_only=True), 0)
            css = root / "web/src/palettes.generated.css"
            css.write_text(css.read_text(encoding="utf-8") + "/* drift */\n", encoding="utf-8")
            self.assertEqual(palette.generate(root, check_only=True), 1)
            self.assertEqual(palette.generate(root, check_only=False), 0)

            for rel in (
                "android/app/src/main/res/values/palettes_launch_generated.xml",
                "android/app/src/main/res/values-night/palettes_launch_generated.xml",
                "ios/RemoteAgent/Assets.xcassets/LaunchBackground.colorset/Contents.json",
            ):
                p = root / rel
                p.write_text(p.read_text(encoding="utf-8") + "\n", encoding="utf-8")
                self.assertEqual(palette.generate(root, check_only=True), 1, rel)
                self.assertEqual(palette.generate(root, check_only=False), 0, rel)
                self.assertEqual(palette.generate(root, check_only=True), 0, rel)

    def test_launch_background_resources_match_resolved_palette_bases(self):
        resolved = palette.resolved_data()
        light_xml = palette.render_android_launch_xml(False)
        dark_xml = palette.render_android_launch_xml(True)
        for pid in ("blue", "teal", "green", "gray", "wine"):
            self.assertIn(
                f'<color name="ra_launch_base_{pid}">{resolved[pid]["light"]["base"]}</color>',
                light_xml,
            )
            self.assertIn(
                f'<color name="ra_launch_base_{pid}">{resolved[pid]["dark"]["base"]}</color>',
                dark_xml,
            )
        self.assertIn('<color name="ra_launch_base_blue">#e0f0fe</color>', light_xml)
        self.assertIn('<color name="ra_launch_base_blue">#0a2758</color>', dark_xml)

        import json
        colorset = json.loads(palette.render_ios_launch_colorset())
        self.assertEqual(len(colorset["colors"]), 2)
        any_col, dark_col = colorset["colors"]
        self.assertNotIn("appearances", any_col)
        self.assertEqual(any_col["color"]["color-space"], "srgb")
        self.assertEqual(
            any_col["color"]["components"],
            {"alpha": "1.000", "blue": "0xFE", "green": "0xF0", "red": "0xE0"},
        )
        self.assertEqual(dark_col["appearances"], [{"appearance": "luminosity", "value": "dark"}])
        self.assertEqual(dark_col["color"]["color-space"], "srgb")
        self.assertEqual(
            dark_col["color"]["components"],
            {"alpha": "1.000", "blue": "0x58", "green": "0x27", "red": "0x0A"},
        )

    def test_all_spec_tokens_are_emitted_for_web_android_and_ios(self):
        css = palette.render_css()
        kt = palette.render_kotlin()
        swift = palette.render_swift()
        self.assertIn("--noise: url(\"data:image/png;base64,", css)
        for wall in ("wall-home", "wall-read", "wall-wide"):
            self.assertIn(f"--{wall}:", css)
        for wall in ("wallHome", "wallRead", "wallWide"):
            self.assertIn(f"val {wall}: WallSpec", kt)
            self.assertIn(f"let {wall}: WallSpec", swift)
        for key in palette.TOKEN_ORDER:
            self.assertIn(f"--{key.replace('_', '-')}:", css)
            camel = palette.camel_name(key)
            self.assertIn(f"val {camel}: Color", kt)
            self.assertIn(f"let {camel}: Color", swift)
        for pid in ("blue", "teal", "green", "gray", "wine"):
            self.assertIn(f':root[data-palette="{pid}"]', css)
            self.assertIn(f':root[data-palette="{pid}"][data-theme="dark"]', css)
            self.assertIn(f':root[data-palette="{pid}"]:not([data-theme="light"])', css)
            self.assertIn(f':root[data-palette="{pid}"] .on-dark', css)
        self.assertIn(".on-dark {\n  --r1: rgba(255, 255, 255, 0.5);", css)
        self.assertIn("--term-fg: #d3dbe6;", css)
        self.assertIn("--term-blue: #78aef2;", css)
        self.assertIn("--term-bright-black: #8792a8;", css)

        # Verify top-edge average chrome colors (393px top row) for deep blue and generated web TS/shell outputs.
        ts = palette.render_web_ts()
        shell = palette.render_web_shell()
        self.assertIn('light: { base: "#e0f0fe", topHome: "#a8ddfd", topRead: "#c2e3fb" }', ts)
        self.assertIn('dark: { base: "#0a2758", topHome: "#2787c1", topRead: "#0a5488" }', ts)
        self.assertIn('export const TERMINAL_PALETTE: TerminalPalette = {', ts)
        self.assertIn('blue: "#78aef2"', ts)
        self.assertIn("object TerminalPaletteGenerated", kt)
        self.assertIn("val terminal: TerminalPaletteGenerated = TerminalPaletteGenerated", kt)
        self.assertIn("enum TerminalPaletteGenerated", swift)
        self.assertIn("static let ansi16Hex: [UInt32]", swift)
        self.assertIn('content="#a8ddfd" media="(prefers-color-scheme: light)"', shell)
        self.assertIn('content="#2787c1" media="(prefers-color-scheme: dark)"', shell)
        self.assertIn('blue: [["#a8ddfd", "#2787c1"], ["#e0f0fe", "#0a2758"]]', shell)


if __name__ == "__main__":
    unittest.main()
