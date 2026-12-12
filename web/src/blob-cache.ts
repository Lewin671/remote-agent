/**
 * Bounded LRU cache for in-memory Blobs (caps both entry count and total bytes).
 * Evicted entries are re-read from persistent storage (e.g. OPFS) on demand.
 */
export class BoundedBlobCache {
  private readonly entries = new Map<string, Blob>();
  private totalBytes = 0;

  constructor(
    readonly maxEntries: number,
    readonly maxBytes: number,
  ) {}

  get size(): number {
    return this.entries.size;
  }

  get bytes(): number {
    return this.totalBytes;
  }

  get(key: string): Blob | undefined {
    const hit = this.entries.get(key);
    if (!hit) return undefined;
    // Refresh recency (MRU at end of Map iteration order).
    this.entries.delete(key);
    this.entries.set(key, hit);
    return hit;
  }

  set(key: string, blob: Blob): void {
    const prev = this.entries.get(key);
    if (prev) {
      this.totalBytes = Math.max(0, this.totalBytes - prev.size);
      this.entries.delete(key);
    }
    if (this.maxEntries <= 0 || this.maxBytes <= 0 || blob.size > this.maxBytes) {
      return;
    }
    this.entries.set(key, blob);
    this.totalBytes += blob.size;
    while (this.entries.size > this.maxEntries || this.totalBytes > this.maxBytes) {
      const oldestKey = this.entries.keys().next().value;
      if (oldestKey === undefined) break;
      const oldest = this.entries.get(oldestKey)!;
      this.entries.delete(oldestKey);
      this.totalBytes = Math.max(0, this.totalBytes - oldest.size);
    }
  }

  delete(key: string): boolean {
    const prev = this.entries.get(key);
    if (!prev) return false;
    this.entries.delete(key);
    this.totalBytes = Math.max(0, this.totalBytes - prev.size);
    return true;
  }

  deletePrefix(prefix: string): boolean {
    let removed = false;
    for (const [k, blob] of [...this.entries.entries()]) {
      if (k.startsWith(prefix)) {
        this.entries.delete(k);
        this.totalBytes = Math.max(0, this.totalBytes - blob.size);
        removed = true;
      }
    }
    return removed;
  }

  clear(): void {
    this.entries.clear();
    this.totalBytes = 0;
  }
}
