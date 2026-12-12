package tail

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSafeCutUTF8AndSurrogates(t *testing.T) {
	// 4-byte UTF-8 emoji cut at every possible byte boundary stays valid UTF-8
	// and never strips complete preceding multi-byte characters.
	s := []byte("中😀世界")
	for n := 0; n <= len(s)+2; n++ {
		cut := safeCut(s, n)
		if cut > len(s) || cut > n {
			t.Fatalf("safeCut(%q, %d) = %d out of bounds", s, n, cut)
		}
		if !utf8.Valid(s[:cut]) {
			t.Fatalf("safeCut(%q, %d) produced invalid UTF-8: %x", s, n, s[:cut])
		}
	}
	// Cutting at exact rune boundary keeps the complete 3-byte rune.
	if cut := safeCut([]byte("中x"), 3); cut != 3 {
		t.Fatalf("safeCut kept %d bytes, want 3 (complete UTF-8 rune)", cut)
	}
	// Truncated trailing UTF-8 bytes are not included.
	if cut := safeCut([]byte{'a', 0xF0, 0x9F}, 3); cut != 1 {
		t.Fatalf("safeCut incomplete UTF-8 = %d, want 1", cut)
	}
	// UTF-16 surrogate pair is kept intact or cut before the pair.
	sur := []byte(`a\uD83D\uDE00b`)
	if cut := safeCut(sur, 10); cut != 1 {
		t.Fatalf("safeCut mid-surrogate = %d, want 1", cut)
	}
	if cut := safeCut(sur, 13); cut != 13 {
		t.Fatalf("safeCut full surrogate = %d, want 13", cut)
	}
}

func TestLooksBase64RejectsPlainLogsAndAcceptsImages(t *testing.T) {
	// Plain logs with JSON \n escapes, hex strings, or "data: ..." text must NOT be tagged as blobs.
	plainCases := []string{
		strings.Repeat(`line1\nline2\n`, ElideAbove/12+1),
		strings.Repeat("0123456789abcdef", ElideAbove/16+1),
		"data: this is a plain text log line " + strings.Repeat("x", ElideAbove),
		strings.Repeat("a/b/c/d/", ElideAbove/8+1),
	}
	for i, tc := range plainCases {
		if looksBase64([]byte(tc)) {
			t.Errorf("case %d falsely classified plain text as base64 image", i)
		}
	}

	// Real image data URLs and raw base64 images MUST be recognized.
	pngPayload := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 32)...)
	jpegPayload := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, make([]byte, 32)...)
	webpPayload := append([]byte("RIFF\x00\x00\x00\x00WEBP"), make([]byte, 32)...)
	gifPayload := append([]byte("GIF89a"), make([]byte, 32)...)
	imageCases := []string{
		"data:image/png;base64," + strings.Repeat("QUJD", 200),
		`data:image\/jpeg;base64,` + strings.ReplaceAll(base64.StdEncoding.EncodeToString(jpegPayload), "/", `\/`),
		base64.StdEncoding.EncodeToString(pngPayload),
		base64.StdEncoding.EncodeToString(jpegPayload),
		base64.StdEncoding.EncodeToString(webpPayload),
		base64.StdEncoding.EncodeToString(gifPayload),
	}
	for i, tc := range imageCases {
		if !looksBase64([]byte(tc)) {
			t.Errorf("image case %d was not recognized as base64 image", i)
		}
	}
}

func TestCompactLineDoesNotTagPlainLogsAsBlob(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.jsonl")
	logBody := strings.Repeat("step1\\nstep2\\n", (MaxLine+1024)/14+1)
	line := `{"type":"tool","output":"` + logBody + `"}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	r := NewReader(path, 0)
	lines, _, err := r.Next()
	if err != nil || len(lines) != 1 || !lines[0].Compacted {
		t.Fatalf("lines=%+v err=%v", lines, err)
	}
	var out struct {
		Output string `json:"output"`
	}
	if err := json.Unmarshal(lines[0].Data, &out); err != nil {
		t.Fatal(err)
	}
	if IsBlob(out.Output) {
		t.Fatalf("plain log output was turned into blob marker: %q", out.Output)
	}
	if !strings.HasSuffix(out.Output, "…") {
		t.Fatalf("plain log output was not cleanly truncated: len=%d", len(out.Output))
	}
}
