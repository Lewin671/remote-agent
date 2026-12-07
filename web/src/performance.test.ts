import { afterEach, expect, it, vi } from "vitest";
import { patchSyncState, readyStreamFrame, remoteConnState, SyntheticRemote } from "./test/remote-fixture";
import { getCoreHost } from "./core/host";
import { renderText } from "./core/text";
import { ScreenTarget } from "./gen/remoteagent/core/v1/app_pb";
import { TerminalStateReason } from "./gen/remoteagent/core/v1/relay_pipe_pb";
import { deferred, waitForScreen } from "./test/wait";
const fixtureRemotes: SyntheticRemote[] = [];
import { create } from "@bufbuild/protobuf";

class Socket {
  static all: Socket[] = [];
  private static waiters: Array<{ predicate: () => boolean; resolve: () => void }> = [];
  static OPEN = 1;
  readyState = 0;
  onopen?: () => void;
  onclose?: (e?: { code: number }) => void;
  onerror?: () => void;
  onmessage?: (m: { data: ArrayBuffer }) => void;
  send = vi.fn();
  constructor(readonly url: string) {
    Socket.all.push(this);
    for (let i = Socket.waiters.length - 1; i >= 0; i--) {
      if (Socket.waiters[i]!.predicate()) {
        Socket.waiters.splice(i, 1)[0]!.resolve();
      }
    }
  }
  static waitFor(predicate: () => boolean): Promise<void> {
    if (predicate()) return Promise.resolve();
    return new Promise<void>((resolve) => {
      Socket.waiters.push({ predicate, resolve });
    });
  }
  static reset() {
    Socket.all = [];
    Socket.waiters = [];
  }
  open() {
    this.readyState = 1;
    this.onopen?.();
  }
  close() {
    this.readyState = 3;
    queueMicrotask(() => this.onclose?.());
  }
  /** The server closes the stream with a status, as when it refuses the hello. */
  closedBy(code: number) {
    this.readyState = 3;
    this.onclose?.({ code });
  }
}
afterEach(async () => {
  for (const r of fixtureRemotes.splice(0)) await r.dispose();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  Socket.reset();
});
async function probe(opts?: { seedDefaultSession?: boolean }) {
  const r = await SyntheticRemote.create(opts);
  fixtureRemotes.push(r);
  return r;
}

it("does not open a stale main socket when stopped during login", async () => {
  const fixedNow = Date.UTC(2026, 10, 15, 10, 0, 0);
  const nowSpy = vi.spyOn(Date, "now").mockReturnValue(fixedNow);
  try {
    vi.stubGlobal("WebSocket", Socket);
    const r = await probe();
    const status = await getCoreHost(r).securityClient.getStatus();
    vi.spyOn((r as unknown as { ensureHost(): { securityClient: { syncNow: () => Promise<unknown> } } }).ensureHost().securityClient, "syncNow").mockResolvedValue(status);
    let finish!: () => void;
    let loginEntered = deferred<void>();
    (r as unknown as { api: object }).api = {
      login: () =>
        new Promise<{ token: string; expiresMs: bigint }>((resolve) => {
          finish = () => resolve({ token: "tok", expiresMs: BigInt(fixedNow + 7 * 86_400_000) });
          loginEntered.resolve();
        }),
    };
    const flushTurn = () => new Promise<void>((resolve) => setTimeout(resolve, 0));
    r.start();
    await loginEntered.promise;
    r.stop();
    finish();
    await flushTurn();
    expect(Socket.all).toHaveLength(0);
    finish = undefined as never;
    loginEntered = deferred<void>();
    r.start();
    await loginEntered.promise;
    await waitForScreen(getCoreHost(r), ScreenTarget.CONNECTION, () => remoteConnState(r) === "connecting");
    await flushTurn();
    finish();
    await Socket.waitFor(() => Socket.all.length === 1);
    r.stop();
  } finally {
    nowSpy.mockRestore();
  }
}, 15000);
async function mockOpenTerminalForward(r: SyntheticRemote, onStreamId?: (sid: string) => void) {
  const { fromBinary } = await import("@bufbuild/protobuf");
  const { HeaderSchema, PayloadKind } = await import("./gen/remoteagent/v1/envelope_pb");
  const { CommandResultSchema, CommandSchema } = await import("./gen/remoteagent/v1/remote_pb");
  (r as unknown as { api: object }).api = {
    forward: async (req: { command?: import("./gen/remoteagent/v1/envelope_pb").Envelope }) => {
      let reqId = "";
      if (req.command) {
        reqId = fromBinary(HeaderSchema, req.command.header).requestId;
        if (onStreamId) {
          const opened = await r.world.fixture.open(r.machine, req.command);
          const cmd = fromBinary(CommandSchema, opened.plaintext);
          if (cmd.kind.case === "openTerminal") onStreamId(cmd.kind.value.streamId);
        }
      }
      return {
        result: await r.seal(
          { kind: PayloadKind.COMMAND_RESULT, machineId: r.machine, sessionId: "s", requestId: reqId },
          CommandResultSchema,
          create(CommandResultSchema, { kind: { case: "openTerminal", value: {} } }),
        ),
      };
    },
  };
}

it("stops pending terminal opens and bounds queued decryption", async () => {
  vi.stubGlobal("WebSocket", Socket);
  const r = await probe();
  let streamId = "";
  await mockOpenTerminalForward(r, (sid) => { streamId = sid; });
  r.start();
  await Socket.waitFor(() => Socket.all.some((s) => s.url.endsWith("/v1/stream")));
  const closed = vi.fn();
  const frames = vi.fn();
  const opening = r.openTerminal("s", frames, closed);
  await Socket.waitFor(() => Socket.all.some((s) => s.url.endsWith("/v1/term")));
  const socket = Socket.all.find((s) => s.url.endsWith("/v1/term"))!;
  socket.open();
  const terminal = await opening;
  expect(streamId).not.toBe("");

  const { toBinary } = await import("@bufbuild/protobuf");
  const { EnvelopeSchema, PayloadKind } = await import("./gen/remoteagent/v1/envelope_pb");
  const { TerminalFrameSchema } = await import("./gen/remoteagent/v1/remote_pb");
  const l10n = await import("./i18n");

  // Hold async >16 KiB WebCrypto decryption so frames queue in Core + shell before delivery.
  const pendingDecrypts: Array<() => void> = [];
  const firstDecryptEntered = deferred<void>();
  const origDecrypt = crypto.subtle.decrypt.bind(crypto.subtle);
  vi.spyOn(crypto.subtle, "decrypt").mockImplementation((...args) =>
    new Promise((resolve, reject) => {
      pendingDecrypts.push(() => {
        void origDecrypt(...args).then(resolve, reject);
      });
      firstDecryptEntered.resolve();
    }),
  );
  // 20 KiB incompressible payload triggers >16 KiB async WebCrypto decrypt so frames queue behind it.
  const bigPayload = new Uint8Array(20 * 1024);
  crypto.getRandomValues(bigPayload);
  const env1 = await r.seal(
    { kind: PayloadKind.TERMINAL_OUTPUT, machineId: r.machine, sessionId: "s", requestId: streamId, seq: 1n },
    TerminalFrameSchema,
    create(TerminalFrameSchema, { kind: { case: "output", value: bigPayload } }),
  );
  const rawBig = toBinary(EnvelopeSchema, env1).buffer as ArrayBuffer;
  const smallPayload = new Uint8Array([65]);
  const envSmall = await r.seal(
    { kind: PayloadKind.TERMINAL_OUTPUT, machineId: r.machine, sessionId: "s", requestId: streamId, seq: 2n },
    TerminalFrameSchema,
    create(TerminalFrameSchema, { kind: { case: "output", value: smallPayload } }),
  );
  const rawSmall = toBinary(EnvelopeSchema, envSmall).buffer as ArrayBuffer;

  // Frame 1 (>16 KiB) enters async CryptoBatch; next 511 frames fill the 512-frame budget without closing.
  socket.onmessage?.({ data: rawBig });
  await firstDecryptEntered.promise;
  expect(pendingDecrypts).toHaveLength(1);
  for (let i = 0; i < 511; i++) socket.onmessage?.({ data: rawSmall });
  expect(closed).not.toHaveBeenCalled();
  expect(socket.readyState).toBe(1);

  // 513th in-flight frame exceeds the 512-frame cap and closes with the backlog reason.
  socket.onmessage?.({ data: rawSmall });
  expect(closed).toHaveBeenCalledTimes(1);
  expect(closed).toHaveBeenCalledWith(
    l10n.t("errors.terminal_output_backlog_reconnect_for_the_latest_display"),
    TerminalStateReason.OUTPUT_BACKLOG,
  );
  expect(frames).not.toHaveBeenCalled();
  expect(socket.readyState).toBe(3);
  for (const fn of pendingDecrypts) fn();
  terminal.close();
  r.stop();
});
it("closes a terminal socket even while its handshake is pending", async () => {
  vi.stubGlobal("WebSocket", Socket);
  const r = await probe();
  const opening = r.openTerminal("s", vi.fn(), vi.fn()).catch((e) => e);
  r.stop();
  expect(await opening).toBeInstanceOf(Error);
  expect(Socket.all[0].readyState).toBe(3);
});

it("drops oversized main stream frames without buffering an unbounded backlog", async () => {
  vi.stubGlobal("WebSocket", Socket);
  const r = await probe();
  const { toBinary } = await import("@bufbuild/protobuf");
  const { ServerFrameSchema } = await import("./gen/remoteagent/v1/relay_pb");
  const frame = toBinary(
    ServerFrameSchema,
    create(ServerFrameSchema, { kind: { case: "heartbeat", value: {} } }),
  ).buffer as ArrayBuffer;
  r.start();
  await Socket.waitFor(() => Socket.all.length === 1);
  const ws = Socket.all[0];
  ws.open();
  for (let i = 0; i < 16; i++) ws.onmessage?.({ data: frame });
  expect(ws.readyState).toBe(1);
  ws.onmessage?.({ data: new ArrayBuffer(2 * 1024 * 1024 + 1) });
  expect(ws.readyState).toBe(3);
  r.stop();
});

it("counts terminal output until the renderer has consumed it", async () => {
  vi.stubGlobal("WebSocket", Socket);
  const r = await probe();
  let streamId = "";
  await mockOpenTerminalForward(r, (sid) => { streamId = sid; });
  let consumed!: () => void;
  const renderedFirst = deferred<void>();
  const renderer = vi.fn(
    () =>
      new Promise<void>((resolve) => {
        consumed = resolve;
        renderedFirst.resolve();
      }),
  );
  const closed = vi.fn();
  r.start();
  await Socket.waitFor(() => Socket.all.some((s) => s.url.endsWith("/v1/stream")));
  const opening = r.openTerminal("s", renderer, closed);
  await Socket.waitFor(() => Socket.all.some((s) => s.url.endsWith("/v1/term")));
  const ws = Socket.all.find((s) => s.url.endsWith("/v1/term"))!;
  ws.open();
  const conn = await opening;
  const { toBinary } = await import("@bufbuild/protobuf");
  const { EnvelopeSchema, PayloadKind } =
    await import("./gen/remoteagent/v1/envelope_pb");
  const { TerminalFrameSchema } =
    await import("./gen/remoteagent/v1/remote_pb");
  const l10n = await import("./i18n");
  expect(streamId).not.toBe("");
  const makeFrame = async (seq: bigint) => {
    const env = await r.seal(
      {
        kind: PayloadKind.TERMINAL_OUTPUT,
        machineId: r.machine,
        sessionId: "s",
        requestId: streamId,
        seq,
      },
      TerminalFrameSchema,
      create(TerminalFrameSchema, {
        kind: { case: "output", value: new Uint8Array([65]) },
      }),
    );
    return toBinary(EnvelopeSchema, env).buffer as ArrayBuffer;
  };
  ws.onmessage?.({ data: await makeFrame(1n) });
  await renderedFirst.promise;
  expect(renderer).toHaveBeenCalledTimes(1);
  // Renderer has not resolved `consumed`, so frame 1 still occupies 1 slot.
  // Sending 511 more valid frames (seq 2..512) fills the 512-frame budget without closing.
  const queuedRaw: ArrayBuffer[] = [];
  for (let seq = 2n; seq <= 513n; seq++) queuedRaw.push(await makeFrame(seq));
  for (let i = 0; i < 511; i++) ws.onmessage?.({ data: queuedRaw[i] });
  expect(closed).not.toHaveBeenCalled();
  expect(ws.readyState).toBe(1);
  // 513th total unconsumed frame trips the 512-frame cap with the backlog reason.
  ws.onmessage?.({ data: queuedRaw[511] });
  expect(ws.readyState).toBe(3);
  expect(closed).toHaveBeenCalledTimes(1);
  expect(closed).toHaveBeenCalledWith(
    l10n.t("errors.terminal_output_backlog_reconnect_for_the_latest_display"),
    TerminalStateReason.OUTPUT_BACKLOG,
  );
  consumed();
  conn.close();
  r.stop();
}, 20_000);

async function sealedEvents(r: SyntheticRemote, n: number) {
  const { PayloadKind } = await import("./gen/remoteagent/v1/envelope_pb");
  const { EventSchema } = await import("./gen/remoteagent/v1/event_pb");
  const out = [];
  for (let seq = 1n; seq <= BigInt(n); seq++)
    out.push({
      seq,
      envelope: await (r as SyntheticRemote).seal(
        { kind: PayloadKind.EVENT, machineId: r.machine, sessionId: "s", seq },
        EventSchema,
        create(EventSchema, {
          seq,
          sessionId: "s",
          kind: { case: "agentMessage", value: { text: "m" + seq } },
        }),
      ),
    });
  return out;
}

it("opens a session from the cached history and downloads only what is new", async () => {
  const { StoredEventSchema } = await import("./gen/remoteagent/v1/relay_pb");
  const { toBinary } = await import("@bufbuild/protobuf");
  const r = await probe();
  const all = await sealedEvents(r, 3);
  const rawAll = all.map((e) => toBinary(StoredEventSchema, create(StoredEventSchema, e)));
  const row = await r.sessionRow("s");
  const mockCache = (overrides: Record<string, unknown> = {}) => ({
    read: vi.fn(async (_sid: string, after = 0n) => rawAll.slice(0, 2).filter((_, i) => BigInt(i + 1) > after)),
    readNewest: vi.fn(async () => rawAll.slice(0, 2)),
    readBefore: vi.fn(async () => []),
    append: vi.fn(async () => undefined),
    drop: vi.fn(async () => undefined),
    setSessionOpen: vi.fn(async () => undefined),
    putMachine: vi.fn(async () => undefined),
    putSession: vi.fn(async () => undefined),
    keepSessionOwner: vi.fn(async () => undefined),
    putPrefs: vi.fn(async () => undefined),
    unlistSession: vi.fn(async () => undefined),
    removeSession: vi.fn(async () => undefined),
    dropMachineEventCaches: vi.fn(async () => undefined),
    removeMachine: vi.fn(async () => undefined),
    readBootstrap: vi.fn(async () => ({ machines: [], sessions: [] })),
    trim: vi.fn(async () => undefined),
    get: vi.fn(async () => undefined),
    set: vi.fn(async () => undefined),
    ...overrides,
  });
  const cache = mockCache();
  (r as any).cache = cache;
  (r as any).token = "tok";
  (r as any).tokenExpires = Date.now() + 7 * 86_400_000;
  const getEvents = vi.fn(async ({ afterSeq }: { afterSeq: bigint }) => ({
    events: all.filter((e) => e.seq > afterSeq),
    more: false,
  }));
  (r as any).api = {
    listMachines: async () => ({ machines: [] }),
    listRemoteSessions: async () => ({ sessions: [{ ...row, lastSeq: 3n }] }),
    listDevices: async () => ({ devices: [] }),
    getAccountPrefs: async () => ({}),
    getEvents,
  };
  (r as any).openStreamLeg = (legId: bigint, _t: string, cb: { onRawFrame: (id: bigint, raw: Uint8Array<ArrayBuffer>) => void }) =>
    cb.onRawFrame(legId, readyStreamFrame());
  r.start();
  const host = getCoreHost(r);
  await waitForScreen(host, [ScreenTarget.CONNECTION, ScreenTarget.SESSION], () =>
    host.viewConnection().connected && host.viewSession("s").header?.found === true,
  );
  host.watchSession("s");
  host.sessionOpen("s");
  try {
    await waitForScreen(host, ScreenTarget.SESSION, () => host.viewSession("s").timeline?.loaded === true);
    expect(getEvents).toHaveBeenCalledTimes(1);
    expect(getEvents.mock.calls[0][0].afterSeq).toBe(2n);
    expect(host.viewSession("s").timeline?.items.map((e) => e.seq)).toEqual([1n, 2n, 3n]);
    // Only the downloaded event is written back.
    expect(cache.append).toHaveBeenCalledTimes(1);
    expect(
      (cache.append.mock.calls as any)[0][1].map((e: { seq: bigint }) => e.seq),
    ).toEqual([3n]);
  } finally {
    host.unwatchSession("s");
    r.stop();
  }
});

it("drops a cached history that is not this session's", async () => {
  const { StoredEventSchema } = await import("./gen/remoteagent/v1/relay_pb");
  const { toBinary } = await import("@bufbuild/protobuf");
  const r = await probe();
  const all = await sealedEvents(r, 3);
  const rawAll = all.map((e) => toBinary(StoredEventSchema, create(StoredEventSchema, e)));
  const row = await r.sessionRow("s");
  let serverLastSeq = 2n;
  const getEvents = vi.fn(async ({ afterSeq }: { afterSeq: bigint }) => ({
    events: all.filter((e) => e.seq > afterSeq && e.seq <= serverLastSeq),
    more: false,
  }));
  (r as any).token = "tok";
  (r as any).tokenExpires = Date.now() + 7 * 86_400_000;
  (r as any).api = {
    listMachines: async () => ({ machines: [] }),
    listRemoteSessions: async () => ({ sessions: [{ ...row, lastSeq: serverLastSeq }] }),
    listDevices: async () => ({ devices: [] }),
    getAccountPrefs: async () => ({}),
    getEvents,
  };
  (r as any).openStreamLeg = (legId: bigint, _t: string, cb: { onRawFrame: (id: bigint, raw: Uint8Array<ArrayBuffer>) => void }) =>
    cb.onRawFrame(legId, readyStreamFrame());
  // Longer than what the server has.
  const longDropped = deferred<void>();
  const long = {
    read: vi.fn(async () => rawAll),
    readNewest: vi.fn(async () => rawAll),
    readBefore: vi.fn(async () => []),
    append: vi.fn(async () => undefined),
    drop: vi.fn(async (sid: string) => { if (sid === "s") longDropped.resolve(); }),
    setSessionOpen: vi.fn(async () => undefined),
    putMachine: vi.fn(async () => undefined),
    putSession: vi.fn(async () => undefined),
    keepSessionOwner: vi.fn(async () => undefined),
    putPrefs: vi.fn(async () => undefined),
    unlistSession: vi.fn(async () => undefined),
    removeSession: vi.fn(async () => undefined),
    dropMachineEventCaches: vi.fn(async () => undefined),
    removeMachine: vi.fn(async () => undefined),
    readBootstrap: vi.fn(async () => ({ machines: [], sessions: [] })),
    trim: vi.fn(async () => undefined),
    get: vi.fn(async () => undefined),
    set: vi.fn(async () => undefined),
  };
  (r as any).cache = long;
  r.start();
  const host1 = getCoreHost(r);
  await waitForScreen(host1, [ScreenTarget.CONNECTION, ScreenTarget.SESSION], () =>
    host1.viewConnection().connected && host1.viewSession("s").header?.found === true,
  );
  host1.watchSession("s");
  host1.sessionOpen("s");
  await waitForScreen(host1, ScreenTarget.SESSION, () => host1.viewSession("s").timeline?.loaded === true);
  await longDropped.promise;
  expect(long.drop).toHaveBeenCalledWith("s");
  expect(getEvents.mock.calls[0][0].afterSeq).toBe(0n);
  host1.unwatchSession("s");
  r.stop();

  // Does not open where it is: sealed for another seq.
  serverLastSeq = 3n;
  const r2 = await probe();
  const all2 = await sealedEvents(r2, 3);
  const movedRaw = [toBinary(StoredEventSchema, create(StoredEventSchema, { seq: 1n, envelope: all2[1].envelope }))];
  const getEvents2 = vi.fn(async ({ afterSeq }: { afterSeq: bigint }) => ({
    events: all2.filter((e) => e.seq > afterSeq),
    more: false,
  }));
  const movedDropped = deferred<void>();
  const moved = {
    ...long,
    read: vi.fn(async () => movedRaw),
    readNewest: vi.fn(async () => movedRaw),
    drop: vi.fn(async (sid: string) => { if (sid === "s") movedDropped.resolve(); }),
  };
  (r2 as any).token = "tok";
  (r2 as any).tokenExpires = Date.now() + 7 * 86_400_000;
  (r2 as any).api = {
    listMachines: async () => ({ machines: [] }),
    listRemoteSessions: async () => ({ sessions: [{ ...(await r2.sessionRow("s")), lastSeq: 3n }] }),
    listDevices: async () => ({ devices: [] }),
    getAccountPrefs: async () => ({}),
    getEvents: getEvents2,
  };
  (r2 as any).openStreamLeg = (legId: bigint, _t: string, cb: { onRawFrame: (id: bigint, raw: Uint8Array<ArrayBuffer>) => void }) =>
    cb.onRawFrame(legId, readyStreamFrame());
  (r2 as any).cache = moved;
  r2.start();
  const host2 = getCoreHost(r2);
  await waitForScreen(host2, [ScreenTarget.CONNECTION, ScreenTarget.SESSION], () =>
    host2.viewConnection().connected && host2.viewSession("s").header?.found === true,
  );
  host2.watchSession("s");
  host2.sessionOpen("s");
  await waitForScreen(host2, ScreenTarget.SESSION, () => host2.viewSession("s").timeline?.loaded === true);
  await movedDropped.promise;
  expect(moved.drop).toHaveBeenCalledWith("s");
  expect(host2.viewSession("s").timeline?.historyNotice).toBeUndefined();
  expect(host2.viewSession("s").timeline?.items.map((e) => e.seq)).toEqual([1n, 2n, 3n]);
  host2.unwatchSession("s");
  r2.stop();
});

it("starts from what the browser kept: the token, and the last listing", async () => {
  // Token reuse is independent of recovery jitter, which has its own tests.
  vi.spyOn(Math, "random").mockReturnValue(0.1);
  vi.stubGlobal("WebSocket", Socket);
  const r = await probe({ seedDefaultSession: false });
  patchSyncState(r, { sessions: new Map() });
  const { MachineSchema, RemoteSessionSchema } =
    await import("./gen/remoteagent/v1/relay_pb");
  const { toBinary } = await import("@bufbuild/protobuf");
  const keptRow = await r.sessionRow("kept", "from last time");
  const rawMachine = toBinary(
    MachineSchema,
    create(MachineSchema, {
      id: r.machine,
      online: true,
      meta: undefined,
    }),
  );
  const rawSession = toBinary(
    RemoteSessionSchema,
    create(RemoteSessionSchema, { ...keptRow, lastSeq: 4n }),
  );
  const mine = {
    deviceId: r.account.deviceId,
    server: r.account.server,
  };
  vi.spyOn(await import("./core/security-store-v4"), "loadLoginToken").mockImplementation(
    async (_server, member) => member === r.account.deviceId
      ? { token: "kept-token", expiresMs: Date.now() + 10 * 86_400_000 }
      : undefined,
  );
  const clearToken = vi.spyOn(await import("./core/security-store-v4"), "clearLoginToken").mockResolvedValue(undefined);
  (r as any).cache = {
    read: vi.fn(async () => []),
    readNewest: vi.fn(async () => []),
    readBefore: vi.fn(async () => []),
    append: vi.fn(async () => undefined),
    drop: vi.fn(async () => undefined),
    setSessionOpen: vi.fn(async () => undefined),
    putMachine: vi.fn(async () => undefined),
    putSession: vi.fn(async () => undefined),
    keepSessionOwner: vi.fn(async () => undefined),
    putPrefs: vi.fn(async () => undefined),
    unlistSession: vi.fn(async () => undefined),
    removeSession: vi.fn(async () => undefined),
    dropMachineEventCaches: vi.fn(async () => undefined),
    removeMachine: vi.fn(async () => undefined),
    readBootstrap: vi.fn(async (acct: { deviceId: string; server: string }) =>
      acct.deviceId === mine.deviceId && acct.server === mine.server
        ? { machines: [rawMachine], sessions: [rawSession] }
        : { machines: [], sessions: [] },
    ),
    trim: vi.fn(async () => undefined),
    get: vi.fn(async () => undefined),
    set: vi.fn(async () => undefined),
  };
  const login = vi.fn(async () => ({ token: "fresh-token", expiresMs: BigInt(Date.now() + 7 * 86_400_000) }));
  (r as unknown as { api: object }).api = { login };
  let notified = 0;
  r.subscribe(() => notified++);
  r.start();
  const host = getCoreHost(r);
  await Promise.all([
    Socket.waitFor(() => Socket.all.length === 1),
    waitForScreen(host, ScreenTarget.SESSION, () => renderText(host.viewSession("kept").header?.title) === "from last time"),
  ]);
  // Shown before the server has said anything, without logging in.
  expect(login).not.toHaveBeenCalled();
  expect(host.viewSettings().machines.find((m) => m.machineId === r.machine)?.online).toBe(false);
  expect(host.viewConnection().liveLoaded).toBe(false);
  expect((r as any).token).toBe("kept-token");
  // A handshake the network dropped keeps the token.
  Socket.all[0].closedBy(1006);
  // Token reuse is independent of the backoff duration (covered separately).
  // The foreground request now honors the same bounded jitter as other hints.
  host.reconnectNow();
  await Socket.waitFor(() => Socket.all.length === 2);
  expect((r as any).token).toBe("kept-token");
  expect(login).not.toHaveBeenCalled();
  // The server turning the token away is followed by a login.
  Socket.all[1].closedBy(1008);
  expect((r as any).token).toBe("");
  await (r as any).tokenWrites;
  expect(clearToken).toHaveBeenCalledOnce();
  r.stop();
  // Another account's leftovers are not used.
  const other = await probe();
  (other as any).cache = (r as any).cache;
  const otherLoginCalled = deferred<void>();
  const otherLogin = vi.fn(async () => {
    otherLoginCalled.resolve();
    return { token: "other-tok", expiresMs: BigInt(Date.now() + 7 * 86_400_000) };
  });
  (other as unknown as { api: object }).api = { login: otherLogin };
  patchSyncState(other, { sessions: new Map() });
  other.start();
  await otherLoginCalled.promise;
  expect(otherLogin).toHaveBeenCalled();
  expect(other.sessions.size).toBe(0);
  other.stop();
});
