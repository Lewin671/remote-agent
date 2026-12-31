package security

import "testing"

// A percent escape can spell bytes that are not UTF-8. Text taken from such a
// link reaches views and requests, which protobuf then refuses to encode.
func TestParsePairLinkRejectsInvalidUTF8(t *testing.T) {
	for link, want := range map[string]bool{
		"https://example.com/#/pair?code=12345678&s=https%3A%2F%2Frelay.example.com":     true,
		"https://example.com/#/pair?code=12345678&s=https%3A%2F%2F%E4%BE%8B.example.com": true,
		"https://example.com/#/pair?code=12345678&s=https%3A%2F%2F%ff.example.com":       false,
	} {
		if _, server, _, ok := ParsePairLink(link); ok != want {
			t.Errorf("ParsePairLink(%q) = %q, %v; want ok=%v", link, server, ok, want)
		}
	}
}
