import { create } from "@bufbuild/protobuf";
import { AttachmentExecutor, type ImagePrepareFn } from "../attachment-executor";
import type {
  AttachmentStore,
  HashLocalBlobResult,
  ReadDraftRecordResult,
  ReadLocalSliceResult,
  StoredDraftEntry,
} from "../attachment-store";
import { newRequestID } from "../crypto";
import * as l10n from "../i18n";
import { SharedFileExecutor, WEB_LOCAL_CACHE_MAX_BYTES } from "../shared-files";
import { sharedFileStore, type SharedFileStore } from "../shared-file-store";
import type { Remote } from "../remote";
import type { CoreHost } from "./host";
import {
  registerActiveAttachmentClearer,
  registerActiveCacheWriteBlocker,
  registerActiveSharedFileClearer,
} from "./security-store-v4";
import {
  SessionWatchEventSchema,
  type MediaEffect,
} from "../gen/remoteagent/core/v1/app_pb";
import {
  AttachmentCandidateInputSchema,
  AttachmentConfigEventSchema,
  DraftAddItemsActionSchema,
  DraftAppendTextActionSchema,
  DraftClearAllActionSchema,
  DraftForgetSessionActionSchema,
  DraftOpenActionSchema,
  DraftPickedItemSchema,
  DraftReleaseSlotsActionSchema,
  DraftReserveSlotsActionSchema,
  DraftScopeKind,
  DraftScopeSchema,
  DraftSetTextActionSchema,
  DraftStorageBucket,
  type DraftScope,
} from "../gen/remoteagent/core/v1/attachments_pb";
import {
  SessionFetchImageActionSchema,
  SessionImageLoadStatus,
  type SessionImageLoadedEffect,
} from "../gen/remoteagent/core/v1/relay_pipe_pb";
import {
  SharedFileFailureKind,
  type SessionRestoreComposerEffect,
} from "../gen/remoteagent/core/v1/session_view_pb";
import {
  SharedFileClearAllActionSchema,
  SharedFileConfigEventSchema,
} from "../gen/remoteagent/core/v1/shared_files_pb";

export interface DraftCandidateEntry {
  file?: Blob;
  name: string;
  mimeType: string;
  sizeBytes: number;
  isDirectory?: boolean;
}

export function draftScopeKey(scope: Pick<DraftScope, "kind" | "id">): string {
  return `${scope.kind}:${scope.id}`;
}

export function sessionDraftScope(sessionId: string): DraftScope {
  return create(DraftScopeSchema, { kind: DraftScopeKind.SESSION, id: sessionId });
}

export function newSessionDraftScope(projectKey: string): DraftScope {
  return create(DraftScopeSchema, { kind: DraftScopeKind.NEW_SESSION, id: projectKey });
}

function parseDraftStorageKeyToScope(key: string): DraftScope | undefined {
  if (key.startsWith("session:") && key.length > "session:".length) {
    return sessionDraftScope(key.slice("session:".length));
  }
  if (key.startsWith("new:") && key.length > "new:".length) {
    return newSessionDraftScope(key.slice("new:".length));
  }
  return undefined;
}

interface HostMediaInitOptions {
  remote?: Remote;
  sharedFileStore?: SharedFileStore;
  onDeliverLargeSharedFile?: (blob: Blob, displayName: string) => void;
  attachmentStore?: AttachmentStore;
  prepareImage?: ImagePrepareFn;
  probeVideoDurationMs?: (blob: Blob) => Promise<number | undefined>;
}

/**
 * Defers loading the full attachment-store (OPFS + AES-GCM + SHA-256) chunk
 * out of first-paint until storage is actually probed or accessed.
 */
export class LazyAttachmentStore implements AttachmentStore {
  private real?: AttachmentStore;
  private loading?: Promise<AttachmentStore>;
  private readonly staged = new Map<string, Blob>();
  private _onOpfsDegraded?: () => void;
  private gen = 0;
  private disposed = false;

  constructor(private readonly getRemote: () => Remote | undefined) {}

  reset(): void {
    this.gen++;
    const prev = this.real;
    this.real = undefined;
    this.loading = undefined;
    this.staged.clear();
    prev?.releaseStorageLock?.();
  }

  dispose(): void {
    this.disposed = true;
    this.reset();
  }

  get hasPersistedPreparedImages(): boolean {
    return this.real?.hasPersistedPreparedImages ?? false;
  }

  get storageOwned(): boolean {
    return this.real ? this.real.storageOwned : true;
  }

  get onOpfsDegraded(): (() => void) | undefined {
    return this._onOpfsDegraded;
  }

  set onOpfsDegraded(fn: (() => void) | undefined) {
    this._onOpfsDegraded = fn;
    if (this.real) this.real.onOpfsDegraded = fn;
  }

  private loadReal(): Promise<AttachmentStore> {
    if (this.disposed) {
      return import("../attachment-store").then((mod) => new mod.MemoryAttachmentStore());
    }
    if (this.real) return Promise.resolve(this.real);
    if (!this.loading) {
      const gen = this.gen;
      const p = (async () => {
        const remote = this.getRemote();
        let store: AttachmentStore;
        if (remote?.attachmentStore) {
          store = remote.attachmentStore;
        } else {
          const mod = await import("../attachment-store");
          if (this.disposed) {
            return new mod.MemoryAttachmentStore();
          }
          store = remote ? new mod.WebAttachmentStore(remote.account) : new mod.MemoryAttachmentStore();
        }
        if (this.disposed) {
          store.releaseStorageLock?.();
          return store;
        }
        if (this.gen !== gen) {
          store.releaseStorageLock?.();
          return this.loadReal();
        }
        if (store.adoptStagedBlob) {
          for (const [ref, blob] of this.staged.entries()) {
            store.adoptStagedBlob(ref, blob);
          }
          this.staged.clear();
        }
        store.onOpfsDegraded = this._onOpfsDegraded;
        this.real = store;
        return store;
      })().catch((err) => {
        if (this.loading === p) this.loading = undefined;
        throw err;
      });
      this.loading = p;
    }
    return this.loading;
  }

  async acquireStorageLock(): Promise<boolean> {
    if (this.disposed) return false;
    const gen = this.gen;
    const store = await this.loadReal();
    if (this.disposed || this.gen !== gen) {
      return false;
    }
    const owned = store.acquireStorageLock ? await store.acquireStorageLock() : true;
    if (this.disposed || this.gen !== gen) {
      store.releaseStorageLock?.();
      return false;
    }
    return owned;
  }

  releaseStorageLock(): void {
    this.real?.releaseStorageLock?.();
  }

  async probe(): Promise<boolean> {
    return (await this.loadReal()).probe();
  }

  stageBlob(blob: Blob | Uint8Array, opts?: { mimeType?: string; ext?: string }): string {
    if (this.real) return this.real.stageBlob(blob, opts);
    const wrapped = blob instanceof Blob ? blob : new Blob([blob as BlobPart], { type: opts?.mimeType ?? "application/octet-stream" });
    const rawExt = (opts?.ext ?? "").toLowerCase().replace(/[^a-z0-9]/g, "");
    const mime = (opts?.mimeType ?? wrapped.type).toLowerCase().split(";")[0].trim();
    const mimeExt =
      mime === "image/jpeg" ? "jpg"
      : mime === "image/png" ? "png"
      : mime === "image/webp" ? "webp"
      : mime === "image/gif" ? "gif"
      : mime === "video/mp4" ? "mp4"
      : mime === "video/quicktime" ? "mov"
      : mime === "video/webm" ? "webm"
      : mime === "video/x-m4v" ? "m4v"
      : "";
    const ext = rawExt && rawExt.length <= 8 ? `.${rawExt}` : mimeExt ? `.${mimeExt}` : "";
    const ref = `mem-${newRequestID()}${ext}`;
    this.staged.set(ref, wrapped);
    return ref;
  }

  async putLocalBlob(blob: Blob | Uint8Array, opts?: { mimeType?: string; ext?: string }): Promise<string> {
    return (await this.loadReal()).putLocalBlob(blob, opts);
  }

  async getLocalBlob(ref: string): Promise<Blob | undefined> {
    const local = this.staged.get(ref);
    if (local) return local;
    return (await this.loadReal()).getLocalBlob(ref);
  }

  peekMemoryBlob(ref: string): Blob | undefined {
    return this.staged.get(ref) ?? this.real?.peekMemoryBlob(ref);
  }

  async hashLocalBlob(ref: string, maxBytes: number): Promise<HashLocalBlobResult> {
    const local = this.staged.get(ref);
    const store = await this.loadReal();
    if (!local) return store.hashLocalBlob(ref, maxBytes);
    const forwardedRef = store.stageBlob(local, { mimeType: local.type });
    try {
      return await store.hashLocalBlob(forwardedRef, maxBytes);
    } finally {
      await store.deleteLocalRefs([forwardedRef]).catch(() => undefined);
    }
  }

  async readLocalSlice(ref: string, offset: number, length: number, expectedSize: number): Promise<ReadLocalSliceResult> {
    const local = this.staged.get(ref);
    if (!local) return (await this.loadReal()).readLocalSlice(ref, offset, length, expectedSize);
    if (local.size !== expectedSize) return { kind: "changed" };
    const end = Math.min(offset + length, local.size);
    return { kind: "ok", data: new Uint8Array(await local.slice(offset, end).arrayBuffer()) };
  }

  async deleteLocalRefs(refs: readonly string[]): Promise<void> {
    const rest: string[] = [];
    for (const ref of refs) {
      if (!this.staged.delete(ref)) rest.push(ref);
    }
    if (rest.length === 0) return;
    const gen = this.gen;
    const store = this.real ?? (this.loading ? await this.loading.catch(() => undefined) : undefined);
    if (store && this.gen === gen) await store.deleteLocalRefs(rest);
  }

  async list(): Promise<{ entries: StoredDraftEntry[]; localRefs: string[] }> {
    const res = await (await this.loadReal()).list();
    if (this.staged.size === 0) return res;
    const merged = new Set(res.localRefs);
    for (const ref of this.staged.keys()) merged.add(ref);
    return { entries: res.entries, localRefs: [...merged] };
  }

  async read(bucket: DraftStorageBucket, key: string): Promise<ReadDraftRecordResult> {
    return (await this.loadReal()).read(bucket, key);
  }

  async write(bucket: DraftStorageBucket, key: string, data: Uint8Array, referencedRefs?: readonly string[]): Promise<void> {
    return (await this.loadReal()).write(bucket, key, data, referencedRefs);
  }

  async delete(bucket: DraftStorageBucket, key: string): Promise<void> {
    return (await this.loadReal()).delete(bucket, key);
  }

  async clearAll(): Promise<void> {
    this.staged.clear();
    if (this.real || this.loading) {
      await (await this.loadReal()).clearAll();
    }
  }
}

/**
 * Owns draft storage, attachment image transcoding & chunk reads, shared-file
 * download persistence, session image loading, and session watch/composer restore state.
 */
export class HostMediaBridge {
  readonly sharedFiles: SharedFileExecutor;
  readonly attachments: AttachmentExecutor;
  private readonly lazyAttachmentStore?: LazyAttachmentStore;
  private attachmentConfigured = false;
  private detachGen = 0;
  private pendingDetachReset: Promise<void> = Promise.resolve();
  private readonly knownDraftScopes = new Map<string, DraftScope>();
  private readonly watchCounts = new Map<string, number>();
  private readonly restoreComposerListeners = new Map<string, Set<(eff: SessionRestoreComposerEffect) => void>>();
  private nextImageFetchOpId = 1n;
  private readonly imageFetchWaiters = new Map<
    bigint,
    { resolve: (eff: SessionImageLoadedEffect) => void; reject: (err: Error) => void }
  >();
  private writesBlocked = false;
  private unregisterSharedFileClearer?: () => void;
  private unregisterAttachmentClearer?: () => void;
  private unregisterCacheWriteBlocker?: () => void;

  constructor(
    private readonly host: CoreHost,
    opts: HostMediaInitOptions,
  ) {
    this.sharedFiles = new SharedFileExecutor({
      store: opts.sharedFileStore ?? opts.remote?.sharedFileStore ?? sharedFileStore,
      onEvent: (event) => {
        if (!this.host.isClosed) this.host.dispatchMedia(event);
      },
      onDeliverOnly: opts.onDeliverLargeSharedFile,
    });
    let attStore: AttachmentStore;
    if (opts.attachmentStore) {
      attStore = opts.attachmentStore;
    } else if (opts.remote?.attachmentStore) {
      attStore = opts.remote.attachmentStore;
    } else {
      this.lazyAttachmentStore = new LazyAttachmentStore(() => (this.host.isClosed ? undefined : this.host.remote));
      attStore = this.lazyAttachmentStore;
    }
    attStore.onOpfsDegraded = () => this.onAttachmentStorageDegraded();
    const initialRemote = opts.remote;
    this.attachments = new AttachmentExecutor({
      store: attStore,
      onEvent: (event) => {
        if (this.host.isClosed) return;
        if (event.case === "draftStorageListed") {
          for (const entry of event.value.entries) {
            if (entry.bucket === DraftStorageBucket.DRAFT && !entry.corrupt) {
              const scope = parseDraftStorageKeyToScope(entry.key);
              if (scope) this.knownDraftScopes.set(draftScopeKey(scope), scope);
            }
          }
        }
        this.host.dispatchMedia(event);
      },
      ensureStorageReady: () => this.host.storage.ensureSecurityBootstrapped(),
      prepareImage: opts.prepareImage ?? (initialRemote ? (blob, pOpts) => {
        if (initialRemote.prepareImageOverride) return initialRemote.prepareImageOverride(blob, pOpts);
        return import("./attachment-prepare-default").then((m) => m.prepareImageDefault(blob, pOpts));
      } : undefined),
      probeVideoDurationMs: opts.probeVideoDurationMs,
    });
    this.unregisterSharedFileClearer = registerActiveSharedFileClearer(() => this.sharedFileClearAllAndWait());
    this.unregisterAttachmentClearer = registerActiveAttachmentClearer(() => this.draftClearAllAndWait());
    this.unregisterCacheWriteBlocker = registerActiveCacheWriteBlocker(() => this.blockCacheWrites());
  }

  allowCacheWrites(): void {
    this.writesBlocked = false;
    this.sharedFiles.allowWrites();
    this.attachments.allowWrites();
  }

  blockCacheWrites(): void {
    this.writesBlocked = true;
    this.sharedFiles.blockWrites();
    this.attachments.blockWrites();
  }

  drainAndClearCaches(blockWrites = true): Promise<void> {
    if (blockWrites) this.writesBlocked = true;
    return Promise.all([
      this.sharedFiles.drainAndClear(blockWrites),
      this.attachments.drainAndClear(blockWrites),
    ]).then(() => undefined);
  }

  get watchedSessionCount(): number {
    return this.watchCounts.size;
  }

  ensureAttachmentConfigured(): void {
    if (this.host.isClosed || this.attachmentConfigured) return;
    this.attachmentConfigured = true;
    const owned = this.attachments.store.storageOwned;
    this.host.dispatchMedia({
      case: "attachmentConfig",
      value: create(AttachmentConfigEventSchema, {
        persistDrafts: owned,
        persistOutbox: owned,
        scanStorage: owned,
        hasPersistedPreparedImages: owned && this.attachments.store.hasPersistedPreparedImages,
        storageLockedByOther: !owned,
      }),
    });
  }

  emitSharedFileConfig(): void {
    this.host.dispatchMedia({
      case: "sharedFileConfig",
      value: create(SharedFileConfigEventSchema, {
        localCacheMaxBytes: WEB_LOCAL_CACHE_MAX_BYTES,
        storageFullKind: SharedFileFailureKind.BROWSER_STORAGE_FULL,
        scanLocal: true,
      }),
    });
  }

  private onAttachmentStorageDegraded(): void {
    if (this.host.isClosed || !this.attachmentConfigured) return;
    const owned = this.attachments.store.storageOwned;
    this.host.dispatchMedia({
      case: "attachmentConfig",
      value: create(AttachmentConfigEventSchema, {
        persistDrafts: owned,
        persistOutbox: owned,
        scanStorage: false,
        hasPersistedPreparedImages: false,
        storageLockedByOther: !owned,
      }),
    });
  }

  async acquireAndProbeStorage(): Promise<void> {
    let pending = this.pendingDetachReset;
    for (;;) {
      await pending;
      if (this.host.isClosed) return;
      if (this.pendingDetachReset === pending) break;
      pending = this.pendingDetachReset;
    }
    const gen = this.detachGen;
    const owned = await (this.attachments.store.acquireStorageLock?.() ?? Promise.resolve(true)).catch(() => true);
    if (this.host.isClosed || gen !== this.detachGen) return;
    if (owned) {
      await this.attachments.store.probe().catch(() => false);
      if (this.host.isClosed || gen !== this.detachGen) return;
    }
    this.ensureAttachmentConfigured();
  }

  rejectImageWaiters(): void {
    for (const w of this.imageFetchWaiters.values()) {
      w.reject(new Error(l10n.t("errors.terminal_connection_canceled")));
    }
    this.imageFetchWaiters.clear();
  }

  resetAttachmentStore(): void {
    this.detachGen++;
    this.attachmentConfigured = false;
    if (this.lazyAttachmentStore) {
      this.lazyAttachmentStore.reset();
    } else {
      this.attachments.store.releaseStorageLock?.();
    }
  }

  resetOnDetach(): void {
    this.detachGen++;
    this.rejectImageWaiters();
    this.attachmentConfigured = false;
    this.knownDraftScopes.clear();
    this.watchCounts.clear();
    const drain = this.drainAndClearCaches(true);
    const reset = this.pendingDetachReset
      .then(() => drain)
      .finally(() => {
        if (this.lazyAttachmentStore) {
          this.lazyAttachmentStore.reset();
        } else {
          this.attachments.store.releaseStorageLock?.();
        }
      });
    this.pendingDetachReset = reset.catch(() => undefined);
  }

  dispose(): void {
    this.detachGen++;
    this.blockCacheWrites();
    this.unregisterSharedFileClearer?.();
    this.unregisterSharedFileClearer = undefined;
    this.unregisterAttachmentClearer?.();
    this.unregisterAttachmentClearer = undefined;
    this.unregisterCacheWriteBlocker?.();
    this.unregisterCacheWriteBlocker = undefined;
    this.sharedFiles.setAutoOpenHandler(undefined);
    this.knownDraftScopes.clear();
    this.watchCounts.clear();
    this.restoreComposerListeners.clear();
    this.rejectImageWaiters();
    if (this.lazyAttachmentStore) {
      this.lazyAttachmentStore.dispose();
    } else {
      this.attachments.store.releaseStorageLock?.();
    }
  }

  fetchSessionImage(
    sessionId: string,
    imageId: string,
    machineId = "",
    cachedEnvelope?: Uint8Array<ArrayBuffer>,
    shellOutcome?: { status: SessionImageLoadStatus; errorCode?: string; errorReason?: string },
  ): Promise<SessionImageLoadedEffect> {
    if (this.host.isClosed) return Promise.reject(new Error(l10n.t("errors.terminal_connection_canceled")));
    const opId = this.nextImageFetchOpId++;
    return new Promise<SessionImageLoadedEffect>((resolve, reject) => {
      this.imageFetchWaiters.set(opId, { resolve, reject });
      this.host.dispatchMedia({
        case: "sessionFetchImage",
        value: create(SessionFetchImageActionSchema, {
          opId,
          sessionId,
          imageId,
          machineId,
          ...(cachedEnvelope ? { cachedEnvelope } : {}),
          ...(shellOutcome
            ? {
                shellStatus: shellOutcome.status,
                shellErrorCode: shellOutcome.errorCode ?? "",
                shellErrorReason: shellOutcome.errorReason ?? "",
              }
            : {}),
        }),
      });
    });
  }

  async sharedFileClearAllAndWait(): Promise<void> {
    if (!this.host.isClosed) {
      this.host.dispatchMedia({ case: "sharedFileClearAll", value: create(SharedFileClearAllActionSchema) });
    } else {
      await this.sharedFiles.drainAndClear(this.writesBlocked);
    }
    await this.sharedFiles.whenIdle();
  }

  // --- Attachment & Draft State ---

  private trackDraftScope(scope: DraftScope): void {
    if (scope.id) this.knownDraftScopes.set(draftScopeKey(scope), scope);
  }

  draftOpen(scope: DraftScope, machineId = ""): void {
    if (!scope.id) return;
    this.ensureAttachmentConfigured();
    this.trackDraftScope(scope);
    this.host.dispatchMedia({ case: "draftOpen", value: create(DraftOpenActionSchema, { scope, machineId }) });
  }

  draftSetText(scope: DraftScope, text: string): void {
    if (!scope.id) return;
    this.ensureAttachmentConfigured();
    this.trackDraftScope(scope);
    this.host.dispatchMedia({ case: "draftSetText", value: create(DraftSetTextActionSchema, { scope, text }) });
  }

  draftFlush(scope?: DraftScope): void {
    if (!this.attachmentConfigured) return;
    this.host.dispatchMedia({ case: "draftSetText", value: create(DraftSetTextActionSchema, scope ? { scope, flushOnly: true } : { flushOnly: true }) });
  }

  stageAndAddDraftItems(
    scope: DraftScope,
    entries: readonly DraftCandidateEntry[],
    forceFile: boolean,
  ): void {
    if (!scope.id || !entries.length) return;
    this.ensureAttachmentConfigured();
    this.trackDraftScope(scope);
    const reservationId = newRequestID();
    let imageSlots = 0;
    let fileSlots = 0;
    for (const entry of entries) {
      if (entry.isDirectory) continue;
      if (!forceFile && entry.mimeType.toLowerCase().startsWith("image/")) imageSlots++;
      else fileSlots++;
    }
    const reserved = imageSlots > 0 || fileSlots > 0;
    if (reserved) {
      this.host.dispatchMedia({
        case: "draftReserveSlots",
        value: create(DraftReserveSlotsActionSchema, { scope, reservationId, imageSlots, fileSlots }),
      });
    }
    const stagedRefs: string[] = [];
    try {
      const items = entries.map((entry) => {
        const sourceRef = !entry.isDirectory && entry.file ? this.attachments.stagePickedBlob(entry.file) : "";
        if (sourceRef) stagedRefs.push(sourceRef);
        return create(DraftPickedItemSchema, {
          candidate: create(AttachmentCandidateInputSchema, {
            name: entry.name,
            mimeType: entry.mimeType,
            sizeBytes: BigInt(Math.max(0, Math.floor(entry.sizeBytes))),
            sizeUnknown: false,
            isDirectory: !!entry.isDirectory,
            forceFile,
          }),
          sourceRef,
          thumbRef: "",
          hasOriginalSource: !!sourceRef,
          hasDuration: false,
          durationMs: 0n,
        });
      });
      this.host.dispatchMedia({
        case: "draftAddItems",
        value: create(DraftAddItemsActionSchema, {
          scope,
          reservationId: reserved ? reservationId : "",
          items,
        }),
      });
    } catch (err) {
      if (reserved) {
        this.host.dispatchMedia({
          case: "draftReleaseSlots",
          value: create(DraftReleaseSlotsActionSchema, { scope, reservationId }),
        });
      }
      if (stagedRefs.length > 0) void this.attachments.store.deleteLocalRefs(stagedRefs).catch(() => undefined);
      throw err;
    }
  }

  draftForgetSession(sessionId: string): void {
    if (!sessionId) return;
    this.ensureAttachmentConfigured();
    this.knownDraftScopes.delete(draftScopeKey(sessionDraftScope(sessionId)));
    this.host.dispatchMedia({ case: "draftForgetSession", value: create(DraftForgetSessionActionSchema, { sessionId }) });
  }

  async draftClearAllAndWait(): Promise<void> {
    if (!this.host.isClosed) {
      if (!this.writesBlocked) this.ensureAttachmentConfigured();
      this.knownDraftScopes.clear();
      this.host.dispatchMedia({ case: "draftClearAll", value: create(DraftClearAllActionSchema, {}) });
    } else {
      await this.attachments.drainAndClear(this.writesBlocked);
    }
    await this.attachments.whenIdle();
  }

  appendNewSessionPrompt(projectKey: string, prompt: string): void {
    if (!projectKey || !prompt) return;
    const scope = newSessionDraftScope(projectKey);
    this.ensureAttachmentConfigured();
    this.trackDraftScope(scope);
    this.host.dispatchMedia({
      case: "draftAppendText",
      value: create(DraftAppendTextActionSchema, { scope, text: prompt }),
    });
  }

  hasUnsavedDrafts(): boolean {
    for (const scope of this.knownDraftScopes.values()) {
      if (this.host.viewAttachmentDraft(scope).draft?.hasUnsavedContent) return true;
    }
    return false;
  }

  // --- Session Watch & Composer Restore ---

  watchSession(sessionId: string): void {
    if (!sessionId) return;
    const prev = this.watchCounts.get(sessionId) ?? 0;
    this.watchCounts.set(sessionId, prev + 1);
    if (prev === 0) {
      this.host.clearSessionCacheFor(sessionId);
      this.host.dispatchSession({ case: "sessionWatch", value: create(SessionWatchEventSchema, { sessionId, watched: true }) });
    }
  }

  unwatchSession(sessionId: string): void {
    if (!sessionId) return;
    const prev = this.watchCounts.get(sessionId) ?? 0;
    if (prev <= 1) {
      this.watchCounts.delete(sessionId);
      this.host.clearSessionCacheFor(sessionId);
      if (prev === 1) {
        this.host.dispatchSession({ case: "sessionWatch", value: create(SessionWatchEventSchema, { sessionId, watched: false }) });
      }
      return;
    }
    this.watchCounts.set(sessionId, prev - 1);
  }

  onRestoreComposer(sessionId: string, fn: (eff: SessionRestoreComposerEffect) => void): () => void {
    let set = this.restoreComposerListeners.get(sessionId);
    if (!set) {
      set = new Set();
      this.restoreComposerListeners.set(sessionId, set);
    }
    set.add(fn);
    return () => {
      set?.delete(fn);
      if (set?.size === 0) this.restoreComposerListeners.delete(sessionId);
    };
  }

  // --- Media Effect Handler ---

  handleEffect(media: MediaEffect): boolean {
    const val = media.effect;
    switch (val.case) {
      case "sessionImageLoaded": {
        const res = val.value;
        const w = this.imageFetchWaiters.get(res.opId);
        if (w) {
          this.imageFetchWaiters.delete(res.opId);
          w.resolve(res);
        }
        return true;
      }

      case "sessionRestoreComposer": {
        const eff = val.value;
        const set = this.restoreComposerListeners.get(eff.sessionId);
        if (set) for (const fn of [...set]) fn(eff);
        return true;
      }

      case "sharedFileClearAll": this.sharedFiles.handleClearAll(); return true;
      case "draftStorageClearAll": this.attachments.handleDraftStorageClearAll(); return true;

      case "sharedFileScanLocal": if (!this.writesBlocked) this.sharedFiles.handleScanLocal(val.value); return true;
      case "sharedFileInspectDisk": if (!this.writesBlocked) this.sharedFiles.handleInspectDisk(val.value); return true;
      case "sharedFileWriteChunk": if (!this.writesBlocked) this.sharedFiles.handleWriteChunk(val.value); return true;
      case "sharedFileVerifyAndCommit": if (!this.writesBlocked) this.sharedFiles.handleVerifyAndCommit(val.value); return true;
      case "sharedFileDeletePartial": if (!this.writesBlocked) this.sharedFiles.handleDeletePartial(val.value); return true;
      case "sharedFileDeleteLocal": if (!this.writesBlocked) this.sharedFiles.handleDeleteLocal(val.value); return true;
      case "sharedFileDeleteSession": if (!this.writesBlocked) this.sharedFiles.handleDeleteSession(val.value); return true;
      case "sharedFileCompleted": if (!this.writesBlocked) this.sharedFiles.handleCompleted(val.value); return true;

      case "attachmentPrepareImage": if (!this.writesBlocked) this.attachments.handlePrepareImage(val.value); return true;
      case "attachmentHashFile": if (!this.writesBlocked) this.attachments.handleHashFile(val.value); return true;
      case "attachmentReadChunk": if (!this.writesBlocked) this.attachments.handleReadChunk(val.value); return true;
      case "attachmentReleaseLocal": if (!this.writesBlocked) this.attachments.handleReleaseLocal(val.value); return true;
      case "draftStorageList": if (!this.writesBlocked) this.attachments.handleDraftStorageList(val.value); return true;
      case "draftStorageRead": if (!this.writesBlocked) this.attachments.handleDraftStorageRead(val.value); return true;
      case "draftStorageWrite": if (!this.writesBlocked) this.attachments.handleDraftStorageWrite(val.value); return true;
      case "draftStorageDelete": if (!this.writesBlocked) this.attachments.handleDraftStorageDelete(val.value); return true;

      default:
        return false;
    }
  }
}
