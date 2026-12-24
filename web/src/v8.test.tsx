// @vitest-environment happy-dom
import { act, Profiler } from "react";
import { createRoot, type Root } from "react-dom/client";
import { create } from "@bufbuild/protobuf";
import { afterEach, expect, it, vi } from "vitest";
import { ApprovalMode, EventSchema, InputStatus, SendMode, SessionStatus, ToolKind } from "./gen/remoteagent/v1/event_pb";
import { ApprovalActionsViewSchema } from "./gen/remoteagent/core/v1/home_view_pb";
import {
  SessionToolCallItemSchema,
  SessionToolGroupItemSchema,
  SessionToolStatus,
} from "./gen/remoteagent/core/v1/session_view_pb";
import { TextSchema } from "./gen/remoteagent/core/v1/text_pb";
import { DemoRemote, ME } from "./dev/demo";
import { ApprovalCard } from "./views/ApprovalCard";
import { Home, Sidebar } from "./views/Home";
import { SessionPage } from "./views/Session";
import { getCoreHost } from "./core/host";
import { NewBox } from "./views/NewSession";
import { patchSyncState, demoMachines } from "./test/remote-fixture";
import { RowState } from "./views/RowState";
import { ToolCallView, ToolGroupView } from "./views/Tools";
import { t } from "./i18n";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let root: Root | undefined;
let host: HTMLDivElement;
const remotes: DemoRemote[] = [];
async function mount(view: React.ReactNode) {
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  host = document.createElement("div"); document.body.append(host);
  root = createRoot(host); await act(async () => root!.render(view));
}
afterEach(() => { act(() => root?.unmount()); host?.remove(); root = undefined; for (const r of remotes.splice(0)) r.dispose(); vi.unstubAllGlobals(); });
const demo = (params = "") => { const r = DemoRemote.create(new URLSearchParams(params)); remotes.push(r); r.start(); return r; };
const event = (seq: number, value: object, deviceId = ME) => create(EventSchema, { seq: BigInt(seq), kind: value as never, origin: { deviceId } });

it("renders all pending items in stream with hairline dividers and source labels", async () => {
  const r = demo();
  (r as unknown as { metas: Map<string, { meta: { name: string } }> }).metas.get(
    (await import("./dev/demo")).ANDROID,
  )!.meta.name = "Android";
  await r.loadDevices();
  await mount(<SessionPage remote={r} sessionId="s-multi" onBack={() => undefined} wide={false} />);
  expect(host.querySelectorAll("[data-pending]")).toHaveLength(4);
  const rules = [...host.querySelectorAll(".sep > span")].map((x) => x.textContent ?? "");
  expect(rules).toContain(t("queue.divider_after_turn"));
  expect(rules).toContain(t("queue.group_paused"));
  const feet = [...host.querySelectorAll(".unsent .me-foot")].map((x) => x.textContent ?? "").join("\n");
  expect(feet).toContain(t("queue.status_steer"));
  expect(feet).toContain("Android");
});

it("uses Alt+Enter for queue and Ctrl+Enter for steer while running", async () => {
  const r = demo(); const seen: SendMode[] = [];
  const orig = r.command.bind(r);
  vi.spyOn(r, "command").mockImplementation((sid, cmd, slot) => {
    if (cmd?.case === "send") seen.push(cmd.value.mode ?? SendMode.UNSPECIFIED);
    return orig(sid, cmd, slot);
  });
  await mount(<SessionPage remote={r} sessionId="s-run" onBack={() => undefined} wide={false} />);
  const input = host.querySelector<HTMLTextAreaElement>('textarea[aria-label="消息"]')!;
  const type = (value: string) => act(() => { Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(input, value); input.dispatchEvent(new Event("input", { bubbles: true })); });
  type("later");
  await act(async () => input.dispatchEvent(new KeyboardEvent("keydown", { bubbles: true, key: "Enter", altKey: true })));
  expect(seen).toEqual([SendMode.QUEUE]);
  type("now");
  await act(async () => input.dispatchEvent(new KeyboardEvent("keydown", { bubbles: true, key: "Enter", ctrlKey: true })));
  expect(seen).toEqual([SendMode.QUEUE, SendMode.STEER]);
});

it("does not submit session messages or new tasks on Enter while IME Pinyin composition is active (isComposing or keyCode 229)", async () => {
  const r = demo();
  const sent: string[] = [];
  const orig = r.command.bind(r);
  vi.spyOn(r, "command").mockImplementation((sid, cmd, slot) => {
    if (cmd?.case === "send") sent.push(cmd.value.text ?? "");
    return orig(sid, cmd, slot);
  });

  // 1. Session composer: bare Enter, composing Cmd/Ctrl/Alt+Enter, and Safari keyCode 229 must never send.
  await mount(<SessionPage remote={r} sessionId="s-idle" onBack={() => undefined} wide={false} />);
  const chatInput = host.querySelector<HTMLTextAreaElement>('textarea[aria-label="消息"]')!;
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(chatInput, "ceshi");
    chatInput.dispatchEvent(new Event("input", { bubbles: true }));
  });
  for (const init of [
    { key: "Enter", isComposing: true },
    { key: "Enter", isComposing: false },
    { key: "Enter", metaKey: true, isComposing: true },
    { key: "Enter", ctrlKey: true, isComposing: true },
    { key: "Enter", altKey: true, isComposing: true },
    { key: "Enter", metaKey: true, isComposing: false, keyCode: 229 },
  ]) {
    await act(async () => {
      chatInput.dispatchEvent(new KeyboardEvent("keydown", { bubbles: true, cancelable: true, ...init }));
    });
  }
  expect(sent).toEqual([]);
  // Once Pinyin composition finishes, Cmd+Enter sends normally.
  await act(async () => {
    chatInput.dispatchEvent(new KeyboardEvent("keydown", { bubbles: true, cancelable: true, key: "Enter", metaKey: true }));
  });
  expect(sent).toEqual(["ceshi"]);

  // 2. New-task composer (NewBox): bare Enter, composing Cmd/Ctrl+Enter, and Safari keyCode 229 must never start a session.
  act(() => root?.unmount());
  host.remove();
  const startedSpy = vi.spyOn(getCoreHost(r), "newSessionSubmit");
  await mount(<NewBox remote={r} projectKey="/Users/me/Code/foo" go={() => undefined} variant="start" fixed />);
  const newInput = host.querySelector<HTMLTextAreaElement>('textarea[aria-label="新会话的第一句话"]')!;
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(newInput, "xinrenwu");
    newInput.dispatchEvent(new Event("input", { bubbles: true }));
  });
  for (const init of [
    { key: "Enter", isComposing: true },
    { key: "Enter", isComposing: false },
    { key: "Enter", metaKey: true, isComposing: true },
    { key: "Enter", ctrlKey: true, isComposing: true },
    { key: "Enter", metaKey: true, isComposing: false, keyCode: 229 },
  ]) {
    await act(async () => {
      newInput.dispatchEvent(new KeyboardEvent("keydown", { bubbles: true, cancelable: true, ...init }));
    });
  }
  expect(startedSpy).not.toHaveBeenCalled();
  // Once Pinyin composition finishes, Cmd+Enter starts the session.
  await act(async () => {
    newInput.dispatchEvent(new KeyboardEvent("keydown", { bubbles: true, cancelable: true, key: "Enter", metaKey: true }));
  });
  expect(startedSpy).toHaveBeenCalledTimes(1);
});

it("offers always-allow button and emits onResolve when clicked", async () => {
  const onResolve = vi.fn();
  await mount(
    <ApprovalCard
      kind="命令"
      body="go test ./..."
      alwaysLabel="「go test」开头的命令以后不再问"
      actions={create(ApprovalActionsViewSchema, {
        allowEnabled: true,
        showAlwaysAllow: true,
      })}
      onResolve={onResolve}
    />,
  );
  const btn = [...host.querySelectorAll("button")].find((b) => b.textContent?.includes("以后不再问"))!;
  expect(btn).toBeTruthy();
  await act(async () => btn.click());
  expect(onResolve).toHaveBeenCalledWith(true, "", true);
});

it("puts only status and mode below the session title and removes input full-access warning", async () => {
  const r = demo();
  const s = (r as unknown as { demoSessions: Map<string, { id: string; info?: { title: string; mode: ApprovalMode; status: SessionStatus } }> }).demoSessions.get("s-idle")!;
  s.info = { ...s.info!, mode: ApprovalMode.FULL_ACCESS, status: SessionStatus.RUNNING };
  r.syncDemoToCore();
  await mount(<SessionPage remote={r} sessionId="s-idle" onBack={() => undefined} wide={false} />);
  expect(host.querySelector(".navbar .title b")?.textContent).toBe(s.info.title);
  expect(host.querySelector(".navbar .title")?.textContent).toContain("完全放行");
  expect(host.querySelector(".navbar .title")?.textContent).not.toContain("Codex");
  expect(host.querySelector(".compose-card .access-warning")).toBeNull();
});

it("renders tool one-liners and a folded run without output", async () => {
  const call = create(SessionToolCallItemSchema, {
    callId: "c1",
    toolKind: ToolKind.COMMAND,
    line: create(TextSchema, { literal: "ls -la" }),
    status: SessionToolStatus.ERROR,
    meta: create(TextSchema, { key: "tools.exit_code", args: [{ name: "code", value: { case: "strValue", value: "1" } }] }),
  });
  const grp = create(SessionToolGroupItemSchema, {
    summary: create(TextSchema, { literal: "运行了 2 条命令" }),
    calls: [call, create(SessionToolCallItemSchema, { ...call, callId: "c2" })],
  });
  await mount(<><ToolCallView item={call} /><ToolGroupView group={grp} /></>);
  expect(host.textContent).toContain("退出码 1");
  expect(host.textContent).toContain("运行了 2 条命令");
  expect(host.querySelector(".toolout")).toBeNull();
});

it("renders how long it has run from core on a running tool", async () => {
  const running = create(SessionToolCallItemSchema, {
    callId: "one",
    toolKind: ToolKind.COMMAND,
    line: create(TextSchema, { literal: "go test ./..." }),
    status: SessionToolStatus.RUNNING,
    meta: create(TextSchema, { literal: "已运行 0:15" }),
  });
  await mount(<ToolCallView item={running} />);
  expect(host.querySelector(".tool .muted")?.textContent).toBe("已运行 0:15");
  const waiting = create(SessionToolCallItemSchema, {
    ...running,
    meta: create(TextSchema, { key: "list_state.approval" }),
  });
  await act(async () => root!.render(<ToolCallView item={waiting} />));
  expect(host.querySelector(".tool .muted")?.textContent).toBe("等待审批");
});

it("says why a background command runs on only under the command itself", async () => {
  await mount(<ToolCallView item={create(SessionToolCallItemSchema, {
    callId: "bg-1",
    toolKind: ToolKind.COMMAND,
    line: create(TextSchema, { literal: "npm run dev" }),
    status: SessionToolStatus.BACKGROUND,
    meta: create(TextSchema, { key: "tools.background" }),
    note: create(TextSchema, { key: "tools.background_agent" }),
  })} />);
  expect(host.querySelector(".tool .muted")?.textContent).toBe(t("tools.background"));
  expect(host.textContent).not.toContain(t("tools.background_agent"));
  act(() => host.querySelector<HTMLElement>(".command-row")!.click());
  expect(host.querySelector(".tool-command + .tool-note")?.textContent).toBe(t("tools.background_agent"));
});

it("renders what core says of an unconfirmed tool instead of success", async () => {
  const unknown = create(SessionToolCallItemSchema, {
    callId: "unk-1",
    toolKind: ToolKind.COMMAND,
    line: create(TextSchema, { literal: "false" }),
    status: SessionToolStatus.UNCONFIRMED,
    meta: create(TextSchema, { key: "tools.status_unknown" }),
  });
  await mount(<ToolCallView item={unknown} />);
  expect(host.querySelector(".tool .muted")?.textContent).toBe("状态未知");

  const waiting = create(SessionToolCallItemSchema, {
    callId: "unk-2",
    toolKind: ToolKind.COMMAND,
    line: create(TextSchema, { literal: "go test" }),
    status: SessionToolStatus.UNCONFIRMED,
    meta: create(TextSchema, { key: "tools.waiting_sync" }),
  });
  await act(async () => root!.render(<ToolCallView item={waiting} />));
  expect(host.querySelector(".tool .muted")?.textContent).toBe("等待同步");
});

it("renders all open sessions as unfolded equal-size tiles on phone Home", async () => {
  const r = demo("many=1");
  await mount(<Home remote={r} go={() => undefined} />);
  expect(host.querySelector(".more-row, .pr, .tc")).toBeNull();
  expect(host.querySelectorAll(".home-tile").length).toBeGreaterThan(5);
  expect(host.querySelector(".home-scope h1")?.textContent).toBe("全部项目");
});

it("lists every running session in the wide sidebar, which scrolls as one column", async () => {
  const r = demo("many=1");
  await mount(<Sidebar remote={r} go={() => undefined} />);
  expect(host.querySelector(".more-row, .pr.all")).toBeNull();
  expect(host.querySelector(".scroll")!.textContent).toContain("项目 7 的会话");
});

it("keeps saved machine when offline and offers another machine for this start", async () => {
  const r = demo();
  const nextMachines = new Map(demoMachines(r));
  const mac = nextMachines.get("mac")!;
  nextMachines.set("mac", { ...mac, online: false });
  patchSyncState(r, { machines: nextMachines });
  await mount(<NewBox remote={r} projectKey="/Users/me/Code/foo" go={() => undefined} />);
  const core = getCoreHost(r);
  expect(core.viewNewSession("/Users/me/Code/foo").config?.machineId).toBe("mac");
  expect(r.projectPrefs().settings.find((s) => s.path === "/Users/me/Code/foo")?.machineId).toBe("mac");
  const input = host.querySelector("textarea")!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(input, "用另一台");
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  const useVps = [...host.querySelectorAll<HTMLButtonElement>(".nt-banners .mi")].find((b) =>
    b.textContent?.includes("VPS-dev"),
  );
  expect(useVps).toBeTruthy();
  await act(async () => useVps!.click());
  expect(core.viewNewSession("/Users/me/Code/foo").config?.machineId).toBe("vps");
});

it.each([InputStatus.FAILED, InputStatus.NEEDS_TERMINAL])("does not claim delivery of failed startup input %s", async (status) => {
  const r = demo();
  const demoS = (r as unknown as { demoSessions: Map<string, { id: string; lastSeq: bigint }> }).demoSessions.get("s-idle")!;
  const text = "核实图片中的内容";
  const evs = (r as unknown as { evs: Map<string, ReturnType<typeof create<typeof EventSchema>>[]> }).evs;
  const list = evs.get("s-idle")!;
  list.splice(0, list.length,
    event(1, { case: "inputState", value: { requestId: "first", status: InputStatus.QUEUED, text, imageIds: ["image"] } }),
    event(2, { case: "inputState", value: { requestId: "first", status, reason: "input_changed" } }),
  );
  demoS.lastSeq = 2n;
  r.syncDemoToCore(true);
  await mount(<SessionPage remote={r} sessionId="s-idle" onBack={() => undefined} wide={false} />);
  const row = host.querySelector<HTMLElement>("[data-pending]")!;
  expect(row).toBeTruthy();
  expect(row.textContent).toContain("核实图片中的内容");
  if (status === InputStatus.FAILED) {
    expect(row.textContent).toContain(t("queue.edit"));
  } else {
    expect(row.textContent).toContain(t("session.go_terminal"));
    expect(row.textContent).toContain(t("queue.ignore"));
  }
  expect(host.textContent).not.toContain("已送达电脑");
  expect(host.querySelectorAll(".me:not(.unsent)")).toHaveLength(0);
});

it("expands original tool text, collapses it and copies the entire command", async () => {
  const text = "cat <<'EOF'\n" + "a very long line\n".repeat(20) + "EOF\n";
  const copy = vi.fn().mockResolvedValue(undefined);
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: copy } });
  const tItem = create(SessionToolCallItemSchema, {
    callId: "one",
    toolKind: ToolKind.COMMAND,
    line: create(TextSchema, { literal: "short preview" }),
    commandText: text,
    status: SessionToolStatus.OK,
  });
  await mount(<ToolCallView item={tItem} />);
  const row = host.querySelector<HTMLElement>(".command-row")!;
  expect(row.getAttribute("aria-expanded")).toBe("false");
  expect(host.querySelector(".tool-command")).toBeNull();
  act(() => row.click());
  expect(row.getAttribute("aria-expanded")).toBe("true");
  expect(host.querySelector(".tool-command code")?.textContent).toBe(text);
  await act(async () => host.querySelector<HTMLButtonElement>(".cp")!.click());
  expect(copy).toHaveBeenCalledWith(text);
  expect(row.getAttribute("aria-expanded")).toBe("true");
  expect(host.querySelector(".cp")?.getAttribute("aria-label")).toBe("已复制");
  act(() => row.click());
  expect(host.querySelector(".tool-command")).toBeNull();
});

it("keeps independent group commands expanded through viewport remounts", async () => {
  const calls = ["one", "two"].map((callId) =>
    create(SessionToolCallItemSchema, { callId, toolKind: ToolKind.COMMAND, line: create(TextSchema, { literal: `echo /work/${callId}` }), commandText: `echo /work/${callId}\nsecond line`, status: SessionToolStatus.OK }),
  );
  const grp = create(SessionToolGroupItemSchema, {
    summary: create(TextSchema, { literal: "运行了 2 条命令" }),
    calls,
  });
  const states = new Map<string, boolean>();
  const view = () => <RowState id="group" states={states}><ToolGroupView group={grp} /></RowState>;
  await mount(view());
  act(() => host.querySelector<HTMLButtonElement>(".tgrp")!.click());
  act(() => host.querySelector<HTMLElement>(".grpbody .command-row")!.click());
  expect(host.querySelectorAll(".tool-command")).toHaveLength(1);
  expect(host.querySelector(".tool-command code")?.textContent).toBe(calls[0]!.commandText);
  act(() => root!.render(null));
  act(() => root!.render(view()));
  expect(host.querySelectorAll(".tool-command")).toHaveLength(1);
  expect(host.querySelectorAll('[aria-expanded="false"]')).toHaveLength(1);
});

it("only renders the command being toggled within shared row state", async () => {
  const first = vi.fn(), sibling = vi.fn();
  const calls = ["one", "two"].map((callId) => create(SessionToolCallItemSchema, { callId, toolKind: ToolKind.COMMAND, line: create(TextSchema, { literal: callId }), status: SessionToolStatus.OK }));
  await mount(<RowState id="row" states={new Map()}>
    <Profiler id="first" onRender={first}><ToolCallView item={calls[0]!} /></Profiler>
    <Profiler id="sibling" onRender={sibling}><ToolCallView item={calls[1]!} /></Profiler>
  </RowState>);
  const row = host.querySelector<HTMLElement>(".command-row")!;
  act(() => row.click());
  act(() => row.click());
  expect(first).toHaveBeenCalledTimes(3);
  expect(sibling).toHaveBeenCalledTimes(1);
});

it("does not synchronously measure tool rerenders or disclosures", async () => {
  const bounds = vi.spyOn(Element.prototype, "getBoundingClientRect");
  const call = create(SessionToolCallItemSchema, { callId: "one", toolKind: ToolKind.COMMAND, line: create(TextSchema, { literal: "preview" }), commandText: "long command\n".repeat(40), status: SessionToolStatus.OK });
  const call2 = create(SessionToolCallItemSchema, { ...call, callId: "two" });
  const grp = create(SessionToolGroupItemSchema, { summary: create(TextSchema, { literal: "运行了 2 条命令" }), calls: [call, call2], status: SessionToolStatus.OK });
  const running = create(SessionToolCallItemSchema, {
    callId: "run",
    toolKind: ToolKind.COMMAND,
    line: create(TextSchema, { literal: "sleep 20" }),
    commandText: "sleep 20",
    status: SessionToolStatus.RUNNING,
    meta: create(TextSchema, { literal: "已运行 0:01" }),
  });
  const view = () => <><ToolCallView item={call} /><ToolGroupView group={grp} /><ToolCallView item={running} /></>;
  try {
    await mount(view());
    bounds.mockClear();
    await act(async () => root!.render(view()));
    act(() => host.querySelector<HTMLElement>(".command-row")!.click());
    act(() => host.querySelector<HTMLButtonElement>(".tgrp")!.click());
    act(() => host.querySelector<HTMLElement>(".grpbody .command-row")!.click());
    expect(host.querySelector(".tool.now")?.textContent).toContain("0:01");
    expect(bounds).not.toHaveBeenCalled();
  } finally { bounds.mockRestore(); vi.useRealTimers(); }
});
