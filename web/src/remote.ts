import { DirectExecutor } from "./transport/direct-executor";
import { cleanup } from "./cleanup";
import { Link as DeviceLink } from "./transport/link";
import { RelayPath } from "./transport/relay-path";
import type { FrameStream } from "./transport/path";
import * as l10n from "./i18n";
import type { ImagePrepareFn } from "./attachment-executor";
import type { AttachmentStore } from "./attachment-store";
import {
  clearLoginToken,
  saveLoginToken,
  securityStoreV4,
  type SecurityStoreV4,
} from "./core/security-store-v4";
import {
  disposeCoreHost,
  getCoreHost,
  readStoredScope,
  type CoreExecutor,
  type CoreHost,
  type HostBridge,
  type StreamLegCallbacks,
} from "./core/host";
export type { StreamLegCallbacks } from "./core/host";
import {
  SecurityClient,
  translateSecurityErrorMessage,
} from "./core/security-client";
import {
  CacheBootstrapLoadedEventSchema,
  CacheEventsLoadedEventSchema,
  StreamCloseReason,
  type CacheBootstrapLoadedEvent,
  type CacheDeleteEffect,
  type CacheEventsLoadedEvent,
  type CacheWriteEffect,
  type SecurityEffect,
  type TransportEffect,
} from "./gen/remoteagent/core/v1/app_pb";
import {
  SessionImageLoadStatus,
  TerminalLifecycleState,
  type RelayRpcCancelEffect,
  type RelayRpcEffect,
  type TerminalCloseSocketEffect,
  type TerminalDeliveredFrame,
  type TerminalDeliverOutputEffect,
  type TerminalOpenSocketEffect,
  type TerminalRelaySendEffect,
  type TerminalStateChangedEffect,
} from "./gen/remoteagent/core/v1/relay_pipe_pb";
import { renderText } from "./core/text";
import {
  type SecurityStatusChangedEffect,
  type SecurityTokenUpdatedEffect,
  type SecurityWorkflowStatus,
} from "./gen/remoteagent/core/v1/security_pb";
import type {
  DirectDcCancelSendEffect,
  DirectDcReadStatsEffect,
  DirectDcSendMessageEffect,
  DirectPcAddCandidatesEffect,
  DirectPcCloseEffect,
  DirectPcConfirmEffect,
  DirectPcCreateEffect,
  DirectPcDescribeEffect,
  DirectPcSendProbeEffect,
  DirectPcSetRemoteEffect,
  DirectSignalSendEffect,
} from "./gen/remoteagent/core/v1/transport_pb";
import {
  ScheduleCacheLoadedEventSchema,
  ScheduleSeenLoadedEventSchema,
  ScheduleSeenTokenSchema,
  type ScheduleCacheLoadedEvent,
  type ScheduleNotificationRef,
  type ScheduleSeenLoadedEvent,
  type ScheduleSeenToken,
} from "./gen/remoteagent/core/v1/schedules_view_pb";
import type { SharedFileStore } from "./shared-file-store";
import { dispatchSecurityEffect, WebSecurityExecutor } from "./core/security-executor";

import { NotifyKind } from "./gen/remoteagent/v1/relay_pb";
import { create } from "@bufbuild/protobuf";
import { relayFetch } from "./transport";
import { closeScheduleNotification, watchSecurityPush } from "./push";
import { apiBase, errorMessage as errorText } from "./crypto";
import { ImageFormat } from "./gen/remoteagent/v1/event_pb";
import { CACHE_PAGE_SIZE, eventCache, pinSessionOpen, type CachedEventRow, type EventCache } from "./eventcache";
import { type StoredAccount } from "./storage";

export { apiBase, errorText };

export const TermConfirmKind = { Input: 1, Restart: 2 } as const;
export type TermConfirmKind = (typeof TermConfirmKind)[keyof typeof TermConfirmKind];
export type TermStateEvent =
  | { kind: "confirm"; confirmKind: TermConfirmKind }
  | { kind: "rebuild" }
  | { kind: "reconnecting" }
  | { kind: "live" }
  | { kind: "unsentDrafts"; drafts: Uint8Array[] };
export interface TermConn {
  sendInput(data: Uint8Array<ArrayBuffer>): void;
  sendResize(cols: number, rows: number, fit: boolean): void;
  sendHistory(requestId: string, cursor: string): void;
  close(): void;
  confirmRebuild?: () => void;
}

const IMAGE_CACHE = 40;
const SCOPE_HMAC_KEY_VALUE = "scope-hmac-key";

function legKey(legId: Uint8Array): string {
  let out = "";
  for (let i = 0; i < legId.length; i++) out += legId[i].toString(16).padStart(2, "0");
  return out;
}

export type ImageResult = { kind: "ok"; blob: Blob; width: number; height: number; format: ImageFormat } | { kind: "expired" } | { kind: "missing" } | { kind: "bad"; why?: string };

type CacheWritePayload =
  | { kind: "machine"; machineId: string; raw: Uint8Array }
  | { kind: "session"; sessionId: string; machineId: string; raw: Uint8Array }
  | { kind: "keepOwner"; sessionId: string; machineId: string }
  | { kind: "events"; sessionId: string; rows: CachedEventRow[]; rawSnapshot?: Uint8Array }
  | { kind: "prefs"; raw: Uint8Array }
  | { kind: "sessionOpen"; sessionId: string; open: boolean };

export class Remote implements CoreExecutor {
  private hostBridge?: HostBridge;

  private securityStatusSnapshot?: SecurityWorkflowStatus;

  directExec: DirectExecutor;
  readonly sharedFileStore?: SharedFileStore;
  readonly attachmentStore?: AttachmentStore;
  prepareImageOverride?: ImagePrepareFn;
  private readonly secExec: WebSecurityExecutor;
  readonly deviceLink: DeviceLink;

  private unwatchSecurityPush?: () => void;
  private token = "";
  private tokenWrites: Promise<void> = Promise.resolve();
  private closed = false;
  private legs = new Map<bigint, { ws: FrameStream; stopped: boolean }>();
  private listeners = new Set<() => void>();
  private version = 0;

  network = typeof navigator === "undefined" || navigator.onLine !== false;
  removalVerified = false;
  focusProject = "";
  readonly draftMachines = new Map<string, string>();
  readonly termFirst = new Set<string>();
  readonly scroll = new Map<string, { top: number; stick: boolean }>();
  readonly approvalReasons = new Map<string, string>();

  private imageCache = new Map<string, ImageResult>();

  protected constructor(
    readonly account: StoredAccount,
    private cache?: EventCache,
    initialStatus?: SecurityWorkflowStatus,
    store: SecurityStoreV4 = securityStoreV4,
    fetchFn: typeof fetch = relayFetch,
  ) {
    if (initialStatus) {
      this.applySecurityStatusSnapshot(initialStatus);
    }
    this.secExec = new WebSecurityExecutor({
      store,
      fetch: fetchFn,
      defaultServer: account.server,
      defaultDeviceId: account.deviceId,
      emit: (ev) => this.hostBridge?.dispatchEvent(ev),
    });
    this.deviceLink = new DeviceLink(new RelayPath());
    this.directExec = this.newDirectExecutor();
  }

  static async load(
    acct: StoredAccount,
    sharedHost: CoreHost,
    initialStatus?: SecurityWorkflowStatus,
  ): Promise<Remote | undefined> {
    if (!acct.server || !acct.deviceId) return undefined;
    const status = initialStatus ?? sharedHost.securityClient.status;
    const r = new Remote(acct, eventCache(), status);
    sharedHost.attachRemote(r);
    return r;
  }

  attachHost(bridge: HostBridge) {
    this.hostBridge = bridge;
  }

  private ensureHost(): HostBridge {
    if (!this.hostBridge) {
      getCoreHost(this);
    }
    return this.hostBridge!;
  }

  protected dispatchToHost(ev: import("./gen/remoteagent/core/v1/app_pb").Event) {
    this.ensureHost().dispatchEvent(ev);
  }

  // --- Host bridge delegation for remaining Step 3-6 callers ---

  subscribe = (fn: () => void) => {
    this.listeners.add(fn);
    return () => this.listeners.delete(fn);
  };

  snapshot = () => this.version;

  touch() {
    this.changed();
  }

  protected changed(_immediate = false) {
    this.version++;
    cleanup(...[...this.listeners]);
  }

  private newDirectExecutor() {
    return new DirectExecutor({
      emit: (ev) => this.hostBridge?.dispatchEvent(ev),
    });
  }

  private nextTerminalOpId = 1n;
  private readonly pendingTerminalOpens = new Map<bigint, {
    onOpenSocket: (eff: TerminalOpenSocketEffect) => void;
    onStateChanged: (eff: TerminalStateChangedEffect) => void;
  }>();
  private readonly terminalStreams = new Map<string, {
    onRelaySend: (eff: TerminalRelaySendEffect) => void;
    onOpenSocket: (eff: TerminalOpenSocketEffect) => void;
    onCloseSocket: (eff: TerminalCloseSocketEffect) => void;
    onDeliver: (eff: TerminalDeliverOutputEffect) => void;
    onStateChanged: (eff: TerminalStateChangedEffect) => void;
  }>();

  start() {
    this.closed = false;
    // stop() closes the executor for good, so a page that was hidden and came
    // back needs a fresh one; otherwise every handshake is silently dropped.
    if (this.directExec.isClosed) this.directExec = this.newDirectExecutor();
    this.unwatchSecurityPush?.();
    this.unwatchSecurityPush = watchSecurityPush(() => {
      if (!this.closed) {
        void this.ensureHost().securityClient.syncNow(true, this.token).catch(() => undefined);
      }
    });
    this.ensureHost().start();
  }

  stop() {
    this.closed = true;
    this.directExec.close();
    this.unwatchSecurityPush?.();
    this.unwatchSecurityPush = undefined;
    this.deviceLink.closeStreams(l10n.t("errors.terminal_connection_closed"));
    for (const legId of [...this.legs.keys()]) this.closeStreamLeg(legId);
    this.hostBridge?.stop();
  }

  dispose(disposeHost = true) {
    this.stop();
    this.secExec.close();
    if (disposeHost) {
      disposeCoreHost(this);
    }
    this.hostBridge = undefined;
  }

  private applySecurityStatusSnapshot(status: SecurityWorkflowStatus) {
    const prevRemoved = this.removed;
    this.securityStatusSnapshot = status;
    if (status.removed && !this.removalVerified) {
      this.removalVerified = true;
      this.clearLocalToken();
      if (!this.closed) this.stop();
    }
    if (this.removed !== prevRemoved || this.hostBridge) {
      this.changed();
    }
  }

  setForeground(active: boolean) {
    this.ensureHost().setForeground(active);
  }

  setNetwork(available: boolean, signature?: string) {
    this.network = available;
    this.ensureHost().setNetwork(available, signature);
    this.changed(true);
  }

  reconnectNow(networkChanged = false) {
    this.ensureHost().reconnectNow(networkChanged);
  }

  loadMoreSessions(): Promise<boolean> {
    return this.ensureHost().loadMoreSessions();
  }

  retryList() {
    this.ensureHost().retryList();
  }

  retryPrefs() {
    this.ensureHost().retryPrefs();
  }

  protected sessionMachineId(sid: string): string {
    return this.hostBridge?.viewSession(sid).header?.machineId || "";
  }

  get removed(): boolean { return Boolean(this.hostBridge?.viewConnection().removed || this.securityStatusSnapshot?.removed || this.removalVerified); }
  get securityClient(): SecurityClient { return this.ensureHost().securityClient; }
  demoFlag(_name: string): boolean { return false; }

  // --- CoreExecutor: Stream / Auth / Security / Cache / Relay Pipe ---

  relayRpc(eff: RelayRpcEffect) {
    void this.secExec.relayRpc(eff);
  }

  relayRpcCancel(eff: RelayRpcCancelEffect) {
    this.secExec.relayRpcCancel(eff);
  }

  openStreamLeg(legId: bigint, token: string, callbacks: StreamLegCallbacks, helloFrame?: Uint8Array<ArrayBuffer>) {
    if (token) this.token = token;
    this.closeStreamLeg(legId);
    const ws = this.deviceLink.openPathStream(apiBase(this.account.server).replace(/^http/, "ws") + "/v1/stream");
    const state = { ws, stopped: false };
    this.legs.set(legId, state);

    const drop = (reason: StreamCloseReason, wsCloseCode = 0, diagnosticDetail = "") => {
      if (state.stopped) return;
      state.stopped = true;
      if (this.legs.get(legId) === state) this.legs.delete(legId);
      this.directExec.detachLeg(ws);
      ws.close();
      callbacks.onClosed(legId, { reason, wsCloseCode, diagnosticDetail });
    };

    ws.onOpen = () => {
      if (state.stopped || this.legs.get(legId) !== state) return;
      try {
        if (!helloFrame || helloFrame.byteLength === 0) throw new Error("missing stream hello frame");
        ws.send(helloFrame);
        this.directExec.attachLeg(ws);
      } catch (e) {
        drop(StreamCloseReason.TRANSPORT_ERROR, 0, errorText(e));
      }
    };
    ws.onError = () => drop(StreamCloseReason.TRANSPORT_ERROR);
    ws.onEnd = (code) => drop(code === 1008 ? StreamCloseReason.POLICY_VIOLATION : StreamCloseReason.DISCONNECTED, code ?? 0);
    ws.onFrame = (data) => {
      if (state.stopped || this.legs.get(legId) !== state) return;
      if (data.byteLength > 2 * 1024 * 1024) { drop(StreamCloseReason.BACKLOG_OVERFLOW, 0, "frame_too_large"); return; }
      callbacks.onRawFrame(legId, new Uint8Array(data));
    };
  }

  closeStreamLeg(legId: bigint) {
    const leg = this.legs.get(legId);
    if (!leg) return;
    leg.stopped = true;
    this.legs.delete(legId);
    this.directExec.detachLeg(leg.ws);
    leg.ws.close();
  }

  private clearLocalToken() {
    this.token = "";
    this.tokenWrites = this.tokenWrites.then(() => clearLoginToken(this.account.server, this.account.deviceId)).catch(() => undefined);
  }

  securityConfig(): { account: string; deviceId: string; server?: string } | undefined {
    return {
      account: this.account.accountId ?? "",
      deviceId: this.account.deviceId,
      server: this.account.server,
    };
  }

  securityEffect(eff: SecurityEffect["effect"] | TransportEffect["effect"]) {
    dispatchSecurityEffect(this.secExec, eff);
  }

  securityTokenUpdated(eff: SecurityTokenUpdatedEffect) {
    if (this.closed) return;
    if (eff.cleared) {
      this.clearLocalToken();
      return;
    }
    this.token = eff.token;
    this.tokenWrites = this.tokenWrites
      .then(() => saveLoginToken(this.account.server, this.account.deviceId, { token: eff.token, expiresMs: Number(eff.expiresMs) }))
      .catch(() => undefined);
  }

  securityStatusChanged(eff: SecurityStatusChangedEffect) {
    if (eff.status) {
      this.applySecurityStatusSnapshot(eff.status);
    }
  }

  async readBootstrapCache(opId: bigint): Promise<CacheBootstrapLoadedEvent> {
    const homeScopeToken = readStoredScope();
    let scopeHmacKey = new Uint8Array(32);
    if (!this.cache) {
      crypto.getRandomValues(scopeHmacKey);
      return create(CacheBootstrapLoadedEventSchema, { opId, homeScopeToken, scopeHmacKey });
    }
    try {
      const boot = await this.cache.readBootstrap(this.account);
      if (boot.scopeHmacKey) {
        scopeHmacKey = new Uint8Array(boot.scopeHmacKey);
      } else {
        crypto.getRandomValues(scopeHmacKey);
        await this.cache.set(SCOPE_HMAC_KEY_VALUE, scopeHmacKey);
      }
      return create(CacheBootstrapLoadedEventSchema, {
        opId,
        rawMachines: boot.machines,
        rawSessions: boot.sessions,
        rawPrefs: boot.prefs ?? new Uint8Array(),
        homeScopeToken,
        scopeHmacKey,
      });
    } catch (e) {
      return create(CacheBootstrapLoadedEventSchema, { opId, homeScopeToken, scopeHmacKey, error: errorText(e) });
    }
  }

  async readEventsCache(
    opId: bigint,
    sessionId: string,
    newest: boolean,
    afterSeq: bigint,
    limit: number,
    includeSnapshot = false,
    beforeSeq = 0n,
  ): Promise<CacheEventsLoadedEvent> {
    if (!this.cache) return create(CacheEventsLoadedEventSchema, { opId, sessionId });
    try {
      const cap = limit > 0 ? limit : CACHE_PAGE_SIZE;
      const rawEvents =
        beforeSeq > 0n
          ? await this.cache.readBefore(sessionId, beforeSeq, cap)
          : newest
            ? await this.cache.readNewest(sessionId, cap)
            : await this.cache.read(sessionId, afterSeq, cap);
      let rawSnapshot: Uint8Array<ArrayBuffer> | undefined;
      if (includeSnapshot) {
        const snap = await this.cache.get("snapshot:" + sessionId);
        if (snap instanceof Uint8Array && snap.length > 0) {
          rawSnapshot = new Uint8Array(snap);
        }
      }
      return create(CacheEventsLoadedEventSchema, {
        opId,
        sessionId,
        rawEvents,
        ...(rawSnapshot ? { rawSnapshot } : {}),
      });
    } catch (e) {
      return create(CacheEventsLoadedEventSchema, { opId, sessionId, error: errorText(e) });
    }
  }

  private extractCacheWrite(eff: CacheWriteEffect): CacheWritePayload | undefined {
    switch (eff.kind.case) {
      case "putMachine": {
        const { machineId, raw } = eff.kind.value;
        return machineId && raw.length > 0 ? { kind: "machine", machineId, raw } : undefined;
      }
      case "putSession": {
        const { sessionId, machineId, raw } = eff.kind.value;
        return sessionId && raw.length > 0 ? { kind: "session", sessionId, machineId, raw } : undefined;
      }
      case "keepOwner": {
        const { sessionId, machineId } = eff.kind.value;
        return sessionId && machineId ? { kind: "keepOwner", sessionId, machineId } : undefined;
      }
      case "writeStoredEvents": {
        if (!this.cache) return undefined;
        const rows: CachedEventRow[] = [];
        for (const r of eff.kind.value.rows) {
          if (r.seq > 0n && r.raw.length > 0) rows.push({ seq: r.seq, raw: r.raw });
        }
        const rawSnapshot = eff.kind.value.rawSnapshot.length > 0 ? new Uint8Array(eff.kind.value.rawSnapshot) : undefined;
        return rows.length > 0 || rawSnapshot ? { kind: "events", sessionId: eff.kind.value.sessionId, rows, rawSnapshot } : undefined;
      }
      case "rawWritePrefs":
        return eff.kind.value.length > 0 ? { kind: "prefs", raw: eff.kind.value } : undefined;
      case "setSessionOpen":
        return eff.kind.value.sessionId ? { kind: "sessionOpen", sessionId: eff.kind.value.sessionId, open: eff.kind.value.open } : undefined;
      default:
        return undefined;
    }
  }

  prepareCacheWrite(eff: CacheWriteEffect): (() => Promise<void>) | undefined {
    const payload = this.extractCacheWrite(eff);
    if (payload?.kind === "sessionOpen" && payload.open && !this.closed) {
      pinSessionOpen(payload.sessionId);
    }
    return payload ? () => this.writeCachePayload(payload) : undefined;
  }

  async writeCache(eff: CacheWriteEffect): Promise<void> {
    const payload = this.extractCacheWrite(eff);
    if (payload) await this.writeCachePayload(payload);
  }

  private async writeCachePayload(payload: CacheWritePayload): Promise<void> {
    if (this.closed) return;
    switch (payload.kind) {
      case "machine": await this.cache?.putMachine(payload.machineId, payload.raw, this.account); break;
      case "session": await this.cache?.putSession(payload.sessionId, payload.machineId, payload.raw, this.account); break;
      case "keepOwner": await this.cache?.keepSessionOwner(payload.sessionId, payload.machineId, this.account); break;
      case "events": await this.cache?.append(payload.sessionId, payload.rows, payload.rawSnapshot); break;
      case "prefs": await this.cache?.putPrefs(payload.raw, this.account); break;
      case "sessionOpen": await this.cache?.setSessionOpen(payload.sessionId, payload.open); break;
    }
  }

  async deleteCache(eff: CacheDeleteEffect): Promise<void> {
    if (this.closed) return;
    switch (eff.kind.case) {
      case "dropEventsSessionId":
        await this.cache?.drop(eff.kind.value);
        break;
      case "removeSessionId":
        await this.cache?.removeSession(eff.kind.value);
        this.scroll.delete(eff.kind.value);
        break;
      case "unlistSessionId":
        await this.cache?.unlistSession(eff.kind.value);
        break;
      case "removeMachineId":
        await this.cache?.removeMachine(eff.kind.value);
        break;
      case "dropMachineEventCachesId":
        await this.cache?.dropMachineEventCaches(eff.kind.value);
        break;
    }
  }

  // --- CoreExecutor: Direct DataChannel Byte Pipe (relay & direct routing run in Core) ---

  directSignalSend(eff: DirectSignalSendEffect) { this.directExec.signalSend(eff); }
  directPcCreate(eff: DirectPcCreateEffect) { this.directExec.pcCreate(eff); }
  directPcDescribe(eff: DirectPcDescribeEffect) { void this.directExec.pcDescribe(eff); }
  directPcSetRemote(eff: DirectPcSetRemoteEffect) { void this.directExec.pcSetRemote(eff); }
  directPcAddCandidates(eff: DirectPcAddCandidatesEffect) { void this.directExec.pcAddCandidates(eff); }
  directPcConfirm(eff: DirectPcConfirmEffect) { this.directExec.pcConfirm(eff); }
  directPcClose(eff: DirectPcCloseEffect) { this.directExec.pcClose(eff); }
  directPcSendProbe(eff: DirectPcSendProbeEffect) { this.directExec.pcSendProbe(eff); }
  directDcReadStats(eff: DirectDcReadStatsEffect) { void this.directExec.dcReadStats(eff); }
  directDcSendMessage(eff: DirectDcSendMessageEffect) { this.directExec.dcSendMessage(eff); }
  directDcCancelSend(eff: DirectDcCancelSendEffect) { this.directExec.dcCancelSend(eff); }
  terminalRelaySend(eff: TerminalRelaySendEffect) {
    this.terminalStreams.get(eff.streamId)?.onRelaySend(eff);
  }
  terminalOpenSocket(eff: TerminalOpenSocketEffect) {
    const s = this.terminalStreams.get(eff.streamId);
    if (s) s.onOpenSocket(eff);
    else this.pendingTerminalOpens.get(eff.opId)?.onOpenSocket(eff);
  }
  terminalCloseSocket(eff: TerminalCloseSocketEffect) {
    this.terminalStreams.get(eff.streamId)?.onCloseSocket(eff);
  }
  terminalDeliverOutput(eff: TerminalDeliverOutputEffect) {
    this.terminalStreams.get(eff.streamId)?.onDeliver(eff);
  }
  terminalStateChanged(eff: TerminalStateChangedEffect) {
    const s = this.terminalStreams.get(eff.streamId);
    if (s) s.onStateChanged(eff);
    else this.pendingTerminalOpens.get(eff.opId)?.onStateChanged(eff);
  }

  private keepValue(name: string, value: Record<string, unknown> | undefined) {
    return this.cache?.set(name, value && { ...value, deviceId: this.account.deviceId, server: this.account.server }).catch(() => undefined);
  }

  // --- Schedules / Images / Terminal / Devices ---

  async readScheduleCache(opId: bigint, machineId: string): Promise<ScheduleCacheLoadedEvent> {
    if (!machineId || this.closed) {
      return create(ScheduleCacheLoadedEventSchema, { opId, machineId });
    }
    try {
      const kept = (await this.cache?.get("schedules:" + machineId)) as {
        blob?: unknown;
        deviceId?: unknown;
        server?: unknown;
      } | undefined;
      if (
        !kept ||
        kept.deviceId !== this.account.deviceId ||
        kept.server !== this.account.server ||
        !(kept.blob instanceof Uint8Array) ||
        kept.blob.byteLength === 0
      ) {
        return create(ScheduleCacheLoadedEventSchema, { opId, machineId });
      }
      return create(ScheduleCacheLoadedEventSchema, { opId, machineId, rawBlob: new Uint8Array(kept.blob) });
    } catch (e) {
      return create(ScheduleCacheLoadedEventSchema, { opId, machineId, error: errorText(e) });
    }
  }

  async writeScheduleCache(machineId: string, blob: Uint8Array): Promise<void> {
    if (!machineId || this.closed || !blob.length) return;
    await this.keepValue("schedules:" + machineId, { blob });
  }

  async deleteScheduleCache(machineId: string): Promise<void> {
    if (!machineId) return;
    await this.keepValue("schedules:" + machineId, undefined);
    try {
      if (typeof localStorage !== "undefined") localStorage.removeItem(this.scheduleSeenStorageKey(machineId));
    } catch { /* ignore restricted storage */ }
  }

  private scheduleSeenStorageKey(machineId: string): string {
    return "ra-schedule-seen:" + JSON.stringify([this.account.server, this.account.deviceId, machineId]);
  }

  async loadScheduleSeen(machineId: string, opId = 0n): Promise<ScheduleSeenLoadedEvent> {
    if (!machineId) return create(ScheduleSeenLoadedEventSchema, { opId, machineId, found: false });
    try {
      const raw = typeof localStorage !== "undefined" ? localStorage.getItem(this.scheduleSeenStorageKey(machineId)) : null;
      if (raw === null) return create(ScheduleSeenLoadedEventSchema, { opId, machineId, found: false });
      const arr = JSON.parse(raw) as unknown;
      if (!Array.isArray(arr)) return create(ScheduleSeenLoadedEventSchema, { opId, machineId, found: false });
      const tokens: ScheduleSeenToken[] = [];
      for (const entry of arr) {
        if (typeof entry !== "string") continue;
        const pair = JSON.parse(entry) as unknown;
        if (Array.isArray(pair) && typeof pair[0] === "string" && typeof pair[1] === "string") {
          tokens.push(create(ScheduleSeenTokenSchema, { taskId: pair[0], runId: pair[1] }));
        }
      }
      return create(ScheduleSeenLoadedEventSchema, { opId, machineId, tokens, found: true });
    } catch (e) {
      return create(ScheduleSeenLoadedEventSchema, { opId, machineId, found: false, error: errorText(e) });
    }
  }

  async saveScheduleSeen(machineId: string, tokens: ScheduleSeenToken[]): Promise<void> {
    if (!machineId || typeof localStorage === "undefined") return;
    try {
      const encoded = tokens.map((t) => JSON.stringify([t.taskId, t.runId]));
      localStorage.setItem(this.scheduleSeenStorageKey(machineId), JSON.stringify(encoded));
    } catch {
      /* Keep working when storage is unavailable. */
    }
  }

  dismissScheduleNotifications(runs: ScheduleNotificationRef[]) {
    for (const run of runs) void closeScheduleNotification(run);
  }

  async openTerminal(
    sid: string,
    onFrame: (f: TerminalDeliveredFrame) => void | Promise<void>,
    onClose: (reason: string) => void,
    signal?: AbortSignal,
    onStateChange?: (ev: TermStateEvent) => void,
    terminalId = "",
  ): Promise<TermConn> {
    if (this.closed) throw new Error(l10n.t("errors.terminal_connection_closed"));
    if (signal?.aborted) throw new Error(l10n.t("errors.terminal_connection_canceled"));
    const host = this.ensureHost();
    const machineId = this.sessionMachineId(sid);
    const termUrl = apiBase(this.account.server).replace(/^http/, "ws") + "/v1/term";
    const opId = this.nextTerminalOpId++;
    let streamId = "";
    const sockets = new Map<string, { sock: FrameStream; reportClose: (error: string, transportError: boolean, code?: number) => void }>();
    let closed = false;
    let settled = false;
    let resolveOpening: () => void = () => {};
    let rejectOpening: (e: Error) => void = () => {};
    let deliverQueue = Promise.resolve();
    let pendingBytes = 0;
    let pendingFrames = 0;
    let maxInboundFrames = 512;
    let maxInboundBytes = 2 * 1024 * 1024;
    let maxInboundFrameBytes = 1024 * 1024;

    const closeSocket = (legId: Uint8Array) => {
      if (legId.byteLength === 0) {
        for (const s of sockets.values()) s.sock.close();
        sockets.clear();
        return;
      }
      const key = legKey(legId);
      const s = sockets.get(key);
      if (s) {
        sockets.delete(key);
        s.sock.close();
      }
    };
    const abort = () => finish(l10n.t("errors.terminal_connection_canceled"));
    const stream = this.deviceLink.openStream(onClose, (reason) => {
      closed = true;
      signal?.removeEventListener("abort", abort);
      this.pendingTerminalOpens.delete(opId);
      if (streamId) this.terminalStreams.delete(streamId);
      host.terminalClose(streamId, opId);
      if (!settled) {
        settled = true;
        rejectOpening(new Error(reason));
      }
      closeSocket(new Uint8Array(0));
    });
    const finish = (reason: string, notify = true) => stream.end(reason, notify);
    signal?.addEventListener("abort", abort, { once: true });

    const reserveBackpressure = (bytes: number): boolean => {
      if (bytes > maxInboundFrameBytes || pendingBytes + bytes > maxInboundBytes || pendingFrames >= maxInboundFrames) {
        finish(l10n.t("errors.terminal_output_backlog_reconnect_for_the_latest_display"));
        return false;
      }
      pendingBytes += bytes;
      pendingFrames++;
      return true;
    };
    const releaseBackpressure = (frames: number, bytes: number) => {
      pendingFrames = Math.max(0, pendingFrames - frames);
      pendingBytes = Math.max(0, pendingBytes - bytes);
    };

    const openSocket = (eff: TerminalOpenSocketEffect) => {
      if (closed) return;
      if (eff.maxInboundFrames > 0) maxInboundFrames = eff.maxInboundFrames;
      if (eff.maxInboundBytes > 0) maxInboundBytes = eff.maxInboundBytes;
      if (eff.maxInboundFrameBytes > 0) maxInboundFrameBytes = eff.maxInboundFrameBytes;
      const legId = new Uint8Array(eff.legId);
      const key = legKey(legId);
      const prev = sockets.get(key);
      if (prev) {
        sockets.delete(key);
        prev.sock.close();
      }
      const sock = this.deviceLink.openPathStream(termUrl);
      const reportClose = (error: string, transportError: boolean, code?: number) => {
        if (sockets.get(key)?.sock !== sock) return;
        sockets.delete(key);
        if (closed) return;
        host.terminalSocket({
          streamId: eff.streamId,
          legId,
          closed: true,
          policyViolation: code === 1008,
          error,
          transportError,
        });
      };
      sockets.set(key, { sock, reportClose });
      sock.onOpen = () => {
        if (closed || sockets.get(key)?.sock !== sock) { sock.close(); return; }
        try {
          sock.send(new Uint8Array(eff.helloBytes));
          host.terminalSocket({ streamId: eff.streamId, legId, opened: true });
        } catch (e) {
          try { sock.close(); } catch { /* ignore */ }
          reportClose(errorText(e), true);
        }
      };
      sock.onFrame = (data) => {
        if (closed || sockets.get(key)?.sock !== sock) return;
        const raw = new Uint8Array(data);
        if (!reserveBackpressure(raw.byteLength)) return;
        host.terminalInboundBytes(eff.streamId, raw);
      };
      sock.onError = () => reportClose("", true);
      sock.onEnd = (code) => reportClose("", false, code);
    };

    const onDeliver = (eff: TerminalDeliverOutputEffect) => {
      if (closed) return;
      const cf = eff.consumedFrames;
      const cb = eff.consumedBytes;
      if (eff.frames.length === 0) {
        releaseBackpressure(cf, cb);
        return;
      }
      deliverQueue = deliverQueue.then(async () => {
        try {
          for (const frame of eff.frames) {
            if (closed) break;
            await onFrame(frame);
          }
        } catch (err) {
          // Keep delivery queue alive while surfacing consumer failures without logging terminal bytes.
          if (typeof reportError === "function") reportError(err);
          else console.error(err);
        } finally {
          releaseBackpressure(cf, cb);
        }
      });
    };

    const onStateChanged = (eff: TerminalStateChangedEffect) => {
      if (closed) return;
      if (eff.unsentInputDrafts.length > 0) {
        const drafts = eff.unsentInputDrafts.filter((d) => d.byteLength > 0);
        if (drafts.length > 0) onStateChange?.({ kind: "unsentDrafts", drafts });
      }
      if (eff.openSettled && !settled) {
        settled = true;
        if (eff.openOk) { resolveOpening(); return; }
        const msg = renderText(eff.openError ?? eff.reasonText) || l10n.t("errors.terminal_connection_closed");
        finish(msg, false);
        rejectOpening(new Error(msg));
        return;
      }
      switch (eff.state) {
        case TerminalLifecycleState.CONFIRM_INPUT:
        case TerminalLifecycleState.CONFIRM_RESTART:
          if (onStateChange) onStateChange({ kind: "confirm", confirmKind: eff.state === TerminalLifecycleState.CONFIRM_RESTART ? TermConfirmKind.Restart : TermConfirmKind.Input });
          else finish(l10n.t("errors.terminal_connection_dropped"));
          break;
        case TerminalLifecycleState.REBUILD:
          finish(renderText(eff.reasonText) || l10n.t("errors.terminal_connection_closed"), false);
          onStateChange?.({ kind: "rebuild" });
          break;
        case TerminalLifecycleState.CLOSED:
          finish(renderText(eff.reasonText) || l10n.t("errors.terminal_connection_dropped"));
          break;
        case TerminalLifecycleState.RECOVERING:
          onStateChange?.({ kind: "reconnecting" });
          break;
        case TerminalLifecycleState.RECONCILED:
          onStateChange?.({ kind: "live" });
          break;
      }
    };

    this.pendingTerminalOpens.set(opId, {
      onOpenSocket: (eff) => {
        if (closed) return;
        streamId = eff.streamId;
        this.pendingTerminalOpens.delete(opId);
        this.terminalStreams.set(streamId, {
          onRelaySend: (sendEff) => {
            if (closed) return;
            const entry = sockets.get(legKey(sendEff.legId));
            if (entry?.sock.ready) {
              try {
                entry.sock.send(sendEff.sealedEnvelope as Uint8Array<ArrayBuffer>);
              } catch (e) {
                try { entry.sock.close(); } catch { /* ignore */ }
                entry.reportClose(errorText(e), true);
              }
            }
          },
          onOpenSocket: openSocket,
          onCloseSocket: (closeEff) => closeSocket(closeEff.legId),
          onDeliver,
          onStateChanged,
        });
        openSocket(eff);
      },
      onStateChanged,
    });

    await new Promise<void>((resolve, reject) => {
      resolveOpening = resolve;
      rejectOpening = reject;
      host.terminalOpen(opId, sid, machineId, terminalId);
    });
    if (closed) throw new Error(l10n.t("errors.terminal_connection_closed"));

    return {
      sendInput: (data) => {
        if (!closed && streamId) host.terminalInput({ streamId, kind: { case: "input", value: new Uint8Array(data) } });
      },
      sendResize: (cols, rows, fit) => {
        if (!closed && streamId) host.terminalInput({ streamId, kind: { case: "resize", value: { cols, rows, fit } } });
      },
      sendHistory: (requestId, cursor) => {
        if (!closed && streamId) host.terminalInput({ streamId, kind: { case: "history", value: { requestId, cursor } } });
      },
      close: () => finish(l10n.t("errors.terminal_connection_closed"), false),
      confirmRebuild: () => { if (!closed && streamId) host.terminalConfirmRebuild(streamId); },
    };
  }

  async getImage(sid: string, imageId: string): Promise<ImageResult> {
    const key = sid + "/" + imageId;
    const hit = this.imageCache.get(key);
    if (hit) { this.imageCache.delete(key); this.imageCache.set(key, hit); return hit; }
    const res = await this.ensureHost().fetchSessionImage(sid, imageId, this.sessionMachineId(sid));
    switch (res.status) {
      case SessionImageLoadStatus.OK: {
        const out: ImageResult = {
          kind: "ok",
          blob: new Blob([res.data as Uint8Array<ArrayBuffer>], { type: res.mimeType }),
          width: res.width,
          height: res.height,
          format: res.format,
        };
        this.imageCache.set(key, out);
        while (this.imageCache.size > IMAGE_CACHE) this.imageCache.delete(this.imageCache.keys().next().value!);
        return out;
      }
      case SessionImageLoadStatus.MISSING:
        return { kind: "missing" };
      case SessionImageLoadStatus.EXPIRED:
        return { kind: "expired" };
      case SessionImageLoadStatus.BAD:
        return {
          kind: "bad",
          ...(res.retiredHistory ? { why: renderText(res.errorText) || l10n.t("errors.this_history_uses_an_old_encryption_format_and_can") } : {}),
        };
      default: {
        const msg = renderText(res.errorText) || res.errorCode || l10n.t("errors.command_failed");
        throw new Error(msg);
      }
    }
  }

  cachedImage(sid: string, imageId: string): ImageResult | undefined { return this.imageCache.get(sid + "/" + imageId); }
  async pushKey(): Promise<string> {
    return (await this.ensureHost().pushRpc({ getKey: true })).publicKey;
  }
  async setPushSubscription(subscriptionJson: string, kinds: NotifyKind[]): Promise<void> {
    await this.ensureHost().pushRpc({ setWebSubscription: true, subscriptionJson, kinds });
  }

  async loadDevices(_describe = true): Promise<void> {
    try {
      await this.ensureHost().securityClient.syncNow(false, this.token);
      await this.ensureHost().refreshDevices();
      this.changed();
    } catch {
      this.changed();
    }
  }
}

export { translateSecurityErrorMessage };
