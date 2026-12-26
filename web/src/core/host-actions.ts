import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { describeBrowser } from "../devices";
import * as l10n from "../i18n";
import type { Remote } from "../remote";
import { getPalette, getTheme } from "../theme";
import type { DraftCandidateEntry, HostMediaBridge } from "./host-media";
import { toCorePalette, toCoreTheme, type HostStorageBridge } from "./host-storage";
import type { HostTransportBridge } from "./host-transport";
import {
  DirNavigateActionSchema, DirPickerCloseActionSchema, DirPickerOpenActionSchema,
  HomeLoadMoreEndedActionSchema, HomeRetryLoadActionSchema, HomeSelectSessionActionSchema,
  HomeSetFilterActionSchema, HomeSetScopeActionSchema, NewSessionCloseActionSchema,
  NewSessionOpenActionSchema, NewSessionProjectActionSchema,
  NewSessionSelectAgentActionSchema, NewSessionSelectMachineActionSchema,
  NewSessionSelectModelActionSchema, NewSessionSubmitActionSchema, ProjectAddActionSchema,
  ProjectKeyActionSchema, ProjectSetSearchActionSchema,
  type MediaEvent, type NavigationEvent, type ScheduleEvent,
  type SecurityEvent, type SessionEvent, type SettingsEvent, type TransportEvent,
} from "../gen/remoteagent/core/v1/app_pb";
import {
  AttachmentPauseUploadActionSchema, AttachmentResumeUploadActionSchema,
  DraftImageViewerCloseActionSchema, DraftImageViewerNavigateActionSchema,
  DraftImageViewerOpenActionSchema, DraftPutBackInputActionSchema,
  DraftRemoveItemActionSchema, DraftRetryItemActionSchema,
  DraftSendSessionActionSchema, DraftSetOriginalActionSchema, DraftShowNoticeActionSchema,
  type DraftScope,
} from "../gen/remoteagent/core/v1/attachments_pb";
import {
  MachineChartKind, MachinePollMode, MachineStatusCleanupEventSchema,
  MachineStatusMainMetricEventSchema, MachineStatusRetryEventSchema,
  MachineStatusScrubEventSchema, MachineStatusTabEventSchema, MachineUsageTab,
  type PrepareCleanupSessionEffect,
} from "../gen/remoteagent/core/v1/machine_view_pb";
import { NewSessionSetSwarmActionSchema } from "../gen/remoteagent/core/v1/new_session_view_pb";
import {
  SessionImageLoadStatus, TerminalCloseActionSchema, TerminalConfirmRebuildActionSchema,
  TerminalInboundBytesEventSchema, TerminalInputActionSchema, TerminalOpenActionSchema,
  TerminalSocketEventSchema, TerminalStateReason,
  type PushRpcActionSchema, type PushRpcResultEffect, type SessionImageLoadedEffect,
} from "../gen/remoteagent/core/v1/relay_pipe_pb";
import {
  ScheduleBoolActionSchema, ScheduleFormBoolActionSchema,
  ScheduleFormSelectAgentActionSchema, ScheduleFormSelectModelActionSchema,
  ScheduleFormSelectProjectActionSchema, ScheduleFormStringActionSchema,
  ScheduleFormUpdateTimingActionSchema, ScheduleMarkReadActionSchema,
  ScheduleMutationRefSchema, ScheduleOperateActionSchema,
  ScheduleStringActionSchema, ScheduleTaskBoolActionSchema,
  ScheduleTaskRefSchema, ScheduleTaskStringActionSchema,
  type ScheduleFormMode, type ScheduleOperationKind,
} from "../gen/remoteagent/core/v1/schedules_view_pb";
import {
  AccountSecurityActionKind, AccountSecurityActionSchema, AccountSecurityCloseActionSchema,
  AccountSecurityOpenActionSchema, AccountSecuritySubpage,
  AddDeviceActionKind, AddDeviceActionSchema, AddDeviceCloseActionSchema,
  AddDeviceOpenActionSchema, AppRootDismissUpgradeNoticeActionSchema,
  AppRootRetryBootstrapActionSchema, AppRootVerifyPendingOpActionSchema,
  ClientInitEventSchema, ExitConfirmActionSchema,
  ExitIntentKind, ExitPushUnregisterMode, ExitRequestActionSchema,
  HandoffActionKind, HandoffActionSchema,
  OnboardingCreateEditActionSchema, OnboardingCreateSubmitActionSchema,
  OnboardingJoinBannerActionSchema, OnboardingJoinCancelActionSchema,
  OnboardingJoinConfirmSasActionSchema, OnboardingJoinEditActionSchema,
  OnboardingJoinSubmitActionSchema, OnboardingMode, OnboardingRecoveryActionKind,
  OnboardingRecoveryActionSchema, OnboardingRecoveryEditActionSchema,
  OnboardingSetModeActionSchema,
} from "../gen/remoteagent/core/v1/security_view_pb";
import {
  SessionAnswerPlanActionSchema, SessionAnswerQuestionActionSchema,
  SessionApprovalUiActionSchema, SessionImageViewerCloseActionSchema,
  SessionImageViewerNavigateActionSchema, SessionImageViewerOpenActionSchema,
  SessionLoadEarlierActionSchema, SessionOpenActionSchema, SessionRenameActionSchema,
  SessionResolveApprovalActionSchema, SessionRetryCommandActionSchema,
  SessionRetryLoadActionSchema, SessionSetApprovalModeActionSchema,
  SessionSetDockFoldActionSchema, SessionSetModelActionSchema,
  SessionSetSwarmActionSchema, SessionSimpleCommandActionSchema, SessionSimpleCommandKind,
  SessionSlotActionSchema, SessionToggleQuestionOptionActionSchema,
  SessionTrayItemActionSchema, SessionTraySessionActionSchema, SetVisibleSessionActionSchema,
  type SessionRestoreComposerEffect,
} from "../gen/remoteagent/core/v1/session_view_pb";
import {
  CheckForUpdatesEventSchema, ClearDeviceActionEventSchema,
  ClientUpdateStateEventSchema, ConnCheckStartEventSchema, ConnCheckStopEventSchema,
  ConnectionQualityResetActionSchema, DeleteMachineRecordsActionSchema,
  MachineSettingsOpenEventSchema, MachineSettingsSelectAgentEventSchema,
  PalettePreference, RemoveDeviceActionSchema, RunningSendPreference,
  SetAppearancePrefEventSchema, SetNotificationPrefEventSchema, SetPalettePrefEventSchema,
  SetRunningSendPrefEventSchema, ThemePreference, ToggleMachineAgentEventSchema,
  UpdateClientNameEventSchema, UpdateMachineAgentDefaultsEventSchema,
  UpdateMachineDaemonSettingsEventSchema,
  type ClientUpdateStateEvent, type SetNotificationPrefEvent,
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
  UsageScreenCloseEventSchema, UsageScreenOpenEventSchema, UsageScreenRetryEventSchema,
  UsageScreenScrubEventSchema, UsageScreenSelectSeriesEventSchema,
  UsageScreenSelectSortEventSchema, UsageSortColumn,
} from "../gen/remoteagent/core/v1/usage_view_pb";
import type { Agent, ApprovalMode, SendMode } from "../gen/remoteagent/v1/event_pb";
import { UsageRangePreset, type PlanChoice } from "../gen/remoteagent/v1/local_pb";

/**
 * Typed screen and feature intent dispatchers inherited by CoreHost.
 * Isolates UI action schemas and bridge delegations from CoreHost's lifecycle,
 * effect dispatch loop, and ViewModel cache coordination.
 */
export abstract class CoreHostActions {
  abstract readonly storage: HostStorageBridge;
  abstract readonly media: HostMediaBridge;
  protected abstract readonly transport: HostTransportBridge;

  abstract get remote(): Remote | undefined;
  abstract get isClosed(): boolean;
  abstract get isStarted(): boolean;

  abstract dispatchNavigation(event: NavigationEvent["event"], onProcessed?: () => void): void;
  abstract dispatchSession(event: SessionEvent["event"], onProcessed?: () => void): void;
  abstract dispatchMedia(event: MediaEvent["event"], onProcessed?: () => void): void;
  abstract dispatchSchedules(event: ScheduleEvent["event"], onProcessed?: () => void): void;
  abstract dispatchSettings(event: SettingsEvent["event"], onProcessed?: () => void): void;
  abstract dispatchTransport(event: TransportEvent["event"], onProcessed?: () => void): void;
  abstract dispatchSecurity(event: SecurityEvent["event"], onProcessed?: () => void): void;

  /** The run conversation last opened straight from the schedules list: going back returns there, not to its task. */
  private _scheduleRunOpenedFromList = "";
  private nextVisibleSessionOwner = 1;
  private approvalLayoutSeq = 0;

  private dispatchSettingsIfOpen(event: SettingsEvent["event"]): void {
    if (!this.isClosed) this.dispatchSettings(event);
  }

  private dispatchDraftAction(event: MediaEvent["event"]): void {
    this.media.ensureAttachmentConfigured();
    this.dispatchMedia(event);
  }

  // --- Home, Project & NewSession Intents ---

  projectRetrySave = (projectKey = "") =>
    this.dispatchNavigation({ case: "homeRetryLoad", value: create(HomeRetryLoadActionSchema, { retrySave: true, projectKey }) });
  dismissProjectChangedElsewhere = () =>
    this.dispatchNavigation({ case: "homeRetryLoad", value: create(HomeRetryLoadActionSchema, { dismissChangedElsewhere: true }) });

  retrySession(sessionId: string): void {
    if (sessionId) this.dispatchSession({ case: "sessionRetryLoad", value: create(SessionRetryLoadActionSchema, { sessionId }) });
  }

  homeSetScope = (scopeKey: string) => this.dispatchNavigation({ case: "homeSetScope", value: create(HomeSetScopeActionSchema, { scopeKey }) });
  homeSetFilter = (query: string) => this.dispatchNavigation({ case: "homeSetFilter", value: create(HomeSetFilterActionSchema, { query }) });
  homeLoadMoreEnded = () => this.dispatchNavigation({ case: "homeLoadMoreEnded", value: create(HomeLoadMoreEndedActionSchema, {}) });
  homeRetryLoad = () => this.dispatchNavigation({ case: "homeRetryLoad", value: create(HomeRetryLoadActionSchema) });
  homeSelectSession = (sessionId: string) => this.dispatchNavigation({ case: "homeSelectSession", value: create(HomeSelectSessionActionSchema, { sessionId }) });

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

  // --- Security & Onboarding Intents ---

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

  // --- Schedule Intents ---

  scheduleRefresh = (machineId = "") => this.dispatchSchedules({ case: "scheduleRefresh", value: create(ScheduleStringActionSchema, { value: machineId }) });
  scheduleListOpen = (open: boolean) => this.dispatchSchedules({ case: "scheduleListOpen", value: create(ScheduleBoolActionSchema, { value: open }) });
  scheduleSelectTask = (machineId: string, taskId: string) => this.dispatchSchedules({ case: "scheduleSelectTask", value: create(ScheduleTaskRefSchema, { machineId, taskId }) });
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
  markScheduleRunOpenedFromList(sessionId: string): void { this._scheduleRunOpenedFromList = sessionId; }
  isScheduleRunOpenedFromList(sessionId: string): boolean { return !!sessionId && this._scheduleRunOpenedFromList === sessionId; }
  clearScheduleRunOpenedFromList(sessionId?: string): void {
    if (!sessionId || this._scheduleRunOpenedFromList === sessionId) this._scheduleRunOpenedFromList = "";
  }
  getScheduleFocus(sessionId: string) { return this.storage.getScheduleFocus(sessionId); }
  clearScheduleFocus(sessionId: string): void { this.storage.clearScheduleFocus(sessionId); }
  hasUnsavedScheduleDrafts(): boolean { return this.storage.hasUnsavedScheduleDrafts(); }

  // --- Settings & Usage Intents ---

  syncBrowserPrefs(): void { this.storage.syncBrowserPrefs(); }
  setNotificationPref(patch: Omit<Partial<SetNotificationPrefEvent>, "$typeName">): void {
    this.dispatchSettingsIfOpen({ case: "setNotificationPref", value: create(SetNotificationPrefEventSchema, patch) });
  }
  enablePushNotifications(): void {
    if (this.remote) this.dispatchSettingsIfOpen({ case: "setNotificationPref", value: create(SetNotificationPrefEventSchema, { applyPush: true }) });
  }
  setAppearancePref(theme: ThemePreference): void {
    this.dispatchSettingsIfOpen({ case: "setAppearancePref", value: create(SetAppearancePrefEventSchema, { theme }) });
  }
  setPalettePref(palette: PalettePreference): void {
    this.dispatchSettingsIfOpen({ case: "setPalettePref", value: create(SetPalettePrefEventSchema, { palette }) });
  }
  setRunningSendPref(mode: RunningSendPreference): void {
    this.dispatchSettingsIfOpen({ case: "setRunningSendPref", value: create(SetRunningSendPrefEventSchema, { mode }) });
  }
  private dispatchClientName(fields: { deviceId: string; name?: string; restoreDefault?: boolean; clearError?: boolean }): void {
    this.dispatchSettingsIfOpen({ case: "updateClientName", value: create(UpdateClientNameEventSchema, fields) });
  }
  updateClientName(deviceId: string, name: string, restoreDefault = false): void {
    if (deviceId) this.dispatchClientName({ deviceId, name, restoreDefault });
  }
  clearClientRenameError(deviceId: string): void {
    this.dispatchClientName({ deviceId, clearError: true });
  }
  removeDevice(deviceId: string): void {
    if (deviceId) this.dispatchSettingsIfOpen({ case: "removeDevice", value: create(RemoveDeviceActionSchema, { deviceId }) });
  }
  deleteMachineRecords(machineId: string): void {
    if (machineId) this.dispatchSettingsIfOpen({ case: "deleteMachineRecords", value: create(DeleteMachineRecordsActionSchema, { machineId }) });
  }
  clearDeviceAction(deviceId = ""): void {
    this.dispatchSettingsIfOpen({ case: "clearDeviceAction", value: create(ClearDeviceActionEventSchema, { deviceId }) });
  }
  reportClientUpdateState(ev: Omit<Partial<ClientUpdateStateEvent>, "$typeName">): void {
    this.dispatchSettingsIfOpen({ case: "clientUpdateState", value: create(ClientUpdateStateEventSchema, ev) });
  }
  checkForUpdates(): void { this.dispatchSettingsIfOpen({ case: "checkForUpdates", value: create(CheckForUpdatesEventSchema) }); }
  openUsageScreen(machineId: string, preset = UsageRangePreset.UNSPECIFIED, customStartMs = 0n, customEndMs = 0n, opts?: { applyFocus?: boolean; focusAgent?: Agent; focusModel?: string }): void {
    if (!machineId) return;
    this.dispatchSettingsIfOpen({
      case: "usageScreenOpen",
      value: create(UsageScreenOpenEventSchema, { machineId, preset, customStartMs, customEndMs, applyFocus: opts?.applyFocus ?? false, focusAgent: opts?.focusAgent ?? (0 as Agent), focusModel: opts?.focusModel ?? "" }),
    });
  }
  closeUsageScreen(machineId = ""): void {
    this.dispatchSettingsIfOpen({ case: "usageScreenClose", value: create(UsageScreenCloseEventSchema, { machineId }) });
  }
  retryUsageScreen(machineId: string): void { if (machineId) this.dispatchSettingsIfOpen({ case: "usageScreenRetry", value: create(UsageScreenRetryEventSchema, { machineId }) }); }
  selectUsageSort(machineId: string, sortBy: UsageSortColumn): void { if (machineId) this.dispatchSettingsIfOpen({ case: "usageScreenSelectSort", value: create(UsageScreenSelectSortEventSchema, { machineId, sortBy }) }); }
  selectUsageSeries(machineId: string, seriesKey: string, toggle = true): void { if (machineId) this.dispatchSettingsIfOpen({ case: "usageScreenSelectSeries", value: create(UsageScreenSelectSeriesEventSchema, { machineId, seriesKey, toggle }) }); }
  scrubUsage(machineId: string, bucketIndex: number, clear = false): void { if (machineId) this.dispatchSettingsIfOpen({ case: "usageScreenScrub", value: create(UsageScreenScrubEventSchema, { machineId, bucketIndex, clear }) }); }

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
    if (!this.isClosed && sessionId && fileId) this.dispatchMedia({ case: "sharedFileStartDownload", value: create(SharedFileStartDownloadActionSchema, { sessionId, fileId, autoOpenIfStaying }) });
  }
  sharedFilePauseDownload(sessionId: string, fileId: string): void {
    if (!this.isClosed && sessionId && fileId) this.dispatchMedia({ case: "sharedFilePauseDownload", value: create(SharedFilePauseDownloadActionSchema, { sessionId, fileId }) });
  }
  sharedFileCancelDownload(sessionId: string, fileId: string): void {
    if (!this.isClosed && sessionId && fileId) this.dispatchMedia({ case: "sharedFileCancelDownload", value: create(SharedFileCancelDownloadActionSchema, { sessionId, fileId }) });
  }
  sharedFileDeleteLocal(sessionId: string, fileId: string): void {
    if (!this.isClosed && sessionId && fileId) this.dispatchMedia({ case: "sharedFileDeleteLocal", value: create(SharedFileDeleteLocalActionSchema, { sessionId, fileId }) });
  }
  enterVisibleSession(sessionId: string): () => void {
    if (!sessionId || this.isClosed) return () => {};
    const ownerId = String(this.nextVisibleSessionOwner++);
    this.dispatchSession({ case: "setVisibleSession", value: create(SetVisibleSessionActionSchema, { sessionId, ownerId }) });
    let left = false;
    return () => {
      if (left || this.isClosed) return;
      left = true;
      this.dispatchSession({ case: "setVisibleSession", value: create(SetVisibleSessionActionSchema, { sessionId: "", ownerId }) });
    };
  }
  sharedFileForgetSession(sessionId: string): void {
    if (!this.isClosed && sessionId) this.dispatchMedia({ case: "sharedFileForgetSession", value: create(SharedFileForgetSessionActionSchema, { sessionId }) });
  }
  sharedFileClearAllAndWait(): Promise<void> { return this.media.sharedFileClearAllAndWait(); }
  sharedFileDurationProbed(sessionId: string, fileId: string, durationMs: number): void {
    if (!this.isClosed && sessionId && fileId && Number.isFinite(durationMs) && durationMs > 0) {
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
    if (scope.id && itemId) this.dispatchDraftAction({ case: "draftRemoveItem", value: create(DraftRemoveItemActionSchema, { scope, itemId }) });
  };
  draftRetryItem = (scope: DraftScope, itemId: string) => {
    if (scope.id && itemId) this.dispatchDraftAction({ case: "draftRetryItem", value: create(DraftRetryItemActionSchema, { scope, itemId }) });
  };
  draftSetOriginal = (scope: DraftScope, original: boolean) => {
    if (scope.id) this.dispatchDraftAction({ case: "draftSetOriginal", value: create(DraftSetOriginalActionSchema, { scope, original }) });
  };
  draftShowNotice = (scope: DraftScope, text: string) => {
    if (scope.id && text.trim()) this.dispatchDraftAction({ case: "draftShowNotice", value: create(DraftShowNoticeActionSchema, { scope, text }) });
  };
  draftForgetSession = (sessionId: string) => this.media.draftForgetSession(sessionId);
  draftClearAllAndWait(): Promise<void> { return this.media.draftClearAllAndWait(); }
  attachmentPauseUpload = (scope: DraftScope, itemId: string) => {
    if (scope.id && itemId) this.dispatchDraftAction({ case: "attachmentPauseUpload", value: create(AttachmentPauseUploadActionSchema, { scope, itemId }) });
  };
  attachmentResumeUpload = (scope: DraftScope, itemId: string) => {
    if (scope.id && itemId) this.dispatchDraftAction({ case: "attachmentResumeUpload", value: create(AttachmentResumeUploadActionSchema, { scope, itemId }) });
  };
  draftSendSession = (sessionId: string, mode: SendMode) => {
    if (sessionId) this.dispatchDraftAction({ case: "draftSendSession", value: create(DraftSendSessionActionSchema, { sessionId, mode }) });
  };
  draftPutBackInput = (sessionId: string, requestId: string) => {
    if (sessionId && requestId) this.dispatchDraftAction({ case: "draftPutBackInput", value: create(DraftPutBackInputActionSchema, { sessionId, requestId }) });
  };
  draftImageViewerOpen = (scope: DraftScope, index: number) => {
    if (scope.id) this.dispatchDraftAction({ case: "draftImageViewerOpen", value: create(DraftImageViewerOpenActionSchema, { scope, index }) });
  };
  draftImageViewerNavigate = (scope: DraftScope, opts: { delta?: number; setIndex?: boolean; index?: number }) => {
    if (scope.id) this.dispatchDraftAction({ case: "draftImageViewerNavigate", value: create(DraftImageViewerNavigateActionSchema, { scope, delta: opts.delta ?? 0, setIndex: !!opts.setIndex, index: opts.index ?? 0 }) });
  };
  draftImageViewerClose = (scope: DraftScope) => {
    if (scope.id) this.dispatchDraftAction({ case: "draftImageViewerClose", value: create(DraftImageViewerCloseActionSchema, { scope }) });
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
    isPage: boolean,
    bodyVersion: string,
    measured: boolean,
    overflows: boolean,
    atBottom: boolean,
  ): void {
    const seq = BigInt(++this.approvalLayoutSeq);
    this.dispatchSession({
      case: "sessionApprovalUi",
      value: create(SessionApprovalUiActionSchema, {
        sessionId,
        approvalId,
        isPage,
        bodyVersion,
        measured,
        overflows,
        atBottom,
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
  sessionAbandonCommand(sessionId: string, slotKey: string): void {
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
  sessionLoadEarlier(sessionId: string, auto = false, windowFirstSeq = 0n): void { if (sessionId) this.dispatchSession({ case: "sessionLoadEarlier", value: create(SessionLoadEarlierActionSchema, { sessionId, auto, windowFirstSeq }) }); }
  onRestoreComposer(sessionId: string, fn: (eff: SessionRestoreComposerEffect) => void): () => void { return this.media.onRestoreComposer(sessionId, fn); }

  // --- Transport, Direct, Terminal & Machine Intents ---

  refreshDevices(): Promise<void> { return this.transport.refreshDevices(); }
  pushRpc(req: Omit<MessageInitShape<typeof PushRpcActionSchema>, "opId">): Promise<PushRpcResultEffect> { return this.transport.pushRpc(req); }
  onCleanupPicker(fn: (eff: PrepareCleanupSessionEffect) => void): () => void { return this.transport.onCleanupPicker(fn); }
  watchMachineStatus(machineId: string, mode: MachinePollMode): () => void { return this.transport.watchMachineStatus(machineId, mode); }
  retryMachineStatus(machineId: string): void { if (machineId) this.dispatchSettingsIfOpen({ case: "machineStatusRetry", value: create(MachineStatusRetryEventSchema, { machineId }) }); }
  selectMachineStatusTab(machineId: string, tab: MachineUsageTab): void { if (machineId) this.dispatchSettingsIfOpen({ case: "machineStatusTab", value: create(MachineStatusTabEventSchema, { machineId, tab }) }); }
  selectMachineStatusMainMetric(machineId: string, metric: MachineChartKind): void { if (machineId) this.dispatchSettingsIfOpen({ case: "machineStatusMainMetric", value: create(MachineStatusMainMetricEventSchema, { machineId, metric }) }); }
  scrubMachineStatus(machineId: string, kind: MachineChartKind, pointIndex: number, clear = false): void { if (machineId) this.dispatchSettingsIfOpen({ case: "machineStatusScrub", value: create(MachineStatusScrubEventSchema, { machineId, kind, pointIndex, clear }) }); }
  stepMachineStatusScrub(machineId: string, kind: MachineChartKind, stepDelta: number): void { if (machineId) this.dispatchSettingsIfOpen({ case: "machineStatusScrub", value: create(MachineStatusScrubEventSchema, { machineId, kind, stepDelta }) }); }
  cleanupMachineStatus(machineId: string): void { if (machineId) this.dispatchSettingsIfOpen({ case: "machineStatusCleanup", value: create(MachineStatusCleanupEventSchema, { machineId }) }); }
  machineSettingsOpen(machineId: string): void { if (machineId) this.dispatchSettingsIfOpen({ case: "machineSettingsOpen", value: create(MachineSettingsOpenEventSchema, { machineId }) }); }
  /** Asks for the models of one CLI, for a computer that had not sent them when its page opened. */
  machineSettingsSelectAgent(machineId: string, agent: Agent): void { if (machineId) this.dispatchSettingsIfOpen({ case: "machineSettingsSelectAgent", value: create(MachineSettingsSelectAgentEventSchema, { machineId, agent }) }); }
  toggleMachineAgent(machineId: string, agent: Agent, enabled: boolean): void { if (machineId) this.dispatchSettingsIfOpen({ case: "toggleMachineAgent", value: create(ToggleMachineAgentEventSchema, { machineId, agent, enabled }) }); }
  updateMachineAgentDefaults(machineId: string, agent: Agent, patch: {
    model?: string;
    effort?: string;
    mode?: ApprovalMode;
    orchestratorPlannerModel?: string;
    orchestratorPlannerEffort?: string;
    orchestratorExecutorModel?: string;
    orchestratorExecutorEffort?: string;
  }): void {
    if (machineId) this.dispatchSettingsIfOpen({ case: "updateMachineAgentDefaults", value: create(UpdateMachineAgentDefaultsEventSchema, { machineId, agent, ...patch }) });
  }
  updateMachineDaemonSettings(machineId: string, patch: { approvalTimeoutSeconds?: number; idleCloseMinutes?: number; imageUploadQuotaBytes?: bigint; cleanImages?: boolean }): void {
    if (machineId) this.dispatchSettingsIfOpen({ case: "updateMachineDaemonSettings", value: create(UpdateMachineDaemonSettingsEventSchema, { machineId, ...patch, cleanImages: !!patch.cleanImages }) });
  }
  updateDirectPreference(machineId: string, enabled: boolean): void { this.transport.updateDirectPreference(machineId, enabled); }
  retryDirectNow(machineId: string): Promise<boolean> { return this.transport.retryDirectNow(machineId); }
  watchDirectDiagnostics(machineId: string, open: boolean): void {
    if (machineId && !this.isClosed && this.isStarted) this.dispatchTransport({ case: "directDiagnosticsWatch", value: create(DirectDiagnosticsWatchEventSchema, { machineId, open }) });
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
    if (terminalId && !this.isClosed) {
      this.dispatchTransport({
        case: "terminalStream",
        value: create(TerminalStreamEventSchema, { terminalId, kind, opened, ...ui }),
      });
    }
  }
  onTerminalReopen(terminalId: string, fn: () => void): () => void { return this.transport.onTerminalReopen(terminalId, fn); }
  sendTerminalHistory(terminalId: string, kind: TerminalHistoryEventKind, rawPage?: Uint8Array<ArrayBuffer>): void {
    if (terminalId && !this.isClosed) this.dispatchTransport({ case: "terminalHistory", value: create(TerminalHistoryEventSchema, { terminalId, kind, rawPage }) });
  }
  onTerminalHistorySendRequest(terminalId: string, fn: (req: TerminalHistorySendRequestEffect) => void): () => void { return this.transport.onTerminalHistorySendRequest(terminalId, fn); }
  onTerminalHistoryUpdated(terminalId: string, fn: (upd: TerminalHistoryUpdatedEffect) => void): () => void { return this.transport.onTerminalHistoryUpdated(terminalId, fn); }
  startConnCheck(): void { this.dispatchSettingsIfOpen({ case: "connCheckStart", value: create(ConnCheckStartEventSchema) }); }
  stopConnCheck(): void { this.dispatchSettingsIfOpen({ case: "connCheckStop", value: create(ConnCheckStopEventSchema) }); }
  resetConnectionQuality(): void { this.dispatchSettingsIfOpen({ case: "connectionQualityReset", value: create(ConnectionQualityResetActionSchema) }); }
}
