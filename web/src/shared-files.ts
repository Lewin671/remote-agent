import { create } from "@bufbuild/protobuf";
import { BoundedBlobCache } from "./blob-cache";
import { equalBytes, errorMessage } from "./crypto";
import type { MediaEvent } from "./gen/remoteagent/core/v1/app_pb";
import {
  SharedFileDiskInspectedEventSchema,
  SharedFileIOErrorKind,
  SharedFileLocalEntrySchema,
  SharedFileLocalMissingEventSchema,
  SharedFileLocalScannedEventSchema,
  SharedFileVerifyAndCommitResultEventSchema,
  SharedFileWriteChunkResultEventSchema,
  type SharedFileCompletedEffect,
  type SharedFileDeleteLocalEffect,
  type SharedFileDeletePartialEffect,
  type SharedFileDeleteSessionEffect,
  type SharedFileInspectDiskEffect,
  type SharedFileScanLocalEffect,
  type SharedFileVerifyAndCommitEffect,
  type SharedFileWriteChunkEffect,
} from "./gen/remoteagent/core/v1/shared_files_pb";
import { hashBlobStreaming, PartialTruncatedError } from "./shared-file-sha256";
import { DELIVER_CLEANUP_DELAY_MS, hasQuotaExceeded, sharedFileStore, type SharedFileStore } from "./shared-file-store";

/** Files strictly larger than 50 MiB are delivered directly via browser save without local caching. */
export const WEB_LOCAL_CACHE_MAX_BYTES = 52_428_800n;
/** Keep download ObjectURLs alive long enough for large >50 MiB browser saves to start reading. */
export const DELIVER_REVOKE_DELAY_MS = 60_000;

/** Triggers a generic browser download save with forced application/octet-stream MIME type. */
export function saveBlobAsDownload(blob: Blob, safeFileName: string) {
  const safeName = safeFileName.trim() || "file";
  const safeBlob = blob.type === "application/octet-stream" ? blob : new Blob([blob], { type: "application/octet-stream" });
  const url = URL.createObjectURL(safeBlob);
  const a = document.createElement("a");
  a.href = url;
  a.download = safeName;
  a.style.display = "none";
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), DELIVER_REVOKE_DELAY_MS);
}

function classifyIOError(err: unknown): { errorKind: SharedFileIOErrorKind; errorDetail: string } {
  if (hasQuotaExceeded(err)) {
    return { errorKind: SharedFileIOErrorKind.SHARED_FILE_IO_ERROR_KIND_STORAGE_FULL, errorDetail: "" };
  }
  return { errorKind: SharedFileIOErrorKind.SHARED_FILE_IO_ERROR_KIND_OTHER, errorDetail: errorMessage(err) };
}

export const SHARED_FILE_BLOB_CACHE_MAX_ENTRIES = 32;
export const SHARED_FILE_BLOB_CACHE_MAX_BYTES = 64 * 1024 * 1024;

export interface SharedFileExecutorOptions {
  store?: SharedFileStore;
  onEvent: (ev: MediaEvent["event"]) => void;
  onDeliverOnly?: (blob: Blob, displayName: string) => void;
  blobCacheMaxEntries?: number;
  blobCacheMaxBytes?: number;
}

/** Pure platform I/O executor for Core's shared-file Effects (single global FIFO queue). */
export class SharedFileExecutor {
  readonly store: SharedFileStore;
  private readonly onEvent: (ev: MediaEvent["event"]) => void;
  private readonly onDeliverOnly: (blob: Blob, displayName: string) => void;
  private queue: Promise<void> = Promise.resolve();
  private writesBlocked = false;
  private blockEpoch = 0;
  private clearEpoch = 0;
  private invalidateEpoch = 0;
  private readonly deletedKeyEpoch = new Map<string, number>();
  private readonly deletedSessionEpoch = new Map<string, number>();
  private clearedWhileBlocked = false;
  private readonly blobCache: BoundedBlobCache;
  private readonly blobListeners = new Set<() => void>();
  private readonly pendingReads = new Map<string, Promise<Blob | undefined>>();
  private autoOpenHandler?: (eff: SharedFileCompletedEffect, blob: Blob) => void;

  constructor(opts: SharedFileExecutorOptions) {
    this.store = opts.store ?? sharedFileStore;
    this.onEvent = opts.onEvent;
    this.onDeliverOnly = opts.onDeliverOnly ?? saveBlobAsDownload;
    this.blobCache = new BoundedBlobCache(
      opts.blobCacheMaxEntries ?? SHARED_FILE_BLOB_CACHE_MAX_ENTRIES,
      opts.blobCacheMaxBytes ?? SHARED_FILE_BLOB_CACHE_MAX_BYTES,
    );
  }

  private key(sessionId: string, fileId: string): string {
    return `${sessionId}\0${fileId}`;
  }

  allowWrites(): void {
    this.writesBlocked = false;
    this.clearedWhileBlocked = false;
  }

  blockWrites(): void {
    this.writesBlocked = true;
    this.blockEpoch++;
    this.clearEpoch++;
    this.invalidateEpoch++;
  }

  drainAndClear(blockWrites = false): Promise<void> {
    if (blockWrites) {
      this.writesBlocked = true;
      this.blockEpoch++;
    }
    this.clearEpoch++;
    this.invalidateEpoch++;
    if (blockWrites && this.clearedWhileBlocked) return this.queue;
    if (blockWrites) this.clearedWhileBlocked = true;
    const clear = this.queue.then(async () => {
      this.clearEpoch++;
      this.invalidateEpoch++;
      this.deletedKeyEpoch.clear();
      this.deletedSessionEpoch.clear();
      await this.store.clearAll().catch(() => undefined);
      if (this.blobCache.size > 0) {
        this.blobCache.clear();
        this.emitBlobs();
      }
    });
    this.queue = clear;
    return clear;
  }

  private markBoundedEpoch(map: Map<string, number>, key: string, epoch: number): void {
    if (map.size >= 4096) {
      const oldest = map.keys().next().value;
      if (oldest !== undefined) map.delete(oldest);
    }
    map.set(key, epoch);
  }

  private enqueue(work: () => Promise<void>, epoch = this.blockEpoch): Promise<void> {
    const run = () => (epoch !== this.blockEpoch ? undefined : work());
    const next = this.queue.then(run, run);
    this.queue = next.catch(() => undefined);
    return next;
  }

  whenIdle(): Promise<void> {
    return this.queue;
  }

  get blobInvalidateEpoch(): number {
    return this.invalidateEpoch;
  }

  get blobClearEpoch(): number {
    return this.invalidateEpoch;
  }

  subscribeBlobs(listener: () => void): () => void {
    this.blobListeners.add(listener);
    return () => this.blobListeners.delete(listener);
  }

  private emitBlobs() {
    for (const listener of this.blobListeners) listener();
  }

  cachedBlob(sessionId: string, fileId: string): Blob | undefined {
    return this.blobCache.get(this.key(sessionId, fileId));
  }

  setAutoOpenHandler(fn?: (eff: SharedFileCompletedEffect, blob: Blob) => void) {
    this.autoOpenHandler = fn;
  }

  ensureBlob(sessionId: string, fileId: string, opts?: { reportMissing?: boolean }): Promise<Blob | undefined> {
    const k = this.key(sessionId, fileId);
    const cached = this.blobCache.get(k);
    if (cached) return Promise.resolve(cached);
    const inflight = this.pendingReads.get(k);
    if (inflight) return inflight;

    const clearEpoch = this.clearEpoch;
    const keyEpoch = this.deletedKeyEpoch.get(k) ?? 0;
    const sessionEpoch = this.deletedSessionEpoch.get(sessionId) ?? 0;
    const isInvalidated = () =>
      this.writesBlocked ||
      this.clearEpoch !== clearEpoch ||
      (this.deletedKeyEpoch.get(k) ?? 0) !== keyEpoch ||
      (this.deletedSessionEpoch.get(sessionId) ?? 0) !== sessionEpoch;
    const job = (async () => {
      await this.queue;
      if (isInvalidated()) return undefined;
      const again = this.blobCache.get(k);
      if (again) return again;
      const blob = await this.store.getCompletedBlob(sessionId, fileId).catch(() => undefined);
      if (isInvalidated()) return undefined;
      if (blob) {
        this.blobCache.set(k, blob);
        this.emitBlobs();
        return blob;
      }
      if (opts?.reportMissing) {
        this.onEvent({ case: "sharedFileLocalMissing", value: create(SharedFileLocalMissingEventSchema, { sessionId, fileId }) });
      }
      return undefined;
    })().finally(() => { this.pendingReads.delete(k); });
    this.pendingReads.set(k, job);
    return job;
  }

  private emitWriteResult(opId: bigint, sessionId: string, fileId: string, ok: boolean, errorKind = SharedFileIOErrorKind.SHARED_FILE_IO_ERROR_KIND_UNSPECIFIED, errorDetail = "") {
    this.onEvent({ case: "sharedFileWriteChunkResult", value: create(SharedFileWriteChunkResultEventSchema, { opId, sessionId, fileId, ok, errorKind, errorDetail }) });
  }

  private emitVerifyResult(opId: bigint, sessionId: string, fileId: string, ok: boolean, errorKind = SharedFileIOErrorKind.SHARED_FILE_IO_ERROR_KIND_UNSPECIFIED, errorDetail = "") {
    this.onEvent({ case: "sharedFileVerifyAndCommitResult", value: create(SharedFileVerifyAndCommitResultEventSchema, { opId, sessionId, fileId, ok, errorKind, errorDetail }) });
  }

  handleScanLocal(eff: SharedFileScanLocalEffect) {
    if (this.writesBlocked) return;
    void this.enqueue(async () => {
      let ev: MediaEvent["event"];
      try {
        const scanned = await this.store.scanLocal();
        ev = {
          case: "sharedFileLocalScanned",
          value: create(SharedFileLocalScannedEventSchema, {
            opId: eff.opId,
            entries: scanned.map((e) => create(SharedFileLocalEntrySchema, { ...e, hasDuration: !!e.hasDuration, durationMs: e.durationMs ?? 0n })),
          }),
        };
      } catch (err) {
        const detail = classifyIOError(err).errorDetail || (err instanceof Error && err.name ? err.name : "StorageError");
        ev = {
          case: "sharedFileLocalScanned",
          value: create(SharedFileLocalScannedEventSchema, { opId: eff.opId, error: detail }),
        };
      }
      this.onEvent(ev);
    });
  }

  handleInspectDisk(eff: SharedFileInspectDiskEffect) {
    if (this.writesBlocked) return;
    void this.enqueue(async () => {
      const res = await this.store.inspectDisk().catch(() => ({ known: false, availableBytes: 0n }));
      this.onEvent({
        case: "sharedFileDiskInspected",
        value: create(SharedFileDiskInspectedEventSchema, {
          opId: eff.opId,
          sessionId: eff.sessionId,
          fileId: eff.fileId,
          known: res.known,
          availableBytes: res.availableBytes,
        }),
      });
    });
  }

  handleWriteChunk(eff: SharedFileWriteChunkEffect) {
    if (this.writesBlocked) return;
    void this.enqueue(async () => {
      let ok = false;
      let errorKind = SharedFileIOErrorKind.SHARED_FILE_IO_ERROR_KIND_UNSPECIFIED;
      let errorDetail = "";
      try {
        await this.store.writeChunk(eff);
        ok = true;
      } catch (err) {
        const io = classifyIOError(err);
        errorKind = io.errorKind;
        errorDetail = io.errorDetail;
      }
      this.emitWriteResult(eff.opId, eff.sessionId, eff.fileId, ok, errorKind, errorDetail);
    });
  }

  handleVerifyAndCommit(eff: SharedFileVerifyAndCommitEffect) {
    if (this.writesBlocked) return;
    const epoch = this.blockEpoch;
    void this.enqueue(async () => {
      let ok = false;
      let errorKind = SharedFileIOErrorKind.SHARED_FILE_IO_ERROR_KIND_UNSPECIFIED;
      let errorDetail = "";
      const markChecksumFail = async () => {
        await this.store.deletePartial(eff.sessionId, eff.fileId).catch(() => undefined);
        ok = false;
        errorKind = SharedFileIOErrorKind.SHARED_FILE_IO_ERROR_KIND_CHECKSUM_MISMATCH;
        errorDetail = "";
      };

      const totalSize = Number(eff.totalSizeBytes);
      if (eff.expectedSha256.length !== 32 || !Number.isFinite(totalSize) || totalSize < 0) {
        await markChecksumFail();
      } else {
        try {
          let partial: Blob | undefined;
          let digest: Uint8Array;
          if (totalSize === 0) {
            digest = await hashBlobStreaming(new Blob([]), 0);
          } else {
            partial = await this.store.readPartialBlob(eff.sessionId, eff.fileId);
            if (!partial || partial.size < totalSize) {
              await markChecksumFail();
              digest = new Uint8Array();
            } else {
              digest = await hashBlobStreaming(partial, totalSize);
            }
          }
          if (errorKind === SharedFileIOErrorKind.SHARED_FILE_IO_ERROR_KIND_UNSPECIFIED) {
            if (!equalBytes(digest, eff.expectedSha256)) {
              await markChecksumFail();
            } else if (epoch !== this.blockEpoch || this.writesBlocked) {
              return;
            } else if (eff.deliverOnly) {
              let deliverBlob: Blob;
              if (totalSize === 0 || !partial) {
                deliverBlob = new Blob([], { type: "application/octet-stream" });
                await this.store.deletePartial(eff.sessionId, eff.fileId).catch(() => undefined);
              } else if (this.store.detachPartialForDelivery) {
                const detached = await this.store.detachPartialForDelivery(eff.sessionId, eff.fileId, totalSize);
                deliverBlob =
                  detached ??
                  (partial.size === totalSize
                    ? partial
                    : partial.slice(0, totalSize, "application/octet-stream"));
              } else {
                deliverBlob =
                  partial.size === totalSize
                    ? partial
                    : partial.slice(0, totalSize, "application/octet-stream");
                const sid = eff.sessionId;
                const fid = eff.fileId;
                setTimeout(() => {
                  void this.store.deletePartial(sid, fid).catch(() => undefined);
                }, DELIVER_CLEANUP_DELAY_MS);
              }
              this.onDeliverOnly(deliverBlob, eff.displayName);
              ok = true;
            } else {
              const committed = await this.store.commitPartial(eff.sessionId, eff.fileId, totalSize);
              this.blobCache.set(this.key(eff.sessionId, eff.fileId), committed);
              this.emitBlobs();
              ok = true;
            }
          }
        } catch (err) {
          if (err instanceof PartialTruncatedError) {
            await markChecksumFail();
          } else {
            const io = classifyIOError(err);
            ok = false;
            errorKind = io.errorKind;
            errorDetail = io.errorDetail;
          }
        }
      }
      this.emitVerifyResult(eff.opId, eff.sessionId, eff.fileId, ok, errorKind, errorDetail);
    });
  }

  handleDeletePartial(eff: SharedFileDeletePartialEffect) {
    if (this.writesBlocked) return;
    void this.enqueue(async () => { await this.store.deletePartial(eff.sessionId, eff.fileId).catch(() => undefined); });
  }

  handleDeleteLocal(eff: SharedFileDeleteLocalEffect) {
    if (this.writesBlocked) return;
    void this.enqueue(async () => {
      const k = this.key(eff.sessionId, eff.fileId);
      const delEpoch = ++this.invalidateEpoch;
      this.markBoundedEpoch(this.deletedKeyEpoch, k, delEpoch);
      this.blobCache.delete(k);
      await this.store.deleteLocal(eff.sessionId, eff.fileId).catch(() => undefined);
      this.blobCache.delete(k);
      this.invalidateEpoch++;
      this.emitBlobs();
    });
  }

  handleDeleteSession(eff: SharedFileDeleteSessionEffect) {
    if (this.writesBlocked) return;
    void this.enqueue(async () => {
      const prefix = eff.sessionId + "\0";
      const delEpoch = ++this.invalidateEpoch;
      this.markBoundedEpoch(this.deletedSessionEpoch, eff.sessionId, delEpoch);
      this.blobCache.deletePrefix(prefix);
      await this.store.dropSession(eff.sessionId).catch(() => undefined);
      this.blobCache.deletePrefix(prefix);
      this.invalidateEpoch++;
      this.emitBlobs();
    });
  }

  handleClearAll() {
    if (this.writesBlocked) {
      void this.drainAndClear(true);
      return;
    }
    this.clearEpoch++;
    this.invalidateEpoch++;
    void this.enqueue(async () => {
      this.clearEpoch++;
      this.invalidateEpoch++;
      this.deletedKeyEpoch.clear();
      this.deletedSessionEpoch.clear();
      await this.store.clearAll().catch(() => undefined);
      if (this.blobCache.size > 0) { this.blobCache.clear(); this.emitBlobs(); }
    });
  }

  handleCompleted(eff: SharedFileCompletedEffect) {
    if (eff.deliverOnly || !eff.autoOpen || !this.autoOpenHandler) return;
    const cached = this.blobCache.get(this.key(eff.sessionId, eff.fileId));
    if (cached) { this.autoOpenHandler(eff, cached); return; }
    void this.ensureBlob(eff.sessionId, eff.fileId, { reportMissing: true }).then((blob) => {
      if (blob) this.autoOpenHandler?.(eff, blob);
    });
  }
}
