import { create } from "@bufbuild/protobuf";
import { draftScopeKey } from "./host-media";
import {
  HomeScreenRequestSchema,
  NewSessionScreenRequestSchema,
  ProjectScreenRequestSchema,
  ScreenSchema,
  ScreenTarget,
  type ViewModel,
} from "../gen/remoteagent/core/v1/app_pb";
import {
  AttachmentDraftScreenRequestSchema,
  type AttachmentDraftViewModel,
  type DraftScope,
} from "../gen/remoteagent/core/v1/attachments_pb";
import {
  ConnectionScreenRequestSchema,
  type ConnectionViewModel,
} from "../gen/remoteagent/core/v1/connection_view_pb";
import type { HomeViewModel } from "../gen/remoteagent/core/v1/home_view_pb";
import {
  MachineStatusScreenRequestSchema,
  QuotaScreenRequestSchema,
  type MachineStatusViewModel,
  type QuotaViewModel,
} from "../gen/remoteagent/core/v1/machine_view_pb";
import type { NewSessionViewModel } from "../gen/remoteagent/core/v1/new_session_view_pb";
import type { ProjectViewModel } from "../gen/remoteagent/core/v1/project_view_pb";
import {
  ScheduleDetailScreenRequestSchema,
  ScheduleFormScreenRequestSchema,
  ScheduleSessionStripScreenRequestSchema,
  SchedulesScreenRequestSchema,
  type ScheduleDetailViewModel,
  type ScheduleFormViewModel,
  type ScheduleSessionStripViewModel,
  type SchedulesViewModel,
} from "../gen/remoteagent/core/v1/schedules_view_pb";
import {
  AccountSecurityScreenRequestSchema,
  AddDeviceScreenRequestSchema,
  AppRootScreenRequestSchema,
  ExitConfirmScreenRequestSchema,
  HandoffScreenRequestSchema,
  OnboardingScreenRequestSchema,
  type AccountSecurityViewModel,
  type AddDeviceViewModel,
  type AppRootViewModel,
  type ExitConfirmView,
  type HandoffViewModel,
  type OnboardingViewModel,
} from "../gen/remoteagent/core/v1/security_view_pb";
import {
  SessionScreenRequestSchema,
  SessionWindowRequestSchema,
  type SessionHeaderView,
  type SessionViewModel,
} from "../gen/remoteagent/core/v1/session_view_pb";
import {
  ClientDetailScreenRequestSchema,
  DirectDiagnosticsScreenRequestSchema,
  MachineSettingsScreenRequestSchema,
  type ClientDetailViewModel,
  type DevicesViewModel,
  type DirectDiagnosticsViewModel,
  type MachineSettingsViewModel,
  type SettingsViewModel,
} from "../gen/remoteagent/core/v1/settings_view_pb";
import {
  UsageScreenRequestSchema,
  type UsageViewModel,
} from "../gen/remoteagent/core/v1/usage_view_pb";
import type { Agent } from "../gen/remoteagent/v1/event_pb";
import { UsageRangePreset } from "../gen/remoteagent/v1/local_pb";

export interface SessionWindowOptions {
  limit?: number;
  beforeSeq?: bigint;
  aroundSeq?: bigint;
  revealSeq?: bigint;
  revealRunId?: string;
  expandedGroupIds?: string[];
}

export interface UsageViewRequest {
  machineId: string;
  focusAgent?: Agent;
  focusModel?: string;
  preset?: UsageRangePreset;
  customStartMs?: bigint;
  customEndMs?: bigint;
}

export type ScreenReq = NonNullable<Parameters<typeof create<typeof ScreenSchema>>[1]>["screen"];
export type ViewCase = NonNullable<ViewModel["view"]["case"]>;

export interface HostViewCacheCallbacks {
  queryView<T>(screen: ScreenReq, expectedCase: ViewCase): T;
  onOpenScheduleForm?(formKey: string): void;
}

export const ALL_SCREEN_TARGETS: readonly ScreenTarget[] = [
  ScreenTarget.HOME, ScreenTarget.PROJECT, ScreenTarget.SESSION, ScreenTarget.NEW_SESSION,
  ScreenTarget.CONNECTION, ScreenTarget.SCHEDULES, ScreenTarget.SCHEDULE_DETAIL,
  ScreenTarget.SCHEDULE_FORM, ScreenTarget.SCHEDULE_SESSION_STRIP, ScreenTarget.ATTACHMENT_DRAFT,
  ScreenTarget.SETTINGS, ScreenTarget.MACHINE_STATUS, ScreenTarget.MACHINE_SETTINGS,
  ScreenTarget.QUOTA, ScreenTarget.DEVICES, ScreenTarget.CLIENT_DETAIL,
  ScreenTarget.USAGE, ScreenTarget.DIRECT_DIAGNOSTICS,
  ScreenTarget.APP_ROOT, ScreenTarget.ONBOARDING, ScreenTarget.ADD_DEVICE,
  ScreenTarget.ACCOUNT_SECURITY, ScreenTarget.HANDOFF, ScreenTarget.EXIT_CONFIRM,
];

/**
 * Owns per-ScreenTarget ViewModel caches, monotonic screen version counters,
 * subscriber sets, dirty-target render flushing, and typed Core view queries.
 */
export class HostViewCache {
  private readonly screenVersions = new Map<ScreenTarget, number>(ALL_SCREEN_TARGETS.map((t) => [t, 0]));
  private readonly listeners = new Map<ScreenTarget, Set<() => void>>(ALL_SCREEN_TARGETS.map((t) => [t, new Set()]));
  private readonly singleCaches = new Map<ScreenTarget, { version: number; key: string; vm: unknown }>();
  private readonly mapCaches = new Map<ScreenTarget, Map<string, { version: number; vm: unknown }>>();
  readonly dirtyTargets = new Set<ScreenTarget>();

  constructor(private readonly callbacks: HostViewCacheCallbacks) {}

  subscribe(target: ScreenTarget, fn: () => void): () => void {
    const set = this.listeners.get(target);
    if (!set) return () => {};
    set.add(fn);
    return () => { set.delete(fn); };
  }

  version(target: ScreenTarget): number {
    return this.screenVersions.get(target) ?? 0;
  }

  invalidateTarget(target: ScreenTarget): void {
    this.screenVersions.set(target, (this.screenVersions.get(target) ?? 0) + 1);
    this.singleCaches.delete(target);
    this.mapCaches.get(target)?.clear();
  }

  invalidateAll(): void {
    for (const target of ALL_SCREEN_TARGETS) this.invalidateTarget(target);
  }

  flushRenders(): void {
    if (this.dirtyTargets.size === 0) return;
    const targets = [...this.dirtyTargets];
    this.dirtyTargets.clear();
    for (const target of targets) {
      const listeners = this.listeners.get(target);
      if (listeners) for (const fn of [...listeners]) fn();
    }
  }

  clearSessionCacheFor(sessionId: string): void {
    const sessionMap = this.mapCaches.get(ScreenTarget.SESSION);
    if (!sessionMap) return;
    const prefix = `${sessionId}\0`;
    for (const key of [...sessionMap.keys()]) {
      if (key.startsWith(prefix)) sessionMap.delete(key);
    }
  }

  dispose(): void {
    this.dirtyTargets.clear();
    for (const set of this.listeners.values()) set.clear();
    this.singleCaches.clear();
    this.mapCaches.clear();
  }

  private cachedSingle<T>(target: ScreenTarget, key: string, expectedCase: ViewCase, build: () => ScreenReq): T {
    const ver = this.version(target);
    const hit = this.singleCaches.get(target);
    if (hit && hit.version === ver && hit.key === key) return hit.vm as T;
    const vm = this.callbacks.queryView<T>(build(), expectedCase);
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
    const vm = this.callbacks.queryView<T>(build(), expectedCase);
    map.set(key, { version: ver, vm });
    return vm;
  }

  // --- Typed Screen ViewModel Queries ---

  viewAppRoot(): AppRootViewModel { return this.cachedSingle(ScreenTarget.APP_ROOT, "", "appRoot", () => ({ case: "appRoot", value: create(AppRootScreenRequestSchema, {}) })); }
  viewOnboarding(): OnboardingViewModel { return this.cachedSingle(ScreenTarget.ONBOARDING, "", "onboarding", () => ({ case: "onboarding", value: create(OnboardingScreenRequestSchema, {}) })); }
  viewAddDevice(): AddDeviceViewModel { return this.cachedSingle(ScreenTarget.ADD_DEVICE, "", "addDevice", () => ({ case: "addDevice", value: create(AddDeviceScreenRequestSchema, {}) })); }
  viewAccountSecurity(): AccountSecurityViewModel { return this.cachedSingle(ScreenTarget.ACCOUNT_SECURITY, "", "accountSecurity", () => ({ case: "accountSecurity", value: create(AccountSecurityScreenRequestSchema, {}) })); }
  viewHandoff(): HandoffViewModel { return this.cachedSingle(ScreenTarget.HANDOFF, "", "handoff", () => ({ case: "handoff", value: create(HandoffScreenRequestSchema, {}) })); }
  viewExitConfirm(): ExitConfirmView { return this.cachedSingle(ScreenTarget.EXIT_CONFIRM, "", "exitConfirm", () => ({ case: "exitConfirm", value: create(ExitConfirmScreenRequestSchema, {}) })); }
  viewHome(endedLimit = 0): HomeViewModel { return this.cachedMap(ScreenTarget.HOME, String(endedLimit), "home", () => ({ case: "home", value: create(HomeScreenRequestSchema, { endedLimit }) })); }
  viewProject(machineId = "", pickerKey = ""): ProjectViewModel {
    return this.cachedMap(ScreenTarget.PROJECT, `${machineId}\0${pickerKey}`, "project", () => ({ case: "project", value: create(ProjectScreenRequestSchema, { machineId, pickerKey }) }));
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
    if (value.open && value.formKey) this.callbacks.onOpenScheduleForm?.(value.formKey);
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

  viewUsage(req: UsageViewRequest): UsageViewModel {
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
}
