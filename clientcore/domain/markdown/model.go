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

	maxCacheEntries    = 512
	maxCachedBytes     = 256 * 1024
	maxCacheTotalBytes = 2 * 1024 * 1024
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

// Cache is a bounded per-Core O(1) LRU cache of parsed MarkdownDocument values,
// constrained by both entry count and total cached source bytes.
// It is owned by a single Core instance and requires no synchronization.
type Cache struct {
	entries    map[string]*cacheNode
	head       *cacheNode // most recently used
	tail       *cacheNode // least recently used
	totalBytes int
	maxEntries int
	maxBytes   int
	maxEntry   int
}

type cacheNode struct {
	key   string
	doc   *corev1.MarkdownDocument
	bytes int
	prev  *cacheNode
	next  *cacheNode
}

// NewCache returns an initialized bounded LRU MarkdownDocument cache.
func NewCache() *Cache {
	return &Cache{
		entries:    make(map[string]*cacheNode, 64),
		maxEntries: maxCacheEntries,
		maxBytes:   maxCacheTotalBytes,
		maxEntry:   maxCachedBytes,
	}
}

func (c *Cache) entriesLimit() int {
	if c.maxEntries > 0 {
		return c.maxEntries
	}
	return maxCacheEntries
}

func (c *Cache) totalBytesLimit() int {
	if c.maxBytes > 0 {
		return c.maxBytes
	}
	return maxCacheTotalBytes
}

func (c *Cache) entryBytesLimit() int {
	if c.maxEntry > 0 {
		return c.maxEntry
	}
	return maxCachedBytes
}

func (c *Cache) moveToFront(n *cacheNode) {
	if n == nil || n == c.head {
		return
	}
	if n.prev != nil {
		n.prev.next = n.next
	}
	if n.next != nil {
		n.next.prev = n.prev
	}
	if n == c.tail {
		c.tail = n.prev
	}
	n.prev = nil
	n.next = c.head
	if c.head != nil {
		c.head.prev = n
	}
	c.head = n
	if c.tail == nil {
		c.tail = n
	}
}

func (c *Cache) pushFront(n *cacheNode) {
	n.prev = nil
	n.next = c.head
	if c.head != nil {
		c.head.prev = n
	}
	c.head = n
	if c.tail == nil {
		c.tail = n
	}
}

func (c *Cache) evictTail() {
	n := c.tail
	if n == nil {
		return
	}
	c.tail = n.prev
	if c.tail != nil {
		c.tail.next = nil
	} else {
		c.head = nil
	}
	delete(c.entries, n.key)
	c.totalBytes -= n.bytes
	n.prev = nil
	n.next = nil
	n.key = ""
	n.doc = nil
}

// Parse returns a pre-parsed MarkdownDocument, reusing cached results for bounded inputs.
func (c *Cache) Parse(md string) *corev1.MarkdownDocument {
	if md == "" {
		return &corev1.MarkdownDocument{}
	}
	if c == nil || len(md) > c.entryBytesLimit() {
		return Parse(md)
	}
	if c.entries == nil {
		c.entries = make(map[string]*cacheNode, 64)
	}
	if n, ok := c.entries[md]; ok {
		c.moveToFront(n)
		return n.doc
	}
	doc := Parse(md)
	nBytes := len(md)
	entriesCap := c.entriesLimit()
	bytesCap := c.totalBytesLimit()
	for c.tail != nil && (len(c.entries) >= entriesCap || c.totalBytes+nBytes > bytesCap) {
		c.evictTail()
	}
	n := &cacheNode{
		key:   md,
		doc:   doc,
		bytes: nBytes,
	}
	c.pushFront(n)
	c.entries[md] = n
	c.totalBytes += nBytes
	return doc
}
