package markdown

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

type sharedCasesFile struct {
	Blocks []struct {
		Name string `json:"name"`
		MD   string `json:"md"`
		Want any    `json:"want"`
	} `json:"blocks"`
	Inline []struct {
		Name string `json:"name"`
		MD   string `json:"md"`
		Want any    `json:"want"`
	} `json:"inline"`
	NumericColumn []struct {
		Cells []string `json:"cells"`
		Want  bool     `json:"want"`
	} `json:"numericColumn"`
	BoldHeading []struct {
		MD   string `json:"md"`
		Want bool   `json:"want"`
	} `json:"boldHeading"`
	LooseList []struct {
		Items []string `json:"items"`
		Want  bool     `json:"want"`
	} `json:"looseList"`
}

func spansJSON(spans []Span) []any {
	out := make([]any, len(spans))
	for i, s := range spans {
		switch s.Kind {
		case SpanText:
			out[i] = map[string]any{"t": "text", "v": s.Text}
		case SpanMath:
			out[i] = map[string]any{"t": "math", "v": s.Text}
		case SpanCode:
			out[i] = map[string]any{"t": "code", "v": s.Text}
		case SpanBold:
			out[i] = map[string]any{"t": "b", "c": spansJSON(s.Children)}
		case SpanItalic:
			out[i] = map[string]any{"t": "i", "c": spansJSON(s.Children)}
		case SpanStrike:
			out[i] = map[string]any{"t": "s", "c": spansJSON(s.Children)}
		case SpanLink:
			out[i] = map[string]any{"t": "link", "v": s.Text, "href": s.Href}
		case SpanRef:
			out[i] = map[string]any{"t": "ref", "v": s.Text, "target": s.Target}
		}
	}
	return out
}

func blocksJSON(blocks []Block) []any {
	out := make([]any, len(blocks))
	for i, b := range blocks {
		switch b.Kind {
		case BlockParagraph:
			out[i] = map[string]any{"kind": "text", "text": b.Text}
		case BlockCode:
			out[i] = map[string]any{"kind": "code", "lang": b.Lang, "text": b.Text}
		case BlockHeading:
			out[i] = map[string]any{"kind": "heading", "level": float64(b.Level), "text": b.Text}
		case BlockRule:
			out[i] = map[string]any{"kind": "rule"}
		case BlockQuote:
			out[i] = map[string]any{"kind": "quote", "blocks": blocksJSON(b.Blocks)}
		case BlockList:
			items := make([]any, len(b.Items))
			for k, it := range b.Items {
				m := map[string]any{
					"text":     it.Text,
					"children": blocksJSON(it.Children),
				}
				switch it.Task {
				case TaskDone:
					m["task"] = "done"
				case TaskTodo:
					m["task"] = "todo"
				}
				items[k] = m
			}
			out[i] = map[string]any{
				"kind":    "list",
				"ordered": b.Ordered,
				"start":   float64(b.Start),
				"items":   items,
			}
		case BlockTable:
			head := make([]any, len(b.Head))
			for k, h := range b.Head {
				head[k] = h
			}
			align := make([]any, len(b.Align))
			for k, a := range b.Align {
				switch a {
				case AlignLeft:
					align[k] = "left"
				case AlignCenter:
					align[k] = "center"
				case AlignRight:
					align[k] = "right"
				default:
					align[k] = nil
				}
			}
			rows := make([]any, len(b.Rows))
			for rIdx, row := range b.Rows {
				cells := make([]any, len(row))
				for cIdx, cell := range row {
					cells[cIdx] = cell
				}
				rows[rIdx] = cells
			}
			out[i] = map[string]any{
				"kind":  "table",
				"head":  head,
				"align": align,
				"rows":  rows,
			}
		}
	}
	return out
}

func TestSharedMarkdownCases(t *testing.T) {
	path := filepath.Join("..", "..", "..", "testdata", "markdown", "cases.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read shared markdown cases: %v", err)
	}
	var suite sharedCasesFile
	if err := json.Unmarshal(raw, &suite); err != nil {
		t.Fatalf("unmarshal shared markdown cases: %v", err)
	}

	total := len(suite.Blocks) + len(suite.Inline) + len(suite.NumericColumn) + len(suite.BoldHeading) + len(suite.LooseList)
	if total < 292 {
		t.Fatalf("expected at least 292 shared markdown cases, got %d", total)
	}

	t.Run("blocks", func(t *testing.T) {
		for _, c := range suite.Blocks {
			got := blocksJSON(ParseBlocks(c.MD))
			if !reflect.DeepEqual(got, c.Want) {
				gotB, _ := json.Marshal(got)
				wantB, _ := json.Marshal(c.Want)
				t.Errorf("block case %q:\n  got:  %s\n  want: %s", c.Name, gotB, wantB)
			}
		}
	})

	t.Run("inline", func(t *testing.T) {
		for _, c := range suite.Inline {
			got := spansJSON(InlineSpans(c.MD))
			if !reflect.DeepEqual(got, c.Want) {
				gotB, _ := json.Marshal(got)
				wantB, _ := json.Marshal(c.Want)
				t.Errorf("inline case %q:\n  got:  %s\n  want: %s", c.Name, gotB, wantB)
			}
		}
	})

	t.Run("numericColumn", func(t *testing.T) {
		for _, c := range suite.NumericColumn {
			if got := NumericColumn(c.Cells); got != c.Want {
				t.Errorf("NumericColumn(%v) = %v, want %v", c.Cells, got, c.Want)
			}
		}
	})

	t.Run("looseList", func(t *testing.T) {
		for _, c := range suite.LooseList {
			if got := LooseList(c.Items); got != c.Want {
				t.Errorf("LooseList(%v) = %v, want %v", c.Items, got, c.Want)
			}
		}
	})

	t.Run("boldHeading", func(t *testing.T) {
		for _, c := range suite.BoldHeading {
			if got := BoldHeading(c.MD); got != c.Want {
				t.Errorf("BoldHeading(%q) = %v, want %v", c.MD, got, c.Want)
			}
		}
	})
}

func TestSafeHrefAndLinkInvariants(t *testing.T) {
	if got, ok := SafeHref(" https://example.com/a?b=1 "); !ok || got != "https://example.com/a?b=1" {
		t.Fatalf("SafeHref valid https = (%q, %v)", got, ok)
	}
	if got, ok := SafeHref("HTTP://C.D"); !ok || got != "HTTP://C.D" {
		t.Fatalf("SafeHref valid HTTP = (%q, %v)", got, ok)
	}
	for _, unsafe := range []string{
		"https://",
		"http://",
		"http://a b",
		"https://a.b/\x00",
		"https://a.b/\x01",
		"https://a.b/\x1f",
		"https://a.b/\x7f",
		"ftp://a.b",
		"javascript:alert(1)",
		"JAVASCRIPT:alert(1)",
		"data:text/html,<b>",
		"file:///etc/passwd",
		"/Users/me/foo/a.go:58",
		"",
		"https:/a.b",
		"x-https://a.b",
	} {
		if got, ok := SafeHref(unsafe); ok {
			t.Errorf("SafeHref(%q) = (%q, true), want rejected", unsafe, got)
		}
	}

	doc := Parse("**[a](javascript:x)** _<https://a.b>_ ~~[b](HTTP://C.D)~~ *[c](data:x)* <javascript://x> http://e.f [d]( https://g.h ) [file](/tmp/x)")
	var hrefs, refs []string
	var collect func(spans []*corev1.MarkdownSpan)
	collect = func(spans []*corev1.MarkdownSpan) {
		for _, s := range spans {
			switch k := s.Kind.(type) {
			case *corev1.MarkdownSpan_Link:
				if _, ok := SafeHref(k.Link.Href); !ok {
					t.Errorf("MarkdownLinkSpan holds unsafe href %q", k.Link.Href)
				}
				hrefs = append(hrefs, k.Link.Href)
			case *corev1.MarkdownSpan_Ref:
				refs = append(refs, k.Ref.Target)
			case *corev1.MarkdownSpan_Bold:
				collect(k.Bold.Spans)
			case *corev1.MarkdownSpan_Italic:
				collect(k.Italic.Spans)
			case *corev1.MarkdownSpan_Strike:
				collect(k.Strike.Spans)
			}
		}
	}
	for _, b := range doc.Blocks {
		if p := b.GetParagraph(); p != nil {
			for _, l := range p.Lines {
				collect(l.Spans)
			}
		}
	}
	wantHrefs := []string{"https://a.b", "HTTP://C.D", "http://e.f", "https://g.h"}
	if !reflect.DeepEqual(hrefs, wantHrefs) {
		t.Fatalf("hrefs = %v, want %v", hrefs, wantHrefs)
	}
	wantRefs := []string{"javascript:x", "data:x", "/tmp/x"}
	if !reflect.DeepEqual(refs, wantRefs) {
		t.Fatalf("refs = %v, want %v", refs, wantRefs)
	}

	ctrlDoc := Parse("<https://a.b/\x01> [ctrl](<https://a.b/\x7f>)")
	hrefs, refs = nil, nil
	for _, b := range ctrlDoc.Blocks {
		if p := b.GetParagraph(); p != nil {
			for _, l := range p.Lines {
				collect(l.Spans)
			}
		}
	}
	if len(hrefs) != 0 {
		t.Fatalf("expected ASCII control URLs to produce no clickable links, got %v", hrefs)
	}
	if !reflect.DeepEqual(refs, []string{"https://a.b/\x01", "https://a.b/\x7f"}) {
		t.Fatalf("ctrl refs = %q, want [https://a.b/\\x01 https://a.b/\\x7f]", refs)
	}
}

func TestProtoDocumentMathTablesAndNestingCap(t *testing.T) {
	// Standalone display formula becomes its own paragraph block; code/bold stay single-line.
	doc := Parse("a `b\nc` d\na **b\nc** d\nbefore `\n$$\nx_1 + y^2\n$$\nafter `")
	if len(doc.Blocks) != 3 {
		t.Fatalf("expected 3 paragraph blocks, got %d", len(doc.Blocks))
	}
	if got := len(doc.Blocks[0].GetParagraph().GetLines()); got != 5 {
		t.Fatalf("expected 5 lines in leading paragraph, got %d", got)
	}
	mathLines := doc.Blocks[1].GetParagraph().GetLines()
	if len(mathLines) != 1 || len(mathLines[0].Spans) != 1 {
		t.Fatalf("expected 1 math line in display formula paragraph, got %+v", mathLines)
	}
	mathSpan := mathLines[0].Spans[0].GetMath()
	if mathSpan == nil || mathSpan.DisplayText != "x₁ + y²" || mathSpan.Source != "\nx_1 + y^2\n" {
		t.Fatalf("unexpected math span: %+v", mathLines[0].Spans[0])
	}
	// Multiline inline \(...\) stays intact inside a single paragraph line.
	inlineMathDoc := Parse("before \\(\nx_1 + y^2\n\\) after")
	if len(inlineMathDoc.Blocks) != 1 || len(inlineMathDoc.Blocks[0].GetParagraph().GetLines()) != 1 {
		t.Fatalf("expected 1 line for multiline inline math, got %+v", inlineMathDoc.Blocks)
	}

	// Table cell splitting, <br>, nowrap, and numeric column detection.
	tblDoc := Parse("| 场景 | P99 | 备注 |\n| --- | --- | :---: |\n| 50 并发 | **42 ms** | `p` 一<br>`q` 二 |\n| 200 并发 | 5.2 s | — |")
	tbl := tblDoc.Blocks[0].GetTable()
	if tbl == nil {
		t.Fatal("expected table block")
	}
	if !reflect.DeepEqual(tbl.Numeric, []bool{false, true, false}) {
		t.Fatalf("tbl.Numeric = %v, want [false true false]", tbl.Numeric)
	}
	if !tbl.Rows[0].Cells[1].Nowrap {
		t.Fatal("expected **42 ms** cell to be nowrap")
	}
	if len(tbl.Rows[0].Cells[2].Lines) != 2 {
		t.Fatalf("expected <br> cell to split into 2 lines, got %d", len(tbl.Rows[0].Cells[2].Lines))
	}

	// Nesting cap at MaxDepth (32).
	var blockDepth func(blocks []*corev1.MarkdownBlock) int
	blockDepth = func(blocks []*corev1.MarkdownBlock) int {
		best := 0
		for _, b := range blocks {
			d := 0
			if q := b.GetQuote(); q != nil {
				d = blockDepth(q.Blocks)
			} else if l := b.GetList(); l != nil {
				for _, it := range l.Items {
					if cd := blockDepth(it.Children); cd > d {
						d = cd
					}
				}
			}
			if d > best {
				best = d
			}
		}
		return 1 + best
	}
	if got := blockDepth(Parse(strings.Repeat("> ", 5000) + "x").Blocks); got != 33 {
		t.Fatalf("quote depth = %d, want 33", got)
	}
	var nestedList []string
	for i := 0; i < 200; i++ {
		nestedList = append(nestedList, strings.Repeat(" ", i*2)+"- x")
	}
	if got := blockDepth(Parse(strings.Join(nestedList, "\n")).Blocks); got != 33 {
		t.Fatalf("list depth = %d, want 33", got)
	}

	// Bounded cache reuse and eviction.
	cache := NewCache()
	first := cache.Parse("**hello** `world`")
	if cache.Parse("**hello** `world`") != first {
		t.Fatal("expected cache hit to return identical pointer")
	}
	probe0 := cache.Parse("cache-probe-0")
	for i := 1; i <= maxCacheEntries+10; i++ {
		cache.Parse("cache-probe-" + strings.Repeat("x", i%5) + string(rune('A'+i%26)) + string(rune(i)))
	}
	if cache.Parse("cache-probe-0") == probe0 {
		t.Fatal("expected oldest entry to be evicted past capacity")
	}
}
