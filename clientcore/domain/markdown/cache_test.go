package markdown

import (
	"fmt"
	"strings"
	"testing"
)

func TestCacheLRUEvictionOrder(t *testing.T) {
	c := &Cache{
		entries:    make(map[string]*cacheNode, 8),
		maxEntries: 3,
		maxBytes:   maxCacheTotalBytes,
		maxEntry:   maxCachedBytes,
	}
	d1 := c.Parse("doc-1")
	d2 := c.Parse("doc-2")
	d3 := c.Parse("doc-3")

	// Touch doc-1 so doc-2 becomes least-recently-used.
	if got := c.Parse("doc-1"); got != d1 {
		t.Fatal("expected doc-1 cache hit")
	}
	// Inserting doc-4 must evict doc-2 (LRU), NOT doc-1 (oldest inserted).
	_ = c.Parse("doc-4")
	if got := c.Parse("doc-1"); got != d1 {
		t.Fatal("expected recently accessed doc-1 to survive LRU eviction")
	}
	if got := c.Parse("doc-3"); got != d3 {
		t.Fatal("expected doc-3 to survive LRU eviction")
	}
	if got := c.Parse("doc-2"); got == d2 {
		t.Fatal("expected least-recently-used doc-2 to be evicted")
	}
}

func TestCacheLargeDocuments32KiBTo256KiB(t *testing.T) {
	c := NewCache()

	md32k := "# Plan\n\n" + strings.Repeat("- item with **bold** and `code` text\n", 1000)
	if len(md32k) < 32*1024 {
		t.Fatalf("expected >32 KiB markdown, got %d bytes", len(md32k))
	}
	doc32k := c.Parse(md32k)
	if got := c.Parse(md32k); got != doc32k {
		t.Fatalf("expected 32 KiB+ markdown (%d bytes) to be cached", len(md32k))
	}

	md256k := strings.Repeat("a", maxCachedBytes)
	doc256k := c.Parse(md256k)
	if got := c.Parse(md256k); got != doc256k {
		t.Fatalf("expected %d-byte markdown at per-entry cap to be cached", len(md256k))
	}

	// Oversized (>256 KiB) document must parse without caching or evicting existing entries.
	mdOver := strings.Repeat("b", maxCachedBytes+1)
	over1 := c.Parse(mdOver)
	over2 := c.Parse(mdOver)
	if over1 == over2 {
		t.Fatal("expected oversized markdown above per-entry cap not to be cached")
	}
	if got := c.Parse(md32k); got != doc32k {
		t.Fatal("expected oversized parse not to evict cached entries")
	}
}

func TestCacheTotalByteBudgetEnforcement(t *testing.T) {
	c := NewCache()
	chunkSize := 128 * 1024 // 128 KiB each; 2 MiB budget fits at most 16 entries.
	docs := make([]string, 24)
	ptrs := make([]*Cache, 0)
	_ = ptrs
	firstPtr := c.Parse(fmt.Sprintf("%04d-", 0) + strings.Repeat("x", chunkSize-5))
	docs[0] = fmt.Sprintf("%04d-", 0) + strings.Repeat("x", chunkSize-5)
	for i := 1; i < len(docs); i++ {
		docs[i] = fmt.Sprintf("%04d-", i) + strings.Repeat("x", chunkSize-5)
		c.Parse(docs[i])
		if c.totalBytes > maxCacheTotalBytes {
			t.Fatalf("after insert %d: totalBytes=%d exceeds budget %d", i, c.totalBytes, maxCacheTotalBytes)
		}
		if len(c.entries) > maxCacheEntries {
			t.Fatalf("after insert %d: entries=%d exceeds max %d", i, len(c.entries), maxCacheEntries)
		}
	}
	if len(c.entries) != maxCacheTotalBytes/chunkSize {
		t.Fatalf("entries=%d, want %d under 2 MiB budget", len(c.entries), maxCacheTotalBytes/chunkSize)
	}
	if got := c.Parse(docs[0]); got == firstPtr {
		t.Fatal("expected oldest 128 KiB doc to be evicted by total byte budget")
	}
}

func BenchmarkCacheParseLarge32KiB(b *testing.B) {
	md := "# Detailed Plan\n\n" + strings.Repeat("- step with **emphasis** and `inline_code()`\n", 900)
	c := NewCache()
	_ = c.Parse(md) // warm
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if doc := c.Parse(md); doc == nil {
			b.Fatal("nil doc")
		}
	}
}
