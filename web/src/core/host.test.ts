// @vitest-environment happy-dom

import { create, toBinary } from "@bufbuild/protobuf";
import { afterEach, expect, test, vi } from "vitest";
import {
  CacheBootstrapLoadedEventSchema,
  CacheEventsLoadedEventSchema,
  CacheWriteEffectSchema,
  CommandOutcomeEventSchema,
  EventSchema,
  NavigateRoute,
  OutcomeSource,
  ScreenTarget,
  type CacheWriteEffect,
  type DispatchCommandEffect,
  type Effect,
  type SecurityEffect,
  type TransportEffect,
} from "../gen/remoteagent/core/v1/app_pb";
import {
  RelayRpcMethod,
  RelayRpcResultEventSchema,
  type RelayRpcEffect,
} from "../gen/remoteagent/core/v1/relay_pipe_pb";
import {
  DemoDeviceSchema,
  DemoMachineSchema,
  DemoSecuritySchema,
  DemoSessionSchema,
  SecurityStorageOp,
  SecurityStorageResultEventSchema,
  SeedDemoWorldEventSchema,
} from "../gen/remoteagent/core/v1/security_pb";
import { ConnState } from "../gen/remoteagent/core/v1/home_view_pb";
import { Agent, SessionStatus } from "../gen/remoteagent/v1/event_pb";
import { SessionSchema } from "../gen/remoteagent/v1/local_pb";
import { DeviceKind, ListMachinesResponseSchema, MachineSchema } from "../gen/remoteagent/v1/relay_pb";
import { MachineMetaSchema } from "../gen/remoteagent/v1/remote_pb";
import { PEER_PROTOCOL_VERSION } from "../protocol";
import { localeStore } from "../i18n";
import { CoreHost, getCoreHost, type CoreExecutor, type StreamLegCallbacks } from "./host";
import { readyStreamFrame, SyntheticRemote } from "../test/remote-fixture";
import { deferred, waitForScreen } from "../test/wait";

const hosts: CoreHost[] = [];

afterEach(() => {
  while (hosts.length) hosts.pop()!.dispose();
  localeStore.overrideForTesting(undefined);
  vi.useRealTimers();
  vi.restoreAllMocks();
});

async function flushPromises(): Promise<void> {
  for (let i = 0; i < 8; i++) await Promise.resolve();
}

function makeExecutor(
  overrides: Partial<CoreExecutor> = {},
  getHost?: () => CoreHost | undefined,
): CoreExecutor & {
  streamLegs: Map<bigint, StreamLegCallbacks>;
  rpcMethods: RelayRpcMethod[];
  writeOrder: string[];
} {
  const streamLegs = new Map<bigint, StreamLegCallbacks>();
  const rpcMethods: RelayRpcMethod[] = [];
  const writeOrder: string[] = [];

  return {
    streamLegs,
    rpcMethods,
    writeOrder,
    openStreamLeg(legId, _token, callbacks) {
      streamLegs.set(legId, callbacks);
      callbacks.onRawFrame(legId, readyStreamFrame());
    },
    closeStreamLeg(legId) {
      streamLegs.delete(legId);
    },
    async readBootstrapCache(opId) {
      return create(CacheBootstrapLoadedEventSchema, {
        opId,
        homeScopeToken: "all",
        scopeHmacKey: new Uint8Array(32).fill(7),
      });
    },
    async readEventsCache(opId, sessionId) {
      return create(CacheEventsLoadedEventSchema, { opId, sessionId });
    },
    prepareCacheWrite(eff: CacheWriteEffect) {
      return async () => {
        writeOrder.push(eff.kind.case ?? "unknown");
      };
    },
    async writeCache(eff: CacheWriteEffect) {
      writeOrder.push(eff.kind.case ?? "unknown");
    },
    async deleteCache() {},
    relayRpc(eff: RelayRpcEffect) {
      rpcMethods.push(eff.method);
      queueMicrotask(() => {
        getHost?.()?.dispatch(
          create(EventSchema, {
            domain: { case: "transport", value: { event: {
              case: "relayRpcResult",
              value: create(RelayRpcResultEventSchema, { opId: eff.opId }),
            } } },
          }),
        );
      });
    },
    async executeCommandAttempt(eff: DispatchCommandEffect) {
      return create(CommandOutcomeEventSchema, {
        requestId: eff.requestId,
        attemptId: eff.attemptId,
        source: OutcomeSource.DAEMON,
      });
    },
    ...overrides,
  };
}

test("CoreHost boots real WASM core, hydrates HomeViewModel, and uses persistent HMAC key", async () => {
  const effects: Effect[] = [];
  let host!: CoreHost;
  const exec = makeExecutor({}, () => host);
  host = new CoreHost(undefined, {
    executor: exec,
    onEffect: (e) => effects.push(e),
  });
  hosts.push(host);

  const onHome = vi.fn();
  const unsub = host.subscribe(ScreenTarget.HOME, onHome);
  try {
    host.dispatch(
      create(EventSchema, {
        domain: { case: "security", value: { event: {
          case: "seedDemoWorld",
          value: create(SeedDemoWorldEventSchema, {
            clearDirectReports: true,
            machines: [
              create(DemoMachineSchema, {
                machineId: "m1",
                online: true,
                rawMeta: toBinary(
                  MachineMetaSchema,
                  create(MachineMetaSchema, { hostname: "MacBook", protocolVersion: PEER_PROTOCOL_VERSION }),
                ),
              }),
            ],
            sessions: [
              create(DemoSessionSchema, {
                sessionId: "s1",
                machineId: "m1",
                lastSeq: 1n,
                updatedMs: 1_700_000_000_000n,
                rawMeta: toBinary(
                  SessionSchema,
                  create(SessionSchema, {
                    id: "s1",
                    cwd: "/Users/me/app",
                    title: "Fix tests",
                    status: SessionStatus.RUNNING,
                    agent: Agent.CLAUDE,
                  }),
                ),
              }),
            ],
            devices: [
              create(DemoDeviceSchema, { deviceId: "dev-client", kind: DeviceKind.CLIENT }),
              create(DemoDeviceSchema, { deviceId: "m1", kind: DeviceKind.MACHINE }),
            ],
            security: create(DemoSecuritySchema, {
              isMember: true,
              selfDeviceId: "dev-client",
              authorityDeviceId: "dev-client",
              trustedMachineIds: ["m1"],
              trustedClientIds: ["dev-client"],
              headEpoch: 1n,
            }),
          }),
        } } },
      }),
    );
    host.start();
    await flushPromises();
    await flushPromises();

    // Demo mode does not emit RelayRpcEffect, CacheReadEffect, or OpenStreamEffect.
    expect(exec.rpcMethods).toEqual([]);
    expect(exec.streamLegs.size).toBe(0);

    const home = host.viewHome();
    expect(home.connection?.state).toBe(ConnState.CONNECTED);
    expect(home.running.map((r) => r.sessionId)).toEqual(["s1"]);
    expect(onHome).toHaveBeenCalled();

    const conn = host.viewConnection();
    expect(conn.connected).toBe(true);
    expect(conn.liveLoaded).toBe(true);
    expect(conn.removed).toBe(false);
  } finally {
    unsub();
  }
});

function makeAuthedExecutor(
  overrides: Partial<CoreExecutor> = {},
  getHost?: () => CoreHost | undefined,
) {
  let failChallenge!: (err: Error) => void;
  const unexpectedChallenge = new Promise<never>((_resolve, reject) => {
    failChallenge = reject;
  });
  unexpectedChallenge.catch(() => {});
  const base = makeExecutor(
    {
      securityConfig() {
        return { server: "https://ra.example.com", deviceId: "dev-test", account: "acct-test" };
      },
      securityEffect(eff: SecurityEffect["effect"] | TransportEffect["effect"]) {
        if (eff.case === "securityStorage" && eff.value.op === SecurityStorageOp.READ_BOOTSTRAP) {
          const opId = eff.value.opId;
          queueMicrotask(() => {
            getHost?.()?.dispatchSecurity({
              case: "securityStorageResult",
              value: create(SecurityStorageResultEventSchema, {
                opId,
                found: true,
                loginToken: "synthetic-token",
                loginTokenExpiresMs: BigInt(Date.now() + 7 * 86_400_000),
              }),
            });
          });
        }
      },
      ...overrides,
    },
    getHost,
  );
  const delegateRelayRpc = base.relayRpc;
  base.relayRpc = (eff: RelayRpcEffect) => {
    if (eff.method === RelayRpcMethod.GET_CHALLENGE) {
      const err = new Error(
        `makeAuthedExecutor received unexpected GET_CHALLENGE (opId=${eff.opId}); cached login token was rejected or expired`,
      );
      failChallenge(err);
      throw err;
    }
    delegateRelayRpc?.(eff);
  };
  return Object.assign(base, { unexpectedChallenge });
}

test("CoreHost serializes prepared cache writes in effect order and releases unused event refs", async () => {
  const order: string[] = [];
  let releaseFirst!: () => void;
  const firstGate = new Promise<void>((r) => {
    releaseFirst = r;
  });
  let markFirstStarted!: () => void;
  const firstStarted = new Promise<void>((r) => {
    markFirstStarted = r;
  });
  let markSecondEnded!: () => void;
  const secondEnded = new Promise<void>((r) => {
    markSecondEnded = r;
  });

  let callCount = 0;
  let endCount = 0;
  let host!: CoreHost;
  const exec = makeAuthedExecutor(
    {
      relayRpc(eff: RelayRpcEffect) {
        if (eff.method === RelayRpcMethod.LIST_MACHINES) {
          const responseBytes = toBinary(
            ListMachinesResponseSchema,
            create(ListMachinesResponseSchema, {
              machines: [
                create(MachineSchema, { id: "m1", online: true, lastSeenMs: 1n }),
                create(MachineSchema, { id: "m2", online: true, lastSeenMs: 2n }),
              ],
            }),
          );
          queueMicrotask(() => {
            host.dispatchTransport({
              case: "relayRpcResult",
              value: create(RelayRpcResultEventSchema, { opId: eff.opId, responseBytes }),
            });
          });
          return;
        }
        queueMicrotask(() => {
          host.dispatchTransport({
            case: "relayRpcResult",
            value: create(RelayRpcResultEventSchema, { opId: eff.opId }),
          });
        });
      },
      prepareCacheWrite(eff: CacheWriteEffect) {
        const idx = ++callCount;
        const label = `${idx}:${eff.kind.case}`;
        return async () => {
          order.push(`start:${label}`);
          if (idx === 1) {
            markFirstStarted();
            await firstGate;
          }
          order.push(`end:${label}`);
          if (++endCount === 2) markSecondEnded();
        };
      },
    },
    () => host,
  );
  host = new CoreHost(undefined, { executor: exec });
  hosts.push(host);
  host.start();
  await Promise.race([firstStarted, exec.unexpectedChallenge]);

  // At least two cache writes occurred (m1/m2); verify strict FIFO serialization.
  expect(order[0]).toMatch(/^start:1:/);
  expect(order.filter((x) => x.startsWith("start:2:"))).toEqual([]);
  releaseFirst();
  await secondEnded;

  const startIndices = order
    .map((x, i) => ({ x, i }))
    .filter((e) => e.x.startsWith("start:"))
    .map((e) => e.i);
  const endIndices = order
    .map((x, i) => ({ x, i }))
    .filter((e) => e.x.startsWith("end:"))
    .map((e) => e.i);
  expect(startIndices.length).toBeGreaterThanOrEqual(2);
  expect(endIndices[0]).toBeLessThan(startIndices[1]);
});

test("CoreHost honors fake timers for clock ticks and cleans up on dispose without hanging", async () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
  let host!: CoreHost;
  const exec = makeExecutor({}, () => host);
  host = new CoreHost(undefined, { executor: exec });
  hosts.push(host);

  let clockTicks = 0;
  const origDispatchLifecycle = host.dispatchLifecycle.bind(host);
  vi.spyOn(host, "dispatchLifecycle").mockImplementation((ev, onProcessed) => {
    if (ev.case === "clockUpdated") clockTicks++;
    return origDispatchLifecycle(ev, onProcessed);
  });

  host.start();
  // Flush microtasks under fake timers.
  await vi.advanceTimersByTimeAsync(1);
  const ticksBeforeInterval = clockTicks;
  // Advance 61s to trigger the 60s clock tick interval and timer checks.
  await vi.advanceTimersByTimeAsync(61_000);
  expect(clockTicks).toBeGreaterThan(ticksBeforeInterval);
  const ticksAtDispose = clockTicks;
  host.dispose();
  // Advancing further after dispose must not throw or run stray work.
  await vi.advanceTimersByTimeAsync(120_000);
  expect(clockTicks).toBe(ticksAtDispose);
});

test("warmLocalCache hydrates bootstrap cache before start without re-reading IndexedDB on start", async () => {
  const exec = makeExecutor();
  let bootReads = 0;
  exec.readBootstrapCache = async (opId) => {
    bootReads++;
    return create(CacheBootstrapLoadedEventSchema, {
      opId,
      homeScopeToken: "all",
      scopeHmacKey: new Uint8Array(32).fill(7),
      rawMachines: [toBinary(MachineSchema, create(MachineSchema, { id: "m-cached", online: true }))],
    });
  };
  const host = new CoreHost(undefined, { executor: exec });
  hosts.push(host);

  await host.warmLocalCache("settings");
  expect(host.viewSettings().machines.map((m) => m.machineId)).toEqual(["m-cached"]);
  expect(bootReads).toBe(1);

  host.start();
  await Promise.resolve();
  expect(bootReads).toBe(1);
});

test("warmLocalCache uses timeout guard when cache read stalls without blocking mount", async () => {
  const exec = makeExecutor();
  exec.readBootstrapCache = () => new Promise(() => {});
  const host = new CoreHost(undefined, { executor: exec });
  hosts.push(host);

  let seenTimeout = 0;
  await host.warmLocalCache("settings", async (_work, ms) => {
    seenTimeout = ms;
    return undefined;
  });
  expect(seenTimeout).toBe(CoreHost.WARM_BOOTSTRAP_CACHE_TIMEOUT_MS);
  expect(host.viewSettings().machines).toEqual([]);
});

test("CoreHost dispatches LocaleChangedEvent on init and locale changes and unsubscribes on dispose", () => {
  const rendered: ScreenTarget[][] = [];
  localeStore.overrideForTesting("zh-CN");
  const host = new CoreHost(undefined, {
    executor: makeExecutor(),
    onEffect: (e) => {
      if (e.domain.case === "lifecycle" && e.domain.value.effect.case === "render") {
        rendered.push([...e.domain.value.effect.value.screens]);
      }
    },
  });
  hosts.push(host);
  rendered.length = 0;

  localeStore.overrideForTesting("en");
  expect(rendered.some((targets) => targets.includes(ScreenTarget.USAGE) && targets.includes(ScreenTarget.MACHINE_STATUS))).toBe(true);

  rendered.length = 0;
  host.dispose();
  localeStore.overrideForTesting("zh-CN");
  expect(rendered).toEqual([]);
});

test("cold-start networkChanged does not forge a signature or tear down the initial Ready stream on first real observation (audit #3)", async () => {
  const closedLegs: bigint[] = [];
  const openedLegs: bigint[] = [];
  let markOpened!: () => void;
  const firstLegOpened = new Promise<void>((r) => {
    markOpened = r;
  });
  let markClosed!: () => void;
  const firstLegClosed = new Promise<void>((r) => {
    markClosed = r;
  });
  let host!: CoreHost;
  const exec = makeAuthedExecutor(
    {
      openStreamLeg(legId, _token, cb) {
        openedLegs.push(legId);
        cb.onRawFrame(legId, readyStreamFrame());
        if (openedLegs.length === 1) markOpened();
      },
      closeStreamLeg(legId) {
        closedLegs.push(legId);
        if (closedLegs.length === 1) markClosed();
      },
    },
    () => host,
  );
  host = new CoreHost(undefined, { executor: exec });
  hosts.push(host);

  host.start();
  await Promise.race([firstLegOpened, exec.unexpectedChallenge]);
  expect(openedLegs).toHaveLength(1);
  expect(closedLegs).toEqual([]);

  // First real browser network observation after start() must only record the baseline.
  host.setNetwork(true, JSON.stringify([true, ""]));
  await flushPromises();
  expect(closedLegs).toEqual([]);
  expect(openedLegs).toHaveLength(1);

  // Calling setNetwork without a real signature must not fabricate "true" and trigger sigChanged.
  host.setNetwork(true);
  await flushPromises();
  expect(closedLegs).toEqual([]);
  expect(openedLegs).toHaveLength(1);

  // A subsequent genuine signature change must still retire the old stream leg.
  host.setNetwork(true, JSON.stringify([true, "wifi"]));
  await firstLegClosed;
  expect(closedLegs).toEqual([openedLegs[0]]);
});

test("viewSession + viewSessionHeader computes core.view(SESSION) at most once per SESSION version bump", async () => {
  let host!: CoreHost;
  const exec = makeExecutor({}, () => host);
  host = new CoreHost(undefined, { executor: exec });
  hosts.push(host);
  host.dispatch(
    create(EventSchema, {
      domain: { case: "security", value: { event: {
        case: "seedDemoWorld",
        value: create(SeedDemoWorldEventSchema, {
          clearDirectReports: true,
          machines: [
            create(DemoMachineSchema, {
              machineId: "m1",
              online: true,
              rawMeta: toBinary(
                MachineMetaSchema,
                create(MachineMetaSchema, { hostname: "MacBook", protocolVersion: PEER_PROTOCOL_VERSION }),
              ),
            }),
          ],
          sessions: [
            create(DemoSessionSchema, {
              sessionId: "s1",
              machineId: "m1",
              lastSeq: 1n,
              updatedMs: 1_700_000_000_000n,
              rawMeta: toBinary(
                SessionSchema,
                create(SessionSchema, {
                  id: "s1",
                  cwd: "/Users/me/app",
                  title: "Fix tests",
                  status: SessionStatus.RUNNING,
                  agent: Agent.CLAUDE,
                }),
              ),
            }),
          ],
          security: create(DemoSecuritySchema, {
            isMember: true,
            selfDeviceId: "dev-client",
            authorityDeviceId: "dev-client",
            trustedMachineIds: ["m1"],
            trustedClientIds: ["dev-client"],
            headEpoch: 1n,
          }),
        }),
      } } },
    }),
  );
  host.start();
  await flushPromises();
  await flushPromises();

  const core = (host as unknown as { core: { view(req: Uint8Array): Uint8Array } }).core;
  const viewSpy = vi.spyOn(core, "view");

  // Single SESSION version: SessionPage computes full viewSession(sid, opts), then
  // any sibling/child reading viewSessionHeader(sid) MUST hit the per-version cache (0 extra boundary calls).
  const vm1 = host.viewSession("s1", { limit: 80 });
  const hdr1 = host.viewSessionHeader("s1");
  const vm1Again = host.viewSession("s1", { limit: 80 });
  expect(hdr1?.found).toBe(true);
  expect(vm1Again).toBe(vm1);
  expect(viewSpy).toHaveBeenCalledTimes(1);

  // Trigger a new SESSION version bump via sessionOpen -> exactly one fresh core.view call.
  viewSpy.mockClear();
  host.sessionOpen("s1", false);
  const vm2 = host.viewSession("s1", { limit: 80 });
  const hdr2 = host.viewSessionHeader("s1");
  expect(hdr2).toBe(vm2.header);
  expect(viewSpy).toHaveBeenCalledTimes(1);
});

test("viewSession invalidates cached not-found result when HOME renders before watchSession", async () => {
  const r = await SyntheticRemote.create({ seedDefaultSession: false });
  try {
    const row = await r.sessionRow("s");
    let releaseSessions!: () => void;
    const sessionsDeferred = new Promise<{ sessions: typeof row[] }>((resolve) => {
      releaseSessions = () => resolve({ sessions: [row] });
    });
    (r as unknown as { api: object }).api = {
      listMachines: async () => ({ machines: [] }),
      listRemoteSessions: () => sessionsDeferred,
      listDevices: async () => ({ devices: [] }),
      getAccountPrefs: async () => ({}),
    };
    (r as unknown as { openStreamLeg: (legId: bigint, t: string, cb: StreamLegCallbacks) => void }).openStreamLeg = (
      legId,
      _t,
      cb,
    ) => cb.onRawFrame(legId, readyStreamFrame());

    const host = getCoreHost(r);
    r.start();
    await waitForScreen(host, ScreenTarget.CONNECTION, () => host.viewConnection().connected);

    // Reading viewSession before watchSession/sessionOpen while listRemoteSessions is still
    // in flight caches found=false. Core directly emits SCREEN_TARGET_SESSION when the
    // session directory updates, invalidating the cached entry without shell fan-out guesses.
    expect(host.viewSession("s").header?.found).toBe(false);

    releaseSessions();
    await waitForScreen(host, ScreenTarget.SESSION, () => host.viewSession("s").header?.found === true);
  } finally {
    await r.dispose();
  }
});

test("flushRenders skips unsubscribed/uncached settings targets and unrelated watched-session fanout", async () => {
  let host!: CoreHost;
  const exec = makeExecutor({}, () => host);
  host = new CoreHost(undefined, { executor: exec });
  hosts.push(host);
  host.dispatch(
    create(EventSchema, {
      domain: { case: "security", value: { event: {
        case: "seedDemoWorld",
        value: create(SeedDemoWorldEventSchema, {
          clearDirectReports: true,
          machines: [
            create(DemoMachineSchema, {
              machineId: "m1",
              online: true,
              rawMeta: toBinary(
                MachineMetaSchema,
                create(MachineMetaSchema, { hostname: "MacBook", protocolVersion: PEER_PROTOCOL_VERSION }),
              ),
            }),
          ],
          sessions: [
            create(DemoSessionSchema, {
              sessionId: "s1",
              machineId: "m1",
              lastSeq: 1n,
              updatedMs: 1_700_000_000_000n,
              rawMeta: toBinary(
                SessionSchema,
                create(SessionSchema, {
                  id: "s1",
                  cwd: "/Users/me/app",
                  title: "Fix tests",
                  status: SessionStatus.RUNNING,
                  agent: Agent.CLAUDE,
                }),
              ),
            }),
          ],
          security: create(DemoSecuritySchema, {
            isMember: true,
            selfDeviceId: "dev-client",
            authorityDeviceId: "dev-client",
            trustedMachineIds: ["m1"],
            trustedClientIds: ["dev-client"],
            headEpoch: 1n,
          }),
        }),
      } } },
    }),
  );
  host.start();
  await flushPromises();
  await flushPromises();

  host.watchSession("s1");
  const onSession = vi.fn();
  const onSettings = vi.fn();
  const unsubSession = host.subscribe(ScreenTarget.SESSION, onSession);
  const unsubSettings = host.subscribe(ScreenTarget.SETTINGS, onSettings);
  try {
    // Baseline versions for unsubscribed/uncached settings targets.
    const quotaVerBefore = host.version(ScreenTarget.QUOTA);
    const usageVerBefore = host.version(ScreenTarget.USAGE);
    const diagVerBefore = host.version(ScreenTarget.DIRECT_DIAGNOSTICS);
    onSettings.mockClear();

    // HOME update: must not bump unsubscribed/uncached settings tabs.
    host.homeSetFilter("Fix");
    expect(host.version(ScreenTarget.QUOTA)).toBe(quotaVerBefore);
    expect(host.version(ScreenTarget.USAGE)).toBe(usageVerBefore);
    expect(host.version(ScreenTarget.DIRECT_DIAGNOSTICS)).toBe(diagVerBefore);

    // PROJECT-only search update: must not wake watched SESSION or SETTINGS.
    const sessionVerBefore = host.version(ScreenTarget.SESSION);
    onSession.mockClear();
    onSettings.mockClear();
    host.projectSetSearch("app");
    expect(host.version(ScreenTarget.SESSION)).toBe(sessionVerBefore);
    expect(onSession).not.toHaveBeenCalled();
    expect(onSettings).not.toHaveBeenCalled();

    // Simulated HOME-only render effect (without SESSION/SETTINGS in Core's RenderEffect):
    // CoreHost trusts Core's RenderEffect targets directly with zero shell-side fan-out.
    const dirtyTargets = (host as unknown as { dirtyTargets: Set<ScreenTarget>; flushRenders(): void });
    dirtyTargets.dirtyTargets.add(ScreenTarget.HOME);
    dirtyTargets.flushRenders();
    expect(host.version(ScreenTarget.SESSION)).toBe(sessionVerBefore);
    expect(onSession).not.toHaveBeenCalled();
    expect(onSettings).not.toHaveBeenCalled();
    expect(host.version(ScreenTarget.QUOTA)).toBe(quotaVerBefore);
    expect(host.version(ScreenTarget.USAGE)).toBe(usageVerBefore);
    expect(host.version(ScreenTarget.DIRECT_DIAGNOSTICS)).toBe(diagVerBefore);
  } finally {
    unsubSession();
    unsubSettings();
    host.unwatchSession("s1");
  }
});

test("HostTransportBridge reports LOCAL NotForwarded when dispatchCommand has no executeCommandAttempt hook", () => {
  const host = new CoreHost(undefined, {
    executor: {
      openStreamLeg() {},
      closeStreamLeg() {},
      async readBootstrapCache(opId) { return create(CacheBootstrapLoadedEventSchema, { opId }); },
      async readEventsCache(opId, sessionId) { return create(CacheEventsLoadedEventSchema, { opId, sessionId }); },
      async writeCache() {},
      async deleteCache() {},
    },
  });
  hosts.push(host);
  const dispatched: Array<string | undefined> = [];
  const outcomes: Array<{ requestId: string; attemptId: string; notForwarded: boolean; transportCode: string }> = [];
  const origDispatch = (host as unknown as { dispatchTransport(ev: { case?: string; value?: unknown }): void }).dispatchTransport.bind(host);
  vi.spyOn(host as unknown as { dispatchTransport(ev: { case?: string; value?: unknown }): void }, "dispatchTransport").mockImplementation((ev) => {
    dispatched.push(ev.case);
    if (ev.case === "commandOutcome" && ev.value) {
      const v = ev.value as { requestId: string; attemptId: string; notForwarded: boolean; transportCode: string };
      outcomes.push({ requestId: v.requestId, attemptId: v.attemptId, notForwarded: v.notForwarded, transportCode: v.transportCode });
    }
    origDispatch(ev);
  });
  const transport = (host as unknown as { transport: { handleEffect(eff: unknown): boolean } }).transport;
  transport.handleEffect({
    effect: {
      case: "dispatchCommand",
      value: { requestId: "req-missing-hook", attemptId: "att-1" },
    },
  });
  expect(dispatched).toContain("commandOutcome");
  expect(outcomes).toEqual([
    { requestId: "req-missing-hook", attemptId: "att-1", notForwarded: true, transportCode: "failed_precondition" },
  ]);
});

test("HostStorageBridge reports PushPrefsApplied(ok=false) when push_apply_op_id fires without a Remote", () => {
  localStorage.clear();
  const host = new CoreHost();
  hosts.push(host);
  host.syncBrowserPrefs();
  expect(host.viewSettings().notifications?.notifyAttention).toBe(false);

  host.setNotificationPref({ notifyAttention: true });
  // Without an attached Remote, HostStorageBridge must immediately report ok=false so Core rolls back.
  const notif = host.viewSettings().notifications;
  expect(notif?.notifyAttention).toBe(false);
  expect(notif?.pushState).toBe(4); // PUSH_REGISTRATION_STATE_FAILED
});

test("clearAccountCaches drains in-flight cache writes before wiping IndexedDB and skips queued writes (G8/G10 barrier)", async () => {
  const { IDBFactory, IDBKeyRange } = await import("fake-indexeddb");
  const { clearEventCache, eventCache } = await import("../eventcache");
  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);
  try {
    const cache = eventCache()!;
    const oldAcct = { deviceId: "old-dev", server: "https://example.com" };
    let releaseFirstWrite!: () => void;
    const firstWriteGate = new Promise<void>((resolve) => { releaseFirstWrite = resolve; });
    const trace: string[] = [];
    let queuedWriteExecuted = false;

    const exec = makeExecutor();
    let writeIdx = 0;
    const write1Started = deferred<void>();
    exec.prepareCacheWrite = (_eff: CacheWriteEffect) => {
      const idx = ++writeIdx;
      return async () => {
        trace.push(`write${idx}:start`);
        if (idx === 1) {
          write1Started.resolve();
          await firstWriteGate;
          // Simulate an in-flight write completing into IndexedDB while logout is waiting.
          await cache.putMachine("m-old", new Uint8Array([1, 2, 3]), oldAcct);
          await cache.append("s-old", [{ seq: 1n, raw: new Uint8Array([9, 9]) }]);
        } else {
          queuedWriteExecuted = true;
          await cache.putMachine("m-queued", new Uint8Array([4, 5, 6]), oldAcct);
        }
        trace.push(`write${idx}:end`);
      };
    };

    const host = new CoreHost(undefined, { executor: exec });
    hosts.push(host);
    const storage = (host as unknown as {
      storage: {
        handleStorageEffect(eff: unknown): boolean;
        handleSecurityEffect(eff: unknown): boolean;
      };
    }).storage;

    const clearedOps: bigint[] = [];
    const cleared77 = deferred<void>();
    const origDispatchSec = (host as unknown as { dispatchSecurity(ev: { case?: string; value?: unknown }): void }).dispatchSecurity.bind(host);
    vi.spyOn(host as unknown as { dispatchSecurity(ev: { case?: string; value?: unknown }): void }, "dispatchSecurity").mockImplementation((ev) => {
      if (ev.case === "accountCachesCleared" && ev.value) {
        const v = ev.value as { opId: bigint; error: string };
        expect(v.error).toBe("");
        clearedOps.push(v.opId);
        trace.push("cleared");
        if (v.opId === 77n) cleared77.resolve();
      }
      origDispatchSec(ev);
    });

    // Enqueue write #1 (in-flight, blocked on firstWriteGate) and write #2 (queued behind #1).
    storage.handleStorageEffect({
      effect: {
        case: "cacheWrite",
        value: create(CacheWriteEffectSchema, {
          kind: { case: "putMachine", value: { machineId: "m-old", raw: new Uint8Array([1]) } },
        }),
      },
    });
    storage.handleStorageEffect({
      effect: {
        case: "cacheWrite",
        value: create(CacheWriteEffectSchema, {
          kind: { case: "putMachine", value: { machineId: "m-queued", raw: new Uint8Array([2]) } },
        }),
      },
    });

    await write1Started.promise;
    expect(trace).toEqual(["write1:start"]);

    // Trigger logout ClearAccountCachesEffect while write #1 is still executing.
    storage.handleSecurityEffect({
      effect: {
        case: "clearAccountCaches",
        value: { opId: 77n, preserveServer: "" },
      },
    });

    // Flush microtasks: clearAccountCaches MUST wait for write #1 and NOT complete early.
    await Promise.resolve();
    await Promise.resolve();
    expect(clearedOps).toEqual([]);

    // Release write #1: it finishes writing, write #2 is dropped by epoch barrier, then DB is wiped.
    releaseFirstWrite();
    await cleared77.promise;
    expect(clearedOps).toEqual([77n]);

    expect(trace).toEqual(["write1:start", "write1:end", "cleared"]);
    expect(queuedWriteExecuted).toBe(false);

    // Verify zero resurrection: reading IndexedDB after clearAccountCaches returns completely empty.
    const boot = await cache.readBootstrap(oldAcct);
    expect(boot.machines).toEqual([]);
    expect(boot.sessions).toEqual([]);
    expect(await cache.read("s-old")).toEqual([]);
  } finally {
    await clearEventCache();
    vi.unstubAllGlobals();
  }
});

test("HostStorageBridge serializes cache reads and writes in strict FIFO order without overlap", async () => {
  const order: string[] = [];
  let releaseWrite1!: () => void;
  let releaseRead1!: () => void;
  const write1Gate = new Promise<void>((resolve) => { releaseWrite1 = resolve; });
  const read1Gate = new Promise<void>((resolve) => { releaseRead1 = resolve; });

  const exec = makeExecutor();
  let writeSeq = 0;
  const write1Started = deferred<void>();
  const read1Started = deferred<void>();
  const write2Ended = deferred<void>();
  exec.prepareCacheWrite = () => {
    const idx = ++writeSeq;
    return async () => {
      order.push(`write${idx}:start`);
      if (idx === 1) {
        write1Started.resolve();
        await write1Gate;
      }
      order.push(`write${idx}:end`);
      if (idx === 2) write2Ended.resolve();
    };
  };
  exec.readEventsCache = async (opId, sessionId) => {
    order.push("read1:start");
    read1Started.resolve();
    await read1Gate;
    order.push("read1:end");
    return create(CacheEventsLoadedEventSchema, { opId, sessionId });
  };

  const host = new CoreHost(undefined, { executor: exec });
  hosts.push(host);
  const storage = (host as unknown as {
    storage: { handleStorageEffect(eff: unknown): boolean };
  }).storage;

  const emitWrite = () =>
    storage.handleStorageEffect({
      effect: {
        case: "cacheWrite",
        value: create(CacheWriteEffectSchema, {
          kind: { case: "putMachine", value: { machineId: "m1", raw: new Uint8Array([1]) } },
        }),
      },
    });

  emitWrite();
  storage.handleStorageEffect({
    effect: {
      case: "cacheRead",
      value: { kind: { case: "events", value: { opId: 1n, sessionId: "s1", newest: true, afterSeq: 0n, limit: 128, includeSnapshot: false, beforeSeq: 0n } } },
    },
  });
  emitWrite();

  await write1Started.promise;
  expect(order).toEqual(["write1:start"]);
  releaseWrite1();
  await read1Started.promise;
  expect(order).toEqual(["write1:start", "write1:end", "read1:start"]);
  // write2 must NOT start while read1 is still in flight.
  await Promise.resolve();
  expect(order).toEqual(["write1:start", "write1:end", "read1:start"]);
  releaseRead1();
  await write2Ended.promise;
  expect(order).toEqual(["write1:start", "write1:end", "read1:start", "read1:end", "write2:start", "write2:end"]);
});

test("HostStorageBridge never leaves Core hanging when drainAndClearEventCache bumps epoch across bootstrap, events, or schedule reads", async () => {
  let releaseWrite!: () => void;
  const writeGate = new Promise<void>((resolve) => { releaseWrite = resolve; });
  const bootReads: bigint[] = [];

  const exec = makeExecutor();
  exec.readBootstrapCache = async (opId) => {
    bootReads.push(opId);
    return create(CacheBootstrapLoadedEventSchema, { opId });
  };
  exec.prepareCacheWrite = () => async () => { await writeGate; };
  exec.readScheduleCache = async (opId, machineId) => {
    const { ScheduleCacheLoadedEventSchema } = await import("../gen/remoteagent/core/v1/schedules_view_pb");
    return create(ScheduleCacheLoadedEventSchema, { opId, machineId });
  };

  const host = new CoreHost(undefined, { executor: exec });
  hosts.push(host);
  const storage = (host as unknown as {
    storage: {
      ensureSecurityBootstrapped(): Promise<void>;
      drainAndClearEventCache(): Promise<void>;
      handleStorageEffect(eff: unknown): boolean;
    };
  }).storage;

  const bootEvents: bigint[] = [];
  const evLoaded: Array<{ opId: bigint; sessionId: string }> = [];
  const schedLoaded: Array<{ opId: bigint; machineId: string }> = [];
  const boot101 = deferred<void>();
  const ev202 = deferred<void>();
  const sched303 = deferred<void>();
  const origLife = (host as unknown as { dispatchLifecycle(ev: { case?: string; value?: unknown }): void }).dispatchLifecycle.bind(host);
  vi.spyOn(host as unknown as { dispatchLifecycle(ev: { case?: string; value?: unknown }): void }, "dispatchLifecycle").mockImplementation((ev) => {
    if (ev.case === "cacheBootstrapLoaded" && ev.value) {
      const id = (ev.value as { opId: bigint }).opId;
      bootEvents.push(id);
      if (id === 101n) boot101.resolve();
    }
    if (ev.case === "cacheEventsLoaded" && ev.value) {
      const v = ev.value as { opId: bigint; sessionId: string };
      evLoaded.push({ opId: v.opId, sessionId: v.sessionId });
      if (v.opId === 202n) ev202.resolve();
    }
    origLife(ev);
  });
  const origSched = (host as unknown as { dispatchSchedules(ev: { case?: string; value?: unknown }): void }).dispatchSchedules.bind(host);
  vi.spyOn(host as unknown as { dispatchSchedules(ev: { case?: string; value?: unknown }): void }, "dispatchSchedules").mockImplementation((ev) => {
    if (ev.case === "scheduleCacheLoaded" && ev.value) {
      const v = ev.value as { opId: bigint; machineId: string };
      schedLoaded.push({ opId: v.opId, machineId: v.machineId });
      if (v.opId === 303n) sched303.resolve();
    }
    origSched(ev);
  });

  // Scenario A: ensureSecurityBootstrapped triggers a legacy v3 clear (bumping cacheEpoch)
  // before the bootstrap read enters cacheQueue. Bootstrap must still re-read & reply.
  vi.spyOn(storage, "ensureSecurityBootstrapped").mockImplementationOnce(async () => {
    await storage.drainAndClearEventCache();
  });
  storage.handleStorageEffect({
    effect: { case: "cacheRead", value: { kind: { case: "bootstrap", value: { opId: 101n } } } },
  });
  await boot101.promise;
  expect(bootEvents).toEqual([101n]);
  expect(bootReads).toEqual([101n]);

  // Scenario B: cacheRead(events) and scheduleReadCache are queued behind an in-flight write,
  // then drainAndClearEventCache bumps cacheEpoch. Both skipped reads MUST reply to Core.
  storage.handleStorageEffect({
    effect: {
      case: "cacheWrite",
      value: create(CacheWriteEffectSchema, {
        kind: { case: "putMachine", value: { machineId: "m1", raw: new Uint8Array([1]) } },
      }),
    },
  });
  storage.handleStorageEffect({
    effect: {
      case: "cacheRead",
      value: { kind: { case: "events", value: { opId: 202n, sessionId: "s-hang", newest: true, afterSeq: 0n, limit: 128, includeSnapshot: false, beforeSeq: 0n } } },
    },
  });
  storage.handleStorageEffect({
    effect: { case: "scheduleReadCache", value: { opId: 303n, machineId: "m-hang" } },
  });

  const clearDone = storage.drainAndClearEventCache();
  releaseWrite();
  await clearDone;

  await Promise.all([ev202.promise, sched303.promise]);
  expect(evLoaded).toEqual([{ opId: 202n, sessionId: "s-hang" }]);
  expect(schedLoaded).toEqual([{ opId: 303n, machineId: "m-hang" }]);
});

test("CoreHost.dispose clears module-level openSessions so disposed hosts never pin sessions against eviction", async () => {
  const { IDBFactory, IDBKeyRange } = await import("fake-indexeddb");
  const { CACHE_DB_VERSION, clearEventCache, eventCache } = await import("../eventcache");
  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);
  try {
    const cache = eventCache()!;
    await cache.append("s-leak", [{ seq: 1n, raw: new Uint8Array([1, 2, 3]) }]);
    await cache.setSessionOpen("s-leak", true);

    const db = await new Promise<IDBDatabase>((resolve, reject) => {
      const req = indexedDB.open("remote-agent-events", CACHE_DB_VERSION);
      req.onsuccess = () => resolve(req.result);
      req.onerror = () => reject(req.error);
    });
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction("usage", "readwrite");
      tx.objectStore("usage").put({ bytes: 260 * 1024 * 1024, usedAt: 1 }, "s-leak");
      tx.oncomplete = () => resolve();
      tx.onerror = () => reject(tx.error);
    });
    db.close();

    // While open, trim must protect s-leak.
    await cache.trim();
    expect(await cache.read("s-leak")).toHaveLength(1);

    // Disposing CoreHost must clear module-level openSessions so trim can evict s-leak.
    const host = new CoreHost();
    host.dispose();
    await cache.trim();
    expect(await cache.read("s-leak")).toEqual([]);
  } finally {
    await clearEventCache();
    vi.unstubAllGlobals();
  }
});

test("SecurityStoreV4 CLEAR_ALL blocks stale old-account cache writes before ClearAccountCachesEffect drains and wipes until a new account starts", async () => {
  const { IDBFactory, IDBKeyRange } = await import("fake-indexeddb");
  const { clearEventCache, eventCache } = await import("../eventcache");
  const { SecurityStoreV4 } = await import("./security-store-v4");
  const { SecurityStorageEffectSchema, SecurityStorageOp } = await import("../gen/remoteagent/core/v1/security_pb");
  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);
  try {
    const cache = eventCache()!;
    const oldAcct = { deviceId: "old-dev", server: "https://example.com" };
    const newAcct = { deviceId: "new-dev", server: "https://example.com" };
    let releaseFirst!: () => void;
    const firstGate = new Promise<void>((resolve) => { releaseFirst = resolve; });
    const trace: string[] = [];

    const exec = makeExecutor();
    let idx = 0;
    const write1Started = deferred<void>();
    const newWriteDone = deferred<void>();
    exec.prepareCacheWrite = (eff: CacheWriteEffect) => {
      const n = ++idx;
      return async () => {
        trace.push(`write${n}:start`);
        if (n === 1) {
          write1Started.resolve();
          await firstGate;
          await cache.putMachine("m-old", new Uint8Array([1, 2]), oldAcct);
        } else if (eff.kind.case === "putMachine") {
          const acct = eff.kind.value.machineId === "m-new" ? newAcct : oldAcct;
          await cache.putMachine(eff.kind.value.machineId, eff.kind.value.raw, acct);
          if (eff.kind.value.machineId === "m-new") newWriteDone.resolve();
        }
        trace.push(`write${n}:end`);
      };
    };

    const host = new CoreHost(undefined, { executor: exec });
    hosts.push(host);
    const storage = (host as unknown as {
      storage: {
        handleStorageEffect(eff: unknown): boolean;
        handleSecurityEffect(eff: unknown): boolean;
      };
    }).storage;

    const clearedOps: bigint[] = [];
    const cleared10 = deferred<void>();
    const origDispatchSec = (host as unknown as { dispatchSecurity(ev: { case?: string; value?: unknown }): void }).dispatchSecurity.bind(host);
    vi.spyOn(host as unknown as { dispatchSecurity(ev: { case?: string; value?: unknown }): void }, "dispatchSecurity").mockImplementation((ev) => {
      if (ev.case === "accountCachesCleared" && ev.value) {
        const opId = (ev.value as { opId: bigint }).opId;
        clearedOps.push(opId);
        if (opId === 10n) cleared10.resolve();
      }
      origDispatchSec(ev);
    });

    // Enqueue in-flight write #1 for old account.
    storage.handleStorageEffect({
      effect: {
        case: "cacheWrite",
        value: create(CacheWriteEffectSchema, {
          kind: { case: "putMachine", value: { machineId: "m-old", raw: new Uint8Array([1]) } },
        }),
      },
    });
    await write1Started.promise;
    expect(trace).toEqual(["write1:start"]);

    // Run SecurityStoreV4 CLEAR_ALL before ClearAccountCachesEffect arrives:
    // CLEAR_ALL resolves after wiping security storage and activates the write barrier.
    const store = new SecurityStoreV4();
    await store.executeStorage(
      create(SecurityStorageEffectSchema, { opId: 1n, op: SecurityStorageOp.CLEAR_ALL }),
    );

    // A stray old-account write arriving after CLEAR_ALL (before ClearAccountCachesEffect / new account)
    // must be dropped and NEVER resurrect old data in IndexedDB.
    storage.handleStorageEffect({
      effect: {
        case: "cacheWrite",
        value: create(CacheWriteEffectSchema, {
          kind: { case: "putMachine", value: { machineId: "m-resurrected", raw: new Uint8Array([9]) } },
        }),
      },
    });

    // ClearAccountCachesEffect drains write #1 and wipes IndexedDB.
    storage.handleSecurityEffect({
      effect: { case: "clearAccountCaches", value: { opId: 10n, preserveServer: "" } },
    });
    releaseFirst();
    await cleared10.promise;
    expect(clearedOps).toEqual([10n]);
    await flushPromises();

    expect(trace).toEqual(["write1:start", "write1:end"]);
    expect((await cache.readBootstrap(oldAcct)).machines).toEqual([]);

    // Once a new account attaches/starts, cache writes are unblocked again.
    (host as unknown as { storage: { allowCacheWrites(): void } }).storage.allowCacheWrites();
    storage.handleStorageEffect({
      effect: {
        case: "cacheWrite",
        value: create(CacheWriteEffectSchema, {
          kind: { case: "putMachine", value: { machineId: "m-new", raw: new Uint8Array([7, 8]) } },
        }),
      },
    });
    await newWriteDone.promise;
    expect((await cache.readBootstrap(newAcct)).machines).toEqual([new Uint8Array([7, 8])]);
  } finally {
    await clearEventCache();
    vi.unstubAllGlobals();
  }
});

test("externalLogout -> detachRemote -> resetOnDetach advances cacheEpoch, blocks writes, and drains queue before wiping IndexedDB (G10-1)", async () => {
  const { IDBFactory, IDBKeyRange } = await import("fake-indexeddb");
  const { clearEventCache, eventCache } = await import("../eventcache");
  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);
  try {
    const cache = eventCache()!;
    const oldAcct = { deviceId: "tab-b-dev", server: "https://example.com" };
    let releaseFirst!: () => void;
    const firstGate = new Promise<void>((resolve) => { releaseFirst = resolve; });
    const trace: string[] = [];
    let queuedExecuted = false;

    const exec = makeExecutor();
    let idx = 0;
    const w1Started = deferred<void>();
    exec.prepareCacheWrite = () => {
      const n = ++idx;
      return async () => {
        trace.push(`w${n}:start`);
        if (n === 1) {
          w1Started.resolve();
          await firstGate;
          await cache.putMachine("m-inflight", new Uint8Array([1, 2]), oldAcct);
        } else {
          queuedExecuted = true;
          await cache.putMachine("m-queued", new Uint8Array([3, 4]), oldAcct);
        }
        trace.push(`w${n}:end`);
      };
    };

    const host = new CoreHost(undefined, { executor: exec });
    hosts.push(host);
    const storage = (host as unknown as {
      storage: {
        handleStorageEffect(eff: unknown): boolean;
        cacheQueue: Promise<void>;
      };
    }).storage;

    // Queue write #1 (in-flight) and write #2 (queued behind #1).
    storage.handleStorageEffect({
      effect: {
        case: "cacheWrite",
        value: create(CacheWriteEffectSchema, {
          kind: { case: "putMachine", value: { machineId: "m-inflight", raw: new Uint8Array([1, 2]) } },
        }),
      },
    });
    storage.handleStorageEffect({
      effect: {
        case: "cacheWrite",
        value: create(CacheWriteEffectSchema, {
          kind: { case: "putMachine", value: { machineId: "m-queued", raw: new Uint8Array([3, 4]) } },
        }),
      },
    });
    await w1Started.promise;
    expect(trace).toEqual(["w1:start"]);

    // Tab A wiped IndexedDB and broadcast logout -> Tab B runs externalLogout -> detachRemote -> resetOnDetach.
    await clearEventCache();
    host.externalLogout();
    host.detachRemote();

    // A stray write dispatched after detach must be blocked.
    storage.handleStorageEffect({
      effect: {
        case: "cacheWrite",
        value: create(CacheWriteEffectSchema, {
          kind: { case: "putMachine", value: { machineId: "m-stray", raw: new Uint8Array([5, 6]) } },
        }),
      },
    });

    // Release write #1; write #2 must be skipped and the queue-drained wipe must leave IndexedDB empty.
    releaseFirst();
    await storage.cacheQueue;

    expect(queuedExecuted).toBe(false);
    expect(trace).toEqual(["w1:start", "w1:end"]);
    const boot = await cache.readBootstrap(oldAcct);
    expect(boot.machines).toEqual([]);
  } finally {
    await clearEventCache();
    vi.unstubAllGlobals();
  }
});

test("clearAccountCaches removes all account-scoped localStorage keys while preserving browser UI prefs and preserveServer (G10-2)", async () => {
  const { IDBFactory, IDBKeyRange } = await import("fake-indexeddb");
  const { clearEventCache } = await import("../eventcache");
  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);
  localStorage.clear();
  try {
    // Seed account-scoped keys that must be wiped on logout.
    localStorage.setItem("ra-scope", "mac:1");
    localStorage.setItem("ra-conn-quality-v1", '{"v":1,"days":[]}');
    localStorage.setItem("ra-push", JSON.stringify({ attention: true, turns: true, scheduled: true }));
    localStorage.setItem("ra-usage-cache:https://example.com|dev-1:mac-1:1", "AQID");
    localStorage.setItem("ra-usage-cache:https://example.com|dev-1:mac-1:2", "BAUG");
    localStorage.setItem('ra-schedule-seen:["https://example.com","dev-1","mac-1"]', '["[\\"t1\\",\\"r1\\"]"]');
    localStorage.setItem("remote-agent-direct:https://example.com:dev-1:mac-1", "off");
    // Seed browser-level UI preferences that must survive logout.
    localStorage.setItem("ra-theme", "dark");
    localStorage.setItem("ra-view", "terminal");
    localStorage.setItem("ra.language", "en");

    const host = new CoreHost(undefined, { executor: makeExecutor() });
    hosts.push(host);
    const storage = (host as unknown as {
      storage: { handleSecurityEffect(eff: unknown): boolean };
    }).storage;

    const clearedOps: bigint[] = [];
    const cleared88 = deferred<void>();
    const origDispatchSec = (host as unknown as { dispatchSecurity(ev: { case?: string; value?: unknown }): void }).dispatchSecurity.bind(host);
    vi.spyOn(host as unknown as { dispatchSecurity(ev: { case?: string; value?: unknown }): void }, "dispatchSecurity").mockImplementation((ev) => {
      if (ev.case === "accountCachesCleared" && ev.value) {
        const opId = (ev.value as { opId: bigint }).opId;
        clearedOps.push(opId);
        if (opId === 88n) cleared88.resolve();
      }
      origDispatchSec(ev);
    });

    storage.handleSecurityEffect({
      effect: {
        case: "clearAccountCaches",
        value: { opId: 88n, preserveServer: "https://example.com" },
      },
    });
    await cleared88.promise;
    expect(clearedOps).toEqual([88n]);

    // All account-scoped keys are removed.
    expect(localStorage.getItem("ra-scope")).toBeNull();
    expect(localStorage.getItem("ra-conn-quality-v1")).toBeNull();
    expect(localStorage.getItem("ra-push")).toBeNull();
    expect(localStorage.getItem("ra-usage-cache:https://example.com|dev-1:mac-1:1")).toBeNull();
    expect(localStorage.getItem("ra-usage-cache:https://example.com|dev-1:mac-1:2")).toBeNull();
    expect(localStorage.getItem('ra-schedule-seen:["https://example.com","dev-1","mac-1"]')).toBeNull();
    expect(localStorage.getItem("remote-agent-direct:https://example.com:dev-1:mac-1")).toBeNull();
    // Server hint and browser-level preferences remain intact.
    expect(localStorage.getItem("ra-server")).toBe("https://example.com");
    expect(localStorage.getItem("ra-theme")).toBe("dark");
    expect(localStorage.getItem("ra-view")).toBe("terminal");
    expect(localStorage.getItem("ra.language")).toBe("en");
  } finally {
    localStorage.clear();
    await clearEventCache();
    vi.unstubAllGlobals();
  }
});

test("CLEAR_ALL only wipes security store and blocks cache writes/reads; ClearAccountCachesEffect clears event cache, shared files, and attachments exactly once", async () => {
  const { IDBFactory, IDBKeyRange } = await import("fake-indexeddb");
  const { clearEventCache, eventCache } = await import("../eventcache");
  const { SecurityStoreV4 } = await import("./security-store-v4");
  const { SecurityStorageEffectSchema, SecurityStorageOp } = await import("../gen/remoteagent/core/v1/security_pb");
  const { MemorySharedFileStore } = await import("../shared-file-store");
  const { MemoryAttachmentStore } = await import("../attachment-store");
  const { UsageRangePreset } = await import("../gen/remoteagent/v1/local_pb");

  const idb = new IDBFactory();
  const deleteDbSpy = vi.spyOn(idb, "deleteDatabase");
  vi.stubGlobal("indexedDB", idb);
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);
  localStorage.clear();
  try {
    const cache = eventCache()!;
    const oldAcct = { deviceId: "old-dev", server: "https://example.com" };
    const sfStore = new MemorySharedFileStore();
    const attStore = new MemoryAttachmentStore();
    const sfClearSpy = vi.spyOn(sfStore, "clearAll");
    const attClearSpy = vi.spyOn(attStore, "clearAll");

    let releaseFirst!: () => void;
    const firstGate = new Promise<void>((resolve) => { releaseFirst = resolve; });
    const trace: string[] = [];
    let readEventsCalls = 0;

    const exec = makeExecutor();
    let idx = 0;
    const write1Started = deferred<void>();
    exec.prepareCacheWrite = () => {
      const n = ++idx;
      return async () => {
        trace.push(`write${n}:start`);
        if (n === 1) {
          write1Started.resolve();
          await firstGate;
          await cache.putMachine("m-inflight", new Uint8Array([1, 2]), oldAcct);
        } else {
          await cache.putMachine("m-stale", new Uint8Array([9, 9]), oldAcct);
        }
        trace.push(`write${n}:end`);
      };
    };
    exec.readEventsCache = async (opId, sessionId) => {
      readEventsCalls++;
      return create(CacheEventsLoadedEventSchema, { opId, sessionId });
    };

    const host = new CoreHost(undefined, { executor: exec, sharedFileStore: sfStore, attachmentStore: attStore });
    hosts.push(host);
    const storage = (host as unknown as {
      storage: {
        handleStorageEffect(eff: unknown): boolean;
        handleSecurityEffect(eff: unknown): boolean;
      };
    }).storage;

    const clearedOps: bigint[] = [];
    const cleared99 = deferred<void>();
    const origDispatchSec = (host as unknown as { dispatchSecurity(ev: { case?: string; value?: unknown }): void }).dispatchSecurity.bind(host);
    vi.spyOn(host as unknown as { dispatchSecurity(ev: { case?: string; value?: unknown }): void }, "dispatchSecurity").mockImplementation((ev) => {
      if (ev.case === "accountCachesCleared" && ev.value) {
        const opId = (ev.value as { opId: bigint }).opId;
        clearedOps.push(opId);
        if (opId === 99n) cleared99.resolve();
      }
      origDispatchSec(ev);
    });

    // Queue write #1 (in-flight) and write #2 (queued behind #1).
    storage.handleStorageEffect({
      effect: {
        case: "cacheWrite",
        value: create(CacheWriteEffectSchema, {
          kind: { case: "putMachine", value: { machineId: "m-inflight", raw: new Uint8Array([1, 2]) } },
        }),
      },
    });
    storage.handleStorageEffect({
      effect: {
        case: "cacheWrite",
        value: create(CacheWriteEffectSchema, {
          kind: { case: "putMachine", value: { machineId: "m-queued", raw: new Uint8Array([3, 4]) } },
        }),
      },
    });
    await write1Started.promise;
    expect(trace).toEqual(["write1:start"]);

    // Step 1: CLEAR_ALL clears security DB ONLY and immediately blocks further cache writes/reads.
    const secStore = new SecurityStoreV4(() => idb);
    await secStore.executeStorage(
      create(SecurityStorageEffectSchema, { opId: 1n, op: SecurityStorageOp.CLEAR_ALL }),
    );
    const eventCacheDeletes = () =>
      deleteDbSpy.mock.calls.filter(([name]) => name === "remote-agent-events").length;
    expect(eventCacheDeletes()).toBe(0);
    expect(sfClearSpy).toHaveBeenCalledTimes(0);
    expect(attClearSpy).toHaveBeenCalledTimes(0);

    // Step 2: Stray old-account writes and reads between CLEAR_ALL and ClearAccountCachesEffect are blocked.
    storage.handleStorageEffect({
      effect: {
        case: "cacheWrite",
        value: create(CacheWriteEffectSchema, {
          kind: { case: "putMachine", value: { machineId: "m-between", raw: new Uint8Array([5]) } },
        }),
      },
    });
    storage.handleStorageEffect({
      effect: {
        case: "cacheRead",
        value: { kind: { case: "events", value: { opId: 9n, sessionId: "s-between", newest: true, afterSeq: 0n, limit: 10, includeSnapshot: false, beforeSeq: 0n } } },
      },
    });
    storage.handleStorageEffect({ effect: { case: "saveHomeScope", value: { scopeToken: "stale-scope" } } });
    storage.handleStorageEffect({
      effect: {
        case: "usageCacheWrite",
        value: { machineId: "m1", preset: UsageRangePreset.TODAY, rawSnapshot: new Uint8Array([1, 2, 3]) },
      },
    });
    expect(readEventsCalls).toBe(0);
    expect(localStorage.getItem("ra-scope")).toBeNull();

    // Step 3: ClearAccountCachesEffect drains write #1, skips write #2, and wipes every cache ONCE.
    storage.handleSecurityEffect({
      effect: { case: "clearAccountCaches", value: { opId: 99n, preserveServer: "" } },
    });
    await flushPromises();
    expect(clearedOps).toEqual([]);

    releaseFirst();
    await cleared99.promise;
    expect(clearedOps).toEqual([99n]);

    // Step 4: Follow-up AccountRuntimeChanged(active=false) -> detachRemote() must NOT wipe a second time.
    host.detachRemote();
    await flushPromises();

    expect(trace).toEqual(["write1:start", "write1:end"]);
    expect(readEventsCalls).toBe(0);
    expect(eventCacheDeletes()).toBe(1);
    expect(sfClearSpy).toHaveBeenCalledTimes(1);
    expect(attClearSpy).toHaveBeenCalledTimes(1);
    expect((await cache.readBootstrap(oldAcct)).machines).toEqual([]);
  } finally {
    localStorage.clear();
    await clearEventCache();
    vi.unstubAllGlobals();
  }
});

test("externalLogout -> detachRemote -> media.resetOnDetach blocks, drains, and wipes sharedFiles and attachments (C-2 ②)", async () => {
  const { MemorySharedFileStore } = await import("../shared-file-store");
  const { MemoryAttachmentStore } = await import("../attachment-store");
  const { SharedFileWriteChunkEffectSchema } = await import("../gen/remoteagent/core/v1/shared_files_pb");
  const { DraftStorageBucket, DraftStorageWriteEffectSchema } = await import("../gen/remoteagent/core/v1/attachments_pb");

  const sfStore = new MemorySharedFileStore();
  const attStore = new MemoryAttachmentStore();

  let releaseSfFirst!: () => void;
  const sfFirstGate = new Promise<void>((r) => { releaseSfFirst = r; });
  const sfTrace: string[] = [];
  let sfWriteCount = 0;
  const sf1Started = deferred<void>();
  const origSfWrite = sfStore.writeChunk.bind(sfStore);
  vi.spyOn(sfStore, "writeChunk").mockImplementation(async (eff) => {
    const n = ++sfWriteCount;
    sfTrace.push(`sf${n}:start`);
    if (n === 1) {
      sf1Started.resolve();
      await sfFirstGate;
    }
    await origSfWrite(eff);
    sfTrace.push(`sf${n}:end`);
  });

  let releaseAttFirst!: () => void;
  const attFirstGate = new Promise<void>((r) => { releaseAttFirst = r; });
  const attTrace: string[] = [];
  let attWriteCount = 0;
  const att1Started = deferred<void>();
  const origAttWrite = attStore.write.bind(attStore);
  vi.spyOn(attStore, "write").mockImplementation(async (bucket, key, data) => {
    const n = ++attWriteCount;
    attTrace.push(`att${n}:start`);
    if (n === 1) {
      att1Started.resolve();
      await attFirstGate;
    }
    await origAttWrite(bucket, key, data);
    attTrace.push(`att${n}:end`);
  });

  const host = new CoreHost(undefined, { executor: makeExecutor(), sharedFileStore: sfStore, attachmentStore: attStore });
  hosts.push(host);
  const media = (host as unknown as {
    media: {
      handleEffect(eff: unknown): boolean;
      sharedFiles: { whenIdle(): Promise<void> };
      attachments: { whenIdle(): Promise<void> };
    };
  }).media;

  // Start in-flight write #1 and queue write #2 for both sharedFiles and attachments.
  media.handleEffect({
    effect: {
      case: "sharedFileWriteChunk",
      value: create(SharedFileWriteChunkEffectSchema, {
        opId: 1n, sessionId: "s1", fileId: "f1", offset: 0n, data: new Uint8Array([1, 2, 3]), totalSizeBytes: 3n,
      }),
    },
  });
  media.handleEffect({
    effect: {
      case: "sharedFileWriteChunk",
      value: create(SharedFileWriteChunkEffectSchema, {
        opId: 2n, sessionId: "s1", fileId: "f2", offset: 0n, data: new Uint8Array([4, 5, 6]), totalSizeBytes: 3n,
      }),
    },
  });
  media.handleEffect({
    effect: {
      case: "draftStorageWrite",
      value: create(DraftStorageWriteEffectSchema, {
        opId: 1n, bucket: DraftStorageBucket.DRAFT, key: "session:s1", data: new Uint8Array([7, 8]),
      }),
    },
  });
  media.handleEffect({
    effect: {
      case: "draftStorageWrite",
      value: create(DraftStorageWriteEffectSchema, {
        opId: 2n, bucket: DraftStorageBucket.DRAFT, key: "session:s2", data: new Uint8Array([9, 10]),
      }),
    },
  });

  await Promise.all([sf1Started.promise, att1Started.promise]);
  expect(sfTrace).toEqual(["sf1:start"]);
  expect(attTrace).toEqual(["att1:start"]);

  // Tab A cleared media and broadcast logout -> Tab B runs externalLogout + detachRemote.
  await sfStore.clearAll();
  await attStore.clearAll();
  host.externalLogout();
  host.detachRemote();

  // Stray writes after detach must be blocked.
  media.handleEffect({
    effect: {
      case: "sharedFileWriteChunk",
      value: create(SharedFileWriteChunkEffectSchema, {
        opId: 3n, sessionId: "s1", fileId: "f3", offset: 0n, data: new Uint8Array([11]), totalSizeBytes: 1n,
      }),
    },
  });
  media.handleEffect({
    effect: {
      case: "draftStorageWrite",
      value: create(DraftStorageWriteEffectSchema, {
        opId: 3n, bucket: DraftStorageBucket.DRAFT, key: "session:s3", data: new Uint8Array([12]),
      }),
    },
  });

  releaseSfFirst();
  releaseAttFirst();
  await Promise.all([media.sharedFiles.whenIdle(), media.attachments.whenIdle()]);

  expect(sfTrace).toEqual(["sf1:start", "sf1:end"]);
  expect(attTrace).toEqual(["att1:start", "att1:end"]);
  expect(await sfStore.readPartialBlob("s1", "f1")).toBeUndefined();
  expect(await sfStore.readPartialBlob("s1", "f2")).toBeUndefined();
  expect(await sfStore.readPartialBlob("s1", "f3")).toBeUndefined();
  expect((await attStore.list()).entries).toEqual([]);
});

test("clearAccountCaches blocks new HostMediaBridge writes while clearing media caches and persistClientPrefs skips ra-push when blocked (C-2 ③)", async () => {
  const { IDBFactory, IDBKeyRange } = await import("fake-indexeddb");
  const { clearEventCache } = await import("../eventcache");
  const { MemorySharedFileStore } = await import("../shared-file-store");
  const { MemoryAttachmentStore } = await import("../attachment-store");
  const { SharedFileWriteChunkEffectSchema } = await import("../gen/remoteagent/core/v1/shared_files_pb");
  const { DraftStorageBucket, DraftStorageWriteEffectSchema } = await import("../gen/remoteagent/core/v1/attachments_pb");
  const { PersistClientPrefsEffectSchema, ThemePreference } = await import("../gen/remoteagent/core/v1/settings_view_pb");

  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);
  localStorage.clear();
  try {
    const sfStore = new MemorySharedFileStore();
    const attStore = new MemoryAttachmentStore();

    let releaseClear!: () => void;
    const clearGate = new Promise<void>((r) => { releaseClear = r; });
    const origSfClear = sfStore.clearAll.bind(sfStore);
    const sfClearStarted = deferred<void>();
    vi.spyOn(sfStore, "clearAll").mockImplementation(async () => {
      sfClearStarted.resolve();
      await clearGate;
      await origSfClear();
    });

    const host = new CoreHost(undefined, { executor: makeExecutor(), sharedFileStore: sfStore, attachmentStore: attStore });
    hosts.push(host);
    const storage = (host as unknown as {
      storage: {
        handleStorageEffect(eff: unknown): boolean;
        handleSecurityEffect(eff: unknown): boolean;
      };
    }).storage;
    const media = (host as unknown as {
      media: { handleEffect(eff: unknown): boolean };
    }).media;

    const clearedOps: bigint[] = [];
    const cleared77 = deferred<void>();
    const origDispatchSec = (host as unknown as { dispatchSecurity(ev: { case?: string; value?: unknown }): void }).dispatchSecurity.bind(host);
    vi.spyOn(host as unknown as { dispatchSecurity(ev: { case?: string; value?: unknown }): void }, "dispatchSecurity").mockImplementation((ev) => {
      if (ev.case === "accountCachesCleared" && ev.value) {
        const opId = (ev.value as { opId: bigint }).opId;
        clearedOps.push(opId);
        if (opId === 77n) cleared77.resolve();
      }
      origDispatchSec(ev);
    });

    storage.handleSecurityEffect({
      effect: { case: "clearAccountCaches", value: { opId: 77n, preserveServer: "" } },
    });
    await sfClearStarted.promise;

    // While clearAccountMediaCaches() is suspended, HostMediaBridge must reject new writes and persistClientPrefs must not write ra-push.
    media.handleEffect({
      effect: {
        case: "sharedFileWriteChunk",
        value: create(SharedFileWriteChunkEffectSchema, {
          opId: 10n, sessionId: "s-race", fileId: "f-race", offset: 0n, data: new Uint8Array([1, 2]), totalSizeBytes: 2n,
        }),
      },
    });
    media.handleEffect({
      effect: {
        case: "draftStorageWrite",
        value: create(DraftStorageWriteEffectSchema, {
          opId: 10n, bucket: DraftStorageBucket.DRAFT, key: "session:s-race", data: new Uint8Array([3, 4]),
        }),
      },
    });
    storage.handleStorageEffect({
      effect: {
        case: "persistClientPrefs",
        value: create(PersistClientPrefsEffectSchema, {
          theme: ThemePreference.UNSPECIFIED,
          notifyAttention: true,
          notifyTurnEnded: true,
          notifyScheduled: true,
        }),
      },
    });
    expect(localStorage.getItem("ra-push")).toBeNull();

    releaseClear();
    await cleared77.promise;
    expect(clearedOps).toEqual([77n]);

    // Post-clear persistClientPrefs must still not write ra-push while cacheWritesBlocked is set.
    storage.handleStorageEffect({
      effect: {
        case: "persistClientPrefs",
        value: create(PersistClientPrefsEffectSchema, {
          theme: ThemePreference.UNSPECIFIED,
          notifyAttention: true,
          notifyTurnEnded: false,
          notifyScheduled: true,
        }),
      },
    });
    expect(localStorage.getItem("ra-push")).toBeNull();
    expect(await sfStore.readPartialBlob("s-race", "f-race")).toBeUndefined();
    expect((await attStore.list()).entries).toEqual([]);
  } finally {
    localStorage.clear();
    await clearEventCache();
    vi.unstubAllGlobals();
  }
});

test("in-flight setPushPrefs from account A does not overwrite account B ra-push after same-tab re-login (cacheEpoch guard)", async () => {
  const { clearAccountLocalStorage } = await import("./host-storage");
  const { PersistClientPrefsEffectSchema, ThemePreference } = await import("../gen/remoteagent/core/v1/settings_view_pb");
  localStorage.clear();

  let releaseSubA!: () => void;
  const subGateA = new Promise<void>((r) => { releaseSubA = r; });
  const subACalled = deferred<void>();
  const fakeRemoteA = {
    setPushSubscription: vi.fn(async () => {
      subACalled.resolve();
      await subGateA;
    }),
    pushKey: vi.fn(async () => "AAAA"),
    dispose: vi.fn(),
  } as unknown as import("../remote").Remote;

  const origNav = globalThis.navigator;
  vi.stubGlobal("Notification", { permission: "granted", requestPermission: vi.fn(async () => "granted") });
  vi.stubGlobal("navigator", {
    ...origNav,
    serviceWorker: {
      ready: Promise.resolve({
        pushManager: {
          getSubscription: vi.fn(async () => ({ endpoint: "https://example.com/sub" })),
        },
      }),
    },
  });
  try {
    const host = new CoreHost(undefined, { executor: makeExecutor() });
    hosts.push(host);
    // Inject remoteA without triggering full transport bind.
    (host as unknown as { _remote: unknown })._remote = fakeRemoteA;

    const storage = (host as unknown as {
      storage: {
        handleStorageEffect(eff: unknown): boolean;
        blockCacheWrites(): void;
        allowCacheWrites(): void;
      };
    }).storage;

    const appliedOps: bigint[] = [];
    const origDispatchSettings = (host as unknown as { dispatchSettings(ev: { case?: string; value?: unknown }): void }).dispatchSettings.bind(host);
    vi.spyOn(host as unknown as { dispatchSettings(ev: { case?: string; value?: unknown }): void }, "dispatchSettings").mockImplementation((ev) => {
      if (ev.case === "pushPrefsApplied" && ev.value) {
        appliedOps.push((ev.value as { opId: bigint }).opId);
      }
      origDispatchSettings(ev);
    });

    // Account A triggers setPushPrefs (suspends on setPushSubscription).
    storage.handleStorageEffect({
      effect: {
        case: "persistClientPrefs",
        value: create(PersistClientPrefsEffectSchema, {
          theme: ThemePreference.UNSPECIFIED,
          notifyAttention: true,
          notifyTurnEnded: true,
          notifyScheduled: true,
          pushApplyOpId: 42n,
        }),
      },
    });
    await subACalled.promise;

    // Same-tab logout of account A (bumps cacheEpoch) and login to account B (re-enables cacheWritesBlocked=false).
    storage.blockCacheWrites();
    clearAccountLocalStorage();
    storage.allowCacheWrites();
    const accountBPrefs = JSON.stringify({ attention: false, turns: false, scheduled: true });
    localStorage.setItem("ra-push", accountBPrefs);

    // Account A's in-flight setPushPrefs resolves now.
    releaseSubA();
    await flushPromises();
    await flushPromises();

    // Account B's ra-push must NOT be overwritten by Account A, and stale opId=42 must not be dispatched.
    expect(localStorage.getItem("ra-push")).toBe(accountBPrefs);
    expect(appliedOps).toEqual([]);
  } finally {
    localStorage.clear();
    vi.unstubAllGlobals();
  }
});

test("connectionQualityStore handles load, save, delete, read errors, and cacheWritesBlocked in localStorage", async () => {
  const { ConnectionQualityStoreEffectSchema } = await import("../gen/remoteagent/core/v1/settings_view_pb");
  localStorage.clear();
  try {
    const host = new CoreHost(undefined, { executor: makeExecutor() });
    hosts.push(host);
    const storage = (host as unknown as {
      storage: {
        handleStorageEffect(eff: unknown): boolean;
        blockCacheWrites(): void;
        allowCacheWrites(): void;
      };
    }).storage;

    const loadedPayloads: string[] = [];
    const origDispatchSettings = (host as unknown as { dispatchSettings(ev: { case?: string; value?: unknown }): void }).dispatchSettings.bind(host);
    vi.spyOn(host as unknown as { dispatchSettings(ev: { case?: string; value?: unknown }): void }, "dispatchSettings").mockImplementation((ev) => {
      if (ev.case === "connectionQualityLoaded" && ev.value) {
        loadedPayloads.push(new TextDecoder().decode((ev.value as { payload: Uint8Array }).payload));
      }
      origDispatchSettings(ev);
    });

    const emit = (op: number, payload?: Uint8Array) =>
      storage.handleStorageEffect({
        effect: {
          case: "connectionQualityStore",
          value: create(ConnectionQualityStoreEffectSchema, { op, payload: payload ?? new Uint8Array() }),
        },
      });

    // op=1 when empty replies with empty payload.
    expect(emit(1)).toBe(true);
    expect(loadedPayloads).toEqual([""]);

    // op=2 saves UTF-8 JSON under ra-conn-quality-v1 and op=1 reads it back.
    const sample = '{"v":1,"days":[{"d":20792,"c":[1]}]}';
    expect(emit(2, new TextEncoder().encode(sample))).toBe(true);
    expect(localStorage.getItem("ra-conn-quality-v1")).toBe(sample);
    expect(emit(1)).toBe(true);
    expect(loadedPayloads).toEqual(["", sample]);

    // op=1 still replies empty when localStorage.getItem throws.
    const getSpy = vi.spyOn(localStorage, "getItem").mockImplementationOnce(() => {
      throw new Error("storage blocked");
    });
    expect(emit(1)).toBe(true);
    getSpy.mockRestore();
    expect(loadedPayloads).toEqual(["", sample, ""]);

    // When cacheWritesBlocked is set: op=2 is skipped, op=1 still replies empty, op=3 still deletes.
    storage.blockCacheWrites();
    expect(emit(2, new TextEncoder().encode('{"v":1,"days":[]}'))).toBe(true);
    expect(localStorage.getItem("ra-conn-quality-v1")).toBe(sample);
    expect(emit(1)).toBe(true);
    expect(loadedPayloads).toEqual(["", sample, "", ""]);
    expect(emit(3)).toBe(true);
    expect(localStorage.getItem("ra-conn-quality-v1")).toBeNull();

    // Normal op=3 removes saved entry.
    storage.allowCacheWrites();
    expect(emit(2, new TextEncoder().encode(sample))).toBe(true);
    expect(localStorage.getItem("ra-conn-quality-v1")).toBe(sample);
    expect(emit(3)).toBe(true);
    expect(localStorage.getItem("ra-conn-quality-v1")).toBeNull();
  } finally {
    localStorage.clear();
    vi.restoreAllMocks();
  }
});

test("detachRemote resolves pending retryNowWaiters, clears clockTimer, and isolates effect errors in dispatch", async () => {
  vi.useFakeTimers();
  const clearIntervalSpy = vi.spyOn(globalThis, "clearInterval");
  const errSpy = vi.spyOn(console, "error").mockImplementation(() => undefined);
  const reportSpy = typeof globalThis.reportError === "function"
    ? vi.spyOn(globalThis, "reportError").mockImplementation(() => undefined)
    : undefined;
  let throwOnce = true;
  const host = new CoreHost(undefined, {
    executor: makeExecutor(),
    onEffect: () => {
      if (throwOnce) {
        throwOnce = false;
        throw new Error("effect observer boom");
      }
    },
  });
  hosts.push(host);
  try {
    // 1) dispatch isolates effect handler throws and still flushes render subscribers.
    let renderCalls = 0;
    const unsub = host.subscribe(ScreenTarget.HOME, () => { renderCalls++; });
    host.homeSetFilter("abc");
    expect(renderCalls).toBeGreaterThan(0);
    unsub();

    // 2) detachRemote clears clockTimer and resolves pending retryDirectNow waiters to false.
    host.start();
    const retryPromise = host.retryDirectNow("m-pending");
    clearIntervalSpy.mockClear();
    host.detachRemote();
    expect(await retryPromise).toBe(false);
    expect(clearIntervalSpy).toHaveBeenCalled();
  } finally {
    reportSpy?.mockRestore();
    errSpy.mockRestore();
    vi.useRealTimers();
  }
});

test("pendingStart is cleared on failed newSessionSubmit or newSessionClose so later session navigation pushes history", () => {
  const navCalls: Array<[string, boolean | undefined]> = [];
  const host = new CoreHost(undefined, {
    executor: makeExecutor(),
    go: (route, replace) => { navCalls.push([route, replace]); },
  });
  hosts.push(host);

  // Trigger a submit that fails immediately (no project/machine configured).
  host.newSessionOpen("/proj/a");
  host.newSessionSubmit("/proj/a");
  host.newSessionClose("/proj/a");

  // Watch a session and invoke handleLifecycleEffect navigate directly via a fork/open-session route.
  host.watchSession("s-later");
  try {
    const emitNav = () =>
      (host as unknown as {
        handleLifecycleEffect: (e: { effect: { case: "navigate"; value: { route: NavigateRoute; projectKey: string; sessionId: string; machineId: string } } }) => void;
      }).handleLifecycleEffect({
        effect: {
          case: "navigate",
          value: { route: NavigateRoute.SESSION, projectKey: "", sessionId: "s-later", machineId: "" },
        },
      });
    emitNav();
    expect(navCalls).toEqual([["s/s-later", undefined]]);

    // Also verify failed submit without explicit newSessionClose clears pendingStart.
    navCalls.length = 0;
    host.newSessionOpen("/proj/b");
    host.newSessionSubmit("/proj/b");
    emitNav();
    expect(navCalls).toEqual([["s/s-later", undefined]]);
  } finally {
    host.unwatchSession("s-later");
  }
});

test("Remote.sessionMachineId reuses cached windowed viewSessionHeader with zero extra core.view(SESSION) calls", async () => {
  const { Remote } = await import("../remote");
  class StubRemote extends Remote {
    constructor() { super({ server: "https://relay.example.com", deviceId: "dev-header" }); }
    override securityConfig() { return undefined; }
  }
  const remote = new StubRemote();
  const host = new CoreHost(remote, { executor: makeExecutor() });
  hosts.push(host);
  host.dispatchSecurity({
    case: "seedDemoWorld",
    value: create(SeedDemoWorldEventSchema, {
      machines: [
        create(DemoMachineSchema, {
          machineId: "m-cached",
          online: true,
          rawMeta: toBinary(
            MachineMetaSchema,
            create(MachineMetaSchema, { hostname: "Studio", protocolVersion: PEER_PROTOCOL_VERSION }),
          ),
        }),
      ],
      sessions: [
        create(DemoSessionSchema, {
          sessionId: "s-cached",
          machineId: "m-cached",
          lastSeq: 1n,
          updatedMs: 1_700_000_000_000n,
          rawMeta: toBinary(
            SessionSchema,
            create(SessionSchema, {
              id: "s-cached",
              agent: Agent.CODEX,
              status: SessionStatus.IDLE,
            }),
          ),
        }),
      ],
    }),
  });
  // Populate windowed SESSION cache (just as SessionPage does).
  const windowed = host.viewSession("s-cached", { revealSeq: 0n, revealRunId: "", expandedGroupIds: ["g1"] });
  expect(windowed.header?.machineId).toBe("m-cached");

  const coreViewSpy = vi.spyOn((host as unknown as { core: { view: (...args: unknown[]) => unknown } }).core, "view");
  const machineId = (remote as unknown as { sessionMachineId: (sid: string) => string }).sessionMachineId("s-cached");
  expect(machineId).toBe("m-cached");
  expect(coreViewSpy).not.toHaveBeenCalled();
});

test("localCalendar memoizes month/day/DST boundary arrays across same-day minute ticks", async () => {
  const { localCalendar } = await import("./host-routes");
  const t1 = new Date(2026, 6, 15, 10, 0, 0).getTime();
  const t2 = t1 + 60_000;
  const nextDay = new Date(2026, 6, 16, 10, 0, 0).getTime();

  const tzSpy = vi.spyOn(Date.prototype, "getTimezoneOffset");
  try {
    const c1 = localCalendar(t1, 36, 180);
    const missCalls = tzSpy.mock.calls.length;
    expect(missCalls).toBeGreaterThan(100);

    tzSpy.mockClear();
    const c2 = localCalendar(t2, 36, 180);
    expect(c2.nowMs).toBe(BigInt(t2));
    expect(c2.months).toEqual(c1.months);
    expect(c2.dayStartsMs).toEqual(c1.dayStartsMs);
    expect(c2.tzTransitionAtMs).toEqual(c1.tzTransitionAtMs);
    // Same-day minute tick only checks current offset once, skipping the 181-day DST scan.
    expect(tzSpy.mock.calls.length).toBeLessThanOrEqual(2);

    const c3 = localCalendar(nextDay, 36, 180);
    expect(c3.todayStartMs).toBeGreaterThan(c1.todayStartMs);
    expect(c3.dayStartsMs).not.toEqual(c1.dayStartsMs);
  } finally {
    tzSpy.mockRestore();
  }
});

test("HostViewCache caches single/keyed views per version, scopes session eviction, and flushes dirty targets", async () => {
  const { HostViewCache } = await import("./host-view-cache");
  let queryCount = 0;
  const cache = new HostViewCache({
    queryView: <T>(screen: { case?: string; value?: unknown } | undefined) => {
      queryCount++;
      if (screen?.case === "connection") return { connected: true, seq: queryCount } as unknown as T;
      if (screen?.case === "session") {
        const sid = (screen.value as { sessionId: string }).sessionId;
        return { header: { found: true, machineId: `m-${sid}-${queryCount}` } } as unknown as T;
      }
      throw new Error(`unexpected case: ${screen?.case}`);
    },
  });

  // Single-entry cache hit until invalidated.
  const conn1 = cache.viewConnection();
  const conn2 = cache.viewConnection();
  expect(conn2).toBe(conn1);
  expect(queryCount).toBe(1);

  // Keyed session cache hit + header reuse across windowed entries.
  const s1 = cache.viewSession("s1", { limit: 40 });
  const s2 = cache.viewSession("s2", { limit: 40 });
  expect(cache.viewSessionHeader("s1")).toBe(s1.header);
  expect(queryCount).toBe(3);

  // clearSessionCacheFor evicts only s1 without affecting s2 or CONNECTION.
  cache.clearSessionCacheFor("s1");
  expect(cache.viewConnection()).toBe(conn1);
  expect(cache.viewSession("s2", { limit: 40 })).toBe(s2);
  expect(cache.viewSession("s1", { limit: 40 })).not.toBe(s1);
  expect(queryCount).toBe(4);

  // Subscription notification flushes only dirty targets once and clears dirtyTargets.
  const onConn = vi.fn();
  const onHome = vi.fn();
  cache.subscribe(ScreenTarget.CONNECTION, onConn);
  cache.subscribe(ScreenTarget.HOME, onHome);
  const verBefore = cache.version(ScreenTarget.CONNECTION);
  cache.invalidateTarget(ScreenTarget.CONNECTION);
  cache.dirtyTargets.add(ScreenTarget.CONNECTION);
  expect(cache.version(ScreenTarget.CONNECTION)).toBe(verBefore + 1);
  cache.flushRenders();
  expect(onConn).toHaveBeenCalledTimes(1);
  expect(onHome).not.toHaveBeenCalled();
  expect(cache.dirtyTargets.size).toBe(0);
  expect(cache.viewConnection()).not.toBe(conn1);

  // dispose clears subscribers and dirty targets.
  cache.dirtyTargets.add(ScreenTarget.CONNECTION);
  cache.dispose();
  cache.dirtyTargets.add(ScreenTarget.CONNECTION);
  cache.flushRenders();
  expect(onConn).toHaveBeenCalledTimes(1);
});

test("HostLifecycle manages timer replacement/cancellation, fireActiveTimer, and remote detachment tracking", async () => {
  vi.useFakeTimers();
  const { HostLifecycle } = await import("./host-lifecycle");
  const { TimerKind } = await import("../gen/remoteagent/core/v1/app_pb");
  const fired: Array<{ timerId: bigint; kind: number; key: string }> = [];
  let closed = false;
  let clearedPollTimers = 0;
  const lifecycle = new HostLifecycle(
    {
      isClosed: () => closed,
      isStarted: () => true,
      dispatchEvent: () => {},
      dispatchLifecycle: (ev) => {
        if (ev.case === "timerFired") {
          fired.push({ timerId: ev.value.timerId, kind: ev.value.kind, key: ev.value.key });
        }
      },
      dispatchSchedules: () => {},
      clearMachinePollTimers: () => { clearedPollTimers++; },
    },
    0,
    0,
  );

  // Replacing a timer with the same (kind, key) supersedes the earlier handle.
  lifecycle.scheduleTimer(1n, TimerKind.RECONNECT, "main", 50);
  lifecycle.scheduleTimer(2n, TimerKind.RECONNECT, "main", 100);
  await vi.advanceTimersByTimeAsync(60);
  expect(fired).toEqual([]);
  await vi.advanceTimersByTimeAsync(50);
  expect(fired).toEqual([{ timerId: 2n, kind: TimerKind.RECONNECT, key: "main" }]);

  // cancelTimer ignores mismatched IDs and honors exact or wildcard (0n) cancellation.
  fired.length = 0;
  lifecycle.scheduleTimer(3n, TimerKind.RECONNECT, "a", 50);
  lifecycle.cancelTimer(99n, TimerKind.RECONNECT, "a");
  expect(lifecycle.hasActiveTimers).toBe(true);
  lifecycle.cancelTimer(0n, TimerKind.RECONNECT, "a");
  expect(lifecycle.hasActiveTimers).toBe(false);
  await vi.advanceTimersByTimeAsync(100);
  expect(fired).toEqual([]);

  // fireActiveTimer dispatches immediately and returns false once consumed.
  lifecycle.scheduleTimer(4n, TimerKind.RECONNECT, "b", 1_000);
  expect(lifecycle.fireActiveTimer(TimerKind.RECONNECT, "b")).toBe(true);
  expect(lifecycle.fireActiveTimer(TimerKind.RECONNECT, "b")).toBe(false);
  expect(fired).toEqual([{ timerId: 4n, kind: TimerKind.RECONNECT, key: "b" }]);

  // Remote generation subscriptions and detachment WeakSet tracking.
  const remoteListener = vi.fn();
  const unsub = lifecycle.subscribeRemote(remoteListener);
  const fakeRemote = {} as import("../remote").Remote;
  expect(lifecycle.isRemoteDetached(fakeRemote)).toBe(false);
  lifecycle.markRemoteDetached(fakeRemote);
  expect(lifecycle.isRemoteDetached(fakeRemote)).toBe(true);
  const v0 = lifecycle.remoteVersion;
  lifecycle.notifyRemoteChanged();
  expect(lifecycle.remoteVersion).toBe(v0 + 1);
  expect(remoteListener).toHaveBeenCalledTimes(1);
  unsub();

  // dispose clears timers, machine poll timers, and remote listeners.
  closed = true;
  lifecycle.dispose();
  expect(clearedPollTimers).toBeGreaterThanOrEqual(1);
});
