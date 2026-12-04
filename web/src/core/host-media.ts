import { create } from "@bufbuild/protobuf";
import { AttachmentExecutor, type ImagePrepareFn } from "../attachment-executor";
import { MemoryAttachmentStore, WebAttachmentStore, type AttachmentStore } from "../attachment-store";
import { newRequestID } from "../crypto";
import * as l10n from "../i18n";
import { SharedFileExecutor, WEB_LOCAL_CACHE_MAX_BYTES } from "../shared-files";
import { sharedFileStore, type SharedFileStore } from "../shared-file-store";
import type { Remote } from "../remote";
import {
  registerActiveAttachmentClearer,
  registerActiveCacheWriteBlocker,
  registerActiveSharedFileClearer,
} from "./security-store-v4";
import {
  SessionWatchEventSchema,
  type MediaEffect,
  type MediaEvent,
  type SessionEvent,
} from "../gen/remoteagent/core/v1/app_pb";
import { AttachmentCandidateInputSchema } from "../gen/remoteagent/core/v1/attachments_view_pb";
import {
  AttachmentConfigEventSchema,
  AttachmentPauseUploadActionSchema,
  AttachmentResumeUploadActionSchema,
  DraftAddItemsActionSchema,
  DraftClearAllActionSchema,
  DraftForgetSessionActionSchema,
  DraftImageViewerCloseActionSchema,
  DraftImageViewerNavigateActionSchema,
  DraftImageViewerOpenActionSchema,
  DraftOpenActionSchema,
  DraftPickedItemSchema,
  DraftPutBackInputActionSchema,
  DraftReleaseSlotsActionSchema,
  DraftRemoveItemActionSchema,
  DraftReserveSlotsActionSchema,
  DraftRetryItemActionSchema,
  DraftScopeKind,
  DraftScopeSchema,
  DraftSendSessionActionSchema,
  DraftSetOriginalActionSchema,
  DraftSetTextActionSchema,
  DraftStorageBucket,
  type AttachmentDraftViewModel,
  type DraftScope,
} from "../gen/remoteagent/core/v1/attachments_pb";
import {
  SessionFetchImageActionSchema,
  type SessionImageLoadedEffect,
} from "../gen/remoteagent/core/v1/relay_pipe_pb";
import {
  SessionAnswerPlanActionSchema,
  SessionAnswerQuestionActionSchema,
  SessionEditApprovalDenyActionSchema,
  SessionImageViewerCloseActionSchema,
  SessionImageViewerNavigateActionSchema,
  SessionImageViewerOpenActionSchema,
  SessionLoadEarlierActionSchema,
  SessionOpenActionSchema,
  SessionRenameActionSchema,
  SessionResolveApprovalActionSchema,
  SessionRetryCommandActionSchema,
  SessionRetryLoadActionSchema,
  SessionSetApprovalModeActionSchema,
  SessionSetModelActionSchema,
  SessionSimpleCommandActionSchema,
  SessionSimpleCommandKind,
  SessionSlotActionSchema,
  SessionToggleQuestionOptionActionSchema,
  SessionTrayItemActionSchema,
  SessionTraySessionActionSchema,
  SharedFileFailureKind,
  type SessionRestoreComposerEffect,
} from "../gen/remoteagent/core/v1/session_view_pb";
import {
  SharedFileCancelDownloadActionSchema,
  SharedFileClearAllActionSchema,
  SharedFileConfigEventSchema,
  SharedFileDeleteLocalActionSchema,
  SharedFileDurationProbedEventSchema,
  SharedFileForgetSessionActionSchema,
  SharedFilePauseDownloadActionSchema,
  SharedFileStartDownloadActionSchema,
} from "../gen/remoteagent/core/v1/shared_files_pb";
import type { ApprovalMode, SendMode } from "../gen/remoteagent/v1/event_pb";
import type { PlanChoice } from "../gen/remoteagent/v1/local_pb";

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

export function parseDraftStorageKeyToScope(key: string): DraftScope | undefined {
  if (key.startsWith("session:") && key.length > "session:".length) {
    return sessionDraftScope(key.slice("session:".length));
  }
  if (key.startsWith("new:") && key.length > "new:".length) {
    return newSessionDraftScope(key.slice("new:".length));
  }
  return undefined;
}

export interface HostMediaContext {
  isClosed(): boolean;
  dispatchMedia(event: MediaEvent["event"], onProcessed?: () => void): void;
  dispatchSession(event: SessionEvent["event"], onProcessed?: () => void): void;
  ensureSecurityBootstrapped(): Promise<void>;
  viewAttachmentDraft(scope: DraftScope): AttachmentDraftViewModel;
  clearSessionCacheFor(sessionId: string): void;
}

export interface HostMediaInitOptions {
  remote?: Remote;
  sharedFileStore?: SharedFileStore;
  onDeliverLargeSharedFile?: (blob: Blob, displayName: string) => void;
  attachmentStore?: AttachmentStore;
  prepareImage?: ImagePrepareFn;
  probeVideoDurationMs?: (blob: Blob) => Promise<number | undefined>;
}

/**
 * Owns draft storage, attachment image transcoding & chunk reads, shared-file
 * download persistence, session image loading, and session composer/tray actions.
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
    private readonly ctx: HostMediaContext,
    opts: HostMediaInitOptions,
  ) {
    this.sharedFiles = new SharedFileExecutor({
      store: opts.sharedFileStore ?? opts.remote?.sharedFileStore ?? sharedFileStore,
      onEvent: (event) => {
        if (!this.ctx.isClosed()) this.ctx.dispatchMedia(event);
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
        if (this.ctx.isClosed()) return;
        if (event.case === "draftStorageListed") {
          for (const entry of event.value.entries) {
            if (entry.bucket === DraftStorageBucket.DRAFT && !entry.corrupt) {
              const scope = parseDraftStorageKeyToScope(entry.key);
              if (scope) this.knownDraftScopes.set(draftScopeKey(scope), scope);
            }
          }
        }
        this.ctx.dispatchMedia(event);
      },
      ensureStorageReady: () => this.ctx.ensureSecurityBootstrapped(),
      prepareImage:
        opts.prepareImage ??
        ((blob, pOpts) => {
          if (initialRemote?.prepareImageOverride) return initialRemote.prepareImageOverride(blob, pOpts);
          return import("./attachment-prepare-default").then((m) => m.prepareImageDefault(blob, pOpts));
        }),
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
    if (this.ctx.isClosed() || this.attachmentConfigured) return;
    this.attachmentConfigured = true;
    const owned = this.attachments.store.storageOwned;
    this.ctx.dispatchMedia({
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
    this.ctx.dispatchMedia({
      case: "sharedFileConfig",
      value: create(SharedFileConfigEventSchema, {
        localCacheMaxBytes: WEB_LOCAL_CACHE_MAX_BYTES,
        storageFullKind: SharedFileFailureKind.BROWSER_STORAGE_FULL,
        scanLocal: true,
      }),
    });
  }

  private onAttachmentStorageDegraded(): void {
    if (this.ctx.isClosed() || !this.attachmentConfigured) return;
    const owned = this.attachments.store.storageOwned;
    this.ctx.dispatchMedia({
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
    if (this.ctx.isClosed()) return;
    if (owned) {
      await this.attachments.store.probe().catch(() => false);
      if (this.ctx.isClosed()) return;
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

  // --- Session Image & Shared File Intents ---

  fetchSessionImage(
    sessionId: string,
    imageId: string,
    machineId = "",
    cachedEnvelope?: Uint8Array<ArrayBuffer>,
  ): Promise<SessionImageLoadedEffect> {
    const opId = this.nextImageFetchOpId++;
    const ev = {
      case: "sessionFetchImage" as const,
      value: create(SessionFetchImageActionSchema, {
        opId,
        sessionId,
        imageId,
        machineId,
        ...(cachedEnvelope ? { cachedEnvelope } : {}),
      }),
    };
    if (this.ctx.isClosed()) return Promise.reject(new Error(l10n.t("errors.terminal_connection_canceled")));
    return new Promise<SessionImageLoadedEffect>((resolve, reject) => {
      this.imageFetchWaiters.set(opId, { resolve, reject });
      this.ctx.dispatchMedia(ev);
    });
  }

  sharedFileStartDownload(sessionId: string, fileId: string, autoOpenIfStaying: boolean): void {
    if (!this.ctx.isClosed() && sessionId && fileId) {
      this.ctx.dispatchMedia({
        case: "sharedFileStartDownload",
        value: create(SharedFileStartDownloadActionSchema, { sessionId, fileId, autoOpenIfStaying }),
      });
    }
  }

  sharedFilePauseDownload(sessionId: string, fileId: string): void {
    if (!this.ctx.isClosed() && sessionId && fileId) {
      this.ctx.dispatchMedia({
        case: "sharedFilePauseDownload",
        value: create(SharedFilePauseDownloadActionSchema, { sessionId, fileId }),
      });
    }
  }

  sharedFileCancelDownload(sessionId: string, fileId: string): void {
    if (!this.ctx.isClosed() && sessionId && fileId) {
      this.ctx.dispatchMedia({
        case: "sharedFileCancelDownload",
        value: create(SharedFileCancelDownloadActionSchema, { sessionId, fileId }),
      });
    }
  }

  sharedFileDeleteLocal(sessionId: string, fileId: string): void {
    if (!this.ctx.isClosed() && sessionId && fileId) {
      this.ctx.dispatchMedia({
        case: "sharedFileDeleteLocal",
        value: create(SharedFileDeleteLocalActionSchema, { sessionId, fileId }),
      });
    }
  }

  sharedFileForgetSession(sessionId: string): void {
    if (!this.ctx.isClosed() && sessionId) {
      this.ctx.dispatchMedia({
        case: "sharedFileForgetSession",
        value: create(SharedFileForgetSessionActionSchema, { sessionId }),
      });
    }
  }

  sharedFileClearAll(): void {
    if (!this.ctx.isClosed()) {
      this.ctx.dispatchMedia({ case: "sharedFileClearAll", value: create(SharedFileClearAllActionSchema) });
    }
  }

  async sharedFileClearAllAndWait(): Promise<void> {
    if (!this.ctx.isClosed()) this.sharedFileClearAll();
    else await this.sharedFiles.drainAndClear(this.writesBlocked);
    await this.sharedFiles.whenIdle();
  }

  sharedFileDurationProbed(sessionId: string, fileId: string, durationMs: number): void {
    if (!this.ctx.isClosed() && sessionId && fileId && Number.isFinite(durationMs) && durationMs > 0) {
      this.ctx.dispatchMedia({
        case: "sharedFileDurationProbed",
        value: create(SharedFileDurationProbedEventSchema, {
          sessionId,
          fileId,
          durationMs: BigInt(Math.round(durationMs)),
        }),
      });
    }
  }

  sessionImageViewerOpen(
    sessionId: string,
    opts: { seq?: bigint; imageIndex?: number; viewerIndex?: number },
  ): void {
    if (!sessionId) return;
    this.ctx.dispatchSession({
      case: "sessionImageViewerOpen",
      value: create(SessionImageViewerOpenActionSchema, {
        sessionId,
        seq: opts.seq ?? 0n,
        imageIndex: opts.imageIndex ?? 0,
        viewerIndex: opts.viewerIndex ?? 0,
      }),
    });
  }

  sessionImageViewerNavigate(
    sessionId: string,
    opts: { delta?: number; setIndex?: boolean; index?: number },
  ): void {
    if (!sessionId) return;
    this.ctx.dispatchSession({
      case: "sessionImageViewerNavigate",
      value: create(SessionImageViewerNavigateActionSchema, {
        sessionId,
        delta: opts.delta ?? 0,
        setIndex: !!opts.setIndex,
        index: opts.index ?? 0,
      }),
    });
  }

  sessionImageViewerClose(sessionId: string): void {
    if (!sessionId) return;
    this.ctx.dispatchSession({
      case: "sessionImageViewerClose",
      value: create(SessionImageViewerCloseActionSchema, { sessionId }),
    });
  }

  // --- Attachment & Draft Intents ---

  private trackDraftScope(scope: DraftScope): void {
    if (scope.id) this.knownDraftScopes.set(draftScopeKey(scope), scope);
  }

  draftOpen(scope: DraftScope, machineId = ""): void {
    if (!scope.id) return;
    this.ensureAttachmentConfigured();
    this.trackDraftScope(scope);
    this.ctx.dispatchMedia({ case: "draftOpen", value: create(DraftOpenActionSchema, { scope, machineId }) });
  }

  draftSetText(scope: DraftScope, text: string): void {
    if (!scope.id) return;
    this.ensureAttachmentConfigured();
    this.trackDraftScope(scope);
    this.ctx.dispatchMedia({ case: "draftSetText", value: create(DraftSetTextActionSchema, { scope, text }) });
  }

  draftReserveSlots(scope: DraftScope, reservationId: string, imageSlots: number, fileSlots: number): void {
    if (!scope.id || !reservationId) return;
    this.ensureAttachmentConfigured();
    this.trackDraftScope(scope);
    this.ctx.dispatchMedia({
      case: "draftReserveSlots",
      value: create(DraftReserveSlotsActionSchema, { scope, reservationId, imageSlots, fileSlots }),
    });
  }

  draftReleaseSlots(scope: DraftScope, reservationId: string): void {
    if (!scope.id || !reservationId) return;
    this.ensureAttachmentConfigured();
    this.ctx.dispatchMedia({
      case: "draftReleaseSlots",
      value: create(DraftReleaseSlotsActionSchema, { scope, reservationId }),
    });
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
    if (imageSlots > 0 || fileSlots > 0) {
      this.draftReserveSlots(scope, reservationId, imageSlots, fileSlots);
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
      this.ctx.dispatchMedia({
        case: "draftAddItems",
        value: create(DraftAddItemsActionSchema, {
          scope,
          reservationId: imageSlots > 0 || fileSlots > 0 ? reservationId : "",
          items,
        }),
      });
    } catch (err) {
      if (imageSlots > 0 || fileSlots > 0) this.draftReleaseSlots(scope, reservationId);
      if (stagedRefs.length > 0) void this.attachments.store.deleteLocalRefs(stagedRefs).catch(() => undefined);
      throw err;
    }
  }

  draftRemoveItem(scope: DraftScope, itemId: string): void {
    if (!scope.id || !itemId) return;
    this.ensureAttachmentConfigured();
    this.ctx.dispatchMedia({ case: "draftRemoveItem", value: create(DraftRemoveItemActionSchema, { scope, itemId }) });
  }

  draftRetryItem(scope: DraftScope, itemId: string): void {
    if (!scope.id || !itemId) return;
    this.ensureAttachmentConfigured();
    this.ctx.dispatchMedia({ case: "draftRetryItem", value: create(DraftRetryItemActionSchema, { scope, itemId }) });
  }

  draftSetOriginal(scope: DraftScope, original: boolean): void {
    if (!scope.id) return;
    this.ensureAttachmentConfigured();
    this.ctx.dispatchMedia({ case: "draftSetOriginal", value: create(DraftSetOriginalActionSchema, { scope, original }) });
  }

  draftForgetSession(sessionId: string): void {
    if (!sessionId) return;
    this.ensureAttachmentConfigured();
    this.knownDraftScopes.delete(draftScopeKey(sessionDraftScope(sessionId)));
    this.ctx.dispatchMedia({ case: "draftForgetSession", value: create(DraftForgetSessionActionSchema, { sessionId }) });
  }

  draftClearAll(): void {
    if (!this.writesBlocked) this.ensureAttachmentConfigured();
    this.knownDraftScopes.clear();
    this.ctx.dispatchMedia({ case: "draftClearAll", value: create(DraftClearAllActionSchema, {}) });
  }

  async draftClearAllAndWait(): Promise<void> {
    if (!this.ctx.isClosed()) this.draftClearAll();
    else await this.attachments.drainAndClear(this.writesBlocked);
    await this.attachments.whenIdle();
  }

  attachmentPauseUpload(scope: DraftScope, itemId: string): void {
    if (!scope.id || !itemId) return;
    this.ensureAttachmentConfigured();
    this.ctx.dispatchMedia({
      case: "attachmentPauseUpload",
      value: create(AttachmentPauseUploadActionSchema, { scope, itemId }),
    });
  }

  attachmentResumeUpload(scope: DraftScope, itemId: string): void {
    if (!scope.id || !itemId) return;
    this.ensureAttachmentConfigured();
    this.ctx.dispatchMedia({
      case: "attachmentResumeUpload",
      value: create(AttachmentResumeUploadActionSchema, { scope, itemId }),
    });
  }

  draftSendSession(sessionId: string, mode: SendMode): void {
    if (!sessionId) return;
    this.ensureAttachmentConfigured();
    this.ctx.dispatchMedia({ case: "draftSendSession", value: create(DraftSendSessionActionSchema, { sessionId, mode }) });
  }

  draftPutBackInput(sessionId: string, requestId: string): void {
    if (!sessionId || !requestId) return;
    this.ensureAttachmentConfigured();
    this.ctx.dispatchMedia({
      case: "draftPutBackInput",
      value: create(DraftPutBackInputActionSchema, { sessionId, requestId }),
    });
  }

  draftImageViewerOpen(scope: DraftScope, index: number): void {
    if (!scope.id) return;
    this.ensureAttachmentConfigured();
    this.ctx.dispatchMedia({ case: "draftImageViewerOpen", value: create(DraftImageViewerOpenActionSchema, { scope, index }) });
  }

  draftImageViewerNavigate(scope: DraftScope, opts: { delta?: number; setIndex?: boolean; index?: number }): void {
    if (!scope.id) return;
    this.ensureAttachmentConfigured();
    this.ctx.dispatchMedia({
      case: "draftImageViewerNavigate",
      value: create(DraftImageViewerNavigateActionSchema, {
        scope,
        delta: opts.delta ?? 0,
        setIndex: !!opts.setIndex,
        index: opts.index ?? 0,
      }),
    });
  }

  draftImageViewerClose(scope: DraftScope): void {
    if (!scope.id) return;
    this.ensureAttachmentConfigured();
    this.ctx.dispatchMedia({ case: "draftImageViewerClose", value: create(DraftImageViewerCloseActionSchema, { scope }) });
  }

  appendNewSessionPrompt(projectKey: string, prompt: string): void {
    if (!projectKey || !prompt) return;
    const scope = newSessionDraftScope(projectKey);
    const existing = this.ctx.viewAttachmentDraft(scope).draft?.text ?? "";
    const next = !existing ? prompt : existing.includes(prompt) ? existing : `${existing}\n\n${prompt}`;
    this.draftSetText(scope, next);
  }

  hasUnsavedDrafts(): boolean {
    for (const scope of this.knownDraftScopes.values()) {
      if (this.ctx.viewAttachmentDraft(scope).draft?.hasUnsavedContent) return true;
    }
    return false;
  }

  // --- Session Watch, Commands & Composer Restore ---

  retrySession(sessionId: string): void {
    if (sessionId) {
      this.ctx.dispatchSession({ case: "sessionRetryLoad", value: create(SessionRetryLoadActionSchema, { sessionId }) });
    }
  }

  watchSession(sessionId: string): void {
    if (!sessionId) return;
    const prev = this.watchCounts.get(sessionId) ?? 0;
    this.watchCounts.set(sessionId, prev + 1);
    if (prev === 0) {
      this.ctx.clearSessionCacheFor(sessionId);
      this.ctx.dispatchSession({ case: "sessionWatch", value: create(SessionWatchEventSchema, { sessionId, watched: true }) });
    }
  }

  unwatchSession(sessionId: string): void {
    if (!sessionId) return;
    const prev = this.watchCounts.get(sessionId) ?? 0;
    if (prev <= 1) {
      this.watchCounts.delete(sessionId);
      this.ctx.clearSessionCacheFor(sessionId);
      if (prev === 1) {
        this.ctx.dispatchSession({ case: "sessionWatch", value: create(SessionWatchEventSchema, { sessionId, watched: false }) });
      }
      return;
    }
    this.watchCounts.set(sessionId, prev - 1);
  }

  sessionOpen(sessionId: string, refreshModels = false, refreshSettings = false): void {
    if (!sessionId) return;
    this.ctx.dispatchSession({
      case: "sessionOpen",
      value: create(SessionOpenActionSchema, { sessionId, refreshModels, refreshSettings }),
    });
  }

  sessionEditApprovalDeny(sessionId: string, approvalId: string, denyingOpen: boolean): void {
    this.ctx.dispatchSession({
      case: "sessionEditApprovalDeny",
      value: create(SessionEditApprovalDenyActionSchema, { sessionId, approvalId, denyingOpen }),
    });
  }

  sessionResolveApproval(sessionId: string, approvalId: string, allow: boolean, always: boolean, denyReason = ""): void {
    this.ctx.dispatchSession({
      case: "sessionResolveApproval",
      value: create(SessionResolveApprovalActionSchema, { sessionId, approvalId, allow, always, denyReason }),
    });
  }

  sessionToggleQuestionOption(sessionId: string, questionId: string, optionNum: number): void {
    this.ctx.dispatchSession({
      case: "sessionToggleQuestionOption",
      value: create(SessionToggleQuestionOptionActionSchema, { sessionId, questionId, optionNum }),
    });
  }

  sessionAnswerQuestion(sessionId: string, questionId: string, optionNum = 0, optionNums: number[] = []): void {
    this.ctx.dispatchSession({
      case: "sessionAnswerQuestion",
      value: create(SessionAnswerQuestionActionSchema, { sessionId, questionId, optionNum, optionNums }),
    });
  }

  sessionAnswerPlan(sessionId: string, choice: PlanChoice): void {
    this.ctx.dispatchSession({
      case: "sessionAnswerPlan",
      value: create(SessionAnswerPlanActionSchema, { sessionId, choice }),
    });
  }

  sessionSimpleCommand(sessionId: string, kind: SessionSimpleCommandKind): void {
    this.ctx.dispatchSession({
      case: "sessionSimpleCommand",
      value: create(SessionSimpleCommandActionSchema, { sessionId, kind }),
    });
  }

  sessionRename(sessionId: string, title: string): void {
    this.ctx.dispatchSession({
      case: "sessionRename",
      value: create(SessionRenameActionSchema, { sessionId, title }),
    });
  }

  sessionSetApprovalMode(sessionId: string, mode: ApprovalMode): void {
    this.ctx.dispatchSession({
      case: "sessionSetApprovalMode",
      value: create(SessionSetApprovalModeActionSchema, { sessionId, mode }),
    });
  }

  sessionSetModel(sessionId: string, model: string, effort = ""): void {
    this.ctx.dispatchSession({
      case: "sessionSetModel",
      value: create(SessionSetModelActionSchema, { sessionId, model, effort }),
    });
  }

  sessionRetryCommand(sessionId: string, slotKey: string): void {
    this.ctx.dispatchSession({
      case: "sessionRetryCommand",
      value: create(SessionRetryCommandActionSchema, { sessionId, slotKey }),
    });
  }

  sessionAbandonCommand(slotKey: string, sessionId: string): void {
    this.ctx.dispatchSession({
      case: "sessionAbandonCommand",
      value: create(SessionSlotActionSchema, { slotKey, sessionId }),
    });
  }

  sessionTrayItem(
    kind:
      | "sessionCancelTrayItem"
      | "sessionIgnoreTrayItem"
      | "sessionPromoteTrayItem"
      | "sessionRestoreTrayItem"
      | "sessionRetryTrayItem"
      | "sessionResumeTrayItem",
    sessionId: string,
    requestId: string,
  ): void {
    this.ctx.dispatchSession({
      case: kind,
      value: create(SessionTrayItemActionSchema, { sessionId, requestId }),
    });
  }

  sessionTrayAll(kind: "sessionCancelAllPaused" | "sessionUndoCancel", sessionId: string): void {
    this.ctx.dispatchSession({
      case: kind,
      value: create(SessionTraySessionActionSchema, { sessionId }),
    });
  }

  sessionLoadEarlier(sessionId: string): void {
    if (!sessionId) return;
    this.ctx.dispatchSession({
      case: "sessionLoadEarlier",
      value: create(SessionLoadEarlierActionSchema, { sessionId }),
    });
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

      case "sharedFileScanLocal":
        if (!this.writesBlocked) this.sharedFiles.handleScanLocal(val.value);
        return true;

      case "sharedFileInspectDisk":
        if (!this.writesBlocked) this.sharedFiles.handleInspectDisk(val.value);
        return true;

      case "sharedFileWriteChunk":
        if (!this.writesBlocked) this.sharedFiles.handleWriteChunk(val.value);
        return true;

      case "sharedFileVerifyAndCommit":
        if (!this.writesBlocked) this.sharedFiles.handleVerifyAndCommit(val.value);
        return true;

      case "sharedFileDeletePartial":
        if (!this.writesBlocked) this.sharedFiles.handleDeletePartial(val.value);
        return true;

      case "sharedFileDeleteLocal":
        if (!this.writesBlocked) this.sharedFiles.handleDeleteLocal(val.value);
        return true;

      case "sharedFileDeleteSession":
        if (!this.writesBlocked) this.sharedFiles.handleDeleteSession(val.value);
        return true;

      case "sharedFileClearAll":
        this.sharedFiles.handleClearAll();
        return true;

      case "sharedFileCompleted":
        if (!this.writesBlocked) this.sharedFiles.handleCompleted(val.value);
        return true;

      case "attachmentPrepareImage":
        if (!this.writesBlocked) this.attachments.handlePrepareImage(val.value);
        return true;

      case "attachmentHashFile":
        if (!this.writesBlocked) this.attachments.handleHashFile(val.value);
        return true;

      case "attachmentReadChunk":
        if (!this.writesBlocked) this.attachments.handleReadChunk(val.value);
        return true;

      case "attachmentReleaseLocal":
        if (!this.writesBlocked) this.attachments.handleReleaseLocal(val.value);
        return true;

      case "draftStorageList":
        if (!this.writesBlocked) this.attachments.handleDraftStorageList(val.value);
        return true;

      case "draftStorageRead":
        if (!this.writesBlocked) this.attachments.handleDraftStorageRead(val.value);
        return true;

      case "draftStorageWrite":
        if (!this.writesBlocked) this.attachments.handleDraftStorageWrite(val.value);
        return true;

      case "draftStorageDelete":
        if (!this.writesBlocked) this.attachments.handleDraftStorageDelete(val.value);
        return true;

      case "draftStorageClearAll":
        this.attachments.handleDraftStorageClearAll();
        return true;

      default:
        return false;
    }
  }
}
