import "fake-indexeddb/auto";
import { test, expect } from "vitest";
import { readFileSync, writeFileSync, realpathSync } from "node:fs";
import { Remote } from "./remote";
import { getCoreHost } from "./core/host";
import { ScreenTarget } from "./gen/remoteagent/core/v1/app_pb";
import { createTestSecurityStore } from "./test/security-fixture";
import { waitForScreen } from "./test/wait";

test.skipIf(!process.env.RA_1B_FLOW_ROOT)("full snapshot and approval flow under daemon saturation", async () => {
  const root = process.env.RA_1B_FLOW_ROOT!;
  expect(realpathSync(root).startsWith("/private/tmp/") || realpathSync(root).startsWith("/tmp/")).toBe(true);
  const config = JSON.parse(readFileSync(root + "/bootstrap.json", "utf8"));
  expect(new URL(config.server).hostname).toBe("127.0.0.1");
  const seed = Uint8Array.from(Buffer.from(config.seed, "base64"));
  const { store, record } = await createTestSecurityStore(config.record, seed, config.server);
  const settled = new Map<string, { resolve: () => void; cancel: () => void }>();
  class MeasurementRemote extends Remote {
    constructor() { super({ server: config.server, deviceId: record.memberID, accountId: record.pin.account }, undefined, undefined, store); }
  }
  const remote = new MeasurementRemote();
  const control = async (action: string) => {
    const response = await fetch(config.control, { method: "POST", headers: { "Content-Type": "application/json", "X-1b-Measure": config.controlToken }, body: JSON.stringify({ action, client: "web" }) });
    expect(response.ok).toBe(true); return await response.json();
  };
  const host = getCoreHost(remote);
  const unsub = host.subscribe(ScreenTarget.SESSION, () => {
    const dock = host.viewSession("flow-web").dock;
    const activeId = dock?.detail.case === "approval" ? dock.detail.value.approvalId : "";
    for (const [key, entry] of [...settled]) {
      if (activeId !== key) { settled.delete(key); entry.resolve(); }
    }
  });
  const until = (condition: () => boolean) =>
    waitForScreen(host, [ScreenTarget.CONNECTION, ScreenTarget.SESSION], condition);
  const sid = "flow-web";
  const resolveApproval = (i: number, timeoutMs = 1500) => new Promise<void>((resolve, reject) => {
    const approvalId = `${sid}-approval-${String(i).padStart(3, "0")}`;
    const timer = setTimeout(() => { settled.delete(approvalId); reject(Error("approval timed out")); }, timeoutMs);
    settled.set(approvalId, {
      resolve: () => { clearTimeout(timer); resolve(); },
      cancel: () => { clearTimeout(timer); },
    });
    const dock = host.viewSession(sid).dock;
    const ver = dock?.detail.case === "approval" ? dock.detail.value.dockActions?.bodyVersion ?? "" : "";
    if (ver) host.sessionReportApprovalLayout(sid, approvalId, false, false, ver, true, false, true);
    host.sessionResolveApproval(sid, approvalId, true, false);
  });
  let loaded = false;
  try {
    await control("reset");
    remote.start();
    host.watchSession(sid);
    await until(() => host.viewConnection().connected && !!host.viewSession(sid).header?.found);
    for (let i = 0; i < 20; i++) await resolveApproval(i, 5000);
    const load = await control("start"); loaded = true;
    expect(load).toMatchObject({ normal: 4, bulk: 2, input: 1, input_overdue: true });
    const timings: number[] = []; let completed = 0; let failed = 0;
    for (let i = 20; i < 120; i++) {
      const start = performance.now();
      try {
        await resolveApproval(i, 1500);
        completed++;
      } catch { failed++; } finally { timings.push(performance.now() - start); }
      if (failed) break;
    }
    const counters = await control("stop"); loaded = false;
    timings.sort((a,b)=>a-b);
    const q = (p: number) => timings[Math.ceil(timings.length*p)-1] ?? -1;
    writeFileSync(root + "/web-flow.json", JSON.stringify({ client:"web", attempts:timings.length, warmup:20, completed, failed, completed_fraction:completed/timings.length, full_flow_ms:{p50:q(.5),p95:q(.95),p99:q(.99)}, ...counters }, null, 2));
    expect(completed).toBe(100); expect(failed).toBe(0);
    expect(counters.normal).toBe(4); expect(counters.bulk).toBe(2);
    expect(counters).toMatchObject({ input: 1, input_overdue: true, flood_workers_before_release: 4 });
    expect(counters.flood_calls).toBeGreaterThan(0);
    expect(counters.snapshot_calls).toBeGreaterThanOrEqual(100); expect(counters.approval_calls).toBe(100);
    expect(q(.99)).toBeLessThanOrEqual(100);
  } finally {
    for (const entry of settled.values()) entry.cancel();
    settled.clear();
    unsub();
    if (loaded) await control("stop");
    remote.dispose();
  }
}, 120_000);
