import { create } from "@bufbuild/protobuf";
import { describeBrowser } from "../devices";
import { clearEventCache, clearOpenSessions } from "../eventcache";
import * as l10n from "../i18n";
import {
  pushPrefs, pushState, pushSupported,
  restorePushPrefs, setPushPrefs, unregisterPushOnExit, type PushPrefs,
} from "../push";
import type { Remote } from "../remote";
import { getTheme, setTheme, type Theme } from "../theme";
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
  encodeBytesBase64, errorMessage, localTimeZoneId, parseWarmTaskRoute, USAGE_CACHE_PRESETS, type Go,
} from "./host-routes";
import type { CoreExecutor } from "./host-transport";
import {
  CacheBootstrapLoadedEventSchema, CacheEventsLoadedEventSchema, EventSchema,
  type CacheBootstrapLoadedEvent, type Event, type LifecycleEvent,
  type ScheduleEvent, type SecurityEffect, type SecurityEvent,
  type SettingsEvent, type StorageEffect,
} from "../gen/remoteagent/core/v1/app_pb";
import { SecurityConfigEventSchema } from "../gen/remoteagent/core/v1/security_pb";
import {
  AccountCachesClearedEventSchema, AccountSecurityActionKind, AccountSecurityActionSchema,
  AccountSecurityCloseActionSchema, AccountSecurityOpenActionSchema, AccountSecuritySubpage,
  AddDeviceActionKind, AddDeviceActionSchema, AddDeviceCloseActionSchema, AddDeviceOpenActionSchema,
  AddDeviceStep, AppRootDismissUpgradeNoticeActionSchema, AppRootRetryBootstrapActionSchema,
  AppRootStage, AppRootVerifyPendingOpActionSchema, ClientInitEventSchema, CreateAccountStep,
  DeleteAccountActionSchema, ExitConfirmActionSchema, ExitConfirmStep, ExitIntentKind,
  ExitPushUnregisterMode, ExitRequestActionSchema,
  ExternalLogoutEventSchema, HandoffActionKind, HandoffActionSchema, HandoffRole, JoinPairingStep,
  OnboardingCreateEditActionSchema, OnboardingCreateSubmitActionSchema,
  OnboardingJoinBannerActionSchema, OnboardingJoinCancelActionSchema,
  OnboardingJoinConfirmSasActionSchema, OnboardingJoinEditActionSchema,
  OnboardingJoinSubmitActionSchema, OnboardingMode, OnboardingRecoveryActionKind,
  OnboardingRecoveryActionSchema, OnboardingRecoveryEditActionSchema,
  OnboardingSetModeActionSchema, PendingSecurityOpKind, PushUnregisteredEventSchema,
  SecurityBannerAction, SecurityBannerTone, SecurityRecoveryPhase, StoragePersistResultEventSchema,
  type AccountRuntimeChangedEffect, type AccountSecurityViewModel, type AddDeviceViewModel,
  type AppRootViewModel, type ExitConfirmView, type HandoffViewModel, type OnboardingViewModel,
} from "../gen/remoteagent/core/v1/security_view_pb";
import {
  ScheduleBoolActionSchema, ScheduleCacheLoadedEventSchema, ScheduleCacheWrittenEventSchema,
  ScheduleFormBoolActionSchema, ScheduleFormOpenActionSchema, ScheduleFormSelectAgentActionSchema,
  ScheduleFormSelectModelActionSchema, ScheduleFormSelectProjectActionSchema,
  ScheduleFormStringActionSchema, ScheduleFormUpdateTimingActionSchema, ScheduleMarkReadActionSchema,
  ScheduleMutationRefSchema, ScheduleOperateActionSchema, ScheduleSeenLoadedEventSchema,
  ScheduleStringActionSchema, ScheduleTaskBoolActionSchema, ScheduleTaskRefSchema,
  ScheduleTaskStringActionSchema, type ScheduleFormMode, type ScheduleFormViewModel,
  type ScheduleOperationKind, type SchedulesViewModel,
} from "../gen/remoteagent/core/v1/schedules_view_pb";
import {
  CheckForUpdatesEventSchema, ClearDeviceActionEventSchema, ClientUpdateStateEventSchema,
  DeleteMachineRecordsActionSchema, DeviceManagementActionKind, DeviceManagementActionStatus,
  NotificationPermissionState, PushPrefsAppliedEventSchema, PushRegistrationState,
  RemoveDeviceActionSchema, SetAppearancePrefEventSchema, SetNotificationPrefEventSchema,
  ThemePreference, UpdateClientNameEventSchema, type ClientUpdateStateEvent,
  type DeviceManagementActionState, type SetNotificationPrefEvent,
} from "../gen/remoteagent/core/v1/settings_view_pb";
import {
  UsageCacheLoadedEventSchema, UsageCacheWrittenEventSchema, UsageScreenOpenEventSchema,
  UsageScreenRetryEventSchema, UsageScreenScrubEventSchema, UsageScreenSelectSeriesEventSchema,
  UsageScreenSelectSortEventSchema, UsageSortColumn,
} from "../gen/remoteagent/core/v1/usage_view_pb";
import type { Agent, ApprovalMode } from "../gen/remoteagent/v1/event_pb";
import { UsageRangePreset } from "../gen/remoteagent/v1/local_pb";

export const SCOPE_STORAGE_KEY = "ra-scope";

const ACCOUNT_LOCAL_STORAGE_KEYS = [
  SCOPE_STORAGE_KEY,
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

export function writeStoredScope(scopeToken: string): void {
  try {
    localStorage.setItem(SCOPE_STORAGE_KEY, scopeToken || "*");
  } catch { /* Private storage may be unavailable. */ }
}

export function toCoreTheme(t: Theme): ThemePreference {
  if (t === "light") return ThemePreference.LIGHT;
  if (t === "dark") return ThemePreference.DARK;
  return ThemePreference.AUTO;
}

export function fromCoreTheme(t: ThemePreference): Theme {
  if (t === ThemePreference.LIGHT) return "light";
  if (t === ThemePreference.DARK) return "dark";
  return "auto";
}

export function readNotificationState(): {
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

export function writeStoredPushPrefs(prefs: PushPrefs): void {
  try { localStorage.setItem("ra-push", JSON.stringify(prefs)); } catch { /* ignore */ }
}

export interface HostStorageContext {
  isClosed(): boolean;
  getRemote(): Remote | undefined;
  getExecutor(): CoreExecutor | undefined;
  getGo(): Go | undefined;
  dispatchLifecycle(event: LifecycleEvent["event"], onProcessed?: () => void): void;
  dispatchSchedules(event: ScheduleEvent["event"], onProcessed?: () => void): void;
  dispatchSettings(event: SettingsEvent["event"], onProcessed?: () => void): void;
  dispatchSecurity(event: SecurityEvent["event"], onProcessed?: () => void): void;
  enqueueEvent(ev: Event): void;
  dispatch(ev: Event, onProcessed?: () => void): void;
  detachRemote(): void;
  blockMediaWrites(): void;
  bumpExtra(): void;
  acquireAndProbeMediaStorage(): Promise<void>;
  forgetSessionMedia(sessionId: string): void;
  viewAppRoot(): AppRootViewModel;
  viewSchedules(): SchedulesViewModel;
  viewScheduleForm(formKey: string): ScheduleFormViewModel;
}

export interface HostStorageInitOptions {
  hasExplicitExecutor: boolean;
  securityStore?: SecurityStoreV4;
  securityFetch?: typeof fetch;
  onAccountRuntimeChanged?: (eff: AccountRuntimeChangedEffect) => void;
}

/**
 * Owns IndexedDB/localStorage cache & scope bridges, client appearance/push preferences,
 * schedule cache/seen/form state, usage cache hydration, and single-core security executor/actions.
 */
export class HostStorageBridge {
  readonly ownSecExec?: WebSecurityExecutor;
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

  constructor(private readonly ctx: HostStorageContext, opts: HostStorageInitOptions) {
    this.onAccountRuntimeChanged = opts.onAccountRuntimeChanged;
    if (!opts.hasExplicitExecutor) {
      this.ownSecExec = new WebSecurityExecutor({
        store: opts.securityStore ?? securityStoreV4,
        fetch: opts.securityFetch,
        emit: (ev) => this.ctx.dispatch(ev),
      });
    }
    this.securityClient = new SecurityClient({
      dispatchSecurityEvent: (ev) => this.ctx.dispatch(ev),
      isClosed: () => this.ctx.isClosed(),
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
    this.ctx.blockMediaWrites();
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
    if (blockWrites) {
      this.cacheWritesBlocked = true;
    }
    this.cacheEpoch++;
    this.preloadedBootstrap = undefined;
    if (blockWrites && this.eventCacheCleared) {
      return this.cacheQueue;
    }
    if (blockWrites) {
      this.eventCacheCleared = true;
    }
    const clear = this.cacheQueue.then(async () => {
      await clearEventCache().catch(() => undefined);
    });
    this.cacheQueue = clear;
    return clear;
  }

  get isSecurityBootstrapped(): boolean { return this.securityBootstrapped; }
  markBootstrapped(): void { this.bootstrapped = true; }
  trackOpenScheduleFormKey(formKey: string): void { if (formKey) this.openFormKeys.add(formKey); }

  setOnAccountRuntimeChanged(fn?: (eff: AccountRuntimeChangedEffect) => void): void {
    this.onAccountRuntimeChanged = fn;
    if (fn && this.lastRuntimeEffect) fn(this.lastRuntimeEffect);
  }

  markSecurityReadyIfActive(): void {
    const stage = this.ctx.viewAppRoot().stage;
    if (stage === AppRootStage.READY || stage === AppRootStage.REMOVED) {
      this.securityConfigured = true;
      this.securityBootstrapped = true;
    }
  }

  resetOnDetach(): void {
    clearOpenSessions();
    void this.drainAndClearEventCache(true);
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
    this.ownSecExec?.close();
  }

  ensureSecurityConfigured(): void {
    if (this.ctx.isClosed() || this.securityConfigured) return;
    const cfg = this.ctx.getExecutor()?.securityConfig?.();
    if (!cfg) return;
    this.securityConfigured = true;
    this.ctx.dispatchSecurity({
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
    if (this.ctx.isClosed()) return;
    const exec = this.ctx.getExecutor();
    if (!exec?.securityEffect || this.securityBootstrapped || !exec.securityConfig?.()) return;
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
    const exec = this.ctx.getExecutor();
    if (this.ctx.isClosed() || !exec) return;
    this.ensureSecurityConfigured();
    await this.ensureSecurityBootstrapped();
    if (this.ctx.isClosed()) return;
    await this.ctx.acquireAndProbeMediaStorage();
    if (this.ctx.isClosed()) return;
    if (!this.bootstrapped) {
      try {
        const epoch = this.cacheEpoch;
        const boot = await raceTimeout(
          this.enqueueCache(() => exec.readBootstrapCache(0n), epoch),
          warmBootstrapTimeoutMs,
        );
        if (this.ctx.isClosed()) return;
        if (boot && !this.bootstrapped) {
          this.preloadedBootstrap = boot;
          this.ctx.dispatchLifecycle({ case: "cacheBootstrapLoaded", value: boot });
        }
      } catch { /* Live sync will hydrate when connectivity starts. */ }
    }
    const parsed = parseWarmTaskRoute(route);
    if (parsed.isTasks) {
      this.scheduleListOpen(true);
      if (parsed.machineId && parsed.taskId) this.scheduleDetailOpen(parsed.machineId, parsed.taskId);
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

  // --- Security Semantic Actions ---

  clientInit(params: {
    uiLocale?: string; platform?: string; deviceDescription?: string; inlineCrypto?: boolean;
    foreground?: boolean; networkAvailable?: boolean; networkSignature?: string;
    initialUrl?: string; defaultServer?: string; requestStoragePersist?: boolean;
    exitPushUnregisterMode?: ExitPushUnregisterMode;
  }): void {
    this.ctx.dispatchSecurity({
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
      }),
    });
  }

  appRootRetryBootstrap(): void { this.ctx.dispatchSecurity({ case: "appRootRetryBootstrap", value: create(AppRootRetryBootstrapActionSchema, {}) }); }
  appRootVerifyPendingOp(): void { this.ctx.dispatchSecurity({ case: "appRootVerifyPendingOp", value: create(AppRootVerifyPendingOpActionSchema, {}) }); }
  appRootDismissUpgradeNotice(): void { this.ctx.dispatchSecurity({ case: "appRootDismissUpgradeNotice", value: create(AppRootDismissUpgradeNoticeActionSchema, {}) }); }

  onboardingSetMode(mode: OnboardingMode, opts?: { initialUrl?: string; existingRepair?: boolean; existingServer?: string }): void {
    this.ctx.dispatchSecurity({
      case: "onboardingSetMode",
      value: create(OnboardingSetModeActionSchema, {
        mode, initialUrl: opts?.initialUrl ?? "", existingRepair: !!opts?.existingRepair, existingServer: opts?.existingServer ?? "",
      }),
    });
  }

  onboardingCreateEdit(patch: { serverInput?: string; codeSavedChecked?: boolean }): void {
    this.ctx.dispatchSecurity({
      case: "onboardingCreateEdit",
      value: create(OnboardingCreateEditActionSchema, {
        hasServerInput: patch.serverInput !== undefined, serverInput: patch.serverInput ?? "",
        hasCodeSavedChecked: patch.codeSavedChecked !== undefined, codeSavedChecked: !!patch.codeSavedChecked,
      }),
    });
  }

  onboardingCreateSubmit(params: { serverInput?: string; setupToken?: string; confirmCodeSaved?: boolean } = {}): void {
    this.ctx.dispatchSecurity({
      case: "onboardingCreateSubmit",
      value: create(OnboardingCreateSubmitActionSchema, {
        serverInput: params.serverInput ?? "", setupToken: params.setupToken ?? "", confirmCodeSaved: !!params.confirmCodeSaved,
      }),
    });
  }

  onboardingJoinEdit(patch: { codeInput?: string; serverInput?: string }): void {
    this.ctx.dispatchSecurity({
      case: "onboardingJoinEdit",
      value: create(OnboardingJoinEditActionSchema, {
        hasCodeInput: patch.codeInput !== undefined, codeInput: patch.codeInput ?? "",
        hasServerInput: patch.serverInput !== undefined, serverInput: patch.serverInput ?? "",
      }),
    });
  }

  onboardingJoinSubmit(params: { rawLink?: string; serverInput?: string; codeInput?: string } = {}): void {
    this.ctx.dispatchSecurity({
      case: "onboardingJoinSubmit",
      value: create(OnboardingJoinSubmitActionSchema, {
        rawLink: params.rawLink ?? "", serverInput: params.serverInput ?? "", codeInput: params.codeInput ?? "",
      }),
    });
  }

  onboardingJoinConfirmSas(): void { this.ctx.dispatchSecurity({ case: "onboardingJoinConfirmSas", value: create(OnboardingJoinConfirmSasActionSchema, {}) }); }
  onboardingJoinCancel(): void { this.ctx.dispatchSecurity({ case: "onboardingJoinCancel", value: create(OnboardingJoinCancelActionSchema, {}) }); }
  onboardingJoinBannerAction(): void { this.ctx.dispatchSecurity({ case: "onboardingJoinBannerAction", value: create(OnboardingJoinBannerActionSchema, {}) }); }

  onboardingRecoveryEdit(patch: { serverInput?: string; codeSavedChecked?: boolean }): void {
    this.ctx.dispatchSecurity({
      case: "onboardingRecoveryEdit",
      value: create(OnboardingRecoveryEditActionSchema, {
        hasServerInput: patch.serverInput !== undefined, serverInput: patch.serverInput ?? "",
        hasCodeSavedChecked: patch.codeSavedChecked !== undefined, codeSavedChecked: !!patch.codeSavedChecked,
      }),
    });
  }

  onboardingRecoveryAction(kind: OnboardingRecoveryActionKind, params?: { serverInput?: string; oldCode?: string }): void {
    this.ctx.dispatchSecurity({
      case: "onboardingRecoveryAction",
      value: create(OnboardingRecoveryActionSchema, { kind, serverInput: params?.serverInput ?? "", oldCode: params?.oldCode ?? "" }),
    });
  }

  addDeviceOpen(params: { replacesDeviceId?: string; webOrigin?: string; autoStart?: boolean } = {}): void {
    this.ctx.dispatchSecurity({
      case: "addDeviceOpen",
      value: create(AddDeviceOpenActionSchema, {
        replacesDeviceId: params.replacesDeviceId ?? "", webOrigin: params.webOrigin ?? "", autoStart: !!params.autoStart,
      }),
    });
  }

  addDeviceClose(replacesDeviceId = ""): void {
    this.ctx.dispatchSecurity({ case: "addDeviceClose", value: create(AddDeviceCloseActionSchema, { replacesDeviceId }) });
  }

  addDeviceAction(kind: AddDeviceActionKind, params?: { flag?: boolean; deviceId?: string }): void {
    this.ctx.dispatchSecurity({
      case: "addDeviceAction",
      value: create(AddDeviceActionSchema, { kind, flag: !!params?.flag, deviceId: params?.deviceId ?? "" }),
    });
  }

  accountSecurityOpen(subpage = AccountSecuritySubpage.OVERVIEW): void {
    this.ctx.dispatchSecurity({ case: "accountSecurityOpen", value: create(AccountSecurityOpenActionSchema, { subpage }) });
  }

  accountSecurityClose(): void { this.ctx.dispatchSecurity({ case: "accountSecurityClose", value: create(AccountSecurityCloseActionSchema, {}) }); }

  externalLogout(): void {
    this.blockCacheWrites();
    this.ownSecExec?.clearKeyCache();
    this.ctx.dispatchSecurity({ case: "externalLogout", value: create(ExternalLogoutEventSchema, {}) });
  }

  accountSecurityAction(kind: AccountSecurityActionKind, params?: { subpage?: AccountSecuritySubpage; flag?: boolean }): void {
    this.ctx.dispatchSecurity({
      case: "accountSecurityAction",
      value: create(AccountSecurityActionSchema, { kind, subpage: params?.subpage ?? AccountSecuritySubpage.UNSPECIFIED, flag: !!params?.flag }),
    });
  }

  handoffAction(kind: HandoffActionKind, params?: { targetDeviceId?: string; flag?: boolean; recoveryCode?: string }): void {
    this.ctx.dispatchSecurity({
      case: "handoffAction",
      value: create(HandoffActionSchema, { kind, targetDeviceId: params?.targetDeviceId ?? "", flag: !!params?.flag, recoveryCode: params?.recoveryCode ?? "" }),
    });
  }

  exitRequest(intent: ExitIntentKind, server = ""): void {
    this.ctx.dispatchSecurity({ case: "exitRequest", value: create(ExitRequestActionSchema, { intent, server }) });
  }

  exitConfirm(confirm: boolean): void {
    this.ctx.dispatchSecurity({ case: "exitConfirm", value: create(ExitConfirmActionSchema, { confirm }) });
  }

  // --- Schedule Intents & Form Listeners ---

  scheduleRefresh(machineId = ""): void { this.ctx.dispatchSchedules({ case: "scheduleRefresh", value: create(ScheduleStringActionSchema, { value: machineId }) }); }
  scheduleListOpen(open: boolean): void { this.ctx.dispatchSchedules({ case: "scheduleListOpen", value: create(ScheduleBoolActionSchema, { value: open }) }); }
  scheduleSelectTask(machineId: string, taskId: string): void { this.ctx.dispatchSchedules({ case: "scheduleSelectTask", value: create(ScheduleTaskRefSchema, { machineId, taskId }) }); }

  scheduleToggleEnded(open?: boolean): void {
    this.ctx.dispatchSchedules({ case: "scheduleToggleEnded", value: create(ScheduleBoolActionSchema, open === undefined ? {} : { value: open }) });
    try { localStorage.setItem("schedule-ended-open", String(this.ctx.viewSchedules().endedExpanded)); } catch {}
  }

  scheduleMarkRead(tasks: Array<{ machineId: string; taskId: string }>, allFresh = false): void {
    this.ctx.dispatchSchedules({ case: "scheduleMarkRead", value: create(ScheduleMarkReadActionSchema, { tasks: tasks.map((t) => create(ScheduleTaskRefSchema, t)), allFresh }) });
  }

  scheduleMarkUnread(machineId: string, taskId: string, unread = true): void {
    this.ctx.dispatchSchedules({ case: "scheduleMarkUnread", value: create(ScheduleTaskBoolActionSchema, { machineId, taskId, value: unread }) });
  }

  scheduleDetailOpen(machineId: string, taskId: string): void { this.ctx.dispatchSchedules({ case: "scheduleDetailOpen", value: create(ScheduleTaskRefSchema, { machineId, taskId }) }); }
  scheduleDetailClose(machineId: string, taskId: string): void { this.ctx.dispatchSchedules({ case: "scheduleDetailClose", value: create(ScheduleTaskRefSchema, { machineId, taskId }) }); }
  scheduleDetailShowLatestResult(machineId: string, taskId: string): void { this.ctx.dispatchSchedules({ case: "scheduleDetailShowLatestResult", value: create(ScheduleTaskRefSchema, { machineId, taskId }) }); }
  scheduleDetailToggleQuietGroup(machineId: string, taskId: string, groupKey: string): void {
    this.ctx.dispatchSchedules({ case: "scheduleDetailToggleQuietGroup", value: create(ScheduleTaskStringActionSchema, { machineId, taskId, value: groupKey }) });
  }
  scheduleDetailShowAllRuns(machineId: string, taskId: string, open: boolean): void {
    this.ctx.dispatchSchedules({ case: "scheduleDetailShowAllRuns", value: create(ScheduleTaskBoolActionSchema, { machineId, taskId, value: open }) });
  }
  scheduleDetailOpenRun(machineId: string, taskId: string, runId: string): void {
    this.ctx.dispatchSchedules({ case: "scheduleDetailOpenRun", value: create(ScheduleTaskStringActionSchema, { machineId, taskId, value: runId }) });
  }
  scheduleOperate(machineId: string, taskId: string, operation: ScheduleOperationKind): void {
    this.ctx.dispatchSchedules({ case: "scheduleOperate", value: create(ScheduleOperateActionSchema, { machineId, taskId, operation }) });
  }
  scheduleSetNotify(machineId: string, taskId: string, notify: boolean): void {
    this.ctx.dispatchSchedules({ case: "scheduleSetNotify", value: create(ScheduleTaskBoolActionSchema, { machineId, taskId, value: notify }) });
  }
  scheduleAbandonMutation(machineId = "", taskId = "", formKey = ""): void {
    this.ctx.dispatchSchedules({ case: "scheduleAbandonMutation", value: create(ScheduleMutationRefSchema, { formKey, machineId, taskId }) });
  }
  scheduleRetryMutation(machineId = "", taskId = "", formKey = ""): void {
    this.ctx.dispatchSchedules({ case: "scheduleRetryMutation", value: create(ScheduleMutationRefSchema, { formKey, machineId, taskId }) });
  }

  scheduleFormOpen(
    mode: ScheduleFormMode,
    opts: { machineId?: string; taskId?: string; sessionId?: string; projectKey?: string } = {},
  ): string {
    this.ctx.dispatchSchedules({
      case: "scheduleFormOpen",
      value: create(ScheduleFormOpenActionSchema, {
        mode, machineId: opts.machineId ?? "", taskId: opts.taskId ?? "",
        sessionId: opts.sessionId ?? "", projectKey: opts.projectKey ?? "", localTimezone: localTimeZoneId(),
      }),
    });
    const vm = this.ctx.viewScheduleForm("");
    if (vm.open && vm.formKey) this.openFormKeys.add(vm.formKey);
    return vm.formKey;
  }

  scheduleFormClose(formKey: string, discard = false): void {
    if (discard) this.openFormKeys.delete(formKey);
    this.ctx.dispatchSchedules({ case: "scheduleFormClose", value: create(ScheduleFormBoolActionSchema, { formKey, value: discard }) });
  }

  scheduleFormSetNotify(formKey: string, value: boolean): void { this.ctx.dispatchSchedules({ case: "scheduleFormSetNotify", value: create(ScheduleFormBoolActionSchema, { formKey, value }) }); }
  scheduleFormSubmit(formKey: string, allowDuplicate = false): void { this.ctx.dispatchSchedules({ case: "scheduleFormSubmit", value: create(ScheduleFormBoolActionSchema, { formKey, value: allowDuplicate }) }); }
  scheduleFormSetMessage(formKey: string, value: string): void { this.ctx.dispatchSchedules({ case: "scheduleFormSetMessage", value: create(ScheduleFormStringActionSchema, { formKey, value }) }); }
  scheduleFormSetTitle(formKey: string, value: string): void { this.ctx.dispatchSchedules({ case: "scheduleFormSetTitle", value: create(ScheduleFormStringActionSchema, { formKey, value }) }); }
  scheduleFormSelectMachine(formKey: string, machineId: string): void { this.ctx.dispatchSchedules({ case: "scheduleFormSelectMachine", value: create(ScheduleFormStringActionSchema, { formKey, value: machineId }) }); }
  scheduleFormRetryModels(formKey: string): void { this.ctx.dispatchSchedules({ case: "scheduleFormRetryModels", value: create(ScheduleFormStringActionSchema, { formKey, value: "" }) }); }
  scheduleFormSelectProject(formKey: string, projectKey: string, machineId = ""): void {
    this.ctx.dispatchSchedules({ case: "scheduleFormSelectProject", value: create(ScheduleFormSelectProjectActionSchema, { formKey, projectKey, machineId }) });
  }
  scheduleFormSelectAgent(formKey: string, agent: Agent): void {
    this.ctx.dispatchSchedules({ case: "scheduleFormSelectAgent", value: create(ScheduleFormSelectAgentActionSchema, { formKey, agent }) });
  }
  scheduleFormSelectModel(formKey: string, model: string, effort: string, mode?: ApprovalMode): void {
    this.ctx.dispatchSchedules({ case: "scheduleFormSelectModel", value: create(ScheduleFormSelectModelActionSchema, { formKey, model, effort, ...(mode !== undefined ? { mode } : {}) }) });
  }
  scheduleFormUpdateTiming(opts: Omit<Parameters<typeof create<typeof ScheduleFormUpdateTimingActionSchema>>[1], "$typeName">): void {
    this.ctx.dispatchSchedules({ case: "scheduleFormUpdateTiming", value: create(ScheduleFormUpdateTimingActionSchema, opts) });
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
    if (this.ctx.viewScheduleForm("").hasUnsavedChanges) return true;
    for (const key of this.openFormKeys) {
      const vm = this.ctx.viewScheduleForm(key);
      if (!vm.open) this.openFormKeys.delete(key);
      else if (vm.hasUnsavedChanges) return true;
    }
    return false;
  }

  // --- Client Preferences, Rename, Device Management, Updates & Usage Cache ---

  updateClientName(deviceId: string, name: string, restoreDefault = false): void {
    if (!deviceId || this.ctx.isClosed()) return;
    this.ctx.dispatchSettings({
      case: "updateClientName",
      value: create(UpdateClientNameEventSchema, { deviceId, name, restoreDefault }),
    });
  }

  clearClientRenameError(deviceId: string): void {
    if (this.ctx.isClosed()) return;
    this.ctx.dispatchSettings({
      case: "updateClientName",
      value: create(UpdateClientNameEventSchema, { deviceId, clearError: true }),
    });
  }

  removeDevice(deviceId: string): void {
    if (!deviceId || this.ctx.isClosed()) return;
    this.ctx.dispatchSettings({ case: "removeDevice", value: create(RemoveDeviceActionSchema, { deviceId }) });
  }

  deleteMachineRecords(machineId: string): void {
    if (!machineId || this.ctx.isClosed()) return;
    this.ctx.dispatchSettings({ case: "deleteMachineRecords", value: create(DeleteMachineRecordsActionSchema, { machineId }) });
  }

  clearDeviceAction(deviceId = ""): void {
    if (this.ctx.isClosed()) return;
    this.ctx.dispatchSettings({ case: "clearDeviceAction", value: create(ClearDeviceActionEventSchema, { deviceId }) });
  }

  deleteAccount(clearError = false): void {
    if (this.ctx.isClosed()) return;
    this.ctx.dispatchSecurity({ case: "deleteAccount", value: create(DeleteAccountActionSchema, { clearError }) });
  }

  syncBrowserPrefs(): void {
    if (this.ctx.isClosed()) return;
    const ns = readNotificationState();
    this.ctx.dispatchSettings({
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
    this.ctx.dispatchSettings({ case: "setAppearancePref", value: create(SetAppearancePrefEventSchema, { theme: toCoreTheme(getTheme()) }) });
  }

  setNotificationPref(patch: Omit<Partial<SetNotificationPrefEvent>, "$typeName">): void {
    if (!this.ctx.isClosed()) this.ctx.dispatchSettings({ case: "setNotificationPref", value: create(SetNotificationPrefEventSchema, patch) });
  }

  enablePushNotifications(): void {
    if (this.ctx.isClosed() || !this.ctx.getRemote()) return;
    this.ctx.dispatchSettings({
      case: "setNotificationPref",
      value: create(SetNotificationPrefEventSchema, { applyPush: true }),
    });
  }

  setAppearancePref(theme: ThemePreference): void {
    if (!this.ctx.isClosed()) this.ctx.dispatchSettings({ case: "setAppearancePref", value: create(SetAppearancePrefEventSchema, { theme }) });
  }

  reportClientUpdateState(ev: Omit<Partial<ClientUpdateStateEvent>, "$typeName">): void {
    if (!this.ctx.isClosed()) this.ctx.dispatchSettings({ case: "clientUpdateState", value: create(ClientUpdateStateEventSchema, ev) });
  }

  checkForUpdates(): void {
    if (!this.ctx.isClosed()) this.ctx.dispatchSettings({ case: "checkForUpdates", value: create(CheckForUpdatesEventSchema) });
  }

  private usageCacheStorageKey(machineId: string, preset: UsageRangePreset): string {
    const acct = this.ctx.getRemote()?.account;
    const scope = acct ? `${acct.server}|${acct.deviceId}` : "local";
    return `ra-usage-cache:${scope}:${machineId}:${preset}`;
  }

  private hydrateUsageCache(machineId: string): void {
    if (!machineId || this.ctx.isClosed() || this.usageHydratedMachines.has(machineId)) return;
    this.usageHydratedMachines.add(machineId);
    if (typeof localStorage === "undefined") return;
    for (const preset of USAGE_CACHE_PRESETS) {
      try {
        const raw = localStorage.getItem(this.usageCacheStorageKey(machineId, preset));
        if (!raw) continue;
        const rawSnapshot = decodeBytesBase64(raw);
        if (rawSnapshot.byteLength === 0) continue;
        this.ctx.dispatchSettings({ case: "usageCacheLoaded", value: create(UsageCacheLoadedEventSchema, { machineId, preset, rawSnapshot }) });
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

  openUsageScreen(
    machineId: string, preset = UsageRangePreset.UNSPECIFIED, customStartMs = 0n, customEndMs = 0n,
    opts?: { applyFocus?: boolean; focusAgent?: Agent; focusModel?: string },
  ): void {
    if (!machineId || this.ctx.isClosed()) return;
    this.ctx.dispatchSettings({
      case: "usageScreenOpen",
      value: create(UsageScreenOpenEventSchema, {
        machineId, preset, customStartMs, customEndMs,
        applyFocus: opts?.applyFocus ?? false,
        focusAgent: opts?.focusAgent ?? (0 as Agent), focusModel: opts?.focusModel ?? "",
      }),
    });
  }

  retryUsageScreen(machineId: string): void {
    if (machineId && !this.ctx.isClosed()) this.ctx.dispatchSettings({ case: "usageScreenRetry", value: create(UsageScreenRetryEventSchema, { machineId }) });
  }

  selectUsageSort(machineId: string, sortBy: UsageSortColumn): void {
    if (machineId && !this.ctx.isClosed()) this.ctx.dispatchSettings({ case: "usageScreenSelectSort", value: create(UsageScreenSelectSortEventSchema, { machineId, sortBy }) });
  }

  selectUsageSeries(machineId: string, seriesKey: string, toggle = true): void {
    if (machineId && !this.ctx.isClosed()) this.ctx.dispatchSettings({ case: "usageScreenSelectSeries", value: create(UsageScreenSelectSeriesEventSchema, { machineId, seriesKey, toggle }) });
  }

  scrubUsage(machineId: string, bucketIndex: number, clear = false): void {
    if (machineId && !this.ctx.isClosed()) this.ctx.dispatchSettings({ case: "usageScreenScrub", value: create(UsageScreenScrubEventSchema, { machineId, bucketIndex, clear }) });
  }

  // --- Storage, Preferences, Schedule & Security Effect Handler ---

  handleStorageEffect(storage: StorageEffect): boolean {
    const val = storage.effect;
    const exec = this.ctx.getExecutor();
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
                    : this.enqueueCache(async () => this.ctx.getExecutor()?.readBootstrapCache(opId), this.cacheEpoch),
                );
          void read.then(
            (value) => !this.ctx.isClosed() && this.ctx.dispatchLifecycle({
              case: "cacheBootstrapLoaded",
              value: value ?? create(CacheBootstrapLoadedEventSchema, { opId, error: "cache cleared" }),
            }),
            (err) => !this.ctx.isClosed() && this.ctx.dispatchLifecycle({ case: "cacheBootstrapLoaded", value: create(CacheBootstrapLoadedEventSchema, { opId, error: errorMessage(err) }) }),
          );
        } else if (kind.case === "events") {
          const { opId, sessionId, newest, afterSeq, limit, includeSnapshot, beforeSeq } = kind.value;
          const epoch = this.cacheEpoch;
          const read = this.cacheWritesBlocked
            ? Promise.resolve(undefined)
            : this.enqueueCache(
                async () => this.ctx.getExecutor()?.readEventsCache(opId, sessionId, newest, afterSeq, limit, includeSnapshot, beforeSeq),
                epoch,
              );
          void read.then(
            (value) => !this.ctx.isClosed() && this.ctx.dispatchLifecycle({
              case: "cacheEventsLoaded",
              value: value ?? create(CacheEventsLoadedEventSchema, { opId, sessionId }),
            }),
            (err) => !this.ctx.isClosed() && this.ctx.dispatchLifecycle({ case: "cacheEventsLoaded", value: create(CacheEventsLoadedEventSchema, { opId, sessionId, error: errorMessage(err) }) }),
          );
        }
        return true;
      }

      case "cacheWrite": {
        if (this.cacheWritesBlocked) return true;
        const writeEff = val.value;
        const epoch = this.cacheEpoch;
        const prepared = exec?.prepareCacheWrite ? exec.prepareCacheWrite(writeEff) : () => this.ctx.getExecutor()?.writeCache(writeEff);
        if (prepared) void this.enqueueCache(async () => { await prepared(); }, epoch).catch(() => undefined);
        return true;
      }

      case "cacheDelete": {
        if (this.cacheWritesBlocked) return true;
        const delEff = val.value;
        const epoch = this.cacheEpoch;
        void this.enqueueCache(async () => { await this.ctx.getExecutor()?.deleteCache(delEff); }, epoch).catch(() => undefined);
        if (delEff.kind.case === "removeSessionId" && delEff.kind.value) this.ctx.forgetSessionMedia(delEff.kind.value);
        return true;
      }

      case "saveHomeScope":
        if (this.cacheWritesBlocked) return true;
        writeStoredScope(val.value.scopeToken);
        return true;

      case "scheduleReadCache": {
        const { opId, machineId } = val.value;
        const epoch = this.cacheEpoch;
        if (exec?.readScheduleCache && !this.cacheWritesBlocked) {
          const p = this.enqueueCache(() => exec.readScheduleCache!(opId, machineId), epoch)
            .then(
              (value) => {
                if (!this.ctx.isClosed()) {
                  this.ctx.dispatchSchedules({
                    case: "scheduleCacheLoaded",
                    value: value ?? create(ScheduleCacheLoadedEventSchema, { opId, machineId }),
                  });
                }
              },
              (err) => {
                if (!this.ctx.isClosed()) {
                  this.ctx.dispatchSchedules({ case: "scheduleCacheLoaded", value: create(ScheduleCacheLoadedEventSchema, { opId, machineId, error: errorMessage(err) }) });
                }
              },
            )
            .finally(() => { this.scheduleCacheReads.delete(opId); });
          this.scheduleCacheReads.set(opId, p);
        } else {
          this.ctx.enqueueEvent(create(EventSchema, {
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
          if (!this.ctx.isClosed() && epoch === this.cacheEpoch) {
            this.ctx.dispatchSchedules({ case: "scheduleCacheWritten", value: create(ScheduleCacheWrittenEventSchema, { machineId }) });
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
            (value) => !this.ctx.isClosed() && this.ctx.dispatchSchedules({
              case: "scheduleSeenLoaded",
              value: value.opId === opId ? value : create(ScheduleSeenLoadedEventSchema, { ...value, opId }),
            }),
            (err) => !this.ctx.isClosed() && this.ctx.dispatchSchedules({
              case: "scheduleSeenLoaded",
              value: create(ScheduleSeenLoadedEventSchema, { opId, machineId, error: errorMessage(err) }),
            }),
          );
        } else {
          this.ctx.enqueueEvent(create(EventSchema, {
            nowMs: BigInt(Date.now()),
            monoMs: BigInt(Math.max(0, Math.floor(performance.now()))),
            domain: { case: "schedules", value: { event: { case: "scheduleSeenLoaded", value: create(ScheduleSeenLoadedEventSchema, { opId, machineId, found: false }) } } },
          }));
        }
        return true;
      }

      case "scheduleSaveSeen":
        if (this.cacheWritesBlocked) return true;
        void exec?.saveScheduleSeen?.(val.value.machineId, val.value.tokens)?.catch(() => undefined);
        return true;

      case "scheduleDismissNotifications":
        exec?.dismissScheduleNotifications?.(val.value.runs);
        return true;

      case "scheduleNavigate":
        dispatchScheduleNavigate(val.value, {
          go: this.ctx.getGo(),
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
          const remote = this.ctx.getRemote();
          if (!remote || this.cacheWritesBlocked) {
            const ns = readNotificationState();
            this.ctx.enqueueEvent(create(EventSchema, {
              nowMs: BigInt(Date.now()),
              monoMs: BigInt(Math.max(0, Math.floor(performance.now()))),
              domain: {
                case: "settings",
                value: {
                  event: {
                    case: "pushPrefsApplied",
                    value: create(PushPrefsAppliedEventSchema, {
                      opId,
                      ok: false,
                      supported: ns.supported,
                      permission: ns.permission,
                      pushState: PushRegistrationState.FAILED,
                      errorDetail: "",
                    }),
                  },
                },
              },
            }));
          } else {
            const epoch = this.cacheEpoch;
            void setPushPrefs(
              remote,
              nextPrefs,
              () => !this.cacheWritesBlocked && !this.ctx.isClosed() && this.cacheEpoch === epoch,
            ).then(
              () => {
                if (this.ctx.isClosed() || this.cacheEpoch !== epoch) return;
                const ns = readNotificationState();
                this.ctx.dispatchSettings({
                  case: "pushPrefsApplied",
                  value: create(PushPrefsAppliedEventSchema, {
                    opId,
                    ok: true,
                    supported: ns.supported,
                    permission: ns.permission,
                    pushState: ns.pushState,
                    errorDetail: "",
                  }),
                });
              },
              (err) => {
                if (this.ctx.isClosed() || this.cacheEpoch !== epoch) return;
                const ns = readNotificationState();
                this.ctx.dispatchSettings({
                  case: "pushPrefsApplied",
                  value: create(PushPrefsAppliedEventSchema, {
                    opId,
                    ok: false,
                    supported: ns.supported,
                    permission: ns.permission,
                    pushState: PushRegistrationState.FAILED,
                    errorDetail: errorMessage(err),
                  }),
                });
              },
            );
          }
        }
        return true;
      }

      case "usageCacheWrite":
        if (this.cacheWritesBlocked) return true;
        this.persistUsageCache(val.value.machineId, val.value.preset, val.value.rawSnapshot);
        if (!this.ctx.isClosed()) {
          this.ctx.dispatchSettings({ case: "usageCacheWritten", value: create(UsageCacheWrittenEventSchema, { machineId: val.value.machineId }) });
        }
        return true;

      case "usageCacheRequest":
        if (val.value.deleteCache) this.deleteUsageCache(val.value.machineId);
        else if (!this.cacheWritesBlocked) this.hydrateUsageCache(val.value.machineId);
        return true;

      case "syncPushSubscription": {
        const remote = this.ctx.getRemote();
        if (remote && !this.ctx.isClosed()) void restorePushPrefs(remote);
        return true;
      }

      default:
        return false;
    }
  }

  handleSecurityEffect(security: SecurityEffect): boolean {
    const val = security.effect;
    const exec = this.ctx.getExecutor();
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
            if (!this.ctx.isClosed()) this.ctx.dispatchSecurity({ case: "storagePersistResult", value: create(StoragePersistResultEventSchema, { opId, persisted }) });
          });
        return true;
      }

      case "unregisterPushOnExit": {
        const { opId } = val.value;
        void unregisterPushOnExit()
          .catch(() => undefined)
          .finally(() => {
            if (!this.ctx.isClosed()) this.ctx.dispatchSecurity({ case: "pushUnregistered", value: create(PushUnregisteredEventSchema, { opId }) });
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
            this.ctx.detachRemote();
            await this.drainAndClearEventCache(true);
            clearAccountLocalStorage(preserveServer);
          } catch (e) {
            errMsg = errorMessage(e);
          }
          if (!this.ctx.isClosed()) this.ctx.dispatchSecurity({ case: "accountCachesCleared", value: create(AccountCachesClearedEventSchema, { opId, error: errMsg }) });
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
        else if (this.ownSecExec) dispatchSecurityEffect(this.ownSecExec, val);
        return true;
    }
  }
}

export {
  AccountSecurityActionKind, AccountSecuritySubpage, AddDeviceActionKind, AddDeviceStep,
  AppRootStage, CreateAccountStep, DeviceManagementActionKind, DeviceManagementActionStatus,
  ExitConfirmStep, ExitIntentKind, HandoffActionKind,
  HandoffRole, JoinPairingStep, NotificationPermissionState, OnboardingMode,
  OnboardingRecoveryActionKind, PendingSecurityOpKind, PushRegistrationState,
  SecurityBannerAction, SecurityBannerTone, SecurityRecoveryPhase, ThemePreference,
  UsageRangePreset, UsageSortColumn,
};
export type {
  AccountRuntimeChangedEffect, AccountSecurityViewModel, AddDeviceViewModel,
  AppRootViewModel, DeviceManagementActionState, ExitConfirmView, HandoffViewModel, OnboardingViewModel,
};
