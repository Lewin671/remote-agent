import { create, fromBinary, toBinary, type MessageInitShape } from "@bufbuild/protobuf";
import { useCallback, useEffect, useMemo, useRef, useSyncExternalStore } from "react";
import type { ImagePrepareFn } from "../attachment-executor";
import type { AttachmentStore } from "../attachment-store";
import * as l10n from "../i18n";
import type { Remote } from "../remote";
import type { SharedFileStore } from "../shared-file-store";
import {
  CLOCK_TICK_MS, defaultRaceTimeout, INITIAL_ENTROPY_COUNT,
  localCalendar, navigateToCoreRoute, randomFloats, randomIds, scheduleLocalContext, timerKey, type Go,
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
  AttachmentDraftScreenRequestSchema, DraftScopeSchema, type AttachmentDraftViewModel, type DraftScope,
} from "../gen/remoteagent/core/v1/attachments_pb";
import { ConnectionScreenRequestSchema, type ConnectionViewModel } from "../gen/remoteagent/core/v1/connection_view_pb";
import {
  HomeAbandonAttentionActionSchema, HomeAnswerQuestionActionSchema,
  HomeEditApprovalDenyActionSchema, HomeResolveApprovalActionSchema,
  HomeRetryAttentionActionSchema, type HomeViewModel,
} from "../gen/remoteagent/core/v1/home_view_pb";
import {
  MachineChartKind, MachinePollMode, MachineStatusScreenRequestSchema, MachineUsageTab,
  QuotaScreenRequestSchema, type MachineStatusViewModel, type PrepareCleanupSessionEffect, type QuotaViewModel,
} from "../gen/remoteagent/core/v1/machine_view_pb";
import type { NewSessionViewModel } from "../gen/remoteagent/core/v1/new_session_view_pb";
import type { ProjectViewModel } from "../gen/remoteagent/core/v1/project_view_pb";
import type { PushRpcActionSchema, PushRpcResultEffect, SessionImageLoadedEffect } from "../gen/remoteagent/core/v1/relay_pipe_pb";
import {
  ScheduleDetailScreenRequestSchema, ScheduleFormScreenRequestSchema,
  ScheduleFormUpdateTimingActionSchema, ScheduleSessionStripScreenRequestSchema,
  SchedulesScreenRequestSchema, type ScheduleDetailViewModel, type ScheduleFormMode,
  type ScheduleFormViewModel, type ScheduleOperationKind, type ScheduleSessionStripViewModel,
  type SchedulesViewModel,
} from "../gen/remoteagent/core/v1/schedules_view_pb";
import { SecurityForegroundEventSchema } from "../gen/remoteagent/core/v1/security_pb";
import {
  AccountSecurityActionKind, AccountSecurityScreenRequestSchema, AccountSecuritySubpage,
  AddDeviceActionKind, AddDeviceScreenRequestSchema, AppRootScreenRequestSchema,
  ExitConfirmScreenRequestSchema, ExitIntentKind, HandoffActionKind, HandoffScreenRequestSchema,
  OnboardingMode, OnboardingRecoveryActionKind, OnboardingScreenRequestSchema,
  type AccountRuntimeChangedEffect, type AccountSecurityViewModel, type AddDeviceViewModel,
  type AppRootViewModel, type ExitConfirmView, type HandoffViewModel, type OnboardingViewModel,
} from "../gen/remoteagent/core/v1/security_view_pb";
import {
  SessionScreenRequestSchema, SessionSimpleCommandKind, SessionWindowRequestSchema,
  SetVisibleSessionActionSchema,
  type SessionHeaderView, type SessionRestoreComposerEffect, type SessionViewModel,
} from "../gen/remoteagent/core/v1/session_view_pb";
import {
  ClientDetailScreenRequestSchema, DirectDiagnosticsScreenRequestSchema,
  MachineSettingsScreenRequestSchema, ThemePreference, type ClientDetailViewModel,
  type ClientUpdateStateEvent, type DevicesViewModel, type DirectDiagnosticsViewModel,
  type MachineSettingsViewModel, type SetNotificationPrefEvent, type SettingsViewModel,
} from "../gen/remoteagent/core/v1/settings_view_pb";
import type {
  TerminalHistoryEventKind, TerminalHistorySendRequestEffect, TerminalHistoryUpdatedEffect,
} from "../gen/remoteagent/core/v1/terminal_history_pb";
import type { TerminalStreamEventKind } from "../gen/remoteagent/core/v1/transport_pb";
import { UsageScreenRequestSchema, UsageSortColumn, type UsageViewModel } from "../gen/remoteagent/core/v1/usage_view_pb";
import type { ApprovalMode, SendMode, Agent } from "../gen/remoteagent/v1/event_pb";
import { UsageRangePreset, type PlanChoice } from "../gen/remoteagent/v1/local_pb";

export * from "./host-routes";
export * from "./host-storage";
export * from "./host-media";
export * from "./host-transport";

export interface SessionWindowOptions {
  limit?: number;
  beforeSeq?: bigint;
  aroundSeq?: bigint;
  revealSeq?: bigint;
  revealRunId?: string;
  expandedGroupIds?: string[];
}

export interface CoreHostOptions {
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

const SETTINGS_TARGETS = [
  ScreenTarget.SETTINGS, ScreenTarget.MACHINE_STATUS, ScreenTarget.MACHINE_SETTINGS,
  ScreenTarget.QUOTA, ScreenTarget.DEVICES, ScreenTarget.CLIENT_DETAIL,
  ScreenTarget.USAGE, ScreenTarget.DIRECT_DIAGNOSTICS,
];

const SECURITY_TARGETS = [
  ScreenTarget.APP_ROOT, ScreenTarget.ONBOARDING, ScreenTarget.ADD_DEVICE,
  ScreenTarget.ACCOUNT_SECURITY, ScreenTarget.HANDOFF, ScreenTarget.EXIT_CONFIRM,
];

const ALL_TARGETS = [
  ScreenTarget.HOME, ScreenTarget.PROJECT, ScreenTarget.SESSION, ScreenTarget.NEW_SESSION,
  ScreenTarget.CONNECTION, ScreenTarget.SCHEDULES, ScreenTarget.SCHEDULE_DETAIL,
  ScreenTarget.SCHEDULE_FORM, ScreenTarget.SCHEDULE_SESSION_STRIP, ScreenTarget.ATTACHMENT_DRAFT,
  ...SETTINGS_TARGETS, ...SECURITY_TARGETS,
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

  private readonly storage: HostStorageBridge;
  private readonly media: HostMediaBridge;
  private readonly transport: HostTransportBridge;

  readonly securityClient: SecurityClient;
  readonly sharedFiles: HostMediaBridge["sharedFiles"];
  readonly attachments: HostMediaBridge["attachments"];

  private readonly screenVersions = new Map<ScreenTarget, number>(ALL_TARGETS.map((t) => [t, 0]));
  private readonly listeners = new Map<ScreenTarget, Set<() => void>>(ALL_TARGETS.map((t) => [t, new Set()]));
  private readonly singleCaches = new Map<ScreenTarget, { version: number; key: string; vm: unknown }>();
  private readonly mapCaches = new Map<ScreenTarget, Map<string, { version: number; vm: unknown }>>();

  private started = false;
  private startGen = 0;
  private closed = false;
  private timers = new Map<string, { id: bigint; handle: ReturnType<typeof setTimeout> }>();
  private extraListeners = new Set<() => void>();
  private extraVersion = 0;
  private clockTimer?: ReturnType<typeof setInterval>;
  private unsubscribeLocale?: () => void;
  private pendingEvents: Array<{ ev: Event; onProcessed?: () => void }> = [];
  private draining = false;
  private dirtyTargets = new Set<ScreenTarget>();
  private pendingStart = false;
  private lastProjectPrefEvent?: Event;
  private calendarMonthHistory = 0;
  private calendarDayHistory = 0;
  private nextVisibleSessionOwner = 1;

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

    this.storage = new HostStorageBridge(
      {
        isClosed: () => this.closed,
        getRemote: () => this._remote,
        getExecutor: () => this._executor,
        getGo: () => this.go,
        dispatchLifecycle: (ev, onProcessed) => this.dispatchLifecycle(ev, onProcessed),
        dispatchSchedules: (ev, onProcessed) => this.dispatchSchedules(ev, onProcessed),
        dispatchSettings: (ev, onProcessed) => this.dispatchSettings(ev, onProcessed),
        dispatchSecurity: (ev, onProcessed) => this.dispatchSecurity(ev, onProcessed),
        enqueueEvent: (ev) => this.pendingEvents.push({ ev }),
        dispatch: (ev, onProcessed) => this.dispatch(ev, onProcessed),
        detachRemote: () => this.detachRemote(),
        bumpExtra: () => this.bumpExtra(),
        acquireAndProbeMediaStorage: () => this.media.acquireAndProbeStorage(),
        forgetSessionMedia: (sid) => {
          this.media.sharedFileForgetSession(sid);
          this.media.draftForgetSession(sid);
        },
        viewAppRoot: () => this.viewAppRoot(),
        viewSchedules: () => this.viewSchedules(),
        viewScheduleForm: (key) => this.viewScheduleForm(key),
      },
      {
        hasExplicitExecutor: !!opts.executor,
        securityStore: opts.securityStore,
        securityFetch: opts.securityFetch,
        onAccountRuntimeChanged: opts.onAccountRuntimeChanged,
      },
    );
    this.media = new HostMediaBridge(
      {
        isClosed: () => this.closed,
        dispatchMedia: (ev, onProcessed) => this.dispatchMedia(ev, onProcessed),
        dispatchSession: (ev, onProcessed) => this.dispatchSession(ev, onProcessed),
        ensureSecurityBootstrapped: () => this.storage.ensureSecurityBootstrapped(),
        viewAttachmentDraft: (scope) => this.viewAttachmentDraft(scope),
        clearSessionCacheFor: (sid) => this.clearSessionCacheFor(sid),
      },
      {
        remote,
        sharedFileStore: opts.sharedFileStore,
        onDeliverLargeSharedFile: opts.onDeliverLargeSharedFile,
        attachmentStore: opts.attachmentStore,
        prepareImage: opts.prepareImage,
        probeVideoDurationMs: opts.probeVideoDurationMs,
      },
    );
    this.transport = new HostTransportBridge({
      isClosed: () => this.closed,
      isStarted: () => this.started,
      getRemote: () => this._remote,
      getExecutor: () => this._executor,
      getOwnSecExec: () => this.storage.ownSecExec,
      getSecurityClient: () => this.storage.securityClient,
      getGo: () => this.go,
      dispatchTransport: (ev, onProcessed) => this.dispatchTransport(ev, onProcessed),
      dispatchSettings: (ev, onProcessed) => this.dispatchSettings(ev, onProcessed),
      dispatchNavigation: (ev, onProcessed) => this.dispatchNavigation(ev, onProcessed),
      dispatch: (ev, onProcessed) => this.dispatch(ev, onProcessed),
      subscribe: (target, fn) => this.subscribe(target, fn),
      ensureSecurityConfigured: () => this.storage.ensureSecurityConfigured(),
      bumpExtra: () => this.bumpExtra(),
      appendNewSessionPrompt: (pk, prompt) => this.media.appendNewSessionPrompt(pk, prompt),
      start: () => this.start(),
      stop: () => this.stop(),
      setForeground: (active) => this.setForeground(active),
      setNetwork: (available, sig) => this.setNetwork(available, sig),
      reconnectNow: () => this.reconnectNow(),
      loadMoreSessions: () => this.loadMoreSessions(),
      retryList: () => this.retryList(),
      retryPrefs: () => this.retryPrefs(),
      retrySession: (sid) => this.retrySession(sid),
      fetchSessionImage: (sid, imgId, mid, env) => this.media.fetchSessionImage(sid, imgId, mid, env),
      viewConnection: () => this.viewConnection(),
      viewHome: (limit) => this.viewHome(limit),
      viewSession: (sid) => this.viewSession(sid),
    });

    this.securityClient = this.storage.securityClient;
    this.sharedFiles = this.media.sharedFiles;
    this.attachments = this.media.attachments;

    if (this._remote) this.transport.bindRemoteBridge(this._remote);

    this.dispatch(create(EventSchema, {
      domain: { case: "lifecycle", value: { event: { case: "clockUpdated", value: localCalendar(Date.now(), this.calendarMonthHistory, this.calendarDayHistory) } } },
      randomIds: randomIds(INITIAL_ENTROPY_COUNT),
      unitFloats: randomFloats(INITIAL_ENTROPY_COUNT),
    }));
    this.dispatchLifecycle({ case: "entropyProvided", value: create(EntropyProvidedSchema, { randomBytes: crypto.getRandomValues(new Uint8Array(4096)) }) });
    this.dispatchSchedules({ case: "scheduleLocalContext", value: scheduleLocalContext() });
    this.dispatchLifecycle({ case: "localeChanged", value: create(LocaleChangedEventSchema, { uiLocale: l10n.localeStore.snapshot() }) });
    this.storage.ensureSecurityConfigured();
    this.unsubscribeLocale = l10n.localeStore.subscribe(() => {
      if (!this.closed) this.dispatchLifecycle({ case: "localeChanged", value: create(LocaleChangedEventSchema, { uiLocale: l10n.localeStore.snapshot() }) });
    });
  }

  get remote(): Remote | undefined { return this._remote; }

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
    if (this._remote) {
      hosts.delete(this._remote);
      this._remote.dispose(false);
    }
    this._remote = remote;
    if (!this.explicitExecutor) this._executor = remote;
    hosts.set(remote, this);
    this.transport.bindRemoteBridge(remote);
    this.storage.allowCacheWrites();
    this.storage.markSecurityReadyIfActive();
  }

  detachRemote(): void {
    const prev = this._remote;
    this._remote = undefined;
    this._executor = this.explicitExecutor;
    if (prev) prev.dispose(false);
    this.started = false;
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
    };
    if (this._executor?.securityEffect && this._executor?.securityConfig?.() && !this.storage.isSecurityBootstrapped) {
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

  loadMoreSessions(): Promise<boolean> {
    this.dispatchNavigation({ case: "homeRetryLoad", value: create(HomeRetryLoadActionSchema) });
    return Promise.resolve(true);
  }

  retryList(): void { this.dispatchNavigation({ case: "homeRetryLoad", value: create(HomeRetryLoadActionSchema) }); }

  retryPrefs(): void {
    if (this.lastProjectPrefEvent && this.viewProject("", true).manage?.saveError) {
      this.dispatch(this.lastProjectPrefEvent);
      return;
    }
    this.dispatchNavigation({ case: "homeRetryLoad", value: create(HomeRetryLoadActionSchema) });
  }

  retrySession(sessionId: string): void { this.media.retrySession(sessionId); }
  tickClock(): void { if (!this.closed) this.dispatchLifecycle({ case: "clockUpdated", value: localCalendar(Date.now(), this.calendarMonthHistory, this.calendarDayHistory) }); }

  // --- Home, Project & NewSession Intents ---

  homeSetScope = (scopeKey: string) => this.dispatchNavigation({ case: "homeSetScope", value: create(HomeSetScopeActionSchema, { scopeKey }) });
  homeSetFilter = (query: string) => this.dispatchNavigation({ case: "homeSetFilter", value: create(HomeSetFilterActionSchema, { query }) });
  homeLoadMoreEnded = () => this.dispatchNavigation({ case: "homeLoadMoreEnded", value: create(HomeLoadMoreEndedActionSchema, {}) });
  homeRetryLoad = () => this.dispatchNavigation({ case: "homeRetryLoad", value: create(HomeRetryLoadActionSchema) });
  homeSelectSession = (sessionId: string) => this.dispatchNavigation({ case: "homeSelectSession", value: create(HomeSelectSessionActionSchema, { sessionId }) });
  homeResolveApproval = (sessionId: string, approvalId: string, allow: boolean, always: boolean, denyReason = "") =>
    this.dispatchNavigation({ case: "homeResolveApproval", value: create(HomeResolveApprovalActionSchema, { sessionId, approvalId, allow, always, denyReason }) });
  homeEditApprovalDeny = (sessionId: string, approvalId: string, denyingOpen: boolean) =>
    this.dispatchNavigation({ case: "homeEditApprovalDeny", value: create(HomeEditApprovalDenyActionSchema, { sessionId, approvalId, denyingOpen }) });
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
  newSessionSelectModel = (model: string, effort: string, standardContext?: boolean) =>
    this.dispatchNavigation({ case: "newSessionSelectModel", value: create(NewSessionSelectModelActionSchema, { model, effort, ...(standardContext !== undefined ? { standardContext } : {}) }) });
  newSessionRetryModels = (projectKey: string) => this.dispatchNavigation({ case: "newSessionRetryModels", value: create(NewSessionProjectActionSchema, { projectKey }) });
  newSessionRetrySaveConfig = (projectKey: string) => this.dispatchNavigation({ case: "newSessionRetrySaveConfig", value: create(NewSessionProjectActionSchema, { projectKey }) });
  newSessionSubmit = (projectKey: string) => {
    this.media.ensureAttachmentConfigured();
    this.dispatchNavigation({ case: "newSessionSubmit", value: create(NewSessionSubmitActionSchema, { projectKey }) });
  };
  newSessionAbandonStart = (projectKey: string) =>
    this.dispatchNavigation({ case: "newSessionAbandonStart", value: create(NewSessionProjectActionSchema, { projectKey }) });

  // --- Subdomain Action Forwarding ---

  clientInit(params: Parameters<HostStorageBridge["clientInit"]>[0]): void { this.storage.clientInit(params); }
  appRootRetryBootstrap(): void { this.storage.appRootRetryBootstrap(); }
  appRootVerifyPendingOp(): void { this.storage.appRootVerifyPendingOp(); }
  appRootDismissUpgradeNotice(): void { this.storage.appRootDismissUpgradeNotice(); }
  onboardingSetMode(mode: OnboardingMode, opts?: { initialUrl?: string; existingRepair?: boolean; existingServer?: string }): void { this.storage.onboardingSetMode(mode, opts); }
  onboardingCreateEdit(patch: { serverInput?: string; codeSavedChecked?: boolean }): void { this.storage.onboardingCreateEdit(patch); }
  onboardingCreateSubmit(params?: { serverInput?: string; setupToken?: string; confirmCodeSaved?: boolean }): void { this.storage.onboardingCreateSubmit(params); }
  onboardingJoinEdit(patch: { codeInput?: string; serverInput?: string }): void { this.storage.onboardingJoinEdit(patch); }
  onboardingJoinSubmit(params?: { rawLink?: string; serverInput?: string; codeInput?: string }): void { this.storage.onboardingJoinSubmit(params); }
  onboardingJoinConfirmSas(): void { this.storage.onboardingJoinConfirmSas(); }
  onboardingJoinCancel(): void { this.storage.onboardingJoinCancel(); }
  onboardingJoinBannerAction(): void { this.storage.onboardingJoinBannerAction(); }
  onboardingRecoveryEdit(patch: { serverInput?: string; codeSavedChecked?: boolean }): void { this.storage.onboardingRecoveryEdit(patch); }
  onboardingRecoveryAction(kind: OnboardingRecoveryActionKind, params?: { serverInput?: string; oldCode?: string }): void { this.storage.onboardingRecoveryAction(kind, params); }
  addDeviceOpen(params?: { replacesDeviceId?: string; webOrigin?: string; autoStart?: boolean }): void { this.storage.addDeviceOpen(params); }
  addDeviceClose(replacesDeviceId = ""): void { this.storage.addDeviceClose(replacesDeviceId); }
  addDeviceAction(kind: AddDeviceActionKind, params?: { flag?: boolean; deviceId?: string }): void { this.storage.addDeviceAction(kind, params); }
  accountSecurityOpen(subpage?: AccountSecuritySubpage): void { this.storage.accountSecurityOpen(subpage); }
  accountSecurityClose(): void { this.storage.accountSecurityClose(); }
  externalLogout(): void { this.storage.externalLogout(); }
  accountSecurityAction(kind: AccountSecurityActionKind, params?: { subpage?: AccountSecuritySubpage; flag?: boolean }): void { this.storage.accountSecurityAction(kind, params); }
  handoffAction(kind: HandoffActionKind, params?: { targetDeviceId?: string; flag?: boolean; recoveryCode?: string }): void { this.storage.handoffAction(kind, params); }
  exitRequest(intent: ExitIntentKind, server = ""): void { this.storage.exitRequest(intent, server); }
  exitConfirm(confirm: boolean): void { this.storage.exitConfirm(confirm); }

  scheduleRefresh = (machineId = "") => this.storage.scheduleRefresh(machineId);
  scheduleListOpen = (open: boolean) => this.storage.scheduleListOpen(open);
  scheduleSelectTask = (machineId: string, taskId: string) => this.storage.scheduleSelectTask(machineId, taskId);
  scheduleToggleEnded = (open?: boolean) => this.storage.scheduleToggleEnded(open);
  scheduleMarkRead = (tasks: Array<{ machineId: string; taskId: string }>, allFresh = false) => this.storage.scheduleMarkRead(tasks, allFresh);
  scheduleMarkUnread = (machineId: string, taskId: string, unread = true) => this.storage.scheduleMarkUnread(machineId, taskId, unread);
  scheduleDetailOpen = (machineId: string, taskId: string) => this.storage.scheduleDetailOpen(machineId, taskId);
  scheduleDetailClose = (machineId: string, taskId: string) => this.storage.scheduleDetailClose(machineId, taskId);
  scheduleDetailShowLatestResult = (machineId: string, taskId: string) => this.storage.scheduleDetailShowLatestResult(machineId, taskId);
  scheduleDetailToggleQuietGroup = (machineId: string, taskId: string, groupKey: string) => this.storage.scheduleDetailToggleQuietGroup(machineId, taskId, groupKey);
  scheduleDetailShowAllRuns = (machineId: string, taskId: string, open: boolean) => this.storage.scheduleDetailShowAllRuns(machineId, taskId, open);
  scheduleDetailOpenRun = (machineId: string, taskId: string, runId: string) => this.storage.scheduleDetailOpenRun(machineId, taskId, runId);
  scheduleOperate = (machineId: string, taskId: string, operation: ScheduleOperationKind) => this.storage.scheduleOperate(machineId, taskId, operation);
  scheduleSetNotify = (machineId: string, taskId: string, notify: boolean) => this.storage.scheduleSetNotify(machineId, taskId, notify);
  scheduleAbandonMutation = (machineId = "", taskId = "", formKey = "") => this.storage.scheduleAbandonMutation(machineId, taskId, formKey);
  scheduleRetryMutation = (machineId = "", taskId = "", formKey = "") => this.storage.scheduleRetryMutation(machineId, taskId, formKey);
  scheduleFormOpen(mode: ScheduleFormMode, opts?: { machineId?: string; taskId?: string; sessionId?: string; projectKey?: string }): string { return this.storage.scheduleFormOpen(mode, opts); }
  scheduleFormClose = (formKey: string, discard = false) => this.storage.scheduleFormClose(formKey, discard);
  scheduleFormSetNotify = (formKey: string, value: boolean) => this.storage.scheduleFormSetNotify(formKey, value);
  scheduleFormSubmit = (formKey: string, allowDuplicate = false) => this.storage.scheduleFormSubmit(formKey, allowDuplicate);
  scheduleFormSetMessage = (formKey: string, value: string) => this.storage.scheduleFormSetMessage(formKey, value);
  scheduleFormSetTitle = (formKey: string, value: string) => this.storage.scheduleFormSetTitle(formKey, value);
  scheduleFormSelectMachine = (formKey: string, machineId: string) => this.storage.scheduleFormSelectMachine(formKey, machineId);
  scheduleFormRetryModels = (formKey: string) => this.storage.scheduleFormRetryModels(formKey);
  scheduleFormSelectProject = (formKey: string, projectKey: string, machineId = "") => this.storage.scheduleFormSelectProject(formKey, projectKey, machineId);
  scheduleFormSelectAgent = (formKey: string, agent: Agent) => this.storage.scheduleFormSelectAgent(formKey, agent);
  scheduleFormSelectModel = (formKey: string, model: string, effort: string, mode?: ApprovalMode) => this.storage.scheduleFormSelectModel(formKey, model, effort, mode);
  scheduleFormUpdateTiming = (opts: Omit<Parameters<typeof create<typeof ScheduleFormUpdateTimingActionSchema>>[1], "$typeName">) => this.storage.scheduleFormUpdateTiming(opts);
  onScheduleFormClose(formKey: string, fn: () => void): () => void { return this.storage.onScheduleFormClose(formKey, fn); }
  onScheduleFormOpenTiming(formKey: string, fn: (formKey: string) => void): () => void { return this.storage.onScheduleFormOpenTiming(formKey, fn); }
  getScheduleFocus(sessionId: string) { return this.storage.getScheduleFocus(sessionId); }
  clearScheduleFocus(sessionId: string): void { this.storage.clearScheduleFocus(sessionId); }
  hasUnsavedScheduleDrafts(): boolean { return this.storage.hasUnsavedScheduleDrafts(); }

  syncBrowserPrefs(): void { this.storage.syncBrowserPrefs(); }
  setNotificationPref(patch: Omit<Partial<SetNotificationPrefEvent>, "$typeName">): void { this.storage.setNotificationPref(patch); }
  enablePushNotifications(): void { this.storage.enablePushNotifications(); }
  setAppearancePref(theme: ThemePreference): void { this.storage.setAppearancePref(theme); }
  updateClientName(deviceId: string, name: string, restoreDefault = false): void { this.storage.updateClientName(deviceId, name, restoreDefault); }
  clearClientRenameError(deviceId: string): void { this.storage.clearClientRenameError(deviceId); }
  removeDevice(deviceId: string): void { this.storage.removeDevice(deviceId); }
  deleteMachineRecords(machineId: string): void { this.storage.deleteMachineRecords(machineId); }
  clearDeviceAction(deviceId = ""): void { this.storage.clearDeviceAction(deviceId); }
  deleteAccount(clearError = false): void { this.storage.deleteAccount(clearError); }
  reportClientUpdateState(ev: Omit<Partial<ClientUpdateStateEvent>, "$typeName">): void { this.storage.reportClientUpdateState(ev); }
  checkForUpdates(): void { this.storage.checkForUpdates(); }
  openUsageScreen(machineId: string, preset = UsageRangePreset.UNSPECIFIED, customStartMs = 0n, customEndMs = 0n, opts?: { applyFocus?: boolean; focusAgent?: Agent; focusModel?: string }): void {
    this.storage.openUsageScreen(machineId, preset, customStartMs, customEndMs, opts);
  }
  retryUsageScreen(machineId: string): void { this.storage.retryUsageScreen(machineId); }
  selectUsageSort(machineId: string, sortBy: UsageSortColumn): void { this.storage.selectUsageSort(machineId, sortBy); }
  selectUsageSeries(machineId: string, seriesKey: string, toggle = true): void { this.storage.selectUsageSeries(machineId, seriesKey, toggle); }
  scrubUsage(machineId: string, bucketIndex: number, clear = false): void { this.storage.scrubUsage(machineId, bucketIndex, clear); }

  fetchSessionImage(sessionId: string, imageId: string, machineId = "", cachedEnvelope?: Uint8Array<ArrayBuffer>): Promise<SessionImageLoadedEffect> {
    return this.media.fetchSessionImage(sessionId, imageId, machineId, cachedEnvelope);
  }
  sharedFileStartDownload(sessionId: string, fileId: string, autoOpenIfStaying: boolean): void { this.media.sharedFileStartDownload(sessionId, fileId, autoOpenIfStaying); }
  sharedFilePauseDownload(sessionId: string, fileId: string): void { this.media.sharedFilePauseDownload(sessionId, fileId); }
  sharedFileCancelDownload(sessionId: string, fileId: string): void { this.media.sharedFileCancelDownload(sessionId, fileId); }
  sharedFileDeleteLocal(sessionId: string, fileId: string): void { this.media.sharedFileDeleteLocal(sessionId, fileId); }
  enterVisibleSession(sessionId: string): () => void {
    if (!sessionId || this.closed) return () => {};
    const ownerId = String(this.nextVisibleSessionOwner++);
    this.dispatchSession({
      case: "setVisibleSession",
      value: create(SetVisibleSessionActionSchema, { sessionId, ownerId }),
    });
    let left = false;
    return () => {
      if (left || this.closed) return;
      left = true;
      this.dispatchSession({
        case: "setVisibleSession",
        value: create(SetVisibleSessionActionSchema, { sessionId: "", ownerId }),
      });
    };
  }
  setVisibleSession(sessionId: string): void {
    if (this.closed) return;
    this.dispatchSession({
      case: "setVisibleSession",
      value: create(SetVisibleSessionActionSchema, { sessionId }),
    });
  }
  sharedFileForgetSession(sessionId: string): void { this.media.sharedFileForgetSession(sessionId); }
  sharedFileClearAll(): void { this.media.sharedFileClearAll(); }
  sharedFileClearAllAndWait(): Promise<void> { return this.media.sharedFileClearAllAndWait(); }
  sharedFileDurationProbed(sessionId: string, fileId: string, durationMs: number): void { this.media.sharedFileDurationProbed(sessionId, fileId, durationMs); }
  sessionImageViewerOpen = (sessionId: string, opts: { seq?: bigint; imageIndex?: number; viewerIndex?: number }) => this.media.sessionImageViewerOpen(sessionId, opts);
  sessionImageViewerNavigate = (sessionId: string, opts: { delta?: number; setIndex?: boolean; index?: number }) => this.media.sessionImageViewerNavigate(sessionId, opts);
  sessionImageViewerClose = (sessionId: string) => this.media.sessionImageViewerClose(sessionId);

  draftOpen = (scope: DraftScope, machineId = "") => this.media.draftOpen(scope, machineId);
  draftSetText = (scope: DraftScope, text: string) => this.media.draftSetText(scope, text);
  draftReserveSlots = (scope: DraftScope, reservationId: string, imageSlots: number, fileSlots: number) => this.media.draftReserveSlots(scope, reservationId, imageSlots, fileSlots);
  draftReleaseSlots = (scope: DraftScope, reservationId: string) => this.media.draftReleaseSlots(scope, reservationId);
  stageAndAddDraftItems = (scope: DraftScope, entries: readonly DraftCandidateEntry[], forceFile: boolean) => this.media.stageAndAddDraftItems(scope, entries, forceFile);
  draftRemoveItem = (scope: DraftScope, itemId: string) => this.media.draftRemoveItem(scope, itemId);
  draftRetryItem = (scope: DraftScope, itemId: string) => this.media.draftRetryItem(scope, itemId);
  draftSetOriginal = (scope: DraftScope, original: boolean) => this.media.draftSetOriginal(scope, original);
  draftForgetSession = (sessionId: string) => this.media.draftForgetSession(sessionId);
  draftClearAll = () => this.media.draftClearAll();
  draftClearAllAndWait(): Promise<void> { return this.media.draftClearAllAndWait(); }
  attachmentPauseUpload = (scope: DraftScope, itemId: string) => this.media.attachmentPauseUpload(scope, itemId);
  attachmentResumeUpload = (scope: DraftScope, itemId: string) => this.media.attachmentResumeUpload(scope, itemId);
  draftSendSession = (sessionId: string, mode: SendMode) => this.media.draftSendSession(sessionId, mode);
  draftPutBackInput = (sessionId: string, requestId: string) => this.media.draftPutBackInput(sessionId, requestId);
  draftImageViewerOpen = (scope: DraftScope, index: number) => this.media.draftImageViewerOpen(scope, index);
  draftImageViewerNavigate = (scope: DraftScope, opts: { delta?: number; setIndex?: boolean; index?: number }) => this.media.draftImageViewerNavigate(scope, opts);
  draftImageViewerClose = (scope: DraftScope) => this.media.draftImageViewerClose(scope);
  appendNewSessionPrompt = (projectKey: string, prompt: string) => this.media.appendNewSessionPrompt(projectKey, prompt);
  hasUnsavedDrafts(): boolean { return this.media.hasUnsavedDrafts(); }

  watchSession(sessionId: string): void { this.media.watchSession(sessionId); }
  unwatchSession(sessionId: string): void { this.media.unwatchSession(sessionId); }
  sessionOpen(sessionId: string, refreshModels = false, refreshSettings = false): void { this.media.sessionOpen(sessionId, refreshModels, refreshSettings); }
  sessionEditApprovalDeny(sessionId: string, approvalId: string, denyingOpen: boolean): void { this.media.sessionEditApprovalDeny(sessionId, approvalId, denyingOpen); }
  sessionResolveApproval(sessionId: string, approvalId: string, allow: boolean, always: boolean, denyReason = ""): void { this.media.sessionResolveApproval(sessionId, approvalId, allow, always, denyReason); }
  sessionToggleQuestionOption(sessionId: string, questionId: string, optionNum: number): void { this.media.sessionToggleQuestionOption(sessionId, questionId, optionNum); }
  sessionAnswerQuestion(sessionId: string, questionId: string, optionNum = 0, optionNums: number[] = []): void { this.media.sessionAnswerQuestion(sessionId, questionId, optionNum, optionNums); }
  sessionAnswerPlan(sessionId: string, choice: PlanChoice): void { this.media.sessionAnswerPlan(sessionId, choice); }
  sessionSimpleCommand(sessionId: string, kind: SessionSimpleCommandKind): void { this.media.sessionSimpleCommand(sessionId, kind); }
  sessionRename(sessionId: string, title: string): void { this.media.sessionRename(sessionId, title); }
  sessionSetApprovalMode(sessionId: string, mode: ApprovalMode): void { this.media.sessionSetApprovalMode(sessionId, mode); }
  sessionSetModel(sessionId: string, model: string, effort = ""): void { this.media.sessionSetModel(sessionId, model, effort); }
  sessionRetryCommand(sessionId: string, slotKey: string): void { this.media.sessionRetryCommand(sessionId, slotKey); }
  sessionAbandonCommand(slotKey: string, sessionId: string): void { this.media.sessionAbandonCommand(slotKey, sessionId); }
  sessionCancelTrayItem(sessionId: string, requestId: string): void { this.media.sessionTrayItem("sessionCancelTrayItem", sessionId, requestId); }
  sessionIgnoreTrayItem(sessionId: string, requestId: string): void { this.media.sessionTrayItem("sessionIgnoreTrayItem", sessionId, requestId); }
  sessionPromoteTrayItem(sessionId: string, requestId: string): void { this.media.sessionTrayItem("sessionPromoteTrayItem", sessionId, requestId); }
  sessionRestoreTrayItem(sessionId: string, requestId: string): void { this.media.sessionTrayItem("sessionRestoreTrayItem", sessionId, requestId); }
  sessionRetryTrayItem(sessionId: string, requestId: string): void { this.media.sessionTrayItem("sessionRetryTrayItem", sessionId, requestId); }
  sessionResumeTrayItem(sessionId: string, requestId: string): void { this.media.sessionTrayItem("sessionResumeTrayItem", sessionId, requestId); }
  sessionCancelAllPaused(sessionId: string): void { this.media.sessionTrayAll("sessionCancelAllPaused", sessionId); }
  sessionUndoCancel(sessionId: string): void { this.media.sessionTrayAll("sessionUndoCancel", sessionId); }
  sessionLoadEarlier(sessionId: string): void { this.media.sessionLoadEarlier(sessionId); }
  onRestoreComposer(sessionId: string, fn: (eff: SessionRestoreComposerEffect) => void): () => void { return this.media.onRestoreComposer(sessionId, fn); }

  refreshDevices(): Promise<void> { return this.transport.refreshDevices(); }
  pushRpc(req: Omit<MessageInitShape<typeof PushRpcActionSchema>, "opId">): Promise<PushRpcResultEffect> { return this.transport.pushRpc(req); }
  directError(machineId: string): string { return this.transport.directError(machineId); }
  onCleanupPicker(fn: (eff: PrepareCleanupSessionEffect) => void): () => void { return this.transport.onCleanupPicker(fn); }
  watchMachineStatus(machineId: string, mode: MachinePollMode): () => void { return this.transport.watchMachineStatus(machineId, mode); }
  retryMachineStatus(machineId: string): void { this.transport.retryMachineStatus(machineId); }
  selectMachineStatusTab(machineId: string, tab: MachineUsageTab): void { this.transport.selectMachineStatusTab(machineId, tab); }
  scrubMachineStatus(machineId: string, kind: MachineChartKind, pointIndex: number, clear = false): void { this.transport.scrubMachineStatus(machineId, kind, pointIndex, clear); }
  cleanupMachineStatus(machineId: string): void { this.transport.cleanupMachineStatus(machineId); }
  machineSettingsOpen(machineId: string): void { this.transport.machineSettingsOpen(machineId); }
  machineSettingsSelectAgent(machineId: string, agent: Agent): void { this.transport.machineSettingsSelectAgent(machineId, agent); }
  toggleMachineAgent(machineId: string, agent: Agent, enabled: boolean): void { this.transport.toggleMachineAgent(machineId, agent, enabled); }
  updateMachineAgentDefaults(machineId: string, agent: Agent, patch: { model?: string; effort?: string; mode?: ApprovalMode }): void { this.transport.updateMachineAgentDefaults(machineId, agent, patch); }
  updateMachineDaemonSettings(machineId: string, patch: { approvalTimeoutSeconds?: number; idleCloseMinutes?: number; imageUploadQuotaBytes?: bigint; cleanImages?: boolean }): void {
    this.transport.updateMachineDaemonSettings(machineId, patch);
  }
  updateDirectPreference(machineId: string, enabled: boolean): void { this.transport.updateDirectPreference(machineId, enabled); }
  retryDirectNow(machineId: string): Promise<boolean> { return this.transport.retryDirectNow(machineId); }
  refreshDirectDiagnostics(machineId: string): void { this.transport.refreshDirectDiagnostics(machineId); }
  sendTerminalStream(terminalId: string, kind: TerminalStreamEventKind, opened: boolean): void { this.transport.sendTerminalStream(terminalId, kind, opened); }
  onTerminalReopen(terminalId: string, fn: () => void): () => void { return this.transport.onTerminalReopen(terminalId, fn); }
  sendTerminalHistory(terminalId: string, kind: TerminalHistoryEventKind, rawPage?: Uint8Array<ArrayBuffer>): void { this.transport.sendTerminalHistory(terminalId, kind, rawPage); }
  onTerminalHistorySendRequest(terminalId: string, fn: (req: TerminalHistorySendRequestEffect) => void): () => void { return this.transport.onTerminalHistorySendRequest(terminalId, fn); }
  onTerminalHistoryUpdated(terminalId: string, fn: (upd: TerminalHistoryUpdatedEffect) => void): () => void { return this.transport.onTerminalHistoryUpdated(terminalId, fn); }
  startConnCheck(): void { this.transport.startConnCheck(); }
  stopConnCheck(): void { this.transport.stopConnCheck(); }

  // --- Subscriptions & ViewModel lookups ---

  subscribeExtra(fn: () => void): () => void {
    this.extraListeners.add(fn);
    return () => { this.extraListeners.delete(fn); };
  }

  getExtraVersion(): number { return this.extraVersion; }

  private bumpExtra(): void {
    this.extraVersion++;
    for (const fn of [...this.extraListeners]) fn();
  }

  subscribe(target: ScreenTarget, fn: () => void): () => void {
    const set = this.listeners.get(target);
    if (!set) return () => {};
    set.add(fn);
    return () => { set.delete(fn); };
  }

  version(target: ScreenTarget): number { return this.screenVersions.get(target) ?? 0; }

  private clearSessionCacheFor(sessionId: string): void {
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
  viewNewSession(projectKey = ""): NewSessionViewModel { return this.cachedSingle(ScreenTarget.NEW_SESSION, projectKey, "newSession", () => ({ case: "newSession", value: create(NewSessionScreenRequestSchema, { projectKey }) })); }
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

  viewSchedules(endedLimit = 0): SchedulesViewModel { return this.cachedSingle(ScreenTarget.SCHEDULES, String(endedLimit), "schedules", () => ({ case: "schedules", value: create(SchedulesScreenRequestSchema, { endedLimit }) })); }
  viewScheduleDetail(machineId: string, taskId: string, earlierRunsLimit = 10): ScheduleDetailViewModel {
    return this.cachedSingle(ScreenTarget.SCHEDULE_DETAIL, `${machineId}\0${taskId}\0${earlierRunsLimit}`, "scheduleDetail", () => ({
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
    } else if (ev.domain.case === "navigation") {
      const navCase = ev.domain.value.event.case;
      if (navCase === "newSessionSubmit") this.pendingStart = true;
      else if (navCase === "projectTogglePin" || navCase === "projectToggleHide" || navCase === "projectAdd") {
        this.lastProjectPrefEvent = ev;
      }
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
              this.handleEffect(eff);
            }
          } finally {
            next.onProcessed?.();
          }
        }
        this.flushRenders();
      }
    } finally {
      this.draining = false;
    }
  }

  private handleEffect(eff: Effect): void {
    switch (eff.domain.case) {
      case "lifecycle":
        this.handleLifecycleEffect(eff.domain.value);
        break;
      case "storage":
        this.storage.handleStorageEffect(eff.domain.value);
        break;
      case "media":
        this.media.handleEffect(eff.domain.value);
        break;
      case "transport":
        this.transport.handleEffect(eff.domain.value);
        break;
      case "security":
        this.storage.handleSecurityEffect(eff.domain.value);
        break;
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

    if (targets.includes(ScreenTarget.CONNECTION) || targets.includes(ScreenTarget.HOME)) {
      if (!targets.includes(ScreenTarget.SESSION)) {
        const hasSessionListeners = (this.listeners.get(ScreenTarget.SESSION)?.size ?? 0) > 0;
        const sessionCache = this.mapCaches.get(ScreenTarget.SESSION);
        if (this.media.watchedSessionCount === 0) {
          // Core omits SCREEN_TARGET_SESSION when no session is watched/opened;
          // invalidate only if a cached view or subscriber exists so un-watched
          // not-found lookups refresh once sessions arrive.
          if ((sessionCache?.size ?? 0) > 0 || hasSessionListeners) {
            this.invalidateTarget(ScreenTarget.SESSION);
            if (hasSessionListeners) targets.push(ScreenTarget.SESSION);
          }
        } else if (sessionCache && sessionCache.size > 0) {
          // While sessions are watched, Core emits SCREEN_TARGET_SESSION whenever
          // a watched session changes; only evict stale not-found entries.
          for (const [k, entry] of sessionCache) {
            if (!(entry.vm as SessionViewModel).header?.found) sessionCache.delete(k);
          }
        }
      }
      for (const st of SETTINGS_TARGETS) {
        if (!targets.includes(st)) {
          const hasListeners = (this.listeners.get(st)?.size ?? 0) > 0;
          const hasCache = this.singleCaches.has(st) || (this.mapCaches.get(st)?.size ?? 0) > 0;
          if (hasListeners || hasCache) {
            this.invalidateTarget(st);
            if (hasListeners) targets.push(st);
          }
        }
      }
    }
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
    this.singleCaches.clear();
    this.mapCaches.clear();
    this.extraListeners.clear();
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

function useExtraVersion(host: CoreHost): number {
  const subscribe = useCallback((fn: () => void) => host.subscribeExtra(fn), [host]);
  const getSnapshot = useCallback(() => host.getExtraVersion(), [host]);
  return useSyncExternalStore(subscribe, getSnapshot);
}

export function useHomeView(host: CoreHost, endedLimit = 0): HomeViewModel {
  const version = useScreenVersion(host, ScreenTarget.HOME);
  return useMemo(() => host.viewHome(endedLimit), [host, version, endedLimit]);
}

export function useProjectView(host: CoreHost, projectKey: string, manage: boolean, machineId = "", pickerKey = ""): ProjectViewModel {
  const version = useScreenVersion(host, ScreenTarget.PROJECT);
  return useMemo(() => host.viewProject(projectKey, manage, machineId, pickerKey), [host, version, projectKey, manage, machineId, pickerKey]);
}

export function useNewSessionView(host: CoreHost, projectKey = ""): NewSessionViewModel {
  const version = useScreenVersion(host, ScreenTarget.NEW_SESSION);
  return useMemo(() => host.viewNewSession(projectKey), [host, version, projectKey]);
}

export function useConnectionView(host: CoreHost): ConnectionViewModel {
  const version = useScreenVersion(host, ScreenTarget.CONNECTION);
  return useMemo(() => host.viewConnection(), [host, version]);
}

export function useSessionHeader(host: CoreHost, sessionId: string): SessionHeaderView | undefined {
  const subscribe = useCallback((cb: () => void) => (sessionId ? host.subscribe(ScreenTarget.SESSION, cb) : () => {}), [host, sessionId]);
  const version = useSyncExternalStore(subscribe, () => (sessionId ? host.version(ScreenTarget.SESSION) : 0));
  return useMemo(() => (sessionId ? host.viewSessionHeader(sessionId) : undefined), [host, version, sessionId]);
}

export function useSessionView(
  host: CoreHost, sessionId: string, window?: SessionWindowOptions,
  openOpts?: { refreshModels?: boolean; refreshSettings?: boolean },
): SessionViewModel {
  const refreshModels = !!openOpts?.refreshModels;
  const refreshSettings = !!openOpts?.refreshSettings;
  useEffect(() => {
    if (!sessionId) return;
    host.watchSession(sessionId);
    host.sessionOpen(sessionId, refreshModels, refreshSettings);
    return () => host.unwatchSession(sessionId);
  }, [host, sessionId, refreshModels, refreshSettings]);
  const version = useScreenVersion(host, ScreenTarget.SESSION);
  const limit = window?.limit;
  const beforeSeq = window?.beforeSeq;
  const aroundSeq = window?.aroundSeq;
  const revealSeq = window?.revealSeq;
  const revealRunId = window?.revealRunId;
  const expandedKey = (window?.expandedGroupIds ?? []).join(",");
  return useMemo(
    () => host.viewSession(sessionId, { limit, beforeSeq, aroundSeq, revealSeq, revealRunId, expandedGroupIds: expandedKey ? expandedKey.split(",") : [] }),
    [host, version, sessionId, limit, beforeSeq, aroundSeq, revealSeq, revealRunId, expandedKey],
  );
}

export function useSchedulesView(host: CoreHost, endedLimit = 0): SchedulesViewModel {
  const version = useScreenVersion(host, ScreenTarget.SCHEDULES);
  return useMemo(() => host.viewSchedules(endedLimit), [host, version, endedLimit]);
}

export function useScheduleDetailView(host: CoreHost, machineId: string, taskId: string, earlierRunsLimit = 10): ScheduleDetailViewModel {
  const version = useScreenVersion(host, ScreenTarget.SCHEDULE_DETAIL);
  return useMemo(() => host.viewScheduleDetail(machineId, taskId, earlierRunsLimit), [host, version, machineId, taskId, earlierRunsLimit]);
}

export function useScheduleFormView(host: CoreHost, formKey = ""): ScheduleFormViewModel {
  const version = useScreenVersion(host, ScreenTarget.SCHEDULE_FORM);
  return useMemo(() => host.viewScheduleForm(formKey), [host, version, formKey]);
}

export function useScheduleSessionStripView(host: CoreHost, sessionId: string): ScheduleSessionStripViewModel {
  const version = useScreenVersion(host, ScreenTarget.SCHEDULE_SESSION_STRIP);
  return useMemo(() => host.viewScheduleSessionStrip(sessionId), [host, version, sessionId]);
}

export function useSettingsView(host: CoreHost): SettingsViewModel {
  const version = useScreenVersion(host, ScreenTarget.SETTINGS);
  return useMemo(() => host.viewSettings(), [host, version]);
}

export function useMachineStatusView(host: CoreHost, machineId: string, mode: MachinePollMode = MachinePollMode.LIVE): MachineStatusViewModel {
  useEffect(() => host.watchMachineStatus(machineId, mode), [host, machineId, mode]);
  const version = useScreenVersion(host, ScreenTarget.MACHINE_STATUS);
  return useMemo(() => host.viewMachineStatus(machineId), [host, version, machineId]);
}

export function useMachineSettingsView(host: CoreHost, machineId: string): MachineSettingsViewModel {
  useEffect(() => { if (machineId) host.machineSettingsOpen(machineId); }, [host, machineId]);
  const version = useScreenVersion(host, ScreenTarget.MACHINE_SETTINGS);
  return useMemo(() => host.viewMachineSettings(machineId), [host, version, machineId]);
}

export function useQuotaView(host: CoreHost, machineId: string): QuotaViewModel {
  const version = useScreenVersion(host, ScreenTarget.QUOTA);
  return useMemo(() => host.viewQuota(machineId), [host, version, machineId]);
}

export function useDevicesView(host: CoreHost): DevicesViewModel {
  const version = useScreenVersion(host, ScreenTarget.DEVICES);
  return useMemo(() => host.viewDevices(), [host, version]);
}

export function useClientDetailView(host: CoreHost, deviceId: string): ClientDetailViewModel {
  const version = useScreenVersion(host, ScreenTarget.CLIENT_DETAIL);
  return useMemo(() => host.viewClientDetail(deviceId), [host, version, deviceId]);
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
  const version = useScreenVersion(host, ScreenTarget.USAGE);
  return useMemo(
    () => host.viewUsage({ machineId: req.machineId, focusAgent: req.focusAgent, focusModel: req.focusModel, preset, customStartMs, customEndMs }),
    [host, version, req.machineId, req.focusAgent, req.focusModel, preset, customStartMs, customEndMs],
  );
}

export function useDirectError(host: CoreHost, machineId: string): string {
  useExtraVersion(host);
  return host.directError(machineId);
}

export function useDirectDiagnosticsView(host: CoreHost, machineId: string): DirectDiagnosticsViewModel {
  const version = useScreenVersion(host, ScreenTarget.DIRECT_DIAGNOSTICS);
  return useMemo(() => host.viewDirectDiagnostics(machineId), [host, version, machineId]);
}

export function useAttachmentDraftView(host: CoreHost, scope: DraftScope): AttachmentDraftViewModel {
  const version = useScreenVersion(host, ScreenTarget.ATTACHMENT_DRAFT);
  const kind = scope.kind;
  const id = scope.id;
  return useMemo(() => host.viewAttachmentDraft(create(DraftScopeSchema, { kind, id })), [host, version, kind, id]);
}

export function useAppRootView(host: CoreHost): AppRootViewModel {
  const version = useScreenVersion(host, ScreenTarget.APP_ROOT);
  return useMemo(() => host.viewAppRoot(), [host, version]);
}

export function useOnboardingView(host: CoreHost): OnboardingViewModel {
  const version = useScreenVersion(host, ScreenTarget.ONBOARDING);
  return useMemo(() => host.viewOnboarding(), [host, version]);
}

export function useAddDeviceView(host: CoreHost): AddDeviceViewModel {
  const version = useScreenVersion(host, ScreenTarget.ADD_DEVICE);
  return useMemo(() => host.viewAddDevice(), [host, version]);
}

export function useAccountSecurityView(host: CoreHost): AccountSecurityViewModel {
  const version = useScreenVersion(host, ScreenTarget.ACCOUNT_SECURITY);
  return useMemo(() => host.viewAccountSecurity(), [host, version]);
}

export function useHandoffView(host: CoreHost): HandoffViewModel {
  const version = useScreenVersion(host, ScreenTarget.HANDOFF);
  return useMemo(() => host.viewHandoff(), [host, version]);
}

export function useExitConfirmView(host: CoreHost): ExitConfirmView {
  const version = useScreenVersion(host, ScreenTarget.EXIT_CONFIRM);
  return useMemo(() => host.viewExitConfirm(), [host, version]);
}
