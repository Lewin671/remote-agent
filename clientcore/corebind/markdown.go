package corebind

import (
	"github.com/Lewin671/remote-agent/clientcore/domain/markdown"
	"google.golang.org/protobuf/proto"
)

// ParseMarkdown parses standalone Markdown text (e.g. a local .md shared file)
// into serialized remoteagent.core.v1.MarkdownDocument protobuf bytes.
func ParseMarkdown(md string) ([]byte, error) {
	return proto.Marshal(markdown.Parse(md))
}
