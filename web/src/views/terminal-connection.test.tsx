// @vitest-environment happy-dom
import { act } from "react";
import { demoSessions } from "../test/remote-fixture";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { DemoRemote } from "../dev/demo";
import { getCoreHost, TerminalStateReason } from "../core/host";
import { TimerKind } from "../gen/remoteagent/core/v1/app_pb";
import { TermConfirmKind, TerminalOpenError, type Remote } from "../remote";
import { fitTerminalCols, terminalCellWidth, terminalFontSize, TerminalView } from "./Terminal";

const terminal = vi.hoisted(() => ({ writes: vi.fn(), resize: vi.fn(), appCursor: false, dataHandler: undefined as ((s: string) => void) | undefined }));
vi.mock("@xterm/xterm", () => ({ Terminal: class {
  cols = 80; rows = 24; element?: HTMLElement; textarea?: HTMLTextAreaElement;
  get modes() { return { applicationCursorKeysMode: terminal.appCursor }; }
  constructor(readonly options: { fontSize: number }) {}
  open(el: HTMLElement) {
    this.element = el;
    const ta = document.createElement("textarea");
    ta.className = "xterm-helper-textarea";
    el.appendChild(ta);
    this.textarea = ta;
  }
  attachCustomWheelEventHandler() {}
  onData(cb: (s: string) => void) { terminal.dataHandler = cb; return { dispose() {} }; }
  resize(cols: number, rows: number) { this.cols = cols; this.rows = rows; terminal.resize(cols, rows); }
  write(data: Uint8Array, done?: () => void) { terminal.writes(data); done?.(); }
  reset() {} dispose() {}
  focus() { this.textarea?.focus(); }
  blur() { this.textarea?.blur(); }
} }));
(globalThis as any).IS_REACT_ACT_ENVIRONMENT = true;
let root: Root | undefined, host: HTMLDivElement;
const remotes: DemoRemote[] = [];
const track = (r: DemoRemote) => { remotes.push(r); return r; };
afterEach(async () => {
  if (root) await act(async () => root!.unmount()); root = undefined;
  host?.remove();
  for (const r of remotes.splice(0)) r.dispose();
  vi.restoreAllMocks(); vi.unstubAllGlobals(); vi.useRealTimers();
});
function setMainOnline(remote: DemoRemote, online: boolean) {
  remote.setDemoMainOnline(online);
}
async function mount(firstFrame = true) {
  vi.useFakeTimers();
  let hidden = false, width = 600;
  vi.spyOn(document, "hidden", "get").mockImplementation(() => hidden);
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockImplementation(() => width);
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(480);
  const observers: { callback: (entries: unknown[]) => void; elements: Element[] }[] = [];
  vi.stubGlobal("ResizeObserver", class {
    private observation: (typeof observers)[number];
    constructor(callback: (entries: unknown[]) => void) { this.observation = { callback, elements: [] }; observers.push(this.observation); }
    observe(el: Element) { this.observation.elements.push(el); } disconnect() {}
  });
  terminal.writes.mockClear(); terminal.resize.mockClear(); terminal.appCursor = false;
  const remote = track(DemoRemote.create(new URLSearchParams())); remote.start();
  let frame!: Parameters<Remote["openTerminal"]>[1];
  let end!: Parameters<Remote["openTerminal"]>[2];
  let onStateChange: Parameters<Remote["openTerminal"]>[4];
  const close = vi.fn(), sendInput = vi.fn(), sendResize = vi.fn(), sendHistory = vi.fn(), confirmRebuild = vi.fn();
  const open = vi.spyOn(remote, "openTerminal").mockImplementation(async (_sid, receive, onClose, _sig, onState) => {
    frame = receive; end = onClose; onStateChange = onState; return { close, sendInput, sendResize, sendHistory, confirmRebuild };
  });
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  await act(async () => root!.render(<TerminalView remote={remote} session={demoSessions(remote).get("s-run")!} />));
  if (firstFrame) await act(async () => { await frame({ kind: { case: "snapshot", value: { cols: 80, rows: 24, data: new Uint8Array([65]) } } } as never); });
  sendInput.mockClear(); sendResize.mockClear(); sendHistory.mockClear();
  const layout = (value: number, paneHeight = 480, screenHeight = 480) => {
    width = value;
    for (const o of observers) o.callback(o.elements.map(el => {
      const height = el.classList.contains("term") ? 480 : el.classList.contains("tpan") ? paneHeight : screenHeight;
      return { target: el, contentRect: { width, height }, borderBoxSize: [{ inlineSize: width, blockSize: height }] };
    }));
  };
  return { remote, open, close, sendInput, sendResize, sendHistory, confirmRebuild, observers, get frame() { return frame; }, get end() { return end; }, get onStateChange() { return onStateChange; }, hide: (value: boolean) => { hidden = value; }, resize: layout, layout };
}
it("keeps the healthy independent terminal through hiding and main reconnects", async () => {
  const { remote, open, close, frame, hide } = await mount();
  await act(async () => { hide(true); document.dispatchEvent(new Event("visibilitychange")); });
  expect(close).not.toHaveBeenCalled(); expect(open).toHaveBeenCalledTimes(1);
  await act(async () => { await frame({ kind: { case: "output", value: new Uint8Array([66]) } } as never); });
  expect(terminal.writes).toHaveBeenLastCalledWith(new Uint8Array([66]));
  await act(async () => { setMainOnline(remote, false); });
  expect(close).not.toHaveBeenCalled();
  await act(async () => { setMainOnline(remote, true); });
  expect(open).toHaveBeenCalledTimes(1);
  expect(terminal.writes).toHaveBeenLastCalledWith(new Uint8Array([66]));
});
it("does not resize tmux while hidden, including a refit already scheduled before hiding", async () => {
  const { sendResize, hide, resize } = await mount();
  resize(700); hide(true);
  await act(async () => vi.advanceTimersByTimeAsync(200));
  expect(sendResize).not.toHaveBeenCalled();
  resize(800); await act(async () => vi.advanceTimersByTimeAsync(200));
  expect(sendResize).not.toHaveBeenCalled();
  await act(async () => { hide(false); document.dispatchEvent(new Event("visibilitychange")); });
  await act(async () => vi.advanceTimersByTimeAsync(200));
  expect(sendResize).toHaveBeenCalledTimes(1);
});

it("defers the first fit of a terminal reopened in the background until visible", async () => {
  const state = await mount();
  await act(async () => { state.hide(true); document.dispatchEvent(new Event("visibilitychange")); });
  await act(async () => {
    setMainOnline(state.remote, false);
    state.end("closed");
  });
  expect(state.open).toHaveBeenCalledTimes(1);
  await act(async () => { setMainOnline(state.remote, true); });
  expect(state.open).toHaveBeenCalledTimes(2);
  await act(async () => { await state.frame({ kind: { case: "snapshot", value: { cols: 80, rows: 24, data: new Uint8Array([65]) } } } as never); });
  expect(state.sendResize).not.toHaveBeenCalled();
  await act(async () => { state.hide(false); document.dispatchEvent(new Event("visibilitychange")); });
  expect(state.sendResize).toHaveBeenCalledTimes(1);
});

it("measures the first fit only once the strip above the live terminal is on screen", async () => {
  const { frame, layout, sendResize } = await mount(false);
  await act(async () => {
    await frame({ kind: { case: "snapshot", value: { cols: 80, rows: 24, data: new Uint8Array([65]) } } } as never);
    layout(600);
    expect(host.querySelector(".ttool")).toBeNull();
    expect(sendResize).not.toHaveBeenCalled();
  });
  expect(host.querySelector(".ttool")).not.toBeNull();
  expect(sendResize).toHaveBeenCalledTimes(1);
});

it("reopens a hidden terminal after offline arrives in the same turn as close once main returns", async () => {
  const state = await mount();
  await act(async () => { state.hide(true); document.dispatchEvent(new Event("visibilitychange")); });
  await act(async () => {
    state.end("closed");
    setMainOnline(state.remote, false);
  });
  expect(state.open).toHaveBeenCalledTimes(1);
  await act(async () => { setMainOnline(state.remote, true); });
  expect(state.open).toHaveBeenCalledTimes(2);
  await act(async () => { await state.frame({ kind: { case: "snapshot", value: { cols: 80, rows: 24, data: new Uint8Array([65]) } } } as never); });
  expect(state.sendResize).not.toHaveBeenCalled();
  await act(async () => { state.hide(false); document.dispatchEvent(new Event("visibilitychange")); });
  expect(state.sendResize).toHaveBeenCalledTimes(1);
});

it("keeps the first screen out of sight until it is fitted to the pane, or for a moment at most", async () => {
  const vm = vi;
  vm.useFakeTimers();
  vm.spyOn(document, "hidden", "get").mockReturnValue(false);
  vm.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(600);
  vm.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(480);
  vm.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });
  const remote = track(DemoRemote.create(new URLSearchParams())); remote.start();
  let frame!: Parameters<Remote["openTerminal"]>[1];
  vi.spyOn(remote, "openTerminal").mockImplementation(async (_sid, receive) => { frame = receive; return { close: vi.fn(), sendInput: vi.fn(), sendResize: vi.fn(), sendHistory: vi.fn() }; });
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  await act(async () => root!.render(<TerminalView remote={remote} session={demoSessions(remote).get("s-run")!} />));
  const pane = () => host.querySelector(".tpan")!;
  expect(pane().classList.contains("unfit")).toBe(true);
  await act(async () => { await frame({ kind: { case: "snapshot", value: { cols: 80, rows: 24, data: new Uint8Array([65]) } } } as never); });
  expect(pane().classList.contains("unfit")).toBe(true);
  await act(async () => vi.advanceTimersByTimeAsync(899));
  expect(pane().classList.contains("unfit")).toBe(true);
  await act(async () => vi.advanceTimersByTimeAsync(2));
  expect(pane().classList.contains("unfit")).toBe(false);
});

it("shows the first screen as soon as the fitted one is in", async () => {
  const vm = vi;
  vm.useFakeTimers();
  vm.spyOn(document, "hidden", "get").mockReturnValue(false);
  vm.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(600);
  vm.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(480);
  vm.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });
  const remote = track(DemoRemote.create(new URLSearchParams())); remote.start();
  let frame!: Parameters<Remote["openTerminal"]>[1];
  const sendResize = vi.fn();
  vi.spyOn(remote, "openTerminal").mockImplementation(async (_sid, receive) => { frame = receive; return { close: vi.fn(), sendInput: vi.fn(), sendResize, sendHistory: vi.fn() }; });
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  await act(async () => root!.render(<TerminalView remote={remote} session={demoSessions(remote).get("s-run")!} />));
  const pane = () => host.querySelector(".tpan")!;
  const snapshot = (cols: number, rows = 24) => act(async () => { await frame({ kind: { case: "snapshot", value: { cols, rows, data: new Uint8Array([65]) } } } as never); });
  await snapshot(80, 24);
  expect(pane().classList.contains("unfit")).toBe(true);
  // The fit was asked for; the computer's answer is a screen of the requested size.
  const [fitCols, fitRows] = sendResize.mock.calls.at(-1) as [number, number];
  await snapshot(fitCols, fitRows);
  expect(pane().classList.contains("unfit")).toBe(false);
});

it("keeps the terminal prompt at the bottom when its pane shrinks, without resizing tmux for height", async () => {
  const state = await mount();
  const screen = host.querySelector<HTMLElement>(".tpan > div")!;
  await act(async () => state.layout(600, 300, 700));
  expect(screen.style.marginTop).toBe("-400px");
  // When disconnected into framed FAILED, keep row 1 anchored at the top so the
  // failure strip / expanded details never clip the top row under .tpan.
  await act(async () => { state.end("protocol mismatch", TerminalStateReason.PROTOCOL_MISMATCH); });
  expect(screen.style.marginTop).toBe("0px");
  await act(async () => state.layout(600, 260, 700));
  expect(screen.style.marginTop).toBe("0px");
  await act(async () => state.layout(600, 800, 700));
  expect(screen.style.marginTop).toBe("0px");
  await act(async () => vi.advanceTimersByTimeAsync(200));
  expect(state.sendResize).not.toHaveBeenCalled();
});

it("recovers a terminal leg that closes after the main path is already online via Core timer", async () => {
  const vm = await mount();
  await act(async () => { setMainOnline(vm.remote, false); });
  await act(async () => { setMainOnline(vm.remote, true); });
  expect(vm.open).toHaveBeenCalledTimes(1);
  await act(async () => { vm.end("late loss"); });
  expect(host.querySelector(".tcap")?.textContent).toContain("正在重新连接");
  expect(host.querySelector(".tchip")).toBeNull();
  expect(vm.open).toHaveBeenCalledTimes(1);
  const tid = vm.open.mock.calls[0]?.[5] as string;
  await act(async () => {
    getCoreHost(vm.remote).fireActiveTimer(TimerKind.UI_TRANSIENT, `term-ui:reopen:${tid}`);
  });
  expect(vm.open).toHaveBeenCalledTimes(2);
  expect(terminal.writes).toHaveBeenCalledTimes(1);
  expect(vm.sendInput).not.toHaveBeenCalled();
});

it("reopens after an opening failure when main transitions from offline to online", async () => {
  vi.spyOn(document, "hidden", "get").mockReturnValue(false);
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(600);
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(480);
  vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });
  const remote = track(DemoRemote.create(new URLSearchParams())); remote.start();
  const open = vi.spyOn(remote, "openTerminal")
    .mockRejectedValueOnce(Error("initial opening failure"))
    .mockResolvedValueOnce({ close: vi.fn(), sendInput: vi.fn(), sendResize: vi.fn(), sendHistory: vi.fn() });
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  const session = demoSessions(remote).get("s-run")!;
  await act(async () => root!.render(<TerminalView remote={remote} session={session} />));
  expect(open).toHaveBeenCalledTimes(1);
  // Transitions offline -> online should reopen even though the first attempt never opened.
  await act(async () => { setMainOnline(remote, false); });
  expect(open).toHaveBeenCalledTimes(1);
  await act(async () => { setMainOnline(remote, true); });
  expect(open).toHaveBeenCalledTimes(2);
});

it("does not open a newly selected session while offline, and opens it once online", async () => {
  vi.spyOn(document, "hidden", "get").mockReturnValue(false);
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(600);
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(480);
  vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });
  const remote = track(DemoRemote.create(new URLSearchParams()));
  await act(async () => { remote.start(); });
  setMainOnline(remote, false);
  const openedSids: string[] = [];
  vi.spyOn(remote, "openTerminal").mockImplementation(async (sid) => {
    openedSids.push(sid);
    return { close: vi.fn(), sendInput: vi.fn(), sendResize: vi.fn(), sendHistory: vi.fn() };
  });
  const s1 = demoSessions(remote).get("s-run")!;
  const s2 = { ...s1, id: "s-next" };
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  await act(async () => root!.render(<TerminalView remote={remote} session={s1} />));
  expect(openedSids).toEqual([]);
  // Switching session while offline must still not open in the background.
  await act(async () => root!.render(<TerminalView remote={remote} session={s2} />));
  expect(openedSids).toEqual([]);
  // Once main becomes online, only the newly selected session opens.
  await act(async () => { setMainOnline(remote, true); });
  expect(openedSids).toEqual(["s-next"]);
});

it("renders failed empty state without frame, details toggle, retry, and compact bottom bar with frame", async () => {
  vi.spyOn(document, "hidden", "get").mockReturnValue(false);
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(600);
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(480);
  vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });
  const remote = track(DemoRemote.create(new URLSearchParams())); remote.start();
  let frame!: Parameters<Remote["openTerminal"]>[1];
  let end!: Parameters<Remote["openTerminal"]>[2];
  const open = vi.spyOn(remote, "openTerminal")
    .mockRejectedValueOnce(new TerminalOpenError("protocol mismatch detail", TerminalStateReason.PROTOCOL_MISMATCH))
    .mockImplementationOnce(async (_sid, receive, onClose) => {
      frame = receive; end = onClose;
      return { close: vi.fn(), sendInput: vi.fn(), sendResize: vi.fn(), sendHistory: vi.fn() };
    });
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  await act(async () => root!.render(<TerminalView remote={remote} session={demoSessions(remote).get("s-run")!} />));

  // No frame received -> centered empty state, no toolbar chip, no framed bottom bar.
  expect(host.querySelector(".tchip")).toBeNull();
  expect(host.querySelector(".tfbar")).toBeNull();
  const empty = host.querySelector(".tempty")!;
  expect(empty).not.toBeNull();
  expect(empty.querySelector("b")?.textContent).toBe("终端没连上");
  const detBtn = empty.querySelector<HTMLButtonElement>(".tdet-btn")!;
  expect(detBtn.textContent).toBe("详情");
  await act(async () => { detBtn.click(); });
  expect(empty.querySelector(".tdet-box")?.textContent).toContain("protocol mismatch detail");

  // Clicking Retry opens a fresh connection; once snapshot arrives, toolbar appears.
  await act(async () => { empty.querySelector<HTMLButtonElement>(".tretry")!.click(); });
  expect(open).toHaveBeenCalledTimes(2);
  await act(async () => { await frame({ kind: { case: "snapshot", value: { cols: 80, rows: 24, data: new Uint8Array([65]) } } } as never); });
  expect(host.querySelector(".tchip")).not.toBeNull();
  expect(host.querySelector(".tempty")).toBeNull();

  // Non-retryable close after frame received -> compact top strip outside .term, with Retry + Details, frame stays dimmed.
  await act(async () => { end("protocol mismatch detail", TerminalStateReason.PROTOCOL_MISMATCH); });
  expect(host.querySelector(".tchip")).toBeNull();
  expect(host.querySelector(".tempty")).toBeNull();
  expect(host.querySelector(".term .tfbar")).toBeNull();
  expect(host.querySelector(".tfbar")).not.toBeNull();
  const framedDetBtn = host.querySelector<HTMLButtonElement>(".tfbar-det-btn")!;
  expect(framedDetBtn.textContent).toBe("详情");
  await act(async () => { framedDetBtn.click(); });
  expect(host.querySelector(".tfbar-det")?.textContent).toContain("protocol mismatch detail");
  expect(host.querySelector(".tfbar .btn.pri.sm")?.textContent).toBe("重试");
  expect(host.querySelector(".tpan > div")?.classList.contains("stale")).toBe(true);
});

it("keeps terminal in connecting state during cold-start reachability unknown, opens when ready, and enters waiting-machine when the first connection fails", async () => {
  vi.spyOn(document, "hidden", "get").mockReturnValue(false);
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(600);
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(480);
  vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });
  const remote = track(DemoRemote.create(new URLSearchParams("conn=connecting")));
  await act(async () => { remote.start(); });
  const open = vi.spyOn(remote, "openTerminal").mockResolvedValue({ close: vi.fn(), sendInput: vi.fn(), sendResize: vi.fn(), sendHistory: vi.fn() });
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  const s1 = demoSessions(remote).get("s-run")!;
  await act(async () => root!.render(<TerminalView remote={remote} session={s1} />));

  // Centered connecting indicator, no toolbar chip, no card/buttons while grace is active.
  expect(open).toHaveBeenCalledTimes(0);
  expect(host.querySelector(".tstate")).toBeNull();
  expect(host.querySelector(".tchip")).toBeNull();
  expect(host.querySelector(".tcenter")?.textContent).toContain("正在连接终端");

  // A first connection may take longer than the grace; once it has failed -> waiting-machine (no button, no card).
  await act(async () => { getCoreHost(remote).fireActiveTimer(TimerKind.LINK_GRACE, "cold-start"); });
  expect(host.querySelector(".tcenter")?.textContent).toContain("正在连接终端");
  await act(async () => { remote.setDemoConnection("offline"); });
  expect(open).toHaveBeenCalledTimes(0);
  expect(host.querySelector(".tstate")).toBeNull();
  expect(host.querySelector(".tempty")).toBeNull();
  expect(host.querySelector(".tcenter")?.textContent).toContain("连接中断，恢复后自动连上");

  // Cold-start connecting -> main comes online -> automatically opens terminal.
  act(() => root!.unmount());
  const remote2 = track(DemoRemote.create(new URLSearchParams("conn=connecting")));
  await act(async () => { remote2.start(); });
  const open2 = vi.spyOn(remote2, "openTerminal").mockResolvedValue({ close: vi.fn(), sendInput: vi.fn(), sendResize: vi.fn(), sendHistory: vi.fn() });
  root = createRoot(host);
  await act(async () => root!.render(<TerminalView remote={remote2} session={demoSessions(remote2).get("s-run")!} />));
  expect(open2).toHaveBeenCalledTimes(0);
  expect(host.querySelector(".tstate")).toBeNull();
  await act(async () => {
    remote2.setDemoMainOnline(true);
  });
  expect(open2).toHaveBeenCalledTimes(1);
});

it("clears open history reader and restores input when switching sessions on the same TerminalView", async () => {
  const vm = await mount();
  const s1 = demoSessions(vm.remote).get("s-run")!;
  const s2 = { ...s1, id: "s-next" };

  // Enter reading on s1 via wheel-up, accept a history page, and trigger live output while reading.
  const termEl = host.querySelector<HTMLElement>(".term")!;
  await act(async () => {
    termEl.dispatchEvent(new WheelEvent("wheel", { deltaY: -40, bubbles: true, cancelable: true }));
  });
  const reqCall = vm.sendHistory.mock.calls[0];
  expect(reqCall).toBeDefined();
  const requestId = reqCall![0] as string;
  await act(async () => {
    const { create, toBinary } = await import("@bufbuild/protobuf");
    const { getCoreHost } = await import("../core/host");
    const { TerminalHistoryEventKind } = await import("../gen/remoteagent/core/v1/terminal_history_pb");
    const { TerminalHistoryPageSchema } = await import("../gen/remoteagent/v1/remote_pb");
    const tid = (vm.open.mock.calls[0]?.[5] as string) || s1.id;
    getCoreHost(vm.remote).sendTerminalHistory(
      tid,
      TerminalHistoryEventKind.PAGE_RECEIVED,
      toBinary(
        TerminalHistoryPageSchema,
        create(TerminalHistoryPageSchema, { requestId, lines: ["old line"], nextCursor: "c:1", error: "" }),
      ) as Uint8Array<ArrayBuffer>,
    );
    await vm.frame({ kind: { case: "output", value: new Uint8Array([66]) } } as never);
  });
  expect(host.querySelector(".terminal-history")).not.toBeNull();
  expect(host.querySelector(".tpill")).not.toBeNull();

  // Switch session prop on the same mounted TerminalView instance.
  vm.sendInput.mockClear();
  vm.sendResize.mockClear();
  vm.sendHistory.mockClear();
  await act(async () => root!.render(<TerminalView remote={vm.remote} session={s2} />));
  await act(async () => {
    await vm.frame({ kind: { case: "snapshot", value: { cols: 80, rows: 24, data: new Uint8Array([67]) } } } as never);
  });

  // Stale reader from s1 must be cleared and keyboard input on s2 must go through.
  expect(host.querySelector(".terminal-history")).toBeNull();
  expect(host.querySelector(".tpill")).toBeNull();
  await act(async () => { terminal.dataHandler?.("hi"); });
  expect(vm.sendInput).toHaveBeenCalledTimes(1);
});

it("renders Core-driven rebuild confirmation without auto-closing and dispatches confirmRebuild or close (M4)", async () => {
  const vm = await mount();
  expect(vm.open).toHaveBeenCalledTimes(1);

  // Core enters NeedsConfirmation -> shell MUST NOT auto-close terminal; renders rebuild & close buttons.
  await act(async () => {
    vm.onStateChange?.({ kind: "confirm", confirmKind: TermConfirmKind.Input });
  });
  expect(vm.close).not.toHaveBeenCalled();
  const card = host.querySelector(".tstate");
  expect(card).not.toBeNull();
  const rebuildBtn = card!.querySelector<HTMLButtonElement>("button.btn.pri");
  const closeBtn = card!.querySelector<HTMLButtonElement>("button.btn:not(.pri)");
  expect(rebuildBtn).not.toBeNull();
  expect(closeBtn).not.toBeNull();

  // Clicking primary rebuild button dispatches confirmRebuild to Core.
  await act(async () => { rebuildBtn!.click(); });
  expect(vm.confirmRebuild).toHaveBeenCalledTimes(1);
  expect(vm.close).not.toHaveBeenCalled();

  // Core confirms rebuild -> shell opens a fresh terminal stream.
  await act(async () => { vm.onStateChange?.({ kind: "rebuild" }); });
  expect(vm.open).toHaveBeenCalledTimes(2);
  await act(async () => {
    await vm.frame({ kind: { case: "snapshot", value: { cols: 80, rows: 24, data: new Uint8Array([65]) } } } as never);
  });

  // Choosing close in confirmation card closes the terminal instead of rebuilding.
  await act(async () => {
    vm.onStateChange?.({ kind: "confirm", confirmKind: TermConfirmKind.Restart });
  });
  const closeBtn2 = host.querySelector<HTMLButtonElement>(".tstate button.btn:not(.pri)")!;
  await act(async () => { closeBtn2.click(); });
  expect(vm.close).toHaveBeenCalledTimes(1);
});

it("updates active DirectPath terminal immediately on relay disconnect without switching tabs", async () => {
  const vm = await mount();
  expect(host.querySelector(".tstate")).toBeNull();
  expect(host.querySelector<HTMLButtonElement>(".keys button")?.disabled).toBe(false);

  // Case 1: Transient Phase 3 full-disconnect while session is still online/waiting ->
  // immediately flips capsule to connecting and disables keys, then restores live on reconciliation.
  await act(async () => {
    vm.onStateChange?.({ kind: "reconnecting" });
  });
  expect(vm.close).not.toHaveBeenCalled();
  expect(host.querySelector(".tstate")).toBeNull();
  expect(host.querySelector<HTMLButtonElement>(".keys button")?.disabled).toBe(true);

  await act(async () => {
    vm.onStateChange?.({ kind: "live" });
  });
  expect(host.querySelector<HTMLButtonElement>(".keys button")?.disabled).toBe(false);

  // Case 2: Main relay disconnects and DirectPath terminal enters reconnecting ->
  // enters connecting during display grace, then immediately shows disconnected once grace expires
  // without requiring a tab switch, and reopens when online returns.
  await act(async () => {
    setMainOnline(vm.remote, false);
    vm.onStateChange?.({ kind: "reconnecting" });
  });
  expect(vm.close).not.toHaveBeenCalled();
  expect(host.querySelector<HTMLButtonElement>(".keys button")?.disabled).toBe(true);

  await act(async () => {
    getCoreHost(vm.remote).fireActiveTimer(TimerKind.LINK_GRACE, "display");
  });
  expect(vm.close).toHaveBeenCalledTimes(1);
  expect(host.querySelector(".term .tcap")).toBeNull();
  expect(host.querySelector(".tcap")?.textContent).toContain("连接中断，恢复后自动连上");
  expect(host.querySelector(".tpan > div")?.classList.contains("stale")).toBe(true);

  await act(async () => {
    setMainOnline(vm.remote, true);
  });
  expect(vm.open).toHaveBeenCalledTimes(2);
});

it("shows unsent input banner on drafts, copies concatenated UTF-8 text, and dismisses cleanly", async () => {
  const vm = await mount();
  const writeText = vi.fn().mockResolvedValue(undefined);
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText } });

  // Split a multi-byte UTF-8 string across two chunks to verify byte-level concatenation before decoding.
  const full = "echo 你好\n";
  const raw = new TextEncoder().encode(full);
  const split = 6; // right in the middle of '你' (3 bytes at offset 5..7)
  const chunk1 = raw.slice(0, split);
  const chunk2 = raw.slice(split);

  // Deliver drafts on REBUILD: banner must survive the automatic stream reopen.
  await act(async () => {
    vm.onStateChange?.({ kind: "unsentDrafts", drafts: [chunk1, chunk2] });
    vm.onStateChange?.({ kind: "rebuild" });
  });
  expect(vm.open).toHaveBeenCalledTimes(2);

  const banner = host.querySelector(".tdraft");
  expect(banner).not.toBeNull();
  expect(banner!.textContent).toContain(`${raw.byteLength}`);

  const copyBtn = banner!.querySelector<HTMLButtonElement>("button.pri");
  const closeBtn = banner!.querySelector<HTMLButtonElement>("button:not(.pri)");
  expect(copyBtn).not.toBeNull();
  expect(closeBtn).not.toBeNull();

  await act(async () => { copyBtn!.click(); });
  expect(writeText).toHaveBeenCalledTimes(1);
  expect(writeText).toHaveBeenCalledWith(full);

  // Dismissing hides the banner.
  await act(async () => { closeBtn!.click(); });
  expect(host.querySelector(".tdraft")).toBeNull();

  // Delivering drafts on CLOSED keeps the banner visible across backoff reopen, and a subsequent user rebuild clears it.
  await act(async () => {
    vm.onStateChange?.({ kind: "unsentDrafts", drafts: [new TextEncoder().encode("ls\n")] });
    vm.end("dropped");
  });
  expect(host.querySelector(".tdraft")).not.toBeNull();
  const tidDraft = vm.open.mock.calls[0]?.[5] as string;
  await act(async () => {
    getCoreHost(vm.remote).fireActiveTimer(TimerKind.UI_TRANSIENT, `term-ui:reopen:${tidDraft}`);
  });
  await act(async () => {
    vm.onStateChange?.({ kind: "confirm", confirmKind: TermConfirmKind.Input });
  });
  const rebuildBtn = host.querySelector<HTMLButtonElement>(".tstate button.btn.pri")!;
  expect(rebuildBtn).not.toBeNull();
  await act(async () => { rebuildBtn.click(); });
  expect(host.querySelector(".tdraft")).toBeNull();
});

it("encodes virtual arrow keys with SS3 when DECCKM application cursor mode is active", async () => {
  const vm = await mount();
  const upBtn = host.querySelector<HTMLButtonElement>(".keys button[aria-label='上']")!;
  const leftBtn = host.querySelector<HTMLButtonElement>(".keys button[aria-label='左']")!;
  expect(upBtn).not.toBeNull();
  expect(leftBtn).not.toBeNull();

  terminal.appCursor = false;
  await act(async () => { upBtn.click(); leftBtn.click(); });
  expect(vm.sendInput.mock.calls.map(([b]) => new TextDecoder().decode(b))).toEqual(["\x1b[A", "\x1b[D"]);

  vm.sendInput.mockClear();
  terminal.appCursor = true;
  await act(async () => { upBtn.click(); leftBtn.click(); });
  expect(vm.sendInput.mock.calls.map(([b]) => new TextDecoder().decode(b))).toEqual(["\x1bOA", "\x1bOD"]);
});

it("ignores scroll-up history open while not live and sends RETRY when retrying opening failure", async () => {
  const vm = await mount();
  const termEl = host.querySelector<HTMLElement>(".term")!;
  const coreHost = getCoreHost(vm.remote);
  const sendHistorySpy = vi.spyOn(coreHost, "sendTerminalHistory");

  // During confirmRebuild (conn is still non-null, but terminal is NOT live), wheel-up must not open history.
  await act(async () => {
    vm.onStateChange?.({ kind: "confirm", confirmKind: TermConfirmKind.Input });
  });
  sendHistorySpy.mockClear();
  await act(async () => {
    termEl.dispatchEvent(new WheelEvent("wheel", { deltaY: -40, bubbles: true, cancelable: true }));
  });
  expect(vm.sendHistory).not.toHaveBeenCalled();
  expect(sendHistorySpy).not.toHaveBeenCalled();

  // Rebuild back to live, then open history and fail the first capture.
  await act(async () => { vm.onStateChange?.({ kind: "rebuild" }); });
  await act(async () => {
    await vm.frame({ kind: { case: "snapshot", value: { cols: 80, rows: 24, data: new Uint8Array([65]) } } } as never);
  });
  sendHistorySpy.mockClear();
  vm.sendHistory.mockClear();
  await act(async () => {
    termEl.dispatchEvent(new WheelEvent("wheel", { deltaY: -40, bubbles: true, cancelable: true }));
  });
  const reqId = vm.sendHistory.mock.calls[0]?.[0] as string;
  expect(reqId).toBeTruthy();

  const { create, toBinary } = await import("@bufbuild/protobuf");
  const { TerminalHistoryEventKind } = await import("../gen/remoteagent/core/v1/terminal_history_pb");
  const { TerminalHistoryPageSchema } = await import("../gen/remoteagent/v1/remote_pb");
  const tid = vm.open.mock.calls[0]?.[5] as string;
  await act(async () => {
    coreHost.sendTerminalHistory(
      tid,
      TerminalHistoryEventKind.PAGE_RECEIVED,
      toBinary(
        TerminalHistoryPageSchema,
        create(TerminalHistoryPageSchema, { requestId: reqId, error: "failed" }),
      ) as Uint8Array<ArrayBuffer>,
    );
  });
  const retryBtn = host.querySelector<HTMLButtonElement>(".thint button")!;
  expect(retryBtn).not.toBeNull();
  sendHistorySpy.mockClear();
  await act(async () => { retryBtn.click(); });
  expect(sendHistorySpy).toHaveBeenCalledWith(tid, TerminalHistoryEventKind.RETRY);
});

it("shows waiting-machine capsule with no button when offline and disables ConfirmRebuild action while offline", async () => {
  const vm = await mount();
  await act(async () => {
    setMainOnline(vm.remote, false);
    getCoreHost(vm.remote).fireActiveTimer(TimerKind.LINK_GRACE, "display");
  });
  const cap = host.querySelector(".tcap")!;
  expect(cap).not.toBeNull();
  expect(host.querySelector(".term .tcap")).toBeNull();
  expect(cap.textContent).toContain("连接中断，恢复后自动连上");
  expect(host.querySelector(".tstate")).toBeNull();
  expect(host.querySelector(".tfbar")).toBeNull();

  await act(async () => {
    setMainOnline(vm.remote, true);
  });
  await act(async () => {
    await vm.frame({ kind: { case: "snapshot", value: { cols: 80, rows: 24, data: new Uint8Array([65]) } } } as never);
  });
  await act(async () => {
    vm.onStateChange?.({ kind: "confirm", confirmKind: TermConfirmKind.Restart });
    setMainOnline(vm.remote, false);
    getCoreHost(vm.remote).fireActiveTimer(TimerKind.LINK_GRACE, "display");
  });
  const rebuildBtn = host.querySelector<HTMLButtonElement>(".tstate button.btn.pri")!;
  expect(rebuildBtn).not.toBeNull();
  expect(rebuildBtn.disabled).toBe(true);
  await act(async () => { rebuildBtn.click(); });
  expect(vm.confirmRebuild).not.toHaveBeenCalled();
});

it("does not self-trigger resized-elsewhere on stale in-flight snapshot and clears notice on Core timer", async () => {
  const vm = await mount();
  // Release auto-fit, then explicitly request fit so we capture the requested (cols, rows).
  await act(async () => { host.querySelector<HTMLButtonElement>(".tchip button")!.click(); });
  await act(async () => { host.querySelector<HTMLButtonElement>(".tchip button")!.click(); });
  const [fitCols, fitRows] = vm.sendResize.mock.calls.at(-1) as [number, number];
  // In-flight snapshot of old size before daemon applies fit must NOT trigger resized-elsewhere.
  await act(async () => {
    await vm.frame({ kind: { case: "snapshot", value: { cols: 80, rows: 24, data: new Uint8Array([65]) } } } as never);
  });
  expect(host.querySelector(".tchip span")!.textContent).toContain("已适配");
  // Daemon confirms fitted size.
  await act(async () => {
    await vm.frame({ kind: { case: "snapshot", value: { cols: fitCols, rows: fitRows, data: new Uint8Array([65]) } } } as never);
  });
  expect(host.querySelector(".tchip span")!.textContent).toContain("已适配");
  // Remote client resizes to another size -> toolbar shows resized-elsewhere notice, no blocking modal.
  await act(async () => {
    await vm.frame({ kind: { case: "snapshot", value: { cols: 100, rows: 30, data: new Uint8Array([65]) } } } as never);
  });
  expect(host.querySelector(".tstate")).toBeNull();
  expect(host.querySelector(".tchip span")!.textContent).toContain("远端尺寸已变化");
  // Core 10s UI timer clears the resized-elsewhere notice back to normal dimensions.
  const tid = vm.open.mock.calls[0]?.[5] as string;
  await act(async () => {
    getCoreHost(vm.remote).fireActiveTimer(TimerKind.UI_TRANSIENT, `term-ui:resized:${tid}`);
  });
  expect(host.querySelector(".tchip span")!.textContent).toContain("电脑上 100×30");
});

it("falls back to contentRect when ResizeObserver entries omit borderBoxSize", async () => {
  const vm = await mount();
  expect(() => {
    for (const obs of vm.observers) {
      obs.callback(
        obs.elements.map((el, i) => ({
          target: el,
          borderBoxSize: i === 0 ? undefined : [],
          contentRect: { width: 520, height: 420 },
        })),
      );
    }
  }).not.toThrow();
});

it("measures fit columns from .tpan visible width so cols * charWidth never exceeds the visible pane", async () => {
  for (const paneWidth of [280, 342, 366, 390, 616, 1024]) {
    for (const charWidth of [6.8, 7.2, 7.23, 8.4]) {
      const cols = fitTerminalCols(paneWidth, charWidth);
      expect(cols * charWidth).toBeLessThanOrEqual(paneWidth);
      // Nothing is left unused either: one more column would not fit.
      expect((cols + 1) * charWidth).toBeGreaterThan(paneWidth);
      expect(terminalFontSize(paneWidth, cols, true, (font) => parseFloat(font) * (charWidth / 12))).toBe(12);
    }
  }

  // On a 390px phone, .term is 390px wide while inner .tpan is 366px (12px padding on each side).
  vi.useFakeTimers();
  vi.spyOn(document, "hidden", "get").mockReturnValue(false);
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockImplementation(function (this: HTMLElement) {
    return this.classList.contains("tpan") ? 366 : 390;
  });
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(480);
  vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });
  const remote = track(DemoRemote.create(new URLSearchParams()));
  remote.start();
  let frame!: Parameters<Remote["openTerminal"]>[1];
  const sendResize = vi.fn();
  vi.spyOn(remote, "openTerminal").mockImplementation(async (_sid, receive) => {
    frame = receive;
    return { close: vi.fn(), sendInput: vi.fn(), sendResize, sendHistory: vi.fn() };
  });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  await act(async () => root!.render(<TerminalView remote={remote} session={demoSessions(remote).get("s-run")!} />));
  await act(async () => {
    await frame({ kind: { case: "snapshot", value: { cols: 80, rows: 24, data: new Uint8Array([65]) } } } as never);
  });
  expect(sendResize).toHaveBeenCalled();
  const [cols] = sendResize.mock.calls.at(-1) as [number, number];
  // Fallback charRatio in happy-dom without canvas layout is 0.6 -> charWidth = 12 * 0.6 = 7.2px.
  expect(cols * 7.2).toBeLessThanOrEqual(366);
});

it("prevents pointerdown/mousedown focus loss on the key bar so Android Chrome keyboard toggle closes cleanly", async () => {
  await mount();
  const keysBar = host.querySelector<HTMLElement>(".keys")!;
  const kbBtn = host.querySelector<HTMLButtonElement>(".keys button.kb")!;
  const xtermInput = host.querySelector<HTMLTextAreaElement>(".xterm-helper-textarea")!;
  expect(keysBar).not.toBeNull();
  expect(kbBtn.getAttribute("aria-pressed")).toBe("false");

  const tapWithBrowserFocusRules = async (target: HTMLButtonElement) => {
    await act(async () => {
      const pd = new PointerEvent("pointerdown", { bubbles: true, cancelable: true });
      target.dispatchEvent(pd);
      const md = new MouseEvent("mousedown", { bubbles: true, cancelable: true });
      target.dispatchEvent(md);
      // Real mobile browsers blur the active input on mousedown unless preventDefault() ran.
      if (!pd.defaultPrevented && !md.defaultPrevented) {
        (document.activeElement as HTMLElement | null)?.blur();
        target.focus();
      }
      target.click();
    });
  };

  // First tap opens the soft keyboard (focuses xterm's hidden textarea).
  await tapWithBrowserFocusRules(kbBtn);
  expect(document.activeElement).toBe(xtermInput);
  expect(kbBtn.getAttribute("aria-pressed")).toBe("true");

  // Second tap must keep xterm focused through pointerdown/mousedown and then close it on click.
  await tapWithBrowserFocusRules(kbBtn);
  expect(document.activeElement).not.toBe(xtermInput);
  expect(kbBtn.getAttribute("aria-pressed")).toBe("false");
});

it("measures the cell at the size it is drawn, whatever the display density", () => {
  // SF Mono tracks wider at small sizes: 7.43px a cell at 12px, where 100px scaled down says 7.23.
  const sfMono = (font: string) => parseFloat(font) * (0.6025 + 0.2 / parseFloat(font));
  vi.stubGlobal("devicePixelRatio", 1);
  const cell = terminalCellWidth(12, sfMono);
  expect(cell).toBeCloseTo(7.43, 5);
  expect(fitTerminalCols(550, cell)).toBe(74);
  // A window somebody else sized is drawn as large as the pane allows, and no larger.
  const size = terminalFontSize(366, 80, false, sfMono);
  expect(80 * terminalCellWidth(size, sfMono)).toBeLessThanOrEqual(366);
  expect(80 * terminalCellWidth(size + 0.1, sfMono)).toBeGreaterThan(366);
});

it("reuses a single cached canvas element when measuring terminal cell widths", async () => {
  vi.resetModules();
  const { terminalCellWidth: freshCellWidth } = await import("./Terminal");
  const origCreate = document.createElement.bind(document);
  let canvasCount = 0;
  const fakeCtx = {
    font: "",
    measureText: () => ({ width: 7.5 }),
  } as unknown as CanvasRenderingContext2D;
  const createSpy = vi.spyOn(document, "createElement").mockImplementation(((tag: string) => {
    if (tag === "canvas") {
      canvasCount++;
      return { getContext: () => fakeCtx } as unknown as HTMLCanvasElement;
    }
    return origCreate(tag);
  }) as typeof document.createElement);
  try {
    expect(freshCellWidth(12)).toBe(7.5);
    expect(freshCellWidth(14)).toBe(7.5);
    expect(freshCellWidth(16)).toBe(7.5);
    expect(canvasCount).toBe(1);
  } finally {
    createSpy.mockRestore();
  }
});

it("detects Android hardware-back keyboard dismissal via visualViewport and blurs before refocusing on first keyboard tap", async () => {
  const listeners = new Set<() => void>();
  const vv = {
    width: 393,
    height: 800,
    scale: 1,
    offsetTop: 0,
    addEventListener: (_t: string, fn: () => void) => { listeners.add(fn); },
    removeEventListener: (_t: string, fn: () => void) => { listeners.delete(fn); },
  };
  const origInnerHeight = window.innerHeight;
  Object.defineProperty(window, "innerHeight", { value: 800, configurable: true });
  vi.stubGlobal("visualViewport", vv);

  try {
    await mount();
    const kbBtn = host.querySelector<HTMLButtonElement>(".keys button.kb")!;
    const xtermInput = host.querySelector<HTMLTextAreaElement>(".xterm-helper-textarea")!;
    expect(kbBtn.getAttribute("aria-pressed")).toBe("false");

    // 1) Tap keyboard button -> focuses xterm and soft keyboard shrinks visualViewport to 460px.
    await act(async () => {
      kbBtn.click();
      vv.height = 460;
      listeners.forEach((fn) => fn());
    });
    expect(document.activeElement).toBe(xtermInput);
    expect(kbBtn.getAttribute("aria-pressed")).toBe("true");

    // 2) Android system Back dismisses soft keyboard: visualViewport returns to 800px WITHOUT blurring xtermInput!
    await act(async () => {
      vv.height = 800;
      listeners.forEach((fn) => fn());
    });
    expect(document.activeElement).toBe(xtermInput);
    expect(kbBtn.getAttribute("aria-pressed")).toBe("false");

    // 3) First tap on keyboard button must blur() first and then focus() so Android Chrome re-opens the IME immediately!
    const callOrder: string[] = [];
    const origBlur = xtermInput.blur.bind(xtermInput);
    const origFocus = xtermInput.focus.bind(xtermInput);
    vi.spyOn(xtermInput, "blur").mockImplementation(() => {
      callOrder.push("blur");
      origBlur();
    });
    vi.spyOn(xtermInput, "focus").mockImplementation((opts) => {
      callOrder.push("focus");
      origFocus(opts);
    });

    await act(async () => {
      kbBtn.click();
      vv.height = 460;
      listeners.forEach((fn) => fn());
    });
    expect(callOrder).toEqual(["blur", "focus"]);
    expect(document.activeElement).toBe(xtermInput);
    expect(kbBtn.getAttribute("aria-pressed")).toBe("true");

    // 4) When pinch-zoomed (visualViewport.scale !== 1), keyboard-open falls back to textarea focus so tapping .kb closes it instead of only re-opening.
    await act(async () => {
      vv.scale = 2;
      vv.height = 400;
      listeners.forEach((fn) => fn());
    });
    expect(kbBtn.getAttribute("aria-pressed")).toBe("true");
    await act(async () => {
      kbBtn.click();
    });
    expect(document.activeElement).not.toBe(xtermInput);
    expect(kbBtn.getAttribute("aria-pressed")).toBe("false");
    await act(async () => {
      kbBtn.click();
    });
    expect(document.activeElement).toBe(xtermInput);
    expect(kbBtn.getAttribute("aria-pressed")).toBe("true");
  } finally {
    Object.defineProperty(window, "innerHeight", { value: origInnerHeight, configurable: true });
    vi.unstubAllGlobals();
  }
});
