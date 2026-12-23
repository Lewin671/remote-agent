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
    serverHost: "example.com",
    localNetworkText: create(TextSchema, { key: "connection.working" }),
    localNetworkDot: MachineStatusDot.GREEN_LIVE,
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
      cc.serverValueText = plain("12 ms");
    } else if (cc.serverState === ConnProbeState.UNAVAILABLE) {
      cc.serverValueText = plain("服务器没有回应");
    }
  }
  if (!cc.serverDot && cc.serverState === ConnProbeState.WORKING) {
    cc.serverDot = MachineStatusDot.GREEN_LIVE;
  }
  if (!cc.disconnectedHintText && cc.connState !== ConnState.CONNECTED) {
    cc.disconnectedHintText = plain("实时推送未连接。");
  }
  return cc;
}

it("shows a disconnected push stream even when server and computer round trips succeed", async () => {
  const machines = makeMachines();
  const initial = makeSummary({
    connState: ConnState.RECONNECTING,
    isConnecting: true,
    serverState: ConnProbeState.WORKING,
    serverValueText: plain("12 ms"),
    disconnectedHintText: plain("实时推送未连接，会话变化可能延迟。最近一次失败：同步设备状态超时，正在重连"),
  });
  const startCheck = vi.fn();
  const stopCheck = vi.fn();
  const reconnect = vi.fn();
  const host = document.createElement("div"); document.body.append(host);
  const root = createRoot(host);
  const push = () => [...document.querySelectorAll(".conn-check .mi")].find(row => row.textContent?.startsWith(message("connection.live_push")));
  const render = (cc: ConnCheckSummaryView) => (
    <ConnCheckScreenView
      cc={cc}
      machines={machines}
      onStartCheck={startCheck}
      onStopCheck={stopCheck}
      onReconnect={reconnect}
      onClose={() => {}}
    />
  );
  try {
    await act(async () => root.render(render(initial)));
    expect(startCheck).toHaveBeenCalledTimes(1);
    expect(document.body.textContent).toContain("12 ms"); expect(document.body.textContent).toContain("34 ms");
    expect(push()?.textContent).toBe("实时推送重连中");
    expect(document.body.textContent).toContain("实时推送未连接，会话变化可能延迟");
    expect(document.body.textContent).toContain("同步设备状态超时，正在重连");
    const retry = [...document.querySelectorAll("button")].find(b => b.textContent === message("connection.reconnect_now"))!;
    await act(async () => retry.click());
    expect(reconnect).toHaveBeenCalledTimes(1);
    expect(startCheck).toHaveBeenCalledTimes(1);
    await act(async () => root.render(render(makeSummary({ connState: ConnState.CONNECTED, serverState: ConnProbeState.WORKING, serverValueText: plain("12 ms") }))));
    expect(push()?.textContent).toBe("实时推送已连接");
    expect(document.body.textContent).not.toContain("实时推送未连接");
    expect(document.body.textContent).not.toContain(message("connection.reconnect_now"));
    const measure = [...document.querySelectorAll("button")].find(b => b.textContent === message("connection.test_again"))!;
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
        cc={makeSummary({ serverState: ConnProbeState.UNAVAILABLE, serverValueText: plain("服务器没有回应") })}
        machines={machines}
        onStartCheck={startCheck}
        onReconnect={() => {}}
        onClose={() => {}}
      />,
    ));
    expect(startCheck).toHaveBeenCalledTimes(1);
    expect(document.body.textContent).toContain("服务器没有回应");
    expect(document.body.textContent).toContain("22 ms");
    expect(document.body.textContent).toContain(message("connection.not_checked"));
  } finally {
    act(() => root.unmount()); host.remove();
  }
});
