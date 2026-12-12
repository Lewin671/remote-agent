// Package tail reads complete lines appended to a file.
//
// Memory stays bounded however long a line is. The CLIs write a whole
// message per line, pasted images included as base64: one message with
// several original photos can be tens of megabytes. A line longer than
// MaxLine is not skipped (that would lose the message) but compacted: its
// JSON is copied with every long string replaced, either by a Blob marker
// that ReadBlob resolves from the file later (base64 data, which the image
// pipeline decodes on its own terms), or by its beginning (text).
package tail

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MaxLine is the longest line returned as it is. Longer lines are
// compacted.
const MaxLine = 8 << 20

// MaxBatch is how many bytes of lines one call to Next returns before it
// stops at the end of a line: a file that grew by gigabytes while nobody
// read it is not held in memory at once.
const MaxBatch = 8 << 20

// Compaction limits: strings longer than ElideAbove are replaced; text
// keeps its first KeepText bytes. A compacted line longer than MaxLine is
// skipped after all.
const (
	ElideAbove = 256 << 10
	KeepText   = 64 << 10
)

// BlobPrefix starts the marker that stands for an elided base64 string:
// BlobPrefix + "<start>:<end>", the file offsets of the string's JSON
// contents (between the quotes).
const BlobPrefix = "\x1bra-blob:"

// Line is one complete line and the file offset just past its newline.
type Line struct {
	Data  []byte
	Start int64
	End   int64
	// Err reports a complete line that could not be compacted. Consumers
	// decide how to diagnose it before advancing their durable checkpoint.
	Err error
	// Compacted: long strings of the line were replaced (see the package
	// comment).
	Compacted bool
}

// Reader returns lines appended to a file since the last call. A trailing
// line without a newline is read again once it is completed.
type Reader struct {
	Path string
	off  int64       // offset of the first byte not yet returned as a line
	info os.FileInfo // identity last observed by this reader
}

// NewReader starts reading path at offset off.
func NewReader(path string, off int64) *Reader {
	return &Reader{Path: path, off: off}
}

// Offset is where the next complete line starts.
func (r *Reader) Offset() int64 { return r.off }

// Next returns the complete lines appended since the last call, or the
// first MaxBatch bytes of them: no lines means there are none left. A
// missing file yields no lines and no error. If the file shrank below the
// current offset, or its identity changed since the previous call, reading
// restarts from the beginning; truncated reports that.
func (r *Reader) Next() (lines []Line, truncated bool, err error) {
	f, err := os.Open(r.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	size := st.Size()
	if size < r.off || r.info != nil && !os.SameFile(r.info, st) {
		r.off, truncated = 0, true
	}
	r.info = st
	if size == r.off {
		return nil, truncated, nil
	}
	if _, err := f.Seek(r.off, io.SeekStart); err != nil {
		return nil, truncated, err
	}
	br := bufio.NewReaderSize(io.LimitReader(f, size-r.off), 64<<10)
	pos := r.off // file offset just past what was read
	var buf []byte
	long := false // the current line passed MaxLine; buf is not kept
	batch := 0    // bytes of the lines so far
	for batch < MaxBatch {
		chunk, err := br.ReadSlice('\n')
		pos += int64(len(chunk))
		if !long {
			buf = append(buf, chunk...)
			if len(buf) > MaxLine+1 {
				long, buf = true, nil
			}
		}
		switch {
		case err == nil:
			// A complete line, ending at pos.
			if long {
				if line, lerr := compactLine(f, r.off, pos-1); lerr == nil {
					lines = append(lines, Line{Data: line, Start: r.off, End: pos, Compacted: true})
					batch += len(line)
				} else {
					lines = append(lines, Line{Start: r.off, End: pos, Err: lerr})
					batch += MaxLine
				}
			} else if data := bytes.TrimSuffix(buf, []byte("\n")); len(bytes.TrimSpace(data)) > 0 {
				lines = append(lines, Line{Data: data, Start: r.off, End: pos})
				batch += len(data)
			}
			r.off, buf, long = pos, nil, false
		case errors.Is(err, bufio.ErrBufferFull):
		case errors.Is(err, io.EOF):
			// An incomplete last line is read again once it is complete.
			return lines, truncated, nil
		default:
			return lines, truncated, err
		}
	}
	return lines, truncated, nil
}

// compactLine copies the JSON line in [start, end) of the already-open file f,
// replacing long strings without re-opening by path.
func compactLine(f *os.File, start, end int64) ([]byte, error) {
	if end < start {
		return nil, errors.New("invalid line range")
	}
	sr := io.NewSectionReader(f, start, end-start)
	c := &compactor{r: bufio.NewReaderSize(sr, 64<<10), pos: start}
	if err := c.run(); err != nil {
		return nil, err
	}
	return c.out, nil
}

// compactor streams JSON, copying everything but long strings.
type compactor struct {
	r   *bufio.Reader
	pos int64 // file offset of the next byte
	out []byte
}

func (c *compactor) readByte() (byte, error) {
	b, err := c.r.ReadByte()
	if err == nil {
		c.pos++
	}
	return b, err
}

// errTooLong stops compaction of a line that stays over MaxLine.
var errTooLong = errors.New("line stays too long after compaction")

func (c *compactor) run() error {
	for {
		if len(c.out) > MaxLine {
			return errTooLong
		}
		b, err := c.readByte()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if b != '"' {
			c.out = append(c.out, b)
			continue
		}
		if err := c.str(); err != nil {
			return err
		}
	}
}

// str copies or replaces one string; the opening quote was read.
func (c *compactor) str() error {
	contentStart := c.pos
	var s []byte // contents while short
	escaped := false
	for {
		b, err := c.readByte()
		if err != nil {
			return fmt.Errorf("unterminated string at %d", contentStart)
		}
		if escaped {
			escaped = false
		} else if b == '\\' {
			escaped = true
		} else if b == '"' {
			break
		}
		if len(s) <= ElideAbove {
			s = append(s, b) // enough to decide how to replace it
		}
	}
	contentEnd := c.pos - 1
	if contentEnd-contentStart <= ElideAbove {
		c.out = append(c.out, '"')
		c.out = append(c.out, s...)
		c.out = append(c.out, '"')
		return nil
	}
	if looksBase64(s) {
		marker, _ := json.Marshal(fmt.Sprintf("%s%d:%d", BlobPrefix, contentStart, contentEnd))
		c.out = append(c.out, marker...)
		return nil
	}
	keep := s[:safeCut(s, KeepText)]
	c.out = append(c.out, '"')
	c.out = append(c.out, keep...)
	c.out = append(c.out, "…"...)
	c.out = append(c.out, '"')
	return nil
}

// looksBase64 tells base64 image data (a data:image/...;base64, URL or raw
// base64 starting with a supported image header) from plain text or logs.
func looksBase64(s []byte) bool {
	head := s[:min(len(s), 4096)]
	if bytes.HasPrefix(head, []byte("data:")) {
		comma := bytes.IndexByte(head[:min(len(head), 128)], ',')
		if comma < 0 {
			return false
		}
		meta := bytes.ReplaceAll(head[:comma], []byte(`\/`), []byte(`/`))
		if !bytes.HasPrefix(meta, []byte("data:image/")) || !bytes.HasSuffix(meta, []byte(";base64")) {
			return false
		}
		return isJSONBase64(head[comma+1:])
	}
	if !isJSONBase64(head) {
		return false
	}
	return hasImageMagicBase64(head)
}

func isJSONBase64(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/' || c == '=' {
			continue
		}
		if c == '\\' && i+1 < len(b) && b[i+1] == '/' {
			i++
			continue
		}
		return false
	}
	return true
}

func hasImageMagicBase64(head []byte) bool {
	var clean [16]byte
	n := 0
	for i := 0; i < len(head) && n < len(clean); i++ {
		if head[i] == '\\' && i+1 < len(head) && head[i+1] == '/' {
			clean[n] = '/'
			n++
			i++
			continue
		}
		clean[n] = head[i]
		n++
	}
	n -= n % 4
	if n < 4 {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(string(clean[:n]))
	if err != nil {
		return false
	}
	return bytes.HasPrefix(raw, []byte("\x89PNG\r\n\x1a\n")) ||
		bytes.HasPrefix(raw, []byte{0xFF, 0xD8, 0xFF}) ||
		(len(raw) >= 12 && string(raw[:4]) == "RIFF" && string(raw[8:12]) == "WEBP") ||
		bytes.HasPrefix(raw, []byte("GIF87a")) ||
		bytes.HasPrefix(raw, []byte("GIF89a"))
}

// IsBlob reports whether s is a Blob marker.
func IsBlob(s string) bool { return strings.HasPrefix(s, BlobPrefix) }

// ReadBlob returns the string a Blob marker stands for, read from the file
// at path; strings longer than limit bytes are refused.
func ReadBlob(path, marker string, limit int64) (string, error) {
	rest, ok := strings.CutPrefix(marker, BlobPrefix)
	if !ok {
		return "", errors.New("not a blob marker")
	}
	a, b, ok := strings.Cut(rest, ":")
	start, err1 := strconv.ParseInt(a, 10, 64)
	end, err2 := strconv.ParseInt(b, 10, 64)
	if !ok || err1 != nil || err2 != nil || start < 0 || end < start {
		return "", errors.New("malformed blob marker")
	}
	// Nonnegative ordered offsets make subtraction safe; leave room for
	// the two quotes on both 32-bit and 64-bit platforms before allocation.
	if end-start > limit || end-start > int64(int(^uint(0)>>1))-2 {
		return "", fmt.Errorf("blob of %d bytes is over the limit", end-start)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	raw := make([]byte, end-start+2)
	raw[0], raw[len(raw)-1] = '"', '"'
	if _, err := f.ReadAt(raw[1:len(raw)-1], start); err != nil {
		return "", err
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", err
	}
	return s, nil
}

// safeCut returns the largest length up to n at which the JSON string
// contents s can be cut without splitting a JSON escape sequence or a
// multi-byte UTF-8 rune.
func safeCut(s []byte, n int) int {
	limit := min(len(s), n)
	cut := 0
	for i := 0; i < limit; {
		var step int
		switch {
		case s[i] == '\\':
			step = 2
			if i+1 < len(s) && s[i+1] == 'u' {
				step = 6
				// Keep a UTF-16 surrogate pair together when present.
				if i+12 <= len(s) && s[i+6] == '\\' && s[i+7] == 'u' && isHighSurrogateHex(s[i+2:i+6]) && isLowSurrogateHex(s[i+8:i+12]) {
					step = 12
				}
			}
		case s[i] >= utf8.RuneSelf:
			if !utf8.FullRune(s[i:]) {
				return cut
			}
			_, step = utf8.DecodeRune(s[i:])
		default:
			step = 1
		}
		if i+step > limit {
			break
		}
		i += step
		cut = i
	}
	return cut
}

func parseHex4(b []byte) (uint16, bool) {
	if len(b) != 4 {
		return 0, false
	}
	var v uint16
	for _, c := range b {
		v <<= 4
		switch {
		case c >= '0' && c <= '9':
			v |= uint16(c - '0')
		case c >= 'a' && c <= 'f':
			v |= uint16(c-'a') + 10
		case c >= 'A' && c <= 'F':
			v |= uint16(c-'A') + 10
		default:
			return 0, false
		}
	}
	return v, true
}

func isHighSurrogateHex(b []byte) bool {
	v, ok := parseHex4(b)
	return ok && v >= 0xD800 && v <= 0xDBFF
}

func isLowSurrogateHex(b []byte) bool {
	v, ok := parseHex4(b)
	return ok && v >= 0xDC00 && v <= 0xDFFF
}
