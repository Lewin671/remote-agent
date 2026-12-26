import { cleanup } from "./cleanup";
import { apiBase, errorMessage as errorText, hex } from "./crypto";
import type { CoreHost } from "./core/host";
import { renderText } from "./core/text";
import * as l10n from "./i18n";
import {
  TerminalLifecycleState,
  TerminalStateReason,
  type TerminalCloseSocketEffect,
  type TerminalDeliveredFrame,
  type TerminalDeliverOutputEffect,
  type TerminalOpenSocketEffect,
  type TerminalRelaySendEffect,
  type TerminalStateChangedEffect,
} from "./gen/remoteagent/core/v1/relay_pipe_pb";

export interface FrameStream {
  readonly ready: boolean;
  onOpen?: () => void;
  onFrame?: (data: ArrayBuffer) => void;
  onError?: () => void;
  onEnd?: (code?: number) => void;
  send(frame: Uint8Array<ArrayBuffer>): void;
  close(): void;
}

export class TerminalOpenError extends Error {
  constructor(message: string, readonly closeReason: TerminalStateReason) {
    super(message);
  }
}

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

export interface TerminalStreamHandle {
  end(reason: string, notify?: boolean, closeReason?: TerminalStateReason): void;
}

export interface PendingTerminalOpen {
  onOpenSocket: (eff: TerminalOpenSocketEffect) => void;
  onStateChanged: (eff: TerminalStateChangedEffect) => void;
}

export interface TerminalStreamCallbacks {
  onRelaySend: (eff: TerminalRelaySendEffect) => void;
  onOpenSocket: (eff: TerminalOpenSocketEffect) => void;
  onCloseSocket: (eff: TerminalCloseSocketEffect) => void;
  onDeliver: (eff: TerminalDeliverOutputEffect) => void;
  onStateChanged: (eff: TerminalStateChangedEffect) => void;
}

export interface TerminalStreamContext {
  readonly server: string;
  readonly host: CoreHost;
  readonly opId: bigint;
  readonly machineId: string;
  readonly termStreams: Set<TerminalStreamHandle>;
  readonly pendingTerminalOpens: Map<bigint, PendingTerminalOpen>;
  readonly terminalStreams: Map<string, TerminalStreamCallbacks>;
  openSocket(url: string): FrameStream;
}

export async function openTerminalStream(
  ctx: TerminalStreamContext,
  sid: string,
  onFrame: (f: TerminalDeliveredFrame) => void | Promise<void>,
  onClose: (reason: string, closeReason?: TerminalStateReason) => void,
  signal?: AbortSignal,
  onStateChange?: (ev: TermStateEvent) => void,
  terminalId = "",
): Promise<TermConn> {
  const { host, opId, machineId, termStreams, pendingTerminalOpens, terminalStreams } = ctx;
  const termUrl = apiBase(ctx.server).replace(/^http/, "ws") + "/v1/term";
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
    const key = hex(legId);
    const s = sockets.get(key);
    if (s) {
      sockets.delete(key);
      s.sock.close();
    }
  };
  const abort = () => finish(l10n.t("errors.terminal_connection_canceled"), true, TerminalStateReason.CANCELED);
  let streamEnded = false;
  const stream: TerminalStreamHandle = {
    end: (reason: string, notify = true, closeReason?: TerminalStateReason) => {
      if (streamEnded) return;
      streamEnded = true;
      termStreams.delete(stream);
      cleanup(
        () => {
          closed = true;
          signal?.removeEventListener("abort", abort);
          pendingTerminalOpens.delete(opId);
          if (streamId) terminalStreams.delete(streamId);
          host.terminalClose(streamId, opId);
          if (!settled) {
            settled = true;
            rejectOpening(closeReason ? new TerminalOpenError(reason, closeReason) : new Error(reason));
          }
          closeSocket(new Uint8Array(0));
        },
        () => { if (notify) onClose(reason, closeReason); },
      );
    },
  };
  termStreams.add(stream);
  const finish = (reason: string, notify = true, closeReason?: TerminalStateReason) => stream.end(reason, notify, closeReason);
  signal?.addEventListener("abort", abort, { once: true });

  const reserveBackpressure = (bytes: number): boolean => {
    if (bytes > maxInboundFrameBytes || pendingBytes + bytes > maxInboundBytes || pendingFrames >= maxInboundFrames) {
      finish(l10n.t("errors.terminal_output_backlog_reconnect_for_the_latest_display"), true, TerminalStateReason.OUTPUT_BACKLOG);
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
    const key = hex(legId);
    const prev = sockets.get(key);
    if (prev) {
      sockets.delete(key);
      prev.sock.close();
    }
    const sock = ctx.openSocket(termUrl);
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
      finish(msg, false, eff.reason);
      rejectOpening(new TerminalOpenError(msg, eff.reason));
      return;
    }
    switch (eff.state) {
      case TerminalLifecycleState.CONFIRM_INPUT:
      case TerminalLifecycleState.CONFIRM_RESTART:
        if (onStateChange) onStateChange({ kind: "confirm", confirmKind: eff.state === TerminalLifecycleState.CONFIRM_RESTART ? TermConfirmKind.Restart : TermConfirmKind.Input });
        else finish(l10n.t("errors.terminal_connection_dropped"), true, TerminalStateReason.DROPPED);
        break;
      case TerminalLifecycleState.REBUILD:
        finish(renderText(eff.reasonText) || l10n.t("errors.terminal_connection_closed"), false, eff.reason);
        onStateChange?.({ kind: "rebuild" });
        break;
      case TerminalLifecycleState.CLOSED:
        finish(renderText(eff.reasonText) || l10n.t("errors.terminal_connection_dropped"), true, eff.reason);
        break;
      case TerminalLifecycleState.RECOVERING:
        onStateChange?.({ kind: "reconnecting" });
        break;
      case TerminalLifecycleState.RECONCILED:
        onStateChange?.({ kind: "live" });
        break;
    }
  };

  pendingTerminalOpens.set(opId, {
    onOpenSocket: (eff) => {
      if (closed) return;
      streamId = eff.streamId;
      pendingTerminalOpens.delete(opId);
      terminalStreams.set(streamId, {
        onRelaySend: (sendEff) => {
          if (closed) return;
          const entry = sockets.get(hex(sendEff.legId));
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
