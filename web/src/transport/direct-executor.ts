import { create } from "@bufbuild/protobuf";
import {
  EventSchema as CoreEventSchema,
  type Event as CoreEvent,
  type TransportEvent,
} from "../gen/remoteagent/core/v1/app_pb";
import {
  DirectDcMessageReceivedEventSchema,
  DirectDcSendResultEventSchema,
  DirectDcStateEventSchema,
  DirectDcStatsEventSchema,
  DirectPcCandidatesAddedEventSchema,
  DirectPcClosedEventSchema,
  DirectPcCreatedEventSchema,
  DirectPcDescriptionEventSchema,
  DirectPcLocalCandidateEventSchema,
  DirectPcProbeReceivedEventSchema,
  DirectPcRemoteSetEventSchema,
  DirectPcStateEventSchema,
  DirectPcStunErrorEventSchema,
  type DirectDcCancelSendEffect,
  type DirectDcReadStatsEffect,
  type DirectDcSendMessageEffect,
  type DirectPcAddCandidatesEffect,
  type DirectPcCloseEffect,
  type DirectPcConfirmEffect,
  type DirectPcCreateEffect,
  type DirectPcDescribeEffect,
  type DirectPcSendProbeEffect,
  type DirectPcSetRemoteEffect,
  type DirectSignalSendEffect,
} from "../gen/remoteagent/core/v1/transport_pb";
import type { FrameStream } from "./path";
import { DirectBudget, DirectChannel } from "./direct-channel";
import { errorName } from "../crypto";

const utf8Dec = new TextDecoder("utf-8", { fatal: true });

interface PcEntry {
  channel: DirectChannel;
  machineId: string;
  use: number;
  confirmed: boolean;
  closedByCore: boolean;
}

interface ActiveSend {
  pcId: bigint;
  sendId: bigint;
  ac: AbortController;
  handedOff: boolean;
  settled: boolean;
}

/**
 * Thin platform I/O executor for Core's direct-path coordinator: owns WebRTC PCs
 * and raw byte send/receive without parsing v1.PeerFrame or v1.Envelope payloads.
 */
export class DirectExecutor {
  readonly budget = new DirectBudget();
  private readonly pcs = new Map<bigint, PcEntry>();
  private readonly activeSends = new Map<bigint, ActiveSend>();
  private leg?: FrameStream;
  private closed = false;

  constructor(
    private readonly options: {
      emit: (ev: CoreEvent) => void;
      factory?: (config: RTCConfiguration) => RTCPeerConnection;
    },
  ) {}

  get isClosed() { return this.closed; }

  private emit(ev: TransportEvent["event"]) {
    if (!this.closed) {
      this.options.emit(create(CoreEventSchema, { domain: { case: "transport", value: { event: ev } } }));
    }
  }

  attachLeg(leg: FrameStream) {
    this.leg = leg;
  }

  detachLeg(leg: FrameStream) {
    if (this.leg === leg) this.leg = undefined;
  }

  signalSend(eff: DirectSignalSendEffect): boolean {
    const leg = this.leg;
    if (this.closed || !leg?.ready || eff.rawPeerFrame.byteLength === 0) return false;
    try {
      leg.send(eff.rawPeerFrame as Uint8Array<ArrayBuffer>);
      return true;
    } catch {
      return false;
    }
  }

  pcCreate(eff: DirectPcCreateEffect) {
    if (this.closed) {
      this.emit({ case: "directPcCreated", value: create(DirectPcCreatedEventSchema, { pcId: eff.pcId, ok: false }) });
      return;
    }
    const existing = this.pcs.get(eff.pcId);
    if (existing) {
      existing.closedByCore = true;
      this.pcs.delete(eff.pcId);
      this.failActiveSendsForPc(eff.pcId, "pc_replaced");
      existing.channel.close();
    }
    const entry: PcEntry = {
      channel: undefined as unknown as DirectChannel,
      machineId: eff.machineId,
      use: eff.use,
      confirmed: false,
      closedByCore: false,
    };
    this.pcs.set(eff.pcId, entry);
    try {
      entry.channel = new DirectChannel({
        peer: eff.machineId,
        roundId: eff.roundId,
        use: eff.use,
        generation: eff.generation,
        budget: this.budget,
        stun: eff.stunServers,
        factory: this.options.factory,
        valid: () => !this.closed && this.pcs.get(eff.pcId) === entry,
        candidate: (cand) => {
          if (this.closed || this.pcs.get(eff.pcId) !== entry) return;
          if (!cand || !cand.candidate) {
            this.emit({
              case: "directPcLocalCandidate",
              value: create(DirectPcLocalCandidateEventSchema, { pcId: eff.pcId, endOfCandidates: true }),
            });
            return;
          }
          this.emit({
            case: "directPcLocalCandidate",
            value: create(DirectPcLocalCandidateEventSchema, {
              pcId: eff.pcId,
              candidate: cand.candidate,
            }),
          });
        },
        state: (kind, value) => {
          if (this.closed || this.pcs.get(eff.pcId) !== entry) return;
          this.emit({ case: "directPcState", value: create(DirectPcStateEventSchema, { pcId: eff.pcId, kind, value }) });
        },
        dcState: (open) => {
          if (this.closed || this.pcs.get(eff.pcId) !== entry) return;
          this.emit({ case: "directDcState", value: create(DirectDcStateEventSchema, { pcId: eff.pcId, open }) });
        },
        stunError: (code, address) => {
          if (this.closed || this.pcs.get(eff.pcId) !== entry) return;
          this.emit({ case: "directPcStunError", value: create(DirectPcStunErrorEventSchema, { pcId: eff.pcId, code, address }) });
        },
        probeReply: (raw) => {
          if (this.closed || this.pcs.get(eff.pcId) !== entry) return;
          this.emit({ case: "directPcProbeReceived", value: create(DirectPcProbeReceivedEventSchema, { pcId: eff.pcId, raw }) });
        },
        frame: (raw) => this.handleDcFrame(eff.pcId, entry, raw),
        closed: (reason) => {
          const cur = this.pcs.get(eff.pcId);
          if (cur === entry) this.pcs.delete(eff.pcId);
          // Flush active writes with exact handedOff state BEFORE emitting DirectPcClosedEvent.
          this.failActiveSendsForPc(eff.pcId, reason || "pc_closed");
          if (!entry.closedByCore) {
            this.emit({
              case: "directPcClosed",
              value: create(DirectPcClosedEventSchema, { pcId: eff.pcId, reason: reason ?? "" }),
            });
          }
        },
      });
      this.pcs.set(eff.pcId, entry);
      this.emit({ case: "directPcCreated", value: create(DirectPcCreatedEventSchema, { pcId: eff.pcId, ok: true }) });
    } catch {
      this.pcs.delete(eff.pcId);
      this.emit({ case: "directPcCreated", value: create(DirectPcCreatedEventSchema, { pcId: eff.pcId, ok: false }) });
    }
  }

  async pcDescribe(eff: DirectPcDescribeEffect): Promise<void> {
    const entry = this.pcs.get(eff.pcId);
    if (!entry) {
      this.emit({ case: "directPcDescription", value: create(DirectPcDescriptionEventSchema, { pcId: eff.pcId, ok: false }) });
      return;
    }
    try {
      const sdp = await entry.channel.description(eff.offer, eff.iceRestart);
      this.emit({ case: "directPcDescription", value: create(DirectPcDescriptionEventSchema, { pcId: eff.pcId, sdp, ok: true }) });
    } catch {
      this.emit({ case: "directPcDescription", value: create(DirectPcDescriptionEventSchema, { pcId: eff.pcId, ok: false }) });
    }
  }

  async pcSetRemote(eff: DirectPcSetRemoteEffect): Promise<void> {
    const entry = this.pcs.get(eff.pcId);
    if (!entry) {
      this.emit({ case: "directPcRemoteSet", value: create(DirectPcRemoteSetEventSchema, { pcId: eff.pcId, ok: false, error: "closed" }) });
      return;
    }
    try {
      await entry.channel.remote(eff.sdp as Uint8Array<ArrayBuffer>, eff.offer);
      this.emit({ case: "directPcRemoteSet", value: create(DirectPcRemoteSetEventSchema, { pcId: eff.pcId, ok: true }) });
    } catch (err) {
      this.emit({ case: "directPcRemoteSet", value: create(DirectPcRemoteSetEventSchema, { pcId: eff.pcId, ok: false, error: errorName(err) || "Error" }) });
    }
  }

  async pcAddCandidates(eff: DirectPcAddCandidatesEffect): Promise<void> {
    const entry = this.pcs.get(eff.pcId);
    if (!entry) {
      this.emit({ case: "directPcCandidatesAdded", value: create(DirectPcCandidatesAddedEventSchema, { pcId: eff.pcId, ok: false, error: "closed" }) });
      return;
    }
    try {
      for (const c of eff.candidates) {
        const line = utf8Dec.decode(c.line);
        const ufrag = c.ufrag.byteLength ? utf8Dec.decode(c.ufrag) : undefined;
        const mid = c.mid.byteLength ? utf8Dec.decode(c.mid) : undefined;
        await entry.channel.addCandidate({
          candidate: line,
          ...(ufrag ? { usernameFragment: ufrag } : {}),
          ...(mid !== undefined ? { sdpMid: mid } : {}),
          sdpMLineIndex: c.mlineIndex,
        });
      }
      if (eff.endOfCandidates) {
        await entry.channel.addCandidate(null);
      }
      this.emit({ case: "directPcCandidatesAdded", value: create(DirectPcCandidatesAddedEventSchema, { pcId: eff.pcId, ok: true }) });
    } catch (err) {
      this.emit({ case: "directPcCandidatesAdded", value: create(DirectPcCandidatesAddedEventSchema, { pcId: eff.pcId, ok: false, error: errorName(err) || "Error" }) });
    }
  }

  pcConfirm(eff: DirectPcConfirmEffect) {
    const entry = this.pcs.get(eff.pcId);
    if (!entry || entry.machineId !== eff.machineId || entry.use !== eff.use) return;
    entry.confirmed = true;
    entry.channel.confirm();
  }

  pcClose(eff: DirectPcCloseEffect) {
    const entry = this.pcs.get(eff.pcId);
    if (!entry) return;
    entry.closedByCore = true;
    this.pcs.delete(eff.pcId);
    this.failActiveSendsForPc(eff.pcId, eff.reason || "pc_closed");
    entry.channel.close();
  }

  pcSendProbe(eff: DirectPcSendProbeEffect) {
    const entry = this.pcs.get(eff.pcId);
    if (!entry) return;
    entry.channel.sendProbe(eff.raw as Uint8Array<ArrayBuffer>);
  }

  dcSendMessage(eff: DirectDcSendMessageEffect) {
    const entry = this.pcs.get(eff.pcId);
    if (this.closed || !entry || !entry.confirmed || !entry.channel.ready) {
      if (eff.sendId > 0n) {
        this.emit({
          case: "directDcSendResult",
          value: create(DirectDcSendResultEventSchema, {
            pcId: eff.pcId,
            sendId: eff.sendId,
            ok: false,
            handedOff: false,
            error: "not_ready",
          }),
        });
      }
      return;
    }
    const raw = eff.payload as Uint8Array<ArrayBuffer>;
    if (eff.sendId === 0n) {
      void entry.channel.write(raw, () => {}).catch(() => {});
      return;
    }
    const send: ActiveSend = { pcId: eff.pcId, sendId: eff.sendId, ac: new AbortController(), handedOff: false, settled: false };
    this.activeSends.set(eff.sendId, send);
    void entry.channel
      .write(raw, () => { send.handedOff = true; }, send.ac.signal)
      .then(
        () => this.settleSend(send, true, ""),
        () => this.settleSend(send, false, send.ac.signal.aborted ? "canceled" : "write_failed"),
      );
  }

  dcCancelSend(eff: DirectDcCancelSendEffect) {
    const send = this.activeSends.get(eff.sendId);
    if (!send || send.pcId !== eff.pcId) return;
    send.ac.abort();
    if (!send.handedOff) {
      this.settleSend(send, false, "canceled");
    }
  }

  sendTerminalFrame(pcId: bigint, raw: Uint8Array<ArrayBuffer>): boolean {
    const entry = this.pcs.get(pcId);
    if (!entry || !entry.confirmed || !entry.channel.ready || entry.use !== 1) return false;
    void entry.channel.write(raw, () => {}).catch(() => {});
    return true;
  }

  async dcReadStats(eff: DirectDcReadStatsEffect): Promise<void> {
    const entry = this.pcs.get(eff.pcId);
    if (!entry) {
      this.emit({ case: "directDcStats", value: create(DirectDcStatsEventSchema, { pcId: eff.pcId, failed: true }) });
      return;
    }
    try {
      const report = await entry.channel.readStats();
      if (!this.closed && this.pcs.get(eff.pcId) === entry) {
        this.emit({ case: "directDcStats", value: create(DirectDcStatsEventSchema, { pcId: eff.pcId, report }) });
      }
    } catch {
      if (!this.closed && this.pcs.get(eff.pcId) === entry) {
        this.emit({ case: "directDcStats", value: create(DirectDcStatsEventSchema, { pcId: eff.pcId, failed: true }) });
      }
    }
  }

  private settleSend(send: ActiveSend, ok: boolean, error: string) {
    if (send.settled) return;
    send.settled = true;
    if (this.activeSends.get(send.sendId) === send) {
      this.activeSends.delete(send.sendId);
    }
    if (send.sendId > 0n) {
      this.emit({
        case: "directDcSendResult",
        value: create(DirectDcSendResultEventSchema, {
          pcId: send.pcId,
          sendId: send.sendId,
          ok,
          handedOff: send.handedOff,
          error,
        }),
      });
    }
  }

  private failActiveSendsForPc(pcId: bigint, error: string) {
    for (const send of [...this.activeSends.values()]) {
      if (send.pcId === pcId) {
        send.ac.abort();
        this.settleSend(send, false, error);
      }
    }
  }

  private handleDcFrame(pcId: bigint, entry: PcEntry, raw: Uint8Array<ArrayBuffer>) {
    if (this.closed || this.pcs.get(pcId) !== entry) return;
    this.emit({
      case: "directDcMessageReceived",
      value: create(DirectDcMessageReceivedEventSchema, { pcId, rawEnvelope: raw }),
    });
  }

  close() {
    if (this.closed) return;
    this.closed = true;
    this.leg = undefined;
    for (const send of this.activeSends.values()) send.ac.abort();
    this.activeSends.clear();
    for (const [pcId, entry] of [...this.pcs]) {
      entry.closedByCore = true;
      this.pcs.delete(pcId);
      entry.channel.close();
    }
  }
}
