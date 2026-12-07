import { create } from "@bufbuild/protobuf";
import { AttachmentExecutor, type ImagePrepareFn } from "../attachment-executor";
import { MemoryAttachmentStore, WebAttachmentStore, type AttachmentStore } from "../attachment-store";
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
import { AttachmentCandidateInputSchema } from "../gen/remoteagent/core/v1/attachments_view_pb";
import {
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
 * Owns draft storage, attachment image transcoding & chunk reads, shared-file
 * download persistence, session image loading, and session watch/composer restore state.
 */
export class HostMediaBridge {
  readonly sharedFiles: SharedFileExecutor;
  readonly attachments: AttachmentExecutor;
  private attachmentConfigured = false;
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
    const attStore =
      opts.attachmentStore ??
      opts.remote?.attachmentStore ??
      (opts.remote ? new WebAttachmentStore(opts.remote.account) : new MemoryAttachmentStore());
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
        maxChunkBytes: 0,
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
        maxChunkBytes: 0,
        hasPersistedPreparedImages: false,
        storageLockedByOther: !owned,
      }),
    });
  }

  async acquireAndProbeStorage(): Promise<void> {
    const owned = await (this.attachments.store.acquireStorageLock?.() ?? Promise.resolve(true)).catch(() => true);
    if (this.host.isClosed) return;
    if (owned) {
      await this.attachments.store.probe().catch(() => false);
      if (this.host.isClosed) return;
    }
    this.ensureAttachmentConfigured();
  }

  rejectImageWaiters(): void {
    for (const w of this.imageFetchWaiters.values()) {
      w.reject(new Error(l10n.t("errors.terminal_connection_canceled")));
    }
    this.imageFetchWaiters.clear();
  }

  resetOnDetach(): void {
    this.rejectImageWaiters();
    this.attachmentConfigured = false;
    this.knownDraftScopes.clear();
    this.watchCounts.clear();
    void this.drainAndClearCaches(true);
  }

  dispose(): void {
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
    this.attachments.store.releaseStorageLock?.();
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
