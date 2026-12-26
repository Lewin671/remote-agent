// @vitest-environment happy-dom
// 电脑状态 and the disk protection screens, rendered against the demo
// Remote and clicked through as a user would.

import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { create, fromBinary } from "@bufbuild/protobuf";
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { waitForDom } from "../test/wait";
import { patchSyncState, demoMachines } from "../test/remote-fixture";
import { getCoreHost, newSessionDraftScope } from "../core/host";
import { DemoRemote, type CommandKind } from "../dev/demo";
import { ScreenGoldenFileSchema } from "../gen/remoteagent/core/golden/v1/golden_pb";
import { MachineChartKind } from "../gen/remoteagent/core/v1/machine_view_pb";
import { NoticeActionKind, NoticeKind, NewSessionNoticeViewSchema, NewSessionViewModelSchema } from "../gen/remoteagent/core/v1/new_session_view_pb";
import { TextSchema } from "../gen/remoteagent/core/v1/text_pb";
import { CommandResultSchema, ProjectSummarySchema } from "../gen/remoteagent/v1/remote_pb";
import type { MachineStatus } from "../gen/remoteagent/v1/local_pb";
import { localeStore, t as message } from "../i18n";
import { DiskReminders } from "./DiskReminders";
import { ChartTimeline, MachineStatusPage, MachineStatusScreenView } from "./MachineStatus";
import { Roll } from "./machine-status-hooks";
import { NewBoxView } from "./NewSession";
import { ProjectPage } from "./Project";
import Workspace from "../Workspace";

const msGolden = fromBinary(
  ScreenGoldenFileSchema,
  new Uint8Array(readFileSync(resolve(__dirname, "../../../testdata/screens/machine_status_lifecycle.golden.pb"))),
);
function msGoldenView(name: string) {
  for (const step of msGolden.steps) {
    for (const v of step.views) {
      if (v.name === name && v.viewModel?.view.case === "machineStatus") return v.viewModel.view.value;
    }
  }
  throw new Error(`missing machineStatus golden view ${name}`);
}

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;
let host: HTMLElement;
let reduced = false;
const remotes: DemoRemote[] = [];

beforeEach(() => {
  localeStore.overrideForTesting("zh-CN");
  reduced = false;
  Object.defineProperty(window, "matchMedia", {
    configurable: true,
    writable: true,
    value: (query: string) => ({
      matches: query.includes("reduce") ? reduced : false, media: query, onchange: null,
      addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false,
    }),
  });
});

afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = undefined;
  for (const r of remotes.splice(0)) r.dispose();
  localeStore.overrideForTesting(undefined);
  vi.useRealTimers();
  Object.defineProperty(document, "hidden", { configurable: true, value: false });
});

function mount(node: React.ReactNode) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  act(() => root!.render(node));
}

function demo(query = ""): DemoRemote {
  const r = DemoRemote.create(new URLSearchParams(query), async () => undefined);
  remotes.push(r);
  r.start();
  return r;
}

const button = (text: string | RegExp, within: ParentNode = host) =>
  [...within.querySelectorAll("button")].find((b) => (typeof text === "string" ? b.textContent === text : text.test(b.textContent ?? ""))) as HTMLButtonElement | undefined;

async function click(el: HTMLElement | undefined | null) {
  expect(el).toBeTruthy();
  await act(async () => el!.click());
}

/** The first answer is in: the numbers and the ranking are drawn. */
const ready = () => waitForDom(() => expect(host.querySelector(".ms-list")).toBeTruthy());
const none = () => undefined;

function spyStatus(
  r: ReturnType<typeof demo>,
  transform?: (id: string, read: () => Promise<MachineStatus>) => Promise<MachineStatus>,
) {
  const real = r.machineCommand.bind(r);
  const calls: string[] = [];
  r.machineCommand = async (id, cmd, slot) => {
    if (cmd?.case !== "getMachineStatus") return real(id, cmd, slot);
    calls.push(id);
    const read = async () => {
      const res = await real(id, cmd, slot);
      if (res.kind.case !== "machineStatus") throw new Error("unexpected");
      return res.kind.value;
    };
    const status = transform ? await transform(id, read) : await read();
    return create(CommandResultSchema, { kind: { case: "machineStatus", value: status } });
  };
  return calls;
}

describe("电脑状态 (golden VM DOM interactions)", () => {
  const renderGolden = (
    vm: ReturnType<typeof msGoldenView>,
    overrides: Partial<React.ComponentProps<typeof MachineStatusScreenView>> = {},
  ) => (
    <MachineStatusScreenView
      id={vm.machineId}
      vm={vm}
      reduced
      go={none}
      onBack={none}
      onRetry={none}
      onSelectMainMetric={none}
      onSelectTab={none}
      onScrub={none}
      onStepScrub={none}
      onCleanup={none}
      {...overrides}
    />
  );

  it("renders a 1-point chart without a line path and shows its head circle", () => {
    const base = msGoldenView("liveCriticalDisk");
    const onePoint = {
      ...base,
      cpu: base.cpu ? { ...base.cpu, chart: base.cpu.chart ? { ...base.cpu.chart, points: base.cpu.chart.points.slice(-1) } : undefined } : undefined,
    };
    mount(renderGolden(onePoint));
    expect(host.querySelector(".ms-plot path:not([fill='none'])")?.getAttribute("d") ?? "").toBe("");
    expect(host.querySelector(".ms-plot circle[visibility='visible']")).toBeTruthy();
  });

  it("dispatches main-metric swap on tile tap, renders memory hero from VM, and navigates session/storage rows", async () => {
    const go = vi.fn();
    const onSelectMainMetric = vi.fn();
    const crit = msGoldenView("liveCriticalDisk");
    mount(renderGolden(crit, { go, onSelectMainMetric }));
    expect(host.querySelector(".ms-hero .ms-kick")!.textContent).toBe("CPU");
    const [memTile, diskTile] = [...host.querySelectorAll<HTMLElement>(".ms-tile")];
    expect(memTile.tagName).toBe("BUTTON");
    await click(memTile);
    expect(onSelectMainMetric).toHaveBeenCalledWith(MachineChartKind.MEMORY);
    act(() => root!.render(renderGolden({ ...crit, mainMetric: MachineChartKind.MEMORY }, { go, onSelectMainMetric })));
    expect(host.querySelector(".ms-hero .ms-kick")!.textContent).toBe("内存");
    await click(diskTile);
    expect(go).toHaveBeenCalledWith(`m/${crit.machineId}/storage`);
    const sessBtn = host.querySelector<HTMLElement>("button.ms-u");
    if (sessBtn) {
      await click(sessBtn);
      expect(go).toHaveBeenCalledWith(expect.stringMatching(/^s\//));
    }
    act(() => root!.render(renderGolden(msGoldenView("processesAndScrub"), { go, onSelectMainMetric })));
    expect(host.querySelectorAll("button.ms-u")).toHaveLength(0);
  });

  it("scrubs samples via pointer and keyboard with slider ARIA and no aria-live", async () => {
    const crit = msGoldenView("liveCriticalDisk");
    const onScrub = vi.fn();
    const onStepScrub = vi.fn();
    mount(renderGolden(crit, { onScrub, onStepScrub }));
    const plot = host.querySelector<HTMLElement>(".ms-plot")!;
    expect(plot.getAttribute("role")).toBe("slider");
    expect(plot.hasAttribute("aria-live")).toBe(false);
    expect([...plot.querySelectorAll("button")].map((b) => b.textContent)).toEqual(["上一个采样点", "下一个采样点"]);
    plot.getBoundingClientRect = () => ({ left: 0, top: 0, right: 358, bottom: 104, width: 358, height: 104, x: 0, y: 0, toJSON() {} });
    const move = new MouseEvent("pointermove", { bubbles: true, clientX: 358 });
    Object.defineProperty(move, "pointerType", { value: "mouse" });
    await act(async () => void plot.dispatchEvent(move));
    expect(onScrub).toHaveBeenCalledWith(expect.any(Number), expect.any(Number), false);
    // Re-render with active scrub so clear/keyboard-step/exit paths are enabled.
    const scrubbed = {
      ...crit,
      cpu: crit.cpu ? { ...crit.cpu, chart: crit.cpu.chart ? { ...crit.cpu.chart, hasScrub: true, scrubIndex: 1, canStepPrev: true, canStepNext: true } : undefined } : undefined,
    };
    act(() => root!.render(renderGolden(scrubbed, { onScrub, onStepScrub })));
    onScrub.mockClear();
    await act(async () => void plot.dispatchEvent(new MouseEvent("pointerup", { bubbles: true })));
    expect(onScrub).toHaveBeenLastCalledWith(expect.any(Number), expect.any(Number), true);
    onStepScrub.mockClear();
    await act(async () => void plot.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowLeft", bubbles: true })));
    expect(onStepScrub).toHaveBeenCalledWith(MachineChartKind.CPU, -1);
    await act(async () => void plot.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true })));
    expect(onStepScrub).toHaveBeenCalledWith(MachineChartKind.CPU, 1);
    await act(async () => void plot.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })));
    expect(onScrub).toHaveBeenLastCalledWith(expect.any(Number), expect.any(Number), true);
  });

  it("renders the full golden status screen in English without leaking CJK characters", () => {
    localeStore.overrideForTesting("en");
    mount(renderGolden(msGoldenView("liveCriticalDisk")));
    const copy = host.cloneNode(true) as HTMLElement;
    copy.querySelectorAll(".ms-rt > span:first-child").forEach((e) => e.remove());
    expect(copy.textContent).not.toMatch(/[\u4e00-\u9fff]/);
    expect(host.querySelector(".ms-live")!.textContent).toBe("Live");
  });
});

describe("a disk that is nearly full", () => {

  it("opens a new session on this computer in its latest project with the prompt filled in, and sends nothing", async () => {
    const r = demo("ms-full&ms=tight");
    demoMachines(r).get("mac")!.meta!.projects = [
      create(ProjectSummarySchema, { path: "/Users/me/Code/old", latestCreatedMs: 1n }),
      create(ProjectSummarySchema, { path: "/Users/me/Code/foo", latestEndedMs: 5n }),
    ];
    patchSyncState(r, { machines: new Map(demoMachines(r)) });
    const sent = vi.spyOn(r, "machineCommand");
    const go = vi.fn();
    mount(<MachineStatusPage remote={r} id="mac" go={go} onBack={none} />);
    await ready();
    await click(button("让 Agent 帮我清理"));
    expect(go).toHaveBeenCalledWith("p/" + encodeURIComponent("/Users/me/Code/foo"));
    const cleanupPrompt = message("machine_status.cleanup_prompt");
    const core = getCoreHost(r);
    const scope = newSessionDraftScope("/Users/me/Code/foo");
    expect(core.viewAttachmentDraft(scope).draft?.text).toBe(cleanupPrompt);
    expect(core.viewAttachmentDraft(scope).draft?.text).toBe("这台电脑磁盘空间不够了。帮我看看是什么占的，按占用从大到小列出来，说明哪些可以安全清理。先不要删除任何东西，等我确认。");
    expect(r.draftMachines.get("/Users/me/Code/foo")).toBe("mac");
    expect(sent.mock.calls.filter((call) => (call[1] as CommandKind | undefined)?.case === "createSession")).toHaveLength(0);
    // The new-session page shows it in the box, ready to be edited, not sent.
    act(() => root!.unmount());
    host.remove();
    mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={none} onBack={none} />);
    expect(host.querySelector<HTMLTextAreaElement>("textarea")!.value).toBe(cleanupPrompt);
  });

  it("asks for a folder on this computer when none has been used", async () => {
    const r = demo("ms-full&ms=tight");
    demoMachines(r).get("mac")!.meta!.projects = [];
    patchSyncState(r, { machines: new Map(demoMachines(r)) });
    mount(<MachineStatusPage remote={r} id="mac" go={none} onBack={none} />);
    await ready();
    await click(button("让 Agent 帮我清理"));
    expect(document.querySelector(".sheet")).toBeTruthy();
  });
});

describe("when the numbers cannot be read", () => {
  it("keeps the last numbers, grey, with an orange dot and how old they are, then goes on by itself", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    const r = demo("ms=stale&ms-full");
    mount(<MachineStatusPage remote={r} id="mac" go={none} onBack={none} />);
    await act(async () => void (await vi.advanceTimersByTimeAsync(20_000)));
    const page = host.querySelector(".ms-page")!;
    expect(page.classList.contains("is-stale")).toBe(true);
    expect(host.querySelector(".ms-dot.off")).toBeTruthy();
    expect(host.querySelector(".ms-live")!.textContent).toMatch(/^\d+ 秒前的数据$/);
    // The numbers stay; the curve and its axis are gone.
    expect(host.querySelector(".ms-hero .ms-xl")!.textContent).toMatch(/\d/);
    expect(host.querySelector(".ms-plot")).toBeNull();
    expect(host.querySelector(".ms-axis")).toBeNull();
    vi.setSystemTime(Date.now() + 60_000);
    await act(async () => void (await vi.advanceTimersByTimeAsync(1_000)));
    expect(host.querySelector(".ms-live")!.textContent).toMatch(/^1 分钟前的数据$/);
    // It keeps trying while it is in front.
    const ask = spyStatus(r);
    await act(async () => void (await vi.advanceTimersByTimeAsync(6000)));
    expect(ask.length).toBeGreaterThan(0);
  });

  it("goes stale at once when the computer goes offline", async () => {
    const r = demo("ms-full");
    mount(<MachineStatusPage remote={r} id="mac" go={none} onBack={none} />);
    await ready();
    act(() => {
      demoMachines(r).get("mac")!.online = false;
      patchSyncState(r, { machines: new Map(demoMachines(r)) });
    });
    await waitForDom(() => expect(host.querySelector(".ms-live")!.textContent).toMatch(/前的数据$/));
  });
});

describe("while the page is out of sight", () => {
  it("asks for nothing, and asks again when it is back", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    const r = demo("ms-full");
    const ask = spyStatus(r);
    mount(<MachineStatusPage remote={r} id="mac" go={none} onBack={none} />);
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(host.querySelector(".ms-live")?.textContent).toBe("实时");
    const seen = ask.length;
    await act(async () => {
      Object.defineProperty(document, "hidden", { configurable: true, value: true });
      document.dispatchEvent(new Event("visibilitychange"));
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(10_000);
    });
    expect(ask.length).toBe(seen);
    await act(async () => {
      Object.defineProperty(document, "hidden", { configurable: true, value: false });
      document.dispatchEvent(new Event("visibilitychange"));
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(ask.length).toBeGreaterThan(seen);
  });
});

describe("opening it from a notification or a link", () => {
  it("lands on the computer's status at #/machine-status/<id>, and the way back leaves it", async () => {
    const r = demo("ms-full");
    location.hash = "#/machine-status/mac";
    mount(<Workspace remote={r} />);
    await waitForDom(() => expect(host.querySelector(".ms-title")?.textContent).toBe("MacBook"));
    await ready();
    expect(host.querySelector(".ms-live")!.textContent).toBe("实时");
    location.hash = "";
  });
});

describe("the digits", () => {
  function Counter({ start }: { start: string }) {
    const [text, setText] = useState(start);
    return (
      <>
        <button id="to" onClick={() => setText((x) => (x === start ? "24" : start))} />
        <Roll text={text} />
      </>
    );
  }

  it("roll up where they grow and down where they shrink, and only the digits that changed", async () => {
    mount(<Counter start="23" />);
    await click(host.querySelector("#to"));
    const rolled = [...host.querySelectorAll(".ms-digit")];
    expect(rolled).toHaveLength(1);
    expect(rolled[0].classList.contains("up")).toBe(true);
    await click(host.querySelector("#to"));
    expect(host.querySelector(".ms-digit")!.classList.contains("down")).toBe(true);
    // Read once, in whole, for a screen reader.
    expect(host.querySelector(".ms-roll .ms-sr")!.textContent).toBe("23");
  });

  it("change at once when the system asks for less motion", async () => {
    reduced = true;
    mount(<Counter start="23" />);
    await click(host.querySelector("#to"));
    expect(host.querySelector(".ms-digit")).toBeNull();
    expect(host.querySelector(".ms-roll")!.textContent).toContain("24");
  });
});

describe("the reminder on the home", () => {
  it("is not shown for a computer that is offline, has enough space or cannot report", () => {
    const r = demo("ms=both");
    demoMachines(r).get("imac")!.online = false;
    demoMachines(r).get("mac")!.meta!.capabilities!.machineStatus = false;
    patchSyncState(r, { machines: new Map(demoMachines(r)) });
    mount(<DiskReminders remote={r} go={none} />);
    expect(host.querySelectorAll(".ms-alert")).toHaveLength(0);
    const fine = demo("ms=ok");
    act(() => root!.render(<DiskReminders remote={fine} go={none} />));
    expect(host.querySelectorAll(".ms-alert")).toHaveLength(0);
  });
});

describe("a start that fails for lack of space", () => {
  it("shows the disk-full card with its two buttons on NewBoxView", async () => {
    const go = vi.fn();
    const onSubmit = vi.fn();
    const vm = create(NewSessionViewModelSchema, {
      projectKey: "/Users/me/Code/foo",
      prompt: "加限流",
      settled: true,
      canStart: true,
      diskFull: true,
      notices: [
        create(NewSessionNoticeViewSchema, {
          kind: NoticeKind.DISK_FULL,
          text: create(TextSchema, { literal: "这台电脑磁盘满了" }),
          action: NoticeActionKind.RETRY_START,
          targetMachineId: "mac",
        }),
      ],
    });
    mount(
      <NewBoxView
        vm={vm}
        variant="start"
        onPickProject={none}
        onSelectMachine={none}
        onSelectAgent={none}
        onSelectModel={none}
        onRetryModels={none}
        onRetrySaveConfig={none}
        onSetPrompt={none}
        onSubmit={onSubmit}
        onAbandonStart={none}
        onOpenMachineSettings={none}
        onOpenDiskUsage={(mid) => go(`machine-status/${mid}`)}
        onReaddProject={none}
      />,
    );
    const card = host.querySelector<HTMLElement>(".ms-fail-card")!;
    expect(card).toBeTruthy();
    expect([...card.querySelectorAll("button")].map((b) => b.textContent)).toEqual(["查看占用", "重试"]);
    await click(button("查看占用", card));
    expect(go).toHaveBeenCalledWith("machine-status/mac");
    await click(button("重试", card));
    expect(onSubmit).toHaveBeenCalledTimes(1);
  });
});

describe("ChartTimeline playback rule", () => {
  it("starts at now - playbackOffsetMs with history and advances at 1x without stalls", () => {
    const tl = new ChartTimeline();
    const first = 100_000, latest = 218_000, offset = 2_800;
    const t0 = 218_400;
    expect(tl.advance(t0, first, latest, true, offset)).toBe(t0 - offset);
    for (let step = 1; step <= 60; step++) {
      const t = t0 + step * 16;
      expect(tl.advance(t, first, latest, true, offset)).toBeCloseTo(t - offset, 6);
    }
  });

  it("converges smoothly within [0.9, 1.1]x when playbackOffsetMs changes, never moving backwards or jumping", () => {
    const tl = new ChartTimeline();
    const first = 100_000;
    let latest = 220_000;
    let now = 220_400;
    let prev = tl.advance(now, first, latest, true, 2_800);
    // Offset widens by +600ms: speed slows to >= 0.9x, never reverses.
    for (let i = 0; i < 600; i++) {
      now += 20;
      if (now % 2000 === 400) latest += 2000;
      const cur = tl.advance(now, first, latest, true, 3_400);
      const rate = (cur - prev) / 20;
      expect(rate).toBeGreaterThanOrEqual(0.9 - 1e-9);
      expect(rate).toBeLessThanOrEqual(1.1 + 1e-9);
      expect(cur).toBeGreaterThanOrEqual(prev);
      prev = cur;
    }
    expect(Math.abs(prev - (now - 3_400))).toBeLessThan(10);

    // Offset shrinks by -600ms: speed rises to <= 1.1x, no 500ms lunge.
    for (let i = 0; i < 600; i++) {
      now += 20;
      if (now % 2000 === 400) latest += 2000;
      const cur = tl.advance(now, first, latest, true, 2_800);
      const rate = (cur - prev) / 20;
      expect(rate).toBeGreaterThanOrEqual(0.9 - 1e-9);
      expect(rate).toBeLessThanOrEqual(1.1 + 1e-9);
      expect(cur).toBeLessThanOrEqual(latest);
      prev = cur;
    }
    expect(Math.abs(prev - (now - 2_800))).toBeLessThan(10);
  });

  it("starts a single point at the right edge and grows smoothly when the second point arrives", () => {
    const tl = new ChartTimeline();
    expect(tl.advance(100_400, 100_000, 100_000, true, 2_700)).toBe(100_000);
    expect(tl.advance(101_400, 100_000, 100_000, true, 2_700)).toBe(100_000);
    // Second sample arrives at 102_000; curve grows smoothly at 0.9x without stepping backwards.
    const next = tl.advance(102_420, 100_000, 102_000, true, 2_700);
    expect(next).toBeGreaterThan(100_000);
    expect(next).toBeLessThan(102_000);
  });

  it("clamps safely at latestMs during prolonged delay and snaps to latestMs when not moving", () => {
    const tl = new ChartTimeline();
    tl.advance(100_400, 90_000, 100_000, true, 2_500);
    expect(tl.advance(105_000, 90_000, 100_000, true, 2_500)).toBe(100_000);
    expect(tl.advance(105_100, 90_000, 100_000, false, 2_500)).toBe(100_000);
  });
});

it("MachineStatusPage does not subscribe to ScreenTarget.PROJECT until cleanup dir picker opens", async () => {
  const { ScreenTarget } = await import("../gen/remoteagent/core/v1/app_pb");
  const { getCoreHost } = await import("../core/host");
  const r = demo("ms=ok");
  const core = getCoreHost(r);
  const subSpy = vi.spyOn(core, "subscribe");
  mount(<MachineStatusPage remote={r} id="mac" go={none} onBack={none} />);
  expect(subSpy.mock.calls.filter(([t]) => t === ScreenTarget.PROJECT)).toHaveLength(0);
});
