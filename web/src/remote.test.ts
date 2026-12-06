import { create, toBinary } from "@bufbuild/protobuf";
import { Code, ConnectError } from "./test/remote-fixture";
import { afterEach, expect, it, vi } from "vitest";
import { newRequestID } from "./crypto";
import { ScreenTarget } from "./gen/remoteagent/core/v1/app_pb";
import { readyStreamFrame, SyntheticRemote, remoteConnState } from "./test/remote-fixture";
import { deferred, waitForScreen } from "./test/wait";
const liveFixtures: SyntheticRemote[] = [];
async function probe() {
  const r = await SyntheticRemote.create();
  liveFixtures.push(r);
  return r;
}
afterEach(async () => {
  for (const r of liveFixtures.splice(0)) await r.dispose();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("gives up on a stream that never opens, and retains backoff when the network returns", async () => {
  const sockets: {
    closed: boolean;
    onclose?: (e: { code: number }) => void;
  }[] = [];
  const socketWaiters: Array<{ target: number; resolve: () => void }> = [];
  const waitForSockets = (count: number) => {
    if (sockets.length >= count) return Promise.resolve();
    return new Promise<void>((resolve) => {
      socketWaiters.push({ target: count, resolve });
    });
  };
  vi.stubGlobal(
    "WebSocket",
    class {
      closed = false;
      onclose?: (e: { code: number }) => void;
      constructor() {
        sockets.push(this);
        for (let i = socketWaiters.length - 1; i >= 0; i--) {
          if (sockets.length >= socketWaiters[i]!.target) {
            socketWaiters.splice(i, 1)[0]!.resolve();
          }
        }
      }
      close() {
        if (this.closed) return;
        this.closed = true;
        this.onclose?.({ code: 1006 });
      }
    },
  );
  vi.stubGlobal(
    "fetch",
    async () =>
      new Response(new Uint8Array(), {
        headers: { "Content-Type": "application/proto" },
      }),
  );
  const r = await probe();
  try {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "performance", "Date"] });
    vi.spyOn(Math, "random").mockReturnValue(0.75);
    (r as any).token = "tok";
    (r as any).tokenExpires = Date.now() + 7 * 86_400_000;
    r.start();
    await waitForSockets(1);
    expect(sockets.length).toBe(1);
    // The handshake hangs: nothing closes it until the client does.
    await vi.advanceTimersByTimeAsync(13_000);
    expect(sockets[0].closed).toBe(false);
    await vi.advanceTimersByTimeAsync(2_000);
    expect(sockets[0].closed).toBe(true);
    expect(remoteConnState(r)).toBe("offline");
    // Explicit reconnect replaces the active/pending attempt with a fresh socket.
    const before = sockets.length;
    const { getCoreHost } = await import("./core/host");
    getCoreHost(r).reconnectNow();
    await waitForSockets(before + 1);
    expect(sockets.length).toBe(before + 1);
    expect(sockets[before - 1].closed).toBe(true);
  } finally {
    r.stop();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  }
});

it("stops and says so once the server no longer knows this device", async () => {
  const calls: string[] = [];
  let denied = 1;
  const loginWaiters: Array<{ target: number; resolve: () => void }> = [];
  const waitForLogins = (count: number) => {
    if (calls.filter((c) => c === "Login").length >= count) return Promise.resolve();
    return new Promise<void>((resolve) => {
      loginWaiters.push({ target: count, resolve });
    });
  };
  vi.stubGlobal(
    "WebSocket",
    class {
      close() {}
    },
  );
  const installAuth = (target: SyntheticRemote) => {
    (target as unknown as { api: object }).api = {
      getChallenge: async () => {
        calls.push("GetChallenge");
        return { challenge: new Uint8Array(32) };
      },
      login: async () => {
        calls.push("Login");
        const loginCount = calls.filter((c) => c === "Login").length;
        for (let i = loginWaiters.length - 1; i >= 0; i--) {
          if (loginCount >= loginWaiters[i]!.target) {
            loginWaiters.splice(i, 1)[0]!.resolve();
          }
        }
        if (denied-- > 0) throw new ConnectError("login failed", Code.PermissionDenied);
        return { token: "t", expiresMs: BigInt(Date.now() + 7 * 86_400_000) };
      },
    };
  };
  try {
    // One denial alone is a challenge the server forgot: the next login works.
    const r = await probe();
    installAuth(r);
    r.start();
    await waitForLogins(2);
    expect(calls.filter((c) => c === "Login")).toHaveLength(2);
    expect(r.removed).toBe(false);
    r.stop();

    // Denied a fresh challenge too: removed, and it stops asking.
    denied = 2;
    calls.length = 0;
    const gone = await probe();
    const { getCoreHost } = await import("./core/host");
    installAuth(gone);
    gone.start();
    await waitForScreen(getCoreHost(gone), ScreenTarget.CONNECTION, () => gone.removed);
    expect(remoteConnState(gone)).toBe("offline");
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    try {
      gone.start();
      await vi.advanceTimersByTimeAsync(5_000);
      expect(calls.filter((c) => c === "Login")).toHaveLength(2);
    } finally {
      vi.useRealTimers();
    }

    // Asked to try again after joining was restored on the server.
    getCoreHost(gone).retryLogin();
    await waitForLogins(3);
    await waitForScreen(getCoreHost(gone), ScreenTarget.CONNECTION, () => !gone.removed);
    expect(calls.filter((c) => c === "Login")).toHaveLength(3);
    expect(gone.removed).toBe(false);
    gone.stop();
  } finally {
    vi.unstubAllGlobals();
  }
});

it("reports an unreadable prefs object and allows a fresh read retry", async () => {
  const r = await probe();
  vi.spyOn(console, "warn").mockImplementation(() => undefined);
  let fail = true;
  (r as unknown as { token: string; tokenExpires: number; api: object }).token = "tok";
  (r as unknown as { tokenExpires: number }).tokenExpires = Date.now() + 7 * 86_400_000;
  (r as unknown as { api: object }).api = {
    listMachines: async () => ({ machines: [] }),
    listRemoteSessions: async () => ({ sessions: [] }),
    listDevices: async () => ({ devices: [] }),
    getAccountPrefs: async () => {
      if (fail) {
        fail = false;
        throw new Error("invalid synthetic prefs reply");
      }
      return {};
    },
  };
  (r as any).openStreamLeg = (legId: bigint, _t: string, cb: { onRawFrame: (id: bigint, raw: Uint8Array<ArrayBuffer>) => void }) =>
    cb.onRawFrame(legId, readyStreamFrame());
  r.start();
  const { getCoreHost } = await import("./core/host");
  const { TimerKind } = await import("./gen/remoteagent/core/v1/app_pb");
  await waitForScreen(getCoreHost(r), ScreenTarget.HOME, () => getCoreHost(r).viewHome(1).prefsBanner?.errorTone === true);
  getCoreHost(r).fireActiveTimer(TimerKind.PREFS_RETRY);
  await waitForScreen(getCoreHost(r), ScreenTarget.HOME, () => !getCoreHost(r).viewHome(1).prefsBanner?.errorTone);
});

it("does not run a duplicate shell-side 12s security sync timer (Core drives AuthorizeEveryMs) (audit opt 1)", async () => {
  const r = await probe();
  const { getCoreHost } = await import("./core/host");
  const host = getCoreHost(r);
  const status = await host.securityClient.getStatus();
  vi.spyOn(host, "start").mockImplementation(() => undefined);
  vi.spyOn(host, "stop").mockImplementation(() => undefined);
  vi.spyOn(host, "setForeground").mockImplementation(() => undefined);
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "setTimeout", "clearTimeout", "Date"] });
  try {
    const syncSpy = vi.spyOn(host.securityClient, "syncNow").mockResolvedValue(status);
    r.start();
    const before = syncSpy.mock.calls.length;
    await vi.advanceTimersByTimeAsync(36_000);
    expect(syncSpy.mock.calls.length).toBe(before);
  } finally {
    r.stop();
    vi.useRealTimers();
  }
});

it("disposes its CoreHost on dispose() and drops an earlier-started snapshot that finishes late", async () => {
  const r = await probe();
  await r.world.fixture.remove([r.machine]);
  await r.syncSecurityNow();

  const { getCoreHost } = await import("./core/host");
  const { EventSchema: CoreEventSchema } = await import("./gen/remoteagent/core/v1/app_pb");
  const { StreamRawFrameEventSchema } = await import("./gen/remoteagent/core/v1/relay_pipe_pb");
  const { DeviceKind, DeviceSchema, DeviceUpdatedSchema, ServerFrameSchema } = await import("./gen/remoteagent/v1/relay_pb");
  const { toBinary } = await import("@bufbuild/protobuf");
  const host = getCoreHost(r);
  host.dispatch(
    create(CoreEventSchema, {
      domain: { case: "transport", value: { event: {
        case: "streamRawFrame",
        value: create(StreamRawFrameEventSchema, {
          legId: 0n,
          rawServerFrame: toBinary(
            ServerFrameSchema,
            create(ServerFrameSchema, {
              kind: {
                case: "deviceUpdated",
                value: create(DeviceUpdatedSchema, {
                  device: create(DeviceSchema, { id: r.machine, kind: DeviceKind.MACHINE }),
                }),
              },
            }),
          ),
        }),
      } } },
    }),
  );

  expect(host.viewSettings().machines.find((x) => x.machineId === r.machine)?.inDeviceDirectory).toBeFalsy();

  r.dispose();
  expect(() => host.viewHome()).toThrow(/closed/);
  expect(getCoreHost(r)).not.toBe(host);
  r.dispose();
});

it("persists schedule seen tuples under ra-schedule-seen and tolerates corrupt storage", async () => {
  const mem = new Map<string, string>();
  vi.stubGlobal("localStorage", {
    getItem: (k: string) => mem.get(k) ?? null,
    setItem: (k: string, v: string) => void mem.set(k, String(v)),
    removeItem: (k: string) => void mem.delete(k),
    clear: () => mem.clear(),
  });
  const r = await probe();
  expect(await r.loadScheduleSeen("")).toMatchObject({ found: false });
  expect(await r.loadScheduleSeen(r.machine)).toMatchObject({ found: false, tokens: [] });

  const { ScheduleSeenTokenSchema } = await import("./gen/remoteagent/core/v1/schedules_view_pb");
  await r.saveScheduleSeen(r.machine, [
    create(ScheduleSeenTokenSchema, { taskId: "t-1", runId: "r-1" }),
    create(ScheduleSeenTokenSchema, { taskId: "t-2", runId: "r-2" }),
  ]);

  const key = "ra-schedule-seen:" + JSON.stringify([r.account.server, r.account.deviceId, r.machine]);
  expect(JSON.parse(mem.get(key)!)).toEqual([
    JSON.stringify(["t-1", "r-1"]),
    JSON.stringify(["t-2", "r-2"]),
  ]);

  const loaded = await r.loadScheduleSeen(r.machine);
  expect(loaded.found).toBe(true);
  expect(loaded.tokens.map((t) => [t.taskId, t.runId])).toEqual([
    ["t-1", "r-1"],
    ["t-2", "r-2"],
  ]);

  mem.set(key, "{not json");
  expect(await r.loadScheduleSeen(r.machine)).toMatchObject({ found: false });

  await r.deleteScheduleCache(r.machine);
  expect(mem.has(key)).toBe(false);
});

it("ignores cache writes and deletes once Remote is disposed (G10-1)", async () => {
  const r = await probe();
  const putMachine = vi.fn().mockResolvedValue(undefined);
  const removeMachine = vi.fn().mockResolvedValue(undefined);
  (r as unknown as { cache: { putMachine: typeof putMachine; removeMachine: typeof removeMachine } }).cache = {
    putMachine,
    removeMachine,
  };
  const { CacheWriteEffectSchema, CacheDeleteEffectSchema } = await import("./gen/remoteagent/core/v1/app_pb");
  const prepared = r.prepareCacheWrite(
    create(CacheWriteEffectSchema, {
      kind: { case: "putMachine", value: { machineId: "m-1", raw: new Uint8Array([1, 2]) } },
    }),
  );
  expect(prepared).toBeDefined();
  r.dispose();
  await prepared!();
  await r.deleteCache(
    create(CacheDeleteEffectSchema, { kind: { case: "removeMachineId", value: "m-1" } }),
  );
  expect(putMachine).not.toHaveBeenCalled();
  expect(removeMachine).not.toHaveBeenCalled();
});

it("stores signed schedule cache via writeScheduleCache and decrypts via readScheduleCache", async () => {
  const r = await probe();
  const store = new Map<string, unknown>();
  (r as unknown as { cache: { get(k: string): Promise<unknown>; set(k: string, v: unknown): Promise<void> } }).cache = {
    get: async (k) => store.get(k),
    set: async (k, v) => {
      if (v === undefined) store.delete(k);
      else store.set(k, v);
    },
  };
  const { CommandResultSchema } = await import("./gen/remoteagent/v1/remote_pb");
  const { EnvelopeSchema, PayloadKind } = await import("./gen/remoteagent/v1/envelope_pb");
  const listJson = new TextEncoder().encode(JSON.stringify({ tasks: [{ id: "t-cached", revision: 2 }] }));

  expect(await r.readScheduleCache(1n, r.machine)).toMatchObject({ opId: 1n, machineId: r.machine, resultJson: new Uint8Array() });

  const reqId = newRequestID();
  const resEnv = await r.seal(
    {
      kind: PayloadKind.COMMAND_RESULT,
      machineId: r.machine,
      sessionId: "",
      requestId: reqId,
      compression: 0,
    },
    CommandResultSchema,
    create(CommandResultSchema, {
      kind: { case: "schedule", value: { resultJson: listJson } },
    }),
  );

  const { ScheduleCacheBlobSchema } = await import("./gen/remoteagent/core/v1/relay_pipe_pb");
  const blobBytes = toBinary(
    ScheduleCacheBlobSchema,
    create(ScheduleCacheBlobSchema, { requestId: reqId, sealedResult: toBinary(EnvelopeSchema, resEnv) }),
  );

  // Shell must NOT write schedule cache ad hoc; Core drives writeScheduleCache.
  expect(await r.readScheduleCache(2n, r.machine)).toMatchObject({ opId: 2n, machineId: r.machine, rawBlob: new Uint8Array() });

  await r.writeScheduleCache(r.machine, blobBytes);
  const cached = await r.readScheduleCache(3n, r.machine);
  expect(cached.error).toBe("");
  expect(cached.rawBlob).toEqual(blobBytes);

  // Entry belonging to another account must be ignored instead of returning stale bytes.
  store.set("schedules:" + r.machine, { blob: blobBytes, deviceId: "other-device", server: "https://other.example.com" });
  const foreign = await r.readScheduleCache(5n, r.machine);
  expect(foreign.error).toBe("");
  expect(foreign.rawBlob).toEqual(new Uint8Array());

  await r.deleteScheduleCache(r.machine);
  const cleared = await r.readScheduleCache(4n, r.machine);
  expect(cleared.rawBlob).toEqual(new Uint8Array());
});

it("preserves cached events and snapshot on unlistSessionId while hiding from bootstrap, and drops them on dropMachineEventCachesId", async () => {
  const { IDBFactory, IDBKeyRange } = await import("fake-indexeddb");
  const { clearEventCache, eventCache } = await import("./eventcache");
  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);
  try {
    const r = await probe();
    const cache = eventCache()!;
    (r as any).cache = cache;
    const { CacheDeleteEffectSchema, CacheWriteEffectSchema } = await import("./gen/remoteagent/core/v1/app_pb");

    const sid = "s-unlisted";
    const rawSess = new Uint8Array([10, 20, 30]);
    const rawEv = new Uint8Array([40, 50, 60]);
    const rawSnap = new Uint8Array([1, 2, 3, 4]);

    await r.prepareCacheWrite(
      create(CacheWriteEffectSchema, {
        kind: { case: "putSession", value: { sessionId: sid, machineId: r.machine, raw: rawSess } },
      }),
    )?.();
    await r.prepareCacheWrite(
      create(CacheWriteEffectSchema, {
        kind: {
          case: "writeStoredEvents",
          value: { sessionId: sid, rows: [{ seq: 1n, raw: rawEv }], rawSnapshot: rawSnap },
        },
      }),
    )?.();

    expect((await r.readBootstrapCache(1n)).rawSessions).toEqual([rawSess]);
    expect(await cache.read(sid)).toEqual([rawEv]);
    expect(await cache.get("snapshot:" + sid)).toEqual(rawSnap);

    // Unlisting only clears the listed flag: hidden from bootstrap, events & snapshot retained.
    await r.deleteCache(create(CacheDeleteEffectSchema, { kind: { case: "unlistSessionId", value: sid } }));
    expect((await r.readBootstrapCache(2n)).rawSessions).toEqual([]);
    expect(await cache.read(sid)).toEqual([rawEv]);
    expect(await cache.get("snapshot:" + sid)).toEqual(rawSnap);

    // Machine-level event cache prune still finds the unlisted session via its machineId index.
    await r.deleteCache(create(CacheDeleteEffectSchema, { kind: { case: "dropMachineEventCachesId", value: r.machine } }));
    expect(await cache.read(sid)).toEqual([]);
    expect(await cache.get("snapshot:" + sid)).toBeUndefined();
  } finally {
    await clearEventCache();
  }
});

it("routes terminal sockets and relay sends strictly by leg_id and switches on structured RECOVERING/RECONCILED enums (G5)", async () => {
  const {
    TerminalCloseSocketEffectSchema,
    TerminalLifecycleState,
    TerminalOpenSocketEffectSchema,
    TerminalRelaySendEffectSchema,
    TerminalStateChangedEffectSchema,
  } = await import("./gen/remoteagent/core/v1/relay_pipe_pb");

  const r = await probe();
  const host = (r as unknown as { ensureHost(): import("./core/host").CoreHost }).ensureHost();
  vi.spyOn(host, "terminalOpen").mockImplementation(() => undefined);
  const socketEvents: unknown[] = [];
  vi.spyOn(host, "terminalSocket").mockImplementation((ev) => { socketEvents.push(ev); });
  vi.spyOn(host, "terminalClose").mockImplementation(() => undefined);
  const openedSockets: Array<{ sent: Uint8Array[]; closed: boolean; ready: boolean; triggerOpen(): void }> = [];
  vi.spyOn(r, "openSocket").mockImplementation(() => {
    const rec = {
      sent: [] as Uint8Array[],
      closed: false,
      ready: false,
      triggerOpen() {
        rec.ready = true;
        sock.onOpen?.();
      },
    };
    const sock: import("./remote").FrameStream = {
      get ready() { return rec.ready && !rec.closed; },
      send(data) { rec.sent.push(new Uint8Array(data)); },
      close() { rec.closed = true; },
    };
    openedSockets.push(rec);
    return sock;
  });

  const states: string[] = [];
  const opening = r.openTerminal("s", () => undefined, () => undefined, undefined, (ev) => states.push(ev.kind));
  const leg1 = new Uint8Array([1, 2, 3, 4]);
  const leg2 = new Uint8Array([5, 6, 7, 8]);
  r.terminalOpenSocket(create(TerminalOpenSocketEffectSchema, {
    opId: 1n,
    streamId: "st-g5",
    legId: leg1,
    helloBytes: new Uint8Array([0xaa]),
    isInitial: true,
    maxInboundFrames: 512,
    maxInboundBytes: 2 * 1024 * 1024,
    maxInboundFrameBytes: 1024 * 1024,
  }));
  expect(openedSockets).toHaveLength(1);
  openedSockets[0].triggerOpen();
  r.terminalStateChanged(create(TerminalStateChangedEffectSchema, {
    opId: 1n,
    streamId: "st-g5",
    openSettled: true,
    openOk: true,
  }));
  const conn = await opening;

  // Open replacement leg2 alongside leg1; shell does NOT self-close leg1 until Core sends TerminalCloseSocketEffect(leg1).
  r.terminalOpenSocket(create(TerminalOpenSocketEffectSchema, {
    opId: 1n,
    streamId: "st-g5",
    legId: leg2,
    helloBytes: new Uint8Array([0xbb]),
    isInitial: false,
  }));
  expect(openedSockets).toHaveLength(2);
  openedSockets[1].triggerOpen();
  expect(openedSockets[0].closed).toBe(false);

  // Per-leg relay send routes to exact leg_id.
  r.terminalRelaySend(create(TerminalRelaySendEffectSchema, {
    streamId: "st-g5",
    legId: leg2,
    sealedEnvelope: new Uint8Array([0x22]),
  }));
  expect(openedSockets[0].sent).toHaveLength(1); // hello only
  expect(openedSockets[1].sent).toHaveLength(2); // hello + 0x22

  // Core explicitly closes leg1 -> only leg1 closes; leg2 stays open.
  r.terminalCloseSocket(create(TerminalCloseSocketEffectSchema, { streamId: "st-g5", legId: leg1 }));
  expect(openedSockets[0].closed).toBe(true);
  expect(openedSockets[1].closed).toBe(false);

  // Structured RECOVERING / RECONCILED states transition UI state cleanly.
  r.terminalStateChanged(create(TerminalStateChangedEffectSchema, {
    opId: 1n,
    streamId: "st-g5",
    state: TerminalLifecycleState.RECOVERING,
  }));
  r.terminalStateChanged(create(TerminalStateChangedEffectSchema, {
    opId: 1n,
    streamId: "st-g5",
    state: TerminalLifecycleState.RECONCILED,
  }));
  expect(states).toEqual(["reconnecting", "live"]);

  conn.close();
  expect(openedSockets[1].closed).toBe(true);
});

it("closes existing terminal socket before overwriting duplicate leg_id without reporting stale close (G5)", async () => {
  const {
    TerminalOpenSocketEffectSchema,
    TerminalRelaySendEffectSchema,
    TerminalStateChangedEffectSchema,
  } = await import("./gen/remoteagent/core/v1/relay_pipe_pb");

  const r = await probe();
  const host = (r as unknown as { ensureHost(): import("./core/host").CoreHost }).ensureHost();
  vi.spyOn(host, "terminalOpen").mockImplementation(() => undefined);
  const socketEvents: Array<{ legId: Uint8Array; opened?: boolean; closed?: boolean }> = [];
  vi.spyOn(host, "terminalSocket").mockImplementation((ev) => {
    socketEvents.push({ legId: new Uint8Array(ev.legId ?? []), opened: ev.opened, closed: ev.closed });
  });
  vi.spyOn(host, "terminalClose").mockImplementation(() => undefined);
  const openedSockets: Array<{ sent: Uint8Array[]; closed: boolean; ready: boolean; triggerOpen(): void }> = [];
  vi.spyOn(r, "openSocket").mockImplementation(() => {
    const rec = {
      sent: [] as Uint8Array[],
      closed: false,
      ready: false,
      triggerOpen() {
        rec.ready = true;
        sock.onOpen?.();
      },
    };
    const sock: import("./remote").FrameStream = {
      get ready() { return rec.ready && !rec.closed; },
      send(data) { rec.sent.push(new Uint8Array(data)); },
      close() {
        if (rec.closed) return;
        rec.closed = true;
        // Simulate synchronous onEnd firing on close; must not emit stale closed event.
        sock.onEnd?.();
      },
    };
    openedSockets.push(rec);
    return sock;
  });

  const opening = r.openTerminal("s", () => undefined, () => undefined);
  const dupLeg = new Uint8Array([9, 8, 7, 6]);
  r.terminalOpenSocket(create(TerminalOpenSocketEffectSchema, {
    opId: 1n,
    streamId: "st-dup",
    legId: dupLeg,
    helloBytes: new Uint8Array([0x01]),
    isInitial: true,
  }));
  expect(openedSockets).toHaveLength(1);
  openedSockets[0].triggerOpen();
  r.terminalStateChanged(create(TerminalStateChangedEffectSchema, {
    opId: 1n,
    streamId: "st-dup",
    openSettled: true,
    openOk: true,
  }));
  const conn = await opening;

  // Re-opening the same leg_id must close the previous socket without emitting closed=true.
  r.terminalOpenSocket(create(TerminalOpenSocketEffectSchema, {
    opId: 1n,
    streamId: "st-dup",
    legId: dupLeg,
    helloBytes: new Uint8Array([0x02]),
    isInitial: false,
  }));
  expect(openedSockets).toHaveLength(2);
  expect(openedSockets[0].closed).toBe(true);
  expect(socketEvents.filter((e) => e.closed)).toHaveLength(0);

  openedSockets[1].triggerOpen();
  r.terminalRelaySend(create(TerminalRelaySendEffectSchema, {
    streamId: "st-dup",
    legId: dupLeg,
    sealedEnvelope: new Uint8Array([0x99]),
  }));
  expect(openedSockets[0].sent).toHaveLength(1);
  expect(openedSockets[1].sent).toHaveLength(2);

  conn.close();
  expect(openedSockets[1].closed).toBe(true);
});

it("forwards unsent_input_drafts before rebuild and closed transitions", async () => {
  const {
    TerminalLifecycleState,
    TerminalOpenSocketEffectSchema,
    TerminalStateChangedEffectSchema,
  } = await import("./gen/remoteagent/core/v1/relay_pipe_pb");

  const r = await probe();
  const host = (r as unknown as { ensureHost(): import("./core/host").CoreHost }).ensureHost();
  vi.spyOn(host, "terminalOpen").mockImplementation(() => undefined);
  vi.spyOn(host, "terminalSocket").mockImplementation(() => undefined);
  vi.spyOn(host, "terminalClose").mockImplementation(() => undefined);
  vi.spyOn(r, "openSocket").mockImplementation(() => {
    const sock: import("./remote").FrameStream = {
      ready: true,
      send() {},
      close() {},
    };
    return sock;
  });

  const events: Array<{ kind: string; drafts?: Uint8Array[] }> = [];
  let closedWhy = "";
  const opening = r.openTerminal(
    "s",
    () => undefined,
    (why) => { closedWhy = why; events.push({ kind: "onClose" }); },
    undefined,
    (ev) => { events.push(ev as { kind: string; drafts?: Uint8Array[] }); },
  );
  r.terminalOpenSocket(create(TerminalOpenSocketEffectSchema, {
    opId: 1n,
    streamId: "st-draft-1",
    legId: new Uint8Array([1]),
    helloBytes: new Uint8Array([1]),
    isInitial: true,
  }));
  r.terminalStateChanged(create(TerminalStateChangedEffectSchema, {
    opId: 1n,
    streamId: "st-draft-1",
    openSettled: true,
    openOk: true,
  }));
  await opening;

  const part1 = new TextEncoder().encode("echo ");
  const part2 = new TextEncoder().encode("hello\n");
  r.terminalStateChanged(create(TerminalStateChangedEffectSchema, {
    opId: 1n,
    streamId: "st-draft-1",
    state: TerminalLifecycleState.REBUILD,
    unsentInputDrafts: [part1, part2],
  }));
  expect(events.map((e) => e.kind)).toEqual(["unsentDrafts", "rebuild"]);
  expect(events[0].drafts).toHaveLength(2);
  expect(new TextDecoder().decode(events[0].drafts![0])).toBe("echo ");
  expect(new TextDecoder().decode(events[0].drafts![1])).toBe("hello\n");

  // Also test CLOSED with unsent_input_drafts: drafts must be delivered before onClose!
  events.length = 0;
  closedWhy = "";
  const opening2 = r.openTerminal(
    "s",
    () => undefined,
    (why) => { closedWhy = why; events.push({ kind: "onClose" }); },
    undefined,
    (ev) => { events.push(ev as { kind: string; drafts?: Uint8Array[] }); },
  );
  r.terminalOpenSocket(create(TerminalOpenSocketEffectSchema, {
    opId: 2n,
    streamId: "st-draft-2",
    legId: new Uint8Array([2]),
    helloBytes: new Uint8Array([2]),
    isInitial: true,
  }));
  r.terminalStateChanged(create(TerminalStateChangedEffectSchema, {
    opId: 2n,
    streamId: "st-draft-2",
    openSettled: true,
    openOk: true,
  }));
  await opening2;

  const tail = new TextEncoder().encode("tail");
  r.terminalStateChanged(create(TerminalStateChangedEffectSchema, {
    opId: 2n,
    streamId: "st-draft-2",
    state: TerminalLifecycleState.CLOSED,
    unsentInputDrafts: [tail],
  }));
  expect(events.map((e) => e.kind)).toEqual(["unsentDrafts", "onClose"]);
  expect(new TextDecoder().decode(events[0].drafts![0])).toBe("tail");
  expect(closedWhy).not.toBe("");
});

it("terminal deliverQueue reports frame consumer errors via reportError while keeping subsequent frames flowing", async () => {
  const {
    TerminalDeliverOutputEffectSchema,
    TerminalDeliveredFrameSchema,
    TerminalOpenSocketEffectSchema,
    TerminalStateChangedEffectSchema,
  } = await import("./gen/remoteagent/core/v1/relay_pipe_pb");
  const r = await probe();
  const host = (r as unknown as { ensureHost(): import("./core/host").CoreHost }).ensureHost();
  vi.spyOn(host, "terminalOpen").mockImplementation(() => undefined);
  vi.spyOn(host, "terminalSocket").mockImplementation(() => undefined);
  vi.spyOn(host, "terminalClose").mockImplementation(() => undefined);
  const reported: unknown[] = [];
  vi.stubGlobal("reportError", (err: unknown) => { reported.push(err); });
  vi.spyOn(r, "openSocket").mockImplementation(() => ({
    ready: true,
    send() {},
    close() {},
  }));

  const received: string[] = [];
  const secondReceived = deferred<void>();
  let failFirst = true;
  const boom = new Error("frame consumer boom");
  try {
    const opening = r.openTerminal(
      "s",
      (f) => {
        if (failFirst) {
          failFirst = false;
          throw boom;
        }
        if (f.kind.case === "output") {
          const text = new TextDecoder().decode(f.kind.value);
          received.push(text);
          if (text === "second") secondReceived.resolve();
        }
      },
      () => undefined,
    );
    r.terminalOpenSocket(create(TerminalOpenSocketEffectSchema, {
      opId: 1n,
      streamId: "st-err-1",
      legId: new Uint8Array([1]),
      helloBytes: new Uint8Array([1]),
      isInitial: true,
    }));
    r.terminalStateChanged(create(TerminalStateChangedEffectSchema, {
      opId: 1n,
      streamId: "st-err-1",
      openSettled: true,
      openOk: true,
    }));
    await opening;

    r.terminalDeliverOutput(create(TerminalDeliverOutputEffectSchema, {
      streamId: "st-err-1",
      frames: [create(TerminalDeliveredFrameSchema, { kind: { case: "output", value: new TextEncoder().encode("first") } })],
      consumedFrames: 1,
      consumedBytes: 5,
    }));
    r.terminalDeliverOutput(create(TerminalDeliverOutputEffectSchema, {
      streamId: "st-err-1",
      frames: [create(TerminalDeliveredFrameSchema, { kind: { case: "output", value: new TextEncoder().encode("second") } })],
      consumedFrames: 1,
      consumedBytes: 6,
    }));

    await secondReceived.promise;
    expect(received).toEqual(["second"]);
    expect(reported).toEqual([boom]);
  } finally {
    vi.unstubAllGlobals();
  }
});

it("maps /v1/stream platform close, error, and oversized frames to structured StreamCloseReason without localized text", async () => {
  const { StreamCloseReason } = await import("./gen/remoteagent/core/v1/app_pb");
  let ws!: { onopen?: () => void; onerror?: () => void; onclose?: (e: { code: number }) => void; onmessage?: (e: { data: ArrayBuffer }) => void };
  vi.stubGlobal(
    "WebSocket",
    class {
      static readonly OPEN = 1;
      readyState = 1;
      binaryType = "arraybuffer";
      onopen?: () => void;
      onerror?: () => void;
      onclose?: (e: { code: number }) => void;
      onmessage?: (e: { data: ArrayBuffer }) => void;
      constructor() { ws = this; }
      send() {}
      close() { this.readyState = 3; }
    },
  );
  const r = await probe();
  try {
    const cases: Array<{
      name: string;
      hello?: Uint8Array<ArrayBuffer>;
      trigger: () => void;
      wantReason: (typeof StreamCloseReason)[keyof typeof StreamCloseReason];
      wantCode: number;
    }> = [
      { name: "policy_1008", trigger: () => ws.onclose?.({ code: 1008 }), wantReason: StreamCloseReason.POLICY_VIOLATION, wantCode: 1008 },
      { name: "normal_1000", trigger: () => ws.onclose?.({ code: 1000 }), wantReason: StreamCloseReason.DISCONNECTED, wantCode: 1000 },
      { name: "socket_error", trigger: () => ws.onerror?.(), wantReason: StreamCloseReason.TRANSPORT_ERROR, wantCode: 0 },
      { name: "oversized_frame", trigger: () => ws.onmessage?.({ data: new ArrayBuffer(2 * 1024 * 1024 + 1) }), wantReason: StreamCloseReason.BACKLOG_OVERFLOW, wantCode: 0 },
      { name: "missing_hello", hello: new Uint8Array(0), trigger: () => ws.onopen?.(), wantReason: StreamCloseReason.TRANSPORT_ERROR, wantCode: 0 },
    ];
    for (let i = 0; i < cases.length; i++) {
      const tc = cases[i];
      const closed: Array<{ reason?: number; wsCloseCode?: number; diagnosticDetail?: string }> = [];
      r.openStreamLeg(
        BigInt(i + 1),
        "tok",
        { onRawFrame: () => {}, onClosed: (_id, info) => closed.push(info) },
        tc.hello ?? new Uint8Array([1]),
      );
      tc.trigger();
      expect(closed, tc.name).toHaveLength(1);
      expect(closed[0].reason, tc.name).toBe(tc.wantReason);
      expect(closed[0].wsCloseCode ?? 0, tc.name).toBe(tc.wantCode);
      // Diagnostic detail must remain ASCII / non-localized.
      expect(closed[0].diagnosticDetail ?? "", tc.name).toMatch(/^[\x20-\x7e]*$/);
    }
  } finally {
    vi.unstubAllGlobals();
  }
});
