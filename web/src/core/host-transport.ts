import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { errorMessage } from "../crypto";
import * as l10n from "../i18n";
import { PEER_PROTOCOL_VERSION } from "../protocol";
import type { DirectExecutor } from "../transport/direct-executor";
import { routeForProject } from "./host-routes";
import { renderText } from "./text";
import type { CoreHost } from "./host";
import {
  CommandOutcomeEventSchema,
  OutcomeSource,
  ScreenTarget,
  StreamClosedEventSchema,
  type CacheBootstrapLoadedEvent,
  type CacheDeleteEffect,
  type CacheEventsLoadedEvent,
  type CacheWriteEffect,
  type CommandOutcomeEvent,
  type DispatchCommandEffect,
  type SecurityEffect,
  type StreamClosedEvent,
  type TransportEffect,
} from "../gen/remoteagent/core/v1/app_pb";
import { ConnBannerKind } from "../gen/remoteagent/core/v1/connection_view_pb";
import { ConnState } from "../gen/remoteagent/core/v1/home_view_pb";
import {
  MachinePollMode,
  MachineStatusPollTickEventSchema,
  MachineStatusWatchEventSchema,
  type PrepareCleanupSessionEffect,
} from "../gen/remoteagent/core/v1/machine_view_pb";
import {
  PushRpcActionSchema,
  RefreshDevicesActionSchema,
  StreamRawFrameEventSchema,
  type PushRpcResultEffect,
  type RelayRpcCancelEffect,
  type RelayRpcEffect,
  type TerminalCloseSocketEffect,
  type TerminalDeliverOutputEffect,
  type TerminalOpenSocketEffect,
  type TerminalRelaySendEffect,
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
import {
  ConnProbeState,
  UpdateDirectPreferenceEventSchema,
} from "../gen/remoteagent/core/v1/settings_view_pb";
import {
  TerminalHistoryEventKind,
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
  DirectPreferenceEntrySchema,
  DirectPreferencesLoadedEventSchema,
  DirectRetryNowActionSchema,
  TerminalStreamEventKind,
  TransportConfigEventSchema,
  type DirectPreferenceEntry,
} from "../gen/remoteagent/core/v1/transport_pb";

export interface StreamLegCallbacks {
  onRawFrame(legId: bigint, rawServerFrame: Uint8Array<ArrayBuffer>): void;
  onClosed(legId: bigint, info: Partial<Omit<StreamClosedEvent, "$typeName" | "legId">>): void;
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
  writeCache?(eff: CacheWriteEffect): Promise<void>;
  deleteCache(eff: CacheDeleteEffect): Promise<void>;
  relayRpc?(eff: RelayRpcEffect): void;
  relayRpcCancel?(eff: RelayRpcCancelEffect): void;
  /** Minimal hook for DemoRemote / test fake executors (production paths use RelayRpcEffect & DirectDcSendMessageEffect). */
  executeCommandAttempt?(eff: DispatchCommandEffect): Promise<CommandOutcomeEvent>;
  readScheduleCache?(opId: bigint, machineId: string): Promise<ScheduleCacheLoadedEvent>;
  writeScheduleCache?(machineId: string, blob: Uint8Array): Promise<void>;
  deleteScheduleCache?(machineId: string): Promise<void>;
  loadScheduleSeen?(machineId: string, opId?: bigint): Promise<ScheduleSeenLoadedEvent>;
  saveScheduleSeen?(machineId: string, tokens: ScheduleSeenToken[]): Promise<void>;
  dismissScheduleNotifications?(runs: ScheduleNotificationRef[]): void;
  securityEffect?(eff: SecurityEffect["effect"] | TransportEffect["effect"]): void;
  securityTokenUpdated?(eff: SecurityTokenUpdatedEffect): void;
  securityStatusChanged?(eff: SecurityStatusChangedEffect): void;
  readonly directExec?: DirectExecutor;
  terminalRelaySend?(eff: TerminalRelaySendEffect): void;
  terminalOpenSocket?(eff: TerminalOpenSocketEffect): void;
  terminalCloseSocket?(eff: TerminalCloseSocketEffect): void;
  terminalDeliverOutput?(eff: TerminalDeliverOutputEffect): void;
  terminalStateChanged?(eff: TerminalStateChangedEffect): void;
}

/**
 * Owns relay stream leg execution, command dispatch/cancellation, RelayRpc/PushRpc bridges,
 * WebRTC direct transport executor callbacks, terminal socket/history pipes, and machine poll/conncheck.
 */
export class HostTransportBridge {
  private readonly retryNowWaiters = new Map<string, Array<(started: boolean) => void>>();
  private readonly terminalReopenListeners = new Map<string, () => void>();
  private readonly terminalHistoryRequestListeners = new Map<string, (req: TerminalHistorySendRequestEffect) => void>();
  private readonly terminalHistoryUpdatedListeners = new Map<string, (upd: TerminalHistoryUpdatedEffect) => void>();
  private readonly machinePollTimers = new Map<string, { generation: bigint; handle: ReturnType<typeof setTimeout> }>();
  private nextMachineWatcherId = 1;
  private readonly revertingDirect = new Set<string>();
  private readonly directToggleErrors = new Map<string, string>();
  private readonly cleanupPickerListeners = new Set<(eff: PrepareCleanupSessionEffect) => void>();
  private nextPushRpcOpId = 1n;
  private readonly pushRpcWaiters = new Map<
    bigint,
    { resolve: (eff: PushRpcResultEffect) => void; reject: (err: Error) => void }
  >();

  constructor(private readonly host: CoreHost) {}

  emitStartupTransportConfig(): void {
    const storedPrefs = this.readStoredDirectPreferences();
    if (storedPrefs.length > 0) {
      this.host.dispatchTransport({
        case: "directPreferencesLoaded",
        value: create(DirectPreferencesLoadedEventSchema, { entries: storedPrefs }),
      });
    }
    const remote = this.host.remote;
    const serverHost = remote ? new URL(remote.account.server).hostname : "localhost";
    const configuredStun = import.meta.env.VITE_DIRECT_STUN_URL ?? "";
    this.host.dispatchTransport({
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

  resetOnDetach(): void {
    this.rejectPushWaiters();
    this.directToggleErrors.clear();
    this.clearMachinePollTimers();
  }

  dispose(): void {
    this.cleanupPickerListeners.clear();
    this.terminalReopenListeners.clear();
    this.terminalHistoryRequestListeners.clear();
    this.terminalHistoryUpdatedListeners.clear();
    this.clearMachinePollTimers();
    this.rejectPushWaiters();
    for (const list of this.retryNowWaiters.values()) {
      for (const fn of list) fn(false);
    }
    this.retryNowWaiters.clear();
  }

  // --- Relay RPC, Push RPC & Device Refresh ---

  refreshDevices(): Promise<void> {
    if (this.host.isClosed) return Promise.resolve();
    this.host.storage.ensureSecurityConfigured();
    return new Promise<void>((resolve) => {
      let done = false;
      const finish = () => {
        if (done) return;
        done = true;
        clearTimeout(timer);
        unsub();
        resolve();
      };
      const unsub = this.host.subscribe(ScreenTarget.DEVICES, finish);
      const timer = setTimeout(finish, 15_000);
      this.host.dispatchTransport({ case: "refreshDevices", value: create(RefreshDevicesActionSchema) });
    });
  }

  pushRpc(req: Omit<MessageInitShape<typeof PushRpcActionSchema>, "opId">): Promise<PushRpcResultEffect> {
    if (this.host.isClosed) return Promise.reject(new Error("closed"));
    const opId = this.nextPushRpcOpId++;
    return new Promise<PushRpcResultEffect>((resolve, reject) => {
      this.pushRpcWaiters.set(opId, { resolve, reject });
      this.host.dispatchTransport({
        case: "pushRpc",
        value: create(PushRpcActionSchema, { ...req, opId } as MessageInitShape<typeof PushRpcActionSchema>),
      });
    });
  }

  // --- Machine Status & Direct Preferences ---

  onCleanupPicker(fn: (eff: PrepareCleanupSessionEffect) => void): () => void {
    this.cleanupPickerListeners.add(fn);
    return () => { this.cleanupPickerListeners.delete(fn); };
  }

  watchMachineStatus(machineId: string, mode: MachinePollMode): () => void {
    if (!machineId || mode === MachinePollMode.OFF || this.host.isClosed) return () => {};
    const watcherId = String(this.nextMachineWatcherId++);
    this.host.dispatchSettings({
      case: "machineStatusWatch",
      value: create(MachineStatusWatchEventSchema, { machineId, visible: true, mode, watcherId }),
    });
    let released = false;
    return () => {
      if (released || this.host.isClosed) return;
      released = true;
      this.host.dispatchSettings({
        case: "machineStatusWatch",
        value: create(MachineStatusWatchEventSchema, { machineId, visible: false, mode: MachinePollMode.OFF, watcherId }),
      });
    };
  }

  directError(machineId: string): string {
    return this.directToggleErrors.get(machineId) ?? "";
  }

  private setDirectError(machineId: string, error: string): void {
    if ((this.directToggleErrors.get(machineId) ?? "") === error) return;
    if (error) this.directToggleErrors.set(machineId, error);
    else this.directToggleErrors.delete(machineId);
    this.host.bumpExtra();
  }

  private directPrefPrefix(): string {
    const acct = this.host.remote?.account;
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
    if (!machineId || this.host.isClosed) return;
    this.setDirectError(machineId, "");
    this.host.dispatchSettings({
      case: "updateDirectPreference",
      value: create(UpdateDirectPreferenceEventSchema, { machineId, enabled }),
    });
  }

  retryDirectNow(machineId: string): Promise<boolean> {
    if (!machineId || this.host.isClosed || !this.host.isStarted) return Promise.resolve(false);
    return new Promise<boolean>((resolve) => {
      let list = this.retryNowWaiters.get(machineId);
      if (!list) {
        list = [];
        this.retryNowWaiters.set(machineId, list);
      }
      list.push(resolve);
      this.host.dispatchTransport({ case: "directRetryNow", value: create(DirectRetryNowActionSchema, { machineId }) });
    });
  }

  private registerTerminalListener<T>(map: Map<string, T>, terminalId: string, fn: T): () => void {
    map.set(terminalId, fn);
    return () => { if (map.get(terminalId) === fn) map.delete(terminalId); };
  }

  onTerminalReopen(terminalId: string, fn: () => void): () => void {
    return this.registerTerminalListener(this.terminalReopenListeners, terminalId, fn);
  }

  onTerminalHistorySendRequest(terminalId: string, fn: (req: TerminalHistorySendRequestEffect) => void): () => void {
    return this.registerTerminalListener(this.terminalHistoryRequestListeners, terminalId, fn);
  }

  onTerminalHistoryUpdated(terminalId: string, fn: (upd: TerminalHistoryUpdatedEffect) => void): () => void {
    return this.registerTerminalListener(this.terminalHistoryUpdatedListeners, terminalId, fn);
  }

  // --- Transport Effect Handler ---

  handleEffect(transport: TransportEffect): boolean {
    const val = transport.effect;
    const exec = this.host.executor;
    switch (val.case) {
      case "openStream":
        exec?.openStreamLeg(
          val.value.legId,
          val.value.token,
          {
            onRawFrame: (id, rawServerFrame) =>
              !this.host.isClosed &&
              this.host.dispatchTransport({
                case: "streamRawFrame",
                value: create(StreamRawFrameEventSchema, { legId: id, rawServerFrame }),
              }),
            onClosed: (id, info) =>
              !this.host.isClosed &&
              this.host.dispatchTransport({ case: "streamClosed", value: create(StreamClosedEventSchema, { legId: id, ...info }) }),
          },
          val.value.helloFrame.byteLength > 0 ? new Uint8Array(val.value.helloFrame) : undefined,
        );
        return true;

      case "closeStream":
        exec?.closeStreamLeg(val.value.legId);
        return true;

      case "relayRpc": {
        const ownSec = this.host.storage.ownSecExec;
        if (exec?.relayRpc) exec.relayRpc(val.value);
        else if (exec?.securityEffect) exec.securityEffect(val);
        else if (ownSec) void ownSec.relayRpc(val.value);
        return true;
      }

      case "relayRpcCancel": {
        const ownSec = this.host.storage.ownSecExec;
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
        const cmdEff = val.value;
        if (!exec?.executeCommandAttempt) {
          this.host.dispatchTransport({
            case: "commandOutcome",
            value: create(CommandOutcomeEventSchema, {
              requestId: cmdEff.requestId,
              attemptId: cmdEff.attemptId,
              source: OutcomeSource.LOCAL,
              notForwarded: true,
              transportCode: "failed_precondition",
              transportDetail: "missing command executor",
            }),
          });
          return true;
        }
        void exec.executeCommandAttempt(cmdEff).then(
          (value) => {
            if (!this.host.isClosed) this.host.dispatchTransport({ case: "commandOutcome", value });
          },
          (err) => {
            if (this.host.isClosed) return;
            const c = err as { code?: string; outcome?: string };
            this.host.dispatchTransport({
              case: "commandOutcome",
              value: create(CommandOutcomeEventSchema, {
                requestId: cmdEff.requestId,
                attemptId: cmdEff.attemptId,
                source: OutcomeSource.LOCAL,
                notForwarded: c?.outcome !== "unknown",
                transportCode: c?.code || "failed_precondition",
                transportDetail: errorMessage(err),
              }),
            });
          },
        );
        return true;
      }

      case "scheduleMachinePoll": {
        const { machineId, delayMs, generation, cancel } = val.value;
        const prev = this.machinePollTimers.get(machineId);
        if (prev) {
          clearTimeout(prev.handle);
          this.machinePollTimers.delete(machineId);
        }
        if (!cancel && !this.host.isClosed) {
          const handle = setTimeout(() => {
            const cur = this.machinePollTimers.get(machineId);
            if (!cur || cur.generation !== generation) return;
            this.machinePollTimers.delete(machineId);
            if (!this.host.isClosed) {
              this.host.dispatchSettings({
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
        const remote = this.host.remote;
        if (eff.projectKey && remote) {
          const prompt = renderText(eff.promptText);
          this.host.appendNewSessionPrompt(eff.projectKey, prompt);
          if (eff.machineId) remote.draftMachines.set(eff.projectKey, eff.machineId);
          remote.focusProject = eff.projectKey;
          remote.touch();
          this.host.navigator?.(routeForProject(eff.projectKey));
        }
        return true;
      }

      case "directPreference": {
        const { machineId, enabled } = val.value;
        if (this.revertingDirect.delete(machineId)) return true;
        try {
          if (typeof localStorage !== "undefined") {
            localStorage.setItem(this.directPrefKey(machineId), enabled ? "auto" : "off");
          }
        } catch (err) {
          if (!this.host.isClosed) {
            this.setDirectError(machineId, errorMessage(err));
            this.revertingDirect.add(machineId);
            this.host.dispatchSettings({
              case: "updateDirectPreference",
              value: create(UpdateDirectPreferenceEventSchema, { machineId, enabled: !enabled }),
            });
          }
        }
        return true;
      }

      case "directSignalSend": exec?.directExec?.signalSend(val.value); return true;
      case "directPcCreate": exec?.directExec?.pcCreate(val.value); return true;
      case "directPcDescribe": void exec?.directExec?.pcDescribe(val.value); return true;
      case "directPcSetRemote": void exec?.directExec?.pcSetRemote(val.value); return true;
      case "directPcAddCandidates": void exec?.directExec?.pcAddCandidates(val.value); return true;
      case "directPcConfirm": exec?.directExec?.pcConfirm(val.value); return true;
      case "directPcClose": exec?.directExec?.pcClose(val.value); return true;
      case "directPcSendProbe": exec?.directExec?.pcSendProbe(val.value); return true;
      case "directDcReadStats": void exec?.directExec?.dcReadStats(val.value); return true;
      case "directDcSendMessage": exec?.directExec?.dcSendMessage(val.value); return true;
      case "directDcCancelSend": exec?.directExec?.dcCancelSend(val.value); return true;

      case "directRetryNowResult": {
        const list = this.retryNowWaiters.get(val.value.machineId);
        if (list && list.length > 0) {
          const fn = list.shift()!;
          if (list.length === 0) this.retryNowWaiters.delete(val.value.machineId);
          fn(val.value.started);
        }
        return true;
      }

      case "terminalReopen": this.terminalReopenListeners.get(val.value.terminalId)?.(); return true;
      case "terminalHistorySendRequest": this.terminalHistoryRequestListeners.get(val.value.terminalId)?.(val.value); return true;
      case "terminalHistoryUpdated": this.terminalHistoryUpdatedListeners.get(val.value.terminalId)?.(val.value); return true;
      case "terminalRelaySend": exec?.terminalRelaySend?.(val.value); return true;
      case "terminalOpenSocket": exec?.terminalOpenSocket?.(val.value); return true;
      case "terminalCloseSocket": exec?.terminalCloseSocket?.(val.value); return true;
      case "terminalDeliverOutput": exec?.terminalDeliverOutput?.(val.value); return true;
      case "terminalStateChanged": exec?.terminalStateChanged?.(val.value); return true;

      default:
        return false;
    }
  }
}

export {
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
