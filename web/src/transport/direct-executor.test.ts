import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { afterEach, describe, expect, it, vi } from "vitest";
import { FragmentSchema } from "../gen/remoteagent/v1/transport_pb";
import type { Event as CoreEvent, TransportEvent } from "../gen/remoteagent/core/v1/app_pb";
import { deferred } from "../test/wait";

const unwrapTransport = (ev: CoreEvent): TransportEvent["event"] => {
  if (ev.domain.case !== "transport") throw new Error("expected transport domain");
  return ev.domain.value.event;
};
import {
  DirectCandFamily,
  DirectCandType,
  DirectDcCancelSendEffectSchema,
  DirectDcReadStatsEffectSchema,
  DirectDcSendMessageEffectSchema,
  DirectPcAddCandidatesEffectSchema,
  DirectPcCloseEffectSchema,
  DirectPcConfirmEffectSchema,
  DirectPcCreateEffectSchema,
  DirectPcDescribeEffectSchema,
  DirectPcSetRemoteEffectSchema,
  DirectSignalSendEffectSchema,
  DirectStateKind,
} from "../gen/remoteagent/core/v1/transport_pb";
import { DirectExecutor } from "./direct-executor";
import { fakeRTC } from "../test/peer/fake-rtc";

describe("DirectExecutor", () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.useRealTimers();
  });

  it("bridges raw PeerFrame signaling, PC lifecycle, stats without IPs, and opaque DC byte send/receive", async () => {
    const sdk = fakeRTC();
    const events: TransportEvent["event"][] = [];
    const sentFrames: Uint8Array[] = [];
    const receivedMsg = deferred<void>();
    const send2Result = deferred<void>();

    const exec = new DirectExecutor({
      emit: (ev) => {
        const inner = unwrapTransport(ev);
        events.push(inner);
        if (inner.case === "directDcMessageReceived" && inner.value.pcId === 11n && inner.value.rawEnvelope.length === 4 && inner.value.rawEnvelope[0] === 0x11) {
          receivedMsg.resolve();
        }
        if (inner.case === "directDcSendResult" && inner.value.pcId === 11n && inner.value.sendId === 2n && inner.value.ok && inner.value.handedOff) {
          send2Result.resolve();
        }
      },
      factory: sdk.factory,
    });

    // Attach leg and verify signalSend writes rawPeerFrame verbatim
    const leg = {
      ready: true,
      send: (raw: Uint8Array<ArrayBuffer>) => sentFrames.push(raw),
      close: () => {},
    };
    const rawPeerFrame = Uint8Array.from([0x0a, 0x05, 1, 2, 3, 4, 5]);
    exec.attachLeg(leg);
    expect(exec.signalSend(create(DirectSignalSendEffectSchema, { rawPeerFrame }))).toBe(true);
    expect(sentFrames).toHaveLength(1);
    expect(sentFrames[0]).toEqual(rawPeerFrame);
    expect(exec.signalSend(create(DirectSignalSendEffectSchema, {}))).toBe(false);

    // Create PC & describe/remote/candidates
    exec.pcCreate(create(DirectPcCreateEffectSchema, {
      pcId: 11n,
      machineId: "mac",
      roundId: 1n,
      use: 1,
      generation: 1n,
      stunServers: ["stun:example.com:3478"],
    }));
    const pc = sdk.pcs[0]!;
    const validSdp = "v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\nm=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\na=fingerprint:sha-256 AA:BB\r\n";
    pc.createOffer.mockResolvedValue({ type: "offer", sdp: validSdp });
    await exec.pcDescribe(create(DirectPcDescribeEffectSchema, { pcId: 11n, offer: true, iceRestart: false }));
    await exec.pcSetRemote(create(DirectPcSetRemoteEffectSchema, { pcId: 11n, offer: false, sdp: new TextEncoder().encode(validSdp) }));
    await exec.pcAddCandidates(create(DirectPcAddCandidatesEffectSchema, {
      pcId: 11n,
      candidates: [{ line: new TextEncoder().encode("candidate:1 1 udp 2122260223 192.0.2.1 5000 typ host"), ufrag: new Uint8Array(), mid: new TextEncoder().encode("0"), mlineIndex: 0 }],
      endOfCandidates: true,
    }));
    expect(pc.addIceCandidate).toHaveBeenCalledTimes(2);
    expect(events.some((e) => e.case === "directPcCreated" && e.value.ok)).toBe(true);
    expect(events.some((e) => e.case === "directPcDescription" && e.value.ok)).toBe(true);
    expect(events.some((e) => e.case === "directPcRemoteSet" && e.value.ok)).toBe(true);
    expect(events.some((e) => e.case === "directPcCandidatesAdded" && e.value.ok)).toBe(true);

    // Inbound DC message BEFORE confirm must wait; delivered verbatim AFTER pcConfirm
    const dc = pc.channels[0]!;
    dc.readyState = "open";
    dc.onopen?.();
    pc.state("connected");
    expect(events.some((e) => e.case === "directDcState" && e.value.open)).toBe(true);
    expect(events.some((e) => e.case === "directPcState" && e.value.kind === DirectStateKind.CONN)).toBe(true);

    const makeDcFragment = async (rawBytes: Uint8Array<ArrayBuffer>) => {
      const digest = new Uint8Array(await crypto.subtle.digest("SHA-256", rawBytes));
      return toBinary(FragmentSchema, create(FragmentSchema, {
        messageId: crypto.getRandomValues(new Uint8Array(16)),
        index: 0,
        count: 1,
        ciphertextLength: rawBytes.byteLength,
        ciphertextSha256: digest,
        pathGeneration: 1n,
        fragment: rawBytes,
      }));
    };

    const opaqueInbound = Uint8Array.from([0x11, 0x22, 0x33, 0x44]);
    const inboundFrag = (await makeDcFragment(opaqueInbound)).buffer as ArrayBuffer;
    const realDigest = crypto.subtle.digest.bind(crypto.subtle);
    let resolveDigestStarted!: (p: Promise<ArrayBuffer>) => void;
    const digestStarted = new Promise<Promise<ArrayBuffer>>((r) => { resolveDigestStarted = r; });
    const digestSpy = vi.spyOn(crypto.subtle, "digest").mockImplementation((algo, data) => {
      const p = realDigest(algo, data);
      resolveDigestStarted(p);
      return p;
    });
    try {
      dc.onmessage?.({ data: inboundFrag });
      await (await digestStarted);
      for (let i = 0; i < 4; i++) await Promise.resolve();
    } finally {
      digestSpy.mockRestore();
    }
    expect(events.some((e) => e.case === "directDcMessageReceived")).toBe(false);

    // Unconfirmed dcSendMessage emits directDcSendResult(ok=false, handedOff=false)
    exec.dcSendMessage(create(DirectDcSendMessageEffectSchema, { pcId: 11n, sendId: 1n, payload: Uint8Array.from([1]) }));
    expect(events.some((e) =>
      e.case === "directDcSendResult" && e.value.sendId === 1n && !e.value.ok && !e.value.handedOff
    )).toBe(true);

    exec.pcConfirm(create(DirectPcConfirmEffectSchema, { pcId: 11n, machineId: "mac", use: 1 }));
    await receivedMsg.promise;

    // Confirmed dcSendMessage writes to DC and reports ok=true, handedOff=true
    exec.dcSendMessage(create(DirectDcSendMessageEffectSchema, { pcId: 11n, sendId: 2n, payload: Uint8Array.from([9, 8, 7]) }));
    await send2Result.promise;
    expect(dc.send).toHaveBeenCalledTimes(1);

    // dcReadStats forwards sanitized stats without IPs
    pc.report = [
      { id: "lc", type: "local-candidate", candidateType: "host", address: "10.0.0.2" },
      { id: "rc", type: "remote-candidate", candidateType: "srflx", address: "203.0.113.9" },
      { id: "cp", type: "candidate-pair", localCandidateId: "lc", remoteCandidateId: "rc", nominated: true, state: "succeeded" },
    ];
    await exec.dcReadStats(create(DirectDcReadStatsEffectSchema, { pcId: 11n }));
    const statsEv = events.find((e) => e.case === "directDcStats");
    expect(statsEv?.case).toBe("directDcStats");
    if (statsEv?.case === "directDcStats") {
      expect(statsEv.value.report?.pairs[0]?.localType).toBe(DirectCandType.HOST);
      expect(statsEv.value.report?.pairs[0]?.remoteFamily).toBe(DirectCandFamily.V4);
      expect(JSON.stringify(statsEv.value.report)).not.toContain("203.0.113.9");
    }

    // Core-initiated pcClose does not emit directPcClosed back
    exec.pcClose(create(DirectPcCloseEffectSchema, { pcId: 11n }));
    expect(events.some((e) => e.case === "directPcClosed")).toBe(false);
    exec.close();
  });

  it("reports disconnected and failed connectionState to Core without locally closing the PC", async () => {
    const sdk = fakeRTC();
    const events: TransportEvent["event"][] = [];

    const exec = new DirectExecutor({
      emit: (ev) => events.push(unwrapTransport(ev)),
      factory: sdk.factory,
    });

    exec.pcCreate(create(DirectPcCreateEffectSchema, {
      pcId: 21n,
      machineId: "mac",
      roundId: 1n,
      use: 1,
      generation: 1n,
      stunServers: [],
    }));
    const pc = sdk.pcs[0]!;
    const dc = pc.channels[0]!;
    dc.readyState = "open";
    dc.onopen?.();
    pc.state("connected");
    exec.pcConfirm(create(DirectPcConfirmEffectSchema, { pcId: 21n, machineId: "mac", use: 1 }));

    // Transient disconnected must only emit DirectPcState(CONN, "disconnected").
    pc.state("disconnected");
    expect(events.some((e) => e.case === "directPcState" && e.value.kind === DirectStateKind.CONN && e.value.value === "disconnected")).toBe(true);
    expect(events.some((e) => e.case === "directPcClosed")).toBe(false);
    expect(pc.connectionState).toBe("disconnected");

    // Failed must only emit DirectPcState(CONN, "failed"); Core owns stats sampling and close timing.
    pc.state("failed");
    expect(events.some((e) => e.case === "directPcState" && e.value.kind === DirectStateKind.CONN && e.value.value === "failed")).toBe(true);
    expect(events.some((e) => e.case === "directPcClosed")).toBe(false);
    expect(pc.connectionState).toBe("failed");

    // Core-driven dcReadStats then pcClose closes the PC cleanly.
    let resolveStats!: (val: { forEach: (cb: (v: Record<string, unknown>) => void) => void }) => void;
    pc.getStats.mockImplementationOnce(() => new Promise((res) => { resolveStats = res; }));
    const statsTask = exec.dcReadStats(create(DirectDcReadStatsEffectSchema, { pcId: 21n }));
    const rows = [
      { id: "lc", type: "local-candidate", candidateType: "host", address: "10.0.0.2" },
      { id: "rc", type: "remote-candidate", candidateType: "srflx", address: "203.0.113.9" },
      { id: "cp", type: "candidate-pair", localCandidateId: "lc", remoteCandidateId: "rc", nominated: true, state: "failed" },
    ];
    resolveStats({ forEach: (cb) => rows.forEach(cb) });
    await statsTask;
    expect(events.some((e) => e.case === "directDcStats" && e.value.pcId === 21n && !e.value.failed)).toBe(true);

    exec.pcClose(create(DirectPcCloseEffectSchema, { pcId: 21n, reason: "pc_failed" }));
    expect(pc.connectionState).toBe("closed");
    exec.close();
  });

  it("reports failed stats for missing PCs, drops late stats after Core pcClose, and closes immediately on connectionState=closed", async () => {
    const sdk = fakeRTC();
    const events: TransportEvent["event"][] = [];
    const exec = new DirectExecutor({
      emit: (ev) => events.push(unwrapTransport(ev)),
      factory: sdk.factory,
    });

    // Missing PC reports failed=true immediately so Core can end its failure-close wait.
    await exec.dcReadStats(create(DirectDcReadStatsEffectSchema, { pcId: 99n }));
    expect(events.some((e) => e.case === "directDcStats" && e.value.pcId === 99n && e.value.failed)).toBe(true);

    // Late stats resolving after Core pcClose must be dropped.
    events.length = 0;
    exec.pcCreate(create(DirectPcCreateEffectSchema, {
      pcId: 23n,
      machineId: "mac",
      roundId: 2n,
      use: 1,
      generation: 1n,
      stunServers: [],
    }));
    const pc2 = sdk.pcs[0]!;
    let resolveHungStats!: (val: { forEach: (cb: (v: Record<string, unknown>) => void) => void }) => void;
    pc2.getStats.mockImplementationOnce(() => new Promise((res) => { resolveHungStats = res; }));

    const pendingStats = exec.dcReadStats(create(DirectDcReadStatsEffectSchema, { pcId: 23n }));
    exec.pcClose(create(DirectPcCloseEffectSchema, { pcId: 23n, reason: "pc_failed" }));
    expect(pc2.connectionState).toBe("closed");

    resolveHungStats({ forEach: () => {} });
    await pendingStats;
    expect(events.some((e) => e.case === "directDcStats" && e.value.pcId === 23n)).toBe(false);

    // connectionState=closed still closes immediately and reports directPcClosed.
    events.length = 0;
    exec.pcCreate(create(DirectPcCreateEffectSchema, {
      pcId: 24n,
      machineId: "mac",
      roundId: 3n,
      use: 1,
      generation: 1n,
      stunServers: [],
    }));
    const pc3 = sdk.pcs[1]!;
    pc3.state("closed");
    expect(events.some((e) => e.case === "directPcClosed" && e.value.pcId === 24n)).toBe(true);
    exec.close();
  });

  it("maps W3C empty-string candidate to a single endOfCandidates event (audit #4)", () => {
    const sdk = fakeRTC();
    const events: TransportEvent["event"][] = [];
    const exec = new DirectExecutor({
      emit: (ev) => events.push(unwrapTransport(ev)),
      factory: sdk.factory,
    });

    exec.pcCreate(create(DirectPcCreateEffectSchema, {
      pcId: 23n,
      machineId: "mac",
      roundId: 1n,
      use: 1,
      generation: 1n,
      stunServers: [],
    }));
    const pc = sdk.pcs[0]!;
    pc.onicecandidate?.({
      candidate: {
        type: "",
        candidate: "",
        toJSON: () => ({ candidate: "", sdpMid: "0", sdpMLineIndex: 0 }),
      },
    });
    // A subsequent null end-of-candidates event must be deduplicated.
    pc.onicecandidate?.({ candidate: null });

    const candEvents = events.filter((e) => e.case === "directPcLocalCandidate");
    expect(candEvents).toHaveLength(1);
    expect(candEvents[0]!.case === "directPcLocalCandidate" && candEvents[0]!.value.endOfCandidates).toBe(true);
    expect(candEvents[0]!.case === "directPcLocalCandidate" && candEvents[0]!.value.candidate).toBe("");
    exec.close();
  });

  it("allows same-batch pcClose followed by pcCreate on generation restart while an old write is in flight (audit #7)", async () => {
    const sdk = fakeRTC();
    const events: TransportEvent["event"][] = [];
    const exec = new DirectExecutor({
      emit: (ev) => events.push(unwrapTransport(ev)),
      factory: sdk.factory,
    });

    exec.pcCreate(create(DirectPcCreateEffectSchema, {
      pcId: 31n,
      machineId: "mac",
      roundId: 7n,
      use: 1,
      generation: 1n,
      stunServers: [],
    }));
    const pc1 = sdk.pcs[0]!;
    const dc1 = pc1.channels[0]!;
    dc1.readyState = "open";
    dc1.bufferedAmount = 128 << 10; // hold write() in backpressure wait
    dc1.onopen?.();
    pc1.state("connected");
    exec.pcConfirm(create(DirectPcConfirmEffectSchema, { pcId: 31n, machineId: "mac", use: 1 }));

    let resolveFreed!: () => void;
    const freed = new Promise<void>((resolve) => { resolveFreed = resolve; });
    const origFree = exec.budget.free.bind(exec.budget);
    vi.spyOn(exec.budget, "free").mockImplementation((peer, direction, bytes, frames) => {
      origFree(peer, direction, bytes, frames);
      if (peer === "mac" && direction === 0 && bytes === 1024 && frames === 1) {
        resolveFreed();
      }
    });

    exec.dcSendMessage(create(DirectDcSendMessageEffectSchema, {
      pcId: 31n,
      sendId: 0n,
      payload: new Uint8Array(1024).fill(3),
    }));

    // Same EffectBatch synchronous ClosePC + CreatePC for gen+1 of the same round/use.
    exec.pcClose(create(DirectPcCloseEffectSchema, { pcId: 31n }));
    exec.pcCreate(create(DirectPcCreateEffectSchema, {
      pcId: 32n,
      machineId: "mac",
      roundId: 7n,
      use: 1,
      generation: 2n,
      stunServers: [],
    }));

    const created2 = events.find((e) => e.case === "directPcCreated" && e.value.pcId === 32n);
    expect(created2?.case === "directPcCreated" && created2.value.ok).toBe(true);

    // Wait deterministically for the aborted writer's budget release and ensure it does not release pc32's use slot.
    await freed;
    expect(exec.budget.acquire("mac", "7", 1)).toBe(false);
    exec.close();
    expect(exec.budget.acquire("mac", "8", 1)).toBe(true);
  });

  it("releases write budget promptly on pcClose even while sha256 digest is still pending", async () => {
    const sdk = fakeRTC();
    const exec = new DirectExecutor({
      emit: () => {},
      factory: sdk.factory,
    });
    exec.pcCreate(create(DirectPcCreateEffectSchema, {
      pcId: 33n,
      machineId: "mac",
      roundId: 7n,
      use: 1,
      generation: 1n,
      stunServers: [],
    }));
    const pc1 = sdk.pcs[0]!;
    const dc1 = pc1.channels[0]!;
    dc1.readyState = "open";
    dc1.onopen?.();
    pc1.state("connected");
    exec.pcConfirm(create(DirectPcConfirmEffectSchema, { pcId: 33n, machineId: "mac", use: 1 }));

    let digestStarted!: () => void;
    const started = new Promise<void>((resolve) => { digestStarted = resolve; });
    let releaseDigest!: (buf: ArrayBuffer) => void;
    const pendingDigest = new Promise<ArrayBuffer>((resolve) => { releaseDigest = resolve; });
    vi.spyOn(crypto.subtle, "digest").mockImplementation(() => {
      digestStarted();
      return pendingDigest;
    });

    const freeSpy = vi.spyOn(exec.budget, "free");

    exec.dcSendMessage(create(DirectDcSendMessageEffectSchema, {
      pcId: 33n,
      sendId: 0n,
      payload: new Uint8Array(1024).fill(3),
    }));
    await started;
    exec.pcClose(create(DirectPcCloseEffectSchema, { pcId: 33n }));

    // Budget must be released promptly on close without waiting for pending crypto.subtle.digest.
    for (let i = 0; i < 8; i++) await Promise.resolve();
    expect(freeSpy).toHaveBeenCalledWith("mac", 0, 1024, 1);
    exec.close();
    expect(exec.budget.acquire("mac", "8", 1)).toBe(true);
    releaseDigest(new ArrayBuffer(32));
  });

  it("flushes handedOff=false before directPcClosed and does not leak unhandledRejection when PC closes while write() waits on backpressure", async () => {
    const sdk = fakeRTC();
    const events: TransportEvent["event"][] = [];
    const exec = new DirectExecutor({
      emit: (ev) => events.push(unwrapTransport(ev)),
      factory: sdk.factory,
    });

    exec.pcCreate(create(DirectPcCreateEffectSchema, {
      pcId: 41n,
      machineId: "mac",
      roundId: 1n,
      use: 1,
      generation: 1n,
      stunServers: [],
    }));
    const pc = sdk.pcs[0]!;
    const dc = pc.channels[0]!;
    dc.readyState = "open";
    dc.bufferedAmount = 128 << 10; // suspend write() in backpressure wait
    dc.onopen?.();
    pc.state("connected");
    exec.pcConfirm(create(DirectPcConfirmEffectSchema, { pcId: 41n, machineId: "mac", use: 1 }));

    const unhandled: unknown[] = [];
    const onUnhandled = (reason: unknown) => { unhandled.push(reason); };
    process.on("unhandledRejection", onUnhandled);
    const realDigest = crypto.subtle.digest.bind(crypto.subtle);
    let resolveWriteDigest!: (p: Promise<ArrayBuffer>) => void;
    const writeDigestStarted = new Promise<Promise<ArrayBuffer>>((r) => { resolveWriteDigest = r; });
    const digestSpy = vi.spyOn(crypto.subtle, "digest").mockImplementation((algo, data) => {
      const p = realDigest(algo, data);
      resolveWriteDigest(p);
      return p;
    });
    try {
      exec.dcSendMessage(create(DirectDcSendMessageEffectSchema, { pcId: 41n, sendId: 77n, payload: Uint8Array.from([1, 2, 3]) }));
      await (await writeDigestStarted);
      for (let i = 0; i < 4; i++) await Promise.resolve();
      pc.state("closed");
      const sendIdx = events.findIndex((e) => e.case === "directDcSendResult" && e.value.sendId === 77n);
      const closeIdx = events.findIndex((e) => e.case === "directPcClosed" && e.value.pcId === 41n);
      expect(sendIdx).toBeGreaterThanOrEqual(0);
      expect(closeIdx).toBeGreaterThan(sendIdx);
      const sendEv = events[sendIdx]!;
      expect(sendEv.case === "directDcSendResult" && !sendEv.value.ok && !sendEv.value.handedOff).toBe(true);
      await new Promise<void>((r) => setImmediate(r));
      expect(unhandled).toHaveLength(0);
    } finally {
      digestSpy.mockRestore();
      process.off("unhandledRejection", onUnhandled);
      exec.close();
    }
  });

  it("flushes handedOff=true before directPcClosed when dc.send throws after handoff", async () => {
    const sdk = fakeRTC();
    const events: TransportEvent["event"][] = [];
    const pcClosed = deferred<void>();
    const exec = new DirectExecutor({
      emit: (ev) => {
        const inner = unwrapTransport(ev);
        events.push(inner);
        if (inner.case === "directPcClosed" && inner.value.pcId === 42n) pcClosed.resolve();
      },
      factory: sdk.factory,
    });
    exec.pcCreate(create(DirectPcCreateEffectSchema, {
      pcId: 42n,
      machineId: "mac",
      roundId: 1n,
      use: 1,
      generation: 1n,
      stunServers: [],
    }));
    const pc = sdk.pcs[0]!;
    const dc = pc.channels[0]!;
    dc.readyState = "open";
    dc.onopen?.();
    pc.state("connected");
    exec.pcConfirm(create(DirectPcConfirmEffectSchema, { pcId: 42n, machineId: "mac", use: 1 }));
    dc.send.mockImplementationOnce(() => { throw new Error("sctp send failed"); });

    exec.dcSendMessage(create(DirectDcSendMessageEffectSchema, { pcId: 42n, sendId: 88n, payload: Uint8Array.from([9, 8]) }));
    await pcClosed.promise;
    const sendIdx = events.findIndex((e) => e.case === "directDcSendResult" && e.value.sendId === 88n);
    const closeIdx = events.findIndex((e) => e.case === "directPcClosed" && e.value.pcId === 42n);
    expect(sendIdx).toBeGreaterThanOrEqual(0);
    expect(closeIdx).toBeGreaterThan(sendIdx);
    const sendEv = events[sendIdx]!;
    expect(sendEv.case === "directDcSendResult" && !sendEv.value.ok && sendEv.value.handedOff).toBe(true);
    exec.close();
  });

  it("does not emit late directPcState or directDcState after pcClose (audit #13)", () => {
    const sdk = fakeRTC();
    const events: TransportEvent["event"][] = [];
    const exec = new DirectExecutor({
      emit: (ev) => events.push(unwrapTransport(ev)),
      factory: sdk.factory,
    });

    exec.pcCreate(create(DirectPcCreateEffectSchema, {
      pcId: 51n,
      machineId: "mac",
      roundId: 1n,
      use: 1,
      generation: 1n,
      stunServers: [],
    }));
    const pc = sdk.pcs[0]!;
    const dc = pc.channels[0]!;
    dc.readyState = "open";
    dc.onopen?.();
    events.length = 0;

    exec.pcClose(create(DirectPcCloseEffectSchema, { pcId: 51n }));
    expect(events).toEqual([]);
    exec.close();
  });

  it("dcCancelSend aborts write blocked on bufferedAmount > 64 KiB before handoff and sends zero bytes", async () => {
    const sdk = fakeRTC();
    const events: TransportEvent["event"][] = [];
    const followUpSent = deferred<void>();
    const exec = new DirectExecutor({
      emit: (ev) => {
        const inner = unwrapTransport(ev);
        events.push(inner);
        if (inner.case === "directDcSendResult" && inner.value.sendId === 78n) followUpSent.resolve();
      },
      factory: sdk.factory,
    });
    exec.pcCreate(create(DirectPcCreateEffectSchema, {
      pcId: 61n,
      machineId: "mac",
      roundId: 1n,
      use: 1,
      generation: 1n,
      stunServers: [],
    }));
    const pc = sdk.pcs[0]!;
    const dc = pc.channels[0]!;
    dc.readyState = "open";
    let bufferedAmount = (64 << 10) + 1024;
    const backpressureChecked = deferred<void>();
    Object.defineProperty(dc, "bufferedAmount", {
      configurable: true,
      get: () => {
        if (bufferedAmount > (64 << 10)) backpressureChecked.resolve();
        return bufferedAmount;
      },
      set: (v: number) => { bufferedAmount = v; },
    });
    dc.onopen?.();
    pc.state("connected");
    exec.pcConfirm(create(DirectPcConfirmEffectSchema, { pcId: 61n, machineId: "mac", use: 1 }));
    events.length = 0;

    exec.dcSendMessage(create(DirectDcSendMessageEffectSchema, {
      pcId: 61n,
      sendId: 77n,
      payload: Uint8Array.from([1, 2, 3, 4]),
    }));
    await backpressureChecked.promise;
    await Promise.resolve();
    expect(dc.send).not.toHaveBeenCalled();

    exec.dcCancelSend(create(DirectDcCancelSendEffectSchema, { pcId: 61n, sendId: 77n }));
    const res = events.find((e) => e.case === "directDcSendResult" && e.value.sendId === 77n);
    expect(res?.case === "directDcSendResult" && !res.value.ok && !res.value.handedOff).toBe(true);

    // Even after bufferedAmount drains to 0 and a later message flows through the
    // same writer queue, the aborted send must NEVER transmit bytes on DC.
    bufferedAmount = 0;
    dc.onbufferedamountlow?.();
    exec.dcSendMessage(create(DirectDcSendMessageEffectSchema, {
      pcId: 61n,
      sendId: 78n,
      payload: Uint8Array.from([5, 6]),
    }));
    await followUpSent.promise;
    expect(dc.send).toHaveBeenCalledTimes(1);
    const transmitted = fromBinary(FragmentSchema, new Uint8Array(dc.send.mock.calls[0]![0] as ArrayBuffer));
    expect(Array.from(transmitted.fragment)).toEqual([5, 6]);
    exec.close();
  });

  it("reports failed=true when pc.getStats() rejects or times out", async () => {
    const sdk = fakeRTC();
    const events: TransportEvent["event"][] = [];
    const exec = new DirectExecutor({
      emit: (ev) => events.push(unwrapTransport(ev)),
      factory: sdk.factory,
    });
    exec.pcCreate(create(DirectPcCreateEffectSchema, {
      pcId: 71n,
      machineId: "mac",
      roundId: 1n,
      use: 1,
      generation: 1n,
      stunServers: [],
    }));
    const pc = sdk.pcs[0]!;

    // 1. Rejection -> failed=true.
    pc.getStats.mockRejectedValueOnce(new Error("stats boom"));
    await exec.dcReadStats(create(DirectDcReadStatsEffectSchema, { pcId: 71n }));
    expect(events.some((e) => e.case === "directDcStats" && e.value.pcId === 71n && e.value.failed)).toBe(true);

    // 2. Hung getStats() -> times out and reports failed=true.
    events.length = 0;
    vi.useFakeTimers();
    try {
      pc.getStats.mockImplementationOnce(() => new Promise(() => {}));
      const pending = exec.dcReadStats(create(DirectDcReadStatsEffectSchema, { pcId: 71n }));
      await vi.advanceTimersByTimeAsync(5_000);
      await pending;
      expect(events.some((e) => e.case === "directDcStats" && e.value.pcId === 71n && e.value.failed)).toBe(true);
    } finally {
      vi.useRealTimers();
      exec.close();
    }
  });
});
