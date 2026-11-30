// Package markdown implements the shared linear-time Markdown and conservative
// LaTeX math parser for all client shells (Web, Android, iOS).
//
// CLI output can hold untrusted file content, so every pass is strictly linear
// in input length (no regexp, no backtracking) and block nesting stops at MaxDepth.
package markdown

import (
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

const (
	// MaxDepth caps nested quotes and lists so untrusted CLI output cannot overflow stacks.
	MaxDepth = 32
	// LooseOver is the column threshold above which list items use loose vertical spacing.
	LooseOver = 40
	// FoldOver is the line threshold above which code blocks fold to FoldShown lines.
	FoldOver  = 16
	FoldShown = 12

	// maxTableCols and maxTableCells bound table grid materialization so pathological
	// wide headers or multi-thousand-row pipe sequences degrade to plain paragraphs
	// instead of causing O(cols * rows) allocations or UI cell-node explosions.
	maxTableCols  = 64
	maxTableCells = 4096

	maxCacheEntries = 512
	maxCachedBytes  = 16384
)

// SpanKind discriminates inline Span nodes.
type SpanKind uint8

const (
	SpanText SpanKind = iota
	SpanCode
	SpanMath
	SpanBold
	SpanItalic
	SpanStrike
	SpanLink
	SpanRef
)

// Span represents one node in an inline Markdown tree.
type Span struct {
	Kind     SpanKind
	Text     string
	Source   string
	Href     string
	Target   string
	Children []Span
}

// TaskState represents an optional GFM task marker on a list item.
type TaskState uint8

const (
	TaskNone TaskState = iota
	TaskTodo
	TaskDone
)

// TableAlign represents a column's separator alignment.
type TableAlign uint8

const (
	AlignNone TableAlign = iota
	AlignLeft
	AlignCenter
	AlignRight
)

// ListItem represents one item in a list block.
type ListItem struct {
	Text     string
	Task     TaskState
	Children []Block
}

// BlockKind discriminates Block nodes.
type BlockKind uint8

const (
	BlockParagraph BlockKind = iota
	BlockCode
	BlockHeading
	BlockRule
	BlockQuote
	BlockList
	BlockTable
)

// Block represents one block-level Markdown element before inline expansion.
type Block struct {
	Kind    BlockKind
	Text    string
	Lang    string
	Level   int
	Blocks  []Block
	Ordered bool
	Start   int
	Items   []ListItem
	Head    []string
	Align   []TableAlign
	Rows    [][]string
}

type workTracker struct {
	steps int64
}

func (w *workTracker) step() {
	if w != nil {
		w.steps++
	}
}

func (w *workTracker) add(n int) {
	if w != nil && n > 0 {
		w.steps += int64(n)
	}
}

// isSpace matches JavaScript's \s and trim(), including CJK ideographic space.
func isSpace(c rune, w *workTracker) bool {
	w.step()
	switch {
	case c == 0x20, c >= 0x09 && c <= 0x0D, c == 0xA0, c == 0x1680,
		c >= 0x2000 && c <= 0x200A, c == 0x2028, c == 0x2029,
		c == 0x202F, c == 0x205F, c == 0x3000, c == 0xFEFF:
		return true
	default:
		return false
	}
}

// isLineEnd matches characters rejected by JavaScript's `.` in single-line patterns.
func isLineEnd(c rune) bool {
	return c == '\n' || c == '\r' || c == 0x2028 || c == 0x2029
}

func trimRunes(s []rune, w *workTracker) []rune {
	lo, hi := 0, len(s)
	for lo < hi && isSpace(s[lo], w) {
		lo++
	}
	for hi > lo && isSpace(s[hi-1], w) {
		hi--
	}
	return s[lo:hi]
}

func isBlankLine(s []rune, w *workTracker) bool {
	for _, c := range s {
		if !isSpace(c, w) {
			return false
		}
	}
	return true
}

func indentOf(s []rune, w *workTracker) int {
	for i, c := range s {
		if !isSpace(c, w) {
			return i
		}
	}
	return len(s)
}

func startsWithAt(s []rune, prefix string, at int) bool {
	i := at
	for _, c := range prefix {
		if i >= len(s) || s[i] != c {
			return false
		}
		i++
	}
	return true
}

func escapedAt(text []rune, index int, w *workTracker) bool {
	at := index - 1
	slashes := 0
	for at >= 0 && text[at] == '\\' {
		w.step()
		slashes++
		at--
	}
	return slashes%2 == 1
}

func isAsciiDigit(c rune) bool {
	return c >= '0' && c <= '9'
}

func isAsciiWord(c rune) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// Cache is a bounded per-Core FIFO cache of parsed MarkdownDocument values.
// It is owned by a single Core instance and requires no synchronization.
type Cache struct {
	entries map[string]int
	order   []cacheEntry
	head    int
}

type cacheEntry struct {
	key string
	doc *corev1.MarkdownDocument
}

// NewCache returns an initialized bounded MarkdownDocument cache.
func NewCache() *Cache {
	return &Cache{
		entries: make(map[string]int, 64),
	}
}

// Parse returns a pre-parsed MarkdownDocument, reusing cached results for bounded inputs.
func (c *Cache) Parse(md string) *corev1.MarkdownDocument {
	if md == "" {
		return &corev1.MarkdownDocument{}
	}
	if c == nil || len(md) > maxCachedBytes {
		return Parse(md)
	}
	if c.entries == nil {
		c.entries = make(map[string]int, 64)
	}
	if idx, ok := c.entries[md]; ok {
		return c.order[idx].doc
	}
	doc := Parse(md)
	if len(c.entries) >= maxCacheEntries {
		for c.head < len(c.order) {
			evict := c.order[c.head]
			c.order[c.head] = cacheEntry{}
			c.head++
			if cur, exists := c.entries[evict.key]; exists && cur == c.head-1 {
				delete(c.entries, evict.key)
				break
			}
		}
		if c.head > maxCacheEntries {
			compact := make([]cacheEntry, 0, len(c.order)-c.head+1)
			c.entries = make(map[string]int, len(c.order)-c.head+1)
			for i := c.head; i < len(c.order); i++ {
				if c.order[i].doc != nil {
					c.entries[c.order[i].key] = len(compact)
					compact = append(compact, c.order[i])
				}
			}
			c.order = compact
			c.head = 0
		}
	}
	c.entries[md] = len(c.order)
	c.order = append(c.order, cacheEntry{key: md, doc: doc})
	return doc
}
