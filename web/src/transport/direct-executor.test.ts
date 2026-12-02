import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { afterEach, describe, expect, it, vi } from "vitest";
import { EnvelopeSchema, HeaderSchema, PayloadKind } from "../gen/remoteagent/v1/envelope_pb";
import { PeerFrameSchema, ServerFrameSchema } from "../gen/remoteagent/v1/relay_pb";
import { FragmentSchema, PeerFrameDeliverySchema } from "../gen/remoteagent/v1/transport_pb";
import type { Event as CoreEvent, TransportEvent } from "../gen/remoteagent/core/v1/app_pb";

const unwrapTransport = (ev: CoreEvent): TransportEvent["event"] => {
  if (ev.domain.case !== "transport") throw new Error("expected transport domain");
  return ev.domain.value.event;
};
import {
  DirectCandFamily,
  DirectCandType,
  DirectDcReadStatsEffectSchema,
  DirectPcAddCandidatesEffectSchema,
  DirectPcCloseEffectSchema,
  DirectPcConfirmEffectSchema,
  DirectPcCreateEffectSchema,
  DirectPcDescribeEffectSchema,
  DirectPcSetRemoteEffectSchema,
  DirectSignalSendEffectSchema,
  DirectStateKind,
} from "../gen/remoteagent/core/v1/transport_pb";
import { DirectExecutor, peerFrameBody } from "./direct-executor";
import { PathChanged, scopedClient } from "./recovery";
import { fakeRTC } from "../test/peer/fake-rtc";

describe("DirectExecutor", () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.useRealTimers();
  });

  it("extracts bounded ServerFrame peer bodies", () => {
    const delivery = create(PeerFrameDeliverySchema, {
      fromDevice: new Uint8Array(16).fill(1),
      toDevice: new Uint8Array(16).fill(2),
      sealed: Uint8Array.from([1, 2, 3, 4]),
    });
    const raw = toBinary(ServerFrameSchema, create(ServerFrameSchema, {
      kind: { case: "peerFrameDelivery", value: delivery },
    })) as Uint8Array<ArrayBuffer>;
    const body = peerFrameBody(raw, 11);
    expect(body).toBeDefined();
    expect(fromBinary(PeerFrameDeliverySchema, body!).sealed).toEqual(Uint8Array.from([1, 2, 3, 4]));
    expect(peerFrameBody(raw, 12)).toBeUndefined();
  });

  it("bridges signaling, PC lifecycle, stats without IPs, RPCs, and confirmed-only pushed events", async () => {
    const sdk = fakeRTC();
    const events: TransportEvent["event"][] = [];
    const pushed: Array<{ machineId: string; pcId: bigint; seq: bigint }> = [];
    const sentFrames: Uint8Array[] = [];

    const exec = new DirectExecutor({
      emit: (ev) => events.push(unwrapTransport(ev)),
      onPushedEvent: (machineId, pcId, _env, header) => pushed.push({ machineId, pcId, seq: header.seq }),
      factory: sdk.factory,
    });

    // Attach leg and verify signalSend wraps DirectedPeerFrame
    const leg = {
      ready: true,
      send: (raw: Uint8Array<ArrayBuffer>) => sentFrames.push(raw),
      close: () => {},
    };
    const toDevice = new Uint8Array(16).fill(2);
    exec.attachLeg(leg);
    expect(exec.signalSend(create(DirectSignalSendEffectSchema, {
      toDevice,
      frameClass: 1,
      frameId: Uint8Array.from([1, 2, 3]),
      sealed: Uint8Array.from([4, 5, 6]),
    }))).toBe(true);
    expect(sentFrames).toHaveLength(1);
    const parsedFrame = fromBinary(PeerFrameSchema, sentFrames[0]!);
    expect(parsedFrame.kind.case).toBe("directedPeerFrame");
    if (parsedFrame.kind.case === "directedPeerFrame") {
      expect(parsedFrame.kind.value.toDevice).toEqual(toDevice);
      expect(parsedFrame.kind.value.sealed).toEqual(Uint8Array.from([4, 5, 6]));
    }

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

    // Pushed event BEFORE confirm must wait; delivered AFTER pcConfirm
    const dc = pc.channels[0]!;
    dc.readyState = "open";
    dc.onopen?.();
    pc.state("connected");
    expect(events.some((e) => e.case === "directDcState" && e.value.open)).toBe(true);
    expect(events.some((e) => e.case === "directPcState" && e.value.kind === DirectStateKind.CONN)).toBe(true);

    const makeDcFragment = async (envBytes: Uint8Array<ArrayBuffer>) => {
      const digest = new Uint8Array(await crypto.subtle.digest("SHA-256", envBytes));
      return toBinary(FragmentSchema, create(FragmentSchema, {
        messageId: crypto.getRandomValues(new Uint8Array(16)),
        index: 0,
        count: 1,
        ciphertextLength: envBytes.byteLength,
        ciphertextSha256: digest,
        pathGeneration: 1n,
        fragment: envBytes,
      }));
    };

    const pushHeader = toBinary(HeaderSchema, create(HeaderSchema, {
      machineId: "mac",
      sender: "mac",
      kind: PayloadKind.EVENT,
      seq: 42n,
    }));
    const pushEnv = toBinary(EnvelopeSchema, create(EnvelopeSchema, { header: pushHeader })) as Uint8Array<ArrayBuffer>;
    const pushFrag = (await makeDcFragment(pushEnv)).buffer as ArrayBuffer;
    const realDigest = crypto.subtle.digest.bind(crypto.subtle);
    let resolveDigestStarted!: (p: Promise<ArrayBuffer>) => void;
    const digestStarted = new Promise<Promise<ArrayBuffer>>((r) => { resolveDigestStarted = r; });
    const digestSpy = vi.spyOn(crypto.subtle, "digest").mockImplementation((algo, data) => {
      const p = realDigest(algo, data);
      resolveDigestStarted(p);
      return p;
    });
    try {
      dc.onmessage?.({ data: pushFrag });
      await (await digestStarted);
      for (let i = 0; i < 4; i++) await Promise.resolve();
    } finally {
      digestSpy.mockRestore();
    }
    expect(pushed).toHaveLength(0);

    // Unconfirmed sendRpc must throw PathChanged
    await expect(exec.sendRpc(11n, "req-0", Uint8Array.from([1]), 1000n, () => {})).rejects.toThrow(PathChanged);

    exec.pcConfirm(create(DirectPcConfirmEffectSchema, { pcId: 11n, machineId: "mac", use: 1 }));
    await vi.waitFor(() => expect(pushed).toEqual([{ machineId: "mac", pcId: 11n, seq: 42n }]));

    // Confirmed RPC request + matching response
    let handedOff = false;
    const rpcPromise = exec.sendRpc(11n, "req-1", Uint8Array.from([9, 8, 7]), 2000n, () => { handedOff = true; });
    await vi.waitFor(() => expect(dc.send).toHaveBeenCalledTimes(1));
    expect(handedOff).toBe(true);

    const respHeader = toBinary(HeaderSchema, create(HeaderSchema, {
      machineId: "mac",
      sender: "mac",
      kind: PayloadKind.COMMAND_RESULT,
      requestId: "req-1",
    }));
    const respEnv = toBinary(EnvelopeSchema, create(EnvelopeSchema, { header: respHeader, ciphertext: Uint8Array.from([3, 2, 1]) })) as Uint8Array<ArrayBuffer>;
    dc.onmessage?.({ data: (await makeDcFragment(respEnv)).buffer as ArrayBuffer });
    const resolved = await rpcPromise;
    expect(resolved.ciphertext).toEqual(Uint8Array.from([3, 2, 1]));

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

    // Core-initiated pcClose rejects pending RPC without emitting directPcClosed back
    const pendingBeforeClose = exec.sendRpc(11n, "req-2", Uint8Array.from([5]), 5000n, () => {});
    await vi.waitFor(() => expect(dc.send).toHaveBeenCalledTimes(2));
    exec.pcClose(create(DirectPcCloseEffectSchema, { pcId: 11n }));
    await expect(pendingBeforeClose).rejects.toThrow(PathChanged);
    expect(events.some((e) => e.case === "directPcClosed")).toBe(false);
    exec.close();
  });

  it("preserves getStats before closing a failed confirmed PC and does not close on disconnected (audit #2)", async () => {
    const sdk = fakeRTC();
    const events: TransportEvent["event"][] = [];
    let resolveStats!: (val: { forEach: (cb: (v: Record<string, unknown>) => void) => void }) => void;

    const exec = new DirectExecutor({
      emit: (ev) => {
        const inner = unwrapTransport(ev);
        events.push(inner);
        if (inner.case === "directPcState" && inner.value.kind === DirectStateKind.CONN && inner.value.value === "failed") {
          void exec.dcReadStats(create(DirectDcReadStatsEffectSchema, { pcId: inner.value.pcId }));
        }
      },
      onPushedEvent: () => {},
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

    // Transient disconnected must not emit directPcClosed or close the PC.
    pc.state("disconnected");
    expect(events.some((e) => e.case === "directPcClosed")).toBe(false);
    expect(pc.connectionState).toBe("disconnected");

    // Failed on confirmed PC must wait for in-flight dcReadStats before closing and emitting directPcClosed.
    let closedBeforeStats = false;
    const origClose = pc.close.bind(pc);
    pc.close = () => {
      if (!events.some((e) => e.case === "directDcStats")) closedBeforeStats = true;
      origClose();
    };
    pc.getStats.mockImplementationOnce(() => new Promise((res) => { resolveStats = res; }));

    pc.state("failed");
    expect(closedBeforeStats).toBe(false);
    expect(events.some((e) => e.case === "directPcClosed")).toBe(false);

    const rows = [
      { id: "lc", type: "local-candidate", candidateType: "host", address: "10.0.0.2" },
      { id: "rc", type: "remote-candidate", candidateType: "srflx", address: "203.0.113.9" },
      { id: "cp", type: "candidate-pair", localCandidateId: "lc", remoteCandidateId: "rc", nominated: true, state: "failed" },
    ];
    resolveStats({ forEach: (cb) => rows.forEach(cb) });

    await vi.waitFor(() => expect(events.some((e) => e.case === "directPcClosed")).toBe(true));
    const statsIdx = events.findIndex((e) => e.case === "directDcStats");
    const closedIdx = events.findIndex((e) => e.case === "directPcClosed");
    expect(statsIdx).toBeGreaterThan(-1);
    expect(statsIdx).toBeLessThan(closedIdx);
    expect(closedBeforeStats).toBe(false);
    exec.close();
  });

  it("closes failed PC after bounded getStats even without Core dcReadStats and abandons hung stats at 300ms timeout (audit #2)", async () => {
    vi.useFakeTimers();
    const sdk = fakeRTC();
    const events: TransportEvent["event"][] = [];
    const exec = new DirectExecutor({
      emit: (ev) => events.push(unwrapTransport(ev)),
      onPushedEvent: () => {},
      factory: sdk.factory,
    });

    // Case 1: unconfirmed PC fails without Core calling dcReadStats -> still reads stats once, emits directDcStats before directPcClosed, and closes PC.
    exec.pcCreate(create(DirectPcCreateEffectSchema, {
      pcId: 22n,
      machineId: "mac",
      roundId: 1n,
      use: 1,
      generation: 1n,
      stunServers: [],
    }));
    const pc1 = sdk.pcs[0]!;
    pc1.report = [
      { id: "lc", type: "local-candidate", candidateType: "host", address: "10.0.0.2" },
      { id: "rc", type: "remote-candidate", candidateType: "srflx", address: "203.0.113.9" },
      { id: "cp", type: "candidate-pair", localCandidateId: "lc", remoteCandidateId: "rc", nominated: true, state: "failed" },
    ];
    pc1.state("failed");
    await vi.advanceTimersByTimeAsync(10);
    const stats1Idx = events.findIndex((e) => e.case === "directDcStats" && e.value.pcId === 22n);
    const closed1Idx = events.findIndex((e) => e.case === "directPcClosed" && e.value.pcId === 22n);
    expect(stats1Idx).toBeGreaterThan(-1);
    expect(closed1Idx).toBeGreaterThan(stats1Idx);
    expect(pc1.connectionState).toBe("closed");

    // Case 2: confirmed PC fails with hung getStats -> times out at 300ms, closes PC, emits directPcClosed, and drops late stats.
    events.length = 0;
    exec.pcCreate(create(DirectPcCreateEffectSchema, {
      pcId: 23n,
      machineId: "mac",
      roundId: 2n,
      use: 1,
      generation: 1n,
      stunServers: [],
    }));
    const pc2 = sdk.pcs[1]!;
    const dc2 = pc2.channels[0]!;
    dc2.readyState = "open";
    dc2.onopen?.();
    pc2.state("connected");
    exec.pcConfirm(create(DirectPcConfirmEffectSchema, { pcId: 23n, machineId: "mac", use: 1 }));

    let resolveHungStats!: (val: { forEach: (cb: (v: Record<string, unknown>) => void) => void }) => void;
    pc2.getStats.mockImplementationOnce(() => new Promise((res) => { resolveHungStats = res; }));

    pc2.state("failed");
    await vi.advanceTimersByTimeAsync(299);
    expect(events.some((e) => e.case === "directPcClosed")).toBe(false);
    expect(pc2.connectionState).toBe("failed");

    await vi.advanceTimersByTimeAsync(1);
    expect(events.some((e) => e.case === "directPcClosed" && e.value.pcId === 23n)).toBe(true);
    expect(pc2.connectionState).toBe("closed");

    // Late resolution of hung getStats must be abandoned (no directDcStats after directPcClosed).
    resolveHungStats({ forEach: () => {} });
    await vi.advanceTimersByTimeAsync(10);
    expect(events.some((e) => e.case === "directDcStats" && e.value.pcId === 23n)).toBe(false);

    // Case 3: connectionState=closed still closes immediately.
    events.length = 0;
    exec.pcCreate(create(DirectPcCreateEffectSchema, {
      pcId: 24n,
      machineId: "mac",
      roundId: 3n,
      use: 1,
      generation: 1n,
      stunServers: [],
    }));
    const pc3 = sdk.pcs[2]!;
    pc3.state("closed");
    expect(events.some((e) => e.case === "directPcClosed" && e.value.pcId === 24n)).toBe(true);
    exec.close();
  });

  it("maps W3C empty-string candidate to a single endOfCandidates event (audit #4)", () => {
    const sdk = fakeRTC();
    const events: TransportEvent["event"][] = [];
    const exec = new DirectExecutor({
      emit: (ev) => events.push(unwrapTransport(ev)),
      onPushedEvent: () => {},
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
      onPushedEvent: () => {},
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

    expect(exec.sendTerminalFrame(31n, new Uint8Array(1024).fill(3))).toBe(true);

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
    expect(exec.budget.ownerAvailable("mac", "8")).toBe(true);
  });

  it("releases write budget promptly on pcClose even while sha256 digest is still pending", async () => {
    const sdk = fakeRTC();
    const exec = new DirectExecutor({
      emit: () => {},
      onPushedEvent: () => {},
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

    expect(exec.sendTerminalFrame(33n, new Uint8Array(1024).fill(3))).toBe(true);
    await started;
    exec.pcClose(create(DirectPcCloseEffectSchema, { pcId: 33n }));

    // Budget must be released promptly on close without waiting for pending crypto.subtle.digest.
    for (let i = 0; i < 8; i++) await Promise.resolve();
    expect(freeSpy).toHaveBeenCalledWith("mac", 0, 1024, 1);
    exec.close();
    expect(exec.budget.ownerAvailable("mac", "8")).toBe(true);
    releaseDigest(new ArrayBuffer(32));
  });

  it("does not leak unhandledRejection when PC closes while sendRpc is waiting in write() (audit #8)", async () => {
    const sdk = fakeRTC();
    const exec = new DirectExecutor({
      emit: () => {},
      onPushedEvent: () => {},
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
      const rpcPromise = exec.sendRpc(41n, "req-unhandled", Uint8Array.from([1, 2, 3]), 5000n, () => {});
      await (await writeDigestStarted);
      for (let i = 0; i < 4; i++) await Promise.resolve();
      exec.pcClose(create(DirectPcCloseEffectSchema, { pcId: 41n }));
      await expect(rpcPromise).rejects.toThrow(PathChanged);
      await new Promise<void>((r) => setImmediate(r));
      expect(unhandled).toHaveLength(0);
    } finally {
      digestSpy.mockRestore();
      process.off("unhandledRejection", onUnhandled);
      exec.close();
    }
  });

  it("works without AbortSignal.any on Safari < 17.4 in both sendRpc and scopedClient (audit #12)", async () => {
    const origAny = (AbortSignal as unknown as { any?: typeof AbortSignal.any }).any;
    Object.defineProperty(AbortSignal, "any", { value: undefined, configurable: true, writable: true });
    try {
      const sdk = fakeRTC();
      const exec = new DirectExecutor({
        emit: () => {},
        onPushedEvent: () => {},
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

      const caller = new AbortController();
      const rpcPromise = exec.sendRpc(42n, "req-no-any", Uint8Array.from([9, 8]), 2000n, () => {}, caller.signal);
      await vi.waitFor(() => expect(dc.send).toHaveBeenCalledTimes(1));

      const respHeader = toBinary(HeaderSchema, create(HeaderSchema, {
        machineId: "mac",
        sender: "mac",
        kind: PayloadKind.COMMAND_RESULT,
        requestId: "req-no-any",
      }));
      const respEnv = toBinary(EnvelopeSchema, create(EnvelopeSchema, { header: respHeader, ciphertext: Uint8Array.from([4, 5]) })) as Uint8Array<ArrayBuffer>;
      const digest = new Uint8Array(await crypto.subtle.digest("SHA-256", respEnv));
      const frag = toBinary(FragmentSchema, create(FragmentSchema, {
        messageId: crypto.getRandomValues(new Uint8Array(16)),
        index: 0,
        count: 1,
        ciphertextLength: respEnv.byteLength,
        ciphertextSha256: digest,
        pathGeneration: 1n,
        fragment: respEnv,
      }));
      dc.onmessage?.({ data: frag.buffer as ArrayBuffer });
      const resolved = await rpcPromise;
      expect(resolved.ciphertext).toEqual(Uint8Array.from([4, 5]));

      // Also verify caller abort propagates without AbortSignal.any.
      const caller2 = new AbortController();
      const rpc2 = exec.sendRpc(42n, "req-abort", Uint8Array.from([1]), 2000n, () => {}, caller2.signal);
      caller2.abort(new Error("user canceled"));
      await expect(rpc2).rejects.toThrow(PathChanged);

      // Verify scopedClient fallback combines two signals without AbortSignal.any.
      const roundAc = new AbortController();
      const callAc = new AbortController();
      let seenSignal: AbortSignal | undefined;
      const client = scopedClient({
        async ping(_req: unknown, opts?: { signal?: AbortSignal }) {
          seenSignal = opts?.signal;
          return "ok";
        },
      }, roundAc.signal);
      await expect(client.ping({}, { signal: callAc.signal })).resolves.toBe("ok");
      expect(seenSignal?.aborted).toBe(false);

      const roundAc2 = new AbortController();
      const callAc2 = new AbortController();
      const client2 = scopedClient({
        async ping(_req: unknown, opts?: { signal?: AbortSignal }) {
          seenSignal = opts?.signal;
          callAc2.abort(new Error("call canceled"));
          return seenSignal?.aborted;
        },
      }, roundAc2.signal);
      await expect(client2.ping({}, { signal: callAc2.signal })).resolves.toBe(true);

      exec.close();
    } finally {
      Object.defineProperty(AbortSignal, "any", { value: origAny, configurable: true, writable: true });
    }
  });

  it("does not emit late directPcState or directDcState after pcClose (audit #13)", () => {
    const sdk = fakeRTC();
    const events: TransportEvent["event"][] = [];
    const exec = new DirectExecutor({
      emit: (ev) => events.push(unwrapTransport(ev)),
      onPushedEvent: () => {},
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
});
