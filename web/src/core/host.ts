import { create, fromBinary, toBinary, type MessageInitShape } from "@bufbuild/protobuf";
import { useCallback, useEffect, useRef, useSyncExternalStore } from "react";
import type { ImagePrepareFn } from "../attachment-executor";
import type { AttachmentStore } from "../attachment-store";
import { describeBrowser } from "../devices";
import * as l10n from "../i18n";
import { RemoteDisposedError, type Remote } from "../remote";
import type { SharedFileStore } from "../shared-file-store";
import {
  CLOCK_TICK_MS, defaultRaceTimeout, INITIAL_ENTROPY_COUNT,
  localCalendar, navigateToCoreRoute, scheduleLocalContext, timerKey, type Go,
} from "./host-routes";
import { draftScopeKey, HostMediaBridge, type DraftCandidateEntry } from "./host-media";
import { HostStorageBridge, readStoredScope } from "./host-storage";
import { HostTransportBridge, type CoreExecutor } from "./host-transport";
import type { WasmAppCore } from "./projection";
import { getCore } from "./runtime";
import { buildEntropyProvided, type SecurityClient } from "./security-client";
import type { SecurityStoreV4 } from "./security-store-v4";
import {
  DirNavigateActionSchema, DirPickerCloseActionSchema, DirPickerOpenActionSchema,
  EffectBatchSchema, EntropyProvidedSchema, EventSchema, HomeLoadMoreEndedActionSchema,
  HomeRetryLoadActionSchema, HomeScreenRequestSchema, HomeSelectSessionActionSchema,
  HomeSetFilterActionSchema, HomeSetScopeActionSchema, LocaleChangedEventSchema,
  NavigateRoute, NetworkChangedEventSchema, NewSessionCloseActionSchema,
  NewSessionOpenActionSchema, NewSessionProjectActionSchema, NewSessionScreenRequestSchema,
  NewSessionSelectAgentActionSchema, NewSessionSelectMachineActionSchema,
  NewSessionSelectModelActionSchema, NewSessionSubmitActionSchema, ProjectAddActionSchema,
  ProjectKeyActionSchema, ProjectScreenRequestSchema, ProjectSetSearchActionSchema,
  ScreenSchema, ScreenTarget, SyncLifecycleActionSchema, SyncLifecycleKind,
  TimerFiredEventSchema, TimerKind, ViewModelSchema,
  type Effect, type Event, type LifecycleEffect, type LifecycleEvent,
  type MediaEvent, type NavigationEvent, type ScheduleEvent,
  type SecurityEvent, type SessionEvent, type SettingsEvent,
  type TransportEvent, type ViewModel,
} from "../gen/remoteagent/core/v1/app_pb";
import {
  AttachmentDraftScreenRequestSchema, AttachmentPauseUploadActionSchema,
  AttachmentResumeUploadActionSchema, DraftImageViewerCloseActionSchema,
  DraftImageViewerNavigateActionSchema, DraftImageViewerOpenActionSchema,
  DraftPutBackInputActionSchema, DraftRemoveItemActionSchema, DraftRetryItemActionSchema,
  DraftSendSessionActionSchema, DraftSetOriginalActionSchema, DraftShowNoticeActionSchema,
  type AttachmentDraftViewModel, type DraftScope,
} from "../gen/remoteagent/core/v1/attachments_pb";
import { ConnectionScreenRequestSchema, type ConnectionViewModel } from "../gen/remoteagent/core/v1/connection_view_pb";
import {
  HomeAbandonAttentionActionSchema, HomeAnswerQuestionActionSchema,
  HomeResolveApprovalActionSchema,
  HomeRetryAttentionActionSchema, type HomeViewModel,
} from "../gen/remoteagent/core/v1/home_view_pb";
import {
  MachineChartKind, MachinePollMode, MachineStatusCleanupEventSchema,
  MachineStatusMainMetricEventSchema, MachineStatusRetryEventSchema, MachineStatusScreenRequestSchema,
  MachineStatusScrubEventSchema, MachineStatusTabEventSchema, MachineUsageTab,
  QuotaScreenRequestSchema, type MachineStatusViewModel, type PrepareCleanupSessionEffect, type QuotaViewModel,
} from "../gen/remoteagent/core/v1/machine_view_pb";
import { NewSessionSetSwarmActionSchema, type NewSessionViewModel } from "../gen/remoteagent/core/v1/new_session_view_pb";
import type { ProjectViewModel } from "../gen/remoteagent/core/v1/project_view_pb";
import {
  SessionImageLoadStatus,
  TerminalCloseActionSchema, TerminalConfirmRebuildActionSchema,
  TerminalStateReason,
  TerminalInboundBytesEventSchema, TerminalInputActionSchema,
  TerminalOpenActionSchema, TerminalSocketEventSchema,
  type PushRpcActionSchema, type PushRpcResultEffect, type SessionImageLoadedEffect,
} from "../gen/remoteagent/core/v1/relay_pipe_pb";
import {
  ScheduleBoolActionSchema, ScheduleDetailScreenRequestSchema,
  ScheduleFormBoolActionSchema, ScheduleFormScreenRequestSchema,
  ScheduleFormSelectAgentActionSchema, ScheduleFormSelectModelActionSchema,
  ScheduleFormSelectProjectActionSchema, ScheduleFormStringActionSchema,
  ScheduleFormUpdateTimingActionSchema, ScheduleMarkReadActionSchema,
  ScheduleMutationRefSchema, ScheduleOperateActionSchema,
  ScheduleSessionStripScreenRequestSchema, SchedulesScreenRequestSchema,
  ScheduleStringActionSchema, ScheduleTaskBoolActionSchema,
  ScheduleTaskRefSchema, ScheduleTaskStringActionSchema,
  type ScheduleDetailViewModel, type ScheduleFormMode,
  type ScheduleFormViewModel, type ScheduleOperationKind, type ScheduleSessionStripViewModel,
  type SchedulesViewModel,
} from "../gen/remoteagent/core/v1/schedules_view_pb";
import { SecurityForegroundEventSchema } from "../gen/remoteagent/core/v1/security_pb";
import {
  AccountSecurityActionKind, AccountSecurityActionSchema, AccountSecurityCloseActionSchema,
  AccountSecurityOpenActionSchema, AccountSecurityScreenRequestSchema, AccountSecuritySubpage,
  AddDeviceActionKind, AddDeviceActionSchema, AddDeviceCloseActionSchema,
  AddDeviceOpenActionSchema, AddDeviceScreenRequestSchema, AppRootDismissUpgradeNoticeActionSchema,
  AppRootRetryBootstrapActionSchema, AppRootScreenRequestSchema, AppRootVerifyPendingOpActionSchema,
  ClientInitEventSchema, DeleteAccountActionSchema, ExitConfirmActionSchema,
  ExitConfirmScreenRequestSchema, ExitIntentKind, ExitPushUnregisterMode, ExitRequestActionSchema,
  HandoffActionKind, HandoffActionSchema, HandoffScreenRequestSchema,
  OnboardingCreateEditActionSchema, OnboardingCreateSubmitActionSchema,
  OnboardingJoinBannerActionSchema, OnboardingJoinCancelActionSchema,
  OnboardingJoinConfirmSasActionSchema, OnboardingJoinEditActionSchema,
  OnboardingJoinSubmitActionSchema, OnboardingMode, OnboardingRecoveryActionKind,
  OnboardingRecoveryActionSchema, OnboardingRecoveryEditActionSchema,
  OnboardingScreenRequestSchema, OnboardingSetModeActionSchema,
  type AccountRuntimeChangedEffect, type AccountSecurityViewModel, type AddDeviceViewModel,
  type AppRootViewModel, type ExitConfirmView, type HandoffViewModel, type OnboardingViewModel,
} from "../gen/remoteagent/core/v1/security_view_pb";
import {
  SessionAnswerPlanActionSchema, SessionAnswerQuestionActionSchema,
  SessionApprovalUiActionSchema, SessionImageViewerCloseActionSchema,
  SessionImageViewerNavigateActionSchema, SessionImageViewerOpenActionSchema,
  SessionLoadEarlierActionSchema, SessionOpenActionSchema, SessionRenameActionSchema,
  SessionResolveApprovalActionSchema, SessionRetryCommandActionSchema,
  SessionRetryLoadActionSchema, SessionScreenRequestSchema,
  SessionSetApprovalModeActionSchema, SessionSetDockFoldActionSchema, SessionSetModelActionSchema,
  SessionSetSwarmActionSchema, SessionSimpleCommandActionSchema, SessionSimpleCommandKind, SessionSlotActionSchema,
  SessionToggleQuestionOptionActionSchema, SessionTrayItemActionSchema,
  SessionTraySessionActionSchema, SessionWindowRequestSchema, SetVisibleSessionActionSchema,
  type SessionHeaderView, type SessionRestoreComposerEffect, type SessionViewModel,
} from "../gen/remoteagent/core/v1/session_view_pb";
import {
  CheckForUpdatesEventSchema, ClearDeviceActionEventSchema, ClientDetailScreenRequestSchema,
  ClientUpdateStateEventSchema, ConnCheckStartEventSchema, ConnCheckStopEventSchema,
  ConnectionQualityResetActionSchema, DeleteMachineRecordsActionSchema, DirectDiagnosticsScreenRequestSchema,
  MachineSettingsOpenEventSchema, MachineSettingsScreenRequestSchema,
  RemoveDeviceActionSchema, RunningSendPreference, SetAppearancePrefEventSchema,
  SetNotificationPrefEventSchema, SetPalettePrefEventSchema, SetRunningSendPrefEventSchema,
  PalettePreference, ThemePreference, ToggleMachineAgentEventSchema, UpdateClientNameEventSchema,
  UpdateMachineAgentDefaultsEventSchema, UpdateMachineDaemonSettingsEventSchema,
  type ClientDetailViewModel, type ClientUpdateStateEvent, type DevicesViewModel,
  type DirectDiagnosticsViewModel, type MachineSettingsViewModel,
  type SetNotificationPrefEvent, type SettingsViewModel,
} from "../gen/remoteagent/core/v1/settings_view_pb";
import {
  SharedFileCancelDownloadActionSchema, SharedFileDeleteLocalActionSchema,
  SharedFileDurationProbedEventSchema, SharedFileForgetSessionActionSchema,
  SharedFilePauseDownloadActionSchema, SharedFileStartDownloadActionSchema,
} from "../gen/remoteagent/core/v1/shared_files_pb";
import {
  TerminalHistoryEventKind, TerminalHistoryEventSchema,
  type TerminalHistorySendRequestEffect, type TerminalHistoryUpdatedEffect,
} from "../gen/remoteagent/core/v1/terminal_history_pb";
import {
  DirectDiagnosticsWatchEventSchema, TerminalStreamEventKind, TerminalStreamEventSchema, TerminalUiOp,
} from "../gen/remoteagent/core/v1/transport_pb";
import {
  UsageScreenCloseEventSchema, UsageScreenOpenEventSchema, UsageScreenRequestSchema, UsageScreenRetryEventSchema,
  UsageScreenScrubEventSchema, UsageScreenSelectSeriesEventSchema,
  UsageScreenSelectSortEventSchema, UsageSortColumn, type UsageViewModel,
} from "../gen/remoteagent/core/v1/usage_view_pb";
import type { ApprovalMode, SendMode, Agent } from "../gen/remoteagent/v1/event_pb";
import { UsageRangePreset, type PlanChoice } from "../gen/remoteagent/v1/local_pb";
import { getPalette, getTheme } from "../theme";
import { toCorePalette, toCoreTheme } from "./host-storage";

export * from "./host-routes";
export * from "./host-storage";
export * from "./host-media";
export * from "./host-transport";
export { TerminalStateReason };

export interface SessionWindowOptions {
  limit?: number;
  beforeSeq?: bigint;
  aroundSeq?: bigint;
  revealSeq?: bigint;
  revealRunId?: string;
  expandedGroupIds?: string[];
}

interface CoreHostOptions {
  executor?: CoreExecutor;
  onEffect?: (effect: Effect) => void;
  go?: Go;
  scopeHmacKey?: Uint8Array;
  sharedFileStore?: SharedFileStore;
  onDeliverLargeSharedFile?: (blob: Blob, displayName: string) => void;
  attachmentStore?: AttachmentStore;
  prepareImage?: ImagePrepareFn;
  probeVideoDurationMs?: (blob: Blob) => Promise<number | undefined>;
  securityStore?: SecurityStoreV4;
  securityFetch?: typeof fetch;
  onAccountRuntimeChanged?: (eff: AccountRuntimeChangedEffect) => void;
}

const ALL_TARGETS = [
  ScreenTarget.HOME, ScreenTarget.PROJECT, ScreenTarget.SESSION, ScreenTarget.NEW_SESSION,
  ScreenTarget.CONNECTION, ScreenTarget.SCHEDULES, ScreenTarget.SCHEDULE_DETAIL,
  ScreenTarget.SCHEDULE_FORM, ScreenTarget.SCHEDULE_SESSION_STRIP, ScreenTarget.ATTACHMENT_DRAFT,
  ScreenTarget.SETTINGS, ScreenTarget.MACHINE_STATUS, ScreenTarget.MACHINE_SETTINGS,
  ScreenTarget.QUOTA, ScreenTarget.DEVICES, ScreenTarget.CLIENT_DETAIL,
  ScreenTarget.USAGE, ScreenTarget.DIRECT_DIAGNOSTICS,
  ScreenTarget.APP_ROOT, ScreenTarget.ONBOARDING, ScreenTarget.ADD_DEVICE,
  ScreenTarget.ACCOUNT_SECURITY, ScreenTarget.HANDOFF, ScreenTarget.EXIT_CONFIRM,
];

type ScreenReq = NonNullable<Parameters<typeof create<typeof ScreenSchema>>[1]>["screen"];
type ViewCase = NonNullable<ViewModel["view"]["case"]>;

/**
 * Single-threaded main-thread Core shell wrapping Go's WasmAppCore.
 * Coordinates host lifecycle, screen ViewModel caches & subscriptions, and routes
 * Effect batches across the storage/security, media/attachment, and transport bridges.
 */
export class CoreHost {
  static readonly WARM_BOOTSTRAP_CACHE_TIMEOUT_MS = 150;
  static readonly WARM_SCHEDULE_CACHE_TIMEOUT_MS = 120;

  private readonly core: WasmAppCore;
  private _remote?: Remote;
  private _executor?: CoreExecutor;
  private readonly explicitExecutor?: CoreExecutor;
  private readonly onEffect?: (effect: Effect) => void;
  private readonly explicitScopeHmacKey?: Uint8Array;
  private go?: Go;

  readonly storage: HostStorageBridge;
  readonly media: HostMediaBridge;
  private readonly transport: HostTransportBridge;

  readonly securityClient: SecurityClient;
  readonly sharedFiles: HostMediaBridge["sharedFiles"];
  readonly attachments: HostMediaBridge["attachments"];

  private readonly screenVersions = new Map<ScreenTarget, number>(ALL_TARGETS.map((t) => [t, 0]));
  private readonly listeners = new Map<ScreenTarget, Set<() => void>>(ALL_TARGETS.map((t) => [t, new Set()]));
  private readonly remoteListeners = new Set<() => void>();
  private readonly detachedRemotes = new WeakSet<Remote>();
  private remoteGeneration = 0;
  private readonly singleCaches = new Map<ScreenTarget, { version: number; key: string; vm: unknown }>();
  private readonly mapCaches = new Map<ScreenTarget, Map<string, { version: number; vm: unknown }>>();

  private started = false;
  private startGen = 0;
  private closed = false;
  private timers = new Map<string, { id: bigint; handle: ReturnType<typeof setTimeout> }>();
  private clockTimer?: ReturnType<typeof setInterval>;
  private unsubscribeLocale?: () => void;
  private pendingEvents: Array<{ ev: Event; onProcessed?: () => void }> = [];
  private draining = false;
  private dirtyTargets = new Set<ScreenTarget>();
  private pendingStart = false;
  private calendarMonthHistory = 0;
  private calendarDayHistory = 0;
  private nextVisibleSessionOwner = 1;
  private approvalLayoutSeq = 0;

  constructor(remote?: Remote, opts: CoreHostOptions = {}) {
    this.core = getCore().newAppCore();
    const shellReqs = this.viewAppRoot().shellRequirements;
    this.calendarMonthHistory = shellReqs?.calendarMonthHistory ?? 0;
    this.calendarDayHistory = shellReqs?.calendarDayHistory ?? 0;
    this._remote = remote;
    this.explicitExecutor = opts.executor;
    this._executor = opts.executor ?? remote;
    this.onEffect = opts.onEffect;
    this.go = opts.go;
    this.explicitScopeHmacKey = opts.scopeHmacKey;

    this.storage = new HostStorageBridge(this, {
      hasExplicitExecutor: !!opts.executor,
      remote,
      securityStore: opts.securityStore,
      securityFetch: opts.securityFetch,
      onAccountRuntimeChanged: opts.onAccountRuntimeChanged,
    });
    this.media = new HostMediaBridge(this, {
      remote,
      sharedFileStore: opts.sharedFileStore,
      onDeliverLargeSharedFile: opts.onDeliverLargeSharedFile,
      attachmentStore: opts.attachmentStore,
      prepareImage: opts.prepareImage,
      probeVideoDurationMs: opts.probeVideoDurationMs,
    });
    this.transport = new HostTransportBridge(this);

    this.securityClient = this.storage.securityClient;
    this.sharedFiles = this.media.sharedFiles;
    this.attachments = this.media.attachments;

    if (this._remote) this._remote.attachHost(this);

    const initEntropy = buildEntropyProvided(INITIAL_ENTROPY_COUNT, INITIAL_ENTROPY_COUNT, 4096);
    this.dispatch(create(EventSchema, {
      domain: { case: "lifecycle", value: { event: { case: "clockUpdated", value: localCalendar(Date.now(), this.calendarMonthHistory, this.calendarDayHistory) } } },
      randomIds: initEntropy.randomIds,
      unitFloats: initEntropy.unitFloats,
    }));
    this.dispatchLifecycle({ case: "entropyProvided", value: create(EntropyProvidedSchema, { randomBytes: initEntropy.randomBytes }) });
    this.dispatchSchedules({ case: "scheduleLocalContext", value: scheduleLocalContext() });
    this.dispatchLifecycle({ case: "localeChanged", value: create(LocaleChangedEventSchema, { uiLocale: l10n.localeStore.snapshot() }) });
    this.storage.ensureSecurityConfigured();
    this.unsubscribeLocale = l10n.localeStore.subscribe(() => {
      if (!this.closed) this.dispatchLifecycle({ case: "localeChanged", value: create(LocaleChangedEventSchema, { uiLocale: l10n.localeStore.snapshot() }) });
    });
  }

  get remote(): Remote | undefined { return this._remote; }
  get remoteVersion(): number { return this.remoteGeneration; }
  getRemoteVersion = (): number => this.remoteGeneration;
  isRemoteDetached(remote: Remote): boolean { return this.detachedRemotes.has(remote); }
  subscribeRemote = (fn: () => void): (() => void) => {
    this.remoteListeners.add(fn);
    return () => this.remoteListeners.delete(fn);
  };
  private notifyRemoteChanged(): void {
    this.remoteGeneration++;
    for (const fn of this.remoteListeners) fn();
  }
  get executor(): CoreExecutor | undefined { return this._executor; }
  get navigator(): Go | undefined { return this.go; }
  get isClosed(): boolean { return this.closed; }
  get isStarted(): boolean { return this.started; }

  enqueueEvent(ev: Event): void { this.pendingEvents.push({ ev }); }

  dispatchLifecycle(event: LifecycleEvent["event"], onProcessed?: () => void): void {
    this.dispatch(create(EventSchema, { domain: { case: "lifecycle", value: { event } } }), onProcessed);
  }
  dispatchNavigation(event: NavigationEvent["event"], onProcessed?: () => void): void {
    this.dispatch(create(EventSchema, { domain: { case: "navigation", value: { event } } }), onProcessed);
  }
  dispatchSession(event: SessionEvent["event"], onProcessed?: () => void): void {
    this.dispatch(create(EventSchema, { domain: { case: "session", value: { event } } }), onProcessed);
  }
  dispatchMedia(event: MediaEvent["event"], onProcessed?: () => void): void {
    this.dispatch(create(EventSchema, { domain: { case: "media", value: { event } } }), onProcessed);
  }
  dispatchSchedules(event: ScheduleEvent["event"], onProcessed?: () => void): void {
    this.dispatch(create(EventSchema, { domain: { case: "schedules", value: { event } } }), onProcessed);
  }
  dispatchSettings(event: SettingsEvent["event"], onProcessed?: () => void): void {
    this.dispatch(create(EventSchema, { domain: { case: "settings", value: { event } } }), onProcessed);
  }
  dispatchTransport(event: TransportEvent["event"], onProcessed?: () => void): void {
    this.dispatch(create(EventSchema, { domain: { case: "transport", value: { event } } }), onProcessed);
  }
  dispatchSecurity(event: SecurityEvent["event"], onProcessed?: () => void): void {
    this.dispatch(create(EventSchema, { domain: { case: "security", value: { event } } }), onProcessed);
  }

  private emitClock(): void {
    const now = Date.now();
    this.dispatchLifecycle({ case: "clockUpdated", value: localCalendar(now, this.calendarMonthHistory, this.calendarDayHistory) });
    this.dispatchSchedules({ case: "scheduleLocalContext", value: scheduleLocalContext(now) });
  }

  setNavigator(go?: Go): void { this.go = go; }
  setOnAccountRuntimeChanged(fn?: (eff: AccountRuntimeChangedEffect) => void): void { this.storage.setOnAccountRuntimeChanged(fn); }
  get lastRuntimeEffect(): AccountRuntimeChangedEffect | undefined { return this.storage.lastRuntimeEffect; }
  set lastRuntimeEffect(v: AccountRuntimeChangedEffect | undefined) { this.storage.lastRuntimeEffect = v; }
  get onAccountRuntimeChanged(): ((eff: AccountRuntimeChangedEffect) => void) | undefined { return this.storage.onAccountRuntimeChanged; }
  set onAccountRuntimeChanged(fn: ((eff: AccountRuntimeChangedEffect) => void) | undefined) { this.storage.onAccountRuntimeChanged = fn; }

  attachRemote(remote: Remote): void {
    if (this._remote === remote) return;
    const hadRemote = !!this._remote;
    const prev = this._remote;
    this._remote = remote;
    if (!this.explicitExecutor) this._executor = remote;
    if (prev) {
      this.detachedRemotes.add(prev);
      hosts.delete(prev);
      this.storage.bumpCacheEpoch();
    }
    hosts.set(remote, this);
    remote.attachHost(this);
    this.storage.syncRemoteSecurityDefaults(remote);
    if (hadRemote) this.media.resetAttachmentStore();
    this.storage.allowCacheWrites();
    this.media.allowCacheWrites();
    this.storage.markSecurityReadyIfActive();
    this.notifyRemoteChanged();
    if (prev) prev.dispose(false);
  }

  detachRemote(): void {
    const prev = this._remote;
    this._remote = undefined;
    this._executor = this.explicitExecutor;
    if (prev) {
      this.detachedRemotes.add(prev);
      hosts.delete(prev);
    }
    this.started = false;
    this.startGen++;
    clearInterval(this.clockTimer);
    this.clockTimer = undefined;
    this.notifyRemoteChanged();
    if (prev) {
      prev.dispose(false);
    }
    this.storage.resetOnDetach();
    this.media.resetOnDetach();
    this.transport.resetOnDetach();
    this.clearTimers();
    for (const target of ALL_TARGETS) this.invalidateTarget(target);
  }

  // --- Lifecycle & Sync triggers ---

  warmLocalCache(
    route: string,
    raceTimeout: <T>(work: Promise<T>, ms: number) => Promise<T | undefined> = defaultRaceTimeout,
  ): Promise<void> {
    return this.storage.warmLocalCache(route, CoreHost.WARM_BOOTSTRAP_CACHE_TIMEOUT_MS, CoreHost.WARM_SCHEDULE_CACHE_TIMEOUT_MS, raceTimeout);
  }

  start(): void {
    if (this.closed || this.started) return;
    this.started = true;
    this.storage.allowCacheWrites();
    this.media.allowCacheWrites();
    const gen = ++this.startGen;
    clearInterval(this.clockTimer);
    this.clockTimer = setInterval(() => {
      if (!this.closed && this.started) this.emitClock();
    }, CLOCK_TICK_MS);
    this.emitClock();
    this.storage.ensureSecurityConfigured();
    const emitLifecycleStart = () => {
      if (this.closed || !this.started || gen !== this.startGen) return;
      const available = this._remote ? this._remote.network : typeof navigator === "undefined" || navigator.onLine !== false;
      this.transport.emitStartupTransportConfig();
      this.media.ensureAttachmentConfigured();
      this.media.emitSharedFileConfig();
      this.dispatchLifecycle({
        case: "syncLifecycle",
        value: create(SyncLifecycleActionSchema, {
          kind: SyncLifecycleKind.START,
          homeScopeToken: readStoredScope(),
          scopeHmacKey: this.explicitScopeHmacKey ?? new Uint8Array(),
        }),
      });
      this.dispatchLifecycle({ case: "networkChanged", value: create(NetworkChangedEventSchema, { available, signature: "" }) });
      this.storage.restoreScheduleEndedPref();
      this.syncBrowserPrefs();
    };
    if (this.storage.hasSecurityExecutor && this._executor?.securityConfig?.() && !this.storage.isSecurityBootstrapped) {
      void this.storage.ensureSecurityBootstrapped().then(emitLifecycleStart);
    } else {
      void this.storage.ensureSecurityBootstrapped();
      emitLifecycleStart();
    }
  }

  stop(): void {
    if (!this.started && this.timers.size === 0 && this.clockTimer === undefined) return;
    this.started = false;
    this.startGen++;
    this.clearTimers();
    clearInterval(this.clockTimer);
    this.clockTimer = undefined;
    this.securityClient.rejectAll();
    if (!this.closed) this.dispatchLifecycle({ case: "syncLifecycle", value: create(SyncLifecycleActionSchema, { kind: SyncLifecycleKind.STOP }) });
    this.media.rejectImageWaiters();
    this.transport.rejectPushWaiters();
  }

  setForeground(active: boolean): void {
    if (this.closed) return;
    if (active) this.emitClock();
    this.dispatchSecurity({ case: "securityForeground", value: create(SecurityForegroundEventSchema, { foreground: active }) });
    this.dispatchLifecycle({ case: "syncLifecycle", value: create(SyncLifecycleActionSchema, { kind: active ? SyncLifecycleKind.FOREGROUND : SyncLifecycleKind.BACKGROUND }) });
  }

  setNetwork(available: boolean, signature?: string): void {
    if (!this.closed) this.dispatchLifecycle({ case: "networkChanged", value: create(NetworkChangedEventSchema, { available, signature: signature ?? "" }) });
  }

  reconnectNow(): void {
    if (!this.closed) this.dispatchLifecycle({ case: "syncLifecycle", value: create(SyncLifecycleActionSchema, { kind: SyncLifecycleKind.RECONNECT_NOW }) });
  }

  retryLogin(): void {
    if (!this.closed) this.dispatchLifecycle({ case: "syncLifecycle", value: create(SyncLifecycleActionSchema, { kind: SyncLifecycleKind.RETRY_LOGIN }) });
  }

  projectRetrySave = (projectKey = "") =>
    this.dispatchNavigation({ case: "homeRetryLoad", value: create(HomeRetryLoadActionSchema, { retrySave: true, projectKey }) });
  dismissProjectChangedElsewhere = () =>
    this.dispatchNavigation({ case: "homeRetryLoad", value: create(HomeRetryLoadActionSchema, { dismissChangedElsewhere: true }) });

  retrySession(sessionId: string): void {
    if (sessionId) this.dispatchSession({ case: "sessionRetryLoad", value: create(SessionRetryLoadActionSchema, { sessionId }) });
  }

  // --- Home, Project & NewSession Intents ---

  homeSetScope = (scopeKey: string) => this.dispatchNavigation({ case: "homeSetScope", value: create(HomeSetScopeActionSchema, { scopeKey }) });
  homeSetFilter = (query: string) => this.dispatchNavigation({ case: "homeSetFilter", value: create(HomeSetFilterActionSchema, { query }) });
  homeLoadMoreEnded = () => this.dispatchNavigation({ case: "homeLoadMoreEnded", value: create(HomeLoadMoreEndedActionSchema, {}) });
  homeRetryLoad = () => this.dispatchNavigation({ case: "homeRetryLoad", value: create(HomeRetryLoadActionSchema) });
  homeSelectSession = (sessionId: string) => this.dispatchNavigation({ case: "homeSelectSession", value: create(HomeSelectSessionActionSchema, { sessionId }) });
  homeResolveApproval = (sessionId: string, approvalId: string, allow: boolean, always: boolean, denyReason = "") =>
    this.dispatchNavigation({ case: "homeResolveApproval", value: create(HomeResolveApprovalActionSchema, { sessionId, approvalId, allow, always, denyReason }) });
  homeEditApprovalDeny = (sessionId: string, approvalId: string, denyingOpen: boolean) =>
    this.dispatchSession({ case: "sessionApprovalUi", value: create(SessionApprovalUiActionSchema, { sessionId, approvalId, denyingOpen, fromHome: true }) });
  homeAnswerQuestion = (sessionId: string, questionId: string, optionNum: number) =>
    this.dispatchNavigation({ case: "homeAnswerQuestion", value: create(HomeAnswerQuestionActionSchema, { sessionId, questionId, optionNum }) });
  homeRetryAttention = (sessionId: string, itemId: string) =>
    this.dispatchNavigation({ case: "homeRetryAttention", value: create(HomeRetryAttentionActionSchema, { sessionId, itemId }) });
  homeAbandonAttention = (sessionId: string, itemId: string) =>
    this.dispatchNavigation({ case: "homeAbandonAttention", value: create(HomeAbandonAttentionActionSchema, { sessionId, itemId }) });

  projectSetSearch = (query: string) => this.dispatchNavigation({ case: "projectSetSearch", value: create(ProjectSetSearchActionSchema, { query }) });
  projectTogglePin = (projectKey: string) => this.dispatchNavigation({ case: "projectTogglePin", value: create(ProjectKeyActionSchema, { projectKey }) });
  projectToggleHide = (projectKey: string) => this.dispatchNavigation({ case: "projectToggleHide", value: create(ProjectKeyActionSchema, { projectKey }) });
  projectOpenDirPicker = (forNewTask: boolean, machineId: string, path: string, pickerKey: string) =>
    this.dispatchNavigation({ case: "projectOpenDirPicker", value: create(DirPickerOpenActionSchema, { forNewTask, machineId, path, pickerKey }) });
  projectDirNavigate = (machineId: string, path: string, pickerKey: string) =>
    this.dispatchNavigation({ case: "projectDirNavigate", value: create(DirNavigateActionSchema, { machineId, path, pickerKey }) });
  projectCloseDirPicker = (pickerKey: string) =>
    this.dispatchNavigation({ case: "projectCloseDirPicker", value: create(DirPickerCloseActionSchema, { pickerKey }) });
  projectAdd = (path: string, pickerKey = "") =>
    this.dispatchNavigation({ case: "projectAdd", value: create(ProjectAddActionSchema, { path, pickerKey }) });

  newSessionOpen = (projectKey: string) => this.dispatchNavigation({ case: "newSessionOpen", value: create(NewSessionOpenActionSchema, { projectKey }) });
  newSessionClose = (projectKey: string) => this.dispatchNavigation({ case: "newSessionClose", value: create(NewSessionCloseActionSchema, { projectKey }) });
  newSessionSelectMachine = (machineId: string) => this.dispatchNavigation({ case: "newSessionSelectMachine", value: create(NewSessionSelectMachineActionSchema, { machineId }) });
  newSessionSelectAgent = (agent: Agent) => this.dispatchNavigation({ case: "newSessionSelectAgent", value: create(NewSessionSelectAgentActionSchema, { agent }) });
  newSessionSelectModel = (patch: {
    model?: string;
    effort?: string;
    standardContext?: boolean;
    mode?: ApprovalMode;
    orchestratorPlannerModel?: string;
    orchestratorPlannerEffort?: string;
    orchestratorExecutorModel?: string;
    orchestratorExecutorEffort?: string;
  }) =>
    this.dispatchNavigation({ case: "newSessionSelectModel", value: create(NewSessionSelectModelActionSchema, patch) });
  newSessionRetryModels = (projectKey: string) => this.dispatchNavigation({ case: "newSessionRetryModels", value: create(NewSessionProjectActionSchema, { projectKey }) });
  newSessionRetrySaveConfig = (projectKey: string) => this.dispatchNavigation({ case: "newSessionRetrySaveConfig", value: create(NewSessionProjectActionSchema, { projectKey }) });
  newSessionSetSwarm = (projectKey: string, enabled: boolean) => this.dispatchNavigation({ case: "newSessionSetSwarm", value: create(NewSessionSetSwarmActionSchema, { projectKey, enabled }) });
  newSessionSubmit = (projectKey: string) => {
    this.media.ensureAttachmentConfigured();
    this.dispatchNavigation({ case: "newSessionSubmit", value: create(NewSessionSubmitActionSchema, { projectKey }) });
  };
  newSessionAbandonStart = (projectKey: string) =>
    this.dispatchNavigation({ case: "newSessionAbandonStart", value: create(NewSessionProjectActionSchema, { projectKey }) });

  // --- Security Intents ---

  clientInit(params: {
    uiLocale?: string; platform?: string; deviceDescription?: string; inlineCrypto?: boolean;
    foreground?: boolean; networkAvailable?: boolean; networkSignature?: string;
    initialUrl?: string; defaultServer?: string; requestStoragePersist?: boolean;
    exitPushUnregisterMode?: ExitPushUnregisterMode;
    theme?: ThemePreference; palette?: PalettePreference;
  }): void {
    this.dispatchSecurity({
      case: "clientInit",
      value: create(ClientInitEventSchema, {
        uiLocale: params.uiLocale ?? l10n.localeStore.snapshot(),
        platform: params.platform ?? "web",
        deviceDescription: params.deviceDescription ?? (typeof navigator === "undefined" ? "" : describeBrowser(navigator.userAgent)),
        inlineCrypto: params.inlineCrypto ?? false,
        foreground: params.foreground ?? (typeof document === "undefined" ? true : !document.hidden),
        networkAvailable: params.networkAvailable ?? (typeof navigator === "undefined" ? true : navigator.onLine),
        networkSignature: params.networkSignature ?? "",
        initialUrl: params.initialUrl ?? "",
        defaultServer: params.defaultServer ?? "",
        requestStoragePersist: params.requestStoragePersist ?? true,
        exitPushUnregisterMode: params.exitPushUnregisterMode ?? ExitPushUnregisterMode.WEB_PUSH,
        theme: params.theme ?? toCoreTheme(getTheme()),
        palette: params.palette ?? toCorePalette(getPalette()),
      }),
    });
  }
  appRootRetryBootstrap(): void { this.dispatchSecurity({ case: "appRootRetryBootstrap", value: create(AppRootRetryBootstrapActionSchema, {}) }); }
  appRootVerifyPendingOp(): void { this.dispatchSecurity({ case: "appRootVerifyPendingOp", value: create(AppRootVerifyPendingOpActionSchema, {}) }); }
  appRootDismissUpgradeNotice(): void { this.dispatchSecurity({ case: "appRootDismissUpgradeNotice", value: create(AppRootDismissUpgradeNoticeActionSchema, {}) }); }
  onboardingSetMode(mode: OnboardingMode, opts?: { initialUrl?: string; existingRepair?: boolean; existingServer?: string }): void {
    this.dispatchSecurity({ case: "onboardingSetMode", value: create(OnboardingSetModeActionSchema, { mode, initialUrl: opts?.initialUrl ?? "", existingRepair: !!opts?.existingRepair, existingServer: opts?.existingServer ?? "" }) });
  }
  onboardingCreateEdit(patch: { serverInput?: string; codeSavedChecked?: boolean }): void {
    this.dispatchSecurity({ case: "onboardingCreateEdit", value: create(OnboardingCreateEditActionSchema, { hasServerInput: patch.serverInput !== undefined, serverInput: patch.serverInput ?? "", hasCodeSavedChecked: patch.codeSavedChecked !== undefined, codeSavedChecked: !!patch.codeSavedChecked }) });
  }
  onboardingCreateSubmit(params: { serverInput?: string; setupToken?: string; confirmCodeSaved?: boolean } = {}): void {
    this.dispatchSecurity({ case: "onboardingCreateSubmit", value: create(OnboardingCreateSubmitActionSchema, { serverInput: params.serverInput ?? "", setupToken: params.setupToken ?? "", confirmCodeSaved: !!params.confirmCodeSaved }) });
  }
  onboardingJoinEdit(patch: { codeInput?: string; serverInput?: string }): void {
    this.dispatchSecurity({ case: "onboardingJoinEdit", value: create(OnboardingJoinEditActionSchema, { hasCodeInput: patch.codeInput !== undefined, codeInput: patch.codeInput ?? "", hasServerInput: patch.serverInput !== undefined, serverInput: patch.serverInput ?? "" }) });
  }
  onboardingJoinSubmit(params: { rawLink?: string; serverInput?: string; codeInput?: string } = {}): void {
    this.dispatchSecurity({ case: "onboardingJoinSubmit", value: create(OnboardingJoinSubmitActionSchema, { rawLink: params.rawLink ?? "", serverInput: params.serverInput ?? "", codeInput: params.codeInput ?? "" }) });
  }
  onboardingJoinConfirmSas(): void { this.dispatchSecurity({ case: "onboardingJoinConfirmSas", value: create(OnboardingJoinConfirmSasActionSchema, {}) }); }
  onboardingJoinCancel(): void { this.dispatchSecurity({ case: "onboardingJoinCancel", value: create(OnboardingJoinCancelActionSchema, {}) }); }
  onboardingJoinBannerAction(): void { this.dispatchSecurity({ case: "onboardingJoinBannerAction", value: create(OnboardingJoinBannerActionSchema, {}) }); }
  onboardingRecoveryEdit(patch: { serverInput?: string; codeSavedChecked?: boolean }): void {
    this.dispatchSecurity({ case: "onboardingRecoveryEdit", value: create(OnboardingRecoveryEditActionSchema, { hasServerInput: patch.serverInput !== undefined, serverInput: patch.serverInput ?? "", hasCodeSavedChecked: patch.codeSavedChecked !== undefined, codeSavedChecked: !!patch.codeSavedChecked }) });
  }
  onboardingRecoveryAction(kind: OnboardingRecoveryActionKind, params?: { serverInput?: string; oldCode?: string }): void {
    this.dispatchSecurity({ case: "onboardingRecoveryAction", value: create(OnboardingRecoveryActionSchema, { kind, serverInput: params?.serverInput ?? "", oldCode: params?.oldCode ?? "" }) });
  }
  addDeviceOpen(params: { replacesDeviceId?: string; webOrigin?: string; autoStart?: boolean } = {}): void {
    this.dispatchSecurity({ case: "addDeviceOpen", value: create(AddDeviceOpenActionSchema, { replacesDeviceId: params.replacesDeviceId ?? "", webOrigin: params.webOrigin ?? "", autoStart: !!params.autoStart }) });
  }
  addDeviceClose(replacesDeviceId = ""): void { this.dispatchSecurity({ case: "addDeviceClose", value: create(AddDeviceCloseActionSchema, { replacesDeviceId }) }); }
  addDeviceAction(kind: AddDeviceActionKind, params?: { flag?: boolean; deviceId?: string }): void {
    this.dispatchSecurity({ case: "addDeviceAction", value: create(AddDeviceActionSchema, { kind, flag: !!params?.flag, deviceId: params?.deviceId ?? "" }) });
  }
  accountSecurityOpen(subpage = AccountSecuritySubpage.OVERVIEW): void { this.dispatchSecurity({ case: "accountSecurityOpen", value: create(AccountSecurityOpenActionSchema, { subpage }) }); }
  accountSecurityClose(): void { this.dispatchSecurity({ case: "accountSecurityClose", value: create(AccountSecurityCloseActionSchema, {}) }); }
  externalLogout(): void { this.storage.externalLogout(); }
  accountSecurityAction(
    kind: AccountSecurityActionKind,
    params?: { subpage?: AccountSecuritySubpage; flag?: boolean; deviceId?: string },
  ): void {
    this.dispatchSecurity({
      case: "accountSecurityAction",
      value: create(AccountSecurityActionSchema, {
        kind,
        subpage: params?.subpage ?? AccountSecuritySubpage.UNSPECIFIED,
        flag: !!params?.flag,
        deviceId: params?.deviceId ?? "",
      }),
    });
  }
  handoffAction(kind: HandoffActionKind, params?: { targetDeviceId?: string; flag?: boolean; recoveryCode?: string }): void {
    this.dispatchSecurity({ case: "handoffAction", value: create(HandoffActionSchema, { kind, targetDeviceId: params?.targetDeviceId ?? "", flag: !!params?.flag, recoveryCode: params?.recoveryCode ?? "" }) });
  }
  exitRequest(intent: ExitIntentKind, server = ""): void { this.dispatchSecurity({ case: "exitRequest", value: create(ExitRequestActionSchema, { intent, server }) }); }
  exitConfirm(confirm: boolean): void { this.dispatchSecurity({ case: "exitConfirm", value: create(ExitConfirmActionSchema, { confirm }) }); }
  deleteAccount(clearError = false): void { if (!this.closed) this.dispatchSecurity({ case: "deleteAccount", value: create(DeleteAccountActionSchema, { clearError }) }); }

  // --- Schedule Intents ---

  scheduleRefresh = (machineId = "") => this.dispatchSchedules({ case: "scheduleRefresh", value: create(ScheduleStringActionSchema, { value: machineId }) });
  scheduleListOpen = (open: boolean) => this.dispatchSchedules({ case: "scheduleListOpen", value: create(ScheduleBoolActionSchema, { value: open }) });
  scheduleSelectTask = (machineId: string, taskId: string) => this.dispatchSchedules({ case: "scheduleSelectTask", value: create(ScheduleTaskRefSchema, { machineId, taskId }) });
  scheduleToggleEnded = (open?: boolean) => this.storage.scheduleToggleEnded(open);
  scheduleMarkRead = (tasks: Array<{ machineId: string; taskId: string }>, allFresh = false) =>
    this.dispatchSchedules({ case: "scheduleMarkRead", value: create(ScheduleMarkReadActionSchema, { tasks: tasks.map((t) => create(ScheduleTaskRefSchema, t)), allFresh }) });
  scheduleMarkUnread = (machineId: string, taskId: string, unread = true) =>
    this.dispatchSchedules({ case: "scheduleMarkUnread", value: create(ScheduleTaskBoolActionSchema, { machineId, taskId, value: unread }) });
  scheduleDetailOpen = (machineId: string, taskId: string) => this.dispatchSchedules({ case: "scheduleDetailOpen", value: create(ScheduleTaskRefSchema, { machineId, taskId }) });
  scheduleDetailClose = (machineId: string, taskId: string) => this.dispatchSchedules({ case: "scheduleDetailClose", value: create(ScheduleTaskRefSchema, { machineId, taskId }) });
  scheduleDetailShowLatestResult = (machineId: string, taskId: string) => this.dispatchSchedules({ case: "scheduleDetailShowLatestResult", value: create(ScheduleTaskRefSchema, { machineId, taskId }) });
  scheduleDetailToggleQuietGroup = (machineId: string, taskId: string, groupKey: string) =>
    this.dispatchSchedules({ case: "scheduleDetailToggleQuietGroup", value: create(ScheduleTaskStringActionSchema, { machineId, taskId, value: groupKey }) });
  scheduleDetailShowAllRuns = (machineId: string, taskId: string, open: boolean) =>
    this.dispatchSchedules({ case: "scheduleDetailShowAllRuns", value: create(ScheduleTaskBoolActionSchema, { machineId, taskId, value: open }) });
  scheduleDetailOpenRun = (machineId: string, taskId: string, runId: string) =>
    this.dispatchSchedules({ case: "scheduleDetailOpenRun", value: create(ScheduleTaskStringActionSchema, { machineId, taskId, value: runId }) });
  scheduleOperate = (machineId: string, taskId: string, operation: ScheduleOperationKind) =>
    this.dispatchSchedules({ case: "scheduleOperate", value: create(ScheduleOperateActionSchema, { machineId, taskId, operation }) });
  scheduleSetNotify = (machineId: string, taskId: string, notify: boolean) =>
    this.dispatchSchedules({ case: "scheduleSetNotify", value: create(ScheduleTaskBoolActionSchema, { machineId, taskId, value: notify }) });
  scheduleAbandonMutation = (machineId = "", taskId = "", formKey = "") =>
    this.dispatchSchedules({ case: "scheduleAbandonMutation", value: create(ScheduleMutationRefSchema, { formKey, machineId, taskId }) });
  scheduleRetryMutation = (machineId = "", taskId = "", formKey = "") =>
    this.dispatchSchedules({ case: "scheduleRetryMutation", value: create(ScheduleMutationRefSchema, { formKey, machineId, taskId }) });
  scheduleFormOpen(mode: ScheduleFormMode, opts?: { machineId?: string; taskId?: string; sessionId?: string; projectKey?: string }): string { return this.storage.scheduleFormOpen(mode, opts); }
  scheduleFormClose = (formKey: string, discard = false) => this.storage.scheduleFormClose(formKey, discard);
  scheduleFormSetNotify = (formKey: string, value: boolean) => this.dispatchSchedules({ case: "scheduleFormSetNotify", value: create(ScheduleFormBoolActionSchema, { formKey, value }) });
  scheduleFormSubmit = (formKey: string, allowDuplicate = false) => this.dispatchSchedules({ case: "scheduleFormSubmit", value: create(ScheduleFormBoolActionSchema, { formKey, value: allowDuplicate }) });
  scheduleFormSetMessage = (formKey: string, value: string) => this.dispatchSchedules({ case: "scheduleFormSetMessage", value: create(ScheduleFormStringActionSchema, { formKey, value }) });
  scheduleFormSetTitle = (formKey: string, value: string) => this.dispatchSchedules({ case: "scheduleFormSetTitle", value: create(ScheduleFormStringActionSchema, { formKey, value }) });
  scheduleFormSelectMachine = (formKey: string, machineId: string) => this.dispatchSchedules({ case: "scheduleFormSelectMachine", value: create(ScheduleFormStringActionSchema, { formKey, value: machineId }) });
  scheduleFormRetryModels = (formKey: string) => this.dispatchSchedules({ case: "scheduleFormRetryModels", value: create(ScheduleFormStringActionSchema, { formKey, value: "" }) });
  scheduleFormSelectProject = (formKey: string, projectKey: string, machineId = "") =>
    this.dispatchSchedules({ case: "scheduleFormSelectProject", value: create(ScheduleFormSelectProjectActionSchema, { formKey, projectKey, machineId }) });
  scheduleFormSelectAgent = (formKey: string, agent: Agent) =>
    this.dispatchSchedules({ case: "scheduleFormSelectAgent", value: create(ScheduleFormSelectAgentActionSchema, { formKey, agent }) });
  scheduleFormSelectModel = (formKey: string, patch: {
    model?: string;
    effort?: string;
    mode?: ApprovalMode;
    orchestratorPlannerModel?: string;
    orchestratorPlannerEffort?: string;
    orchestratorExecutorModel?: string;
    orchestratorExecutorEffort?: string;
  }) =>
    this.dispatchSchedules({ case: "scheduleFormSelectModel", value: create(ScheduleFormSelectModelActionSchema, { formKey, ...patch }) });
  scheduleFormUpdateTiming = (opts: Omit<Parameters<typeof create<typeof ScheduleFormUpdateTimingActionSchema>>[1], "$typeName">) =>
    this.dispatchSchedules({ case: "scheduleFormUpdateTiming", value: create(ScheduleFormUpdateTimingActionSchema, opts) });
  onScheduleFormClose(formKey: string, fn: () => void): () => void { return this.storage.onScheduleFormClose(formKey, fn); }
  onScheduleFormOpenTiming(formKey: string, fn: (formKey: string) => void): () => void { return this.storage.onScheduleFormOpenTiming(formKey, fn); }
  /** The run conversation last opened straight from the schedules list: going back returns there, not to its task. */
  scheduleRunOpenedFromList = "";
  getScheduleFocus(sessionId: string) { return this.storage.getScheduleFocus(sessionId); }
  clearScheduleFocus(sessionId: string): void { this.storage.clearScheduleFocus(sessionId); }
  hasUnsavedScheduleDrafts(): boolean { return this.storage.hasUnsavedScheduleDrafts(); }

  // --- Settings, Usage & Machine Intents ---

  syncBrowserPrefs(): void { this.storage.syncBrowserPrefs(); }
  setNotificationPref(patch: Omit<Partial<SetNotificationPrefEvent>, "$typeName">): void {
    if (!this.closed) this.dispatchSettings({ case: "setNotificationPref", value: create(SetNotificationPrefEventSchema, patch) });
  }
  enablePushNotifications(): void {
    if (!this.closed && this._remote) this.dispatchSettings({ case: "setNotificationPref", value: create(SetNotificationPrefEventSchema, { applyPush: true }) });
  }
  setAppearancePref(theme: ThemePreference): void {
    if (!this.closed) this.dispatchSettings({ case: "setAppearancePref", value: create(SetAppearancePrefEventSchema, { theme }) });
  }
  setPalettePref(palette: PalettePreference): void {
    if (!this.closed) this.dispatchSettings({ case: "setPalettePref", value: create(SetPalettePrefEventSchema, { palette }) });
  }
  setRunningSendPref(mode: RunningSendPreference): void {
    if (!this.closed) this.dispatchSettings({ case: "setRunningSendPref", value: create(SetRunningSendPrefEventSchema, { mode }) });
  }
  private dispatchClientName(fields: { deviceId: string; name?: string; restoreDefault?: boolean; clearError?: boolean }): void {
    if (!this.closed) this.dispatchSettings({ case: "updateClientName", value: create(UpdateClientNameEventSchema, fields) });
  }
  updateClientName(deviceId: string, name: string, restoreDefault = false): void {
    if (deviceId) this.dispatchClientName({ deviceId, name, restoreDefault });
  }
  clearClientRenameError(deviceId: string): void {
    this.dispatchClientName({ deviceId, clearError: true });
  }
  removeDevice(deviceId: string): void {
    if (deviceId && !this.closed) this.dispatchSettings({ case: "removeDevice", value: create(RemoveDeviceActionSchema, { deviceId }) });
  }
  deleteMachineRecords(machineId: string): void {
    if (machineId && !this.closed) this.dispatchSettings({ case: "deleteMachineRecords", value: create(DeleteMachineRecordsActionSchema, { machineId }) });
  }
  clearDeviceAction(deviceId = ""): void {
    if (!this.closed) this.dispatchSettings({ case: "clearDeviceAction", value: create(ClearDeviceActionEventSchema, { deviceId }) });
  }
  reportClientUpdateState(ev: Omit<Partial<ClientUpdateStateEvent>, "$typeName">): void {
    if (!this.closed) this.dispatchSettings({ case: "clientUpdateState", value: create(ClientUpdateStateEventSchema, ev) });
  }
  checkForUpdates(): void { if (!this.closed) this.dispatchSettings({ case: "checkForUpdates", value: create(CheckForUpdatesEventSchema) }); }
  openUsageScreen(machineId: string, preset = UsageRangePreset.UNSPECIFIED, customStartMs = 0n, customEndMs = 0n, opts?: { applyFocus?: boolean; focusAgent?: Agent; focusModel?: string }): void {
    if (!machineId || this.closed) return;
    this.dispatchSettings({
      case: "usageScreenOpen",
      value: create(UsageScreenOpenEventSchema, { machineId, preset, customStartMs, customEndMs, applyFocus: opts?.applyFocus ?? false, focusAgent: opts?.focusAgent ?? (0 as Agent), focusModel: opts?.focusModel ?? "" }),
    });
  }
  closeUsageScreen(machineId = ""): void {
    if (!this.closed) this.dispatchSettings({ case: "usageScreenClose", value: create(UsageScreenCloseEventSchema, { machineId }) });
  }
  retryUsageScreen(machineId: string): void { if (machineId && !this.closed) this.dispatchSettings({ case: "usageScreenRetry", value: create(UsageScreenRetryEventSchema, { machineId }) }); }
  selectUsageSort(machineId: string, sortBy: UsageSortColumn): void { if (machineId && !this.closed) this.dispatchSettings({ case: "usageScreenSelectSort", value: create(UsageScreenSelectSortEventSchema, { machineId, sortBy }) }); }
  selectUsageSeries(machineId: string, seriesKey: string, toggle = true): void { if (machineId && !this.closed) this.dispatchSettings({ case: "usageScreenSelectSeries", value: create(UsageScreenSelectSeriesEventSchema, { machineId, seriesKey, toggle }) }); }
  scrubUsage(machineId: string, bucketIndex: number, clear = false): void { if (machineId && !this.closed) this.dispatchSettings({ case: "usageScreenScrub", value: create(UsageScreenScrubEventSchema, { machineId, bucketIndex, clear }) }); }

  // --- Media, Shared Files, Drafts & Session Intents ---

  fetchSessionImage(
    sessionId: string,
    imageId: string,
    machineId = "",
    cachedEnvelope?: Uint8Array<ArrayBuffer>,
    shellOutcome?: { status: SessionImageLoadStatus; errorCode?: string; errorReason?: string },
  ): Promise<SessionImageLoadedEffect> {
    return this.media.fetchSessionImage(sessionId, imageId, machineId, cachedEnvelope, shellOutcome);
  }
  sharedFileStartDownload(sessionId: string, fileId: string, autoOpenIfStaying: boolean): void {
    if (!this.closed && sessionId && fileId) this.dispatchMedia({ case: "sharedFileStartDownload", value: create(SharedFileStartDownloadActionSchema, { sessionId, fileId, autoOpenIfStaying }) });
  }
  sharedFilePauseDownload(sessionId: string, fileId: string): void {
    if (!this.closed && sessionId && fileId) this.dispatchMedia({ case: "sharedFilePauseDownload", value: create(SharedFilePauseDownloadActionSchema, { sessionId, fileId }) });
  }
  sharedFileCancelDownload(sessionId: string, fileId: string): void {
    if (!this.closed && sessionId && fileId) this.dispatchMedia({ case: "sharedFileCancelDownload", value: create(SharedFileCancelDownloadActionSchema, { sessionId, fileId }) });
  }
  sharedFileDeleteLocal(sessionId: string, fileId: string): void {
    if (!this.closed && sessionId && fileId) this.dispatchMedia({ case: "sharedFileDeleteLocal", value: create(SharedFileDeleteLocalActionSchema, { sessionId, fileId }) });
  }
  enterVisibleSession(sessionId: string): () => void {
    if (!sessionId || this.closed) return () => {};
    const ownerId = String(this.nextVisibleSessionOwner++);
    this.dispatchSession({ case: "setVisibleSession", value: create(SetVisibleSessionActionSchema, { sessionId, ownerId }) });
    let left = false;
    return () => {
      if (left || this.closed) return;
      left = true;
      this.dispatchSession({ case: "setVisibleSession", value: create(SetVisibleSessionActionSchema, { sessionId: "", ownerId }) });
    };
  }
  sharedFileForgetSession(sessionId: string): void {
    if (!this.closed && sessionId) this.dispatchMedia({ case: "sharedFileForgetSession", value: create(SharedFileForgetSessionActionSchema, { sessionId }) });
  }
  sharedFileClearAllAndWait(): Promise<void> { return this.media.sharedFileClearAllAndWait(); }
  sharedFileDurationProbed(sessionId: string, fileId: string, durationMs: number): void {
    if (!this.closed && sessionId && fileId && Number.isFinite(durationMs) && durationMs > 0) {
      this.dispatchMedia({ case: "sharedFileDurationProbed", value: create(SharedFileDurationProbedEventSchema, { sessionId, fileId, durationMs: BigInt(Math.round(durationMs)) }) });
    }
  }
  sessionImageViewerOpen = (sessionId: string, opts: { seq?: bigint; imageIndex?: number; viewerIndex?: number }) => {
    if (sessionId) this.dispatchSession({ case: "sessionImageViewerOpen", value: create(SessionImageViewerOpenActionSchema, { sessionId, seq: opts.seq ?? 0n, imageIndex: opts.imageIndex ?? 0, viewerIndex: opts.viewerIndex ?? 0 }) });
  };
  sessionImageViewerNavigate = (sessionId: string, opts: { delta?: number; setIndex?: boolean; index?: number }) => {
    if (sessionId) this.dispatchSession({ case: "sessionImageViewerNavigate", value: create(SessionImageViewerNavigateActionSchema, { sessionId, delta: opts.delta ?? 0, setIndex: !!opts.setIndex, index: opts.index ?? 0 }) });
  };
  sessionImageViewerClose = (sessionId: string) => {
    if (sessionId) this.dispatchSession({ case: "sessionImageViewerClose", value: create(SessionImageViewerCloseActionSchema, { sessionId }) });
  };

  draftOpen = (scope: DraftScope, machineId = "") => this.media.draftOpen(scope, machineId);
  draftSetText = (scope: DraftScope, text: string) => this.media.draftSetText(scope, text);
  draftFlush = (scope?: DraftScope) => this.media.draftFlush(scope);
  stageAndAddDraftItems = (scope: DraftScope, entries: readonly DraftCandidateEntry[], forceFile: boolean) => this.media.stageAndAddDraftItems(scope, entries, forceFile);
  draftRemoveItem = (scope: DraftScope, itemId: string) => {
    if (scope.id && itemId) { this.media.ensureAttachmentConfigured(); this.dispatchMedia({ case: "draftRemoveItem", value: create(DraftRemoveItemActionSchema, { scope, itemId }) }); }
  };
  draftRetryItem = (scope: DraftScope, itemId: string) => {
    if (scope.id && itemId) { this.media.ensureAttachmentConfigured(); this.dispatchMedia({ case: "draftRetryItem", value: create(DraftRetryItemActionSchema, { scope, itemId }) }); }
  };
  draftSetOriginal = (scope: DraftScope, original: boolean) => {
    if (scope.id) { this.media.ensureAttachmentConfigured(); this.dispatchMedia({ case: "draftSetOriginal", value: create(DraftSetOriginalActionSchema, { scope, original }) }); }
  };
  draftShowNotice = (scope: DraftScope, text: string) => {
    if (scope.id && text.trim()) { this.media.ensureAttachmentConfigured(); this.dispatchMedia({ case: "draftShowNotice", value: create(DraftShowNoticeActionSchema, { scope, text }) }); }
  };
  draftForgetSession = (sessionId: string) => this.media.draftForgetSession(sessionId);
  draftClearAllAndWait(): Promise<void> { return this.media.draftClearAllAndWait(); }
  attachmentPauseUpload = (scope: DraftScope, itemId: string) => {
    if (scope.id && itemId) { this.media.ensureAttachmentConfigured(); this.dispatchMedia({ case: "attachmentPauseUpload", value: create(AttachmentPauseUploadActionSchema, { scope, itemId }) }); }
  };
  attachmentResumeUpload = (scope: DraftScope, itemId: string) => {
    if (scope.id && itemId) { this.media.ensureAttachmentConfigured(); this.dispatchMedia({ case: "attachmentResumeUpload", value: create(AttachmentResumeUploadActionSchema, { scope, itemId }) }); }
  };
  draftSendSession = (sessionId: string, mode: SendMode) => {
    if (sessionId) { this.media.ensureAttachmentConfigured(); this.dispatchMedia({ case: "draftSendSession", value: create(DraftSendSessionActionSchema, { sessionId, mode }) }); }
  };
  draftPutBackInput = (sessionId: string, requestId: string) => {
    if (sessionId && requestId) { this.media.ensureAttachmentConfigured(); this.dispatchMedia({ case: "draftPutBackInput", value: create(DraftPutBackInputActionSchema, { sessionId, requestId }) }); }
  };
  draftImageViewerOpen = (scope: DraftScope, index: number) => {
    if (scope.id) { this.media.ensureAttachmentConfigured(); this.dispatchMedia({ case: "draftImageViewerOpen", value: create(DraftImageViewerOpenActionSchema, { scope, index }) }); }
  };
  draftImageViewerNavigate = (scope: DraftScope, opts: { delta?: number; setIndex?: boolean; index?: number }) => {
    if (scope.id) { this.media.ensureAttachmentConfigured(); this.dispatchMedia({ case: "draftImageViewerNavigate", value: create(DraftImageViewerNavigateActionSchema, { scope, delta: opts.delta ?? 0, setIndex: !!opts.setIndex, index: opts.index ?? 0 }) }); }
  };
  draftImageViewerClose = (scope: DraftScope) => {
    if (scope.id) { this.media.ensureAttachmentConfigured(); this.dispatchMedia({ case: "draftImageViewerClose", value: create(DraftImageViewerCloseActionSchema, { scope }) }); }
  };
  appendNewSessionPrompt = (projectKey: string, prompt: string) => this.media.appendNewSessionPrompt(projectKey, prompt);
  hasUnsavedDrafts(): boolean { return this.media.hasUnsavedDrafts(); }

  watchSession(sessionId: string): void { this.media.watchSession(sessionId); }
  unwatchSession(sessionId: string): void { this.media.unwatchSession(sessionId); }
  sessionOpen(sessionId: string, refreshModels = false): void {
    if (sessionId) this.dispatchSession({ case: "sessionOpen", value: create(SessionOpenActionSchema, { sessionId, refreshModels }) });
  }
  sessionEditApprovalDeny(sessionId: string, approvalId: string, denyingOpen: boolean): void {
    this.dispatchSession({ case: "sessionApprovalUi", value: create(SessionApprovalUiActionSchema, { sessionId, approvalId, denyingOpen }) });
  }
  sessionReportApprovalLayout(
    sessionId: string,
    approvalId: string,
    isHome: boolean,
    isPage: boolean,
    bodyVersion: string,
    measured: boolean,
    overflows: boolean,
    atBottom: boolean,
    expanded?: boolean,
  ): void {
    const seq = BigInt(++this.approvalLayoutSeq);
    this.dispatchSession({
      case: "sessionApprovalUi",
      value: create(SessionApprovalUiActionSchema, {
        sessionId,
        approvalId,
        fromHome: isHome,
        isPage,
        bodyVersion,
        measured,
        overflows,
        atBottom,
        ...(expanded !== undefined ? { expanded } : {}),
        reportSeq: seq,
      }),
    });
  }
  sessionSetDockFold(sessionId: string, foldKey: string, folded: boolean): void {
    this.dispatchSession({ case: "sessionSetDockFold", value: create(SessionSetDockFoldActionSchema, { sessionId, foldKey, folded }) });
  }
  sessionSetSwarm(sessionId: string, enabled: boolean): void {
    if (sessionId) this.dispatchSession({ case: "sessionSetSwarm", value: create(SessionSetSwarmActionSchema, { sessionId, enabled }) });
  }
  sessionResolveApproval(sessionId: string, approvalId: string, allow: boolean, always: boolean, denyReason = "", fromPage = false): void {
    this.dispatchSession({ case: "sessionResolveApproval", value: create(SessionResolveApprovalActionSchema, { sessionId, approvalId, allow, always, denyReason, fromPage }) });
  }
  sessionToggleQuestionOption(sessionId: string, questionId: string, optionNum: number): void {
    this.dispatchSession({ case: "sessionToggleQuestionOption", value: create(SessionToggleQuestionOptionActionSchema, { sessionId, questionId, optionNum }) });
  }
  sessionAnswerQuestion(sessionId: string, questionId: string, optionNum = 0, optionNums: number[] = []): void {
    this.dispatchSession({ case: "sessionAnswerQuestion", value: create(SessionAnswerQuestionActionSchema, { sessionId, questionId, optionNum, optionNums }) });
  }
  sessionAnswerPlan(sessionId: string, choice: PlanChoice): void {
    this.dispatchSession({ case: "sessionAnswerPlan", value: create(SessionAnswerPlanActionSchema, { sessionId, choice }) });
  }
  sessionSimpleCommand(sessionId: string, kind: SessionSimpleCommandKind): void {
    this.dispatchSession({ case: "sessionSimpleCommand", value: create(SessionSimpleCommandActionSchema, { sessionId, kind }) });
  }
  sessionRename(sessionId: string, newTitle: string): void {
    this.dispatchSession({ case: "sessionRename", value: create(SessionRenameActionSchema, { sessionId, title: newTitle }) });
  }
  sessionSetApprovalMode(sessionId: string, mode: ApprovalMode): void {
    this.dispatchSession({ case: "sessionSetApprovalMode", value: create(SessionSetApprovalModeActionSchema, { sessionId, mode }) });
  }
  sessionSetModel(sessionId: string, model: string, effort = ""): void {
    this.dispatchSession({ case: "sessionSetModel", value: create(SessionSetModelActionSchema, { sessionId, model, effort }) });
  }
  sessionRetryCommand(sessionId: string, slotKey: string): void {
    this.dispatchSession({ case: "sessionRetryCommand", value: create(SessionRetryCommandActionSchema, { sessionId, slotKey }) });
  }
  sessionAbandonCommand(slotKey: string, sessionId: string): void {
    this.dispatchSession({ case: "sessionAbandonCommand", value: create(SessionSlotActionSchema, { slotKey, sessionId }) });
  }
  private sessionTrayItem(
    kind: "sessionCancelTrayItem" | "sessionIgnoreTrayItem" | "sessionPromoteTrayItem" | "sessionRestoreTrayItem" | "sessionRetryTrayItem" | "sessionResumeTrayItem",
    sessionId: string, requestId: string,
  ): void {
    this.dispatchSession({ case: kind, value: create(SessionTrayItemActionSchema, { sessionId, requestId }) });
  }
  sessionCancelTrayItem(sessionId: string, requestId: string): void { this.sessionTrayItem("sessionCancelTrayItem", sessionId, requestId); }
  sessionIgnoreTrayItem(sessionId: string, requestId: string): void { this.sessionTrayItem("sessionIgnoreTrayItem", sessionId, requestId); }
  sessionPromoteTrayItem(sessionId: string, requestId: string): void { this.sessionTrayItem("sessionPromoteTrayItem", sessionId, requestId); }
  sessionRestoreTrayItem(sessionId: string, requestId: string, replaceDraft = false): void {
    this.dispatchSession({ case: "sessionRestoreTrayItem", value: create(SessionTrayItemActionSchema, { sessionId, requestId, replaceDraft }) });
  }
  sessionRetryTrayItem(sessionId: string, requestId: string): void { this.sessionTrayItem("sessionRetryTrayItem", sessionId, requestId); }
  sessionResumeTrayItem(sessionId: string, requestId: string): void { this.sessionTrayItem("sessionResumeTrayItem", sessionId, requestId); }
  sessionCancelAllPaused(sessionId: string): void { this.dispatchSession({ case: "sessionCancelAllPaused", value: create(SessionTraySessionActionSchema, { sessionId }) }); }
  sessionUndoCancel(sessionId: string): void { this.dispatchSession({ case: "sessionUndoCancel", value: create(SessionTraySessionActionSchema, { sessionId }) }); }
  sessionLoadEarlier(sessionId: string, auto = false, windowFirstSeq = 0n): void { if (sessionId) this.dispatchSession({ case: "sessionLoadEarlier", value: create(SessionLoadEarlierActionSchema, { sessionId, auto, windowFirstSeq }) }); }
  onRestoreComposer(sessionId: string, fn: (eff: SessionRestoreComposerEffect) => void): () => void { return this.media.onRestoreComposer(sessionId, fn); }

  // --- Transport, Direct, Terminal & Machine Intents ---

  refreshDevices(): Promise<void> { return this.transport.refreshDevices(); }
  pushRpc(req: Omit<MessageInitShape<typeof PushRpcActionSchema>, "opId">): Promise<PushRpcResultEffect> { return this.transport.pushRpc(req); }
  onCleanupPicker(fn: (eff: PrepareCleanupSessionEffect) => void): () => void { return this.transport.onCleanupPicker(fn); }
  watchMachineStatus(machineId: string, mode: MachinePollMode): () => void { return this.transport.watchMachineStatus(machineId, mode); }
  retryMachineStatus(machineId: string): void { if (machineId && !this.closed) this.dispatchSettings({ case: "machineStatusRetry", value: create(MachineStatusRetryEventSchema, { machineId }) }); }
  selectMachineStatusTab(machineId: string, tab: MachineUsageTab): void { if (machineId && !this.closed) this.dispatchSettings({ case: "machineStatusTab", value: create(MachineStatusTabEventSchema, { machineId, tab }) }); }
  selectMachineStatusMainMetric(machineId: string, metric: MachineChartKind): void { if (machineId && !this.closed) this.dispatchSettings({ case: "machineStatusMainMetric", value: create(MachineStatusMainMetricEventSchema, { machineId, metric }) }); }
  scrubMachineStatus(machineId: string, kind: MachineChartKind, pointIndex: number, clear = false): void { if (machineId && !this.closed) this.dispatchSettings({ case: "machineStatusScrub", value: create(MachineStatusScrubEventSchema, { machineId, kind, pointIndex, clear }) }); }
  stepMachineStatusScrub(machineId: string, kind: MachineChartKind, stepDelta: number): void { if (machineId && !this.closed) this.dispatchSettings({ case: "machineStatusScrub", value: create(MachineStatusScrubEventSchema, { machineId, kind, stepDelta }) }); }
  cleanupMachineStatus(machineId: string): void { if (machineId && !this.closed) this.dispatchSettings({ case: "machineStatusCleanup", value: create(MachineStatusCleanupEventSchema, { machineId }) }); }
  machineSettingsOpen(machineId: string): void { if (machineId && !this.closed) this.dispatchSettings({ case: "machineSettingsOpen", value: create(MachineSettingsOpenEventSchema, { machineId }) }); }
  toggleMachineAgent(machineId: string, agent: Agent, enabled: boolean): void { if (machineId && !this.closed) this.dispatchSettings({ case: "toggleMachineAgent", value: create(ToggleMachineAgentEventSchema, { machineId, agent, enabled }) }); }
  updateMachineAgentDefaults(machineId: string, agent: Agent, patch: {
    model?: string;
    effort?: string;
    mode?: ApprovalMode;
    orchestratorPlannerModel?: string;
    orchestratorPlannerEffort?: string;
    orchestratorExecutorModel?: string;
    orchestratorExecutorEffort?: string;
  }): void {
    if (machineId && !this.closed) this.dispatchSettings({ case: "updateMachineAgentDefaults", value: create(UpdateMachineAgentDefaultsEventSchema, { machineId, agent, ...patch }) });
  }
  updateMachineDaemonSettings(machineId: string, patch: { approvalTimeoutSeconds?: number; idleCloseMinutes?: number; imageUploadQuotaBytes?: bigint; cleanImages?: boolean }): void {
    if (machineId && !this.closed) this.dispatchSettings({ case: "updateMachineDaemonSettings", value: create(UpdateMachineDaemonSettingsEventSchema, { machineId, ...patch, cleanImages: !!patch.cleanImages }) });
  }
  updateDirectPreference(machineId: string, enabled: boolean): void { this.transport.updateDirectPreference(machineId, enabled); }
  retryDirectNow(machineId: string): Promise<boolean> { return this.transport.retryDirectNow(machineId); }
  watchDirectDiagnostics(machineId: string, open: boolean): void {
    if (machineId && !this.closed && this.started) this.dispatchTransport({ case: "directDiagnosticsWatch", value: create(DirectDiagnosticsWatchEventSchema, { machineId, open }) });
  }
  terminalOpen(opId: bigint, sessionId: string, machineId: string, terminalId: string): void {
    this.dispatchTransport({ case: "terminalOpen", value: create(TerminalOpenActionSchema, { opId, sessionId, machineId, terminalId }) });
  }
  terminalClose(streamId: string, opId = 0n): void {
    this.dispatchTransport({ case: "terminalClose", value: create(TerminalCloseActionSchema, { streamId, opId }) });
  }
  terminalSocket(ev: MessageInitShape<typeof TerminalSocketEventSchema>): void {
    this.dispatchTransport({ case: "terminalSocket", value: create(TerminalSocketEventSchema, ev) });
  }
  terminalInboundBytes(streamId: string, rawEnvelope: Uint8Array<ArrayBuffer>): void {
    this.dispatchTransport({ case: "terminalInboundBytes", value: create(TerminalInboundBytesEventSchema, { streamId, rawEnvelope }) });
  }
  terminalInput(req: MessageInitShape<typeof TerminalInputActionSchema>): void {
    this.dispatchTransport({ case: "terminalInput", value: create(TerminalInputActionSchema, req) });
  }
  terminalConfirmRebuild(streamId: string): void {
    this.dispatchTransport({ case: "terminalConfirmRebuild", value: create(TerminalConfirmRebuildActionSchema, { streamId }) });
  }
  sendTerminalStream(
    terminalId: string,
    kind: TerminalStreamEventKind,
    opened: boolean,
    ui?: {
      uiOp?: TerminalUiOp;
      sessionId?: string;
      reason?: string;
      reasonIsKey?: boolean;
      closeReason?: TerminalStateReason;
      frameReceived?: boolean;
      cols?: number;
      rows?: number;
      unsentDrafts?: Uint8Array<ArrayBuffer>[];
    },
  ): void {
    if (terminalId && !this.closed) {
      this.dispatchTransport({
        case: "terminalStream",
        value: create(TerminalStreamEventSchema, { terminalId, kind, opened, ...ui }),
      });
    }
  }
  onTerminalReopen(terminalId: string, fn: () => void): () => void { return this.transport.onTerminalReopen(terminalId, fn); }
  sendTerminalHistory(terminalId: string, kind: TerminalHistoryEventKind, rawPage?: Uint8Array<ArrayBuffer>): void {
    if (terminalId && !this.closed) this.dispatchTransport({ case: "terminalHistory", value: create(TerminalHistoryEventSchema, { terminalId, kind, rawPage }) });
  }
  onTerminalHistorySendRequest(terminalId: string, fn: (req: TerminalHistorySendRequestEffect) => void): () => void { return this.transport.onTerminalHistorySendRequest(terminalId, fn); }
  onTerminalHistoryUpdated(terminalId: string, fn: (upd: TerminalHistoryUpdatedEffect) => void): () => void { return this.transport.onTerminalHistoryUpdated(terminalId, fn); }
  startConnCheck(): void { if (!this.closed) this.dispatchSettings({ case: "connCheckStart", value: create(ConnCheckStartEventSchema) }); }
  stopConnCheck(): void { if (!this.closed) this.dispatchSettings({ case: "connCheckStop", value: create(ConnCheckStopEventSchema) }); }
  resetConnectionQuality(): void { if (!this.closed) this.dispatchSettings({ case: "connectionQualityReset", value: create(ConnectionQualityResetActionSchema) }); }

  // --- Subscriptions & ViewModel lookups ---

  subscribe(target: ScreenTarget, fn: () => void): () => void {
    const set = this.listeners.get(target);
    if (!set) return () => {};
    set.add(fn);
    return () => { set.delete(fn); };
  }

  version(target: ScreenTarget): number { return this.screenVersions.get(target) ?? 0; }

  clearSessionCacheFor(sessionId: string): void {
    const sessionMap = this.mapCaches.get(ScreenTarget.SESSION);
    if (!sessionMap) return;
    const prefix = `${sessionId}\0`;
    for (const key of [...sessionMap.keys()]) {
      if (key.startsWith(prefix)) sessionMap.delete(key);
    }
  }

  private queryView<T>(screen: ScreenReq, expectedCase: ViewCase): T {
    const req = create(ScreenSchema, { screen } as Parameters<typeof create<typeof ScreenSchema>>[1]);
    const vm = fromBinary(ViewModelSchema, this.core.view(toBinary(ScreenSchema, req)));
    if (vm.view.case !== expectedCase) throw new Error("unexpected view model case: " + vm.view.case);
    return vm.view.value as T;
  }

  private cachedSingle<T>(target: ScreenTarget, key: string, expectedCase: ViewCase, build: () => ScreenReq): T {
    const ver = this.version(target);
    const hit = this.singleCaches.get(target);
    if (hit && hit.version === ver && hit.key === key) return hit.vm as T;
    const vm = this.queryView<T>(build(), expectedCase);
    this.singleCaches.set(target, { version: ver, key, vm });
    return vm;
  }

  private cachedMap<T>(target: ScreenTarget, key: string, expectedCase: ViewCase, build: () => ScreenReq): T {
    const ver = this.version(target);
    let map = this.mapCaches.get(target);
    if (!map) {
      map = new Map();
      this.mapCaches.set(target, map);
    }
    const hit = map.get(key);
    if (hit && hit.version === ver) return hit.vm as T;
    const vm = this.queryView<T>(build(), expectedCase);
    map.set(key, { version: ver, vm });
    return vm;
  }

  viewAppRoot(): AppRootViewModel { return this.cachedSingle(ScreenTarget.APP_ROOT, "", "appRoot", () => ({ case: "appRoot", value: create(AppRootScreenRequestSchema, {}) })); }
  viewOnboarding(): OnboardingViewModel { return this.cachedSingle(ScreenTarget.ONBOARDING, "", "onboarding", () => ({ case: "onboarding", value: create(OnboardingScreenRequestSchema, {}) })); }
  viewAddDevice(): AddDeviceViewModel { return this.cachedSingle(ScreenTarget.ADD_DEVICE, "", "addDevice", () => ({ case: "addDevice", value: create(AddDeviceScreenRequestSchema, {}) })); }
  viewAccountSecurity(): AccountSecurityViewModel { return this.cachedSingle(ScreenTarget.ACCOUNT_SECURITY, "", "accountSecurity", () => ({ case: "accountSecurity", value: create(AccountSecurityScreenRequestSchema, {}) })); }
  viewHandoff(): HandoffViewModel { return this.cachedSingle(ScreenTarget.HANDOFF, "", "handoff", () => ({ case: "handoff", value: create(HandoffScreenRequestSchema, {}) })); }
  viewExitConfirm(): ExitConfirmView { return this.cachedSingle(ScreenTarget.EXIT_CONFIRM, "", "exitConfirm", () => ({ case: "exitConfirm", value: create(ExitConfirmScreenRequestSchema, {}) })); }
  viewHome(endedLimit = 0): HomeViewModel { return this.cachedMap(ScreenTarget.HOME, String(endedLimit), "home", () => ({ case: "home", value: create(HomeScreenRequestSchema, { endedLimit }) })); }
  viewProject(projectKey: string, manage: boolean, machineId = "", pickerKey = ""): ProjectViewModel {
    const k = `${projectKey}\0${manage ? 1 : 0}\0${machineId}\0${pickerKey}`;
    return this.cachedMap(ScreenTarget.PROJECT, k, "project", () => ({ case: "project", value: create(ProjectScreenRequestSchema, { projectKey, manage, machineId, pickerKey }) }));
  }
  viewNewSession(projectKey = ""): NewSessionViewModel { return this.cachedMap(ScreenTarget.NEW_SESSION, projectKey, "newSession", () => ({ case: "newSession", value: create(NewSessionScreenRequestSchema, { projectKey }) })); }
  viewAttachmentDraft(scope: DraftScope): AttachmentDraftViewModel {
    return this.cachedMap(ScreenTarget.ATTACHMENT_DRAFT, draftScopeKey(scope), "attachmentDraft", () => ({ case: "attachmentDraft", value: create(AttachmentDraftScreenRequestSchema, { scope }) }));
  }
  viewConnection(): ConnectionViewModel { return this.cachedSingle(ScreenTarget.CONNECTION, "", "connection", () => ({ case: "connection", value: create(ConnectionScreenRequestSchema, {}) })); }

  viewSession(sessionId: string, window?: SessionWindowOptions): SessionViewModel {
    const expandedGroupIds = window?.expandedGroupIds ?? [];
    const windowKey = window
      ? `${window.limit ?? 0}:${window.beforeSeq ?? 0n}:${window.aroundSeq ?? 0n}:${window.revealSeq ?? 0n}:${window.revealRunId ?? ""}:${expandedGroupIds.join(",")}`
      : "";
    return this.cachedMap(ScreenTarget.SESSION, `${sessionId}\0${windowKey}`, "session", () => ({
      case: "session",
      value: create(SessionScreenRequestSchema, {
        sessionId,
        window: window
          ? create(SessionWindowRequestSchema, {
              limit: window.limit ?? 0,
              beforeSeq: window.beforeSeq ?? 0n,
              aroundSeq: window.aroundSeq ?? 0n,
              revealSeq: window.revealSeq ?? 0n,
              revealRunId: window.revealRunId ?? "",
              expandedGroupIds,
            })
          : undefined,
      }),
    }));
  }

  viewSessionHeader(sessionId: string): SessionHeaderView | undefined {
    const ver = this.version(ScreenTarget.SESSION);
    const sessionMap = this.mapCaches.get(ScreenTarget.SESSION);
    if (sessionMap) {
      const prefix = `${sessionId}\0`;
      for (const [key, entry] of sessionMap) {
        if (key.startsWith(prefix) && entry.version === ver) return (entry.vm as SessionViewModel).header;
      }
    }
    return this.viewSession(sessionId).header;
  }

  viewSchedules(endedLimit = 0): SchedulesViewModel { return this.cachedMap(ScreenTarget.SCHEDULES, String(endedLimit), "schedules", () => ({ case: "schedules", value: create(SchedulesScreenRequestSchema, { endedLimit }) })); }
  viewScheduleDetail(machineId: string, taskId: string, earlierRunsLimit = 10): ScheduleDetailViewModel {
    return this.cachedMap(ScreenTarget.SCHEDULE_DETAIL, `${machineId}\0${taskId}\0${earlierRunsLimit}`, "scheduleDetail", () => ({
      case: "scheduleDetail",
      value: create(ScheduleDetailScreenRequestSchema, { machineId, taskId, earlierRunsLimit }),
    }));
  }
  viewScheduleForm(formKey = ""): ScheduleFormViewModel {
    const value = this.cachedMap<ScheduleFormViewModel>(ScreenTarget.SCHEDULE_FORM, formKey, "scheduleForm", () => ({ case: "scheduleForm", value: create(ScheduleFormScreenRequestSchema, { formKey }) }));
    if (value.open && value.formKey) this.storage.trackOpenScheduleFormKey(value.formKey);
    return value;
  }
  viewScheduleSessionStrip(sessionId: string): ScheduleSessionStripViewModel {
    return this.cachedMap(ScreenTarget.SCHEDULE_SESSION_STRIP, sessionId, "scheduleSessionStrip", () => ({ case: "scheduleSessionStrip", value: create(ScheduleSessionStripScreenRequestSchema, { sessionId }) }));
  }
  viewSettings(): SettingsViewModel { return this.cachedSingle(ScreenTarget.SETTINGS, "", "settings", () => ({ case: "settings", value: {} })); }
  viewMachineStatus(machineId: string): MachineStatusViewModel { return this.cachedMap(ScreenTarget.MACHINE_STATUS, machineId, "machineStatus", () => ({ case: "machineStatus", value: create(MachineStatusScreenRequestSchema, { machineId }) })); }
  viewMachineSettings(machineId: string): MachineSettingsViewModel { return this.cachedMap(ScreenTarget.MACHINE_SETTINGS, machineId, "machineSettings", () => ({ case: "machineSettings", value: create(MachineSettingsScreenRequestSchema, { machineId }) })); }
  viewQuota(machineId: string): QuotaViewModel { return this.cachedMap(ScreenTarget.QUOTA, machineId, "quota", () => ({ case: "quota", value: create(QuotaScreenRequestSchema, { machineId }) })); }
  viewDevices(): DevicesViewModel { return this.cachedSingle(ScreenTarget.DEVICES, "", "devices", () => ({ case: "devices", value: {} })); }
  viewClientDetail(deviceId: string): ClientDetailViewModel { return this.cachedMap(ScreenTarget.CLIENT_DETAIL, deviceId, "clientDetail", () => ({ case: "clientDetail", value: create(ClientDetailScreenRequestSchema, { deviceId }) })); }
  viewDirectDiagnostics(machineId: string): DirectDiagnosticsViewModel {
    return this.cachedMap(ScreenTarget.DIRECT_DIAGNOSTICS, machineId, "directDiagnostics", () => ({ case: "directDiagnostics", value: create(DirectDiagnosticsScreenRequestSchema, { machineId }) }));
  }

  viewUsage(req: {
    machineId: string; focusAgent?: Agent; focusModel?: string;
    preset?: UsageRangePreset; customStartMs?: bigint; customEndMs?: bigint;
  }): UsageViewModel {
    const preset = req.preset ?? UsageRangePreset.UNSPECIFIED;
    const customStartMs = preset === UsageRangePreset.CUSTOM ? (req.customStartMs ?? 0n) : 0n;
    const customEndMs = preset === UsageRangePreset.CUSTOM ? (req.customEndMs ?? 0n) : 0n;
    const focusAgent = req.focusAgent ?? (0 as Agent);
    const focusModel = req.focusModel ?? "";
    const cacheKey = `${req.machineId}:${focusAgent}:${focusModel}:${preset}:${customStartMs}:${customEndMs}`;
    return this.cachedMap(ScreenTarget.USAGE, cacheKey, "usage", () => ({
      case: "usage",
      value: create(UsageScreenRequestSchema, { machineId: req.machineId, focusAgent, focusModel, preset, customStartMs, customEndMs }),
    }));
  }

  // --- Dispatch & Subdomain Effect Routing ---

  dispatch(ev: Event, onProcessed?: () => void): void {
    if (this.closed) {
      onProcessed?.();
      return;
    }
    if (ev.nowMs === 0n) ev.nowMs = BigInt(Date.now());
    if (ev.monoMs === 0n) ev.monoMs = BigInt(Math.max(0, Math.floor(performance.now())));

    if (ev.domain.case === "lifecycle" && ev.domain.value.event.case === "cacheBootstrapLoaded") {
      this.storage.markBootstrapped();
    } else if (ev.domain.case === "navigation" && ev.domain.value.event.case === "newSessionSubmit") {
      this.pendingStart = true;
    }

    this.pendingEvents.push({ ev, onProcessed });
    if (this.draining) return;

    this.draining = true;
    try {
      while ((this.pendingEvents.length > 0 || this.dirtyTargets.size > 0) && !this.closed) {
        while (this.pendingEvents.length > 0 && !this.closed) {
          const next = this.pendingEvents.shift()!;
          try {
            const batch = fromBinary(EffectBatchSchema, this.core.dispatch(toBinary(EventSchema, next.ev)));
            if (next.ev.domain.case === "security" && next.ev.domain.value.event.case === "seedDemoWorld") {
              this.invalidateTarget(ScreenTarget.APP_ROOT);
              this.dirtyTargets.add(ScreenTarget.APP_ROOT);
            }
            for (const eff of batch.effects) {
              if (this.closed) break;
              try {
                this.handleEffect(eff);
              } catch (err) {
                if (globalThis.reportError) globalThis.reportError(err);
                else console.error(err);
              }
            }
          } finally {
            next.onProcessed?.();
          }
        }
        this.flushRenders();
      }
    } finally {
      try {
        if (!this.closed) this.flushRenders();
      } finally {
        this.draining = false;
      }
    }
  }

  private handleEffect(eff: Effect): void {
    switch (eff.domain.case) {
      case "lifecycle": this.handleLifecycleEffect(eff.domain.value); break;
      case "storage": this.storage.handleStorageEffect(eff.domain.value); break;
      case "media": this.media.handleEffect(eff.domain.value); break;
      case "transport": this.transport.handleEffect(eff.domain.value); break;
      case "security": this.storage.handleSecurityEffect(eff.domain.value); break;
    }
    this.onEffect?.(eff);
  }

  private handleLifecycleEffect(lifecycle: LifecycleEffect): void {
    const val = lifecycle.effect;
    switch (val.case) {
      case "render":
        for (const target of val.value.screens) {
          if (target !== ScreenTarget.UNSPECIFIED) {
            this.invalidateTarget(target);
            this.dirtyTargets.add(target);
          }
        }
        break;

      case "scheduleTimer": {
        const { timerId, kind, key, delayMs } = val.value;
        const tk = timerKey(kind, key);
        const prev = this.timers.get(tk);
        if (prev) clearTimeout(prev.handle);
        const handle = setTimeout(() => {
          const cur = this.timers.get(tk);
          if (!cur || cur.id !== timerId) return;
          this.timers.delete(tk);
          if (!this.closed) this.dispatchLifecycle({ case: "timerFired", value: create(TimerFiredEventSchema, { timerId, kind, key }) });
        }, Math.max(0, Number(delayMs)));
        this.timers.set(tk, { id: timerId, handle });
        break;
      }

      case "cancelTimer": {
        const { timerId, kind, key } = val.value;
        const tk = timerKey(kind, key);
        const cur = this.timers.get(tk);
        if (cur && (timerId === 0n || cur.id === timerId)) {
          clearTimeout(cur.handle);
          this.timers.delete(tk);
        }
        break;
      }

      case "navigate": {
        const nav = val.value;
        const replaceSession = nav.route === NavigateRoute.SESSION && this.pendingStart;
        if (nav.route === NavigateRoute.SESSION && nav.sessionId) this.pendingStart = false;
        if (nav.route === NavigateRoute.SESSION && !replaceSession && this.media.watchedSessionCount === 0) break;
        navigateToCoreRoute(this.go, nav.route, nav.projectKey, nav.sessionId, nav.machineId, replaceSession);
        break;
      }

      case "requestEntropy":
        this.pendingEvents.push({
          ev: create(EventSchema, {
            nowMs: BigInt(Date.now()),
            monoMs: BigInt(Math.max(0, Math.floor(performance.now()))),
            domain: { case: "lifecycle", value: { event: { case: "entropyProvided", value: buildEntropyProvided(val.value.minIds, val.value.minFloats, val.value.minRandomBytes) } } },
          }),
        });
        break;
    }
  }

  private invalidateTarget(target: ScreenTarget): void {
    this.screenVersions.set(target, (this.screenVersions.get(target) ?? 0) + 1);
    this.singleCaches.delete(target);
    this.mapCaches.get(target)?.clear();
  }

  private flushRenders(): void {
    if (this.dirtyTargets.size === 0) return;
    const targets = [...this.dirtyTargets];
    this.dirtyTargets.clear();
    for (const target of targets) {
      const listeners = this.listeners.get(target);
      if (listeners) for (const fn of [...listeners]) fn();
    }
  }

  fireActiveTimer(kind: TimerKind, key = ""): boolean {
    const tk = timerKey(kind, key);
    const cur = this.timers.get(tk);
    if (!cur) return false;
    clearTimeout(cur.handle);
    this.timers.delete(tk);
    if (!this.closed) {
      this.dispatch(create(EventSchema, { domain: { case: "lifecycle", value: { event: { case: "timerFired", value: create(TimerFiredEventSchema, { timerId: cur.id, kind, key }) } } } }));
    }
    return true;
  }

  private clearTimers(): void {
    for (const entry of this.timers.values()) clearTimeout(entry.handle);
    this.timers.clear();
    this.transport.clearMachinePollTimers();
  }

  dispose(): void {
    if (this.closed) return;
    this.unsubscribeLocale?.();
    this.unsubscribeLocale = undefined;
    this.stop();
    this.closed = true;
    this.pendingEvents = [];
    this.dirtyTargets.clear();
    for (const set of this.listeners.values()) set.clear();
    this.remoteListeners.clear();
    this.singleCaches.clear();
    this.mapCaches.clear();
    this.media.dispose();
    this.transport.dispose();
    this.storage.dispose();
    this.core.close();
  }
}

// --- React integration & singleton lookup ---

const hosts = new WeakMap<Remote, CoreHost>();

export function getCoreHost(remote: Remote): CoreHost {
  let host = hosts.get(remote);
  if (!host) {
    if (remote.isDisposed) {
      throw new RemoteDisposedError();
    }
    host = new CoreHost(remote);
    hosts.set(remote, host);
  }
  return host;
}

export function disposeCoreHost(remote: Remote): void {
  const host = hosts.get(remote);
  if (!host) return;
  hosts.delete(remote);
  host.dispose();
}

export function useCoreHost(remote: Remote, go?: Go): CoreHost {
  const host = getCoreHost(remote);
  useEffect(() => { if (go) host.setNavigator(go); }, [host, go]);
  return host;
}

function useScreenVersion(host: CoreHost, target: ScreenTarget): number {
  const subscribe = useCallback((fn: () => void) => host.subscribe(target, fn), [host, target]);
  const getSnapshot = useCallback(() => host.version(target), [host, target]);
  return useSyncExternalStore(subscribe, getSnapshot);
}

export const useHomeView = (host: CoreHost, endedLimit = 0): HomeViewModel => (useScreenVersion(host, ScreenTarget.HOME), host.viewHome(endedLimit));
export const useProjectView = (host: CoreHost, projectKey: string, manage: boolean, machineId = "", pickerKey = ""): ProjectViewModel => (useScreenVersion(host, ScreenTarget.PROJECT), host.viewProject(projectKey, manage, machineId, pickerKey));
export const useNewSessionView = (host: CoreHost, projectKey = ""): NewSessionViewModel => (useScreenVersion(host, ScreenTarget.NEW_SESSION), host.viewNewSession(projectKey));
export const useConnectionView = (host: CoreHost): ConnectionViewModel => (useScreenVersion(host, ScreenTarget.CONNECTION), host.viewConnection());
export const useSchedulesView = (host: CoreHost, endedLimit = 0): SchedulesViewModel => (useScreenVersion(host, ScreenTarget.SCHEDULES), host.viewSchedules(endedLimit));
export const useScheduleDetailView = (host: CoreHost, machineId: string, taskId: string, earlierRunsLimit = 10): ScheduleDetailViewModel => (useScreenVersion(host, ScreenTarget.SCHEDULE_DETAIL), host.viewScheduleDetail(machineId, taskId, earlierRunsLimit));
export const useScheduleFormView = (host: CoreHost, formKey = ""): ScheduleFormViewModel => (useScreenVersion(host, ScreenTarget.SCHEDULE_FORM), host.viewScheduleForm(formKey));
export const useScheduleSessionStripView = (host: CoreHost, sessionId: string): ScheduleSessionStripViewModel => (useScreenVersion(host, ScreenTarget.SCHEDULE_SESSION_STRIP), host.viewScheduleSessionStrip(sessionId));
export const useSettingsView = (host: CoreHost): SettingsViewModel => (useScreenVersion(host, ScreenTarget.SETTINGS), host.viewSettings());
export const useQuotaView = (host: CoreHost, machineId: string): QuotaViewModel => (useScreenVersion(host, ScreenTarget.QUOTA), host.viewQuota(machineId));
export const useDevicesView = (host: CoreHost): DevicesViewModel => (useScreenVersion(host, ScreenTarget.DEVICES), host.viewDevices());
export const useClientDetailView = (host: CoreHost, deviceId: string): ClientDetailViewModel => (useScreenVersion(host, ScreenTarget.CLIENT_DETAIL), host.viewClientDetail(deviceId));
export const useDirectDiagnosticsView = (host: CoreHost, machineId: string): DirectDiagnosticsViewModel => (useScreenVersion(host, ScreenTarget.DIRECT_DIAGNOSTICS), host.viewDirectDiagnostics(machineId));
export const useAttachmentDraftView = (host: CoreHost, scope: DraftScope): AttachmentDraftViewModel => (useScreenVersion(host, ScreenTarget.ATTACHMENT_DRAFT), host.viewAttachmentDraft(scope));
export const useAppRootView = (host: CoreHost): AppRootViewModel => (useScreenVersion(host, ScreenTarget.APP_ROOT), host.viewAppRoot());
export const useOnboardingView = (host: CoreHost): OnboardingViewModel => (useScreenVersion(host, ScreenTarget.ONBOARDING), host.viewOnboarding());
export const useAddDeviceView = (host: CoreHost): AddDeviceViewModel => (useScreenVersion(host, ScreenTarget.ADD_DEVICE), host.viewAddDevice());
export const useAccountSecurityView = (host: CoreHost): AccountSecurityViewModel => (useScreenVersion(host, ScreenTarget.ACCOUNT_SECURITY), host.viewAccountSecurity());
export const useHandoffView = (host: CoreHost): HandoffViewModel => (useScreenVersion(host, ScreenTarget.HANDOFF), host.viewHandoff());
export const useExitConfirmView = (host: CoreHost): ExitConfirmView => (useScreenVersion(host, ScreenTarget.EXIT_CONFIRM), host.viewExitConfirm());

export function useSessionView(
  host: CoreHost, sessionId: string, window?: SessionWindowOptions,
  openOpts?: { refreshModels?: boolean },
): SessionViewModel {
  const refreshModels = !!openOpts?.refreshModels;
  useEffect(() => {
    if (!sessionId) return;
    host.watchSession(sessionId);
    host.sessionOpen(sessionId, refreshModels);
    return () => host.unwatchSession(sessionId);
  }, [host, sessionId, refreshModels]);
  useScreenVersion(host, ScreenTarget.SESSION);
  return host.viewSession(sessionId, window);
}

export function useMachineStatusView(host: CoreHost, machineId: string, mode: MachinePollMode = MachinePollMode.LIVE): MachineStatusViewModel {
  useEffect(() => host.watchMachineStatus(machineId, mode), [host, machineId, mode]);
  useScreenVersion(host, ScreenTarget.MACHINE_STATUS);
  return host.viewMachineStatus(machineId);
}

export function useMachineSettingsView(host: CoreHost, machineId: string): MachineSettingsViewModel {
  useEffect(() => { if (machineId) host.machineSettingsOpen(machineId); }, [host, machineId]);
  useScreenVersion(host, ScreenTarget.MACHINE_SETTINGS);
  return host.viewMachineSettings(machineId);
}

export function useUsageView(
  host: CoreHost,
  req: { machineId: string; focusAgent?: Agent; focusModel?: string; preset?: UsageRangePreset; customStartMs?: bigint; customEndMs?: bigint },
): UsageViewModel {
  const preset = req.preset ?? UsageRangePreset.UNSPECIFIED;
  const customStartMs = req.customStartMs ?? 0n;
  const customEndMs = req.customEndMs ?? 0n;
  const appliedFocusRef = useRef("");
  const focusSig = `${req.machineId}:${req.focusAgent ?? 0}:${req.focusModel ?? ""}`;
  useEffect(() => {
    if (!req.machineId) return;
    const applyFocus = appliedFocusRef.current !== focusSig;
    appliedFocusRef.current = focusSig;
    host.openUsageScreen(req.machineId, preset, customStartMs, customEndMs, { applyFocus, focusAgent: req.focusAgent, focusModel: req.focusModel });
  }, [host, focusSig, req.machineId, req.focusAgent, req.focusModel, preset, customStartMs, customEndMs]);
  useEffect(() => () => {
    if (req.machineId) host.closeUsageScreen(req.machineId);
  }, [host, req.machineId]);
  useScreenVersion(host, ScreenTarget.USAGE);
  return host.viewUsage({ machineId: req.machineId, focusAgent: req.focusAgent, focusModel: req.focusModel, preset, customStartMs, customEndMs });
}
