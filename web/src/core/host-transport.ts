import { create, toBinary, type MessageInitShape } from "@bufbuild/protobuf";
import * as l10n from "../i18n";
import { PEER_PROTOCOL_VERSION } from "../protocol";
import type { Remote } from "../remote";
import { errorMessage, routeForProject, type Go } from "./host-routes";
import type { SecurityClient } from "./security-client";
import type { WebSecurityExecutor } from "./security-executor";
import {
  CommandOutcomeEventSchema,
  OutcomeSource,
  ProjectKeyActionSchema,
  ScreenTarget,
  StreamClosedEventSchema,
  StreamReadyEventSchema,
  type CacheBootstrapLoadedEvent,
  type CacheDeleteEffect,
  type CacheEventsLoadedEvent,
  type CacheWriteEffect,
  type CommandOutcomeEvent,
  type DispatchCommandEffect,
  type Event,
  type NavigationEvent,
  type SecurityEffect,
  type SettingsEvent,
  type StreamClosedEvent,
  type TransportEffect,
  type TransportEvent,
} from "../gen/remoteagent/core/v1/app_pb";
import {
  ConnBannerKind,
  type ConnectionViewModel,
  type WatchedSessionRoute,
} from "../gen/remoteagent/core/v1/connection_view_pb";
import { ConnState, type HomeViewModel } from "../gen/remoteagent/core/v1/home_view_pb";
import {
  MachineChartKind,
  MachinePollMode,
  MachineStatusCleanupEventSchema,
  MachineStatusPollTickEventSchema,
  MachineStatusRetryEventSchema,
  MachineStatusScrubEventSchema,
  MachineStatusTabEventSchema,
  MachineStatusWatchEventSchema,
  MachineUsageTab,
  type PrepareCleanupSessionEffect,
} from "../gen/remoteagent/core/v1/machine_view_pb";
import {
  PushRpcActionSchema,
  RefreshDevicesActionSchema,
  StreamRawFrameEventSchema,
  TerminalCloseActionSchema,
  TerminalConfirmRebuildActionSchema,
  TerminalInboundBytesEventSchema,
  TerminalInputActionSchema,
  TerminalOpenActionSchema,
  TerminalSocketEventSchema,
  type PushRpcResultEffect,
  type RelayRpcCancelEffect,
  type RelayRpcEffect,
  type SessionImageLoadedEffect,
  type TerminalCloseSocketEffect,
  type TerminalDeliverOutputEffect,
  type TerminalOpenSocketEffect,
  type TerminalStateChangedEffect,
} from "../gen/remoteagent/core/v1/relay_pipe_pb";
import type {
  ScheduleCacheLoadedEvent,
  ScheduleNotificationRef,
  ScheduleSeenLoadedEvent,
  ScheduleSeenToken,
} from "../gen/remoteagent/core/v1/schedules_view_pb";
import type {
  SecurityStatusChangedEffect,
  SecurityTokenUpdatedEffect,
} from "../gen/remoteagent/core/v1/security_pb";
import type { SessionViewModel } from "../gen/remoteagent/core/v1/session_view_pb";
import {
  ConnCheckStartEventSchema,
  ConnCheckStatusEventSchema,
  ConnCheckStopEventSchema,
  ConnProbeState,
  MachineSettingsOpenEventSchema,
  MachineSettingsSelectAgentEventSchema,
  ToggleMachineAgentEventSchema,
  UpdateDirectPreferenceEventSchema,
  UpdateMachineAgentDefaultsEventSchema,
  UpdateMachineDaemonSettingsEventSchema,
} from "../gen/remoteagent/core/v1/settings_view_pb";
import {
  TerminalHistoryEventKind,
  TerminalHistoryEventSchema,
  TerminalHistoryPhase,
  TerminalHistoryStatus,
  TerminalRunWidth,
  TerminalSgrColorKind,
  type TerminalHistoryParsedPage,
  type TerminalHistoryRun,
  type TerminalHistorySendRequestEffect,
  type TerminalHistoryUpdatedEffect,
} from "../gen/remoteagent/core/v1/terminal_history_pb";
import {
  CommandRouteLeg,
  DirectPreferenceEntrySchema,
  DirectPreferencesLoadedEventSchema,
  DirectRefreshDiagnosticsActionSchema,
  DirectRetryNowActionSchema,
  DirectSignalDeliveryEventSchema,
  DirectSignalReceivedEventSchema,
  TerminalStreamEventKind,
  TerminalStreamEventSchema,
  TransportConfigEventSchema,
  type DirectDcReadStatsEffect,
  type DirectPcAddCandidatesEffect,
  type DirectPcCloseEffect,
  type DirectPcConfirmEffect,
  type DirectPcCreateEffect,
  type DirectPcDescribeEffect,
  type DirectPcSendProbeEffect,
  type DirectPcSetRemoteEffect,
  type DirectPreferenceEntry,
  type DirectSignalSendEffect,
  type TerminalDirectSendEffect,
} from "../gen/remoteagent/core/v1/transport_pb";
import type { Agent, ApprovalMode } from "../gen/remoteagent/v1/event_pb";
import { CommandResultSchema } from "../gen/remoteagent/v1/remote_pb";

export interface StreamLegCallbacks {
  onReady(legId: bigint, serverTimeMs: bigint): void;
  onRawFrame(legId: bigint, rawServerFrame: Uint8Array<ArrayBuffer>): void;
  onClosed(legId: bigint, info: Omit<StreamClosedEvent, "$typeName" | "legId">): void;
}

export interface HostBridge {
  start(): void;
  stop(): void;
  setForeground(active: boolean): void;
  setNetwork(available: boolean, signature?: string): void;
  reconnectNow(networkChanged?: boolean): void;
  retryLogin(): void;
  loadMoreSessions(): Promise<boolean>;
  retryList(): void;
  retryPrefs(): void;
  retrySession(sessionId: string): void;
  retryEvents(sessionId: string): void;
  refreshDevices(): Promise<void>;
  pushRpc(req: Omit<MessageInitShape<typeof PushRpcActionSchema>, "opId">): Promise<PushRpcResultEffect>;
  fetchSessionImage(
    sessionId: string,
    imageId: string,
    machineId?: string,
    cachedEnvelope?: Uint8Array<ArrayBuffer>,
  ): Promise<SessionImageLoadedEffect>;
  terminalOpen(opId: bigint, sessionId: string, machineId: string, terminalId: string): void;
  terminalClose(streamId: string, opId?: bigint): void;
  terminalSocket(ev: MessageInitShape<typeof TerminalSocketEventSchema>): void;
  terminalInboundBytes(streamId: string, rawEnvelope: Uint8Array<ArrayBuffer>, fromDirect: boolean, pcId: bigint): void;
  terminalInput(req: MessageInitShape<typeof TerminalInputActionSchema>): void;
  terminalConfirmRebuild(streamId: string): void;
  readonly securityClient: SecurityClient;
  dispatchDirectSignal(raw: Uint8Array<ArrayBuffer>): void;
  dispatchDirectSignalDelivery(frameId: Uint8Array<ArrayBuffer>, status: number, retryAfterMs: number): void;
  changeProjectPref(kind: "pin" | "unpin" | "hide" | "unhide", path: string): void;
  dispatchEvent(ev: Event, onProcessed?: () => void): void;
  subscribe(target: ScreenTarget, fn: () => void): () => void;
  viewConnection(): ConnectionViewModel;
  viewHome(endedLimit?: number): HomeViewModel;
  viewSession(sessionId: string): SessionViewModel;
}

export interface CoreExecutor {
  openStreamLeg(
    legId: bigint,
    token: string,
    callbacks: StreamLegCallbacks,
    helloFrame?: Uint8Array<ArrayBuffer>,
  ): void;
  closeStreamLeg(legId: bigint): void;
  securityConfig?(): { account: string; deviceId: string; server?: string } | undefined;
  readBootstrapCache(opId: bigint): Promise<CacheBootstrapLoadedEvent>;
  readEventsCache(
    opId: bigint,
    sessionId: string,
    newest: boolean,
    afterSeq: bigint,
    limit: number,
    includeSnapshot?: boolean,
    beforeSeq?: bigint,
  ): Promise<CacheEventsLoadedEvent>;
  prepareCacheWrite?(eff: CacheWriteEffect): (() => Promise<void>) | undefined;
  releaseEventRefs?(ev: Event): void;
  writeCache(eff: CacheWriteEffect): Promise<void>;
  deleteCache(eff: CacheDeleteEffect): Promise<void>;
  relayRpc?(eff: RelayRpcEffect): void;
  relayRpcCancel?(eff: RelayRpcCancelEffect): void;
  executeCommandAttempt(eff: DispatchCommandEffect, signal?: AbortSignal): Promise<CommandOutcomeEvent>;
  readScheduleCache?(opId: bigint, machineId: string): Promise<ScheduleCacheLoadedEvent>;
  writeScheduleCache?(machineId: string, blob: Uint8Array): Promise<void>;
  deleteScheduleCache?(machineId: string): Promise<void>;
  loadScheduleSeen?(machineId: string): Promise<ScheduleSeenLoadedEvent>;
  saveScheduleSeen?(machineId: string, tokens: ScheduleSeenToken[]): Promise<void>;
  dismissScheduleNotifications?(runs: ScheduleNotificationRef[]): void;
  setWatchedSessions?(routes: WatchedSessionRoute[]): void;
  securityEffect?(eff: SecurityEffect["effect"] | TransportEffect["effect"]): void;
  securityTokenUpdated?(eff: SecurityTokenUpdatedEffect): void;
  securityStatusChanged?(eff: SecurityStatusChangedEffect): void;
  directSignalSend?(eff: DirectSignalSendEffect): void;
  directPcCreate?(eff: DirectPcCreateEffect): void;
  directPcDescribe?(eff: DirectPcDescribeEffect): void;
  directPcSetRemote?(eff: DirectPcSetRemoteEffect): void;
  directPcAddCandidates?(eff: DirectPcAddCandidatesEffect): void;
  directPcConfirm?(eff: DirectPcConfirmEffect): void;
  directPcClose?(eff: DirectPcCloseEffect): void;
  directPcSendProbe?(eff: DirectPcSendProbeEffect): void;
  directDcReadStats?(eff: DirectDcReadStatsEffect): void;
  terminalDirectSend?(eff: TerminalDirectSendEffect): void;
  terminalOpenSocket?(eff: TerminalOpenSocketEffect): void;
  terminalCloseSocket?(eff: TerminalCloseSocketEffect): void;
  terminalDeliverOutput?(eff: TerminalDeliverOutputEffect): void;
  terminalStateChanged?(eff: TerminalStateChangedEffect): void;
}

export interface HostTransportContext {
  isClosed(): boolean;
  isStarted(): boolean;
  getRemote(): Remote | undefined;
  getExecutor(): CoreExecutor | undefined;
  getOwnSecExec(): WebSecurityExecutor | undefined;
  getSecurityClient(): SecurityClient;
  getGo(): Go | undefined;
  dispatchTransport(event: TransportEvent["event"], onProcessed?: () => void): void;
  dispatchSettings(event: SettingsEvent["event"], onProcessed?: () => void): void;
  dispatchNavigation(event: NavigationEvent["event"], onProcessed?: () => void): void;
  dispatch(ev: Event, onProcessed?: () => void): void;
  subscribe(target: ScreenTarget, fn: () => void): () => void;
  ensureSecurityConfigured(): void;
  bumpExtra(): void;
  appendNewSessionPrompt(projectKey: string, prompt: string): void;
  start(): void;
  stop(): void;
  setForeground(active: boolean): void;
  setNetwork(available: boolean, signature?: string): void;
  reconnectNow(): void;
  retryLogin(): void;
  loadMoreSessions(): Promise<boolean>;
  retryList(): void;
  retryPrefs(): void;
  retrySession(sessionId: string): void;
  retryEvents(sessionId: string): void;
  fetchSessionImage(
    sessionId: string,
    imageId: string,
    machineId?: string,
    cachedEnvelope?: Uint8Array<ArrayBuffer>,
  ): Promise<SessionImageLoadedEffect>;
  viewConnection(): ConnectionViewModel;
  viewHome(endedLimit?: number): HomeViewModel;
  viewSession(sessionId: string): SessionViewModel;
}

/**
 * Owns relay stream leg execution, command dispatch/cancellation, RelayRpc/PushRpc bridges,
 * WebRTC direct transport executor callbacks, terminal socket/history pipes, and machine poll/conncheck.
 */
export class HostTransportBridge {
  private readonly inFlightDispatches = new Map<string, Map<string, AbortController>>();
  private readonly retryNowWaiters = new Map<string, Array<(started: boolean) => void>>();
  private readonly terminalReopenListeners = new Map<string, () => void>();
  private readonly terminalHistoryRequestListeners = new Map<string, (req: TerminalHistorySendRequestEffect) => void>();
  private readonly terminalHistoryUpdatedListeners = new Map<string, (upd: TerminalHistoryUpdatedEffect) => void>();
  private readonly machinePollTimers = new Map<string, { generation: bigint; handle: ReturnType<typeof setTimeout> }>();
  private readonly machineWatchCounts = new Map<string, { live: number; overview: number }>();
  private readonly machineWatchActive = new Map<string, { visible: boolean; mode: MachinePollMode }>();
  private readonly revertingDirect = new Set<string>();
  private readonly directToggleErrors = new Map<string, string>();
  private readonly cleanupPickerListeners = new Set<(eff: PrepareCleanupSessionEffect) => void>();
  private nextPushRpcOpId = 1n;
  private readonly pushRpcWaiters = new Map<
    bigint,
    { resolve: (eff: PushRpcResultEffect) => void; reject: (err: Error) => void }
  >();

  constructor(private readonly ctx: HostTransportContext) {}

  bindRemoteBridge(remote: Remote): void {
    remote.attachHost({
      start: () => this.ctx.start(),
      stop: () => this.ctx.stop(),
      setForeground: (active) => this.ctx.setForeground(active),
      setNetwork: (available, signature) => this.ctx.setNetwork(available, signature),
      reconnectNow: () => this.ctx.reconnectNow(),
      retryLogin: () => this.ctx.retryLogin(),
      loadMoreSessions: () => this.ctx.loadMoreSessions(),
      retryList: () => this.ctx.retryList(),
      retryPrefs: () => this.ctx.retryPrefs(),
      retrySession: (sid) => this.ctx.retrySession(sid),
      retryEvents: (sid) => this.ctx.retryEvents(sid),
      refreshDevices: () => this.refreshDevices(),
      pushRpc: (req) => this.pushRpc(req),
      fetchSessionImage: (sid, imageId, machineId, cachedEnvelope) =>
        this.ctx.fetchSessionImage(sid, imageId, machineId, cachedEnvelope),
      terminalOpen: (opId, sessionId, machineId, terminalId) =>
        this.ctx.dispatchTransport({
          case: "terminalOpen",
          value: create(TerminalOpenActionSchema, { opId, sessionId, machineId, terminalId }),
        }),
      terminalClose: (streamId, opId = 0n) =>
        this.ctx.dispatchTransport({ case: "terminalClose", value: create(TerminalCloseActionSchema, { streamId, opId }) }),
      terminalSocket: (ev) =>
        this.ctx.dispatchTransport({ case: "terminalSocket", value: create(TerminalSocketEventSchema, ev) }),
      terminalInboundBytes: (streamId, rawEnvelope, fromDirect, pcId) =>
        this.ctx.dispatchTransport({
          case: "terminalInboundBytes",
          value: create(TerminalInboundBytesEventSchema, { streamId, rawEnvelope, fromDirect, pcId }),
        }),
      terminalInput: (req) =>
        this.ctx.dispatchTransport({ case: "terminalInput", value: create(TerminalInputActionSchema, req) }),
      terminalConfirmRebuild: (streamId) =>
        this.ctx.dispatchTransport({
          case: "terminalConfirmRebuild",
          value: create(TerminalConfirmRebuildActionSchema, { streamId }),
        }),
      securityClient: this.ctx.getSecurityClient(),
      dispatchDirectSignal: (raw) => this.dispatchDirectSignal(raw),
      dispatchDirectSignalDelivery: (frameId, status, retryAfterMs) =>
        this.dispatchDirectSignalDelivery(frameId, status, retryAfterMs),
      changeProjectPref: (kind, path) =>
        this.ctx.dispatchNavigation({
          case: kind === "pin" || kind === "unpin" ? "projectTogglePin" : "projectToggleHide",
          value: create(ProjectKeyActionSchema, { projectKey: path }),
        }),
      dispatchEvent: (ev, onProcessed) => this.ctx.dispatch(ev, onProcessed),
      subscribe: (target, fn) => this.ctx.subscribe(target, fn),
      viewConnection: () => this.ctx.viewConnection(),
      viewHome: (endedLimit) => this.ctx.viewHome(endedLimit),
      viewSession: (sid) => this.ctx.viewSession(sid),
    });
  }

  emitStartupTransportConfig(): void {
    const storedPrefs = this.readStoredDirectPreferences();
    if (storedPrefs.length > 0) {
      this.ctx.dispatchTransport({
        case: "directPreferencesLoaded",
        value: create(DirectPreferencesLoadedEventSchema, { entries: storedPrefs }),
      });
    }
    const remote = this.ctx.getRemote();
    const serverHost = remote ? new URL(remote.account.server).hostname : "localhost";
    const configuredStun = import.meta.env.VITE_DIRECT_STUN_URL ?? "";
    this.ctx.dispatchTransport({
      case: "transportConfig",
      value: create(TransportConfigEventSchema, {
        supported: typeof RTCPeerConnection !== "undefined",
        account: "",
        protocolVersion: PEER_PROTOCOL_VERSION,
        serverHost,
        configuredStun,
        platformAgent: typeof navigator === "undefined" ? "" : navigator.userAgent,
      }),
    });
  }

  clearMachinePollTimers(): void {
    for (const entry of this.machinePollTimers.values()) clearTimeout(entry.handle);
    this.machinePollTimers.clear();
  }

  rejectPushWaiters(): void {
    for (const w of this.pushRpcWaiters.values()) {
      w.reject(new Error(l10n.t("errors.terminal_connection_canceled")));
    }
    this.pushRpcWaiters.clear();
  }

  abortInFlightDispatches(): void {
    for (const map of this.inFlightDispatches.values()) {
      for (const ac of map.values()) ac.abort();
    }
    this.inFlightDispatches.clear();
  }

  resetOnDetach(): void {
    this.rejectPushWaiters();
    this.directToggleErrors.clear();
    this.clearMachinePollTimers();
    this.abortInFlightDispatches();
  }

  dispose(): void {
    this.cleanupPickerListeners.clear();
    this.machineWatchCounts.clear();
    this.machineWatchActive.clear();
    this.terminalReopenListeners.clear();
    this.terminalHistoryRequestListeners.clear();
    this.terminalHistoryUpdatedListeners.clear();
    this.clearMachinePollTimers();
    this.abortInFlightDispatches();
    this.rejectPushWaiters();
    for (const list of this.retryNowWaiters.values()) {
      for (const fn of list) fn(false);
    }
    this.retryNowWaiters.clear();
  }

  // --- Relay RPC, Push RPC & Device Refresh ---

  refreshDevices(): Promise<void> {
    if (this.ctx.isClosed()) return Promise.resolve();
    this.ctx.ensureSecurityConfigured();
    return new Promise<void>((resolve) => {
      let done = false;
      const finish = () => {
        if (done) return;
        done = true;
        clearTimeout(timer);
        unsub();
        resolve();
      };
      const unsub = this.ctx.subscribe(ScreenTarget.DEVICES, finish);
      const timer = setTimeout(finish, 15_000);
      this.ctx.dispatchTransport({ case: "refreshDevices", value: create(RefreshDevicesActionSchema) });
    });
  }

  pushRpc(req: Omit<MessageInitShape<typeof PushRpcActionSchema>, "opId">): Promise<PushRpcResultEffect> {
    if (this.ctx.isClosed()) return Promise.reject(new Error("closed"));
    const opId = this.nextPushRpcOpId++;
    return new Promise<PushRpcResultEffect>((resolve, reject) => {
      this.pushRpcWaiters.set(opId, { resolve, reject });
      this.ctx.dispatchTransport({
        case: "pushRpc",
        value: create(PushRpcActionSchema, { ...req, opId } as MessageInitShape<typeof PushRpcActionSchema>),
      });
    });
  }

  // --- Machine Status, Settings & ConnCheck ---

  onCleanupPicker(fn: (eff: PrepareCleanupSessionEffect) => void): () => void {
    this.cleanupPickerListeners.add(fn);
    return () => {
      this.cleanupPickerListeners.delete(fn);
    };
  }

  private syncMachineWatch(machineId: string): void {
    if (!machineId || this.ctx.isClosed()) return;
    const c = this.machineWatchCounts.get(machineId);
    const mode =
      c && c.live > 0
        ? MachinePollMode.LIVE
        : c && c.overview > 0
          ? MachinePollMode.OVERVIEW
          : MachinePollMode.OFF;
    const visible = mode !== MachinePollMode.OFF;
    const prev = this.machineWatchActive.get(machineId);
    if ((prev && prev.visible === visible && prev.mode === mode) || (!visible && !prev)) return;
    if (visible) this.machineWatchActive.set(machineId, { visible, mode });
    else this.machineWatchActive.delete(machineId);
    this.ctx.dispatchSettings({
      case: "machineStatusWatch",
      value: create(MachineStatusWatchEventSchema, { machineId, visible, mode }),
    });
  }

  watchMachineStatus(machineId: string, mode: MachinePollMode): () => void {
    if (!machineId || mode === MachinePollMode.OFF) return () => {};
    let entry = this.machineWatchCounts.get(machineId);
    if (!entry) {
      entry = { live: 0, overview: 0 };
      this.machineWatchCounts.set(machineId, entry);
    }
    if (mode === MachinePollMode.LIVE) entry.live++;
    else entry.overview++;
    this.syncMachineWatch(machineId);
    let released = false;
    return () => {
      if (released) return;
      released = true;
      const cur = this.machineWatchCounts.get(machineId);
      if (!cur) return;
      if (mode === MachinePollMode.LIVE) cur.live = Math.max(0, cur.live - 1);
      else cur.overview = Math.max(0, cur.overview - 1);
      if (cur.live === 0 && cur.overview === 0) this.machineWatchCounts.delete(machineId);
      this.syncMachineWatch(machineId);
    };
  }

  retryMachineStatus(machineId: string): void {
    if (machineId && !this.ctx.isClosed()) {
      this.ctx.dispatchSettings({ case: "machineStatusRetry", value: create(MachineStatusRetryEventSchema, { machineId }) });
    }
  }

  selectMachineStatusTab(machineId: string, tab: MachineUsageTab): void {
    if (machineId && !this.ctx.isClosed()) {
      this.ctx.dispatchSettings({ case: "machineStatusTab", value: create(MachineStatusTabEventSchema, { machineId, tab }) });
    }
  }

  scrubMachineStatus(machineId: string, kind: MachineChartKind, pointIndex: number, clear = false): void {
    if (machineId && !this.ctx.isClosed()) {
      this.ctx.dispatchSettings({
        case: "machineStatusScrub",
        value: create(MachineStatusScrubEventSchema, { machineId, kind, pointIndex, clear }),
      });
    }
  }

  cleanupMachineStatus(machineId: string): void {
    if (machineId && !this.ctx.isClosed()) {
      this.ctx.dispatchSettings({ case: "machineStatusCleanup", value: create(MachineStatusCleanupEventSchema, { machineId }) });
    }
  }

  machineSettingsOpen(machineId: string): void {
    if (machineId && !this.ctx.isClosed()) {
      this.ctx.dispatchSettings({ case: "machineSettingsOpen", value: create(MachineSettingsOpenEventSchema, { machineId }) });
    }
  }

  machineSettingsSelectAgent(machineId: string, agent: Agent): void {
    if (machineId && !this.ctx.isClosed()) {
      this.ctx.dispatchSettings({
        case: "machineSettingsSelectAgent",
        value: create(MachineSettingsSelectAgentEventSchema, { machineId, agent }),
      });
    }
  }

  toggleMachineAgent(machineId: string, agent: Agent, enabled: boolean): void {
    if (machineId && !this.ctx.isClosed()) {
      this.ctx.dispatchSettings({
        case: "toggleMachineAgent",
        value: create(ToggleMachineAgentEventSchema, { machineId, agent, enabled }),
      });
    }
  }

  updateMachineAgentDefaults(
    machineId: string,
    agent: Agent,
    patch: { model?: string; effort?: string; mode?: ApprovalMode },
  ): void {
    if (machineId && !this.ctx.isClosed()) {
      this.ctx.dispatchSettings({
        case: "updateMachineAgentDefaults",
        value: create(UpdateMachineAgentDefaultsEventSchema, { machineId, agent, ...patch }),
      });
    }
  }

  updateMachineDaemonSettings(
    machineId: string,
    patch: {
      approvalTimeoutSeconds?: number;
      idleCloseMinutes?: number;
      imageUploadQuotaBytes?: bigint;
      cleanImages?: boolean;
    },
  ): void {
    if (machineId && !this.ctx.isClosed()) {
      this.ctx.dispatchSettings({
        case: "updateMachineDaemonSettings",
        value: create(UpdateMachineDaemonSettingsEventSchema, {
          machineId,
          ...patch,
          cleanImages: !!patch.cleanImages,
        }),
      });
    }
  }

  reportConnCheckStatus(serverState: ConnProbeState, latencyMs = 0, lastFailure = ""): void {
    if (!this.ctx.isClosed()) {
      this.ctx.dispatchSettings({
        case: "connCheckStatus",
        value: create(ConnCheckStatusEventSchema, { serverState, latencyMs, lastFailure }),
      });
    }
  }

  startConnCheck(): void {
    if (!this.ctx.isClosed()) this.ctx.dispatchSettings({ case: "connCheckStart", value: create(ConnCheckStartEventSchema) });
  }

  stopConnCheck(): void {
    if (!this.ctx.isClosed()) this.ctx.dispatchSettings({ case: "connCheckStop", value: create(ConnCheckStopEventSchema) });
  }

  // --- WebRTC Direct & Terminal Pipe ---

  directError(machineId: string): string {
    return this.directToggleErrors.get(machineId) ?? "";
  }

  private setDirectError(machineId: string, error: string): void {
    if ((this.directToggleErrors.get(machineId) ?? "") === error) return;
    if (error) this.directToggleErrors.set(machineId, error);
    else this.directToggleErrors.delete(machineId);
    this.ctx.bumpExtra();
  }

  private directPrefPrefix(): string {
    const acct = this.ctx.getRemote()?.account;
    return `remote-agent-direct:${acct?.server ?? "local"}:${acct?.deviceId ?? "local"}:`;
  }

  private directPrefKey(machineId: string): string {
    return `${this.directPrefPrefix()}${machineId}`;
  }

  readStoredDirectPreferences(): DirectPreferenceEntry[] {
    if (typeof localStorage === "undefined") return [];
    const prefix = this.directPrefPrefix();
    const entries: DirectPreferenceEntry[] = [];
    try {
      for (let i = 0; i < localStorage.length; i++) {
        const k = localStorage.key(i);
        if (!k || !k.startsWith(prefix)) continue;
        const machineId = k.slice(prefix.length);
        if (!machineId) continue;
        entries.push(
          create(DirectPreferenceEntrySchema, {
            machineId,
            enabled: localStorage.getItem(k) !== "off",
          }),
        );
      }
    } catch {
      /* Storage unavailable. */
    }
    return entries;
  }

  updateDirectPreference(machineId: string, enabled: boolean): void {
    if (!machineId || this.ctx.isClosed()) return;
    this.setDirectError(machineId, "");
    this.ctx.dispatchSettings({
      case: "updateDirectPreference",
      value: create(UpdateDirectPreferenceEventSchema, { machineId, enabled }),
    });
  }

  retryDirectNow(machineId: string): Promise<boolean> {
    if (!machineId || this.ctx.isClosed() || !this.ctx.isStarted()) return Promise.resolve(false);
    return new Promise<boolean>((resolve) => {
      let list = this.retryNowWaiters.get(machineId);
      if (!list) {
        list = [];
        this.retryNowWaiters.set(machineId, list);
      }
      list.push(resolve);
      this.ctx.dispatchTransport({ case: "directRetryNow", value: create(DirectRetryNowActionSchema, { machineId }) });
    });
  }

  refreshDirectDiagnostics(machineId: string): void {
    if (machineId && !this.ctx.isClosed() && this.ctx.isStarted()) {
      this.ctx.dispatchTransport({
        case: "directRefreshDiagnostics",
        value: create(DirectRefreshDiagnosticsActionSchema, { machineId }),
      });
    }
  }

  sendTerminalStream(terminalId: string, kind: TerminalStreamEventKind, opened: boolean): void {
    if (terminalId && !this.ctx.isClosed()) {
      this.ctx.dispatchTransport({ case: "terminalStream", value: create(TerminalStreamEventSchema, { terminalId, kind, opened }) });
    }
  }

  onTerminalReopen(terminalId: string, fn: () => void): () => void {
    this.terminalReopenListeners.set(terminalId, fn);
    return () => {
      if (this.terminalReopenListeners.get(terminalId) === fn) this.terminalReopenListeners.delete(terminalId);
    };
  }

  sendTerminalHistory(terminalId: string, kind: TerminalHistoryEventKind, rawPage?: Uint8Array<ArrayBuffer>): void {
    if (terminalId && !this.ctx.isClosed()) {
      this.ctx.dispatchTransport({
        case: "terminalHistory",
        value: create(TerminalHistoryEventSchema, { terminalId, kind, rawPage }),
      });
    }
  }

  onTerminalHistorySendRequest(
    terminalId: string,
    fn: (req: TerminalHistorySendRequestEffect) => void,
  ): () => void {
    this.terminalHistoryRequestListeners.set(terminalId, fn);
    return () => {
      if (this.terminalHistoryRequestListeners.get(terminalId) === fn) {
        this.terminalHistoryRequestListeners.delete(terminalId);
      }
    };
  }

  onTerminalHistoryUpdated(terminalId: string, fn: (upd: TerminalHistoryUpdatedEffect) => void): () => void {
    this.terminalHistoryUpdatedListeners.set(terminalId, fn);
    return () => {
      if (this.terminalHistoryUpdatedListeners.get(terminalId) === fn) {
        this.terminalHistoryUpdatedListeners.delete(terminalId);
      }
    };
  }

  dispatchDirectSignal(raw: Uint8Array<ArrayBuffer>): void {
    if (!this.ctx.isClosed() && raw.byteLength > 0) {
      this.ctx.dispatchTransport({ case: "directSignalReceived", value: create(DirectSignalReceivedEventSchema, { raw }) });
    }
  }

  dispatchDirectSignalDelivery(frameId: Uint8Array<ArrayBuffer>, status: number, retryAfterMs: number): void {
    if (!this.ctx.isClosed() && frameId.byteLength > 0) {
      this.ctx.dispatchTransport({
        case: "directSignalDelivery",
        value: create(DirectSignalDeliveryEventSchema, {
          frameId,
          status,
          retryAfterMs: BigInt(Math.max(0, Math.floor(retryAfterMs))),
        }),
      });
    }
  }

  // --- Transport Effect Handler ---

  handleEffect(transport: TransportEffect): boolean {
    const val = transport.effect;
    const exec = this.ctx.getExecutor();
    switch (val.case) {
      case "openStream":
        exec?.openStreamLeg(
          val.value.legId,
          val.value.token,
          {
            onReady: (id, serverTimeMs) =>
              !this.ctx.isClosed() &&
              this.ctx.dispatchTransport({ case: "streamReady", value: create(StreamReadyEventSchema, { legId: id, serverTimeMs }) }),
            onRawFrame: (id, rawServerFrame) =>
              !this.ctx.isClosed() &&
              this.ctx.dispatchTransport({
                case: "streamRawFrame",
                value: create(StreamRawFrameEventSchema, { legId: id, rawServerFrame }),
              }),
            onClosed: (id, info) =>
              !this.ctx.isClosed() &&
              this.ctx.dispatchTransport({ case: "streamClosed", value: create(StreamClosedEventSchema, { legId: id, ...info }) }),
          },
          val.value.helloFrame.byteLength > 0 ? new Uint8Array(val.value.helloFrame) : undefined,
        );
        return true;

      case "closeStream":
        exec?.closeStreamLeg(val.value.legId);
        return true;

      case "relayRpc": {
        const ownSec = this.ctx.getOwnSecExec();
        if (exec?.relayRpc) exec.relayRpc(val.value);
        else if (exec?.securityEffect) exec.securityEffect(val);
        else if (ownSec) void ownSec.relayRpc(val.value);
        return true;
      }

      case "relayRpcCancel": {
        const ownSec = this.ctx.getOwnSecExec();
        if (exec?.relayRpcCancel) exec.relayRpcCancel(val.value);
        else if (exec?.securityEffect) exec.securityEffect(val);
        else if (ownSec) ownSec.relayRpcCancel(val.value);
        return true;
      }

      case "pushRpcResult": {
        const res = val.value;
        const w = this.pushRpcWaiters.get(res.opId);
        if (w) {
          this.pushRpcWaiters.delete(res.opId);
          if (res.ok) w.resolve(res);
          else w.reject(new Error(res.error || "push rpc failed"));
        }
        return true;
      }

      case "dispatchCommand": {
        if (!exec) return true;
        const cmdEff = val.value;
        const ac = new AbortController();
        let byAttempt = this.inFlightDispatches.get(cmdEff.requestId);
        if (!byAttempt) {
          byAttempt = new Map();
          this.inFlightDispatches.set(cmdEff.requestId, byAttempt);
        }
        byAttempt.set(cmdEff.attemptId, ac);
        const cleanup = () => {
          const map = this.inFlightDispatches.get(cmdEff.requestId);
          if (map) {
            map.delete(cmdEff.attemptId);
            if (map.size === 0) this.inFlightDispatches.delete(cmdEff.requestId);
          }
        };
        void exec.executeCommandAttempt(cmdEff, ac.signal).then(
          (value) => {
            cleanup();
            if (!this.ctx.isClosed() && !ac.signal.aborted) this.ctx.dispatchTransport({ case: "commandOutcome", value });
          },
          (err) => {
            cleanup();
            if (this.ctx.isClosed() || ac.signal.aborted) return;
            const c = err as { code?: string; fromDaemon?: boolean; outcome?: string; message?: string };
            const value = c?.fromDaemon
              ? create(CommandOutcomeEventSchema, {
                  requestId: cmdEff.requestId,
                  attemptId: cmdEff.attemptId,
                  source: OutcomeSource.DAEMON,
                  signed: true,
                  hashesMatch: true,
                  attemptBound: true,
                  outerMatchesInner: true,
                  outerOutcome: c.outcome || "executed",
                  outerReason: c.code || "",
                  rawResult: toBinary(
                    CommandResultSchema,
                    create(CommandResultSchema, {
                      outcome: c.outcome || "executed",
                      errorCode: c.code || "",
                      errorMessage: c.message || "",
                    }),
                  ),
                })
              : create(CommandOutcomeEventSchema, {
                  requestId: cmdEff.requestId,
                  attemptId: cmdEff.attemptId,
                  source: OutcomeSource.LOCAL,
                  notForwarded: c?.outcome !== "unknown",
                  transportCode: c?.code || "failed_precondition",
                  transportDetail: errorMessage(err),
                });
            this.ctx.dispatchTransport({ case: "commandOutcome", value });
          },
        );
        return true;
      }

      case "cancelDispatch": {
        const map = this.inFlightDispatches.get(val.value.requestId);
        if (map) {
          this.inFlightDispatches.delete(val.value.requestId);
          for (const ac of map.values()) ac.abort();
        }
        return true;
      }

      case "watchedSessions":
        exec?.setWatchedSessions?.(val.value.sessions);
        return true;

      case "scheduleMachinePoll": {
        const { machineId, delayMs, generation, cancel } = val.value;
        const prev = this.machinePollTimers.get(machineId);
        if (prev) {
          clearTimeout(prev.handle);
          this.machinePollTimers.delete(machineId);
        }
        if (!cancel && !this.ctx.isClosed()) {
          const handle = setTimeout(() => {
            const cur = this.machinePollTimers.get(machineId);
            if (!cur || cur.generation !== generation) return;
            this.machinePollTimers.delete(machineId);
            if (!this.ctx.isClosed()) {
              this.ctx.dispatchSettings({
                case: "machineStatusPollTick",
                value: create(MachineStatusPollTickEventSchema, { machineId, generation }),
              });
            }
          }, Math.max(0, Number(delayMs)));
          this.machinePollTimers.set(machineId, { generation, handle });
        }
        return true;
      }

      case "prepareCleanupSession": {
        const eff = val.value;
        if (eff.needsDirectoryPicker) {
          for (const fn of [...this.cleanupPickerListeners]) fn(eff);
          return true;
        }
        const remote = this.ctx.getRemote();
        if (eff.projectKey && remote) {
          const prompt = l10n.t("machine_status.cleanup_prompt");
          this.ctx.appendNewSessionPrompt(eff.projectKey, prompt);
          if (eff.machineId) remote.draftMachines.set(eff.projectKey, eff.machineId);
          remote.focusProject = eff.projectKey;
          remote.touch();
          this.ctx.getGo()?.(routeForProject(eff.projectKey));
        }
        return true;
      }

      case "directPreference": {
        const { machineId, enabled } = val.value;
        if (this.revertingDirect.delete(machineId)) return true;
        const onFail = (err: unknown) => {
          if (this.ctx.isClosed()) return;
          this.setDirectError(machineId, errorMessage(err));
          this.revertingDirect.add(machineId);
          this.ctx.dispatchSettings({
            case: "updateDirectPreference",
            value: create(UpdateDirectPreferenceEventSchema, { machineId, enabled: !enabled }),
          });
        };
        try {
          if (typeof localStorage !== "undefined") {
            localStorage.setItem(this.directPrefKey(machineId), enabled ? "auto" : "off");
          }
        } catch (err) {
          onFail(err);
        }
        return true;
      }

      case "directSignalSend":
        exec?.directSignalSend?.(val.value);
        return true;

      case "directPcCreate":
        exec?.directPcCreate?.(val.value);
        return true;

      case "directPcDescribe":
        exec?.directPcDescribe?.(val.value);
        return true;

      case "directPcSetRemote":
        exec?.directPcSetRemote?.(val.value);
        return true;

      case "directPcAddCandidates":
        exec?.directPcAddCandidates?.(val.value);
        return true;

      case "directPcConfirm":
        exec?.directPcConfirm?.(val.value);
        return true;

      case "directPcClose":
        exec?.directPcClose?.(val.value);
        return true;

      case "directPcSendProbe":
        exec?.directPcSendProbe?.(val.value);
        return true;

      case "directDcReadStats":
        exec?.directDcReadStats?.(val.value);
        return true;

      case "directRetryNowResult": {
        const list = this.retryNowWaiters.get(val.value.machineId);
        if (list && list.length > 0) {
          const fn = list.shift()!;
          if (list.length === 0) this.retryNowWaiters.delete(val.value.machineId);
          fn(val.value.started);
        }
        return true;
      }

      case "terminalReopen":
        this.terminalReopenListeners.get(val.value.terminalId)?.();
        return true;

      case "terminalHistorySendRequest":
        this.terminalHistoryRequestListeners.get(val.value.terminalId)?.(val.value);
        return true;

      case "terminalHistoryUpdated":
        this.terminalHistoryUpdatedListeners.get(val.value.terminalId)?.(val.value);
        return true;

      case "terminalDirectSend":
        exec?.terminalDirectSend?.(val.value);
        return true;

      case "terminalOpenSocket":
        exec?.terminalOpenSocket?.(val.value);
        return true;

      case "terminalCloseSocket":
        exec?.terminalCloseSocket?.(val.value);
        return true;

      case "terminalDeliverOutput":
        exec?.terminalDeliverOutput?.(val.value);
        return true;

      case "terminalStateChanged":
        exec?.terminalStateChanged?.(val.value);
        return true;

      default:
        return false;
    }
  }
}

export {
  CommandRouteLeg,
  ConnBannerKind,
  ConnProbeState,
  ConnState,
  MachinePollMode,
  TerminalHistoryEventKind,
  TerminalHistoryPhase,
  TerminalHistoryStatus,
  TerminalRunWidth,
  TerminalSgrColorKind,
  TerminalStreamEventKind,
};
export type {
  TerminalHistoryParsedPage,
  TerminalHistoryRun,
  TerminalHistorySendRequestEffect,
  TerminalHistoryUpdatedEffect,
};
