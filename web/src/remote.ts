import { create } from "@bufbuild/protobuf";
import { cleanup } from "./cleanup";
import * as l10n from "./i18n";
import type { ImagePrepareFn } from "./attachment-executor";
import type { AttachmentStore } from "./attachment-store";
import {
  clearLoginToken,
  saveLoginToken,
  type SecurityStoreV4,
} from "./core/security-store-v4";
import {
  disposeCoreHost,
  getCoreHost,
  readStoredScope,
  type CoreExecutor,
  type CoreHost,
  type StreamLegCallbacks,
} from "./core/host";
import {
  CacheBootstrapLoadedEventSchema,
  CacheEventsLoadedEventSchema,
  StreamCloseReason,
  type CacheBootstrapLoadedEvent,
  type CacheDeleteEffect,
  type CacheEventsLoadedEvent,
  type CacheWriteEffect,
  type Event,
} from "./gen/remoteagent/core/v1/app_pb";
import {
  SessionImageLoadStatus,
  TerminalStateReason,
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
import { NotifyKind } from "./gen/remoteagent/v1/relay_pb";
import { DirectExecutor } from "./transport/direct-executor";
import { closeScheduleNotification, watchSecurityPush } from "./push";
import { apiBase, errorMessage as errorText } from "./crypto";
import {
  openTerminalStream,
  TermConfirmKind,
  TerminalOpenError,
  type FrameStream,
  type PendingTerminalOpen,
  type TermConn,
  type TerminalStreamCallbacks,
  type TerminalStreamHandle,
  type TermStateEvent,
} from "./terminal-stream";
import { ImageFormat } from "./gen/remoteagent/v1/event_pb";
import { CACHE_PAGE_SIZE, eventCache, pinSessionOpen, type CachedEventRow, type EventCache } from "./eventcache";

export interface StoredAccount {
  server: string;
  deviceId: string;
  accountId?: string;
}

export {
  apiBase,
  errorText,
  TermConfirmKind,
  TerminalOpenError,
  type FrameStream,
  type TermConn,
  type TermStateEvent,
};

export class RemoteDisposedError extends Error {
  constructor() {
    super();
    this.name = "RemoteDisposedError";
  }
}

const IMAGE_CACHE = 40;
const SCOPE_HMAC_KEY_VALUE = "scope-hmac-key";

export type ImageResult =
  | { kind: "ok"; blob: Blob; width: number; height: number; format: ImageFormat }
  | { kind: "note"; text: string; canRetry: boolean };

type CacheWritePayload =
  | { kind: "machine"; machineId: string; raw: Uint8Array }
  | { kind: "session"; sessionId: string; machineId: string; raw: Uint8Array }
  | { kind: "keepOwner"; sessionId: string; machineId: string }
  | { kind: "events"; sessionId: string; rows: CachedEventRow[]; rawSnapshot?: Uint8Array }
  | { kind: "prefs"; raw: Uint8Array }
  | { kind: "sessionOpen"; sessionId: string; open: boolean };

export class Remote implements CoreExecutor {
  private host?: CoreHost;
  private securityStatusSnapshot?: SecurityWorkflowStatus;

  directExec: DirectExecutor;
  readonly sharedFileStore?: SharedFileStore;
  readonly attachmentStore?: AttachmentStore;
  readonly securityStoreOverride?: SecurityStoreV4;
  readonly securityFetchOverride?: typeof fetch;
  prepareImageOverride?: ImagePrepareFn;
  private readonly termStreams = new Set<TerminalStreamHandle>();

  private unwatchSecurityPush?: () => void;
  private token = "";
  private tokenWrites: Promise<void> = Promise.resolve();
  private paused = false;
  private disposed = false;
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
    store?: SecurityStoreV4,
    fetchFn?: typeof fetch,
  ) {
    this.securityStoreOverride = store;
    this.securityFetchOverride = fetchFn;
    if (initialStatus) {
      this.applySecurityStatusSnapshot(initialStatus);
    }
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

  get isDisposed(): boolean {
    return this.disposed;
  }

  attachHost(host: CoreHost) {
    if (this.disposed) return;
    this.host = host;
  }

  private ensureHost(): CoreHost {
    if (this.disposed) throw new RemoteDisposedError();
    if (!this.host) getCoreHost(this);
    return this.host!;
  }

  protected dispatchToHost(ev: Event) {
    this.ensureHost().dispatch(ev);
  }

  openSocket(address: string): FrameStream {
    const socket = new WebSocket(address);
    socket.binaryType = "arraybuffer";
    const stream: FrameStream = {
      get ready() { return socket.readyState === WebSocket.OPEN; },
      send(frame) { socket.send(frame); },
      close() { socket.close(); },
    };
    socket.onopen = () => stream.onOpen?.();
    socket.onmessage = (event) => stream.onFrame?.(event.data as ArrayBuffer);
    socket.onerror = () => stream.onError?.();
    socket.onclose = (event) => stream.onEnd?.(event?.code);
    return stream;
  }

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
      emit: (ev) => this.host?.dispatch(ev),
    });
  }

  private nextTerminalOpId = 1n;
  private readonly pendingTerminalOpens = new Map<bigint, PendingTerminalOpen>();
  private readonly terminalStreams = new Map<string, TerminalStreamCallbacks>();

  start() {
    if (this.disposed) return;
    this.paused = false;
    // stop() closes the executor for good, so a page that was hidden and came
    // back needs a fresh one; otherwise every handshake is silently dropped.
    if (this.directExec.isClosed) this.directExec = this.newDirectExecutor();
    this.unwatchSecurityPush?.();
    this.unwatchSecurityPush = watchSecurityPush(() => {
      if (!this.paused && !this.disposed) {
        void this.ensureHost().securityClient.syncNow(true, this.token).catch(() => undefined);
      }
    });
    this.ensureHost().start();
  }

  stop() {
    this.paused = true;
    this.directExec.close();
    this.unwatchSecurityPush?.();
    this.unwatchSecurityPush = undefined;
    const closedMsg = l10n.t("errors.terminal_connection_closed");
    cleanup(...[...this.termStreams].map((s) => () => s.end(closedMsg)));
    for (const legId of [...this.legs.keys()]) this.closeStreamLeg(legId);
    this.host?.stop();
  }

  dispose(disposeHost = true) {
    if (this.disposed) return;
    this.disposed = true;
    this.stop();
    if (disposeHost) {
      disposeCoreHost(this);
    }
    this.host = undefined;
  }

  private applySecurityStatusSnapshot(status: SecurityWorkflowStatus) {
    const prevRemoved = this.removed;
    this.securityStatusSnapshot = status;
    if (status.removed && !this.removalVerified) {
      this.removalVerified = true;
      this.clearLocalToken();
      if (!this.paused) this.stop();
    }
    if (this.removed !== prevRemoved || this.host) {
      this.changed();
    }
  }

  setNetwork(available: boolean, signature?: string) {
    if (this.disposed) return;
    this.network = available;
    this.ensureHost().setNetwork(available, signature);
    this.changed(true);
  }

  protected sessionMachineId(sid: string): string {
    return this.host?.viewSessionHeader(sid)?.machineId || "";
  }

  get removed(): boolean { return Boolean(this.host?.viewConnection().removed || this.securityStatusSnapshot?.removed || this.removalVerified); }
  demoFlag(_name: string): boolean { return false; }

  // --- CoreExecutor: Stream / Auth / Security / Cache / Relay Pipe ---

  relayRpc(eff: RelayRpcEffect) {
    void this.host?.storage.secExec?.relayRpc(eff);
  }

  relayRpcCancel(eff: RelayRpcCancelEffect) {
    this.host?.storage.secExec?.relayRpcCancel(eff);
  }

  openStreamLeg(legId: bigint, token: string, callbacks: StreamLegCallbacks, helloFrame?: Uint8Array<ArrayBuffer>) {
    if (token) this.token = token;
    this.closeStreamLeg(legId);
    const ws = this.openSocket(apiBase(this.account.server).replace(/^http/, "ws") + "/v1/stream");
    const state = { ws, stopped: false };
    this.legs.set(legId, state);

    const drop = (reason: StreamCloseReason, wsCloseCode = 0) => {
      if (state.stopped) return;
      state.stopped = true;
      if (this.legs.get(legId) === state) this.legs.delete(legId);
      this.directExec.detachLeg(ws);
      ws.close();
      callbacks.onClosed(legId, { reason, wsCloseCode });
    };

    ws.onOpen = () => {
      if (state.stopped || this.legs.get(legId) !== state) return;
      try {
        if (!helloFrame || helloFrame.byteLength === 0) throw new Error("missing stream hello frame");
        ws.send(helloFrame);
        this.directExec.attachLeg(ws);
      } catch {
        drop(StreamCloseReason.TRANSPORT_ERROR, 0);
      }
    };
    ws.onError = () => drop(StreamCloseReason.TRANSPORT_ERROR);
    ws.onEnd = (code) => drop(code === 1008 ? StreamCloseReason.POLICY_VIOLATION : StreamCloseReason.DISCONNECTED, code ?? 0);
    ws.onFrame = (data) => {
      if (state.stopped || this.legs.get(legId) !== state) return;
      if (data.byteLength > 2 * 1024 * 1024) { drop(StreamCloseReason.BACKLOG_OVERFLOW, 0); return; }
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

  securityTokenUpdated(eff: SecurityTokenUpdatedEffect) {
    if (this.disposed) return;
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
    if (payload?.kind === "sessionOpen" && payload.open && !this.disposed) {
      pinSessionOpen(payload.sessionId);
    }
    return payload ? () => this.writeCachePayload(payload) : undefined;
  }

  private async writeCachePayload(payload: CacheWritePayload): Promise<void> {
    if (this.disposed) return;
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
    if (this.disposed) return;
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

  // --- CoreExecutor: Terminal Byte Pipe ---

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
    if (!machineId || this.disposed) {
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
    if (!machineId || this.disposed || !blob.length) return;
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
    onClose: (reason: string, closeReason?: TerminalStateReason) => void,
    signal?: AbortSignal,
    onStateChange?: (ev: TermStateEvent) => void,
    terminalId = "",
  ): Promise<TermConn> {
    if (this.paused || this.disposed) throw new TerminalOpenError(l10n.t("errors.terminal_connection_closed"), TerminalStateReason.CLOSED);
    if (signal?.aborted) throw new TerminalOpenError(l10n.t("errors.terminal_connection_canceled"), TerminalStateReason.CANCELED);
    return openTerminalStream(
      {
        server: this.account.server,
        host: this.ensureHost(),
        opId: this.nextTerminalOpId++,
        machineId: this.sessionMachineId(sid),
        termStreams: this.termStreams,
        pendingTerminalOpens: this.pendingTerminalOpens,
        terminalStreams: this.terminalStreams,
        openSocket: (url) => this.openSocket(url),
      },
      sid,
      onFrame,
      onClose,
      signal,
      onStateChange,
      terminalId,
    );
  }

  async getImage(sid: string, imageId: string): Promise<ImageResult> {
    const key = sid + "/" + imageId;
    const hit = this.imageCache.get(key);
    if (hit) { this.imageCache.delete(key); this.imageCache.set(key, hit); return hit; }
    const res = await this.ensureHost().fetchSessionImage(sid, imageId, this.sessionMachineId(sid));
    if (res.status === SessionImageLoadStatus.OK) {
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
    return { kind: "note", text: renderText(res.noteText), canRetry: res.canRetry };
  }

  async reportImageOutcome(
    sid: string,
    imageId: string,
    status: SessionImageLoadStatus,
    errorCode = "",
    errorReason = "",
  ): Promise<ImageResult> {
    const res = await this.ensureHost().fetchSessionImage(
      sid,
      imageId,
      this.sessionMachineId(sid),
      undefined,
      { status, errorCode, errorReason },
    );
    return { kind: "note", text: renderText(res.noteText), canRetry: res.canRetry };
  }

  cachedImage(sid: string, imageId: string): ImageResult | undefined { return this.imageCache.get(sid + "/" + imageId); }
  async pushKey(): Promise<string> {
    return (await this.ensureHost().pushRpc({ getKey: true })).publicKey;
  }
  async setPushSubscription(subscriptionJson: string, kinds: NotifyKind[]): Promise<void> {
    await this.ensureHost().pushRpc({ setWebSubscription: true, subscriptionJson, kinds });
  }

  async loadDevices(_describe = true): Promise<void> {
    if (this.disposed) return;
    try {
      await this.ensureHost().securityClient.syncNow(false, this.token);
      await this.ensureHost().refreshDevices();
      this.changed();
    } catch {
      this.changed();
    }
  }
}
