import { t as message } from "./i18n";
// @vitest-environment happy-dom
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { ConnProbeState } from "./core/host";
import { ConnState } from "./gen/remoteagent/core/v1/home_view_pb";
import { MachineStatusDot } from "./gen/remoteagent/core/v1/machine_view_pb";
import {
  ConnCheckSummaryViewSchema,
  MachineLatencyState,
  MachineLatencyViewSchema,
  MachineListCardViewSchema,
  type ConnCheckSummaryView,
  type MachineListCardView,
} from "./gen/remoteagent/core/v1/settings_view_pb";
import { TextSchema } from "./gen/remoteagent/core/v1/text_pb";
import { ConnCheckScreenView } from "./views/ConnCheck";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
afterEach(() => { vi.useRealTimers(); vi.restoreAllMocks(); });

function plain(literal: string) {
  return create(TextSchema, { literal });
}

function makeMachines(): MachineListCardView[] {
  return [
    create(MachineListCardViewSchema, {
      machineId: "mac",
      name: "MacBook",
      online: true,
      member: true,
      latency: create(MachineLatencyViewSchema, {
        state: MachineLatencyState.DONE,
        valueText: plain("34 ms"),
      }),
    }),
    create(MachineListCardViewSchema, {
      machineId: "vps",
      name: "VPS-dev",
      online: true,
      member: true,
      latency: create(MachineLatencyViewSchema, {
        state: MachineLatencyState.DONE,
        valueText: plain("120 ms"),
      }),
    }),
    create(MachineListCardViewSchema, { machineId: "mini", name: "Mac mini", online: false, member: true }),
  ];
}

function makeSummary(overrides: MessageInitShape<typeof ConnCheckSummaryViewSchema> = {}): ConnCheckSummaryView {
  const cc = create(ConnCheckSummaryViewSchema, {
    connState: ConnState.CONNECTED,
    networkAvailable: true,
    livePushConnected: true,
    everOnline: true,
    ...overrides,
  });
  if (!cc.livePushText) {
    cc.livePushText = cc.connState === ConnState.CONNECTED
      ? create(TextSchema, { key: "connection.connected" })
      : create(TextSchema, { key: "connection.reconnecting_conn_check" });
  }
  if (!cc.livePushDot) {
    cc.livePushDot = cc.connState === ConnState.CONNECTED ? MachineStatusDot.GREEN_LIVE : MachineStatusDot.ORANGE_STATIC;
  }
  if (!cc.serverValueText) {
    if (cc.serverState === ConnProbeState.WORKING) {
      cc.serverValueText = plain(`${cc.latencyMs} ms`);
    } else if (cc.serverState === ConnProbeState.UNAVAILABLE) {
      cc.serverValueText = cc.serverFailureText ?? plain("服务器没有回应");
    }
  }
  if (!cc.serverDot && cc.serverState === ConnProbeState.WORKING) {
    cc.serverDot = MachineStatusDot.GREEN_LIVE;
  }
  if (!cc.disconnectedHintText && cc.connState !== ConnState.CONNECTED) {
    cc.disconnectedHintText = cc.lastFailureText
      ? plain(`实时推送未连接，会话变化可能延迟。最近一次失败：${cc.lastFailureText.literal}`)
      : plain("实时推送未连接。");
  }
  return cc;
}

it("shows a disconnected push stream even when server and computer round trips succeed", async () => {
  const machines = makeMachines();
  const initial = makeSummary({
    connState: ConnState.RECONNECTING,
    isConnecting: true,
    displayGrace: true,
    everOnline: true,
    serverState: ConnProbeState.WORKING,
    latencyMs: 12,
    lastFailureText: plain("同步设备状态超时，正在重连"),
  });
  const startCheck = vi.fn();
  const stopCheck = vi.fn();
  const reconnect = vi.fn();
  const host = document.createElement("div"); document.body.append(host);
  const root = createRoot(host);
  const push = () => [...host.querySelectorAll(".conn-check .mi")].find(row => row.textContent?.startsWith(message("connection.live_push")));
  const render = (cc: ConnCheckSummaryView) => (
    <ConnCheckScreenView
      cc={cc}
      machines={machines}
      serverHost="example.com"
      onStartCheck={startCheck}
      onStopCheck={stopCheck}
      onReconnect={reconnect}
      onClose={() => {}}
    />
  );
  try {
    await act(async () => root.render(render(initial)));
    expect(startCheck).toHaveBeenCalledTimes(1);
    expect(host.textContent).toContain("12 ms"); expect(host.textContent).toContain("34 ms");
    expect(push()?.textContent).toBe("实时推送重连中");
    expect(host.textContent).toContain("实时推送未连接，会话变化可能延迟");
    expect(host.textContent).toContain("同步设备状态超时，正在重连");
    const retry = [...host.querySelectorAll("button")].find(b => b.textContent === message("connection.reconnect_now"))!;
    await act(async () => retry.click());
    expect(reconnect).toHaveBeenCalledTimes(1);
    expect(startCheck).toHaveBeenCalledTimes(1);
    await act(async () => root.render(render(makeSummary({ connState: ConnState.CONNECTED, everOnline: true, serverState: ConnProbeState.WORKING, latencyMs: 12 }))));
    expect(push()?.textContent).toBe("实时推送已连接");
    expect(host.textContent).not.toContain("实时推送未连接");
    expect(host.textContent).not.toContain(message("connection.reconnect_now"));
    const measure = [...host.querySelectorAll("button")].find(b => b.textContent === message("connection.test_again"))!;
    await act(async () => measure.click());
    expect(startCheck).toHaveBeenCalledTimes(2);
    expect(reconnect).toHaveBeenCalledTimes(1);
  } finally {
    act(() => root.unmount()); host.remove();
  }
  expect(stopCheck).toHaveBeenCalledTimes(1);
});

it("renders UNAVAILABLE server state and core machine states", async () => {
  const machines = [
    create(MachineListCardViewSchema, {
      machineId: "mac",
      name: "MacBook",
      online: true,
      member: true,
      directReady: true,
      latency: create(MachineLatencyViewSchema, {
        state: MachineLatencyState.DONE,
        valueText: plain("22 ms"),
      }),
    }),
    create(MachineListCardViewSchema, {
      machineId: "vps",
      name: "VPS-dev",
      online: true,
      member: true,
      directReady: false,
      latency: create(MachineLatencyViewSchema, {
        state: MachineLatencyState.NOT_CHECKED,
        valueText: create(TextSchema, { key: "connection.not_checked" }),
      }),
    }),
  ];
  const startCheck = vi.fn();
  const host = document.createElement("div"); document.body.append(host);
  const root = createRoot(host);
  try {
    await act(async () => root.render(
      <ConnCheckScreenView
        cc={makeSummary({ serverState: ConnProbeState.UNAVAILABLE, serverFailureText: plain("服务器没有回应") })}
        machines={machines}
        serverHost="example.com"
        onStartCheck={startCheck}
        onReconnect={() => {}}
        onClose={() => {}}
      />,
    ));
    expect(startCheck).toHaveBeenCalledTimes(1);
    expect(host.textContent).toContain("服务器没有回应");
    expect(host.textContent).toContain("22 ms");
    expect(host.textContent).toContain(message("connection.not_checked"));
  } finally {
    act(() => root.unmount()); host.remove();
  }
});

it("shows the current attempt's step and ticking seconds without a failure warning", async () => {
  vi.useFakeTimers(); vi.setSystemTime(10_000);
  const machines = makeMachines();
  const host = document.createElement("div"); document.body.append(host);
  const root = createRoot(host);
  const render = (cc: ConnCheckSummaryView) => (
    <ConnCheckScreenView
      cc={cc}
      machines={machines}
      serverHost="example.com"
      onReconnect={() => {}}
      onClose={() => {}}
    />
  );
  try {
    await act(async () => root.render(render(makeSummary({
      connState: ConnState.RECONNECTING,
      isConnecting: true,
      everOnline: true,
      connStartedAtMs: 7_000n,
      connStep: plain("同步设备状态"),
    }))));
    expect(host.textContent).toContain("正在重连：同步设备状态，已 3 秒。");
    expect(host.textContent).not.toContain("会话变化可能延迟");
    await act(async () => { await vi.advanceTimersByTimeAsync(1000); });
    expect(host.textContent).toContain("已 4 秒。");
    await act(async () => root.render(render(makeSummary({
      connState: ConnState.RECONNECTING,
      isConnecting: true,
      everOnline: true,
      connStartedAtMs: 7_000n,
      connStep: plain("建立推送连接"),
    }))));
    expect(host.textContent).toContain("正在重连：建立推送连接，已 4 秒。");
    const restartAt = BigInt(Date.now());
    await act(async () => root.render(render(makeSummary({
      connState: ConnState.RECONNECTING,
      isConnecting: true,
      everOnline: true,
      connStartedAtMs: restartAt,
      connStep: plain("建立推送连接"),
    }))));
    expect(host.textContent).toContain("已 0 秒。");
    await act(async () => root.render(render(makeSummary({
      connState: ConnState.RECONNECTING,
      isConnecting: true,
      everOnline: true,
      connStartedAtMs: restartAt,
      connStep: plain("建立推送连接"),
      lastFailureText: plain("连接超时"),
    }))));
    expect(host.textContent).toContain("正在重连：建立推送连接，已 0 秒。上一次失败：连接超时");
    expect(host.textContent).not.toContain("会话变化可能延迟");
    await act(async () => root.render(render(makeSummary({
      connState: ConnState.RECONNECTING,
      isConnecting: true,
      everOnline: true,
      connStartedAtMs: restartAt,
      lastFailureText: plain("连接超时"),
    }))));
    expect(host.textContent).toContain("最近一次失败：连接超时");
    expect(host.textContent).not.toContain("正在重连：");
    expect(vi.getTimerCount()).toBe(0);
  } finally {
    await act(async () => root.unmount()); host.remove();
  }
});
