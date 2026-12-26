import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import type { ImagePrepareFn } from "../attachment-executor";
import type { AttachmentStore } from "../attachment-store";
import { RemoteDisposedError, type Remote } from "../remote";
import type { SharedFileStore } from "../shared-file-store";
import { CoreHostActions } from "./host-actions";
import { HostLifecycle } from "./host-lifecycle";
import { HostMediaBridge } from "./host-media";
import { defaultRaceTimeout, navigateToCoreRoute, type Go } from "./host-routes";
import { HostStorageBridge, readStoredScope } from "./host-storage";
import { HostTransportBridge, type CoreExecutor } from "./host-transport";
import {
  HostViewCache,
  type ScreenReq,
  type SessionWindowOptions,
  type UsageViewRequest,
  type ViewCase,
} from "./host-view-cache";
import type { WasmAppCore } from "./projection";
import { getCore } from "./runtime";
import { buildEntropyProvided, type SecurityClient } from "./security-client";
import type { SecurityStoreV4 } from "./security-store-v4";
import {
  EffectBatchSchema, EventSchema, NavigateRoute, NetworkChangedEventSchema,
  ScreenSchema, ScreenTarget, SyncLifecycleActionSchema, SyncLifecycleKind,
  ViewModelSchema,
  type Effect, type Event, type LifecycleEffect, type LifecycleEvent,
  type MediaEvent, type NavigationEvent, type ScheduleEvent,
  type SecurityEvent, type SessionEvent, type SettingsEvent, type TimerKind, type TransportEvent,
} from "../gen/remoteagent/core/v1/app_pb";
import type { DraftScope } from "../gen/remoteagent/core/v1/attachments_pb";
import { SecurityForegroundEventSchema } from "../gen/remoteagent/core/v1/security_pb";
import type { AccountRuntimeChangedEffect } from "../gen/remoteagent/core/v1/security_view_pb";

export * from "./host-routes";
export * from "./host-storage";
export * from "./host-media";
export * from "./host-transport";
export * from "./host-view-cache";
export * from "./hooks";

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

/**
 * Single-threaded main-thread Core shell wrapping Go's WasmAppCore.
 * Coordinates host lifecycle, screen ViewModel caches & subscriptions, and routes
 * Effect batches across the storage/security, media/attachment, and transport bridges.
 */
export class CoreHost extends CoreHostActions {
  static readonly WARM_BOOTSTRAP_CACHE_TIMEOUT_MS = 150;
  static readonly WARM_SCHEDULE_CACHE_TIMEOUT_MS = 120;

  private readonly core: WasmAppCore;
  private readonly views: HostViewCache;
  private readonly lifecycle: HostLifecycle;
  private _remote?: Remote;
  private _executor?: CoreExecutor;
  private readonly explicitExecutor?: CoreExecutor;
  private readonly onEffect?: (effect: Effect) => void;
  private readonly explicitScopeHmacKey?: Uint8Array;
  private go?: Go;

  readonly storage: HostStorageBridge;
  readonly media: HostMediaBridge;
  protected readonly transport: HostTransportBridge;

  readonly securityClient: SecurityClient;
  readonly sharedFiles: HostMediaBridge["sharedFiles"];
  readonly attachments: HostMediaBridge["attachments"];

  private started = false;
  private startGen = 0;
  private closed = false;
  private pendingEvents: Array<{ ev: Event; onProcessed?: () => void }> = [];
  private draining = false;
  private pendingStartProjectKey?: string;

  constructor(remote?: Remote, opts: CoreHostOptions = {}) {
    super();
    this.core = getCore().newAppCore();
    this.views = new HostViewCache({
      queryView: <T>(screen: ScreenReq, expectedCase: ViewCase): T => this.queryView<T>(screen, expectedCase),
      onOpenScheduleForm: (formKey) => this.storage.trackOpenScheduleFormKey(formKey),
    });
    const shellReqs = this.viewAppRoot().shellRequirements;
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
    this.lifecycle = new HostLifecycle(
      {
        isClosed: () => this.closed,
        isStarted: () => this.started,
        dispatchEvent: (ev) => this.dispatch(ev),
        dispatchLifecycle: (ev) => this.dispatchLifecycle(ev),
        dispatchSchedules: (ev) => this.dispatchSchedules(ev),
        clearMachinePollTimers: () => this.transport.clearMachinePollTimers(),
      },
      shellReqs?.calendarMonthHistory ?? 0,
      shellReqs?.calendarDayHistory ?? 0,
    );

    this.securityClient = this.storage.securityClient;
    this.sharedFiles = this.media.sharedFiles;
    this.attachments = this.media.attachments;

    if (this._remote) this._remote.attachHost(this);

    this.lifecycle.bootstrapInitialContext();
    this.storage.ensureSecurityConfigured();
  }

  // --- Remote accessors, subscriptions & domain dispatchers ---

  get remote(): Remote | undefined { return this._remote; }
  getRemoteVersion = (): number => this.lifecycle.remoteVersion;
  isRemoteDetached(remote: Remote): boolean { return this.lifecycle.isRemoteDetached(remote); }
  subscribeRemote = (fn: () => void): (() => void) => this.lifecycle.subscribeRemote(fn);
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

  setNavigator(go?: Go): void { this.go = go; }
  setOnAccountRuntimeChanged(fn?: (eff: AccountRuntimeChangedEffect) => void): void { this.storage.setOnAccountRuntimeChanged(fn); }
  get lastRuntimeEffect(): AccountRuntimeChangedEffect | undefined { return this.storage.lastRuntimeEffect; }
  set lastRuntimeEffect(v: AccountRuntimeChangedEffect | undefined) { this.storage.lastRuntimeEffect = v; }
  get onAccountRuntimeChanged(): ((eff: AccountRuntimeChangedEffect) => void) | undefined { return this.storage.onAccountRuntimeChanged; }
  set onAccountRuntimeChanged(fn: ((eff: AccountRuntimeChangedEffect) => void) | undefined) { this.storage.onAccountRuntimeChanged = fn; }

  // --- Remote Attach / Detach & Lifecycle Triggers ---

  attachRemote(remote: Remote): void {
    if (this._remote === remote) return;
    const hadRemote = !!this._remote;
    const prev = this._remote;
    this._remote = remote;
    if (!this.explicitExecutor) this._executor = remote;
    if (prev) {
      this.lifecycle.markRemoteDetached(prev);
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
    this.lifecycle.notifyRemoteChanged();
    if (prev) prev.dispose(false);
  }

  detachRemote(): void {
    const prev = this._remote;
    this._remote = undefined;
    this._executor = this.explicitExecutor;
    if (prev) {
      this.lifecycle.markRemoteDetached(prev);
      hosts.delete(prev);
    }
    this.started = false;
    this.startGen++;
    this.pendingStartProjectKey = undefined;
    this.clearScheduleRunOpenedFromList();
    this.lifecycle.stopClock();
    this.lifecycle.notifyRemoteChanged();
    if (prev) prev.dispose(false);
    this.storage.resetOnDetach();
    this.media.resetOnDetach();
    this.transport.resetOnDetach();
    this.lifecycle.clearTimers();
    this.views.invalidateAll();
  }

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
    this.lifecycle.startClock();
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
    if (!this.started && !this.lifecycle.hasActiveTimers) return;
    this.started = false;
    this.startGen++;
    this.lifecycle.clearTimers();
    this.lifecycle.stopClock();
    this.securityClient.rejectAll();
    if (!this.closed) this.dispatchLifecycle({ case: "syncLifecycle", value: create(SyncLifecycleActionSchema, { kind: SyncLifecycleKind.STOP }) });
    this.media.rejectImageWaiters();
    this.transport.rejectPushWaiters();
  }

  setForeground(active: boolean): void {
    if (this.closed) return;
    if (active) this.lifecycle.emitClock();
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

  fireActiveTimer(kind: TimerKind, key = ""): boolean {
    return this.lifecycle.fireActiveTimer(kind, key);
  }

  // --- Subscriptions & ViewModel Lookups (delegated to HostViewCache) ---

  subscribe(target: ScreenTarget, fn: () => void): () => void { return this.views.subscribe(target, fn); }
  version(target: ScreenTarget): number { return this.views.version(target); }
  clearSessionCacheFor(sessionId: string): void { this.views.clearSessionCacheFor(sessionId); }

  viewAppRoot() { return this.views.viewAppRoot(); }
  viewOnboarding() { return this.views.viewOnboarding(); }
  viewAddDevice() { return this.views.viewAddDevice(); }
  viewAccountSecurity() { return this.views.viewAccountSecurity(); }
  viewHandoff() { return this.views.viewHandoff(); }
  viewExitConfirm() { return this.views.viewExitConfirm(); }
  viewHome(endedLimit = 0) { return this.views.viewHome(endedLimit); }
  viewProject(machineId = "", pickerKey = "") { return this.views.viewProject(machineId, pickerKey); }
  viewNewSession(projectKey = "") { return this.views.viewNewSession(projectKey); }
  viewAttachmentDraft(scope: DraftScope) { return this.views.viewAttachmentDraft(scope); }
  viewConnection() { return this.views.viewConnection(); }
  viewSession(sessionId: string, window?: SessionWindowOptions) { return this.views.viewSession(sessionId, window); }
  viewSessionHeader(sessionId: string) { return this.views.viewSessionHeader(sessionId); }
  viewSchedules(endedLimit = 0) { return this.views.viewSchedules(endedLimit); }
  viewScheduleDetail(machineId: string, taskId: string, earlierRunsLimit = 10) { return this.views.viewScheduleDetail(machineId, taskId, earlierRunsLimit); }
  viewScheduleForm(formKey = "") { return this.views.viewScheduleForm(formKey); }
  viewScheduleSessionStrip(sessionId: string) { return this.views.viewScheduleSessionStrip(sessionId); }
  viewSettings() { return this.views.viewSettings(); }
  viewMachineStatus(machineId: string) { return this.views.viewMachineStatus(machineId); }
  viewMachineSettings(machineId: string) { return this.views.viewMachineSettings(machineId); }
  viewQuota(machineId: string) { return this.views.viewQuota(machineId); }
  viewDevices() { return this.views.viewDevices(); }
  viewClientDetail(deviceId: string) { return this.views.viewClientDetail(deviceId); }
  viewDirectDiagnostics(machineId: string) { return this.views.viewDirectDiagnostics(machineId); }
  viewUsage(req: UsageViewRequest) { return this.views.viewUsage(req); }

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
      if (navCase === "newSessionSubmit") {
        this.pendingStartProjectKey = ev.domain.value.event.value.projectKey;
      } else if (navCase === "newSessionClose" || navCase === "newSessionAbandonStart") {
        this.pendingStartProjectKey = undefined;
      }
    }

    this.pendingEvents.push({ ev, onProcessed });
    if (this.draining) return;

    this.draining = true;
    try {
      while ((this.pendingEvents.length > 0 || this.dirtyTargets.size > 0) && !this.closed) {
        while (this.pendingEvents.length > 0 && !this.closed) {
          const next = this.pendingEvents.shift()!;
          const isSubmit =
            next.ev.domain.case === "navigation" && next.ev.domain.value.event.case === "newSessionSubmit";
          const hadNewSessionDirty = this.dirtyTargets.has(ScreenTarget.NEW_SESSION);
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
            if (
              !this.closed &&
              this.pendingStartProjectKey !== undefined &&
              (isSubmit || (!hadNewSessionDirty && this.dirtyTargets.has(ScreenTarget.NEW_SESSION)))
            ) {
              const ns = this.viewNewSession(this.pendingStartProjectKey);
              if (!ns.busy && !ns.draft?.sending) {
                this.pendingStartProjectKey = undefined;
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

      case "scheduleTimer":
        this.lifecycle.scheduleTimer(val.value.timerId, val.value.kind, val.value.key, val.value.delayMs);
        break;

      case "cancelTimer":
        this.lifecycle.cancelTimer(val.value.timerId, val.value.kind, val.value.key);
        break;

      case "navigate": {
        const nav = val.value;
        const replaceSession = nav.route === NavigateRoute.SESSION && this.pendingStartProjectKey !== undefined;
        if (nav.route !== NavigateRoute.SESSION || nav.sessionId) this.pendingStartProjectKey = undefined;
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

  private queryView<T>(screen: ScreenReq, expectedCase: ViewCase): T {
    const req = create(ScreenSchema, { screen } as Parameters<typeof create<typeof ScreenSchema>>[1]);
    const vm = fromBinary(ViewModelSchema, this.core.view(toBinary(ScreenSchema, req)));
    if (vm.view.case !== expectedCase) throw new Error("unexpected view model case: " + vm.view.case);
    return vm.view.value as T;
  }

  private get dirtyTargets(): Set<ScreenTarget> { return this.views.dirtyTargets; }
  private invalidateTarget(target: ScreenTarget): void { this.views.invalidateTarget(target); }
  private flushRenders(): void { this.views.flushRenders(); }

  dispose(): void {
    if (this.closed) return;
    this.lifecycle.unsubscribeLocale();
    this.stop();
    this.closed = true;
    this.pendingEvents = [];
    this.views.dispose();
    this.lifecycle.dispose();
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
