import { create } from "@bufbuild/protobuf";
import { errorMessage } from "../crypto";
import { describeBrowser } from "../devices";
import { clearEventCache, clearOpenSessions } from "../eventcache";
import {
  pushPrefs, pushState, pushSupported,
  restorePushPrefs, setPushPrefs, unregisterPushOnExit, type PushPrefs,
} from "../push";
import { getPalette, getTheme, setPalette, setTheme, type Palette, type Theme } from "../theme";
import { checkUpdate } from "../update";
import { requestAuthorityPersistence, SecurityClient } from "./security-client";
import { dispatchSecurityEffect, WebSecurityExecutor } from "./security-executor";
import {
  clearAccountMediaCaches,
  registerActiveCacheWriteBlocker,
  registerActiveEventCacheClearer,
  securityStoreV4,
  type SecurityStoreV4,
} from "./security-store-v4";
import {
  decodeBytesBase64, defaultRaceTimeout, dispatchScheduleNavigate,
  encodeBytesBase64, localTimeZoneId, parseWarmTaskRoute, USAGE_CACHE_PRESETS,
} from "./host-routes";
import type { Remote } from "../remote";
import type { CoreHost } from "./host";
import {
  CacheBootstrapLoadedEventSchema, CacheEventsLoadedEventSchema, EventSchema,
  type CacheBootstrapLoadedEvent, type SecurityEffect, type StorageEffect,
} from "../gen/remoteagent/core/v1/app_pb";
import { SecurityConfigEventSchema } from "../gen/remoteagent/core/v1/security_pb";
import {
  AccountCachesClearedEventSchema, AccountSecurityActionKind, AccountSecurityBannerAction, AccountSecuritySubpage,
  AddDeviceActionKind, AddDeviceStep, AppRootStage, CreateAccountStep,
  ExitConfirmStep, ExitIntentKind, ExternalLogoutEventSchema,
  HandoffActionKind, HandoffRole, JoinPairingStep, OnboardingMode,
  OnboardingRecoveryActionKind, PushUnregisteredEventSchema,
  SecurityBannerAction, SecurityBannerTone, SecurityRecoveryPhase, StoragePersistResultEventSchema,
  type AccountRuntimeChangedEffect, type AccountSecurityViewModel, type AddDeviceViewModel,
  type AppRootViewModel, type ExitConfirmView, type HandoffViewModel, type OnboardingViewModel,
} from "../gen/remoteagent/core/v1/security_view_pb";
import {
  ScheduleBoolActionSchema, ScheduleCacheLoadedEventSchema, ScheduleCacheWrittenEventSchema,
  ScheduleFormBoolActionSchema, ScheduleFormOpenActionSchema, ScheduleSeenLoadedEventSchema,
  type ScheduleFormMode,
} from "../gen/remoteagent/core/v1/schedules_view_pb";
import {
  ConnectionQualityLoadedEventSchema,
  NotificationPermissionState, PalettePreference, PushPrefsAppliedEventSchema, PushRegistrationState,
  RunningSendPreference, SetAppearancePrefEventSchema, SetNotificationPrefEventSchema,
  SetPalettePrefEventSchema, SetRunningSendPrefEventSchema, ThemePreference,
} from "../gen/remoteagent/core/v1/settings_view_pb";
import {
  UsageCacheLoadedEventSchema, UsageCacheWrittenEventSchema, UsageSortColumn,
} from "../gen/remoteagent/core/v1/usage_view_pb";
import { UsageRangePreset } from "../gen/remoteagent/v1/local_pb";

const SCOPE_STORAGE_KEY = "ra-scope";
const CONN_QUALITY_STORAGE_KEY = "ra-conn-quality-v1";
const RUNNING_SEND_STORAGE_KEY = "ra-running-send";

const ACCOUNT_LOCAL_STORAGE_KEYS = [
  SCOPE_STORAGE_KEY,
  CONN_QUALITY_STORAGE_KEY,
  "ra-push",
  "schedule-ended-open",
] as const;

const ACCOUNT_LOCAL_STORAGE_PREFIXES = [
  "ra-usage-cache:",
  "ra-schedule-seen:",
  "remote-agent-direct:",
] as const;

export function clearAccountLocalStorage(preserveServer = ""): void {
  if (typeof localStorage === "undefined") return;
  try {
    const toRemove: string[] = [...ACCOUNT_LOCAL_STORAGE_KEYS];
    for (let i = 0; i < localStorage.length; i++) {
      const k = localStorage.key(i);
      if (k && ACCOUNT_LOCAL_STORAGE_PREFIXES.some((prefix) => k.startsWith(prefix))) {
        toRemove.push(k);
      }
    }
    for (const k of toRemove) {
      localStorage.removeItem(k);
    }
    if (preserveServer) localStorage.setItem("ra-server", preserveServer);
  } catch { /* ignore restricted storage */ }
}

export function readStoredScope(): string {
  try {
    const raw = localStorage.getItem(SCOPE_STORAGE_KEY) ?? "";
    return !raw || raw === "*" ? "all" : raw;
  } catch {
    return "all";
  }
}

function writeStoredScope(scopeToken: string): void {
  try {
    localStorage.setItem(SCOPE_STORAGE_KEY, scopeToken || "*");
  } catch { /* Private storage may be unavailable. */ }
}

export function toCoreTheme(t: Theme): ThemePreference {
  if (t === "light") return ThemePreference.LIGHT;
  if (t === "dark") return ThemePreference.DARK;
  return ThemePreference.AUTO;
}

function fromCoreTheme(t: ThemePreference): Theme {
  if (t === ThemePreference.LIGHT) return "light";
  if (t === ThemePreference.DARK) return "dark";
  return "auto";
}

export function toCorePalette(p: Palette): PalettePreference {
  switch (p) {
    case "teal": return PalettePreference.TEAL;
    case "green": return PalettePreference.GREEN;
    case "gray": return PalettePreference.GRAY;
    case "wine": return PalettePreference.WINE;
    default: return PalettePreference.BLUE;
  }
}

function fromCorePalette(p: PalettePreference): Palette {
  switch (p) {
    case PalettePreference.TEAL: return "teal";
    case PalettePreference.GREEN: return "green";
    case PalettePreference.GRAY: return "gray";
    case PalettePreference.WINE: return "wine";
    default: return "blue";
  }
}

function readStoredRunningSend(): RunningSendPreference {
  try {
    return localStorage.getItem(RUNNING_SEND_STORAGE_KEY) === "queue"
      ? RunningSendPreference.QUEUE
      : RunningSendPreference.STEER;
  } catch {
    return RunningSendPreference.STEER;
  }
}

function writeStoredRunningSend(mode: RunningSendPreference): void {
  try {
    localStorage.setItem(RUNNING_SEND_STORAGE_KEY, mode === RunningSendPreference.QUEUE ? "queue" : "steer");
  } catch { /* Private storage may be unavailable. */ }
}

function readNotificationState(): {
  supported: boolean;
  permission: NotificationPermissionState;
  pushState: PushRegistrationState;
  prefs: PushPrefs;
} {
  const prefs = pushPrefs();
  let state: ReturnType<typeof pushState> = "unsupported";
  let supported = false;
  try {
    supported = pushSupported();
    state = typeof matchMedia === "function"
      ? pushState()
      : (supported && Notification.permission === "granted" ? "ok" : "unsupported");
  } catch {
    state = "unsupported";
  }
  const permission = state === "ios-browser"
    ? NotificationPermissionState.NEEDS_HOME_SCREEN
    : state === "unsupported" ? NotificationPermissionState.UNSUPPORTED
    : state === "denied" ? NotificationPermissionState.DENIED
    : state === "ok" ? NotificationPermissionState.GRANTED
    : NotificationPermissionState.UNSPECIFIED;
  const anyEnabled = prefs.attention || prefs.turns || prefs.scheduled !== false;
  const regState = permission === NotificationPermissionState.GRANTED && anyEnabled
    ? PushRegistrationState.ACTIVE
    : PushRegistrationState.DISABLED;
  return { supported, permission, pushState: regState, prefs };
}

function writeStoredPushPrefs(prefs: PushPrefs): void {
  try { localStorage.setItem("ra-push", JSON.stringify(prefs)); } catch { /* ignore */ }
}

interface HostStorageInitOptions {
  hasExplicitExecutor: boolean;
  remote?: Remote;
  securityStore?: SecurityStoreV4;
  securityFetch?: typeof fetch;
  onAccountRuntimeChanged?: (eff: AccountRuntimeChangedEffect) => void;
}

/**
 * Owns IndexedDB/localStorage cache & scope bridges, client appearance/push preferences,
 * schedule cache/seen/form state, usage cache hydration, and single-core security executor.
 */
export class HostStorageBridge {
  readonly secExec?: WebSecurityExecutor;
  readonly securityClient: SecurityClient;
  onAccountRuntimeChanged?: (eff: AccountRuntimeChangedEffect) => void;
  lastRuntimeEffect?: AccountRuntimeChangedEffect;
  private cacheQueue: Promise<void> = Promise.resolve();
  private cacheEpoch = 0;
  private cacheWritesBlocked = false;
  private eventCacheCleared = false;
  private readonly unregisterEventCacheClearer: () => void;
  private readonly unregisterCacheWriteBlocker: () => void;
  private bootstrapped = false;
  private preloadedBootstrap?: CacheBootstrapLoadedEvent;
  private securityConfigured = false;
  private securityBootstrapped = false;
  private securityBootstrapPromise?: Promise<void>;
  private readonly scheduleCacheReads = new Map<bigint, Promise<void>>();
  private readonly scheduleFormCloseListeners = new Map<string, Set<() => void>>();
  private readonly scheduleFormTimingListeners = new Map<string, Set<(formKey: string) => void>>();
  private readonly scheduleFocus = new Map<string, { runId: string; seq: bigint }>();
  private readonly openFormKeys = new Set<string>();
  private readonly usageHydratedMachines = new Set<string>();

  constructor(private readonly host: CoreHost, opts: HostStorageInitOptions) {
    this.onAccountRuntimeChanged = opts.onAccountRuntimeChanged;
    if (!opts.hasExplicitExecutor) {
      this.secExec = new WebSecurityExecutor({
        store: opts.securityStore ?? opts.remote?.securityStoreOverride ?? securityStoreV4,
        fetch: opts.securityFetch ?? opts.remote?.securityFetchOverride,
        defaultServer: opts.remote?.account.server,
        defaultDeviceId: opts.remote?.account.deviceId,
        emit: (ev) => this.host.dispatch(ev),
      });
    }
    this.securityClient = new SecurityClient({
      dispatchSecurityEvent: (ev) => this.host.dispatch(ev),
      isClosed: () => this.host.isClosed,
    });
    this.unregisterEventCacheClearer = registerActiveEventCacheClearer(({ blockWrites }) => this.drainAndClearEventCache(blockWrites));
    this.unregisterCacheWriteBlocker = registerActiveCacheWriteBlocker(() => this.blockCacheWrites());
  }

  allowCacheWrites(): void {
    this.cacheWritesBlocked = false;
    this.eventCacheCleared = false;
  }

  blockCacheWrites(): void {
    this.cacheWritesBlocked = true;
    this.cacheEpoch++;
    this.preloadedBootstrap = undefined;
    this.host.media?.blockCacheWrites();
  }

  private enqueueCache<T>(fn: () => Promise<T>, epoch = this.cacheEpoch): Promise<T | undefined> {
    const run = this.cacheQueue.then(() => {
      if (epoch !== this.cacheEpoch) return undefined;
      return fn();
    });
    this.cacheQueue = run.then(() => undefined, () => undefined);
    return run;
  }

  drainAndClearEventCache(blockWrites = false): Promise<void> {
    if (blockWrites) this.cacheWritesBlocked = true;
    this.cacheEpoch++;
    this.preloadedBootstrap = undefined;
    if (blockWrites && this.eventCacheCleared) return this.cacheQueue;
    if (blockWrites) this.eventCacheCleared = true;
    const clear = this.cacheQueue.then(async () => {
      await clearEventCache().catch(() => undefined);
    });
    this.cacheQueue = clear;
    return clear;
  }

  get isSecurityBootstrapped(): boolean { return this.securityBootstrapped; }
  get hasSecurityExecutor(): boolean { return Boolean(this.host.executor?.securityEffect || this.secExec); }
  markBootstrapped(): void { this.bootstrapped = true; }
  trackOpenScheduleFormKey(formKey: string): void { if (formKey) this.openFormKeys.add(formKey); }

  bumpCacheEpoch(): void {
    this.cacheEpoch++;
  }

  syncRemoteSecurityDefaults(remote: Remote): void {
    this.secExec?.setAccountDefaults({
      defaultServer: remote.account.server,
      defaultDeviceId: remote.account.deviceId,
      store: remote.securityStoreOverride,
      fetch: remote.securityFetchOverride,
    });
  }

  setOnAccountRuntimeChanged(fn?: (eff: AccountRuntimeChangedEffect) => void): void {
    this.onAccountRuntimeChanged = fn;
    if (fn && this.lastRuntimeEffect) fn(this.lastRuntimeEffect);
  }

  markSecurityReadyIfActive(): void {
    const stage = this.host.viewAppRoot().stage;
    if (stage === AppRootStage.READY || stage === AppRootStage.REMOVED) {
      this.securityConfigured = true;
      this.securityBootstrapped = true;
    }
  }

  resetOnDetach(): void {
    clearOpenSessions();
    void this.drainAndClearEventCache(true);
    this.secExec?.clearAccountDefaults();
    this.securityConfigured = false;
    this.securityBootstrapped = false;
    this.securityBootstrapPromise = undefined;
    this.bootstrapped = false;
    this.usageHydratedMachines.clear();
    this.openFormKeys.clear();
  }

  dispose(): void {
    clearOpenSessions();
    this.cacheWritesBlocked = true;
    this.cacheEpoch++;
    this.preloadedBootstrap = undefined;
    this.unregisterEventCacheClearer();
    this.unregisterCacheWriteBlocker();
    this.scheduleFormCloseListeners.clear();
    this.scheduleFormTimingListeners.clear();
    this.scheduleFocus.clear();
    this.openFormKeys.clear();
    this.securityClient.rejectAll();
    this.secExec?.close();
  }

  ensureSecurityConfigured(): void {
    if (this.host.isClosed || this.securityConfigured) return;
    const cfg = this.host.executor?.securityConfig?.();
    if (!cfg) return;
    this.securityConfigured = true;
    this.host.dispatchSecurity({
      case: "securityConfig",
      value: create(SecurityConfigEventSchema, {
        account: cfg.account,
        deviceId: cfg.deviceId,
        server: cfg.server ?? "",
        inlineCrypto: false,
        foreground: typeof document === "undefined" ? true : !document.hidden,
        platform: "web",
        deviceDescription: typeof navigator === "undefined" ? "" : describeBrowser(navigator.userAgent),
      }),
    });
  }

  async ensureSecurityBootstrapped(): Promise<void> {
    if (this.host.isClosed) return;
    const exec = this.host.executor;
    if (!this.hasSecurityExecutor || this.securityBootstrapped || !exec?.securityConfig?.()) return;
    this.ensureSecurityConfigured();
    if (!this.securityBootstrapPromise) {
      this.securityBootstrapPromise = this.securityClient
        .bootstrap()
        .then(() => { this.securityBootstrapped = true; })
        .catch(() => { /* Live workflow error surfaced via securityStatusChanged. */ })
        .finally(() => { this.securityBootstrapPromise = undefined; });
    }
    await this.securityBootstrapPromise;
  }

  async warmLocalCache(
    route: string,
    warmBootstrapTimeoutMs: number,
    warmScheduleTimeoutMs: number,
    raceTimeout: <T>(work: Promise<T>, ms: number) => Promise<T | undefined> = defaultRaceTimeout,
  ): Promise<void> {
    const exec = this.host.executor;
    if (this.host.isClosed || !exec) return;
    this.ensureSecurityConfigured();
    await this.ensureSecurityBootstrapped();
    if (this.host.isClosed) return;
    await this.host.media.acquireAndProbeStorage();
    if (this.host.isClosed) return;
    if (!this.bootstrapped) {
      try {
        const epoch = this.cacheEpoch;
        const boot = await raceTimeout(
          this.enqueueCache(() => exec.readBootstrapCache(0n), epoch),
          warmBootstrapTimeoutMs,
        );
        if (this.host.isClosed) return;
        if (boot && !this.bootstrapped) {
          this.preloadedBootstrap = boot;
          this.host.dispatchLifecycle({ case: "cacheBootstrapLoaded", value: boot });
        }
      } catch { /* Live sync will hydrate when connectivity starts. */ }
    }
    const parsed = parseWarmTaskRoute(route);
    if (parsed.isTasks) {
      this.host.scheduleListOpen(true);
      if (parsed.machineId && parsed.taskId) this.host.scheduleDetailOpen(parsed.machineId, parsed.taskId);
      if (this.scheduleCacheReads.size > 0) {
        await raceTimeout(Promise.all([...this.scheduleCacheReads.values()]), warmScheduleTimeoutMs);
      }
    }
  }

  restoreScheduleEndedPref(): void {
    try {
      if (localStorage.getItem("schedule-ended-open") === "true") this.scheduleToggleEnded(true);
    } catch { /* ignore */ }
  }

  externalLogout(): void {
    this.blockCacheWrites();
    this.secExec?.clearKeyCache();
    this.host.dispatchSecurity({ case: "externalLogout", value: create(ExternalLogoutEventSchema, {}) });
  }

  // --- Stateful Schedule Form & Focus Helpers ---

  scheduleToggleEnded(open?: boolean): void {
    this.host.dispatchSchedules({ case: "scheduleToggleEnded", value: create(ScheduleBoolActionSchema, open === undefined ? {} : { value: open }) });
    try { localStorage.setItem("schedule-ended-open", String(this.host.viewSchedules().endedExpanded)); } catch {}
  }

  scheduleFormOpen(
    mode: ScheduleFormMode,
    opts: { machineId?: string; taskId?: string; sessionId?: string; projectKey?: string } = {},
  ): string {
    this.host.dispatchSchedules({
      case: "scheduleFormOpen",
      value: create(ScheduleFormOpenActionSchema, {
        mode, machineId: opts.machineId ?? "", taskId: opts.taskId ?? "",
        sessionId: opts.sessionId ?? "", projectKey: opts.projectKey ?? "", localTimezone: localTimeZoneId(),
      }),
    });
    const vm = this.host.viewScheduleForm("");
    if (vm.open && vm.formKey) this.openFormKeys.add(vm.formKey);
    return vm.formKey;
  }

  scheduleFormClose(formKey: string, discard = false): void {
    if (discard) this.openFormKeys.delete(formKey);
    this.host.dispatchSchedules({ case: "scheduleFormClose", value: create(ScheduleFormBoolActionSchema, { formKey, value: discard }) });
  }

  private addFormListener<T extends unknown[]>(map: Map<string, Set<(...args: T) => void>>, formKey: string, fn: (...args: T) => void): () => void {
    let set = map.get(formKey);
    if (!set) { set = new Set(); map.set(formKey, set); }
    set.add(fn);
    return () => {
      set?.delete(fn);
      if (set?.size === 0) map.delete(formKey);
    };
  }

  onScheduleFormClose(formKey: string, fn: () => void): () => void { return this.addFormListener(this.scheduleFormCloseListeners, formKey, fn); }
  onScheduleFormOpenTiming(formKey: string, fn: (formKey: string) => void): () => void { return this.addFormListener(this.scheduleFormTimingListeners, formKey, fn); }
  getScheduleFocus(sessionId: string): { runId: string; seq: bigint } | undefined { return this.scheduleFocus.get(sessionId); }
  clearScheduleFocus(sessionId: string): void { this.scheduleFocus.delete(sessionId); }

  hasUnsavedScheduleDrafts(): boolean {
    if (this.host.viewScheduleForm("").hasUnsavedChanges) return true;
    for (const key of this.openFormKeys) {
      const vm = this.host.viewScheduleForm(key);
      if (!vm.open) this.openFormKeys.delete(key);
      else if (vm.hasUnsavedChanges) return true;
    }
    return false;
  }

  syncBrowserPrefs(): void {
    if (this.host.isClosed) return;
    const ns = readNotificationState();
    this.host.dispatchSettings({
      case: "setNotificationPref",
      value: create(SetNotificationPrefEventSchema, {
        hydrate: true,
        supported: ns.supported,
        permission: ns.permission,
        pushState: ns.pushState,
        notifyAttention: ns.prefs.attention,
        notifyTurnEnded: ns.prefs.turns,
        notifyScheduled: ns.prefs.scheduled !== false,
        errorDetail: "",
      }),
    });
    this.host.dispatchSettings({ case: "setAppearancePref", value: create(SetAppearancePrefEventSchema, { theme: toCoreTheme(getTheme()), hydrate: true }) });
    this.host.dispatchSettings({ case: "setPalettePref", value: create(SetPalettePrefEventSchema, { palette: toCorePalette(getPalette()), hydrate: true }) });
    this.host.dispatchSettings({ case: "setRunningSendPref", value: create(SetRunningSendPrefEventSchema, { mode: readStoredRunningSend(), hydrate: true }) });
  }

  private usageCacheStorageKey(machineId: string, preset: UsageRangePreset): string {
    const acct = this.host.remote?.account;
    const scope = acct ? `${acct.server}|${acct.deviceId}` : "local";
    return `ra-usage-cache:${scope}:${machineId}:${preset}`;
  }

  private hydrateUsageCache(machineId: string): void {
    if (!machineId || this.host.isClosed || this.usageHydratedMachines.has(machineId)) return;
    this.usageHydratedMachines.add(machineId);
    if (typeof localStorage === "undefined") return;
    for (const preset of USAGE_CACHE_PRESETS) {
      try {
        const raw = localStorage.getItem(this.usageCacheStorageKey(machineId, preset));
        if (!raw) continue;
        const rawSnapshot = decodeBytesBase64(raw);
        if (rawSnapshot.byteLength === 0) continue;
        this.host.dispatchSettings({ case: "usageCacheLoaded", value: create(UsageCacheLoadedEventSchema, { machineId, preset, rawSnapshot }) });
      } catch { /* Ignore corrupt cache entries. */ }
    }
  }

  private deleteUsageCache(machineId: string): void {
    if (!machineId) return;
    this.usageHydratedMachines.delete(machineId);
    if (typeof localStorage === "undefined") return;
    for (const preset of USAGE_CACHE_PRESETS) {
      try { localStorage.removeItem(this.usageCacheStorageKey(machineId, preset)); } catch {}
    }
  }

  private persistUsageCache(machineId: string, preset: UsageRangePreset, rawSnapshot: Uint8Array): void {
    if (!machineId || rawSnapshot.byteLength === 0 || preset === UsageRangePreset.CUSTOM || preset === UsageRangePreset.UNSPECIFIED) return;
    if (typeof localStorage === "undefined") return;
    try { localStorage.setItem(this.usageCacheStorageKey(machineId, preset), encodeBytesBase64(rawSnapshot)); } catch {}
  }

  private readConnectionQuality(): Uint8Array {
    if (this.cacheWritesBlocked || typeof localStorage === "undefined") return new Uint8Array();
    try {
      const raw = localStorage.getItem(CONN_QUALITY_STORAGE_KEY);
      return raw ? new TextEncoder().encode(raw) : new Uint8Array();
    } catch {
      return new Uint8Array();
    }
  }

  private writeConnectionQuality(payload: Uint8Array): void {
    if (this.cacheWritesBlocked || payload.byteLength === 0 || typeof localStorage === "undefined") return;
    try { localStorage.setItem(CONN_QUALITY_STORAGE_KEY, new TextDecoder().decode(payload)); } catch {}
  }

  private deleteConnectionQuality(): void {
    if (typeof localStorage === "undefined") return;
    try { localStorage.removeItem(CONN_QUALITY_STORAGE_KEY); } catch {}
  }

  // --- Storage, Preferences, Schedule & Security Effect Handler ---

  handleStorageEffect(storage: StorageEffect): boolean {
    const val = storage.effect;
    const exec = this.host.executor;
    switch (val.case) {
      case "cacheRead": {
        const kind = val.value.kind;
        if (kind.case === "bootstrap") {
          const opId = kind.value.opId;
          const boot = this.preloadedBootstrap;
          this.preloadedBootstrap = undefined;
          const read = this.cacheWritesBlocked
            ? Promise.resolve(undefined)
            : boot
              ? Promise.resolve(create(CacheBootstrapLoadedEventSchema, { ...boot, opId }))
              : this.ensureSecurityBootstrapped().then(() =>
                  this.cacheWritesBlocked
                    ? undefined
                    : this.enqueueCache(async () => this.host.executor?.readBootstrapCache(opId), this.cacheEpoch),
                );
          void read.then(
            (value) => !this.host.isClosed && this.host.dispatchLifecycle({
              case: "cacheBootstrapLoaded",
              value: value ?? create(CacheBootstrapLoadedEventSchema, { opId, error: "cache cleared" }),
            }),
            (err) => !this.host.isClosed && this.host.dispatchLifecycle({ case: "cacheBootstrapLoaded", value: create(CacheBootstrapLoadedEventSchema, { opId, error: errorMessage(err) }) }),
          );
        } else if (kind.case === "events") {
          const { opId, sessionId, newest, afterSeq, limit, includeSnapshot, beforeSeq } = kind.value;
          const epoch = this.cacheEpoch;
          const read = this.cacheWritesBlocked
            ? Promise.resolve(undefined)
            : this.enqueueCache(
                async () => this.host.executor?.readEventsCache(opId, sessionId, newest, afterSeq, limit, includeSnapshot, beforeSeq),
                epoch,
              );
          void read.then(
            (value) => !this.host.isClosed && this.host.dispatchLifecycle({
              case: "cacheEventsLoaded",
              value: value ?? create(CacheEventsLoadedEventSchema, { opId, sessionId }),
            }),
            (err) => !this.host.isClosed && this.host.dispatchLifecycle({ case: "cacheEventsLoaded", value: create(CacheEventsLoadedEventSchema, { opId, sessionId, error: errorMessage(err) }) }),
          );
        }
        return true;
      }

      case "cacheWrite": {
        if (this.cacheWritesBlocked) return true;
        const writeEff = val.value;
        const epoch = this.cacheEpoch;
        const prepared = exec?.prepareCacheWrite ? exec.prepareCacheWrite(writeEff) : () => this.host.executor?.writeCache?.(writeEff);
        if (prepared) void this.enqueueCache(async () => { await prepared(); }, epoch).catch(() => undefined);
        return true;
      }

      case "cacheDelete": {
        if (this.cacheWritesBlocked) return true;
        const delEff = val.value;
        const epoch = this.cacheEpoch;
        void this.enqueueCache(async () => { await this.host.executor?.deleteCache(delEff); }, epoch).catch(() => undefined);
        if (delEff.kind.case === "removeSessionId" && delEff.kind.value) {
          this.host.sharedFileForgetSession(delEff.kind.value);
          this.host.draftForgetSession(delEff.kind.value);
        }
        return true;
      }

      case "saveHomeScope":
        if (!this.cacheWritesBlocked) writeStoredScope(val.value.scopeToken);
        return true;

      case "scheduleReadCache": {
        const { opId, machineId } = val.value;
        const epoch = this.cacheEpoch;
        if (exec?.readScheduleCache && !this.cacheWritesBlocked) {
          const p = this.enqueueCache(() => exec.readScheduleCache!(opId, machineId), epoch)
            .then(
              (value) => {
                if (!this.host.isClosed) {
                  this.host.dispatchSchedules({
                    case: "scheduleCacheLoaded",
                    value: value ?? create(ScheduleCacheLoadedEventSchema, { opId, machineId }),
                  });
                }
              },
              (err) => {
                if (!this.host.isClosed) {
                  this.host.dispatchSchedules({ case: "scheduleCacheLoaded", value: create(ScheduleCacheLoadedEventSchema, { opId, machineId, error: errorMessage(err) }) });
                }
              },
            )
            .finally(() => { this.scheduleCacheReads.delete(opId); });
          this.scheduleCacheReads.set(opId, p);
        } else {
          this.host.enqueueEvent(create(EventSchema, {
            nowMs: BigInt(Date.now()),
            monoMs: BigInt(Math.max(0, Math.floor(performance.now()))),
            domain: { case: "schedules", value: { event: { case: "scheduleCacheLoaded", value: create(ScheduleCacheLoadedEventSchema, { opId, machineId }) } } },
          }));
        }
        return true;
      }

      case "scheduleWriteCache": {
        if (this.cacheWritesBlocked) return true;
        const { machineId, blob } = val.value;
        const epoch = this.cacheEpoch;
        const done = () => {
          if (!this.host.isClosed && epoch === this.cacheEpoch) {
            this.host.dispatchSchedules({ case: "scheduleCacheWritten", value: create(ScheduleCacheWrittenEventSchema, { machineId }) });
          }
        };
        if (exec?.writeScheduleCache) void this.enqueueCache(() => exec.writeScheduleCache!(machineId, blob), epoch).then(done, done);
        else done();
        return true;
      }

      case "scheduleDeleteCache": {
        if (this.cacheWritesBlocked) return true;
        const machineId = val.value.machineId;
        const epoch = this.cacheEpoch;
        if (exec?.deleteScheduleCache) void this.enqueueCache(() => exec.deleteScheduleCache!(machineId), epoch).catch(() => undefined);
        return true;
      }

      case "scheduleLoadSeen": {
        const { machineId, opId } = val.value;
        if (exec?.loadScheduleSeen) {
          void exec.loadScheduleSeen(machineId, opId).then(
            (value) => !this.host.isClosed && this.host.dispatchSchedules({
              case: "scheduleSeenLoaded",
              value: value.opId === opId ? value : create(ScheduleSeenLoadedEventSchema, { ...value, opId }),
            }),
            (err) => !this.host.isClosed && this.host.dispatchSchedules({
              case: "scheduleSeenLoaded",
              value: create(ScheduleSeenLoadedEventSchema, { opId, machineId, error: errorMessage(err) }),
            }),
          );
        } else {
          this.host.enqueueEvent(create(EventSchema, {
            nowMs: BigInt(Date.now()),
            monoMs: BigInt(Math.max(0, Math.floor(performance.now()))),
            domain: { case: "schedules", value: { event: { case: "scheduleSeenLoaded", value: create(ScheduleSeenLoadedEventSchema, { opId, machineId, found: false }) } } },
          }));
        }
        return true;
      }

      case "scheduleSaveSeen":
        if (!this.cacheWritesBlocked) void exec?.saveScheduleSeen?.(val.value.machineId, val.value.tokens)?.catch(() => undefined);
        return true;

      case "scheduleDismissNotifications":
        exec?.dismissScheduleNotifications?.(val.value.runs);
        return true;

      case "scheduleNavigate":
        dispatchScheduleNavigate(val.value, {
          go: this.host.navigator,
          scheduleFocus: this.scheduleFocus,
          openFormKeys: this.openFormKeys,
          scheduleFormTimingListeners: this.scheduleFormTimingListeners,
          scheduleFormCloseListeners: this.scheduleFormCloseListeners,
        });
        return true;

      case "checkUpdates":
        void checkUpdate(true);
        return true;

      case "persistClientPrefs": {
        const eff = val.value;
        if (eff.theme !== ThemePreference.UNSPECIFIED) {
          const nextTheme = fromCoreTheme(eff.theme);
          if (getTheme() !== nextTheme) setTheme(nextTheme);
        }
        if (eff.palette !== PalettePreference.UNSPECIFIED) {
          const nextPalette = fromCorePalette(eff.palette);
          if (getPalette() !== nextPalette) setPalette(nextPalette);
        }
        if (eff.runningSendMode !== RunningSendPreference.UNSPECIFIED) {
          writeStoredRunningSend(eff.runningSendMode);
        }
        const nextPrefs: PushPrefs = {
          attention: eff.notifyAttention,
          turns: eff.notifyTurnEnded,
          scheduled: eff.notifyScheduled,
        };
        const curPrefs = pushPrefs();
        if (
          !this.cacheWritesBlocked
          && (curPrefs.attention !== nextPrefs.attention
            || curPrefs.turns !== nextPrefs.turns
            || (curPrefs.scheduled !== false) !== (nextPrefs.scheduled !== false))
        ) {
          writeStoredPushPrefs(nextPrefs);
        }
        const opId = eff.pushApplyOpId;
        if (opId > 0n) {
          const buildApplied = (ok: boolean, errorDetail = "", retryable = false) => {
            const ns = readNotificationState();
            return create(PushPrefsAppliedEventSchema, {
              opId,
              ok,
              supported: ns.supported,
              permission: ns.permission,
              pushState: ok ? ns.pushState : PushRegistrationState.FAILED,
              errorDetail,
              retryable,
            });
          };
          const remote = this.host.remote;
          if (!remote || this.cacheWritesBlocked) {
            this.host.enqueueEvent(create(EventSchema, {
              nowMs: BigInt(Date.now()),
              monoMs: BigInt(Math.max(0, Math.floor(performance.now()))),
              domain: { case: "settings", value: { event: { case: "pushPrefsApplied", value: buildApplied(false) } } },
            }));
          } else {
            const epoch = this.cacheEpoch;
            void setPushPrefs(
              remote,
              nextPrefs,
              () => !this.cacheWritesBlocked && !this.host.isClosed && this.cacheEpoch === epoch && this.host.remote === remote,
            ).then(
              (applied) => {
                if (applied && !this.host.isClosed && this.cacheEpoch === epoch && this.host.remote === remote) {
                  this.host.dispatchSettings({ case: "pushPrefsApplied", value: buildApplied(true) });
                }
              },
              (err) => {
                if (!this.host.isClosed && this.cacheEpoch === epoch && this.host.remote === remote) {
                  const retryable = typeof (err as { retryable?: unknown })?.retryable === "boolean"
                    ? Boolean((err as { retryable?: boolean }).retryable)
                    : false;
                  this.host.dispatchSettings({ case: "pushPrefsApplied", value: buildApplied(false, errorMessage(err), retryable) });
                }
              },
            );
          }
        }
        return true;
      }

      case "usageCacheWrite":
        if (this.cacheWritesBlocked) return true;
        this.persistUsageCache(val.value.machineId, val.value.preset, val.value.rawSnapshot);
        if (!this.host.isClosed) {
          this.host.dispatchSettings({ case: "usageCacheWritten", value: create(UsageCacheWrittenEventSchema, { machineId: val.value.machineId }) });
        }
        return true;

      case "usageCacheRequest":
        if (val.value.deleteCache) this.deleteUsageCache(val.value.machineId);
        else if (!this.cacheWritesBlocked) this.hydrateUsageCache(val.value.machineId);
        return true;

      case "syncPushSubscription": {
        const remote = this.host.remote;
        if (!remote || this.host.isClosed || this.cacheWritesBlocked) return true;
        const epoch = this.cacheEpoch;
        const isCurrent = () => {
          if (this.host.isClosed || this.cacheWritesBlocked || this.cacheEpoch !== epoch || this.host.remote !== remote) return false;
          const c = this.host.viewConnection();
          return !remote.removed && !c.removed && c.connected;
        };
        void restorePushPrefs(remote, isCurrent).then(
          (synced) => {
            if (!synced || this.host.isClosed || this.cacheWritesBlocked || this.cacheEpoch !== epoch) return;
            const ns = readNotificationState();
            this.host.dispatchSettings({
              case: "pushPrefsApplied",
              value: create(PushPrefsAppliedEventSchema, {
                opId: 0n,
                ok: true,
                supported: ns.supported,
                permission: ns.permission,
                pushState: ns.pushState,
                errorDetail: "",
                retryable: false,
              }),
            });
          },
          (err) => {
            if (this.host.isClosed || this.cacheWritesBlocked || this.cacheEpoch !== epoch) return;
            const ns = readNotificationState();
            const retryable = typeof (err as { retryable?: unknown })?.retryable === "boolean"
              ? Boolean((err as { retryable?: boolean }).retryable)
              : true;
            this.host.dispatchSettings({
              case: "pushPrefsApplied",
              value: create(PushPrefsAppliedEventSchema, {
                opId: 0n,
                ok: false,
                supported: ns.supported,
                permission: ns.permission,
                pushState: PushRegistrationState.FAILED,
                errorDetail: errorMessage(err),
                retryable,
              }),
            });
          },
        );
        return true;
      }

      case "connectionQualityStore":
        if (val.value.op === 1) {
          if (!this.host.isClosed) {
            this.host.dispatchSettings({
              case: "connectionQualityLoaded",
              value: create(ConnectionQualityLoadedEventSchema, { payload: this.readConnectionQuality() }),
            });
          }
        } else if (val.value.op === 2) {
          this.writeConnectionQuality(val.value.payload);
        } else if (val.value.op === 3) {
          this.deleteConnectionQuality();
        }
        return true;

      default:
        return false;
    }
  }

  handleSecurityEffect(security: SecurityEffect): boolean {
    const val = security.effect;
    const exec = this.host.executor;
    switch (val.case) {
      case "securityTokenUpdated":
        exec?.securityTokenUpdated?.(val.value);
        return true;

      case "securityWorkflowResult":
        this.securityClient.handleWorkflowResult(val.value);
        return true;

      case "securityStatusChanged":
        if (val.value.status) this.securityClient.handleStatusChanged(val.value.status);
        exec?.securityStatusChanged?.(val.value);
        return true;

      case "securityNotifyOpened":
        return true;

      case "requestStoragePersist": {
        const opId = val.value.opId;
        void requestAuthorityPersistence()
          .catch(() => false)
          .then((persisted) => {
            if (!this.host.isClosed) this.host.dispatchSecurity({ case: "storagePersistResult", value: create(StoragePersistResultEventSchema, { opId, persisted }) });
          });
        return true;
      }

      case "unregisterPushOnExit": {
        const { opId } = val.value;
        void unregisterPushOnExit()
          .catch(() => undefined)
          .finally(() => {
            if (!this.host.isClosed) this.host.dispatchSecurity({ case: "pushUnregistered", value: create(PushUnregisteredEventSchema, { opId }) });
          });
        return true;
      }

      case "clearAccountCaches": {
        const { opId, preserveServer } = val.value;
        void (async () => {
          let errMsg = "";
          try {
            this.blockCacheWrites();
            await clearAccountMediaCaches();
            this.host.detachRemote();
            await this.drainAndClearEventCache(true);
            clearAccountLocalStorage(preserveServer);
          } catch (e) {
            errMsg = errorMessage(e);
          }
          if (!this.host.isClosed) this.host.dispatchSecurity({ case: "accountCachesCleared", value: create(AccountCachesClearedEventSchema, { opId, error: errMsg }) });
        })();
        return true;
      }

      case "accountRuntimeChanged":
        this.lastRuntimeEffect = val.value;
        this.onAccountRuntimeChanged?.(val.value);
        return true;

      case "dismissUpgradeNotice":
        securityStoreV4.dismissUpgradeNotice();
        return true;

      case "persistLastServer":
        if (val.value.server) {
          try { localStorage.setItem("ra-server", val.value.server); } catch {}
        }
        return true;

      case undefined:
        return true;

      default:
        if (exec?.securityEffect) exec.securityEffect(val);
        else if (this.secExec) dispatchSecurityEffect(this.secExec, val);
        return true;
    }
  }
}

export {
  AccountSecurityActionKind, AccountSecurityBannerAction, AccountSecuritySubpage, AddDeviceActionKind, AddDeviceStep,
  AppRootStage, CreateAccountStep,
  ExitConfirmStep, ExitIntentKind, HandoffActionKind,
  HandoffRole, JoinPairingStep, NotificationPermissionState, OnboardingMode,
  OnboardingRecoveryActionKind, PushRegistrationState, RunningSendPreference,
  SecurityBannerAction, SecurityBannerTone, SecurityRecoveryPhase, ThemePreference,
  UsageRangePreset, UsageSortColumn,
};
export type {
  AccountRuntimeChangedEffect, AccountSecurityViewModel, AddDeviceViewModel,
  AppRootViewModel, ExitConfirmView, HandoffViewModel, OnboardingViewModel,
};
