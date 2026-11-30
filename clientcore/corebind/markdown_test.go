package corebind

import (
	"testing"

	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	"google.golang.org/protobuf/proto"
)

func TestParseMarkdown(t *testing.T) {
	raw, err := ParseMarkdown("## Title\n\nSee [docs](https://example.com) and $x_1^2$.")
	if err != nil {
		t.Fatalf("ParseMarkdown: %v", err)
	}
	var doc corev1.MarkdownDocument
	if err := proto.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("Unmarshal MarkdownDocument: %v", err)
	}
	if len(doc.Blocks) != 2 {
		t.Fatalf("expected 2 blocks, got %d", len(doc.Blocks))
	}
	if h := doc.Blocks[0].GetHeading(); h == nil || h.Level != 2 {
		t.Fatalf("expected level-2 heading, got %+v", doc.Blocks[0])
	}
	p := doc.Blocks[1].GetParagraph()
	if p == nil || len(p.Lines) != 1 {
		t.Fatalf("expected 1-line paragraph, got %+v", doc.Blocks[1])
	}
}
