import { create } from "@bufbuild/protobuf";
import type { AttachmentStore } from "./attachment-store";
import { errorMessage, errorName } from "./crypto";
import type { MediaEvent } from "./gen/remoteagent/core/v1/app_pb";
import {
  AttachmentHashFileResultEventSchema,
  AttachmentIOErrorKind,
  AttachmentItemKind,
  AttachmentPrepareImageResultEventSchema,
  AttachmentReadChunkResultEventSchema,
  DraftStorageEntrySchema,
  DraftStorageListedEventSchema,
  DraftStorageReadResultEventSchema,
  DraftStorageWriteResultEventSchema,
  type AttachmentHashFileEffect,
  type AttachmentPrepareImageEffect,
  type AttachmentReadChunkEffect,
  type AttachmentReleaseLocalEffect,
  type DraftStorageDeleteEffect,
  type DraftStorageListEffect,
  type DraftStorageReadEffect,
  type DraftStorageWriteEffect,
} from "./gen/remoteagent/core/v1/attachments_pb";
import { ImageFormat } from "./gen/remoteagent/v1/event_pb";
import { ImageError } from "./imagecodec/error";
import { mimeOf } from "./imageview";
import { PartialTruncatedError, StreamingSha256 } from "./shared-file-sha256";
import { hasQuotaExceeded } from "./shared-file-store";

export interface PreparedImageOutput {
  bytes: Uint8Array;
  format: "jpeg" | "png" | "webp" | "gif";
  width: number;
  height: number;
}

export interface ImagePrepareOptions {
  original: boolean;
  maxOriginalBytes: number;
  maxDimensionPx: number;
  maxCompressedBytes: number;
  maxSourceReadBytes: number;
  jpegQualities: readonly number[];
  shrinkPercent: number;
  minDimensionPx: number;
  transparentJpegFallback: boolean;
  originalReencodeJpegQuality: number;
}

export type ImagePrepareFn = (
  blob: Blob,
  opts: ImagePrepareOptions,
) => Promise<PreparedImageOutput>;

export interface AttachmentExecutorOptions {
  store: AttachmentStore;
  onEvent: (ev: MediaEvent["event"]) => void;
  /** Optional async gate awaited before storage operations (e.g. security bootstrap). */
  ensureStorageReady?: () => Promise<void>;
  /** Optional image prepare override (used by tests / demo). */
  prepareImage?: ImagePrepareFn;
  /** Optional video duration probe override (used by tests). */
  probeVideoDurationMs?: (blob: Blob) => Promise<number | undefined>;
}

const VIDEO_PROBE_TIMEOUT_MS = 3_000;

function formatToProto(fmt: PreparedImageOutput["format"]): ImageFormat {
  switch (fmt) {
    case "jpeg": return ImageFormat.JPEG;
    case "png": return ImageFormat.PNG;
    case "webp": return ImageFormat.WEBP;
    case "gif": return ImageFormat.GIF;
  }
}

function formatToExt(fmt: PreparedImageOutput["format"]): string {
  return fmt === "jpeg" ? "jpg" : fmt;
}

async function sha256Bytes(bytes: Uint8Array): Promise<Uint8Array<ArrayBuffer>> {
  if (typeof crypto !== "undefined" && crypto.subtle?.digest) {
    return new Uint8Array(await crypto.subtle.digest("SHA-256", bytes as Uint8Array<ArrayBuffer>));
  }
  const hasher = new StreamingSha256();
  hasher.update(bytes);
  return hasher.digest() as Uint8Array<ArrayBuffer>;
}

const defaultPrepareImage: ImagePrepareFn = (blob, opts) =>
  import("./core/attachment-prepare-default").then((m) => m.prepareImageDefault(blob, opts));

interface ThumbnailOptions {
  maxDimensionPx: number;
  jpegQuality: number;
  skipBytes: number;
}

async function makeThumbnailBlob(
  prepared: PreparedImageOutput,
  opts: ThumbnailOptions,
): Promise<{ blob: Blob; ext: string }> {
  const mime = mimeOf(formatToProto(prepared.format)) || "image/jpeg";
  const fullBlob = new Blob([prepared.bytes as Uint8Array<ArrayBuffer>], { type: mime });
  if (
    (opts.skipBytes > 0 && prepared.bytes.byteLength <= opts.skipBytes) ||
    opts.maxDimensionPx <= 0 ||
    typeof createImageBitmap !== "function" ||
    (typeof OffscreenCanvas === "undefined" && typeof document === "undefined")
  ) {
    return { blob: fullBlob, ext: formatToExt(prepared.format) };
  }
  const quality = opts.jpegQuality > 0 ? opts.jpegQuality / 100 : 0.8;
  let bmp: ImageBitmap | undefined;
  try {
    bmp = await createImageBitmap(fullBlob);
    const maxDim = Math.max(bmp.width, bmp.height);
    if (maxDim <= opts.maxDimensionPx) {
      return { blob: fullBlob, ext: formatToExt(prepared.format) };
    }
    const scale = opts.maxDimensionPx / maxDim;
    const w = Math.max(1, Math.round(bmp.width * scale));
    const h = Math.max(1, Math.round(bmp.height * scale));
    if (typeof OffscreenCanvas !== "undefined") {
      const c = new OffscreenCanvas(w, h);
      const ctx = c.getContext("2d");
      if (ctx) {
        ctx.drawImage(bmp, 0, 0, w, h);
        const out = await c.convertToBlob({ type: "image/jpeg", quality });
        if (out && out.size > 0 && out.size < prepared.bytes.byteLength) {
          return { blob: out, ext: "jpg" };
        }
      }
    } else {
      const c = document.createElement("canvas");
      c.width = w;
      c.height = h;
      const ctx = c.getContext("2d");
      if (ctx) {
        ctx.drawImage(bmp, 0, 0, w, h);
        const out = await new Promise<Blob | null>((resolve) => c.toBlob(resolve, "image/jpeg", quality));
        if (out && out.size > 0 && out.size < prepared.bytes.byteLength) {
          return { blob: out, ext: "jpg" };
        }
      }
    }
  } catch {
    // Fall back to full prepared bytes as thumbnail.
  } finally {
    bmp?.close();
  }
  return { blob: fullBlob, ext: formatToExt(prepared.format) };
}

async function defaultProbeVideoDurationMs(blob: Blob): Promise<number | undefined> {
  if (typeof document === "undefined" || typeof URL === "undefined" || typeof URL.createObjectURL !== "function") {
    return undefined;
  }
  const url = URL.createObjectURL(blob);
  const video = document.createElement("video");
  video.preload = "metadata";
  video.muted = true;
  return new Promise<number | undefined>((resolve) => {
    let done = false;
    const finish = (ms?: number) => {
      if (done) return;
      done = true;
      clearTimeout(timer);
      video.onloadedmetadata = null;
      video.onerror = null;
      video.removeAttribute("src");
      try { video.load(); } catch { /* ignore */ }
      URL.revokeObjectURL(url);
      resolve(ms);
    };
    const timer = setTimeout(() => finish(undefined), VIDEO_PROBE_TIMEOUT_MS);
    video.onloadedmetadata = () => {
      const d = video.duration;
      finish(Number.isFinite(d) && d > 0 ? Math.round(d * 1000) : undefined);
    };
    video.onerror = () => finish(undefined);
    video.src = url;
  });
}

function classifySourceIOError(err: unknown): AttachmentIOErrorKind {
  if (err instanceof PartialTruncatedError) {
    return AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_CHANGED;
  }
  const name = errorName(err);
  if (name === "NotReadableError") {
    return AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_CHANGED;
  }
  if (name === "NotFoundError") {
    return AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_MISSING;
  }
  if (hasQuotaExceeded(err)) {
    return AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_STORAGE_FULL;
  }
  return AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_OTHER;
}

function classifyStorageIOError(err: unknown): { errorKind: AttachmentIOErrorKind; errorDetail: string } {
  if (hasQuotaExceeded(err)) {
    return { errorKind: AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_STORAGE_FULL, errorDetail: "" };
  }
  return { errorKind: AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_OTHER, errorDetail: errorMessage(err) };
}

function classifyPrepareError(err: unknown): {
  errorKind: AttachmentIOErrorKind;
  errorDetail: string;
  isReadingSource: boolean;
} {
  if (hasQuotaExceeded(err)) {
    return { errorKind: AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_STORAGE_FULL, errorDetail: "", isReadingSource: false };
  }
  if (err instanceof ImageError) {
    const errorKind =
      err.problem === "original_too_large"
        ? AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_ORIGINAL_TOO_LARGE
        : err.problem === "compressed_too_large"
          ? AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_COMPRESSED_TOO_LARGE
          : err.problem === "dimensions"
            ? AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_DIMENSIONS
            : AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_DECODE;
    return { errorKind, errorDetail: err.detail, isReadingSource: false };
  }
  return {
    errorKind: AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_OTHER,
    errorDetail: errorMessage(err),
    isReadingSource: false,
  };
}

/** Pure platform I/O executor for Core's 9 attachment/draft Effects (Contract §2).
 * All storage-class Effects execute strictly sequentially on a single global FIFO queue. */
export class AttachmentExecutor {
  readonly store: AttachmentStore;
  private readonly onEvent: (ev: MediaEvent["event"]) => void;
  private readonly ensureStorageReady?: () => Promise<void>;
  private readonly prepareImageFn: ImagePrepareFn;
  private readonly probeVideoDurationFn: (blob: Blob) => Promise<number | undefined>;
  private storageQueue: Promise<void> = Promise.resolve();
  private readonly activeIO = new Set<Promise<void>>();
  private writesBlocked = false;
  private blockEpoch = 0;
  private clearEpoch = 0;
  private clearedWhileBlocked = false;
  private readonly blobCache = new Map<string, Blob>();
  private readonly blobLoads = new Map<string, Promise<Blob | undefined>>();
  private readonly blobListeners = new Set<() => void>();

  constructor(opts: AttachmentExecutorOptions) {
    this.store = opts.store;
    this.onEvent = opts.onEvent;
    this.ensureStorageReady = opts.ensureStorageReady;
    this.prepareImageFn = opts.prepareImage ?? defaultPrepareImage;
    this.probeVideoDurationFn = opts.probeVideoDurationMs ?? defaultProbeVideoDurationMs;
  }

  allowWrites(): void {
    this.writesBlocked = false;
    this.clearedWhileBlocked = false;
  }

  blockWrites(): void {
    this.writesBlocked = true;
    this.blockEpoch++;
    this.clearEpoch++;
  }

  drainAndClear(blockWrites = false): Promise<void> {
    if (blockWrites) {
      this.writesBlocked = true;
      this.blockEpoch++;
    }
    this.clearEpoch++;
    if (blockWrites && this.clearedWhileBlocked) return this.storageQueue;
    if (blockWrites) this.clearedWhileBlocked = true;
    const clear = this.storageQueue.then(async () => {
      for (;;) {
        const io = [...this.activeIO];
        if (io.length === 0) break;
        await Promise.all(io);
      }
      this.clearEpoch++;
      await this.store.clearAll().catch(() => undefined);
      if (this.blobCache.size > 0) {
        this.blobCache.clear();
        this.emitBlobs();
      }
    });
    this.storageQueue = clear;
    return clear;
  }

  private enqueueStorage(work: () => Promise<void>, epoch = this.blockEpoch): Promise<void> {
    const run = async () => {
      if (epoch !== this.blockEpoch) return;
      if (this.ensureStorageReady) await this.ensureStorageReady().catch(() => undefined);
      if (epoch !== this.blockEpoch) return;
      await work();
    };
    const next = this.storageQueue.then(run, run);
    this.storageQueue = next.catch(() => undefined);
    return next;
  }

  private trackIO(work: Promise<void>) {
    const guarded = work.catch(() => undefined);
    this.activeIO.add(guarded);
    void guarded.finally(() => {
      this.activeIO.delete(guarded);
    });
  }

  /** Waits until all queued storage ops and in-flight I/O operations finish. */
  async whenIdle(): Promise<void> {
    for (;;) {
      const q = this.storageQueue;
      const io = [...this.activeIO];
      await q;
      if (io.length > 0) await Promise.all(io);
      if (this.storageQueue === q && this.activeIO.size === 0) break;
    }
  }

  subscribeBlobs(listener: () => void): () => void {
    this.blobListeners.add(listener);
    return () => this.blobListeners.delete(listener);
  }

  private emitBlobs() {
    for (const fn of this.blobListeners) fn();
  }

  cachedBlob(ref: string): Blob | undefined {
    if (!ref) return undefined;
    return this.blobCache.get(ref) ?? this.store.peekMemoryBlob(ref);
  }

  ensureBlob(ref: string): Promise<Blob | undefined> {
    if (!ref) return Promise.resolve(undefined);
    const cached = this.cachedBlob(ref);
    if (cached) return Promise.resolve(cached);
    const inflight = this.blobLoads.get(ref);
    if (inflight) return inflight;
    const epoch = this.clearEpoch;
    const job = this.store
      .getLocalBlob(ref)
      .then((blob) => {
        if (blob && this.clearEpoch === epoch) {
          this.blobCache.set(ref, blob);
          this.emitBlobs();
        }
        return this.clearEpoch === epoch ? blob : undefined;
      })
      .catch(() => undefined)
      .finally(() => {
        this.blobLoads.delete(ref);
      });
    this.blobLoads.set(ref, job);
    return job;
  }

  /** Synchronously stages a user-picked/dropped/pasted Blob and returns its opaque source_ref. */
  stagePickedBlob(blob: Blob): string {
    const ref = this.store.stageBlob(blob, { mimeType: blob.type });
    this.blobCache.set(ref, blob);
    return ref;
  }

  // --- Global FIFO storage-class Effects (Contract §0.3 & §2.4-2.6) ---

  handleDraftStorageList(eff: DraftStorageListEffect) {
    if (this.writesBlocked) return;
    void this.enqueueStorage(async () => {
      let ev: MediaEvent["event"];
      try {
        const { entries, localRefs } = await this.store.list();
        ev = {
          case: "draftStorageListed",
          value: create(DraftStorageListedEventSchema, {
            opId: eff.opId,
            entries: entries.map((e) =>
              create(DraftStorageEntrySchema, {
                bucket: e.bucket,
                key: e.key,
                data: e.data as Uint8Array<ArrayBuffer>,
                corrupt: e.corrupt,
              }),
            ),
            localRefs,
          }),
        };
      } catch (err) {
        const io = classifyStorageIOError(err);
        ev = {
          case: "draftStorageListed",
          value: create(DraftStorageListedEventSchema, {
            opId: eff.opId,
            errorKind: io.errorKind,
            errorDetail: io.errorDetail,
          }),
        };
      }
      this.onEvent(ev);
    });
  }

  handleDraftStorageRead(eff: DraftStorageReadEffect) {
    if (this.writesBlocked) return;
    void this.enqueueStorage(async () => {
      let ev: MediaEvent["event"];
      try {
        const res = await this.store.read(eff.bucket, eff.key);
        if (res.corrupt) {
          ev = {
            case: "draftStorageReadResult",
            value: create(DraftStorageReadResultEventSchema, {
              opId: eff.opId,
              bucket: eff.bucket,
              key: eff.key,
              found: false,
              errorKind: AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_CORRUPT_STORE,
            }),
          };
        } else {
          ev = {
            case: "draftStorageReadResult",
            value: create(DraftStorageReadResultEventSchema, {
              opId: eff.opId,
              bucket: eff.bucket,
              key: eff.key,
              found: res.found,
              data: (res.data ?? new Uint8Array()) as Uint8Array<ArrayBuffer>,
            }),
          };
        }
      } catch (err) {
        const io = classifyStorageIOError(err);
        ev = {
          case: "draftStorageReadResult",
          value: create(DraftStorageReadResultEventSchema, {
            opId: eff.opId,
            bucket: eff.bucket,
            key: eff.key,
            found: false,
            errorKind: io.errorKind,
            errorDetail: io.errorDetail,
          }),
        };
      }
      this.onEvent(ev);
    });
  }

  handleDraftStorageWrite(eff: DraftStorageWriteEffect) {
    if (this.writesBlocked) return;
    void this.enqueueStorage(async () => {
      let ev: MediaEvent["event"];
      try {
        await this.store.write(eff.bucket, eff.key, eff.data, eff.referencedRefs);
        ev = {
          case: "draftStorageWriteResult",
          value: create(DraftStorageWriteResultEventSchema, {
            opId: eff.opId,
            bucket: eff.bucket,
            key: eff.key,
            ok: true,
          }),
        };
      } catch (err) {
        const io = classifyStorageIOError(err);
        ev = {
          case: "draftStorageWriteResult",
          value: create(DraftStorageWriteResultEventSchema, {
            opId: eff.opId,
            bucket: eff.bucket,
            key: eff.key,
            ok: false,
            errorKind: io.errorKind,
            errorDetail: io.errorDetail,
          }),
        };
      }
      this.onEvent(ev);
    });
  }

  handleDraftStorageDelete(eff: DraftStorageDeleteEffect) {
    if (this.writesBlocked) return;
    void this.enqueueStorage(async () => {
      await this.store.delete(eff.bucket, eff.key).catch(() => undefined);
    });
  }

  handleDraftStorageClearAll() {
    if (this.writesBlocked) {
      void this.drainAndClear(true);
      return;
    }
    this.clearEpoch++;
    void this.enqueueStorage(async () => {
      for (;;) {
        const io = [...this.activeIO];
        if (io.length === 0) break;
        await Promise.all(io);
      }
      this.clearEpoch++;
      await this.store.clearAll().catch(() => undefined);
      if (this.blobCache.size > 0) {
        this.blobCache.clear();
        this.emitBlobs();
      }
    });
  }

  handleReleaseLocal(eff: AttachmentReleaseLocalEffect) {
    if (this.writesBlocked) return;
    void this.enqueueStorage(async () => {
      if (!eff.refs.length) return;
      await this.store.deleteLocalRefs(eff.refs).catch(() => undefined);
      let removed = false;
      for (const ref of eff.refs) {
        if (this.blobCache.delete(ref)) removed = true;
      }
      if (removed) this.emitBlobs();
    });
  }

  // --- Prepare / Hash / ReadChunk Effects (Contract §2.1-2.3) ---

  handlePrepareImage(eff: AttachmentPrepareImageEffect) {
    if (this.writesBlocked) return;
    const epoch = this.clearEpoch;
    const work = (async () => {
      const base = {
        opId: eff.opId,
        scope: eff.scope,
        outboxRequestId: eff.outboxRequestId,
        itemId: eff.itemId,
      };
      let preparedRef = "";
      let thumbRef = "";
      let ev: MediaEvent["event"];
      try {
        const source = await this.store.getLocalBlob(eff.sourceRef);
        if (this.clearEpoch !== epoch) {
          ev = {
            case: "attachmentPrepareImageResult",
            value: create(AttachmentPrepareImageResultEventSchema, {
              ...base,
              ok: false,
              errorKind: AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_OTHER,
              errorDetail: "cleared",
            }),
          };
        } else if (!source) {
          ev = {
            case: "attachmentPrepareImageResult",
            value: create(AttachmentPrepareImageResultEventSchema, {
              ...base,
              ok: false,
              errorKind: AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_MISSING,
              isReadingSource: true,
            }),
          };
        } else {
          const prepared = await this.prepareImageFn(source, {
            original: eff.original,
            maxOriginalBytes: Number(eff.maxOriginalBytes),
            maxDimensionPx: eff.maxDimensionPx,
            maxCompressedBytes: Number(eff.maxCompressedBytes),
            maxSourceReadBytes: Number(eff.maxSourceReadBytes),
            jpegQualities: eff.jpegQualities,
            shrinkPercent: eff.shrinkPercent,
            minDimensionPx: eff.minDimensionPx,
            transparentJpegFallback: eff.transparentJpegFallback,
            originalReencodeJpegQuality: eff.originalReencodeJpegQuality,
          });
          if (this.clearEpoch !== epoch) {
            ev = {
              case: "attachmentPrepareImageResult",
              value: create(AttachmentPrepareImageResultEventSchema, {
                ...base,
                ok: false,
                errorKind: AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_OTHER,
                errorDetail: "cleared",
              }),
            };
          } else {
            const protoFmt = formatToProto(prepared.format);
            const mime = mimeOf(protoFmt) || "image/jpeg";
            const sha256 = await sha256Bytes(prepared.bytes);
            const preparedBlob = new Blob([prepared.bytes as Uint8Array<ArrayBuffer>], { type: mime });
            preparedRef = await this.store.putLocalBlob(preparedBlob, {
              mimeType: mime,
              ext: formatToExt(prepared.format),
            });
            if (this.clearEpoch !== epoch) {
              await this.store.deleteLocalRefs([preparedRef]).catch(() => undefined);
              preparedRef = "";
              ev = {
                case: "attachmentPrepareImageResult",
                value: create(AttachmentPrepareImageResultEventSchema, {
                  ...base,
                  ok: false,
                  errorKind: AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_OTHER,
                  errorDetail: "cleared",
                }),
              };
            } else {
              const thumb = await makeThumbnailBlob(prepared, {
                maxDimensionPx: eff.thumbnailMaxDimensionPx,
                jpegQuality: eff.thumbnailJpegQuality,
                skipBytes: Number(eff.thumbnailSkipBytes),
              });
              thumbRef = await this.store.putLocalBlob(thumb.blob, {
                mimeType: thumb.blob.type || mime,
                ext: thumb.ext,
              });
              if (this.clearEpoch !== epoch) {
                await this.store.deleteLocalRefs([preparedRef, thumbRef]).catch(() => undefined);
                preparedRef = "";
                thumbRef = "";
                ev = {
                  case: "attachmentPrepareImageResult",
                  value: create(AttachmentPrepareImageResultEventSchema, {
                    ...base,
                    ok: false,
                    errorKind: AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_OTHER,
                    errorDetail: "cleared",
                  }),
                };
              } else {
                if (!this.store.hasPersistedPreparedImages) {
                  this.blobCache.set(preparedRef, preparedBlob);
                }
                this.blobCache.set(thumbRef, thumb.blob);
                this.emitBlobs();
                ev = {
                  case: "attachmentPrepareImageResult",
                  value: create(AttachmentPrepareImageResultEventSchema, {
                    ...base,
                    ok: true,
                    preparedRef,
                    thumbRef,
                    format: protoFmt,
                    width: prepared.width,
                    height: prepared.height,
                    sizeBytes: BigInt(prepared.bytes.byteLength),
                    sha256,
                  }),
                };
              }
            }
          }
        }
      } catch (err) {
        const cleanup = [preparedRef, thumbRef].filter(Boolean);
        if (cleanup.length > 0) {
          await this.store.deleteLocalRefs(cleanup).catch(() => undefined);
        }
        const c = classifyPrepareError(err);
        ev = {
          case: "attachmentPrepareImageResult",
          value: create(AttachmentPrepareImageResultEventSchema, {
            ...base,
            ok: false,
            errorKind: c.errorKind,
            errorDetail: c.errorDetail,
            isReadingSource: c.isReadingSource,
          }),
        };
      }
      this.onEvent(ev);
    })();
    this.trackIO(work);
  }

  handleHashFile(eff: AttachmentHashFileEffect) {
    if (this.writesBlocked) return;
    const work = (async () => {
      const base = {
        opId: eff.opId,
        scope: eff.scope,
        outboxRequestId: eff.outboxRequestId,
        itemId: eff.itemId,
      };
      let ev: MediaEvent["event"];
      try {
        const hashed = await this.store.hashLocalBlob(eff.sourceRef, Number(eff.maxBytes));
        if (hashed.kind === "missing") {
          ev = {
            case: "attachmentHashFileResult",
            value: create(AttachmentHashFileResultEventSchema, {
              ...base,
              ok: false,
              errorKind: AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_MISSING,
            }),
          };
        } else if (hashed.kind === "too_large") {
          ev = {
            case: "attachmentHashFileResult",
            value: create(AttachmentHashFileResultEventSchema, {
              ...base,
              ok: false,
              sizeBytes: BigInt(hashed.sizeBytes),
              errorKind: AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_FILE_TOO_LARGE,
            }),
          };
        } else if (hashed.kind === "changed") {
          ev = {
            case: "attachmentHashFileResult",
            value: create(AttachmentHashFileResultEventSchema, {
              ...base,
              ok: false,
              errorKind: AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_CHANGED,
            }),
          };
        } else {
          let hasDuration = false;
          let durationMs = 0n;
          if (eff.isVideo) {
            const source = await this.store.getLocalBlob(eff.sourceRef);
            const ms = source ? await this.probeVideoDurationFn(source).catch(() => undefined) : undefined;
            if (ms !== undefined && Number.isFinite(ms) && ms > 0) {
              hasDuration = true;
              durationMs = BigInt(Math.round(ms));
            }
          }
          ev = {
            case: "attachmentHashFileResult",
            value: create(AttachmentHashFileResultEventSchema, {
              ...base,
              ok: true,
              sizeBytes: BigInt(hashed.sizeBytes),
              sha256: hashed.sha256,
              hasDuration,
              durationMs,
            }),
          };
        }
      } catch (err) {
        ev = {
          case: "attachmentHashFileResult",
          value: create(AttachmentHashFileResultEventSchema, {
            ...base,
            ok: false,
            errorKind: classifySourceIOError(err),
            errorDetail: errorMessage(err),
          }),
        };
      }
      this.onEvent(ev);
    })();
    this.trackIO(work);
  }

  handleReadChunk(eff: AttachmentReadChunkEffect) {
    if (this.writesBlocked) return;
    const work = (async () => {
      const base = {
        opId: eff.opId,
        scope: eff.scope,
        outboxRequestId: eff.outboxRequestId,
        itemId: eff.itemId,
        offset: eff.offset,
      };
      const ref = eff.kind === AttachmentItemKind.IMAGE ? eff.preparedRef : eff.sourceRef;
      let ev: MediaEvent["event"];
      if (!ref) {
        ev = {
          case: "attachmentReadChunkResult",
          value: create(AttachmentReadChunkResultEventSchema, {
            ...base,
            ok: false,
            errorKind: AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_MISSING,
          }),
        };
      } else {
        try {
          const res = await this.store.readLocalSlice(
            ref,
            Number(eff.offset),
            eff.length,
            Number(eff.expectedSizeBytes),
          );
          if (res.kind === "missing") {
            ev = {
              case: "attachmentReadChunkResult",
              value: create(AttachmentReadChunkResultEventSchema, {
                ...base,
                ok: false,
                errorKind: AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_MISSING,
              }),
            };
          } else if (res.kind === "changed") {
            ev = {
              case: "attachmentReadChunkResult",
              value: create(AttachmentReadChunkResultEventSchema, {
                ...base,
                ok: false,
                errorKind: AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_CHANGED,
              }),
            };
          } else {
            ev = {
              case: "attachmentReadChunkResult",
              value: create(AttachmentReadChunkResultEventSchema, {
                ...base,
                ok: true,
                data: res.data as Uint8Array<ArrayBuffer>,
              }),
            };
          }
        } catch (err) {
          ev = {
            case: "attachmentReadChunkResult",
            value: create(AttachmentReadChunkResultEventSchema, {
              ...base,
              ok: false,
              errorKind: classifySourceIOError(err),
              errorDetail: errorMessage(err),
            }),
          };
        }
      }
      this.onEvent(ev);
    })();
    this.trackIO(work);
  }
}
