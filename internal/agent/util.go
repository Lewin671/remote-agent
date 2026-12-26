package agent

import (
	"context"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// TruncateUTF8 shortens s to at most maxBytes bytes without splitting a UTF-8
// code point. When truncated, it allocates a fresh string copy so large backing
// buffers (such as transcript lines) are not retained.
func TruncateUTF8(s string, maxBytes int) (string, bool) {
	if len(s) <= maxBytes {
		return s, false
	}
	cut := maxBytes
	for cut > 0 && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return strings.Clone(s[:cut]), true
}

// ShellQuote quotes s for safe POSIX shell inclusion as a single word.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// BoundedSet is a FIFO-bounded set of non-empty strings.
type BoundedSet struct {
	limit int
	set   map[string]bool
	order []string
}

// NewBoundedSet returns a BoundedSet that retains at most limit entries in
// FIFO insertion order.
func NewBoundedSet(limit int) BoundedSet {
	return BoundedSet{limit: limit, set: map[string]bool{}}
}

// Has reports whether key is currently in the set.
func (b *BoundedSet) Has(key string) bool {
	return b.set[key]
}

// Add inserts a non-empty key into the set. When adding key exceeds the set's
// limit, the oldest key is evicted and returned.
func (b *BoundedSet) Add(key string) (evicted string, didEvict bool) {
	if key == "" || b.set[key] {
		return "", false
	}
	if b.set == nil {
		b.set = map[string]bool{}
	}
	b.set[key] = true
	b.order = append(b.order, key)
	if b.limit > 0 && len(b.order) > b.limit {
		evicted = b.order[0]
		copy(b.order, b.order[1:])
		b.order[len(b.order)-1] = ""
		b.order = b.order[:b.limit]
		delete(b.set, evicted)
		return evicted, true
	}
	return "", false
}

// Len returns the number of entries currently in the set.
func (b *BoundedSet) Len() int {
	return len(b.set)
}

// Keys returns the keys in insertion order. Callers must not mutate the slice.
func (b *BoundedSet) Keys() []string {
	return b.order
}

// Reset removes all entries from the set while retaining its limit.
func (b *BoundedSet) Reset() {
	clear(b.set)
	b.order = b.order[:0]
}

// BaseCLI holds the mutex-guarded executable path and cached CLI version shared
// by concrete CLI adapters.
type BaseCLI struct {
	mu      sync.Mutex
	bin     string
	version BinVersion
}

// NewBaseCLI creates a BaseCLI initialized with executable path bin.
func NewBaseCLI(bin string) BaseCLI {
	return BaseCLI{bin: bin}
}

// Bin returns the configured executable path.
func (b *BaseCLI) Bin() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.bin
}

// SetBin updates the configured executable path.
func (b *BaseCLI) SetBin(bin string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.bin = bin
}

// ReadVersion returns the cached version for the current binary, executing
// `<bin> --version` with optional env and parsing stdout via parse.
func (b *BaseCLI) ReadVersion(env []string, parse func(string) string) string {
	bin := b.Bin()
	return b.version.Get(bin, func() string {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, "--version")
		if env != nil {
			cmd.Env = env
		}
		out, err := cmd.Output()
		if err != nil {
			return ""
		}
		return parse(string(out))
	})
}
