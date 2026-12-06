import { t as message } from "../i18n";
// @vitest-environment happy-dom
// Interaction regressions: the pages rendered against the demo Remote,
// clicked through as a user would.

import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { DemoRemote } from "../dev/demo";
import { SeedDemoWorldEventSchema } from "../gen/remoteagent/core/v1/security_pb";
import { patchSyncState, demoMachines, demoSessions, isPrefsReady, isPrefsSyncing, isRemoteListed } from "../test/remote-fixture";
import { create, toBinary, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { getCoreHost, sessionDraftScope, useCoreHost, useSessionView } from "../core/host";
import { NoticeKind } from "../gen/remoteagent/core/v1/new_session_view_pb";
import { renderText } from "../core/text";
import { ProjectPrefsSchema } from "../gen/remoteagent/v1/remote_pb";
import { SessionDockKind, SessionPlanDockViewSchema, SessionSimpleCommandKind, SessionDockViewSchema } from "../gen/remoteagent/core/v1/session_view_pb";
import { TextSchema } from "../gen/remoteagent/core/v1/text_pb";
import { EventSchema as CoreEventSchema, NewSessionOpenActionSchema, NewSessionSelectMachineActionSchema, NewSessionSelectModelActionSchema } from "../gen/remoteagent/core/v1/app_pb";
import { DraftScopeKind, DraftScopeSchema, DraftSetTextActionSchema } from "../gen/remoteagent/core/v1/attachments_pb";
import { Agent, ApprovalDecision, ApprovalMode, EventSchema, InputStatus, type OriginSchema, SessionStatus, SendMode } from "../gen/remoteagent/v1/event_pb";
import { PlanChoice } from "../gen/remoteagent/v1/local_pb";
import { CommandResultSchema, type CommandResult } from "../gen/remoteagent/v1/remote_pb";
import { CommandError, type CommandKind, type RequestSlot } from "../dev/demo";
import { ModeSheet, SessionSheet } from "../sheets";
import { Dock, dockContentMax, PlanPage, QuestionPage } from "./Dock";
import { Home, Sidebar, WideHome } from "./Home";
import { NewBox, NewFlow } from "./NewSession";
import { ProjectPage } from "./Project";
import { ManagePage } from "./Projects";
const syncDemo = (r: DemoRemote) => {
  (r as unknown as { syncDemoToCore(): void }).syncDemoToCore();
};
const setDemoOnline = (r: DemoRemote, id: string, online: boolean) => {
  const demo = r as unknown as { demoMachines: Map<string, import("../test/remote-fixture").TestMachineView> };
  const dm = demo.demoMachines.get(id);
  if (dm) dm.online = online;
  const rm = demoMachines(r).get(id);
  if (rm) rm.online = online;
  syncDemo(r);
};
const updateDemoMachine = (r: DemoRemote, id: string, fn: (m: import("../test/remote-fixture").TestMachineView) => void) => {
  const demo = r as unknown as { demoMachines: Map<string, import("../test/remote-fixture").TestMachineView> };
  const dm = demo.demoMachines.get(id);
  if (dm) fn(dm);
  const rm = demoMachines(r).get(id);
  if (rm) fn(rm);
  syncDemo(r);
};
const patchDemoSession = (r: DemoRemote, sid: string, info: Partial<import("../gen/remoteagent/v1/local_pb").Session>) => {
  const demo = r as unknown as { demoSessions: Map<string, import("../test/remote-fixture").TestSessionView> };
  const ds = demo.demoSessions.get(sid);
  if (ds?.info) ds.info = { ...ds.info, ...info };
  const rs = demoSessions(r).get(sid);
  if (rs?.info) rs.info = { ...rs.info, ...info };
  syncDemo(r);
};
const pushDemoEvent = (
  r: DemoRemote,
  sid: string,
  kind: MessageInitShape<typeof EventSchema>["kind"],
  origin?: MessageInitShape<typeof OriginSchema>,
) => {
  const demo = r as unknown as {
    evs: Map<string, import("../gen/remoteagent/v1/event_pb").Event[]>;
    demoSessions: Map<string, import("../test/remote-fixture").TestSessionView>;
    demoSessionProto: (s: import("../test/remote-fixture").TestSessionView) => import("../gen/remoteagent/core/v1/security_pb").DemoSession;
    demoSessionEventsProto: (sid: string, list: import("../gen/remoteagent/v1/event_pb").Event[], replace?: boolean) => import("../gen/remoteagent/core/v1/security_pb").DemoSessionEvents;
    changed: () => void;
  };
  const list = demo.evs.get(sid) ?? [];
  const seq = BigInt(list.length + 1);
  const ev = create(EventSchema, { seq, sessionId: sid, kind, ...(origin ? { origin } : {}) });
  list.push(ev);
  demo.evs.set(sid, list);
  const ds = demo.demoSessions.get(sid);
  if (ds) ds.lastSeq = seq;
  const rs = demoSessions(r).get(sid);
  if (rs) rs.lastSeq = seq;
  const host = getCoreHost(r);
  host.dispatch(create(CoreEventSchema, {
    domain: { case: "security", value: { event: {
      case: "seedDemoWorld",
      value: create(SeedDemoWorldEventSchema, {
        sessions: ds ? [demo.demoSessionProto(ds)] : [],
        sessionEvents: [demo.demoSessionEventsProto(sid, [ev], false)],
      }),
    } } },
  }));
  demo.changed();
};
const keepOnlyMachines = (r: DemoRemote, keepId: string) => {
  const demo = r as unknown as { demoMachines: Map<string, import("../test/remote-fixture").TestMachineView> };
  for (const id of [...demo.demoMachines.keys()]) if (id !== keepId) demo.demoMachines.delete(id);
  const kept = demoMachines(r).get(keepId);
  patchSyncState(r, { machines: kept ? new Map([[keepId, kept]]) : new Map() });
  syncDemo(r);
};
const pushStoredPrefs = (r: DemoRemote) => {
  const host = getCoreHost(r);
  const stored = (r as unknown as { stored: { revision: bigint; prefs: import("../gen/remoteagent/v1/remote_pb").ProjectPrefs } }).stored;
  host.dispatch(
    create(CoreEventSchema, {
      domain: { case: "security", value: { event: {
        case: "seedDemoWorld",
        value: create(SeedDemoWorldEventSchema, {
          rawPrefs: toBinary(ProjectPrefsSchema, stored.prefs),
          prefsRevision: stored.revision,
        }),
      } } },
    }),
  );
};
const todoList = (r: DemoRemote) => {
  const core = getCoreHost(r);
  return core.viewHome(30).attention.map((a) => demoSessions(r).get(a.sessionId)!).filter(Boolean);
};
import { DaemonSettingsSchema } from "../gen/remoteagent/v1/local_pb";
import { SessionPage } from "./Session";
import { ImageStrip, LocalThumbs, ViewerImagesMeta, viewerImageKey } from "./Images";
import { SessionImageSyncState, SessionImageViewSchema, SessionViewerImageViewSchema } from "../gen/remoteagent/core/v1/session_view_pb";
import { ImageFormat } from "../gen/remoteagent/v1/event_pb";
import { useRemote } from "../ui";

function HostDock({
  r,
  sid,
  drafting = false,
  room,
  onExpand = () => undefined,
  onDetail = () => undefined,
  onPlan = () => undefined,
  onTerminal = () => undefined,
  dockOverride,
}: {
  r: DemoRemote;
  sid: string;
  drafting?: boolean;
  room?: number;
  onExpand?: () => void;
  onDetail?: (approvalId: string) => void;
  onPlan?: () => void;
  onTerminal?: () => void;
  dockOverride?: import("../gen/remoteagent/core/v1/session_view_pb").SessionDockView;
}) {
  useRemote(r);
  const host = useCoreHost(r);
  const vm = useSessionView(host, sid);
  return (
    <Dock
      sessionId={sid}
      dock={dockOverride ?? vm.dock}
      header={vm.header}
      drafting={drafting}
      room={room}
      onExpand={onExpand}
      onDetail={onDetail}
      onPlan={onPlan}
      onTerminal={onTerminal}
      onEditApprovalDeny={(approvalId, open) => host.sessionEditApprovalDeny(sid, approvalId, open)}
      onResolveApproval={(approvalId, allow, always, reason) => host.sessionResolveApproval(sid, approvalId, allow, always, reason)}
      onToggleQuestionOption={(questionId, optionNum) => host.sessionToggleQuestionOption(sid, questionId, optionNum)}
      onAnswerQuestion={(questionId, optionNum, optionNums) => host.sessionAnswerQuestion(sid, questionId, optionNum, optionNums ?? [])}
      onAnswerPlan={(choice) => host.sessionAnswerPlan(sid, choice)}
      onRetryCommand={(slotKey) => host.sessionRetryCommand(sid, slotKey)}
      onAbandonCommand={(slotKey) => host.sessionAbandonCommand(slotKey, sid)}
    />
  );
}

function HostQuestionPage({ r, sid }: { r: DemoRemote; sid: string }) {
  useRemote(r);
  const host = useCoreHost(r);
  const vm = useSessionView(host, sid);
  const q = vm.dock?.detail.case === "question" ? vm.dock.detail.value : undefined;
  if (!vm.dock || !q) return null;
  return (
    <QuestionPage
      dock={vm.dock}
      q={q}
      canSend={vm.header?.capabilities?.canSend ?? true}
      agentName={vm.header?.agentName || ""}
      title="t"
      onBack={() => undefined}
      onTerminal={() => undefined}
      onToggleQuestionOption={(questionId, optionNum) => host.sessionToggleQuestionOption(sid, questionId, optionNum)}
      onAnswerQuestion={(questionId, optionNum, optionNums) => host.sessionAnswerQuestion(sid, questionId, optionNum, optionNums ?? [])}
      onRetryCommand={(slotKey) => host.sessionRetryCommand(sid, slotKey)}
      onAbandonCommand={(slotKey) => host.sessionAbandonCommand(slotKey, sid)}
    />
  );
}

function HostPlanPage({ r, sid, text = "1. do it" }: { r: DemoRemote; sid: string; text?: string }) {
  useRemote(r);
  const host = useCoreHost(r);
  const vm = useSessionView(host, sid);
  if (!vm.dock) return null;
  const isClaude = vm.header?.agent === Agent.CLAUDE;
  const plan =
    vm.dock.detail.case === "plan"
      ? vm.dock.detail.value
      : create(SessionPlanDockViewSchema, {
          markdown: text,
          clearContextAvailable: !isClaude,
          choices: [
            ...(isClaude ? [] : [{ choice: PlanChoice.CLEAR_AND_IMPLEMENT, label: create(TextSchema, { literal: message("dock.plan_clear") }) }]),
            { choice: PlanChoice.IMPLEMENT, label: create(TextSchema, { literal: message("approval.approve") }) },
            { choice: PlanChoice.KEEP_PLANNING, label: create(TextSchema, { literal: message("dock.plan_keep") }) },
          ],
        });
  return (
    <PlanPage
      dock={vm.dock}
      plan={plan}
      canSend={vm.header?.capabilities?.canSend ?? true}
      title="t"
      onBack={() => undefined}
      onAnswerPlan={(choice) => host.sessionAnswerPlan(sid, choice)}
      onRetryCommand={(slotKey) => host.sessionRetryCommand(sid, slotKey)}
      onAbandonCommand={(slotKey) => host.sessionAbandonCommand(slotKey, sid)}
    />
  );
}

function HostModeSheet({ r, sid, onClose }: { r: DemoRemote; sid: string; onClose: () => void }) {
  useRemote(r);
  const host = useCoreHost(r);
  const vm = useSessionView(host, sid, undefined, { refreshModels: true, refreshSettings: true });
  return (
    <ModeSheet
      header={vm.header}
      actions={vm.actions}
      onClose={onClose}
      onSetMode={(mode) => host.sessionSetApprovalMode(sid, mode)}
    />
  );
}

function HostSessionSheet({ r, sid, onClose }: { r: DemoRemote; sid: string; onClose: () => void }) {
  useRemote(r);
  const host = useCoreHost(r);
  const vm = useSessionView(host, sid, undefined, { refreshModels: true, refreshSettings: true });
  return (
    <SessionSheet
      header={vm.header}
      actions={vm.actions}
      onClose={onClose}
      onRefreshModels={() => host.sessionOpen(sid, true, false)}
      onSetModel={(model, effort) => host.sessionSetModel(sid, model, effort)}
      onCompact={() => host.sessionSimpleCommand(sid, SessionSimpleCommandKind.COMPACT)}
      onAbandonCommand={(slotKey) => host.sessionAbandonCommand(slotKey, sid)}
    />
  );
}

function demoEvents(r: DemoRemote, sid: string): import("../gen/remoteagent/v1/event_pb").Event[] {
  return (r as unknown as { evs: Map<string, import("../gen/remoteagent/v1/event_pb").Event[]> }).evs.get(sid) ?? [];
}

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;
let host: HTMLElement;
const openedRemotes: DemoRemote[] = [];

function mount(node: React.ReactNode) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  act(() => root!.render(node));
}

async function mountAsync(node: React.ReactNode) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  await act(async () => root!.render(node));
}

afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = undefined;
  for (const r of openedRemotes.splice(0)) r.dispose();
  localStorage.clear();
});

// Commands remain asynchronous; only the demo's presentation delay is skipped.
function createDemo(q: URLSearchParams, pause = async (_ms: number) => undefined): DemoRemote {
  const r = DemoRemote.create(q, pause);
  openedRemotes.push(r);
  return r;
}

function barrier() {
  let release!: () => void;
  const wait = new Promise<void>((done) => { release = done; });
  return { wait, release };
}

function demo(): DemoRemote {
  // DemoRemote.create already calls loadDevices() and syncDemoToCore() (which starts CoreHost);
  // calling r.start() immediately would re-serialize and re-dispatch all demo sessions/events twice.
  return createDemo(new URLSearchParams());
}

const button = (text: string | RegExp, within: ParentNode = host) =>
  [...within.querySelectorAll("button")].find((b) => (typeof text === "string" ? b.textContent === text : text.test(b.textContent ?? ""))) as HTMLButtonElement | undefined;

/** The round button at the input's right: sends, or starts a new session. */
const sendButton = () => host.querySelector<HTMLButtonElement>(`button[aria-label="${message("composer.send")}"], button[aria-label="${message("new_session.start")}"]`) ?? undefined;

async function click(b: HTMLElement | undefined) {
  expect(b).toBeTruthy();
  await act(async () => b!.click());
}

/** Opens the project's settings, or an item of a session's ⋯ menu. */
async function fromMenu(item: string | RegExp, within: ParentNode = host) {
  if (item === "新会话设置") return click(within.querySelector<HTMLButtonElement>(".project-summary")!);
  await click(within.querySelector<HTMLButtonElement>(".navbar .more")!);
  await click(button(item));
}

/** A row's value in the new-session settings. */
const setting = (name: string) =>
  [...document.querySelectorAll(":is(.sheet, .composer-picker) .mi")].find((r) => r.querySelector(".mt")?.textContent === name)?.querySelector(".mv")?.textContent ?? "";

/** The CLI the new task's sentence names, and picking another there. */
const cliPicked = () => host.querySelector(".tok.cli")?.textContent;
async function pickCli(name: string) {
  await click(host.querySelector<HTMLButtonElement>(".tok.cli")!);
  await click(button(name, document.querySelector(":is(.sheet, .composer-picker)")!));
}
function pickCliNow(name: string) {
  act(() => host.querySelector<HTMLButtonElement>(".tok.cli")!.click());
  act(() => button(name, document.querySelector(":is(.sheet, .composer-picker)")!)!.click());
}

/** The project the wide new task names, and the start's sentence there. */
const startProject = () => host.querySelector(".wstart .sent .tok.p")?.textContent;

it("keeps the context warning and the settings behind ⋯ on a narrow phone", async () => {
  const viewport = (window as unknown as { happyDOM: { setViewport(size: { width: number; height: number }): void } }).happyDOM;
  const r = demo();
  const s = demoSessions(r).get("s-ctx")!;
  try {
    act(() => viewport.setViewport({ width: 320, height: 740 }));
    await mountAsync(<SessionPage remote={r} sessionId={s.id} onBack={() => undefined} wide={false} />);
    // ⋯ carries the high context as a dot, and its menu the reading; ＋
    // only adds images.
    expect(host.querySelector(".more.context-high")?.getAttribute("aria-label")).toContain("上下文占用 86%");
    expect(host.querySelector(".cm-plus")?.getAttribute("aria-label")).toBe(message("image.add"));
    expect(host.querySelector(`button[aria-label="${message("composer.send")}"]`)).toBeTruthy();
    await fromMenu("上下文占用已用 86%");
    expect(host.textContent).toContain(message("session.settings"));
  } finally {
    act(() => viewport.setViewport({ width: 1024, height: 768 }));
  }
});

it("chooses the computer for a new folder with a segmented control, only where there is more than one, and has no 取消", () => {
  const listing = { kind: { case: "listDirectories", value: { path: "/home/x", parent: "", dirs: [] } } } as never;
  const several = demo();
  vi.spyOn(several, "machineCommand").mockResolvedValue(listing);
  mount(<NewFlow remote={several} go={() => undefined} start="new" onClose={() => undefined} />);
  expect(host.querySelectorAll(".seg.machines button").length).toBe(demoMachines(several).size);
  expect(button(message("common.cancel", {}, "zh-CN"))).toBeUndefined();
  act(() => root!.unmount());
  const one = demo();
  vi.spyOn(one, "machineCommand").mockResolvedValue(listing);
  keepOnlyMachines(one, [...demoMachines(one).keys()][0]);
  mount(<NewFlow remote={one} go={() => undefined} start="new" onClose={() => undefined} />);
  expect(host.querySelector(".seg.machines")).toBeNull();
  expect(button(message("common.cancel", {}, "zh-CN"))).toBeUndefined();
});

it("gives an open dock about 60% of the chat column, 240 at the least, within its room", () => {
  // A phone: 700 high, of which the dock may take 470 under its line.
  expect(dockContentMax(470, 700)).toBe(420);
  // A short window: still 240, if the room allows it.
  expect(dockContentMax(300, 320)).toBe(240);
  expect(dockContentMax(220, 320)).toBe(176);
  // Not measured yet: the stylesheet's 240.
  expect(dockContentMax(Infinity, 0)).toBeUndefined();
});

function AskDock({ r, room, drafting = false }: { r: DemoRemote; room?: number; drafting?: boolean }) {
  return <HostDock r={r} sid="s-ask" drafting={drafting} room={room} />;
}

it("starts an item as one line only when it comes while a draft is in the input", async () => {
  // Focus alone (a computer keeps it after sending) leaves a new item open.
  const r = demo();
  await mountAsync(<AskDock r={r} />);
  expect(host.querySelector(".pending.open")).toBeTruthy();
  // Typing afterwards does not fold the open one.
  await act(async () => root!.render(<AskDock r={r} drafting />));
  expect(host.querySelector(".pending.open")).toBeTruthy();
  // With a draft in the input a new item comes as one line, and opens on a tap.
  const r2 = demo();
  await act(async () => root!.render(<AskDock key="r2" r={r2} drafting />));
  expect(host.querySelector(".pending:not(.open)")).toBeTruthy();
  await click(host.querySelector<HTMLButtonElement>(".pending-sum")!);
  expect(host.querySelector(".pending.open")).toBeTruthy();
  await act(async () => root!.render(<AskDock key="r2" r={r2} drafting />));
  expect(host.querySelector(".pending.open")).toBeTruthy();
});

it("keeps a question's progress across collapsing the dock", async () => {
  const r = demo();
  await mountAsync(<AskDock r={r} />);
  await click(button(/^只升小版本/));
  await vi.waitFor(() => expect(host.textContent).toContain(message("dock.question_progress", {"index":2,"count":2})), { timeout: 3000 });
  // The keyboard comes up and leaves no room, then goes away again.
  await act(async () => root!.render(<AskDock r={r} room={100} />));
  expect(host.querySelector(".pending:not(.open)")).toBeTruthy();
  await act(async () => root!.render(<AskDock r={r} />));
  expect(host.textContent).toContain(message("dock.question_progress", {"index":2,"count":2}));
  expect(host.textContent).toContain("要顺便更新 go.mod 的 Go 版本吗？");
});

it("keeps the dock's buttons out of its scrolling content", async () => {
  const r = demo();
  await mountAsync(<HostDock r={r} sid="s-appr" />);
  const dock = host.querySelector(".dock")!;
  const scroll = dock.querySelector(".pending-scroll")!;
  expect(scroll.textContent).toContain("rm -rf gen/remoteagent");
  for (const b of ["拒绝", "允许"]) {
    const el = button(b, dock)!;
    expect(scroll.contains(el)).toBe(false);
  }
});

/** What the project has stored for new sessions of a CLI. */
const savedSet = (r: DemoRemote, path: string, agent = Agent.CODEX) => r.projectPrefs().settings.find((s) => s.path === path)?.agents.find((a) => a.agent === agent);

it("keeps saved project settings as sessions change", () => {
  const r = demo();
  mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={() => undefined} onBack={() => undefined} />);
  // The remembered CLI is the one the sentence names; the summary does not name it again, nor an approval mode.
  const line = () => `${cliPicked()} / ${host.querySelector(".acc .project-summary")?.textContent}`;
  expect(line()).toMatch(/^Codex \/ gpt-6-astra$/i);
  // The Claude Code session in foo becomes the most recent one.
  act(() => {
    demoSessions(r).get("s-claude")!.updatedMs = BigInt(Date.now() + 60_000);
    (r as unknown as { changed(): void }).changed();
  });
  expect(line()).toMatch(/^Codex \/ gpt-6-astra$/i);
});

it("leaves an unknown approval mode unsaid in the navbar, and a new session does not say a mode at all", async () => {
  const r = demo();
  const sent: { mode?: number }[] = [];
  r.machineCommand = async (m: string, cmd: CommandKind): Promise<CommandResult> => {
    if (cmd?.case === "createSession") {
      sent.push({ mode: cmd.value.mode });
      throw new CommandError("failed_precondition", "stop here");
    }
    return DemoRemote.prototype.machineCommand.call(r, m, cmd);
  };
  // s-run's CLI has not said its mode.
  patchDemoSession(r, "s-run", { mode: ApprovalMode.UNSPECIFIED, approvalsReviewer: "", approvalPolicy: "", sandbox: "", collaborationMode: "" });
  await mountAsync(<SessionPage remote={r} sessionId="s-run" onBack={() => undefined} wide={false} />);
  expect(host.querySelector(".navbar .title > span")!.textContent).toBe(message("list_state.running", {}, "zh-CN"));
  act(() => root!.unmount());
  host.remove();
  // Neither the project nor the machine says how a new Codex session starts.
  for (const a of demoMachines(r).get("mac")!.meta!.agents) a.defaultModeSource = 0;
  mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={() => undefined} onBack={() => undefined} />);
  await vi.waitFor(() => expect(host.querySelector(".project-summary")?.textContent).toMatch(/^GPT-6-Astra · medium$/));
  await fromMenu("新会话设置");
  expect(document.querySelector(":is(.sheet, .composer-picker)")!.textContent).not.toMatch(/审批|未读到/);
  await click(button(message("common.done", {}, "zh-CN"), document));
  await act(async () => {
    const input = host.querySelector<HTMLTextAreaElement>(`textarea[aria-label="${message("new_session.first_message", {}, "zh-CN")}"]`)!;
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(input, "加限流");
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await click(sendButton());
  await vi.waitFor(() => expect(sent).toHaveLength(1));
  expect(sent[0]).toMatchObject({ mode: ApprovalMode.UNSPECIFIED });
});

it("shows a failed first listing and lists again", async () => {
  const r = createDemo(new URLSearchParams("empty=none&list=fail"));
  r.start();
  mount(<Home remote={r} go={() => undefined} />);
  expect(isRemoteListed(r)).toBe(false);
  expect(host.querySelector(".skels")).toBeNull();
  expect(host.textContent).toContain(message("home.list_failed", { reason: message("errors.connection_timed_out") }, "zh-CN"));
  // Retrying clears the list error and populates the home state.
  await click(button(message("common.retry", {}, "zh-CN")));
  expect(isRemoteListed(r)).toBe(true);
  expect(host.textContent).not.toContain("没能读取会话列表");
});

it("greys out modes a Claude Code session cannot switch to, and effort for a model without any", async () => {
  const r = demo();
  await mountAsync(<HostModeSheet r={r} sid="s-claude-idle" onClose={() => undefined} />);
  expect(button(new RegExp("^" + message("modes.full_access")))?.disabled).toBe(true);
  expect(host.textContent).toContain(message("modes.agent_own", { agent: "Claude Code" }));
  // The model list says which models come without auto; account restriction takes precedence.
  await vi.waitFor(() => expect(button(new RegExp("^" + message("modes.auto")))?.disabled).toBe(true), { timeout: 3000 });
  expect(host.textContent).toContain(message("modes.account_unsupported"));
  expect(button(new RegExp("^" + message("modes.ask")))?.disabled).toBe(false);
  // acceptEdits is none of the four: nothing is ticked, and it says so.
  expect(host.querySelector(".ck")).toBeNull();
  expect(host.textContent).toContain(message("modes.current_terminal", {"mode":"acceptEdits"}));
  expect(host.textContent).toContain("不提供切到 accept edits 的按钮");
  await act(async () => root!.render(<HostSessionSheet r={r} sid="s-claude-idle" onClose={() => undefined} />));
  await vi.waitFor(() => expect(host.textContent).toContain(message("session.no_effort_adjustment", {"model":"Haiku 4.5"})), { timeout: 3000 });
  expect(host.querySelector(".slider")).toBeNull();
});

it("offers no clear-and-implement on a Claude Code plan", async () => {
  const r = demo();
  await mountAsync(<HostPlanPage r={r} sid="s-claude" />);
  expect(button(message("approval.approve"))).toBeTruthy();
  expect(button(message("dock.plan_keep"))).toBeTruthy();
  expect(button(message("dock.plan_clear"))).toBeUndefined();
  await act(async () => root!.render(<HostPlanPage r={r} sid="s-plan" />));
  expect(button(message("dock.plan_clear_record"))).toBeTruthy();
});

it("shows Antigravity session settings as read-only, locks full-access modes, and hides fork", async () => {
  const r = demo();
  const s = demoSessions(r).get("s-idle")!;
  patchDemoSession(r, s.id, {
    agent: Agent.ANTIGRAVITY,
    model: "gemini-3.1-pro-high",
    effort: "high",
    mode: ApprovalMode.ASK,
    fullAccessUnavailable: true,
    contextTokens: 294_000n,
    contextWindow: 1_048_000n,
  });
  pushDemoEvent(r, s.id, { case: "tokenUsage", value: { lastTotalTokens: 294_000n, contextWindow: 1_048_000n } });
  r.machineCommand = async (m: string, cmd: CommandKind): Promise<CommandResult> => {
    if (cmd?.case === "listModels" && cmd.value.agent === Agent.ANTIGRAVITY) {
      return create(CommandResultSchema, {
        kind: {
          case: "listModels",
          value: {
            defaultModel: "gemini-3.1-pro-high",
            models: [
              { slug: "gemini-3.1-pro-high", displayName: "Gemini 3.1 Pro (High)", efforts: ["low", "medium", "high"], defaultEffort: "high" },
              { slug: "gemini-3-flash", displayName: "Gemini 3 Flash", efforts: ["low", "medium", "high"], defaultEffort: "high" },
            ],
          },
        },
      });
    }
    return DemoRemote.prototype.machineCommand.call(r, m, cmd);
  };
  await mountAsync(<HostModeSheet r={r} sid={s.id} onClose={() => undefined} />);
  await vi.waitFor(() => expect(button(new RegExp("^" + message("modes.auto")))?.disabled).toBe(false), { timeout: 3000 });
  expect(host.textContent).not.toContain(message("modes.account_unsupported"));
  expect(button(new RegExp("^" + message("modes.full_access")))?.disabled).toBe(true);
  expect(host.textContent).toContain(message("modes.agent_own", { agent: "Antigravity" }));
  expect(button(new RegExp("^" + message("modes.ask")))?.disabled).toBe(false);

  // When started in full access, all four modes are locked.
  patchDemoSession(r, s.id, { mode: ApprovalMode.FULL_ACCESS, modeLocked: true, fullAccessUnavailable: false });
  await act(async () => root!.render(<HostModeSheet r={r} sid={s.id} onClose={() => undefined} />));
  for (const label of [/^询问/, /^自动/, /^计划/, /^完全放行/]) {
    expect(button(label)?.disabled).toBe(true);
  }
  expect(host.textContent).toContain(message("modes.agent_own", { agent: "Antigravity" }));

  // Session settings show context & compact, with read-only model and effort.
  await act(async () => root!.render(<HostSessionSheet r={r} sid={s.id} onClose={() => undefined} />));
  await vi.waitFor(() => expect(host.textContent).toContain("Gemini 3.1 Pro (High)"), { timeout: 3000 });
  expect(host.textContent).toContain("28%");
  expect(button(message("session.compact"))).toBeTruthy();
  expect(host.textContent).toContain(message("session.model_locked"));
  expect(host.textContent).toContain(message("session.effort_locked"));
  expect(host.querySelector(".efforts")).toBeNull();

  // Session ⋯ menu omits 分叉会话 for Antigravity, and plan dock shows Antigravity's note.
  await act(async () => root!.render(<SessionPage remote={r} sessionId={s.id} onBack={() => undefined} wide={false} />));
  await click(host.querySelector<HTMLButtonElement>(".navbar .more")!);
  expect([...host.querySelectorAll(".menu .mi")].some((b) => /分叉/.test(b.textContent ?? ""))).toBe(false);
  const planDock = create(SessionDockViewSchema, {
    hasItem: true,
    kind: SessionDockKind.PLAN,
    itemId: "plan",
    detail: {
      case: "plan",
      value: create(SessionPlanDockViewSchema, {
        markdown: "1. do it",
        choices: [
          { choice: PlanChoice.IMPLEMENT, label: create(TextSchema, { literal: message("approval.approve") }) },
          { choice: PlanChoice.KEEP_PLANNING, label: create(TextSchema, { literal: message("dock.plan_keep") }) },
        ],
        note: create(TextSchema, { literal: message("dock.agy_plan_note") }),
      }),
    },
  });
  await act(async () => root!.render(<HostDock r={r} sid={s.id} dockOverride={planDock} />));
  expect(host.textContent).toContain(message("dock.agy_plan_note"));
});

it("replaces the new-task page in the history with the session it started", async () => {
  const r = demo();
  const go = vi.fn();
  mount(<NewBox remote={r} projectKey="/Users/me/Code/foo" go={go} />);
  await reviewType(host.querySelector<HTMLTextAreaElement>(`textarea[aria-label="${message("new_session.first_message", {}, "zh-CN")}"]`)!, "在 foo 里做");
  await act(async () => { sendButton()!.click(); });
  await vi.waitFor(() => expect(go).toHaveBeenCalledTimes(1));
  expect(go).toHaveBeenCalledWith(expect.stringMatching(/^s\//), true);
});

it("never sends one project's unknown start from another project's box", async () => {
  const r = demo();
  const sent: { cwd?: string; prompt?: string; requestId?: string }[] = [];
  r.machineCommand = async (_m: string, cmd: CommandKind, slot?: RequestSlot): Promise<CommandResult> => {
    if (cmd?.case === "createSession") {
      sent.push({ cwd: cmd.value.cwd, prompt: cmd.value.prompt, requestId: slot?.requestId });
      throw new CommandError("unknown_outcome", "连接超时", false, false, "unknown");
    }
    throw new CommandError("unavailable", "no");
  };
  const core = getCoreHost(r);
  mount(<NewBox remote={r} projectKey="/Users/me/Code/foo" go={() => undefined} />);
  await reviewType(host.querySelector<HTMLTextAreaElement>(`textarea[aria-label="${message("new_session.first_message", {}, "zh-CN")}"]`)!, "在 foo 里做");
  await act(async () => { sendButton()!.click(); });
  await vi.waitFor(() => expect(core.viewNewSession("/Users/me/Code/foo").frozen).toBe(true));
  act(() => root!.render(<NewBox remote={r} projectKey="/Users/me/Code/shop" go={() => undefined} />));
  expect(core.viewNewSession("/Users/me/Code/shop").frozen).toBe(false);
  await reviewType(host.querySelector<HTMLTextAreaElement>(`textarea[aria-label="${message("new_session.first_message", {}, "zh-CN")}"]`)!, "在 shop 里做");
  await act(async () => { sendButton()!.click(); });
  await vi.waitFor(() => expect(sent).toHaveLength(2));
  expect(sent[1]).toMatchObject({ cwd: "/Users/me/Code/shop", prompt: message("new_session.location", {"project":" shop 里做"}) });
  expect(sent[1].requestId).not.toBe(sent[0].requestId);
  // Back in foo, the unknown start is still the one retried.
  act(() => root!.render(<NewBox remote={r} projectKey="/Users/me/Code/foo" go={() => undefined} />));
  await act(async () => { sendButton()!.click(); });
  await vi.waitFor(() => expect(sent).toHaveLength(3));
  expect(sent[2]).toEqual(sent[0]);
});

it("shows an approval's whole command before its description in the dock", async () => {
  const r = createDemo(new URLSearchParams("longcmd=1"));
  r.start();
  // The forty-line command mounts while the keyboard leaves no room.
  await mountAsync(<HostDock r={r} sid="s-appr" room={100} />);
  await act(async () => root!.render(<HostDock r={r} sid="s-appr" room={Infinity} />));
  const scroll = host.querySelector(".pending-scroll")!;
  const cmd = scroll.querySelector("pre.cmd")!;
  expect(cmd.textContent!.split("\n")).toHaveLength(40);
  expect(cmd.nextElementSibling?.classList.contains("y")).toBe(true);
  // Nothing of it is cut away behind a page: it scrolls with the rest.
  expect(button(message("markdown.expand", {}, "zh-CN"))).toBeUndefined();
});

it("puts a card's command first, five whole lines of it, and allows only once it is seen whole", async () => {
  const r = createDemo(new URLSearchParams("longcmd=1"));
  r.start();
  mount(<Home remote={r} go={() => undefined} />);
  const card = () => host.querySelector(".tc")!;
  const cmd = card().querySelector("pre.cmd")!;
  expect(cmd.textContent).toContain("set -euo pipefail");
  // Head, title, where, then the command, then the description, then the buttons.
  const order = [...card().children].map((e) => e.className || e.tagName);
  expect(order.indexOf("cmd clamp")).toBeGreaterThan(order.indexOf("m"));
  expect(order.indexOf("cmd clamp")).toBeLessThan(order.indexOf("y"));
  expect(order.indexOf("y")).toBeLessThan(order.indexOf("btns decide"));
  // No layout here: the count is the command's own 40 lines, five shown.
  expect(card().querySelector(".ml")!.textContent).toBe(message("markdown.ios_hidden_lines", {"count":35}));
  // Not seen whole, it cannot be allowed: 不允许 and 看完整命令.
  expect(button(message("approval.allow"), card())).toBeUndefined();
  expect(button(message("approval.deny"), card())).toBeTruthy();
  await click(button(message("approval.full_command"), card()));
  expect(cmd.classList.contains("clamp")).toBe(false);
  expect(card().querySelector(".ml")!.textContent).toContain(message("markdown.line_count", {"count":40}));
  expect(button(message("approval.allow"), card())?.disabled).toBe(false);
  await click(button(message("markdown.collapse", {}, "zh-CN"), card()));
  expect(cmd.classList.contains("clamp")).toBe(true);
  expect(button(message("approval.allow"), card())).toBeUndefined();
});

it("allows a card's command of five lines or fewer right away", () => {
  const r = demo();
  mount(<Home remote={r} go={() => undefined} />);
  // s-appr's first approval runs five lines.
  const card = host.querySelector(".tc")!;
  expect(card.querySelector("pre.cmd")!.textContent).toContain("rm -rf gen/remoteagent");
  expect(card.querySelector("pre.cmd")!.classList.contains("clamp")).toBe(false);
  expect(card.textContent).not.toContain("没显示");
  expect(button(message("approval.full_command"), card)).toBeUndefined();
  expect(button(message("approval.allow"), card)).toBeTruthy();
});

function ClaudeAsk({ r }: { r: DemoRemote }) {
  return <HostDock r={r} sid="s-claude" />;
}

it("shows a dock with no room to open as one line that opens its page", async () => {
  const r = demo();
  const opened: string[] = [];
  const dock = (room: number) => (
    <HostDock
      r={r}
      sid="s-appr"
      room={room}
      onExpand={() => opened.push("expand")}
      onDetail={(id) => opened.push("detail:" + id)}
      onPlan={() => opened.push("plan")}
      onTerminal={() => opened.push("terminal")}
    />
  );
  await mountAsync(dock(Infinity));
  expect(host.querySelector(".pending:not(.open)")).toBeNull();
  // No room: the card needs at least its margin.
  await act(async () => root!.render(dock(0)));
  const mini = host.querySelector(".pending:not(.open)")!;
  expect(mini.textContent).toContain(message("approval.title"));
  await click(mini.querySelector<HTMLButtonElement>(".pending-sum")!);
  expect(opened).toEqual(["detail:a1"]);
});

function ClaudeQuestionPage({ r }: { r: DemoRemote }) {
  return <HostQuestionPage r={r} sid="s-claude" />;
}

it("gives the next question call on the page fresh options", async () => {
  const r = demo();
  const gate = barrier();
  const real = r.command.bind(r);
  r.command = async (sid: string, cmd: CommandKind, slot?: RequestSlot) => {
    if (cmd?.case === "answerQuestion") await gate.wait;
    return real(sid, cmd, slot);
  };
  // A second call waits after the first.
  pushDemoEvent(r, "s-claude", {
    case: "questionAsked",
    value: { questionId: "cq2", questions: [{ text: "还要限流吗？", options: [{ label: "要" }, { label: "不要" }] }] },
  });
  await mountAsync(<ClaudeQuestionPage r={r} />);
  await click(button(/按 IP/));
  await click(button(message("dock.submit_selected", {"count":1})));
  await vi.waitFor(() => expect(button(/按 IP/)?.disabled).toBe(true));
  gate.release();
  await act(async () => {
    pushDemoEvent(r, "s-claude", { case: "questionAnswered", value: { questionId: "cq" } });
  });
  expect(button(/^要/)?.disabled).toBe(false);
});

it("keeps the message being typed when a page opens and closes", async () => {
  const r = demo();
  await mountAsync(<SessionPage remote={r} sessionId="s-plan" onBack={() => undefined} wide={false} />);
  const input = () => host.querySelector<HTMLTextAreaElement>("textarea[aria-label=消息]")!;
  await act(async () => {
    const set = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!;
    set.call(input(), "顺便看下 lint");
    input().dispatchEvent(new Event("input", { bubbles: true }));
  });
  expect(input().value).toBe("顺便看下 lint");
  // The docked plan is open: to its page, then back.
  await click(button(message("markdown.expand", {}, "zh-CN")));
  expect(host.querySelector(".navbar")!.textContent).toContain(message("modes.plan"));
  expect(button(message("dock.plan_clear_record"))).toBeTruthy();
  await click(host.querySelector<HTMLButtonElement>(".navbar .back")!);
  expect(input().value).toBe("顺便看下 lint");
});

it("does not start an empty session when 重试 is tapped after the text was cleared", async () => {
  const r = demo();
  const sent: string[] = [];
  r.machineCommand = async (_m: string, cmd: CommandKind): Promise<CommandResult> => {
    if (cmd?.case === "createSession") sent.push(cmd.value.prompt ?? "");
    throw new CommandError("unavailable", "MacBook 没有回应");
  };
  mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={() => undefined} onBack={() => undefined} />);
  const input = () => host.querySelector<HTMLTextAreaElement>(`textarea[aria-label="${message("new_session.first_message", {}, "zh-CN")}"]`)!;
  const write = (text: string) =>
    act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(input(), text);
      input().dispatchEvent(new Event("input", { bubbles: true }));
    });
  await write("加限流");
  await click(sendButton());
  await vi.waitFor(() => expect(host.textContent).toContain("启动失败"));
  expect(sent).toEqual(["加限流"]);
  // The send button is disabled now; the banner's 重试 is held to the same rule.
  await write("");
  expect(sendButton()?.disabled).toBe(true);
  await click(button(message("common.retry", {}, "zh-CN")));
  await act(async () => undefined);
  expect(sent).toEqual(["加限流"]);
});

it("never renews a session start of unknown outcome, even once it expired", async () => {
  const realNow = Date.now;
  let clockOffset = 0;
  const nowSpy = vi.spyOn(Date, "now").mockImplementation(() => realNow() + clockOffset);
  try {
    const r = demo();
    const sent: string[] = [];
    let attempt = 0;
    const real = r.machineCommand.bind(r);
    r.machineCommand = async (m: string, cmd: CommandKind, slot?: RequestSlot): Promise<CommandResult> => {
      if (cmd?.case === "createSession") {
        attempt++;
        sent.push(slot!.requestId);
        if (attempt === 1) throw new CommandError("unknown_outcome", "连接超时", false, false, "unknown");
        if (attempt === 2) {
          clockOffset = 400_000;
          throw new CommandError("path_changed", "expired");
        }
        throw new CommandError("unknown_outcome", "连接超时", false, false, "unknown");
      }
      return real(m, cmd, slot);
    };
    mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={() => undefined} onBack={() => undefined} />);
    const input = () => host.querySelector<HTMLTextAreaElement>(`textarea[aria-label="${message("new_session.first_message", {}, "zh-CN")}"]`)!;
    await act(async () => {
      const set = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!;
      set.call(input(), "加限流");
      input().dispatchEvent(new Event("input", { bubbles: true }));
    });
    await click(sendButton());
    await vi.waitFor(() => expect(host.textContent).toContain("不确定是否已经启动"));
    await click(sendButton());
    await vi.waitFor(() => expect(sent).toHaveLength(2));
    // Retried as the same request; then its recovery deadline has passed.
    expect(sent[1]).toBe(sent[0]);
    await vi.waitFor(() =>
      expect(host.textContent).toContain(message("new_session.expired_start_prompt", { prompt: "加限流" }, "zh-CN")),
    );
    expect(sendButton()?.disabled).toBe(true);
    expect(sent).toHaveLength(2);
    // Only giving it up allows a new start, under a new request ID.
    await click(button(message("new_session.abandon_start", {}, "zh-CN")));
    await click(sendButton());
    await vi.waitFor(() => expect(sent).toHaveLength(3));
    expect(sent[2]).not.toBe(sent[0]);
  } finally {
    nowSpy.mockRestore();
  }
});

it("abandons a frozen unexpired start and gives the next request a new ID", async () => {
  const r = demo();
  const sent: string[] = [];
  r.machineCommand = async (_m: string, cmd: CommandKind, slot?: RequestSlot): Promise<CommandResult> => {
    if (cmd?.case === "createSession") sent.push(slot!.requestId);
    throw new CommandError("unknown_outcome", "连接超时", false, false, "unknown");
  };
  mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={() => undefined} onBack={() => undefined} />);
  const input = host.querySelector<HTMLTextAreaElement>(`textarea[aria-label="${message("new_session.first_message", {}, "zh-CN")}"]`)!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(input, "加限流");
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await click(sendButton());
  await vi.waitFor(() => expect(button(message("new_session.abandon_start", {}, "zh-CN"))).toBeTruthy());
  expect(sendButton()?.disabled).toBe(false);
  await click(button(message("new_session.abandon_start", {}, "zh-CN")));
  await click(sendButton());
  await vi.waitFor(() => expect(sent).toHaveLength(2));
  expect(sent[1]).not.toBe(sent[0]);
});

it("keeps an answer of unknown outcome unknown when its retry comes back expired", async () => {
  const r = demo();
  const slots: string[] = [];
  const answers = [new CommandError("unknown_outcome", "连接超时", false, false, "unknown"), new CommandError("expired", "expired")];
  r.command = async (_s: string, cmd: CommandKind, slot?: RequestSlot): Promise<CommandResult> => {
    if (cmd?.case === "answerQuestion") {
      slots.push(slot!.requestId);
      const e = answers.shift();
      if (e) throw e;
    }
    return create(CommandResultSchema, {});
  };
  await mountAsync(<ClaudeAsk r={r} />);
  await click(button(/按 IP/));
  await click(button(message("dock.submit_selected", {"count":1})));
  await vi.waitFor(() => expect(host.textContent).toContain("连接超时"));
  await click(button(message("common.retry", {}, "zh-CN")));
  await vi.waitFor(() => expect(slots).toHaveLength(2));
  await vi.waitFor(() => expect(host.textContent).toContain(message("errors.the_computer_s_reply_could_not_be_verified_command")));
  await click(button(message("common.retry", {}, "zh-CN")));
  await vi.waitFor(() => expect(slots).toHaveLength(3));
  expect(new Set(slots).size).toBe(1);
});

it("keeps an answer of unknown outcome unknown when its retry finds the machine offline", async () => {
  const r = demo();
  const slots: string[] = [];
  const answers = [new CommandError("unknown_outcome", "连接超时", false, false, "unknown"), new CommandError("unavailable", "电脑不在线，指令没有发出")];
  r.command = async (_s: string, cmd: CommandKind, slot?: RequestSlot): Promise<CommandResult> => {
    if (cmd?.case === "answerQuestion") {
      slots.push(slot!.requestId);
      const e = answers.shift();
      if (e) throw e;
    }
    return create(CommandResultSchema, {});
  };
  await mountAsync(<ClaudeAsk r={r} />);
  await click(button(/按 IP/));
  await click(button(message("dock.submit_selected", {"count":1})));
  await vi.waitFor(() => expect(host.textContent).toContain("连接超时"));
  await click(button(message("common.retry", {}, "zh-CN")));
  await vi.waitFor(() => expect(slots).toHaveLength(2));
  await vi.waitFor(() => expect(host.textContent).toContain(message("errors.the_computer_s_reply_could_not_be_verified_command")));
  await click(button(message("common.retry", {}, "zh-CN")));
  await vi.waitFor(() => expect(slots).toHaveLength(3));
  expect(new Set(slots).size).toBe(1);
});

describe("an unknown session start", () => {
  function setup(outcomes: (CommandError | "wait")[]) {
    const r = demo();
    const sent: { id: string; prompt: string; agent: number }[] = [];
    let release: (() => void) | undefined;
    r.machineCommand = async (_m: string, cmd: CommandKind, slot?: RequestSlot): Promise<CommandResult> => {
      if (cmd?.case !== "createSession") throw new CommandError("unavailable", "no");
      sent.push({ id: slot!.requestId, prompt: cmd.value.prompt ?? "", agent: cmd.value.agent ?? 0 });
      const o = outcomes.shift() ?? new CommandError("unknown_outcome", "连接超时", false, false, "unknown");
      if (o === "wait") {
        await new Promise<void>((res) => (release = res));
        throw new CommandError("unknown_outcome", "连接超时", false, false, "unknown");
      }
      throw o;
    };
    mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={() => undefined} onBack={() => undefined} />);
    const type = async (value: string) =>
      act(async () => {
        const input = host.querySelector<HTMLTextAreaElement>(`textarea[aria-label="${message("new_session.first_message", {}, "zh-CN")}"]`)!;
        Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(input, value);
        input.dispatchEvent(new Event("input", { bubbles: true }));
      });
    const send = async (n: number) => {
      await click(sendButton());
      await vi.waitFor(() => expect(sent).toHaveLength(n));
      await vi.waitFor(() => expect(host.textContent).toContain("不确定是否已经启动"));
    };
    return { r, sent, type, send, release: () => release?.() };
  }

  it("is retried as the same request when only whitespace changed", async () => {
    const t = setup([]);
    await t.type("加限流");
    await t.send(1);
    await t.type("加限流 ");
    await t.send(2);
    expect(t.sent[1].id).toBe(t.sent[0].id);
  });

  it("is not given up by typing while it is on its way", async () => {
    const t = setup(["wait"]);
    await t.type("加限流");
    await click(sendButton());
    await vi.waitFor(() => expect(t.sent).toHaveLength(1));
    await t.type("加限流\n");
    await act(async () => t.release());
    await vi.waitFor(() => expect(host.textContent).toContain("不确定是否已经启动"));
    await t.send(2);
    expect(t.sent[1].id).toBe(t.sent[0].id);
  });

  it("stays the same start while the page's settings follow another session", async () => {
    const t = setup([]);
    await t.type("加限流");
    await t.send(1);
    // The Claude Code session becomes the project's latest meanwhile.
    act(() => {
      demoSessions(t.r).get("s-claude")!.updatedMs = BigInt(Date.now() + 60_000);
      (t.r as unknown as { changed(): void }).changed();
    });
    await t.send(2);
    expect(t.sent[1]).toEqual(t.sent[0]);
  });

  it("gives way to a different start, even once it expired", async () => {
    const baseNow = Date.now();
    const nowSpy = vi.spyOn(Date, "now").mockReturnValue(baseNow);
    try {
      const r = demo();
      const sent: { id: string; prompt?: string }[] = [];
      let attempt = 0;
      const real = r.machineCommand.bind(r);
      r.machineCommand = async (m: string, cmd: CommandKind, slot?: RequestSlot): Promise<CommandResult> => {
        if (cmd?.case === "createSession") {
          attempt++;
          sent.push({ id: slot!.requestId, prompt: cmd.value.prompt });
          if (attempt === 1) throw new CommandError("unknown_outcome", "连接超时", false, false, "unknown");
          if (attempt === 2) {
            nowSpy.mockReturnValue(baseNow + 400_000);
            throw new CommandError("path_changed", "expired");
          }
          throw new CommandError("unknown_outcome", "连接超时", false, false, "unknown");
        }
        return real(m, cmd, slot);
      };
      mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={() => undefined} onBack={() => undefined} />);
      const input = () => host.querySelector<HTMLTextAreaElement>(`textarea[aria-label="${message("new_session.first_message", {}, "zh-CN")}"]`)!;
      const write = (v: string) => act(async () => {
        Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(input(), v);
        input().dispatchEvent(new Event("input", { bubbles: true }));
      });
      await write("加限流");
      await click(sendButton());
      await vi.waitFor(() => expect(sent).toHaveLength(1));
      await click(sendButton());
      await vi.waitFor(() => expect(sent).toHaveLength(2));
      await vi.waitFor(() =>
        expect(host.textContent).toContain(message("new_session.expired_start_prompt", { prompt: "加限流" }, "zh-CN")),
      );
      expect(sendButton()?.disabled).toBe(true);
      await write("给登录接口加限流");
      expect(sendButton()?.disabled).toBe(false);
      await click(sendButton());
      await vi.waitFor(() => expect(sent).toHaveLength(3));
      expect(sent[2].id).not.toBe(sent[0].id);
      expect(sent[2].prompt).toBe("给登录接口加限流");
    } finally {
      nowSpy.mockRestore();
    }
  });
});

describe("an unknown session start, after leaving its page and coming back", () => {
  const page = (r: DemoRemote) => <ProjectPage remote={r} pkey="/Users/me/Code/foo" go={() => undefined} onBack={() => undefined} />;
  const input = () => host.querySelector<HTMLTextAreaElement>(`textarea[aria-label="${message("new_session.first_message", {}, "zh-CN")}"]`)!;
  const type = async (value: string) =>
    act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(input(), value);
      input().dispatchEvent(new Event("input", { bubbles: true }));
    });
  const leave = () => {
    act(() => root!.unmount());
    host.remove();
  };

  it("is retried on the machine and with the images it was sent with (review r2)", async () => {
    const r = demo();
    r.prepareImageOverride = async () => ({
      bytes: new Uint8Array([0x89, 0x50, 0x4e, 0x47]),
      format: "png" as const,
      width: 1,
      height: 1,
      thumbBytes: new Uint8Array([0x89, 0x50, 0x4e, 0x47]),
    });
    const uploads: string[] = [];
    const sent: { machine: string; id: string; prompt?: string; imageIds?: string[] }[] = [];
    r.machineCommand = async (m: string, cmd: CommandKind, slot?: RequestSlot): Promise<CommandResult> => {
      if (cmd?.case === "commitBlobWrite") {
        uploads.push(m);
      }
      if (cmd?.case === "createSession") {
        sent.push({ machine: m, id: slot!.requestId, prompt: cmd.value.prompt, imageIds: cmd.value.imageIds });
        throw new CommandError("unknown_outcome", "连接超时", false, false, "unknown");
      }
      return DemoRemote.prototype.machineCommand.call(r, m, cmd);
    };
    // The project's own machine is offline: this start goes to another.
    setDemoOnline(r, "mac", false);
    mount(page(r));
    await click(button(message("new_session.change_machine", {}, "zh-CN")));
    await click([...document.querySelectorAll<HTMLButtonElement>(".sheet button")].find((b) => b.textContent?.includes("iMac")));
    if (document.querySelector(".sheet")) await click(button(message("common.done", {}, "zh-CN"), document));
    await act(async () => {
      const file = host.querySelector<HTMLInputElement>("input[type=file]")!;
      Object.defineProperty(file, "files", { value: [new File(["x"], "a.png", { type: "image/png" })], configurable: true });
      file.dispatchEvent(new Event("change", { bubbles: true }));
    });
    await type("看这张图");
    await vi.waitFor(() => expect(sendButton()?.disabled).toBe(false));
    await click(sendButton());
    await vi.waitFor(() => expect(host.textContent).toContain("不确定是否已经启动"));
    expect(sent).toHaveLength(1);
    expect(sent[0]).toMatchObject({ machine: "imac", prompt: "看这张图" });
    expect(sent[0].imageIds).toHaveLength(1);
    // The page is left; the project's own machine comes back meanwhile.
    leave();
    setDemoOnline(r, "mac", true);
    mount(page(r));
    await act(async () => undefined);
    // The page shows the start that is pending: its message, its machine, its image as uploaded.
    expect(input().value).toBe("看这张图");
    expect(host.querySelector(".tok.m")!.textContent).toContain("iMac");
    expect(host.querySelectorAll(".att-tray .pic").length).toBe(1);
    expect(uploads).toEqual(["imac"]);
    await click(sendButton());
    await vi.waitFor(() => expect(sent).toHaveLength(2));
    expect(sent[1]).toEqual(sent[0]);
  });

  it("stays on its way, and nothing else is started in its place (review r2)", async () => {
    const r = demo();
    const sent: { id: string; prompt?: string }[] = [];
    const answers: ((e?: CommandError) => void)[] = [];
    r.machineCommand = async (m: string, cmd: CommandKind, slot?: RequestSlot): Promise<CommandResult> => {
      if (cmd?.case !== "createSession") return DemoRemote.prototype.machineCommand.call(r, m, cmd);
      sent.push({ id: slot!.requestId, prompt: cmd.value.prompt });
      const e = await new Promise<CommandError | undefined>((resolve) => answers.push(resolve));
      throw e ?? new CommandError("unknown_outcome", "连接超时", false, false, "unknown");
    };
    mount(page(r));
    await type("加限流");
    await vi.waitFor(() => expect(sendButton()?.disabled).toBe(false));
    await click(sendButton());
    await vi.waitFor(() => expect(sent).toHaveLength(1));
    // Left and reopened while the request is on its way.
    leave();
    mount(page(r));
    expect(input().value).toBe("加限流");
    expect(host.textContent).toContain("上启动…");
    // Another message cannot go while that one is out.
    await type("给登录接口加限流");
    expect(sendButton()?.disabled).toBe(true);
    await click(sendButton());
    expect(sent).toHaveLength(1);
    // Its reply is lost: the page that is open now says so, and the other message is a new start.
    await act(async () => answers[0]());
    await vi.waitFor(() => expect(host.textContent).toContain("不确定是否已经启动"));
    expect(sendButton()?.disabled).toBe(false);
    await click(sendButton());
    await vi.waitFor(() => expect(sent).toHaveLength(2));
    expect(sent[1]).toMatchObject({ prompt: "给登录接口加限流" });
    expect(sent[1].id).not.toBe(sent[0].id);
    // That one's reply is lost too: it is retried as itself.
    await act(async () => answers[1]());
    await vi.waitFor(() => expect(host.textContent).toContain("不确定是否已经启动"));
    await click(sendButton());
    await vi.waitFor(() => expect(sent).toHaveLength(3));
    expect(sent[2]).toEqual(sent[1]);
  });

  it("keeps what was chosen for the next message once its session has started", async () => {
    const r = demo();
    const sent: { machine: string; prompt?: string }[] = [];
    let answer!: () => void;
    r.machineCommand = async (m: string, cmd: CommandKind): Promise<CommandResult> => {
      if (cmd?.case === "createSession") {
        sent.push({ machine: m, prompt: cmd.value.prompt });
        if (sent.length === 1) await new Promise<void>((resolve) => (answer = resolve));
      }
      return DemoRemote.prototype.machineCommand.call(r, m, cmd);
    };
    const before = demoSessions(r).size;
    mount(page(r));
    await type("加限流");
    await vi.waitFor(() => expect(sendButton()?.disabled).toBe(false));
    await click(sendButton());
    await vi.waitFor(() => expect(sent).toEqual([{ machine: "mac", prompt: "加限流" }]));
    // Left and reopened while the request is on its way; its machine goes
    // offline, and the next message is given another one, for this once.
    leave();
    setDemoOnline(r, "mac", false);
    mount(page(r));
    await type("给登录接口加限流");
    const useImac = [...host.querySelectorAll<HTMLButtonElement>(".offline-draft .mi")].find((b) =>
      b.textContent?.includes("iMac"),
    );
    if (useImac) {
      await click(useImac);
    } else {
      await click(button(message("new_session.change_machine", {}, "zh-CN")));
      await click([...document.querySelectorAll<HTMLButtonElement>(".sheet button")].find((b) => b.textContent?.includes("iMac")));
      if (document.querySelector(".sheet")) await click(button(message("common.done", {}, "zh-CN"), document));
    }
    expect(host.querySelector(".tok.m")!.textContent).toContain("iMac");
    // The first session starts, its machine back meanwhile.
    setDemoOnline(r, "mac", true);
    await act(async () => answer());
    await vi.waitFor(() => expect(demoSessions(r).size).toBe(before + 1));
    // The next message is still there, and still goes where it was told to.
    expect(input().value).toBe("给登录接口加限流");
    expect(host.querySelector(".tok.m")!.textContent).toContain("iMac");
    await vi.waitFor(() => expect(sendButton()?.disabled).toBe(false));
    await click(sendButton());
    await vi.waitFor(() => expect(sent).toHaveLength(2));
    expect(sent[1]).toEqual({ machine: "imac", prompt: "给登录接口加限流" });
    await vi.waitFor(() => expect(demoSessions(r).size).toBe(before + 2));
    expect(getCoreHost(r).viewNewSession("/Users/me/Code/foo").config?.machineId).toBe("imac");
  });
});


it("keeps project settings by path, and never stores or reads an approval mode there", async () => {
  const r = demo();
  const foo = "/Users/me/Code/foo";
  const shop = "/Users/me/Code/shop";
  const core = getCoreHost(r);
  core.dispatch(create(CoreEventSchema, { domain: { case: "navigation", value: { event: { case: "newSessionOpen", value: create(NewSessionOpenActionSchema, { projectKey: foo }) } } } }));
  core.dispatch(create(CoreEventSchema, { domain: { case: "navigation", value: { event: { case: "newSessionSelectModel", value: create(NewSessionSelectModelActionSchema, { model: "gpt-6-luna", effort: "max" }) } } } }));
  expect(core.viewNewSession(foo).config).toMatchObject({ model: "gpt-6-luna", effort: "max" });
  core.dispatch(create(CoreEventSchema, { domain: { case: "navigation", value: { event: { case: "newSessionOpen", value: create(NewSessionOpenActionSchema, { projectKey: shop }) } } } }));
  expect(core.viewNewSession(shop).config?.model).not.toBe("gpt-6-luna");
  core.dispatch(create(CoreEventSchema, { domain: { case: "navigation", value: { event: { case: "newSessionOpen", value: create(NewSessionOpenActionSchema, { projectKey: foo }) } } } }));
  expect(core.viewNewSession(foo).config).toMatchObject({ model: "gpt-6-luna", effort: "max" });
  // A mode stored by an earlier version is ignored.
  savedSet(r, foo)!.mode = ApprovalMode.FULL_ACCESS;
  pushStoredPrefs(r);
  expect(core.viewNewSession(foo).config).toMatchObject({ model: "gpt-6-luna" });
});

it("keeps the default model while saving a chosen reasoning effort", async () => {
  const r = demo();
  const project = "/Users/me/Code/foo";
  mount(<WideHome remote={r} go={() => undefined} project={project} />);
  await fromMenu("新会话设置");
  await click(button(/^默认[（模型]/, document));
  await vi.waitFor(() => expect(button("high", document)).toBeDefined());
  await click(button("high", document));
  expect(document.querySelector(".mi .ck svg")).toBeTruthy();
  await click(button(message("common.done", {}, "zh-CN"), document));
  await vi.waitFor(() => expect(getCoreHost(r).viewNewSession(project).config).toMatchObject({ model: "", effort: "high" }));
  await fromMenu("新会话设置");
  expect(document.querySelector(".mi .ck svg")).toBeTruthy();
  await vi.waitFor(() => expect(button("high", [...document.querySelectorAll<HTMLElement>(":is(.sheet, .composer-picker)")].at(-1)!)?.className).toBe("on"));
});

it("keeps the effort in sight under a long model list", async () => {
  const r = demo();
  const real = r.listModels.bind(r);
  r.listModels = async (...a: Parameters<DemoRemote["listModels"]>) => {
    const got = await real(...a);
    const extra = Array.from({ length: 8 }, (_, i) => ({ ...got.models[0], slug: `old-${i}`, displayName: `Old ${i}` }));
    return { ...got, models: [...got.models, ...extra] };
  };
  const project = "/Users/me/Code/foo";
  mount(<WideHome remote={r} go={() => undefined} project={project} />);
  await fromMenu("新会话设置");
  await vi.waitFor(() => expect(button(new RegExp("^" + message("models.all")), document)).toBeTruthy(), { timeout: 3000 });
  // The default row, three models and the link: the effort follows right after.
  expect(document.querySelectorAll(".list .mi")).toHaveLength(5);
  expect(button("high", document)).toBeTruthy();
  await click(button(new RegExp("^" + message("models.all")), document));
  expect(button("Old 7", document)).toBeTruthy();
  await click(button("Old 7", document));
  await click(button(message("common.done", {}, "zh-CN"), document));
  await fromMenu("新会话设置");
  // Collapsed again, the picked model is still listed and checked.
  const sheet = () => [...document.querySelectorAll<HTMLElement>(":is(.sheet, .composer-picker)")].at(-1)!;
  await vi.waitFor(() => expect(button(new RegExp("^" + message("models.all")), sheet())).toBeTruthy());
  expect(button("Old 7", sheet())?.querySelector(".ck")).toBeTruthy();
});

it("names a new project's default model as Codex does, even when /model hides it", async () => {
  const r = demo();
  // The machine's default is a model Codex leaves out of its list.
  (r as unknown as { saved: unknown }).saved = create(DaemonSettingsSchema, { approvalTimeoutSeconds: 600, defaultModel: "gpt-6.1-sol", defaultEffort: "low" });
  r.draftMachines.set("/Users/me/Code/new", "mac");
  mount(<ProjectPage remote={r} pkey="/Users/me/Code/new" go={() => undefined} onBack={() => undefined} />);
  await fromMenu("新会话设置");
  await vi.waitFor(() => expect(document.querySelector(".mi")?.textContent).toContain(message("models.default_named", {"model":"GPT-6.1-Sol"})), { timeout: 3000 });
  expect(host.querySelector(".project-summary")?.textContent).toBe("GPT-6-Astra · medium");
});

it("shows no approval mode in a new task's summary or settings", async () => {
  const r = demo();
  // Codex reports its effective mode, with no explicit new-project override.
  (r as unknown as { saved: unknown }).saved = create(DaemonSettingsSchema, { defaultMode: ApprovalMode.UNSPECIFIED });
  r.draftMachines.set("/Users/me/Code/new", "mac");
  mount(<ProjectPage remote={r} pkey="/Users/me/Code/new" go={() => undefined} onBack={() => undefined} />);
  await vi.waitFor(() => expect(host.querySelector(".project-summary")?.textContent).toMatch(/^GPT-6-Astra · medium$/));
  expect(host.querySelector(".project-summary")?.textContent).not.toMatch(/自动|询问|完全放行|默认：|审批/);
  await fromMenu("新会话设置");
  expect(document.querySelector(":is(.sheet, .composer-picker)")!.textContent).not.toMatch(/审批|完全放行|移除项目|设为常用/);
});

describe("a message the session ended before sending", () => {
  async function setup(ended: boolean) {
    const r = demo();
    let reqId = "";
    const orig = r.command.bind(r);
    r.command = async (sid, cmd, slot) => {
      if (cmd?.case === "send") reqId = slot!.requestId;
      return orig(sid, cmd, slot);
    };
    await mountAsync(<SessionPage remote={r} sessionId="s-idle" onBack={() => undefined} wide={false} />);
    await act(async () => { await getCoreHost(r).attachments.whenIdle(); });
    const input = host.querySelector<HTMLTextAreaElement>("textarea[aria-label=消息]")!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(input, "顺便补一个测试");
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await click(sendButton());
    await vi.waitFor(() => expect(reqId).toBeTruthy());
    await act(async () => {
      pushDemoEvent(r, "s-idle", { case: "inputState", value: { requestId: reqId, status: InputStatus.QUEUED, text: "顺便补一个测试" } });
      pushDemoEvent(r, "s-idle", { case: "inputState", value: { requestId: reqId, status: InputStatus.CANCELED, reason: "exited" } });
      pushDemoEvent(r, "s-idle", { case: "sessionState", value: { status: SessionStatus.EXITED } });
      patchDemoSession(r, "s-idle", { status: ended ? SessionStatus.EXITED : SessionStatus.IDLE });
    });
    return r;
  }

  it("says it was not sent, and can go back into the input after resuming", async () => {
    await setup(false);
    expect(host.querySelector(".me.fail small")!.textContent).toBe(message("session.ended_message_failed") + message("composer.restore"));
    expect(host.querySelector(".queued")).toBeNull();
    await click(button(message("composer.restore")));
    expect(host.querySelector<HTMLTextAreaElement>("textarea[aria-label=消息]")!.value).toBe("顺便补一个测试");
  });

  it("waits as the draft while the session is still ended", async () => {
    const r = await setup(true);
    expect(host.textContent).toContain(message("session.ended_send_failed"));
    expect(host.querySelector(".queued")).toBeNull();
    await click(button(message("composer.restore")));
    // No input while ended: the text waits as the draft for after resuming.
    expect(getCoreHost(r).viewAttachmentDraft(sessionDraftScope("s-idle")).draft?.text).toBe("顺便补一个测试");
  });
});

describe("a new-session draft", () => {
  const type = async (value: string) =>
    act(async () => {
      const input = host.querySelector<HTMLTextAreaElement>(`textarea[aria-label="${message("new_session.first_message", {}, "zh-CN")}"]`)!;
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(input, value);
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
  const capture = (r: DemoRemote) => {
    const sent: { cwd?: string; agent?: number; mode?: number }[] = [];
    r.machineCommand = async (m: string, cmd: CommandKind, slot?: RequestSlot): Promise<CommandResult> => {
      if (cmd?.case === "createSession") {
        sent.push({ cwd: cmd.value.cwd, agent: cmd.value.agent, mode: cmd.value.mode });
        throw new CommandError("failed_precondition", "stop here");
      }
      void slot;
      return DemoRemote.prototype.machineCommand.call(r, m, cmd);
    };
    return sent;
  };
  const bump = (r: DemoRemote, sid: string) =>
    act(() => {
      demoSessions(r).get(sid)!.updatedMs = BigInt(Date.now() + 60_000);
      (r as unknown as { changed(): void }).changed();
    });

  it("keeps the project it was begun in on the wide home", async () => {
    const r = demo();
    demoSessions(r).get("s-run")!.info!.createdAt = timestampFromMs(Date.now() + 86_400_000);
    const sent = capture(r);
    mount(<WideHome remote={r} go={() => undefined} />);
    await vi.waitFor(() => expect(host.querySelector(".wstart .sent")).not.toBeNull());
    const before = startProject();
    await type("加限流");
    // Another project gets a newer session meanwhile.
    act(() => { demoSessions(r).get("s-plan")!.info!.createdAt = timestampFromMs(Date.now() + 172_800_000); });
    bump(r, "s-plan");
    expect(startProject()).toBe(before);
    await vi.waitFor(() => expect(sendButton()?.disabled).toBe(false));
    await click(sendButton());
    await vi.waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0].cwd).toBe("/Users/me/Code/foo");
  });

  it("keeps the launch settings it was begun with", async () => {
    const r = demo();
    const sent = capture(r);
    mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={() => undefined} onBack={() => undefined} />);
    await type("加限流");
    // The project's Claude Code session becomes its latest meanwhile.
    bump(r, "s-claude");
    await fromMenu("新会话设置");
    expect(setting(message("new_session.cli_picker_label", {}, "zh-CN"))).not.toContain("Claude Code");
    await click(button(message("common.done", {}, "zh-CN"), document));
    await vi.waitFor(() => expect(sendButton()?.disabled).toBe(false));
    await click(sendButton());
    await vi.waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0].agent).toBe(Agent.CODEX);
  });

  it("leaves the mode to the machine's default, full access included, and says none", async () => {
    const r = demo();
    const sent = capture(r);
    // The machine reports Codex's default as full access.
    updateDemoMachine(r, "mac", (m) => { m.meta!.agents[0].defaultMode = ApprovalMode.FULL_ACCESS; });
    r.draftMachines.set("/Users/me/Code/new", "mac");
    mount(<ProjectPage remote={r} pkey="/Users/me/Code/new" go={() => undefined} onBack={() => undefined} />);
    await vi.waitFor(() => expect(host.querySelector(".project-summary")?.textContent).toMatch(/^GPT-6-Astra · medium$/), { timeout: 3000 });
    expect(host.querySelector(".project-summary")?.textContent).not.toContain(message("modes.full_access"));
    expect(host.querySelector(".project-summary em")).toBeNull();
    await type("加限流");
    await click(sendButton());
    await vi.waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]).toMatchObject({ mode: ApprovalMode.UNSPECIFIED });
  });
});

describe("approvals whose answer was not confirmed (v2)", () => {
  function setup(error: CommandError) {
    const r = demo();
    const calls: { allow: boolean; requestId: string }[] = [];
    const real = r.command.bind(r);
    r.command = async (sid: string, cmd: CommandKind, slot?: RequestSlot): Promise<CommandResult> => {
      if (cmd?.case === "resolveApproval") {
        calls.push({ allow: !!cmd.value.allow, requestId: slot?.requestId ?? "" });
        if (calls.length === 1) throw error;
      }
      return real(sid, cmd, slot);
    };
    mount(<Home remote={r} go={() => undefined} />);
    return calls;
  }
  const card = () => host.querySelector(".tc")!;

  it("locks both choices and retries only the one made, as the same request", async () => {
    const calls = setup(new CommandError("unknown_outcome", "连接超时", false, false, "unknown"));
    await click(button(message("approval.allow"), card()));
    await vi.waitFor(() => expect(card().textContent).toContain("没送到电脑"), { timeout: 3000 });
    expect(button(message("approval.deny"), card())).toBeUndefined();
    expect(button(message("approval.allow"), card())).toBeUndefined();
    await click(button(message("common.retry", {}, "zh-CN"), card()));
    await vi.waitFor(() => expect(calls.length).toBe(2));
    expect(calls[1]).toEqual(calls[0]);
    expect(calls[1].allow).toBe(true);
  });

  it("keeps a definite failure locked to retrying the same answer", async () => {
    setup(new CommandError("unavailable", "电脑不在线，指令没有发出"));
    await click(button(message("approval.allow"), card()));
    await vi.waitFor(() => expect(card().textContent).toContain("没送到电脑"), { timeout: 3000 });
    expect(button(message("approval.deny"), card())).toBeUndefined();
    expect(button(message("approval.allow"), card())).toBeUndefined();
    expect(button(message("common.retry", {}, "zh-CN"), card())).toBeTruthy();
  });
});

describe("switching a new session's CLI (v2)", () => {
  it("keeps the draft and starts with the other CLI's own settings", async () => {
    const r = demo();
    const sent: { agent?: number; mode?: number; prompt?: string }[] = [];
    r.machineCommand = async (m: string, cmd: CommandKind, slot?: RequestSlot): Promise<CommandResult> => {
      if (cmd?.case === "createSession") {
        sent.push({ agent: cmd.value.agent, mode: cmd.value.mode, prompt: cmd.value.prompt });
        throw new CommandError("failed_precondition", "stop here");
      }
      void slot;
      return DemoRemote.prototype.machineCommand.call(r, m, cmd);
    };
    mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={() => undefined} onBack={() => undefined} />);
    await act(async () => {
      const input = host.querySelector<HTMLTextAreaElement>(`textarea[aria-label="${message("new_session.first_message", {}, "zh-CN")}"]`)!;
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(input, "加限流");
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
    // The CLI is picked in the sentence; project settings have no CLI row.
    await pickCli("Claude Code");
    expect(cliPicked()).toBe("Claude Code");
    expect(host.querySelector<HTMLTextAreaElement>(`textarea[aria-label="${message("new_session.first_message", {}, "zh-CN")}"]`)!.value).toBe("加限流");
    // Nothing is stored for Claude Code here: the project's latest Claude Code session says which model it starts with, not Codex's set.
    await vi.waitFor(() => expect(host.querySelector(".project-summary")?.textContent).toMatch(/^Sonnet/), { timeout: 3000 });
    await fromMenu("新会话设置");
    expect(setting(message("new_session.cli_picker_label", {}, "zh-CN"))).toBe("");
    await click(button(message("common.done", {}, "zh-CN"), document));
    await click(sendButton());
    await vi.waitFor(() => expect(sent).toHaveLength(1));
    // The approval mode that session ran in is not carried over: the machine's default applies.
    expect(sent[0]).toMatchObject({ agent: Agent.CLAUDE, mode: ApprovalMode.UNSPECIFIED, prompt: "加限流" });
    // Starting on Claude Code persists that CLI as the project's next choice.
    await vi.waitFor(() => expect(getCoreHost(r).viewNewSession("/Users/me/Code/foo").config?.agent).toBe(Agent.CLAUDE));
  });

  it("remembers the CLI a session was started with and keeps each CLI's own set", async () => {
    const r = demo();
    const foo = "/Users/me/Code/foo";
    const sent: { agent?: number; model?: string }[] = [];
    r.machineCommand = async (m: string, cmd: CommandKind, slot?: RequestSlot): Promise<CommandResult> => {
      if (cmd?.case === "createSession") sent.push({ agent: cmd.value.agent, model: cmd.value.model });
      void slot;
      return DemoRemote.prototype.machineCommand.call(r, m, cmd);
    };
    const page = () => <ProjectPage remote={r} pkey={foo} go={() => undefined} onBack={() => undefined} />;
    mount(page());
    await vi.waitFor(() => expect(isPrefsReady(r)).toBe(true));
    await pickCli("Claude Code");
    await act(async () => {
      const input = host.querySelector<HTMLTextAreaElement>(`textarea[aria-label="${message("new_session.first_message", {}, "zh-CN")}"]`)!;
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(input, "梳理登录流程");
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await act(async () => { await vi.waitFor(() => expect(sendButton()?.disabled).toBe(false)); });
    await click(sendButton());
    await vi.waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0].agent).toBe(Agent.CLAUDE);
    // The next one starts with Claude Code picked; Codex's set is as it was.
    await vi.waitFor(() => expect(getCoreHost(r).viewNewSession(foo).config?.agent).toBe(Agent.CLAUDE), { timeout: 3000 });
    act(() => root!.unmount());
    host.remove();
    mount(page());
    expect(cliPicked()).toBe("Claude Code");
    // Back on Codex, its stored model is what starts.
    await pickCli("Codex");
    expect(cliPicked()).toBe("Codex");
    await vi.waitFor(() => expect(host.querySelector(".project-summary")?.textContent).toMatch(/^GPT-6-Astra/));
  });

  it("puts the sentence above the task and the summary under it on a wide page", async () => {
    const r = demo();
    mount(<WideHome remote={r} go={() => undefined} project="/Users/me/Code/foo" />);
    // The project is the page's own, so the sentence names it as words.
    expect(host.querySelector(".wstart .sent")?.textContent).toBe(message("new_session.location", {"project":"MacBook的foo用Codex"}));
    expect(host.querySelector(".wstart .sent .tok.p")).toBeNull();
    const ask = host.querySelector(".wstart textarea.ask")!;
    expect(ask.getAttribute("placeholder")).toBe(message("new_session.prompt", {}, "zh-CN"));
    // The task is written in a box of its own, under the sentence.
    expect(ask.closest(".wbox")?.previousElementSibling?.className).toBe("sent");
    const row = host.querySelector(".wstart .acc")!;
    expect(row.querySelector(".project-summary")?.textContent).toMatch(/^gpt-6-astra$/i);
    expect(row.querySelector(`button[aria-label="${message("new_session.start")}"]`)).not.toBeNull();
  });

  it("shows what was read before at once when coming back to a CLI", async () => {
    const r = demo();
    mount(<WideHome remote={r} go={() => undefined} project="/Users/me/Code/foo" />);
    const text = () => host.querySelector(".acc .project-summary")!.textContent;
    await vi.waitFor(() => expect(text()).toMatch(/GPT-6-Astra · medium$/));
    await pickCli("Claude Code");
    await vi.waitFor(() => expect(text()).not.toMatch(/GPT|读取/));
    const claude = text();
    // No 读取设置… and no raw model id on the way back, in either direction.
    pickCliNow("Codex");
    expect(text()).toMatch(/GPT-6-Astra · medium$/);
    pickCliNow("Claude Code");
    expect(text()).toBe(claude);
  });
});


describe("a new task's settings have no approval mode (v2)", () => {
  /** Leaves one computer on the account. */
  const alone = (r: DemoRemote) => {
    keepOnlyMachines(r, "mac");
  };

  it("puts Claude Code's context window on the model page", async () => {
    const r = demo();
    alone(r);
    mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={() => undefined} onBack={() => undefined} />);
    await pickCli("Claude Code");
    await fromMenu("新会话设置");
    await vi.waitFor(() => expect(document.querySelector(`:is(.sheet, .composer-picker) [role="radiogroup"][aria-label="${message("models.context_window")}"], :is(.sheet, .composer-picker) [aria-label="${message("models.context_window")}"]`)).not.toBeNull());
    await click(button(message("models.standard_window", {}, "zh-CN"), document));
    await vi.waitFor(() => expect(getCoreHost(r).viewNewSession("/Users/me/Code/foo").config).toMatchObject({ standardContext: true }), { timeout: 3000 });
  });

  it("sends the new task without a mode, whatever mode the project's last session ran in", async () => {
    const r = demo();
    const sent: { mode?: number }[] = [];
    r.machineCommand = async (m: string, cmd: CommandKind): Promise<CommandResult> => {
      if (cmd?.case === "createSession") {
        sent.push({ mode: cmd.value.mode });
        throw new CommandError("failed_precondition", "stop here");
      }
      return DemoRemote.prototype.machineCommand.call(r, m, cmd);
    };
    // The project's latest Codex session ran in full access, and an old stored set says so too.
    for (const s of demoSessions(r).values()) if (s.info?.cwd === "/Users/me/Code/foo") s.info.mode = ApprovalMode.FULL_ACCESS;
    savedSet(r, "/Users/me/Code/foo")!.mode = ApprovalMode.FULL_ACCESS;
    mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={() => undefined} onBack={() => undefined} />);
    expect(host.querySelector(".project-summary")?.textContent).not.toContain(message("modes.full_access"));
    await act(async () => {
      const input = host.querySelector<HTMLTextAreaElement>(`textarea[aria-label="${message("new_session.first_message", {}, "zh-CN")}"]`)!;
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(input, "加限流");
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await click(sendButton());
    await vi.waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0].mode).toBe(ApprovalMode.UNSPECIFIED);
  });

});

describe("project management (v2)", () => {
  const names = (sel: string) => [...host.querySelectorAll(sel)].map((e) => e.firstChild?.textContent ?? "");

  it("shows a failed save as not done, and retries the same operation", async () => {
    const r = createDemo(new URLSearchParams("prefs=fail"));
    r.start();
    await vi.waitFor(() => expect(isPrefsReady(r)).toBe(true));
    mount(<ManagePage remote={r} go={() => undefined} onBack={() => undefined} />);
    await click(host.querySelector<HTMLButtonElement>('[aria-label="管理 bar"]')!);
    await click(button(message("projects.pin", {}, "zh-CN")));
    await vi.waitFor(() => expect(host.textContent).toContain(`项目管理没能保存：${message("errors.server_returned", { value: "服务器没有响应" }, "zh-CN")}`), { timeout: 5000 });
    expect(names(".plist .pi b")[0]).toBe("foo");
    expect(host.querySelectorAll(".plist .fl").length).toBe(2);
    // Clear failure and click retry -> the pending pin operation succeeds and pins bar.
    (r as unknown as { opts: URLSearchParams }).opts.delete("prefs");
    r.syncDemoToCore();
    await click(button(message("common.retry", {}, "zh-CN")));
    await vi.waitFor(() => expect(host.textContent).not.toContain("项目管理没能保存"), { timeout: 5000 });
    expect(names(".plist .pi b").slice(0, 2)).toContain("bar");
  }, 15_000);

});

describe("pictures in a session (v2)", () => {
  it("says what the viewer can show for each state of the display copy", async () => {
    const r = demo();
    // Tests have no canvas to draw the demo's previews: give them bytes.
    for (const e of demoEvents(r, "s-img-claude"))
      if (e.kind.case === "toolCall" || e.kind.case === "userMessage")
        for (const ref of e.kind.value.images) if (ref.sync !== 3) ref.preview = Uint8Array.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
    r.syncDemoToCore();
    await mountAsync(<SessionPage remote={r} sessionId="s-img-claude" onBack={() => undefined} wide={false} />);
    const open = async (label: string) => {
      await click(host.querySelector<HTMLButtonElement>(`.pic[aria-label="${label}"]`)!);
    };
    const note = () => host.querySelector(".viewer .vnote")?.textContent;
    await open("图片没有同步");
    expect(note()).toBe(message("image.unsynced"));
    await click(button(message("image.back_message")));
    await open("图片 wide.png");
    expect(note()).toBe(message("image.original_on_computer"));
    await click(button(message("image.back_message")));
    await open("图片 old.png");
    await vi.waitFor(() => expect(note()).toBe(message("image.original_expired")), { timeout: 3000 });
    await click(button(message("image.back_message")));
    await open("图片 flaky.png");
    await vi.waitFor(() => expect(note()).toBe(message("image.download_retry")), { timeout: 3000 });
    await click(host.querySelector<HTMLButtonElement>(".viewer .vnote")!);
    await vi.waitFor(() => expect(note()).not.toBe(message("image.download_retry")), { timeout: 3000 });
  });
});

it("revokes every blob: URL made for a picture once nothing shows it", async () => {
  const made: string[] = [];
  const revoked: string[] = [];
  const create_ = vi.spyOn(URL, "createObjectURL").mockImplementation(() => {
    const u = "blob:test/" + made.length;
    made.push(u);
    return u;
  });
  const revoke = vi.spyOn(URL, "revokeObjectURL").mockImplementation((u) => void revoked.push(u));
  try {
    const { Pic } = await import("./Images");
    const ref = create(SessionImageViewSchema, { syncState: SessionImageSyncState.SYNCED, previewFormat: ImageFormat.PNG, preview: Uint8Array.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]), width: 10, height: 10 });
    mount(<Pic image={ref} />);
    expect(made.length).toBe(1);
    expect(host.querySelector("img")?.getAttribute("src")).toBe(made[0]);
    act(() => root!.unmount());
    root = undefined;
    expect(revoked).toEqual(made);
    // A preview that is not the format it claims is never given a URL.
    const liar = create(SessionImageViewSchema, { syncState: SessionImageSyncState.SYNCED, previewFormat: ImageFormat.PNG, preview: new TextEncoder().encode("<svg/>") });
    mount(<Pic image={liar} />);
    expect(made.length).toBe(1);
  } finally {
    create_.mockRestore();
    revoke.mockRestore();
  }
});

describe("sending images (v2)", () => {
  async function setup(fail: (name: string) => boolean, prepare?: DemoRemote["prepareImageOverride"]) {
    const r = demo();
    r.prepareImageOverride =
      prepare ??
      (async (f) => {
        const name = (f as File).name || "img.png";
        const bytes = new TextEncoder().encode(name);
        return { bytes, format: "png" as const, width: 1, height: 1, thumbBytes: bytes };
      });
    const origMachine = r.machineCommand.bind(r);
    const transferNames = new Map<string, string>();
    r.machineCommand = async (m: string, cmd: CommandKind, slot?: RequestSlot) => {
      if (cmd?.case === "writeBlobChunk" && cmd.value.data && cmd.value.transferId) {
        const zeroIdx = cmd.value.data.indexOf(0);
        const raw = zeroIdx >= 0 ? cmd.value.data.subarray(0, zeroIdx) : cmd.value.data;
        const name = new TextDecoder().decode(raw);
        transferNames.set(cmd.value.transferId, name);
        if (fail(name)) throw new CommandError("unavailable", "连接超时", true, false, "executed");
      }
      if (cmd?.case === "commitBlobWrite" && cmd.value.transferId) {
        const name = transferNames.get(cmd.value.transferId) ?? "";
        if (fail(name)) throw new CommandError("unavailable", "连接超时", true, false, "executed");
      }
      return origMachine(m, cmd, slot);
    };
    const sent: { text?: string; imageIds?: string[] }[] = [];
    const real = r.command.bind(r);
    r.command = async (sid: string, cmd: CommandKind, slot?: RequestSlot) => {
      if (cmd?.case === "send") sent.push({ text: cmd.value.text, imageIds: cmd.value.imageIds });
      return real(sid, cmd, slot);
    };
    await mountAsync(<SessionPage remote={r} sessionId="s-idle" onBack={() => undefined} wide={false} />);
    await act(async () => { await getCoreHost(r).attachments.whenIdle(); });
    const pick = async (...names: string[]) =>
      act(async () => {
        const input = host.querySelector<HTMLInputElement>("input[type=file]")!;
        Object.defineProperty(input, "files", { value: names.map((n) => new File(["x"], n, { type: "image/png" })), configurable: true });
        input.dispatchEvent(new Event("change", { bubbles: true }));
      });
    return { r, sent, pick };
  }

  it("opens draft image details from a keyboard-preserving attachment menu", async () => {
    const t = await setup(() => true);
    act(() => {
      updateDemoMachine(t.r, demoSessions(t.r).get("s-idle")!.machineId, (m) => {
        m.meta!.capabilities!.fileUpload = true;
      });
    });
    await t.pick("photo.png");
    await vi.waitFor(() => expect(host.textContent).toContain("连接恢复后重试"));
    const field = host.querySelector<HTMLTextAreaElement>(".draft")!;
    act(() => field.focus());
    await click(host.querySelector<HTMLButtonElement>(`[aria-label="${message("new_session.ios_attach")}"]`)!);
    expect(host.querySelector(".attach-menu")).not.toBeNull();
    expect(document.activeElement).toBe(field);
    const thumb = host.querySelector<HTMLButtonElement>(".draft-open")!;
    for (const type of ["pointerdown", "mousedown"]) {
      const event = new MouseEvent(type, { bubbles: true, cancelable: true });
      act(() => thumb.dispatchEvent(event));
      expect(event.defaultPrevented).toBe(true);
    }
    await click(thumb);
    expect(host.querySelector(".attach-menu")).toBeNull();
    const dialog = document.body.querySelector<HTMLElement>(`[role="dialog"][aria-label="${message("image.view")}"]`)!;
    expect(dialog.textContent).toContain(message("image.the_image_could_not_reach_the_computer_retry_when"));
    expect(button(message("common.retry", {}, "zh-CN"), dialog)).toBeTruthy();
    expect(button(message("common.remove", {}, "zh-CN"), dialog)).toBeTruthy();
    await click(dialog.querySelector<HTMLElement>(`[aria-label="${message("common.close")}"]`)!);
    expect(host.querySelectorAll(".draft-open")).toHaveLength(1);
  });

});

it("keeps the same proportions, height and four-picture fold before and after confirmation", async () => {
  const blobs = Array.from({ length: 6 }, () => new Blob([new Uint8Array([0x89, 0x50, 0x4e, 0x47])], { type: "image/png" }));
  const sizes = blobs.map(() => ({ width: 900, height: 600 }));
  mount(<LocalThumbs blobs={blobs} sizes={sizes} />);
  const before = [...host.querySelectorAll<HTMLElement>(".pic")].map(p => [p.style.width, p.style.height]);
  expect(before).toHaveLength(4);
  expect(host.querySelector(".more")!.textContent).toBe("+2");
  const refs = sizes.map(size => create(SessionImageViewSchema, { ...size, syncState: SessionImageSyncState.SYNCED, previewFormat: ImageFormat.PNG, preview: new Uint8Array([0x89, 0x50, 0x4e, 0x47, 13, 10, 26, 10]), aspectRatio: size.width / size.height, clampedAspectRatio: size.width / size.height }));
  const metaMap = new Map(
    sizes.map((size, i) => [
      viewerImageKey(0n, i),
      create(SessionViewerImageViewSchema, {
        seq: 0n,
        eventImageIndex: i,
        aspectRatio: size.width / size.height,
        clampedAspectRatio: size.width / size.height,
      }),
    ]),
  );
  await act(async () =>
    root!.render(
      <ViewerImagesMeta.Provider value={metaMap}>
        <ImageStrip refs={refs} />
      </ViewerImagesMeta.Provider>,
    ),
  );
  expect([...host.querySelectorAll<HTMLElement>(".pic")].map(p => [p.style.width, p.style.height])).toEqual(before);
  expect(host.querySelector(".more")!.textContent).toBe("+2");
});

describe("an image-only new-session draft (review B8)", () => {
  const pick = () =>
    act(async () => {
      const input = host.querySelector<HTMLInputElement>("input[type=file]")!;
      Object.defineProperty(input, "files", { value: [new File(["x"], "a.png", { type: "image/png" })], configurable: true });
      input.dispatchEvent(new Event("change", { bubbles: true }));
    });
  const stub = (r: DemoRemote) => {
    r.prepareImageOverride = async () => ({
      bytes: new Uint8Array([0x89, 0x50, 0x4e, 0x47]),
      format: "png" as const,
      width: 1,
      height: 1,
      thumbBytes: new Uint8Array([0x89, 0x50, 0x4e, 0x47]),
    });
  };
  const bump = (r: DemoRemote, sid: string) =>
    act(() => {
      demoSessions(r).get(sid)!.updatedMs = BigInt(Date.now() + 60_000);
      r.touch();
    });

  it("keeps its launch settings once an image is chosen", async () => {
    const r = demo();
    stub(r);
    mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={() => undefined} onBack={() => undefined} />);
    await pick();
    bump(r, "s-claude");
    await fromMenu("新会话设置");
    expect(setting(message("new_session.cli_picker_label", {}, "zh-CN"))).not.toContain("Claude Code");
    await click(button(message("common.done", {}, "zh-CN"), document));
  });

  it("keeps its project on the wide home once an image is chosen", async () => {
    const r = demo();
    stub(r);
    mount(<WideHome remote={r} go={() => undefined} />);
    await vi.waitFor(() => expect(host.querySelector(".wstart .sent")).not.toBeNull());
    await act(async () => { await getCoreHost(r).attachments.whenIdle(); });
    const before = startProject();
    await pick();
    bump(r, "s-plan");
    expect(startProject()).toBe(before);
    expect(host.querySelectorAll(".att-tray .pic").length).toBe(1);
  });
});

it("loads a picture opened offline once the connection is back (review B11)", async () => {
  const r = createDemo(new URLSearchParams("conn=reconnecting"));
  r.start();
  for (const e of demoEvents(r, "s-img-claude"))
    if (e.kind.case === "toolCall" || e.kind.case === "userMessage") for (const ref of e.kind.value.images) if (ref.sync !== 3) ref.preview = Uint8Array.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
  r.syncDemoToCore();
  await mountAsync(<SessionPage remote={r} sessionId="s-img-claude" onBack={() => undefined} wide={false} />);
  await click(host.querySelector<HTMLButtonElement>('.pic[aria-label="图片 old.png"]')!);
  const note = () => host.querySelector(".viewer .vnote")?.textContent;
  expect(note()).toBe(message("image.load_connected"));
  act(() => {
    patchSyncState(r, { conn: "online" });
  });
  await vi.waitFor(() => expect(note()).toBe(message("image.original_expired")), { timeout: 3000 });
});

it("starts a new session with images and no words (Go 61c4bb2)", async () => {
  const r = demo();
  r.prepareImageOverride = async () => ({
    bytes: new Uint8Array([0x89, 0x50, 0x4e, 0x47]),
    format: "png" as const,
    width: 1,
    height: 1,
    thumbBytes: new Uint8Array([0x89, 0x50, 0x4e, 0x47]),
  });
  const sent: { prompt?: string; imageIds?: string[] }[] = [];
  r.machineCommand = async (m: string, cmd: CommandKind, slot?: RequestSlot): Promise<CommandResult> => {
    if (cmd?.case === "createSession") {
      sent.push({ prompt: cmd.value.prompt, imageIds: cmd.value.imageIds });
      throw new CommandError("failed_precondition", "stop here");
    }
    void slot;
    return DemoRemote.prototype.machineCommand.call(r, m, cmd);
  };
  mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={() => undefined} onBack={() => undefined} />);
  await act(async () => { await getCoreHost(r).attachments.whenIdle(); });
  await act(async () => {
    const input = host.querySelector<HTMLInputElement>("input[type=file]")!;
    Object.defineProperty(input, "files", { value: [new File(["x"], "a.png", { type: "image/png" })], configurable: true });
    input.dispatchEvent(new Event("change", { bubbles: true }));
  });
  await vi.waitFor(() => expect(host.querySelector<HTMLButtonElement>(`button[aria-label="${message("new_session.start")}"]`)!.disabled).toBe(false));
  await click(host.querySelector<HTMLButtonElement>(`button[aria-label="${message("new_session.start")}"]`)!);
  await vi.waitFor(() => expect(sent).toHaveLength(1));
  expect(sent[0].prompt).toBe("");
  expect(sent[0].imageIds).toHaveLength(1);
});

it("shows and saves the machine's idle close setting, including a value outside the list", async () => {
  const r = demo();
  (r as unknown as { saved: unknown }).saved = create(DaemonSettingsSchema, { approvalTimeoutSeconds: 600, idleCloseMinutes: 90 });
  const { MachinePage } = await import("./Settings");
  mount(<MachinePage remote={r} id="mac" go={() => undefined} onBack={() => undefined} />);
  await vi.waitFor(() => expect(button(/^空闲自动结束会话/)?.textContent).toBe("空闲自动结束会话90 分钟"));
  await click(button(/^空闲自动结束会话/));
  const items = () => [...document.querySelectorAll<HTMLButtonElement>(".sheet .list .mi")];
  expect(items().map((b) => b.textContent)).toEqual([message("common.close", {}, "zh-CN"), "1 小时", "90 分钟", "2 小时", "6 小时 （默认）", "12 小时", "24 小时"]);
  expect(items().filter((b) => b.querySelector(".ck")).map((b) => b.textContent)).toEqual(["90 分钟"]);
  expect(document.querySelector(".sheet .hint")?.textContent).toContain("随时可以恢复，聊天记录都在");
  await click(button(message("common.close", {}, "zh-CN"), document));
  await vi.waitFor(() => expect(button(/^空闲自动结束会话/)?.textContent).toBe("空闲自动结束会话关闭"));
  expect((r as unknown as { saved: { idleCloseMinutes: number } }).saved.idleCloseMinutes).toBe(-1);
  await click(button(/^空闲自动结束会话/));
  // Off now: the custom value is gone from the list and 关闭 is checked.
  expect(items().map((b) => b.textContent)).toEqual([message("common.close", {}, "zh-CN"), "1 小时", "2 小时", "6 小时 （默认）", "12 小时", "24 小时"]);
  expect(items().filter((b) => b.querySelector(".ck")).map((b) => b.textContent)).toEqual([message("common.close", {}, "zh-CN")]);
  await click(button("12 小时", document));
  await vi.waitFor(() => expect(button(/^空闲自动结束会话/)?.textContent).toBe("空闲自动结束会话12 小时"));
});

it("lists installed CLIs in machine picker subtitles and explains fallback when CLI is missing", async () => {
  const r = demo();
  const { ProjectPage } = await import("./Project");
  mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={() => undefined} onBack={() => undefined} />);
  await pickCli("Antigravity");
  await click(host.querySelector<HTMLButtonElement>(".tok.m")!);
  await vi.waitFor(() => expect(document.querySelector(".sheet")).not.toBeNull());
  const items = [...document.querySelectorAll<HTMLButtonElement>(".sheet .list .mi")];
  const macBtn = items.find((b) => b.textContent?.includes("MacBook"));
  expect(macBtn?.querySelector(".md")?.textContent).toBe(
    `${message("common.online", {}, "zh-CN")}${message("common.note_separator", {}, "zh-CN")}${message("new_session.reading_cli", { agent: "Antigravity" }, "zh-CN")}`,
  );
  const vpsBtn = items.find((b) => b.textContent?.includes("VPS-dev"));
  expect(vpsBtn?.querySelector(".md")?.textContent).toBe(message("common.online", {}, "zh-CN"));
});

it("retries a start with a launch override whose reply was lost as the same request (review W1)", async () => {
  const r = demo();
  const sent: { id: string; model?: string }[] = [];
  r.machineCommand = async (m: string, cmd: CommandKind, slot?: RequestSlot): Promise<CommandResult> => {
    if (cmd?.case === "createSession") {
      sent.push({ id: slot!.requestId, model: cmd.value.model });
      throw new CommandError("unknown_outcome", "连接超时", false, false, "unknown");
    }
    return DemoRemote.prototype.machineCommand.call(r, m, cmd);
  };
  mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={() => undefined} onBack={() => undefined} />);
  // A launch override chosen by the user, mode left to the default.
  await fromMenu("新会话设置");
  await act(async () => { await r.listModels("mac", Agent.CODEX); });
  await click(button("GPT-6-Sol"));
  await click(button(message("common.done", {}, "zh-CN")));
  await act(async () => {
    const input = host.querySelector<HTMLTextAreaElement>(`textarea[aria-label="${message("new_session.first_message", {}, "zh-CN")}"]`)!;
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(input, "加限流");
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await click(sendButton());
  await vi.waitFor(() => expect(host.textContent).toContain("不确定是否已经启动"));
  await click(sendButton());
  await vi.waitFor(() => expect(sent).toHaveLength(2));
  expect(sent[1]).toEqual(sent[0]);
  expect(sent[0].model).toBeTruthy();
});

it("keeps the wide home default project across background uploads before a draft starts", async () => {
  const r = demo();
  mount(<WideHome remote={r} go={() => undefined} />);
  const before = startProject();
  act(() => {
    demoSessions(r).get("s-plan")!.updatedMs = BigInt(Date.now() + 60_000);
    (r as unknown as { changed(): void }).changed();
  });
  expect(startProject()).toBe(before);
});

describe("the client-v7 conversation", () => {
  it("docks a waiting item open, keeps it to one line after 收起, and opens the next one", async () => {
    const r = demo();
    const page = () => <SessionPage remote={r} sessionId="s-appr" onBack={() => undefined} wide={false} />;
    await mountAsync(page());
    const dock = () => host.querySelector(".dock.pending")!;
    // What waits for the user is open on arrival, under one head line.
    expect(dock().classList.contains("open")).toBe(true);
    expect(button(message("approval.allow"), dock())).toBeTruthy();
    expect(dock().querySelectorAll(".pending-label")).toHaveLength(1);
    expect(dock().querySelector(".pending-brief")!.textContent).toMatch(/^还有 1 项 · 剩 \d+ 分钟$/);
    expect(dock().querySelector(".pending-brief")!.textContent).not.toContain("rm -rf");
    await click(dock().querySelector<HTMLButtonElement>(".pending-sum")!);
    expect(dock().classList.contains("open")).toBe(false);
    expect(button(message("approval.allow"), dock())).toBeUndefined();
    // Closed, the line says what it is again.
    expect(dock().querySelector(".pending-brief")!.textContent).toContain("rm -rf");
    // It stays closed when the session is opened again.
    await act(async () => root!.render(<div />));
    await act(async () => root!.render(page()));
    expect(dock().classList.contains("open")).toBe(false);
    await click(dock().querySelector<HTMLButtonElement>(".pending-sum")!);
    expect(dock().classList.contains("open")).toBe(true);
    await click(dock().querySelector<HTMLButtonElement>(".pending-sum")!);
    expect(dock().classList.contains("open")).toBe(false);
    // Resolving the first item opens the next item automatically.
    await act(async () => {
      pushDemoEvent(r, "s-appr", { case: "approvalResolved", value: { approvalId: "a1", decision: ApprovalDecision.ALLOW } });
    });
    expect(dock().classList.contains("open")).toBe(true);
    expect(dock().textContent).toContain("/etc/hosts");
    // The last one too says only the time left.
    expect(dock().querySelector(".pending-brief")!.textContent).toMatch(/^剩 \d+ 分钟$/);
  });

  it("starts sessions only with a first message, in a sheet that stays as it is while typing", async () => {
    const r = demo();
    let closed = 0;
    mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={() => undefined} onBack={() => closed++} />);
    expect(host.textContent).not.toContain("只打开终端");
    // Close at the top left; the title names the project; the box at the bottom holds ＋, the CLI, the model and send.
    const head = host.querySelector(".nt-hd")!;
    expect(head.firstElementChild?.getAttribute("aria-label")).toBe(message("common.close", {}, "zh-CN"));
    expect(head.querySelector(".tok.p > span:not(.av)")?.textContent).toBe("foo");
    expect(cliPicked()).toBe("Codex");
    const ask = host.querySelector<HTMLTextAreaElement>(".pbox textarea[aria-label=新会话的第一句话]")!;
    expect(ask.placeholder).toBe(message("new_session.prompt", {}, "zh-CN"));
    const send = host.querySelector(".pbox .acc")!.lastElementChild!;
    expect(send.getAttribute("aria-label")).toBe(message("new_session.start", {}, "zh-CN"));
    expect(send.classList.contains("off")).toBe(true);
    await click(head.firstElementChild as HTMLButtonElement);
    expect(closed).toBe(1);
  });
});

describe("phone composer pickers", () => {
  it.each(["project", "machine"])("still dismisses the keyboard before the %s sheet, even from a model popover", async (target) => {
    const viewport = Object.assign(new EventTarget(), { height: 700, offsetTop: 0, scale: 1 });
    vi.stubGlobal("visualViewport", viewport);
    vi.stubGlobal("innerHeight", 700);
    const matchMedia = window.matchMedia.bind(window);
    const media = vi.spyOn(window, "matchMedia").mockImplementation((query) => {
      const result = matchMedia(query);
      if (query === "(min-width: 900px)") Object.defineProperty(result, "matches", { value: false });
      return result;
    });
    try {
      const r = demo();
      mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={() => undefined} onBack={() => undefined} />);
      const input = host.querySelector<HTMLTextAreaElement>(".ask")!;
      act(() => input.focus());
      viewport.height = 400;
      act(() => viewport.dispatchEvent(new Event("resize")));
      await fromMenu("新会话设置");
      expect(document.activeElement).toBe(input);
      expect(host.querySelector(".model-picker")).not.toBeNull();
      const chip = host.querySelector<HTMLButtonElement>(target === "project" ? ".nt-hd .tok.p" : ".nt-hd .tok.m")!;
      act(() => {
        chip.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, cancelable: true }));
        chip.dispatchEvent(new MouseEvent("mousedown", { bubbles: true, cancelable: true }));
      });
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      await click(chip);
      expect(document.activeElement).not.toBe(input);
      expect(host.querySelector(".model-picker")).toBeNull();
      await act(async () => { await vi.advanceTimersByTimeAsync(30); });
      expect(host.querySelector(".sheet")).toBeNull();
      viewport.height = 700;
      act(() => viewport.dispatchEvent(new Event("resize")));
      await act(async () => { await vi.advanceTimersByTimeAsync(0); });
      expect(host.querySelector(".sheet .sheet-head")?.textContent).toContain(target === "project" ? message("projects.choose", {}, "zh-CN") : message("common.machine", {}, "zh-CN"));
    } finally {
      vi.useRealTimers();
      media.mockRestore();
      vi.unstubAllGlobals();
    }
  });

  it.each(["done", "outside", "textarea", "typing", "escape", "same chip", "other chip"])("keeps focus and saves choices on %s", async (close) => {
    const r = demo();
    const path = "/Users/me/Code/foo";
    mount(<ProjectPage remote={r} pkey={path} go={() => undefined} onBack={() => undefined} />);
    await vi.waitFor(() => expect(host.querySelector(".project-summary")?.textContent).toContain("GPT-6-Astra"));
    // Refresh is deliberately unresolved: opening still shows the cached models.
    vi.spyOn(r, "listModels").mockReturnValue(new Promise(() => undefined));
    const input = host.querySelector<HTMLTextAreaElement>(".ask")!;
    input.focus();
    const chip = host.querySelector<HTMLButtonElement>(".project-summary")!;
    const down = new PointerEvent("pointerdown", { bubbles: true, cancelable: true });
    act(() => chip.dispatchEvent(down));
    expect(down.defaultPrevented).toBe(true);
    await click(chip);
    expect(host.querySelector(".overlay")).toBeNull();
    expect(host.querySelector(".composer-picker")?.getAttribute("aria-modal")).toBeNull();
    expect(host.querySelector(".composer-picker")?.textContent).toContain("GPT-6-Luna");
    expect(host.querySelector(".composer-picker")?.textContent).not.toContain("读取");
    const model = button("GPT-6-Luna")!;
    const modelDown = new PointerEvent("pointerdown", { bubbles: true, cancelable: true });
    act(() => model.dispatchEvent(modelDown));
    expect(modelDown.defaultPrevented).toBe(true);
    await click(model);
    await click(button("high"));
    if (close === "done") await click(button(message("common.done", {}, "zh-CN")));
    else if (close === "same chip") await click(chip);
    else if (close === "other chip") await click(host.querySelector<HTMLButtonElement>(".tok.cli")!);
    else if (close === "escape") act(() => window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" })));
    else if (close === "typing") act(() => input.dispatchEvent(new InputEvent("beforeinput", { bubbles: true })));
    else {
      const target = close === "textarea" ? input : host.querySelector<HTMLElement>(".nt-body")!;
      const mouse = new MouseEvent("mousedown", { bubbles: true, cancelable: true });
      act(() => {
        target.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, cancelable: true }));
        target.dispatchEvent(mouse);
      });
      if (close === "outside") expect(mouse.defaultPrevented).toBe(true);
      await click(target);
    }
    expect(host.querySelector(".model-picker")).toBeNull();
    expect(document.activeElement).toBe(input);
    await vi.waitFor(() => expect(getCoreHost(r).viewNewSession(path).config).toMatchObject({ model: "gpt-6-luna", effort: "high" }));
    if (close === "other chip") {
      expect(host.querySelector(".composer-picker [role=menu]")).not.toBeNull();
      await click(host.querySelector<HTMLButtonElement>(".tok.cli")!);
      expect(host.querySelector(".composer-picker")).toBeNull();
    }
  });

  it("does not focus the input when opened unfocused, and closes on a target change", async () => {
    const r = demo();
    const page = (path: string) => <ProjectPage remote={r} pkey={path} go={() => undefined} onBack={() => undefined} />;
    mount(page("/Users/me/Code/foo"));
    await fromMenu("新会话设置");
    expect(document.activeElement).not.toBe(host.querySelector(".ask"));
    expect(host.querySelector(".composer-picker")).not.toBeNull();
    act(() => root!.render(page("/Users/me/Code/shop")));
    expect(host.querySelector(".composer-picker")).toBeNull();
  });

  it("applies effort immediately and uses each newly selected model's default effort without saving on close", async () => {
    const r = demo();
    mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={() => undefined} onBack={() => undefined} />);
    await vi.waitFor(() => expect(host.querySelector(".project-summary")?.textContent).toContain("GPT-6-Astra · medium"));
    const save = vi.spyOn(getCoreHost(r), "projectToggleHide");
    await fromMenu("新会话设置");
    await click(button("ultra"));
    expect(host.querySelector(".project-summary")?.textContent).toBe("GPT-6-Astra · ultra");
    expect(host.querySelector(".project-summary")?.getAttribute("aria-expanded")).toBe("true");
    await click(button("GPT-6-Sol"));
    expect(host.querySelector(".project-summary")?.textContent).toBe("GPT-6-Sol · high");
    await click(button("GPT-6-Nova"));
    expect(host.querySelector(".project-summary")?.textContent).toBe("GPT-6-Nova · low");
    expect(save).toHaveBeenCalledTimes(0);
    await click(button(message("common.done", {}, "zh-CN")));
    expect(save).toHaveBeenCalledTimes(0);
  });

  it("uses a separate all-models page, returns without closing and includes the chosen model", async () => {
    const r = demo();
    const original = r.listModels.bind(r);
    vi.spyOn(r, "listModels").mockImplementation(async (...args) => {
      const catalog = await original(...args);
      return { ...catalog, models: [...catalog.models, ...[1, 2, 3].map(i => ({ ...catalog.models[0], slug: `extra-${i}`, displayName: `Extra ${i}` }))] };
    });
    mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={() => undefined} onBack={() => undefined} />);
    await fromMenu("新会话设置");
    await vi.waitFor(() => expect(button(message("models.all", {}, "zh-CN"))).toBeDefined());
    const panel = () => host.querySelector(".new-task-model-panel")!;
    expect(panel().querySelector(".model-controls")).not.toBeNull();
    await click(button(message("models.all", {}, "zh-CN")));
    expect(panel().getAttribute("data-page")).toBe("all");
    expect(panel().querySelector(".model-controls")).toBeNull();
    await click(host.querySelector<HTMLButtonElement>(`[aria-label="${message("models.back", {}, "zh-CN")}"]`)!);
    expect(panel().getAttribute("data-page")).toBe("main");
    await click(button(message("models.all", {}, "zh-CN")));
    await click(button("Extra 3"));
    expect(panel().getAttribute("data-page")).toBe("main");
    expect(button("Extra 3")?.getAttribute("aria-pressed")).toBe("true");
    expect(host.querySelector(".project-summary")?.textContent).toBe("Extra 3 · medium");
  });

  it.each([{ efforts: [] }, { efforts: ["medium"] }])("omits an effort without a choice ($efforts)", async ({ efforts }) => {
    const r = demo();
    const original = r.listModels.bind(r);
    vi.spyOn(r, "listModels").mockImplementation(async (...args) => {
      const catalog = await original(...args);
      return { ...catalog, models: catalog.models.map(m => ({ ...m, efforts, defaultEffort: efforts[0] ?? "" })) };
    });
    mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={() => undefined} onBack={() => undefined} />);
    await vi.waitFor(() => expect(host.querySelector(".project-summary")?.textContent).toBe("GPT-6-Astra"));
    expect(host.querySelector(".project-summary")?.getAttribute("aria-label")).toBe(message("models.summary_label", { model: "GPT-6-Astra" }, "zh-CN"));
    await fromMenu("新会话设置");
    expect(host.querySelector(`[aria-label="${message("models.effort", {}, "zh-CN")}"]`)).toBeNull();
    expect(host.querySelector(".new-task-model-panel")?.textContent.includes(message("models.fixed_effort", { effort: "medium" }, "zh-CN"))).toBe(efforts.length === 1);
  });

  it("keeps the wide new task on its existing sheet", async () => {
    const r = demo();
    mount(<WideHome remote={r} go={() => undefined} project="/Users/me/Code/foo" />);
    await fromMenu("新会话设置");
    expect(host.querySelector(".sheet")).not.toBeNull();
    expect(host.querySelector(".composer-picker")).toBeNull();
  });
});

it("writes a development build's commit once in the settings", async () => {
  const { versionText } = await import("./Settings");
  expect(versionText("0.8.2-dev.6098093", "60980937bd64665f")).toBe("0.8.2-dev.6098093");
  expect(versionText("0.8.2", "60980937bd64665f")).toBe("0.8.2 · 6098093");
  expect(versionText("0.8.2")).toBe("0.8.2");
});

describe("the session view", () => {
  const picked = () => host.querySelector('[role="tab"][aria-selected="true"]')?.textContent;
  const open = (r: DemoRemote, sid: string) => mountAsync(<SessionPage remote={r} sessionId={sid} onBack={() => undefined} wide={false} />);
  const close = () => {
    act(() => root?.unmount());
    host.remove();
  };

  it("opens every session in the view last picked on this device", async () => {
    const r = demo();
    await open(r, "s-idle");
    expect(picked()).toBe(message("session.chat"));
    await click(button(message("session.terminal")));
    expect(picked()).toBe(message("session.terminal"));
    close();
    await open(r, "s-ctx");
    expect(picked()).toBe(message("session.terminal"));
    await click(button(message("session.chat")));
    close();
    await open(r, "s-idle");
    expect(picked()).toBe(message("session.chat"));
  });

  it("does not take a new session's first terminal for a pick", async () => {
    const r = demo();
    r.termFirst.add("s-idle");
    await open(r, "s-idle");
    expect(picked()).toBe(message("session.terminal"));
    close();
    await open(r, "s-ctx");
    expect(picked()).toBe(message("session.chat"));
  });

  it("shows the chat of an ended session and keeps the pick", async () => {
    const r = demo();
    localStorage.setItem("ra-view", "term");
    const ended = [...demoSessions(r).values()].find((s) => s.info?.status === SessionStatus.EXITED)!;
    await open(r, ended.id);
    expect(picked()).toBe(message("session.chat"));
    expect(localStorage.getItem("ra-view")).toBe("term");
  });

  it("opens the chat without synthetic startup placeholder copy", async () => {
    const r = demo();
    await open(r, "s-idle");
    expect(host.textContent).not.toContain("会话从这里开始");
    expect(host.querySelector(".chat")).toBeTruthy();
  });
});


it("refreshes the model picker and lists GPT-6.1-Sol alongside the default with its efforts", async () => {
  const r = demo();
  // Prime the old page-lifetime catalog, then let the daemon report a new one.
  await r.listModels("mac", Agent.CODEX);
  const original = r.machineCommand.bind(r);
  let reads = 0;
  r.machineCommand = async (machine, cmd) => {
    if (cmd?.case === "listModels") {
      reads++;
      return create(CommandResultSchema, { kind: { case: "listModels", value: {
        defaultModel: "gpt-6.1-sol",
        models: [{ slug: "gpt-6.1-sol", displayName: "GPT-6.1-Sol", defaultEffort: "low", efforts: ["low", "medium", "high", "xhigh", "max", "ultra"] }],
      } } });
    }
    return original(machine, cmd);
  };
  (r as unknown as { saved: unknown }).saved = create(DaemonSettingsSchema, { defaultModel: "gpt-6.1-sol", defaultEffort: "low" });
  mount(<WideHome remote={r} go={() => undefined} project="/Users/me/Code/foo" />);
  await fromMenu("新会话设置");
  await vi.waitFor(() => expect(button("GPT-6.1-Sol", document)).toBeDefined());
  expect(button(/^默认[（模型]/, document)).toBeDefined();
  await click(button(/^默认[（模型]/, document));
  await vi.waitFor(() => expect(button("ultra", document)).toBeDefined());
  for (const e of ["low", "medium", "high", "xhigh", "max", "ultra"]) expect(button(e, document)).toBeDefined();
  // The summary capsule is named like the model now: pick it in the sheet.
  await click(button("GPT-6.1-Sol", document.querySelector(":is(.sheet, .composer-picker)")!));
  await click(button("high", document));
  await click(button(message("common.done", {}, "zh-CN"), document));
  await vi.waitFor(() => expect(getCoreHost(r).viewNewSession("/Users/me/Code/foo").config).toMatchObject({ model: "gpt-6.1-sol", effort: "high" }), { timeout: 4000 });
  await fromMenu("新会话设置");
  expect(button("GPT-6.1-Sol", document)).toBeDefined();
});

it("abandons an unexpired unknown fork and starts with a new ID", async () => {
  const r = demo();
  const rows = () => [...host.querySelectorAll<HTMLButtonElement>(".menu .mi")].filter((b) => /分叉/.test(b.textContent ?? ""));
  const row = () => rows()[0]!;
  const abandon = () => rows().find((b) => /^放弃上次的分叉/.test(b.textContent ?? ""))!;
  const go = (route: string) => { location.hash = "#/" + route; };
  await mountAsync(<SessionPage remote={r} sessionId="s-idle" onBack={() => undefined} wide={false} go={go} />);
  await click(host.querySelector<HTMLButtonElement>(".navbar .more")!);
  const command = vi.spyOn(r, "command");
  command.mockRejectedValueOnce(new CommandError("unknown_outcome", "不确定电脑有没有执行", false, false, "unknown"));
  await click(row());
  // Frozen but not expired: the same request can still be retried, or given up.
  await vi.waitFor(() => expect(abandon()).toBeTruthy());
  expect(row().textContent).toContain(message("session.fork_unknown"));
  const slot = command.mock.calls[0][2];
  expect(slot).toBeTruthy();
  await click(host.querySelector<HTMLElement>(".overlay .dim")!);
  await click(host.querySelector<HTMLButtonElement>(".navbar .more")!);
  expect(rows()).toHaveLength(2);
  await click(abandon());
  expect(command).toHaveBeenCalledTimes(1);
  expect(rows()).toHaveLength(1);
  expect(row().textContent).toBe(message("session.fork"));
  location.hash = "";
  await click(row());
  expect(command.mock.calls[1][2]?.requestId).not.toBe(slot?.requestId);
  await vi.waitFor(() => expect(location.hash).toMatch(/^#\/s\/s-fork-/), { timeout: 3000 });
});

it("keeps the route opened after a fork was sent when its reply arrives after unmount", async () => {
  const r = demo();
  const original = "#/s/s-idle";
  location.hash = original;
  let reply!: (result: CommandResult) => void;
  vi.spyOn(r, "command").mockImplementationOnce(() => new Promise((resolve) => { reply = resolve; }));
  const go = (route: string) => { location.hash = "#/" + route; };
  await mountAsync(<SessionPage remote={r} sessionId="s-idle" onBack={() => undefined} wide={false} go={go} />);
  await fromMenu("分叉会话");
  await click(host.querySelector<HTMLElement>(".overlay .dim")!);
  act(() => root?.unmount());
  root = undefined;
  location.hash = "#/devices";
  try {
    await act(async () => {
      reply(create(CommandResultSchema, { kind: { case: "forkSession", value: { session: { id: "fork-late" } } } }));
    });
    expect(location.hash).toBe("#/devices");
  } finally {
    location.hash = "";
  }
});

it("forks a session from ⋯: says why it cannot yet, reports a failure in the menu, and opens the fork", async () => {
  const r = demo();
  const row = () => [...host.querySelectorAll<HTMLButtonElement>(".menu .mi")].find((b) => /分叉/.test(b.textContent ?? ""))!;
  const go = (route: string) => { location.hash = "#/" + route; };

  // A running session shows the item grayed out, with when it will work.
  await mountAsync(<SessionPage remote={r} sessionId="s-run" onBack={() => undefined} wide={false} go={go} />);
  await click(host.querySelector<HTMLButtonElement>(".navbar .more")!);
  expect(row().disabled).toBe(true);
  expect(row().textContent).toBe("分叉会话这一轮结束后可用");
  act(() => root?.unmount());
  host.remove();

  await mountAsync(<SessionPage remote={r} sessionId="s-idle" onBack={() => undefined} wide={false} go={go} />);
  await click(host.querySelector<HTMLButtonElement>(".navbar .more")!);
  expect(row().disabled).toBe(false);

  // A failure stays in the menu, under the item, which can be tried again.
  const forkCommand = r.command.bind(r);
  const command = vi.spyOn(r, "command");
  command.mockRejectedValueOnce(new CommandError("unavailable", "MacBook 没有回应"));
  await click(row());
  await vi.waitFor(() => expect(row().textContent).toBe("分叉会话没能分叉：MacBook 没有回应"));
  expect(row().disabled).toBe(false);

  // While it forks the row says so and the others wait; then the fork opens.
  location.hash = "";
  let reply!: Promise<CommandResult>;
  const forkGate = barrier();
  command.mockImplementationOnce((...args) => (reply = forkGate.wait.then(() => forkCommand(...args))));
  await click(row());
  expect(command).toHaveBeenLastCalledWith("s-idle", expect.objectContaining({ case: "forkSession", value: expect.objectContaining({ sessionId: "s-idle" }) }), expect.anything());
  expect(row().textContent).toBe(message("session.forking"));
  expect(button(message("session.rename"))!.disabled).toBe(true);
  await act(async () => { forkGate.release(); await reply; });
  expect(location.hash).toMatch(/^#\/s\/s-fork-/);
  expect(host.querySelector(".menu")).toBeNull();

  // The fork carries the conversation and says where it came from.
  const id = decodeURIComponent(location.hash.slice(4));
  await vi.waitFor(() => expect(demoSessions(r).get(id)).toBeTruthy(), { timeout: 3000 });
  const fork = demoSessions(r).get(id)!;
  expect(fork.info!.forkedFrom).toBe("s-idle");
  act(() => root?.unmount());
  host.remove();
  await mountAsync(<SessionPage remote={r} sessionId={fork.id} onBack={() => undefined} wide={false} />);
  await vi.waitFor(() => expect(host.querySelector(".sep.fork")).toBeTruthy());
  expect(host.querySelector(".ccol")?.textContent).toContain("已补充 12 个接口的说明");
  const link = host.querySelector<HTMLAnchorElement>(".sep.fork a")!;
  expect(link.textContent).toContain("分叉自补充接口文档");
  expect(link.getAttribute("href")).toBe("#/s/s-idle");
});

describe("the home timeline and its scope (client-v27)", () => {
  it("is the sidebar on a wide window, where picking a project sends the main area home", async () => {
    const r = demo();
    const went: string[] = [];
    mount(<Sidebar remote={r} go={(x) => went.push(x)} selected="s-run" project="/Users/me/Code/bar" />);
    expect(host.querySelector(".sess.sel .row1 b")?.textContent).toBe("修复登录超时");
    // Waiting sessions are rows here, not cards.
    expect(host.querySelector(".tc, .pr")).toBeNull();
    await click(host.querySelector<HTMLButtonElement>(".side-top .scp")!);
    expect(host.querySelector(".sheet.anchored")).toBeTruthy();
    await click([...host.querySelectorAll<HTMLButtonElement>(".sheet.anchored .pi")].find((b) => b.querySelector("b")?.textContent === "billing"));
    expect(host.querySelector(".sheet.anchored")).toBeNull();
    expect(went).toEqual([""]);
    expect(host.querySelector(".side-top .scp b")?.textContent).toBe("billing");
    // Core strictly filters the sidebar timeline to the picked project.
    expect([...host.querySelectorAll(".sess .row1 b")].every((el) => el.textContent !== "修复登录超时")).toBe(true);
  });

});

async function reviewType(el: HTMLInputElement | HTMLTextAreaElement, text: string) {
  await act(async () => {
    const proto = el.tagName === "TEXTAREA" ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    Object.getOwnPropertyDescriptor(proto, "value")!.set!.call(el, text);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

it("holds saved launch settings while a draft is written", async () => {
  const r = demo();
  const path = "/Users/me/Code/foo";
  await vi.waitFor(() => expect(isPrefsReady(r)).toBe(true));
  const core = getCoreHost(r);
  core.dispatch(create(CoreEventSchema, { domain: { case: "navigation", value: { event: { case: "newSessionOpen", value: create(NewSessionOpenActionSchema, { projectKey: path }) } } } }));
  core.dispatch(create(CoreEventSchema, { domain: { case: "navigation", value: { event: { case: "newSessionSelectMachine", value: create(NewSessionSelectMachineActionSchema, { machineId: "mac" }) } } } }));
  const before = core.viewNewSession(path).config;
  core.dispatch(create(CoreEventSchema, { domain: { case: "media", value: { event: { case: "draftSetText", value: create(DraftSetTextActionSchema, { scope: create(DraftScopeSchema, { kind: DraftScopeKind.NEW_SESSION, id: path }), text: "drafting" }) } } } }));
  const stored = (r as unknown as { stored: { revision: bigint; prefs: import("../gen/remoteagent/v1/remote_pb").ProjectPrefs } }).stored;
  stored.revision += 1n;
  const saved = stored.prefs.settings.find(s => s.path === path)!;
  saved.machineId = "imac";
  saved.agent = Agent.CLAUDE;
  saved.agents[0].model = "changed";
  pushStoredPrefs(r);
  expect(core.viewNewSession(path).config).toEqual(before);
});

it("keeps the remembered CLI after a temporary fallback succeeds", async () => {
  const r = demo();
  const path = "/Users/me/Code/foo";
  await vi.waitFor(() => expect(isPrefsReady(r)).toBe(true));
  const stored = (r as unknown as { stored: { revision: bigint; prefs: import("../gen/remoteagent/v1/remote_pb").ProjectPrefs } }).stored;
  const saved = stored.prefs.settings.find(s => s.path === path)!;
  saved.agent = Agent.CLAUDE;
  stored.revision += 1n;
  pushStoredPrefs(r);
  const demoMachine = (r as unknown as { demoMachines: Map<string, { meta?: { agents: { agent: Agent }[] } }> }).demoMachines.get(saved.machineId)!;
  demoMachine.meta!.agents = demoMachine.meta!.agents.filter(a => a.agent === Agent.CODEX);
  demoMachines(r).get(saved.machineId)!.meta!.agents = demoMachine.meta!.agents as never;
  syncDemo(r);
  const core = getCoreHost(r);
  expect(core.viewNewSession(path).notices.some(n => n.kind === NoticeKind.MISSING_AGENT)).toBe(true);
  mount(<NewBox remote={r} projectKey={path} go={() => undefined} />);
  await reviewType(host.querySelector<HTMLTextAreaElement>(`textarea[aria-label="${message("new_session.first_message", {}, "zh-CN")}"]`)!, "task");
  await act(async () => { sendButton()!.click(); });
  await act(async () => { await vi.waitFor(() => expect(isPrefsSyncing(r)).toBe(false)); });
  expect(core.viewNewSession(path).config?.agent).toBe(Agent.CODEX);
});

it("keeps an approval reason across dock and detail mounts", async () => {
  const r = demo();
  await mountAsync(<SessionPage remote={r} sessionId="s-appr" onBack={() => undefined} wide={false} />);
  await click(button(message("approval.deny")));
  await reviewType(host.querySelector("textarea.inp")!, "reason");
  await click(button(message("common.cancel", {}, "zh-CN")));
  await click(button(message("approval.deny")));
  expect(host.querySelector<HTMLTextAreaElement>("textarea.inp")!.value).toBe("reason");
});

it("shows failure and retry when resuming a paused message", async () => {
  const r = demo();
  r.command = async () => { throw new CommandError("unavailable", "电脑不在线"); };
  await mountAsync(<SessionPage remote={r} sessionId="s-multi" onBack={() => undefined} wide={false} />);
  await click(button(/还有 2 条/));
  const findPaused = () => [...host.querySelectorAll<HTMLElement>(".ptray-row")].find((b) => b.textContent?.includes("中断前排着的这条消息需要手动发送。"))!;
  await click(button(message("composer.send"), findPaused()));
  await vi.waitFor(() => expect(findPaused().textContent).toContain(message("queue.resume_failed")));
  expect(button(message("composer.send"), findPaused())).toBeTruthy();
});

it("offers more ended matches while filtering titles", async () => {
  const r = demo();
  const ended = [...demoSessions(r).values()].find(s => s.info?.status === SessionStatus.EXITED)!;
  const rawSessions = (r as unknown as { demoSessions: Map<string, import("../test/remote-fixture").TestSessionView> }).demoSessions;
  rawSessions.clear();
  const next = new Map<string, import("../test/remote-fixture").TestSessionView>();
  for (let i = 0; i < 40; i++) {
    const row = { ...ended, id: "match" + i, info: { ...ended.info!, id: "match" + i, title: "match " + i } };
    rawSessions.set("match" + i, row);
    next.set("match" + i, row);
  }
  patchSyncState(r, { sessions: next });
  syncDemo(r);
  mount(<Home remote={r} go={() => undefined} />);
  await reviewType(host.querySelector<HTMLInputElement>(`input[aria-label="${message("home.filter_title")}"]`)!, "match");
  expect(host.querySelectorAll(".old").length).toBe(30);
  await click(host.querySelector<HTMLButtonElement>("button.tail")!);
  expect(host.querySelectorAll(".old").length).toBe(40);
});

it.each([['removed', 'high'], ['gpt-6-astra', 'removed']])("falls back from unavailable model or effort (%s, %s) without changing saved settings", async (model, effort) => {
  const r = demo();
  const path = "/Users/me/Code/foo";
  await vi.waitFor(() => expect(isPrefsReady(r)).toBe(true));
  const stored = (r as unknown as { stored: { revision: bigint; prefs: import("../gen/remoteagent/v1/remote_pb").ProjectPrefs } }).stored;
  stored.revision += 1n;
  const saved = stored.prefs.settings.find(s => s.path === path)!.agents.find(a => a.agent === Agent.CODEX)!;
  saved.model = model;
  saved.effort = effort;
  pushStoredPrefs(r);
  const core = getCoreHost(r);
  mount(<NewBox remote={r} projectKey={path} go={() => undefined} />);
  await act(async () => { await r.listModels("mac", Agent.CODEX); });
  const vm = core.viewNewSession(path);
  expect(vm.config).toMatchObject({ model, effort });
  const calls: CommandKind[] = [];
  r.machineCommand = async (_m, cmd) => { calls.push(cmd); throw new CommandError("failed_precondition", "failed"); };
  await reviewType(host.querySelector<HTMLTextAreaElement>(`textarea[aria-label="${message("new_session.first_message", {}, "zh-CN")}"]`)!, "task");
  await act(async () => { sendButton()!.click(); });
  await vi.waitFor(() => expect(calls).toHaveLength(1));
  expect(calls[0]).toMatchObject({ case: "createSession", value: { model, effort } });
  expect(savedSet(r, path)).toMatchObject({ model, effort });
});

it("offers a retained refusal reason for copying after another client resolves the approval", async () => {
  const r = demo();
  await mountAsync(<SessionPage remote={r} sessionId="s-appr" onBack={() => undefined} wide={false} />);
  await click(button(message("approval.deny")));
  await reviewType(host.querySelector<HTMLTextAreaElement>("textarea.inp")!, "retained reason");
  const writeText = vi.fn(async () => undefined);
  vi.spyOn(navigator.clipboard, "writeText").mockImplementation(writeText);
  await act(async () => {
    pushDemoEvent(r, "s-appr", { case: "approvalResolved", value: { approvalId: "a1", decision: ApprovalDecision.ALLOW } });
  });
  expect(host.textContent).toContain("retained reason");
  await click(button(message("common.copy", {}, "zh-CN")));
  expect(writeText).toHaveBeenCalledWith("retained reason");
});

it("keeps task-owned approvals in attention and counts while omitting idle task sessions", () => {
 const r=demo();
 const s=demoSessions(r).get("s-plan")!;s.info!.taskOwned=true;
 const ds=(r as unknown as { demoSessions: Map<string, { info?: { taskOwned?: boolean; planOpen?: boolean; pendingApprovals?: number; pendingQuestions?: number; status?: SessionStatus }; checkpoint?: unknown }> }).demoSessions.get("s-plan")!;
 ds.info!.taskOwned=true;
 syncDemo(r);
 expect(todoList(r).map(s=>s.id)).toContain(s.id);
 const core = getCoreHost(r);
 const sub = () => {
   const list = core.viewProject("", true).manage!.listing!;
   return renderText([...list.pinned, ...list.others].find(p => p.key === s.info!.cwd)?.subtitle);
 };
 expect(sub()).toContain(message("projects.pending_count", {"count":1}, "zh-CN"));
 ds.info!.planOpen=false;ds.info!.pendingApprovals=0;ds.info!.pendingQuestions=0;ds.info!.status=SessionStatus.IDLE;ds.checkpoint=undefined;(r as unknown as { evs: Map<string, unknown> }).evs.delete(s.id);
 syncDemo(r);
 expect(sub()).not.toContain(message("projects.pending_count", {"count":1}, "zh-CN"));
 expect(todoList(r).map(s=>s.id)).not.toContain(s.id);
});

it("creates a session with files-only and retains file IDs for an unknown retry", async () => {
  const r = demo(); const machine = demoMachines(r).get("mac") ?? [...demoMachines(r).values()].find((m) => m.meta?.capabilities?.imageUpload)!;
  updateDemoMachine(r, machine.id, (m) => { m.meta!.capabilities!.fileUpload = true; });
  r.prepareImageOverride = async () => ({
    bytes: new Uint8Array([0x89, 0x50, 0x4e, 0x47]),
    format: "png" as const,
    width: 1,
    height: 1,
    thumbBytes: new Uint8Array([0x89, 0x50, 0x4e, 0x47]),
  });
  const calls: { cmd: CommandKind; slot?: RequestSlot }[] = [];
  const real = r.machineCommand.bind(r);
  r.machineCommand = async (m: string, cmd: CommandKind, slot?: RequestSlot) => {
    if (cmd?.case !== "createSession") return real(m, cmd);
    calls.push({ cmd, slot });
    if (calls.length === 1) throw new CommandError("unknown_outcome", "连接中断", false, false, "unknown");
    return create(CommandResultSchema, { kind: { case: "createSession", value: { session: { id: "new-files" } } } });
  };
  // The default demo project selects the image-capable machine.
  const go = vi.fn();
  mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={go} onBack={() => undefined} />);
  await act(async () => { await getCoreHost(r).attachments.whenIdle(); });
  const picker = host.querySelector<HTMLInputElement>('input[type=file]:not([accept])')!;
  await act(async () => { Object.defineProperty(picker, "files", { value: [new File(["x"], "a.csv")], configurable: true }); picker.dispatchEvent(new Event("change", { bubbles: true })); });
  await vi.waitFor(() => expect(sendButton()?.disabled).toBe(false));
  await click(sendButton());
  await vi.waitFor(() => expect(calls).toHaveLength(1));
  expect(calls[0].cmd).toMatchObject({ case: "createSession", value: { prompt: "" } });
  expect(calls[0].cmd?.case === "createSession" && calls[0].cmd.value.fileIds).toHaveLength(1);
  await vi.waitFor(() => expect(host.textContent).toContain("不确定是否已经启动"));
  await click(sendButton());
  await vi.waitFor(() => expect(calls).toHaveLength(2));
  expect(calls[1].slot?.requestId).toBe(calls[0].slot?.requestId);
  expect(calls[1].cmd).toEqual(calls[0].cmd);
});

it("shows a folder-only rejection in an empty new-session tray", async () => {
  const r = demo();
  for (const id of demoMachines(r).keys()) {
    updateDemoMachine(r, id, (m) => {
      m.meta!.capabilities!.fileUpload = true;
    });
  }
  mount(<ProjectPage remote={r} pkey="/Users/me/Code/foo" go={() => undefined} onBack={() => undefined} />);
  await act(async () => { await getCoreHost(r).attachments.whenIdle(); });
  const input = host.querySelector("textarea")!;
  const folder = new File([], "folder");
  const drop = new Event("drop", { bubbles: true, cancelable: true });
  Object.defineProperty(drop, "dataTransfer", { value: { files: [folder], items: [{ kind: "file", webkitGetAsEntry: () => ({ isDirectory: true }), getAsFile: () => folder }] } });
  await act(async () => input.dispatchEvent(drop));
  expect(host.textContent).toContain(message("attachment.zip_folder"));
  expect(host.querySelectorAll(".file-chip, .tthumb")).toHaveLength(0);
});

it("rejects restoring a failed file message before changing draft or dismissing it after downgrade", async () => {
  const r = demo(); const s = demoSessions(r).get("s-idle")!;
  updateDemoMachine(r, s.machineId, (m) => { m.meta!.capabilities!.fileUpload = true; });
  r.command = async () => { throw new CommandError("unavailable", "offline"); };
  await mountAsync(<SessionPage remote={r} sessionId={s.id} onBack={() => undefined} wide={false} />);
  await act(async () => { await getCoreHost(r).attachments.whenIdle(); });
  const source = new File(["data"], "failed.csv", { type: "text/csv" });
  await act(async () => {
    const picker = host.querySelector<HTMLInputElement>('input[type=file]:not([accept])')!;
    Object.defineProperty(picker, "files", { value: [source], configurable: true });
    picker.dispatchEvent(new Event("change", { bubbles: true }));
  });
  const core = getCoreHost(r);
  const scope = sessionDraftScope(s.id);
  await vi.waitFor(() => expect(core.viewAttachmentDraft(scope).draft?.ready).toBe(true));
  await act(async () => {
    const input = host.querySelector<HTMLTextAreaElement>("textarea.draft")!;
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(input, "keep this text");
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await click(sendButton());
  await vi.waitFor(() => expect(host.querySelector(".ptray-why.red")).toBeTruthy());
  core.draftSetText(scope, "existing draft");
  updateDemoMachine(r, s.machineId, (m) => { m.meta!.capabilities!.fileUpload = false; });
  const uploadSpy = vi.spyOn(r, "machineCommand");
  await act(async () => host.querySelector<HTMLElement>(".ptray-row .ptray-hit")!.click());
  await click(button(message("composer.restore"), host.querySelector(".ptray-row")!));
  expect(host.textContent).toContain(message("session.update_computer"));
  expect(core.viewAttachmentDraft(scope).draft?.text).toBe("existing draft");
  expect(core.viewSession(s.id).composer?.pendingTray?.orderedItems ?? []).toHaveLength(1);
  expect(core.viewAttachmentDraft(scope).draft?.items).toHaveLength(0);
  expect(uploadSpy.mock.calls.filter(([, c]) => c?.case === "beginBlobWrite")).toHaveLength(0);
});

it("keeps focus while clicking 做完再发, and supports promoting and re-uploading local attachments", async () => {
  const r = demo();
  const cmds: CommandKind[] = [];
  r.command = async (sid, cmd) => {
    cmds.push(cmd);
    if (cmd?.case === "send") {
      pushDemoEvent(r, sid, {
        case: "inputState",
        value: {
          requestId: cmd.value.requestId,
          status: InputStatus.QUEUED,
          text: cmd.value.text,
          imageIds: cmd.value.imageIds,
          mode: cmd.value.mode,
        },
      });
    } else if (cmd?.case === "cancelInput") {
      pushDemoEvent(r, sid, {
        case: "inputState",
        value: { requestId: cmd.value.requestId, status: InputStatus.CANCELED },
      });
    }
    return create(CommandResultSchema);
  };
  r.prepareImageOverride = async () => ({
    bytes: new Uint8Array([0x89, 0x50, 0x4e, 0x47]),
    format: "png" as const,
    width: 1,
    height: 1,
    thumbBytes: new Uint8Array([0x89, 0x50, 0x4e, 0x47]),
  });
  let up = 0;
  const origMachine = r.machineCommand.bind(r);
  r.machineCommand = async (m, cmd, slot) => {
    if (cmd?.case === "commitBlobWrite") up++;
    return origMachine(m, cmd, slot);
  };
  await mountAsync(<SessionPage remote={r} sessionId="s-run" onBack={() => undefined} wide={false} />);
  const f1 = new File(["img"], "p.png", { type: "image/png" });
  await act(async () => {
    const picker = host.querySelector<HTMLInputElement>("input[type=file]")!;
    Object.defineProperty(picker, "files", { value: [f1], configurable: true });
    picker.dispatchEvent(new Event("change", { bubbles: true }));
  });
  await vi.waitFor(() => expect(getCoreHost(r).viewAttachmentDraft(sessionDraftScope("s-run")).draft?.ready).toBe(true));
  const input = host.querySelector<HTMLTextAreaElement>(".draft")!;
  await act(async () => {
    input.focus();
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(input, "Promote with image");
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  const laterBtn = host.querySelector<HTMLButtonElement>("button.later")!;
  await click(laterBtn);
  await vi.waitFor(() => expect([...host.querySelectorAll(".ptray-row")].some((el) => el.textContent?.includes("Promote with image"))).toBe(true));
  const queuedRow = [...host.querySelectorAll<HTMLElement>(".ptray-row")].find((el) => el.textContent?.includes("Promote with image"))!;
  await act(async () => queuedRow.querySelector<HTMLElement>(".ptray-hit")!.click());
  await click(button(message("queue.send_now"), queuedRow));
  await vi.waitFor(() => expect(up).toBe(2));
  await vi.waitFor(() =>
    expect(cmds.some((c) => c?.case === "send" && c.value.text === "Promote with image" && c.value.mode === SendMode.STEER && (c.value.imageIds?.length ?? 0) === 1)).toBe(true),
  );
});

it("shows 默认 for an unchosen effort, then sends the explicitly selected level", async () => {
  const r = demo();
  const project = "/example/default-effort";
  r.draftMachines.set(project, "mac");
  vi.spyOn(r, "settings").mockResolvedValue(create(DaemonSettingsSchema));
  const original = r.listModels.bind(r);
  vi.spyOn(r, "listModels").mockImplementation(async (...args) => {
    const result = await original(...args);
    return { ...result, defaultModel: "gpt-6-sol", models: result.models.map(m => ({ ...m, defaultEffort: "low" })) };
  });
  mount(<ProjectPage remote={r} pkey={project} go={() => {}} onBack={() => {}} />);
  await vi.waitFor(() => expect(host.querySelector(".project-summary")?.textContent).toBe("GPT-6-Sol · low"));
  await fromMenu("新会话设置");
  expect(host.querySelector(".model-controls .fl")?.textContent).toBe(message("models.effort", {}, "zh-CN"));
  expect(host.querySelector(`[aria-label="${message("models.effort", {}, "zh-CN")}"] button.on`)?.textContent).toBe("low");
  await click(button("GPT-6-Astra"));
  expect(host.querySelector(".project-summary")?.textContent).toBe("GPT-6-Astra · low");
  await click(button("high"));
  expect(host.querySelector(".project-summary")?.textContent).toBe("GPT-6-Astra · high");
  await click(button(message("common.done", {}, "zh-CN")));
  const real = r.machineCommand.bind(r);
  const sent: unknown[] = [];
  vi.spyOn(r, "machineCommand").mockImplementation((m, cmd, ...rest) => {
    if (cmd?.case === "createSession") sent.push(cmd.value);
    return real(m, cmd, ...rest);
  });
  await act(async () => {
    const input = host.querySelector<HTMLTextAreaElement>("textarea")!;
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(input, "测试强度");
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await click(sendButton());
  expect(sent).toMatchObject([{ effort: "high", model: "gpt-6-astra" }]);
});

it("keeps a named quota warning next to its card before the received time", async () => {
  const r = demo();
  const { AgentQuotaSchema, QuotaState } = await import("../gen/remoteagent/v1/remote_pb");
  const now = Date.now();
  demoMachines(r).get("mac")!.meta!.quotas = [create(AgentQuotaSchema, { agent: Agent.CLAUDE, state: QuotaState.OK, observedMs: BigInt(now), windows: [{ name: "seven_day", usedPercent: 97, windowMinutes: 10080n, resetsAtMs: BigInt(now + 3_600_000) }] })];
  const { patchSyncState } = await import("../test/remote-fixture");
  patchSyncState(r, { machines: new Map(demoMachines(r)) });
  const { QuotaPage } = await import("./Settings");
  mount(<QuotaPage remote={r} id="mac" onBack={() => undefined} />);
  const text = host.textContent!;
  expect(text).toContain(message("quota.warning", {"name":"Claude Code","window":message("quota.days", { count: 7 })}));
  expect(text.indexOf("Claude Code · 7 天额度即将用尽")).toBeLessThan(text.indexOf("最近成功收到"));
  expect(host.querySelector(".qrow.warn .bar i")?.getAttribute("style")).toContain("3%");
});

it("blocks opening pickers at the image and file limits", async () => {
  const r = demo();
  const s = demoSessions(r).get("s-idle")!;
  updateDemoMachine(r, s.machineId, (m) => {
    m.meta!.capabilities!.fileUpload = true;
    m.meta!.capabilities!.maxImagesPerMessage = 2;
    m.meta!.capabilities!.maxFilesPerMessage = 1;
  });
  r.prepareImageOverride = async () => ({
    bytes: new Uint8Array([0x89, 0x50, 0x4e, 0x47]),
    format: "png" as const,
    width: 1,
    height: 1,
    thumbBytes: new Uint8Array([0x89, 0x50, 0x4e, 0x47]),
  });
  await mountAsync(<SessionPage remote={r} sessionId={s.id} onBack={() => undefined} wide={false} />);
  await act(async () => { await getCoreHost(r).attachments.whenIdle(); });

  // Fill both image (2/2) and file (1/1) trays.
  await act(async () => {
    const gallery = host.querySelector<HTMLInputElement>("input[type=file][accept]")!;
    Object.defineProperty(gallery, "files", {
      value: [new File(["a"], "a.png", { type: "image/png" }), new File(["b"], "b.png", { type: "image/png" })],
      configurable: true,
    });
    gallery.dispatchEvent(new Event("change", { bubbles: true }));
  });
  await act(async () => {
    const filesInput = host.querySelector<HTMLInputElement>("input[type=file]:not([accept])")!;
    Object.defineProperty(filesInput, "files", {
      value: [new File(["x"], "note.txt", { type: "text/plain" })],
      configurable: true,
    });
    filesInput.dispatchEvent(new Event("change", { bubbles: true }));
  });
  const core = getCoreHost(r);
  const scope = sessionDraftScope(s.id);
  await vi.waitFor(() => {
    const d = core.viewAttachmentDraft(scope).draft;
    expect(d?.ready).toBe(true);
    expect(d?.items).toHaveLength(3);
  });

  // Clicking 文件 and 照片和视频 at their limits shows Core's blocked reasons without opening pickers.
  const plus = () => host.querySelector<HTMLButtonElement>(`button[aria-label="${message("new_session.ios_attach")}"]`)!;
  const clicks = [...host.querySelectorAll<HTMLInputElement>("input[type=file]")].map((el) =>
    vi.spyOn(el, "click").mockImplementation(() => undefined),
  );
  await click(plus());
  await click([...host.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].find((b) => b.textContent === message("attachment.file"))!);
  expect(host.querySelector(".toast")?.textContent).toBe(message("attachment.max_files", { count: 1 }));
  await click(plus());
  await click([...host.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].find((b) => b.textContent === message("attachment.photos_videos"))!);
  expect(host.querySelector(".toast")?.textContent).toBe(message("attachment.max_images", { count: 2 }));
  expect(clicks.every((c) => c.mock.calls.length === 0)).toBe(true);
});
