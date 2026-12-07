package markdown

import (
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestHostileInputsGrowLinearly(t *testing.T) {
	type workCase struct {
		name  string
		input func(n int) string
		run   func(s string, w *workTracker)
	}

	inlineFn := func(s string, w *workTracker) {
		_ = parseSpans([]rune(s), w)
	}
	blockFn := func(s string, w *workTracker) {
		_ = parseDocWork(s, w)
	}

	cases := []workCase{
		{"single dollar openers", func(n int) string { return strings.Repeat("$x^2 ", n) }, inlineFn},
		{"single dollar failed conversions", func(n int) string { return strings.Repeat("$\\unknowncmd$ ", n) }, inlineFn},
		{"single dollar rejected closers", func(n int) string { return strings.Repeat("$x^2$5 ", n) }, inlineFn},
		{"single dollar long rejected gap", func(n int) string { return "$x^2$" + strings.Repeat("a", n) + "$\\unknowncmd$" }, inlineFn},
		{"single dollar formulas", func(n int) string { return strings.Repeat("$x^2 + y_1$ ", n) }, inlineFn},
		{"long bold", func(n int) string { return "**" + strings.Repeat("a", n) + "**" }, inlineFn},
		{"bold with many italics", func(n int) string { return "**" + strings.Repeat(" *a* ", n) + "**" }, inlineFn},
		{"unclosed bold with italics", func(n int) string { return strings.Repeat("**a *b* ", n) }, inlineFn},
		{"unclosed bold with odd stars", func(n int) string { return strings.Repeat("**a * ", n) }, inlineFn},
		{"unclosed math", func(n int) string { return strings.Repeat("\\(", n) }, inlineFn},
		{"escaped math", func(n int) string { return strings.Repeat("\\", n) + "$$x$$" }, inlineFn},
		{"repeated math", func(n int) string { return strings.Repeat("$$x_1$$ ", n) }, inlineFn},
		{"nested math", func(n int) string { return "$$" + strings.Repeat("{", n) + "x" + strings.Repeat("}", n) + "$$" }, inlineFn},
		{"unclosed brackets", func(n int) string { return strings.Repeat("[", n) }, inlineFn},
		{"unclosed targets", func(n int) string { return strings.Repeat("[x](", n) }, inlineFn},
		{"nested link destinations", func(n int) string {
			return "[x](https://example.com/" + strings.Repeat("(", n) + "x" + strings.Repeat(")", n) + ")"
		}, inlineFn},
		{"overlapping failed destinations", func(n int) string { return strings.Repeat("[x](", n) + "a" + strings.Repeat(")", n-1) }, inlineFn},
		{"unclosed angle destinations", func(n int) string { return strings.Repeat("[x](<", n) }, inlineFn},
		{"unclosed link titles", func(n int) string { return strings.Repeat(`[x](/a "`, n) }, inlineFn},
		{"escaped destination delimiters", func(n int) string { return "[x](https://example.com/" + strings.Repeat(`\(x\)`, n) + ")" }, inlineFn},
		{"NBSP nested destinations", func(n int) string { return "[x](" + strings.Repeat("[x](\u00a0", n) + "a" + strings.Repeat(")", n+1) }, inlineFn},
		{"control destination barriers", func(n int) string { return strings.Repeat("[x](/a\u000b\u000c)", n) }, inlineFn},
		{"unclosed autolinks", func(n int) string { return strings.Repeat("<https://", n) }, inlineFn},
		{"underscores", func(n int) string { return strings.Repeat("_a ", n) }, inlineFn},
		{"strikes", func(n int) string { return strings.Repeat("~~a ", n) }, inlineFn},
		{"unclosed strikes", func(n int) string { return "~~" + strings.Repeat("a", n) }, inlineFn},
		{"stars", func(n int) string { return strings.Repeat("*a ", n) }, inlineFn},
		{"opening URL parentheses", func(n int) string { return "https://a.b/" + strings.Repeat("(", n) }, inlineFn},
		{"closing URL parentheses", func(n int) string { return "https://a.b/" + strings.Repeat(")", n) }, inlineFn},
		{"URLs and punctuation", func(n int) string { return strings.Repeat("https://a.b ", n) + strings.Repeat(".", n*2) }, inlineFn},
		{"unclosed backticks", func(n int) string { return strings.Repeat("`", n) + "x" }, inlineFn},

		{"many formulas on one line", func(n int) string { return strings.Repeat("$$x$$ ", n) }, blockFn},
		{"many display formulas", func(n int) string { return strings.Repeat("$$x$$\n", n) }, blockFn},
		{"hashes", func(n int) string { return "# " + strings.Repeat("#", n) + "x" }, blockFn},
		{"spaced hashes", func(n int) string { return "# " + strings.Repeat("# ", n) + "x" }, blockFn},
		{"blank separator", func(n int) string { return "a|b\n" + strings.Repeat(" ", n) + "x" }, blockFn},
		{"pipe separator", func(n int) string { return "a|b\n" + strings.Repeat("| ", n) + "x" }, blockFn},
		{"list blanks", func(n int) string { return "- " + strings.Repeat(" ", n) + "x" }, blockFn},
		{"list lookahead", func(n int) string { return strings.Repeat("- x\n\n", n) }, blockFn},
		{"indented list", func(n int) string { return "- x\n\n" + strings.Repeat("  y\n", n) }, blockFn},
		{"task whitespace", func(n int) string { return "- [x] " + strings.Repeat(" ", n) + "task" }, blockFn},
		{"hostile heading", func(n int) string { return "# " + strings.Repeat(" ", n) + "x\u2028y" }, blockFn},
		{"hostile list", func(n int) string { return "- " + strings.Repeat(" ", n) + "x\u2029y" }, blockFn},
		{"wide table with short rows", func(n int) string {
			return strings.Repeat("| a", n) + "|\n" + strings.Repeat("| -", n) + "|\n" + strings.Repeat("|\n", n)
		}, blockFn},
		{"tall pipe table beyond budget", func(n int) string {
			return strings.Repeat("| a", 8) + "|\n" + strings.Repeat("| -", 8) + "|\n" + strings.Repeat("| 1 |\n", n*3)
		}, blockFn},

		{"quantity 1 1", func(n int) string { return strings.Repeat("1 1", n) }, func(s string, w *workTracker) { _ = numericColumnWork([]string{s}, w) }},
		{"quantity 1   x", func(n int) string { return strings.Repeat("1   x", n) }, func(s string, w *workTracker) { _ = numericColumnWork([]string{s}, w) }},
		{"quantity 1a ", func(n int) string { return strings.Repeat("1a ", n) }, func(s string, w *workTracker) { _ = numericColumnWork([]string{s}, w) }},
		{"table cells", func(n int) string { return strings.Repeat("| x `a|b` ", n) }, func(s string, w *workTracker) { _ = cellsOf([]rune(s), w) }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var prev int64
			for _, n := range []int{256, 1024, 4096} {
				text := tc.input(n)
				var w workTracker
				tc.run(text, &w)
				if w.steps <= 0 {
					t.Fatalf("expected non-zero work steps for n=%d", n)
				}
				limit := int64(80*len(text) + 1000)
				if w.steps >= limit {
					t.Fatalf("n=%d: steps=%d exceeded linear per-byte ceiling %d", n, w.steps, limit)
				}
				if prev > 0 && float64(w.steps) > float64(prev)*4.5 {
					t.Fatalf("n=%d: steps grew super-linearly (%d -> %d, > 4.5x for 4x input)", n, prev, w.steps)
				}
				prev = w.steps
			}
		})
	}
}

func TestLargeHostileEdgeCases(t *testing.T) {
	for _, sep := range []string{"\u2028", "\u2029"} {
		for _, prefix := range []string{"# ", "- "} {
			text := prefix + strings.Repeat(" ", 100_000) + "x" + sep + "y"
			got := ParseBlocks(text)
			if len(got) != 1 || got[0].Kind != BlockParagraph || got[0].Text != text {
				t.Fatalf("rejected separator for %q did not stay paragraph", prefix)
			}
		}
		h := ParseBlocks("# " + sep + "title")
		if len(h) != 1 || h[0].Kind != BlockHeading || h[0].Level != 1 || h[0].Text != "title" {
			t.Fatalf("heading leading separator failed: %+v", h)
		}
		l := ParseBlocks("- " + sep + "item")
		if len(l) != 1 || l[0].Kind != BlockList || len(l[0].Items) != 1 || l[0].Items[0].Text != "item" {
			t.Fatalf("list leading separator failed: %+v", l)
		}
	}

	const n = 50_000
	if got := InlineSpans(strings.Repeat("[x](", 25_000) + "a" + strings.Repeat(")", 24_999)); !reflect.DeepEqual(got, []Span{
		{Kind: SpanText, Text: "[x]("},
		{Kind: SpanRef, Text: "x", Target: strings.Repeat("[x](", 24_998) + "a" + strings.Repeat(")", 24_998)},
	}) {
		t.Fatal("overlapping failed destinations mismatch")
	}

	nested := "https://example.com/" + strings.Repeat("(", 25_000) + "x" + strings.Repeat(")", 25_000)
	if got := InlineSpans("[x](" + nested + ")"); !reflect.DeepEqual(got, []Span{
		{Kind: SpanLink, Text: "x", Href: nested},
	}) {
		t.Fatal("nested link destinations mismatch")
	}

	if got := InlineSpans("https://a.b/" + strings.Repeat(")", n)); !reflect.DeepEqual(got, []Span{
		{Kind: SpanLink, Text: "https://a.b/", Href: "https://a.b/"},
		{Kind: SpanText, Text: strings.Repeat(")", n)},
	}) {
		t.Fatal("bare URL trailing parens mismatch")
	}

	if got := ParseBlocks("999999999. a"); len(got) != 1 || got[0].Kind != BlockList || !got[0].Ordered || got[0].Start != 999_999_999 {
		t.Fatalf("9-digit ordered list failed: %+v", got)
	}
	if got := ParseBlocks("1234567890. a"); len(got) != 1 || got[0].Kind != BlockParagraph {
		t.Fatalf("10-digit ordered list should stay paragraph: %+v", got)
	}

	if got := TableCells("| a | `x|y` | c \\| d |"); !reflect.DeepEqual(got, []string{"a", "`x|y`", "c | d"}) {
		t.Fatalf("TableCells = %v", got)
	}
	if got := TableCells("| ``x`|y`` | z |"); !reflect.DeepEqual(got, []string{"``x`|y``", "z"}) {
		t.Fatalf("TableCells multi-tick = %v", got)
	}
	if got := TableCells("| unfinished ` | z |"); !reflect.DeepEqual(got, []string{"unfinished `", "z"}) {
		t.Fatalf("TableCells unfinished = %v", got)
	}
	if got := TableCells("| \\`not code | middle \\` | final |"); !reflect.DeepEqual(got, []string{"\\`not code", "middle \\`", "final"}) {
		t.Fatalf("TableCells escaped backtick = %v", got)
	}
}

func TestWideHeaderShortRowsMemoryAndDegradation(t *testing.T) {
	// 32 cols * 64 short rows (= 2048 <= 4096) stays a table and computes numeric columns in O(cols) space.
	inBudget := strings.Repeat("| h", 32) + "|\n" + strings.Repeat("| -", 32) + "|\n" + strings.Repeat("| 42 ms |\n", 64)
	inDoc := Parse(inBudget)
	if len(inDoc.Blocks) != 1 || inDoc.Blocks[0].GetTable() == nil {
		t.Fatalf("expected 32x64 table within budget, got %+v", inDoc.Blocks)
	}
	tbl := inDoc.Blocks[0].GetTable()
	if len(tbl.Numeric) != 32 || !tbl.Numeric[0] {
		t.Fatalf("expected col 0 numeric in 32x64 short-row table, got %v", tbl.Numeric)
	}
	for c := 1; c < 32; c++ {
		if tbl.Numeric[c] {
			t.Fatalf("expected missing col %d to be non-numeric", c)
		}
	}

	// Degenerate 2000 cols * 2000 short pipe rows (~16 KB) must degrade to a paragraph
	// with O(N) work and bounded allocations instead of allocating a multi-million-cell matrix.
	const cols = 2000
	const rows = 2000
	hostile := strings.Repeat("| a", cols) + "|\n" + strings.Repeat("| -", cols) + "|\n" + strings.Repeat("|\n", rows)

	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	var w workTracker
	doc := parseDocWork(hostile, &w)
	runtime.ReadMemStats(&after)

	if len(doc.Blocks) != 1 || doc.Blocks[0].GetParagraph() == nil || doc.Blocks[0].GetTable() != nil {
		t.Fatalf("expected oversized 2000x2000 table to degrade to paragraph, got %+v", doc.Blocks)
	}
	if gotLines := len(doc.Blocks[0].GetParagraph().GetLines()); gotLines != rows+2 {
		t.Fatalf("paragraph lines = %d, want %d", gotLines, rows+2)
	}
	if limit := int64(80*len(hostile) + 1000); w.steps >= limit {
		t.Fatalf("steps=%d exceeded linear ceiling %d", w.steps, limit)
	}
	allocBytes := after.TotalAlloc - before.TotalAlloc
	const maxAllowedAlloc = 32 << 20 // 32 MiB generous ceiling vs multi-GB O(cols*rows) blowup
	if allocBytes > maxAllowedAlloc {
		t.Fatalf("2000x2000 short-row table allocated %d bytes (> %d)", allocBytes, maxAllowedAlloc)
	}

	// Direct protoBlocks defense-in-depth on synthetic oversized BlockTable.
	syn := protoBlocks([]Block{{Kind: BlockTable, Head: make([]string, maxTableCols+1)}}, nil)
	if len(syn) != 1 || syn[0].GetParagraph() == nil {
		t.Fatalf("expected synthetic oversized BlockTable to degrade to paragraph, got %+v", syn)
	}
}
