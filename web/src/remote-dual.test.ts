import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, readyStreamFrame, SyntheticRemote } from "./test/remote-fixture";
import { getCoreHost } from "./core/host";
import { ScreenTarget } from "./gen/remoteagent/core/v1/app_pb";
import { NotForwardedSchema } from "./gen/remoteagent/v1/relay_pb";
import { DirectSignalSendEffectSchema } from "./gen/remoteagent/core/v1/transport_pb";
import type { FrameStream } from "./remote";
import { deferred, waitForScreen } from "./test/wait";

describe("Core-driven command attempt execution (Direct byte-pipe & Relay legs)", () => {
  it("routes CommandRouteLeg.RELAY through Core RelayRpcEffect and distinguishes bound NotForwarded from stale epoch", async () => {
    const r = await SyntheticRemote.create();
    const holder = r as unknown as { api: unknown };
    try {
      const { MachineLatencyState } = await import("./gen/remoteagent/core/v1/settings_view_pb");
      (r as unknown as { openStreamLeg: (id: bigint, t: string, cb: { onRawFrame: (id: bigint, raw: Uint8Array<ArrayBuffer>) => void }) => void }).openStreamLeg = (legId, _t, cb) =>
        cb.onRawFrame(legId, readyStreamFrame());
      const baseLists = {
        listMachines: async () => ({ machines: [{ id: r.machine, online: true, lastSeenMs: 0n }] }),
        listRemoteSessions: async () => ({ sessions: [] }),
        listDevices: async () => ({ devices: [] }),
        getAccountPrefs: async () => ({}),
      };
      holder.api = { ...baseLists };
      r.start();
      const host = getCoreHost(r);
      await waitForScreen(host, ScreenTarget.SETTINGS, () => host.viewSettings().machines.length === 1);

      const boundAttempts: string[] = [];
      let seenRelayEpoch = "";
      holder.api = {
        ...baseLists,
        forward: async (q: { attemptId: string; relayEpoch: string }) => {
          seenRelayEpoch = q.relayEpoch;
          boundAttempts.push(q.attemptId);
          throw new ConnectError("offline", Code.Unavailable, undefined, [
            {
              desc: NotForwardedSchema,
              value: { attemptId: q.attemptId, relayEpoch: q.relayEpoch, reason: "machine_offline" },
            },
          ]);
        },
      };
      // Bound NotForwarded proves the daemon never received the command: settles NotSent immediately on 1st attempt.
      host.startConnCheck();
      await waitForScreen(host, ScreenTarget.SETTINGS, () =>
        host.viewSettings().machines[0]?.latency?.state === MachineLatencyState.FAILED,
      );
      expect(seenRelayEpoch).not.toBe("");
      expect(boundAttempts).toHaveLength(1);
      host.stopConnCheck();

      const staleAttempts: string[] = [];
      const secondAttempt = deferred<void>();
      holder.api = {
        ...baseLists,
        forward: async (q: { attemptId: string }) => {
          staleAttempts.push(q.attemptId);
          if (staleAttempts.length >= 2) secondAttempt.resolve();
          throw new ConnectError("offline", Code.Unavailable, undefined, [
            {
              desc: NotForwardedSchema,
              value: { attemptId: q.attemptId, relayEpoch: "stale-epoch", reason: "machine_offline" },
            },
          ]);
        },
      };
      // Stale epoch invalidates the NotForwarded proof: Core must treat outcome as unknown and retry instead of settling NotSent.
      host.startConnCheck();
      await secondAttempt.promise;
      host.stopConnCheck();
      expect(staleAttempts.length).toBeGreaterThanOrEqual(2);
      expect(staleAttempts[1]).not.toBe(staleAttempts[0]);
    } finally {
      await r.dispose();
    }
  });

  // A page hidden past the grace period is stopped and later restarted; direct
  // handshakes must leave the browser again instead of being dropped forever.
  it("sends raw PeerFrame direct signals again after the page is stopped and restarted", async () => {
    const r = await SyntheticRemote.create();
    try {
      r.start();
      r.stop();
      r.start();
      const sent: Uint8Array[] = [];
      r.directExec.attachLeg({ ready: true, send: (raw: Uint8Array) => sent.push(raw) } as unknown as FrameStream);
      const rawPeerFrame = Uint8Array.from([0x0a, 0x02, 0x01, 0x02]);
      const ok = r.directExec.signalSend(create(DirectSignalSendEffectSchema, { rawPeerFrame }));
      expect(ok).toBe(true);
      expect(sent).toEqual([rawPeerFrame]);
    } finally {
      await r.dispose();
    }
  });
});
