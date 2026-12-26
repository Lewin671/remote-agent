import { useCallback, useEffect, useRef, useSyncExternalStore } from "react";
import type { Remote } from "../remote";
import type { Go } from "./host-routes";
import { getCoreHost, type CoreHost, type SessionWindowOptions } from "./host";
import { ScreenTarget } from "../gen/remoteagent/core/v1/app_pb";
import type { AttachmentDraftViewModel, DraftScope } from "../gen/remoteagent/core/v1/attachments_pb";
import type { ConnectionViewModel } from "../gen/remoteagent/core/v1/connection_view_pb";
import type { HomeViewModel } from "../gen/remoteagent/core/v1/home_view_pb";
import { MachinePollMode, type MachineStatusViewModel, type QuotaViewModel } from "../gen/remoteagent/core/v1/machine_view_pb";
import type { NewSessionViewModel } from "../gen/remoteagent/core/v1/new_session_view_pb";
import type { ProjectViewModel } from "../gen/remoteagent/core/v1/project_view_pb";
import type {
  ScheduleDetailViewModel, ScheduleFormViewModel, ScheduleSessionStripViewModel, SchedulesViewModel,
} from "../gen/remoteagent/core/v1/schedules_view_pb";
import type {
  AccountSecurityViewModel, AddDeviceViewModel, AppRootViewModel, ExitConfirmView, HandoffViewModel, OnboardingViewModel,
} from "../gen/remoteagent/core/v1/security_view_pb";
import type { SessionViewModel } from "../gen/remoteagent/core/v1/session_view_pb";
import type {
  ClientDetailViewModel, DevicesViewModel, DirectDiagnosticsViewModel, MachineSettingsViewModel, SettingsViewModel,
} from "../gen/remoteagent/core/v1/settings_view_pb";
import type { UsageViewModel } from "../gen/remoteagent/core/v1/usage_view_pb";
import type { Agent } from "../gen/remoteagent/v1/event_pb";
import { UsageRangePreset } from "../gen/remoteagent/v1/local_pb";

export function useCoreHost(remote: Remote, go?: Go): CoreHost {
  const host = getCoreHost(remote);
  useEffect(() => { if (go) host.setNavigator(go); }, [host, go]);
  return host;
}

export function useScreenVersion(host: CoreHost, target: ScreenTarget): number {
  const subscribe = useCallback((fn: () => void) => host.subscribe(target, fn), [host, target]);
  const getSnapshot = useCallback(() => host.version(target), [host, target]);
  return useSyncExternalStore(subscribe, getSnapshot);
}

export const useHomeView = (host: CoreHost, endedLimit = 0): HomeViewModel => (useScreenVersion(host, ScreenTarget.HOME), host.viewHome(endedLimit));
export const useProjectView = (host: CoreHost, machineId = "", pickerKey = ""): ProjectViewModel => (useScreenVersion(host, ScreenTarget.PROJECT), host.viewProject(machineId, pickerKey));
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
