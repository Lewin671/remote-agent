// @vitest-environment happy-dom
import { resolve } from "node:path";
import { create, fromBinary } from "@bufbuild/protobuf";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { getCoreHost, type CoreHost } from "../core/host";
import { DemoRemote } from "../dev/demo";
import { ScreenGoldenFileSchema } from "../gen/remoteagent/core/golden/v1/golden_pb";
import {
  ScheduleCacheLoadedEventSchema,
  ScheduleFormMode,
  ScheduleFormViewModelSchema,
  ScheduleMutationViewSchema,
  ScheduleOperationKind,
  ScheduleTimingDraftViewSchema,
  ScheduleTimingEnd,
  ScheduleTimingKind,
} from "../gen/remoteagent/core/v1/schedules_view_pb";
import { TextSchema } from "../gen/remoteagent/core/v1/text_pb";
import { Agent, ApprovalMode, EventSchema, OriginSchema } from "../gen/remoteagent/v1/event_pb";
import { CommandResultSchema, DefaultModeSource } from "../gen/remoteagent/v1/remote_pb";
import { t as message } from "../i18n";
import { CommandError } from "../dev/demo";
import { patchSyncState, demoMachines, demoSessions } from "../test/remote-fixture";
import { run, task, type ScheduleTaskJson } from "../test/schedule-fixture";
import { Sidebar } from "./Home";
import {
  ScheduleCreate,
  ScheduleDetail,
  ScheduleDetailView,
  ScheduleFormView,
  ScheduleStrip,
  SchedulesPage,
  TimingSheetView,
  resolveZonedWall,
} from "./Schedules";
import { SessionPage } from "./Session";

const fsModule = "node:fs";
const { readFileSync } = (await import(/* @vite-ignore */ fsModule)) as {
  readFileSync(path: string, encoding: string): string;
};
const styles = readFileSync("src/palettes.generated.css", "utf8") + "\n" + readFileSync("src/styles.css", "utf8");
const inboxGolden = fromBinary(
  ScreenGoldenFileSchema,
  new Uint8Array(
    (await import("node:fs")).readFileSync(resolve(__dirname, "../../../testdata/screens/schedules_inbox_detail.golden.pb")),
  ),
);
function goldenDetail(name: string) {
  for (const step of inboxGolden.steps) {
    for (const v of step.views) {
      if (v.name === name && v.viewModel?.view.case === "scheduleDetail") return v.viewModel.view.value;
    }
  }
  throw new Error(`missing golden detail ${name}`);
}

(globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let root: Root | undefined;
let host: HTMLDivElement;
const remotes: DemoRemote[] = [];

interface TestCtrl {
  core: CoreHost;
  byMachine: Map<string, ScheduleTaskJson[]>;
  calls: Array<{ machineId: string; kind: Parameters<DemoRemote["machineCommand"]>[1] }>;
}
const ctrls = new WeakMap<DemoRemote, TestCtrl>();

afterEach(async () => {
  if (root) await act(async () => root!.unmount());
  root = undefined;
  host?.remove();
  for (const r of remotes.splice(0)) r.dispose();
  vi.restoreAllMocks();
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
  localStorage.clear();
  delete document.documentElement.dataset.theme;
});

async function settle() {
  await act(async () => {
    for (let i = 0; i < 8; i++) await Promise.resolve();
  });
}

async function mount(node: React.ReactNode) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  await act(async () => root!.render(node));
  await settle();
}

function encodeScheduleResult(payload: unknown) {
  return create(CommandResultSchema, {
    kind: { case: "schedule", value: { resultJson: new TextEncoder().encode(JSON.stringify(payload)) } },
  });
}

function enableScheduleOnMac(r: DemoRemote) {
  const demoMac = (r as unknown as {
    demoMachines: Map<string, { meta?: { capabilities?: { scheduledTasks?: boolean }; scheduleRevision?: bigint } }>;
  }).demoMachines.get("mac");
  if (demoMac?.meta) {
    demoMac.meta.capabilities = {
      ...demoMac.meta.capabilities,
      scheduledTasks: true,
    } as typeof demoMac.meta.capabilities;
    demoMac.meta.scheduleRevision = 1n;
  }
  const machines = new Map(demoMachines(r));
  const mac = machines.get("mac");
  if (mac?.meta) {
    mac.meta = {
      ...mac.meta,
      scheduleRevision: 1n,
      capabilities: { ...mac.meta.capabilities, scheduledTasks: true } as typeof mac.meta.capabilities,
    };
    machines.set("mac", { ...mac });
  }
  return machines;
}

function remote(
  tasks: ScheduleTaskJson[] = [task()],
  opts: { cached?: ScheduleTaskJson[]; listError?: boolean } = {},
) {
  const r = DemoRemote.create(new URLSearchParams(), async () => undefined);
  remotes.push(r);
  const byMachine = new Map<string, ScheduleTaskJson[]>([["mac", tasks]]);
  const calls: TestCtrl["calls"] = [];
  vi.spyOn(r, "machineCommand").mockImplementation(async (machineId, kind) => {
    calls.push({ machineId, kind });
    const list = byMachine.get(machineId) ?? [];
    if (kind?.case !== "schedule" || !kind.value) return create(CommandResultSchema, {});
    const req = kind.value;
    if (req.operation === "list") {
      if (opts.listError) throw new CommandError("unavailable", "读取失败");
      return encodeScheduleResult({ tasks: list });
    }
    if (req.operation === "create") {
      const spec = JSON.parse(new TextDecoder().decode(req.specJson));
      const created = task({ id: `task-new-${list.length + 1}`, spec, status: "scheduled" });
      byMachine.set(machineId, [created, ...list]);
      return encodeScheduleResult(created);
    }
    const existing = list.find((t) => t.id === req.taskId) ?? task({ id: req.taskId });
    const updated: ScheduleTaskJson = {
      ...existing,
      revision: existing.revision + 1,
      ...(req.operation === "update"
        ? { spec: JSON.parse(new TextDecoder().decode(req.specJson)), status: "scheduled", reason: undefined }
        : req.operation === "pause"
          ? { status: "paused", reason: "user_paused" }
          : req.operation === "resume"
            ? { status: "scheduled", reason: undefined }
            : req.operation === "cancel"
              ? { status: "cancelled", reason: undefined }
              : req.operation === "run"
                ? { manual_request: { id: "manual" } }
                : {}),
    };
    byMachine.set(
      machineId,
      list.some((t) => t.id === updated.id) ? list.map((t) => (t.id === updated.id ? updated : t)) : [updated],
    );
    return encodeScheduleResult(updated);
  });
  vi.spyOn(r, "readScheduleCache").mockImplementation(async (opId, machineId) =>
    create(ScheduleCacheLoadedEventSchema, {
      opId,
      machineId,
      ...(opts.cached && machineId === "mac"
        ? { resultJson: new TextEncoder().encode(JSON.stringify({ tasks: opts.cached })) }
        : {}),
    }),
  );
  r.start();
  const machines = enableScheduleOnMac(r);
  patchSyncState(r, { conn: "online", machines });
  const core = getCoreHost(r);
  ctrls.set(r, { core, byMachine, calls });
  return r;
}

async function setTasks(r: DemoRemote, tasks: ScheduleTaskJson[], machineId = "mac") {
  const ctrl = ctrls.get(r)!;
  ctrl.byMachine.set(machineId, tasks);
  ctrl.core.scheduleRefresh(machineId);
  await settle();
}

function taskHasUnread(core: CoreHost, taskId: string) {
  const vm = core.viewSchedules();
  const item = [...vm.attention, ...vm.running, ...vm.fresh, ...vm.upcoming].find((x) => x.taskId === taskId);
  if (item) return !!item.hasUnread;
  const ended = vm.endedGroups.flatMap((g) => g.items).find((x) => x.taskId === taskId);
  return !!ended?.actions?.canMarkRead;
}

function scheduleCalls(r: DemoRemote, op?: string) {
  return ctrls
    .get(r)!
    .calls.filter(
      (c) => c.kind?.case === "schedule" && (!op || c.kind.value?.operation === op),
    ) as Array<{ machineId: string; kind: { case: "schedule"; value: { operation: string; taskId: string; sessionId: string; specJson: Uint8Array; expectedRevision: bigint } } }>;
}

function button(text: string | RegExp) {
  return [...document.body.querySelectorAll("button")].find((b) =>
    typeof text === "string" ? b.textContent === text : text.test(b.textContent ?? ""),
  );
}

async function click(text: string | RegExp) {
  const targets = [
    message("schedule.delete_task"),
    message("schedule.run_once_now"),
    message("schedule.pause"),
    message("schedule.resume"),
    message("schedule.mark_as_unread"),
    message("schedule.mark_as_read"),
  ];
  if (!button(text) && targets.includes(String(text))) {
    const more = host.querySelector<HTMLButtonElement>('[aria-label="更多"]');
    if (more) await act(async () => more.click());
  }
  const b = button(text);
  expect(b, `Missing button matching ${String(text)}`).toBeTruthy();
  await act(async () => b!.click());
  await settle();
}

async function input(el: HTMLInputElement | HTMLTextAreaElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(
    el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype,
    "value",
  )!.set!;
  await act(async () => {
    setter.call(el, value);
    el.dispatchEvent(new Event("input", { bubbles: true }));
    el.dispatchEvent(new Event("change", { bubbles: true }));
  });
}

it("renders detail menu order, delete alertdialog guard, and offline disabled items from golden VM", async () => {
  const vm = goldenDetail("scheduleDetail_4");
  const onOperate = vi.fn();
  const baseActions = {
    onBack: vi.fn(),
    onOperate,
    onMarkRead: vi.fn(),
    onMarkUnread: vi.fn(),
    onOpenSession: vi.fn(),
    onShowLatestResult: vi.fn(),
    onToggleQuietGroup: vi.fn(),
    onShowAllRuns: vi.fn(),
    onOpenRun: vi.fn(),
    onSetNotify: vi.fn(),
    onRetryMachine: vi.fn(),
    onOpenEdit: vi.fn(),
    onRetryMutation: vi.fn(),
    onAbandonMutation: vi.fn(),
  };
  await mount(<ScheduleDetailView vm={vm} actions={baseActions} />);
  await act(async () => host.querySelector<HTMLButtonElement>('[aria-label="更多"]')!.click());
  expect([...document.querySelectorAll(".schedule-menu .mi")].map((b) => b.textContent)).toEqual([
    message("schedule.run_once_now"),
    message("schedule.mark_as_unread"),
    message("schedule.pause"),
    message("schedule.delete_task"),
  ]);
  expect(document.querySelector(".schedule-menu .mi.danger")?.textContent).toBe(message("schedule.delete_task"));
  // Delete requires confirmation in [role="alertdialog"] before firing onOperate(CANCEL).
  await click(message("schedule.delete_task"));
  expect(onOperate).not.toHaveBeenCalled();
  expect(document.querySelector('[role="alertdialog"]')?.textContent).toContain(
    message("schedule.stops_automatic_runs_existing_conversations_remain"),
  );
  await click(message("schedule.delete"));
  expect(onOperate).toHaveBeenCalledWith(ScheduleOperationKind.CANCEL);
  // Offline/read-only disables menu actions from Core's menuItems.
  const offlineVm = {
    ...vm,
    readOnly: true,
    actions: vm.actions
      ? { ...vm.actions, menuItems: vm.actions.menuItems.map((m) => ({ ...m, enabled: false })) }
      : undefined,
  };
  await act(async () => root!.render(<ScheduleDetailView vm={offlineVm} actions={baseActions} />));
  await act(async () => host.querySelector<HTMLButtonElement>('[aria-label="更多"]')!.click());
  expect(button(message("schedule.run_once_now"))?.disabled).toBe(true);
  expect(button(message("schedule.delete_task"))?.disabled).toBe(true);
});

it("wires frozen create banner retry and abandon buttons to their distinct callbacks", async () => {
  const onRetryMutation = vi.fn();
  const onAbandonMutation = vi.fn();
  const vm = create(ScheduleFormViewModelSchema, {
    formKey: "create:new",
    mode: ScheduleFormMode.CREATE_NEW,
    open: true,
    canSubmit: true,
    submitLabel: create(TextSchema, { key: "schedule.retry_creation" }),
    mutation: create(ScheduleMutationViewSchema, {
      frozen: true,
      canRetry: true,
      canAbandon: true,
      frozenHint: create(TextSchema, { key: "schedule.the_previous_creation_result_is_unconfirmed_retrying_uses_the" }),
      retryLabel: create(TextSchema, { key: "schedule.retry_same_request" }),
      abandonLabel: create(TextSchema, { key: "new_session.android_abandon" }),
    }),
  });
  await mount(
    <ScheduleFormView
      vm={vm}
      actions={{
        onSetMessage: vi.fn(),
        onSetTitle: vi.fn(),
        onSetNotify: vi.fn(),
        onOpenTiming: vi.fn(),
        onSubmit: vi.fn(),
        onRetryMutation,
        onAbandonMutation,
      }}
    />,
  );
  await click(message("schedule.retry_same_request"));
  expect(onRetryMutation).toHaveBeenCalledTimes(1);
  expect(onAbandonMutation).not.toHaveBeenCalled();
  await click(message("new_session.android_abandon"));
  expect(onAbandonMutation).toHaveBeenCalledTimes(1);
});

it("offers the scheduled-send menu and links the conversation strip to its task", async () => {
  const t = task();
  t.spec.target = { type: "resume_session", session: "s-idle" };
  const r = remote([t]);
  const go = vi.fn();
  await mount(<ScheduleStrip remote={r} sessionId="s-idle" go={go} />);
  await click(/定时 · 每天/);
  expect(go).toHaveBeenCalledWith("tasks/mac/task-1");
  await act(async () => root!.render(<SessionPage remote={r} sessionId="s-idle" wide={false} onBack={() => {}} />));
  await settle();
  await act(async () => host.querySelector<HTMLButtonElement>(".navbar .more")!.click());
  await click(message("session.schedule_send"));
  expect(document.querySelector(".sheet-head")?.textContent).toContain(message("schedule.schedule_messages_to_this_conversation"));
});

it("preserves message and timing drafts when a viewport layout remounts the form", async () => {
  const r = remote([]);
  const props = { remote: r, go: () => {}, onBack: () => {} };
  await mount(<ScheduleCreate {...props} />);
  await input(host.querySelector("textarea")!, "保留这条消息");
  await click(/^什么时候/);
  await click(message("schedule.every"));
  await input(document.querySelector('input[type="number"]')!, "15");
  await click(message("common.done"));
  await act(async () => root!.render(<div />));
  await act(async () => root!.render(<ScheduleCreate {...props} />));
  await settle();
  expect(host.querySelector("textarea")?.value).toBe("保留这条消息");
  expect(host.textContent).toContain("每 15 小时");
});

it("keeps a delivery cancellation visible and re-arms the schedule explicitly", async () => {
  const r = remote([task({ status: "cancelled", reason: "message_cancelled" })]);
  await mount(<ScheduleDetail remote={r} machineId="mac" id="task-1" go={() => {}} onBack={() => {}} />);
  expect(host.textContent).toContain("送达前被取消");
  await click(message("schedule.resume"));
  const updates = scheduleCalls(r, "update");
  expect(updates).toHaveLength(1);
  expect(updates[0].kind.value.expectedRevision).toBe(1n);
});

it("edits the task name with selection and keeps the other settings", async () => {
  const r = remote();
  await mount(<ScheduleDetail remote={r} machineId="mac" id="task-1" go={() => {}} onBack={() => {}} />);
  await click(/^任务名/);
  const dialog = document.querySelector('[aria-label="重命名任务"]')!;
  const name = dialog.querySelector<HTMLInputElement>('input[aria-label="任务名"]')!;
  expect(document.activeElement).toBe(name);
  expect(name.selectionStart).toBe(0);
  expect(name.selectionEnd).toBe(name.value.length);
  await input(name, "项目巡检");
  await click(message("common.save"));
  const updates = scheduleCalls(r, "update");
  expect(updates).toHaveLength(1);
  expect(JSON.parse(new TextDecoder().decode(updates[0].kind.value.specJson))).toEqual({
    ...task().spec,
    title: "项目巡检",
  });
  expect(host.querySelector(".navbar .title b")?.textContent).toBe("项目巡检");
  await click(/^任务名/);
  await input(document.querySelector<HTMLInputElement>('[aria-label="重命名任务"] input')!, "");
  await click(message("common.save"));
  expect(JSON.parse(new TextDecoder().decode(scheduleCalls(r, "update")[1].kind.value.specJson)).title).toBe(
    task().spec.message,
  );
  // Closing unchanged name sends no update
  await click(/^任务名/);
  await click(message("common.save"));
  expect(scheduleCalls(r, "update")).toHaveLength(2);
  expect(document.querySelector('[aria-label="重命名任务"]')).toBeNull();
});

it("uses the shared multiple-task strip wording", async () => {
  const r = remote([
    task({ id: "t1", spec: { ...task().spec, title: "第一个任务", target: { type: "resume_session", session: "s-idle" } } }),
    task({ id: "t2", spec: { ...task().spec, title: "第二个任务", target: { type: "resume_session", session: "s-idle" } } }),
  ]);
  const go = vi.fn();
  await mount(<ScheduleStrip remote={r} sessionId="s-idle" go={go} />);
  expect(host.textContent).toContain("2 个定时");
  await click(/2 个定时/);
  expect(document.querySelectorAll(".sheet .list .mi")).toHaveLength(2);
  await click(/第二个任务/);
  expect(go).toHaveBeenCalledWith("tasks/mac/t2");
});

it("shows CLI as plain text on a single-CLI computer and segmented when multiple CLIs are installed", async () => {
  const r = remote([task()]);
  const idle = demoSessions(r).get("s-idle")!;
  patchSyncState(r, { sessions: new Map([["s-idle", idle]]) });
  await mount(<ScheduleCreate remote={r} go={() => {}} onBack={() => {}} />);
  expect(host.querySelector(".schedule-field .seg")).not.toBeNull();
  await act(async () => {
    const mac = demoMachines(r).get("mac")!;
    patchSyncState(r, {
      machines: new Map([
        ...demoMachines(r),
        [
          "mac",
          {
            ...mac,
            meta: {
              ...mac.meta!,
              agents: mac.meta!.agents.filter((a) => a.agent === Agent.CODEX),
            },
          },
        ],
      ]),
    });
  });
  await settle();
  expect(host.querySelector(".schedule-field .seg")).toBeNull();
  const cliField = [...host.querySelectorAll(".schedule-field")].find(
    (el) => el.firstElementChild?.textContent === message("new_session.cli_picker_label"),
  );
  expect(cliField?.querySelector(".v")?.textContent).toBe("Codex");
});

it.each([31, 62, 123])("preserves an unchanged %i-second interval and validates < 1s", async (seconds) => {
  const t = task({
    spec: {
      ...task().spec,
      trigger: {
        type: "interval",
        interval_seconds: seconds,
        delay_seconds: 29,
        at: "2026-10-01T08:00:00Z",
      },
    },
  });
  const r = remote([t]);
  await mount(<ScheduleDetail remote={r} machineId="mac" id="task-1" go={() => {}} onBack={() => {}} />);
  await click(/^什么时候/);
  await click(message("common.done"));
  const updates1 = scheduleCalls(r, "update");
  expect(updates1).toHaveLength(1);
  expect(JSON.parse(new TextDecoder().decode(updates1[0].kind.value.specJson)).trigger).toEqual(t.spec.trigger);

  await click(/^什么时候/);
  await input(document.querySelector<HTMLInputElement>('input[type="number"]')!, String(seconds + 60));
  await click(message("common.done"));
  const updates2 = scheduleCalls(r, "update");
  expect(JSON.parse(new TextDecoder().decode(updates2[1].kind.value.specJson)).trigger).toEqual({
    type: "interval",
    interval_seconds: seconds + 60,
    delay_seconds: seconds + 60,
  });

  await click(/^什么时候/);
  await input(document.querySelector<HTMLInputElement>('input[type="number"]')!, "0");
  await click(message("common.done"));
  expect(scheduleCalls(r, "update")).toHaveLength(2);
  expect(document.body.textContent).toContain(message("schedule.ios_enter_a_valid_interval"));
});

it("converts cutoff display across zones while retaining the absolute instant", async () => {
  const trigger = { type: "calendar" as const, time: "08:00", timezone: "Asia/Shanghai", until: "2027-10-30T00:15:29Z" };
  const r = remote([task({ spec: { ...task().spec, trigger } })]);
  await mount(<ScheduleDetail remote={r} machineId="mac" id="task-1" go={() => {}} onBack={() => {}} />);
  await click(/^什么时候/);
  const cutoff = () => document.querySelector<HTMLInputElement>('input[type="datetime-local"]')!;
  const zone = document.querySelector<HTMLInputElement>('input[aria-label="时区"]')!;
  expect(cutoff().value).toBe("2027-10-30T08:15");
  await input(zone, "America/Los_Angeles");
  expect(cutoff().value).toBe("2027-10-29T17:15");
  await click(message("common.done"));
  expect(JSON.parse(new TextDecoder().decode(scheduleCalls(r, "update")[0].kind.value.specJson)).trigger.until).toBe(
    trigger.until,
  );

  await click(/^什么时候/);
  const cutoff2 = () => document.querySelector<HTMLInputElement>('input[type="datetime-local"]')!;
  const zone2 = document.querySelector<HTMLInputElement>('input[aria-label="时区"]')!;
  await input(zone2, "Asia/Tokyo");
  expect(cutoff2().value).toBe("2027-10-30T09:15");
  await input(cutoff2(), "2027-11-01T09:30");
  await input(zone2, "UTC");
  expect(cutoff2().value).toBe("2027-11-01T00:30");
  await click(message("common.done"));
  expect(JSON.parse(new TextDecoder().decode(scheduleCalls(r, "update")[1].kind.value.specJson)).trigger.until).toBe(
    "2027-11-01T00:30:00Z",
  );
});

it("keeps an edited cutoff instant when a zone change lands it in a repeated wall time", async () => {
  const r = remote([
    task({
      spec: {
        ...task().spec,
        trigger: { type: "calendar", time: "08:00", timezone: "UTC", until: "2027-10-30T00:00:00Z" },
      },
    }),
  ]);
  await mount(<ScheduleDetail remote={r} machineId="mac" id="task-1" go={() => {}} onBack={() => {}} />);
  await click(/^什么时候/);
  const cutoff = () => document.querySelector<HTMLInputElement>('input[type="datetime-local"]')!;
  await input(cutoff(), "2027-11-07T06:30");
  await input(document.querySelector<HTMLInputElement>('input[aria-label="时区"]')!, "America/New_York");
  expect(cutoff().value).toBe("2027-11-07T01:30");
  await click(message("common.done"));
  expect(JSON.parse(new TextDecoder().decode(scheduleCalls(r, "update")[0].kind.value.specJson)).trigger.until).toBe(
    "2027-11-07T06:30:00Z",
  );
});

it.each(["at", "cutoff"])("rejects a DST gap and saves the first repeated time for %s", async (field) => {
  const trigger =
    field === "at"
      ? { type: "at" as const, at: "2027-01-01T12:00:00Z" }
      : { type: "calendar" as const, time: "08:00", timezone: "America/Los_Angeles", until: "2027-01-01T12:00:00Z" };
  const r = remote([task({ spec: { ...task().spec, trigger } })]);
  await mount(<ScheduleDetail remote={r} machineId="mac" id="task-1" go={() => {}} onBack={() => {}} />);
  await click(/^什么时候/);
  const zone = document.querySelector<HTMLInputElement>('input[aria-label="时区"]')!;
  await input(zone, "America/Los_Angeles");
  const local = document.querySelector<HTMLInputElement>('input[type="datetime-local"]')!;
  await input(local, "2027-03-14T02:30");
  await click(message("common.done"));
  expect(scheduleCalls(r, "update")).toHaveLength(0);
  expect(document.body.textContent).toContain(message("schedule.daylight_saving_time_skips_this_time_in_the_selected"));
  await input(zone, "Europe/Berlin");
  await input(local, "2027-10-31T02:30");
  await click(message("common.done"));
  const savedTrigger = JSON.parse(new TextDecoder().decode(scheduleCalls(r, "update")[0].kind.value.specJson)).trigger;
  expect(savedTrigger[field === "at" ? "at" : "until"]).toBe("2027-10-31T00:30:00Z");
});

it("formats a summer PDT one-shot task via draft.atMs and sends expectedRevision on apply", async () => {
  const summerAt = "2027-07-01T16:00:00Z"; // 09:00 PDT (-07:00), NOT 08:00 PST (-08:00)
  const summerAtMs = BigInt(Date.parse(summerAt));
  const patches: Array<Record<string, unknown>> = [];
  const draft = create(ScheduleTimingDraftViewSchema, {
    kind: ScheduleTimingKind.ONCE,
    date: "",
    time: "",
    atMs: summerAtMs,
    zone: "America/Los_Angeles",
    timingDoneEnabled: true,
    timingRevision: 7n,
    showTimezone: true,
    doneLabel: create(TextSchema, { key: "common.done" }),
  });
  await mount(
    <TimingSheetView
      draft={draft}
      onUpdate={(patch) => patches.push(patch as Record<string, unknown>)}
      onClose={() => {}}
    />,
  );
  const local = document.querySelector<HTMLInputElement>('input[type="datetime-local"]')!;
  expect(local.value).toBe("2027-07-01T09:00");
  await click(message("common.done"));
  expect(patches.at(-1)).toMatchObject({
    expectedRevision: 7n,
    zoneValid: true,
    atMs: summerAtMs,
    atDstGap: false,
    apply: true,
  });
});

it("resolves 23:59:59 across DST transition days and keeps explicit 23:59 at 0s and dirty gap input across zone switches", async () => {
  expect(resolveZonedWall("2027-03-13", "23:59", "America/Los_Angeles", 59)).toEqual({
    valid: true, ms: BigInt(Date.parse("2027-03-14T07:59:59Z")), gap: false,
  });
  expect(resolveZonedWall("2027-03-14", "23:59", "America/Los_Angeles", 59)).toEqual({
    valid: true, ms: BigInt(Date.parse("2027-03-15T06:59:59Z")), gap: false,
  });
  expect(resolveZonedWall("2027-11-06", "23:59", "America/Los_Angeles", 59)).toEqual({
    valid: true, ms: BigInt(Date.parse("2027-11-07T06:59:59Z")), gap: false,
  });
  expect(resolveZonedWall("2027-11-07", "23:59", "America/Los_Angeles", 59)).toEqual({
    valid: true, ms: BigInt(Date.parse("2027-11-08T07:59:59Z")), gap: false,
  });
  expect(resolveZonedWall("2026-04-04", "23:59", "America/Santiago", 59)).toEqual({
    valid: true, ms: BigInt(Date.parse("2026-04-05T02:59:59Z")), gap: false,
  });
  expect(resolveZonedWall("2027-03-14", "02:30", "America/Los_Angeles", 59)).toEqual({
    valid: true, gap: true,
  });

  const patches: Array<Record<string, unknown>> = [];
  const draft = create(ScheduleTimingDraftViewSchema, {
    kind: ScheduleTimingKind.DAILY,
    time: "08:00",
    zone: "America/Los_Angeles",
    end: ScheduleTimingEnd.DATE,
    untilDate: "2027-03-14",
    untilMs: 0n,
    untilDefaultTime: "23:59",
    untilDefaultSecond: 59,
    timingDoneEnabled: true,
    timingRevision: 3n,
    showTimezone: true,
    doneLabel: create(TextSchema, { key: "common.done" }),
  });
  await mount(
    <TimingSheetView
      draft={draft}
      onUpdate={(patch) => patches.push(patch as Record<string, unknown>)}
      onClose={() => {}}
    />,
  );
  const local = document.querySelector<HTMLInputElement>('input[type="datetime-local"]')!;
  const zone = document.querySelector<HTMLInputElement>('input[aria-label="时区"]')!;
  expect(local.value).toBe("2027-03-14T23:59");
  // Untouched default cutoff resolves with Core's default second (59).
  await click(message("common.done"));
  expect(patches.at(-1)).toMatchObject({
    untilMs: BigInt(Date.parse("2027-03-15T06:59:59Z")),
    untilDstGap: false,
    apply: true,
  });
  // Explicit input of 23:59 uses 0 seconds (matching 23:58).
  await input(local, "2027-11-07T23:59");
  expect(patches.at(-1)).toMatchObject({
    untilDate: "2027-11-07",
    untilMs: BigInt(Date.parse("2027-11-08T07:59:00Z")),
  });
  await click(message("common.done"));
  expect(patches.at(-1)).toMatchObject({
    untilMs: BigInt(Date.parse("2027-11-08T07:59:00Z")),
    untilDstGap: false,
    apply: true,
  });
  // Entering a DST gap time with untilMs == 0 and switching zone preserves user input.
  await input(local, "2027-03-14T02:30");
  await input(zone, "Europe/Berlin");
  expect(local.value).toBe("2027-03-14T02:30");
  expect(patches.at(-1)).toEqual({ zone: "Europe/Berlin" });
});

it("creates with the new computer's displayed defaults after switching without editing", async () => {
  const r = remote([]);
  const old = { ...demoMachines(r).get("mac")! };
  const next = structuredClone(old);
  old.meta = {
    ...old.meta!,
    agents: old.meta!.agents
      .filter((a) => a.agent === Agent.CODEX)
      .map((a) => ({ ...a, defaultMode: ApprovalMode.FULL_ACCESS, defaultModeSource: DefaultModeSource.CLI_CONFIG })),
  };
  next.id = "new";
  next.meta!.hostname = "新电脑";
  next.meta!.agents = [{ ...old.meta!.agents[0], agent: Agent.CLAUDE, defaultMode: ApprovalMode.ASK }];
  const source = demoSessions(r).get("s-idle")!;
  const path = source.info!.cwd;
  const another = {
    ...source,
    id: "new-session",
    machineId: "new",
    info: { ...source.info!, id: "new-session", agent: Agent.CLAUDE },
  };
  patchSyncState(r, {
    machines: new Map([
      ["mac", old],
      ["new", next],
    ]),
    sessions: new Map([
      [source.id, source],
      [another.id, another],
    ]),
  });
  const stored = (r as unknown as {
    stored: { prefs: { settings: Array<{ path: string; machineId: string; agent: Agent; agents: Array<Record<string, unknown>> }> } };
  }).stored.prefs.settings[0];
  stored.path = path;
  stored.machineId = "mac";
  stored.agent = Agent.CODEX;
  stored.agents = [{ ...stored.agents[0], agent: Agent.CODEX, model: "gpt-6-astra", effort: "high", mode: ApprovalMode.FULL_ACCESS }];
  r.syncDemoToCore();
  patchSyncState(r, {
    machines: new Map([
      ["mac", old],
      ["new", next],
    ]),
    sessions: new Map([
      [source.id, source],
      [another.id, another],
    ]),
  });
  await mount(<ScheduleCreate remote={r} go={() => {}} onBack={() => {}} />);
  await input(host.querySelector("textarea")!, "检查回复");
  await click(/^电脑和模型/);
  await click(/新电脑/);
  await click(message("common.done"));
  expect(button(/^电脑和模型/)?.textContent).toContain("新电脑");
  expect(button(new RegExp("^" + message("new_session.permissions")))?.textContent).toContain(message("modes.ask"));
  expect(button(/^电脑和模型/)?.textContent).not.toContain("gpt-6-astra");
  await click(message("schedule.create"));
  const creates = scheduleCalls(r, "create");
  expect(creates).toHaveLength(1);
  expect(creates[0].machineId).toBe("new");
  const spec = JSON.parse(new TextDecoder().decode(creates[0].kind.value.specJson));
  expect(spec.target).toMatchObject({ agent: "claude", mode: "ask", cwd: path });
  expect(spec.target.model ?? "").toBe("");
  expect(spec.target.effort ?? "").toBe("");
});

it("connects session/detail read transitions to exact notification cleanup without making API errors visible", async () => {
  const getNotifications = vi.fn().mockImplementation(async ({ tag }: { tag: string }) => [{ tag, close: vi.fn() }]);
  vi.stubGlobal("navigator", { serviceWorker: { ready: Promise.resolve({ getNotifications }) } });
  const r = remote([]);
  const core = getCoreHost(r);
  await setTasks(r, []);
  const session = demoSessions(r).get("s-idle")!;
  await setTasks(r, [
    task({
      runs: [
        run("visible", { notified: true, session_id: session.id, notification_seq: 7 }),
        run("other", { notified: true, notification_seq: 8 }),
      ],
    }),
  ]);
  expect(getNotifications).not.toHaveBeenCalled();
  await mount(<SessionPage remote={r} sessionId={session.id} wide={false} onBack={() => {}} />);
  expect(getNotifications).toHaveBeenCalledExactlyOnceWith({ tag: `${session.id}/scheduled:7/NOTIFY_KIND_SCHEDULED` });
  expect(core.viewSchedules().hasNewResults).toBe(true);
  getNotifications.mockRejectedValueOnce(new Error("notification API failed"));
  await act(async () => root!.render(<ScheduleDetail remote={r} machineId="mac" id="task-1" go={() => {}} onBack={() => {}} />));
  await settle();
  expect(getNotifications).toHaveBeenLastCalledWith({ tag: "session-other/scheduled:8/NOTIFY_KIND_SCHEDULED" });
  expect(core.viewSchedules().hasNewResults).toBe(false);
  expect(core.viewSchedules().attentionCount).toBe(0);
  expect(host.textContent).not.toContain("notification API failed");
});

it("counts unread notifications in the wide sidebar's schedules entry too", async () => {
  const r = remote([]);
  await setTasks(r, []);
  await setTasks(r, [task({ runs: [run("new-notice", { notified: true })] })]);
  await mount(<Sidebar remote={r} go={() => {}} />);
  expect(host.querySelector('.sfoot [aria-label="有新结果"]')).not.toBeNull();
});

it("leaves new-schedule to the bottom row and lists ended tasks as plain date-grouped rows", async () => {
  const r = remote([task({ id: "done", status: "completed" })]);
  await mount(<SchedulesPage remote={r} go={() => {}} />);
  expect(host.querySelector(".large button")).toBeNull();
  expect(host.querySelector(".task-new")).toBeNull();
  expect(host.querySelectorAll(".sched-ended-row")).toHaveLength(1);
});

it("shows five recent runs before settings and expands all history on request", async () => {
  const r = remote([
    task({
      runs: Array.from({ length: 8 }, (_, i) =>
        run(`r${i}`, { notified: true, started_at: new Date(1792828800000 + i * 3600000).toISOString() }),
      ),
    }),
  ]);
  await mount(<ScheduleDetail remote={r} machineId="mac" id="task-1" go={() => {}} onBack={() => {}} />);
  expect(host.querySelectorAll(".schedule-run")).toHaveLength(5);
  expect(host.textContent!.indexOf(message("schedule.earlier"))).toBeLessThan(
    host.textContent!.indexOf(message("schedule.what_should_the_agent_do")),
  );
  expect(host.textContent!.indexOf(message("schedule.earlier"))).toBeLessThan(
    host.textContent!.indexOf(message("schedule.when")),
  );
  await click("查看全部 7 次");
  expect(host.querySelectorAll(".schedule-run")).toHaveLength(7);
});

it("opens a full message editor, guards cancel and validates UTF-8 bytes", async () => {
  const t = task();
  t.spec.message = Array.from({ length: 9 }, (_, i) => `检查第 ${i} 项`).join("\n");
  const r = remote([t]);
  await mount(<ScheduleDetail remote={r} machineId="mac" id={t.id} go={() => {}} onBack={() => {}} />);
  await click(message("markdown.expand"));
  expect(host.querySelector(".schedule-text.expanded")).not.toBeNull();
  await click(message("markdown.collapse"));
  await click(message("tools.android_edit"));
  expect(host.querySelector(".schedule-editor")).not.toBeNull();
  await input(host.querySelector("textarea")!, "中".repeat(11000));
  expect(button(message("common.save"))?.disabled).toBe(true);
  expect(host.textContent).toContain(message("schedule.too_long_maximum_32_kb"));
  await input(host.querySelector("textarea")!, "   ");
  expect(button(message("common.save"))?.disabled).toBe(true);
  await input(host.querySelector("textarea")!, "第一行\n第二行");
  await click(message("common.cancel"));
  expect(document.querySelector('[role="alertdialog"]')?.textContent).toContain(message("common.discard_changes_title"));
  expect(scheduleCalls(r, "update")).toHaveLength(0);
  await click(message("common.discard_changes"));
  expect(host.querySelector(".schedule-editor")).toBeNull();
  await click(message("tools.android_edit"));
  expect(host.querySelector("textarea")?.value).toBe(t.spec.message);
});

it("shows the generated task name as a live placeholder and rejects an oversized creation", async () => {
  const r = remote([]);
  await mount(<ScheduleCreate remote={r} sessionId="s-idle" go={() => {}} onBack={() => {}} />);
  await input(document.querySelector("textarea")!, "检查项目更新：\n逐条列出");
  expect(document.querySelector<HTMLInputElement>(".schedule-name input")?.placeholder).toBe("留空会用：检查项目更新");
  await input(document.querySelector("textarea")!, "x".repeat(32769));
  expect(button(message("schedule.create"))?.disabled).toBe(true);
  expect(document.querySelector(".sheet")!.textContent).toContain(message("schedule.too_long_maximum_32_kb"));
  expect(scheduleCalls(r, "create")).toHaveLength(0);
});

it("disables weekly completion without selected days and hides interval timezone", async () => {
  const r = remote([]);
  const core = getCoreHost(r);
  const formKey = core.scheduleFormOpen(ScheduleFormMode.CREATE_NEW, { machineId: "mac" });
  core.scheduleFormUpdateTiming({
    formKey,
    kind: ScheduleTimingKind.WEEKLY,
    weekdays: [1],
  });
  const { useScheduleFormView } = await import("../core/host");
  function TimingSheetHarness() {
    const form = useScheduleFormView(core, formKey);
    return form.timing ? (
      <TimingSheetView
        draft={form.timing}
        onUpdate={(patch) => core.scheduleFormUpdateTiming({ formKey: form.formKey, ...patch })}
        onClose={() => {}}
      />
    ) : null;
  }
  await mount(<TimingSheetHarness />);
  const jitterSelect = document.querySelector<HTMLSelectElement>(`select[aria-label="${message("schedule.jitter_label")}"]`)!;
  expect(jitterSelect).not.toBeNull();
  await act(async () => {
    jitterSelect.value = "30";
    jitterSelect.dispatchEvent(new Event("change", { bubbles: true }));
  });
  expect(core.viewScheduleForm(formKey).timing?.jitterOptions.find((o) => o.selected)?.minutes).toBe(30n);
  await click("周一");
  expect(button(message("common.done"))?.disabled).toBe(true);
  await click(message("schedule.every"));
  expect(document.querySelector('[aria-label="时区"]')).toBeNull();
  expect(document.querySelector(`select[aria-label="${message("schedule.jitter_label")}"]`)).toBeNull();
  await click(message("schedule.once_schedules"));
  expect(document.querySelector(`select[aria-label="${message("schedule.jitter_label")}"]`)).toBeNull();
  await click(message("schedule.weekly_on"));
  expect(button(message("common.done"))?.disabled).toBe(true);
  await click("周五");
  await click(message("common.done"));
  expect(core.viewScheduleForm(formKey).timing?.weekdays).toEqual([5]);
});

it("replaces the wide session timeline with a task list and keeps navigation tabs", async () => {
  const r = remote();
  await mount(<Sidebar remote={r} active="tasks" selectedTask="tasks/mac/task-1" go={() => {}} />);
  expect(host.querySelector(".schedule-sidebar")).not.toBeNull();
  expect(host.querySelector(".schedule-selected")).not.toBeNull();
  expect(host.querySelector(".side-top .mini")?.textContent).toBe(message("home.new_schedule"));
  expect(host.querySelector(".sfoot .seg")?.textContent).toContain(message("session.title"));
  expect(host.querySelector(".sfoot .seg .on")?.textContent).toContain(message("home.schedules_tab"));
});

it("offers a return to the owning task from a wide run conversation", async () => {
  const r = remote();
  const demoS = (r as unknown as { demoSessions: Map<string, { info?: { taskOwned: boolean; scheduledTaskId: string } }> })
    .demoSessions.get("s-idle")!;
  demoS.info!.taskOwned = true;
  demoS.info!.scheduledTaskId = "task-1";
  r.syncDemoToCore();
  const back = vi.fn();
  await mount(<SessionPage remote={r} sessionId="s-idle" wide onBack={back} />);
  const control = host.querySelector<HTMLButtonElement>(".schedule-run-back");
  expect(control?.getAttribute("aria-label")).toBe(message("common.back"));
  await act(async () => control!.click());
  expect(back).toHaveBeenCalledOnce();
});

it("keeps the latest card unchanged until the new-result prompt is clicked", async () => {
  const old = run("old", {
    notified: true,
    ended_at: "2026-11-01T08:00:00Z",
    notification_source: "agent",
    notification_text: "原结果",
    session_id: undefined,
  });
  const t = task({ runs: [old] });
  const r = remote([t]);
  await mount(<ScheduleDetail remote={r} machineId="mac" id={t.id} go={() => {}} onBack={() => {}} />);
  const next = run("new", {
    notified: true,
    ended_at: "2026-11-01T09:00:00Z",
    notification_source: "agent",
    notification_text: "后来结果",
    session_id: undefined,
  });
  await setTasks(r, [{ ...t, runs: [old, next] }]);
  expect(host.querySelector(".schedule-result h4")?.textContent).toBe("原结果");
  await click(message("home.new_results"));
  expect(host.querySelector(".schedule-result h4")?.textContent).toBe("后来结果");
  expect(button(message("home.new_results"))).toBeUndefined();
});

it("marks only the recent group read, retains the attention dot, and exposes keyboard reading actions", async () => {
  const r = remote([]);
  const core = getCoreHost(r);
  await setTasks(r, []);
  const t0 = task({ id: "attention", status: "failed", reason: "execution_failed", runs: [run("a", { notified: true })] });
  const t1 = task({ id: "recent", runs: [run("r", { notified: true })] });
  const t2 = task({ id: "recent-2", runs: [run("r2", { notified: true })] });
  await setTasks(r, [t0, t1, t2]);
  const go = vi.fn();
  await mount(<SchedulesPage remote={r} go={go} />);
  expect(host.querySelector(".sched-tile.is-wt")).not.toBeNull();
  expect(host.querySelector(".sched-tile.is-wt .sched-st-txt.warn")?.textContent).toBe(message("schedule.stopped"));
  expect(host.querySelector(".sched-tile.is-wt .sched-body")?.textContent).toBe(message("schedule.execution_failed"));
  expect(host.querySelector(".home-sub span")?.textContent).toBe("1 个停下了，2 个有新结果");
  expect(host.querySelectorAll(".sched-tile .tab-dot.unread")).toHaveLength(2);
  await click(message("schedule.mark_all_as_read"));
  const vmAfter = core.viewSchedules();
  expect(host.querySelector(".sched-tile.is-wt")).not.toBeNull();
  expect([...vmAfter.fresh, ...vmAfter.upcoming].filter((x) => x.hasUnread)).toHaveLength(0);
  expect(button(message("schedule.mark_all_as_read"))).toBeUndefined();
  const unread = host.querySelector<HTMLButtonElement>('.schedule-read-action[aria-label="标为未读"]')!;
  await act(async () => unread.click());
  await settle();
  expect(taskHasUnread(core, "recent")).toBe(true);
  expect(go).not.toHaveBeenCalled();
});

it("folds mobile result text at whole Markdown blocks and shows every block on expansion or wide screens", async () => {
  const media = vi.spyOn(window, "matchMedia").mockReturnValue({ matches: false } as MediaQueryList);
  const measure = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(() => new DOMRect(0, 0, 300, 80));
  const text = "第一段\n\n第二段\n\n第三段\n\n第四段";
  const t = task({ runs: [run("blocks", { notified: true, session_id: undefined, final_summary: text })] });
  const r = remote([t]);
  await mount(<ScheduleDetail remote={r} machineId="mac" id={t.id} go={() => {}} onBack={() => {}} />);
  expect(host.querySelectorAll(".schedule-result .ai > :not([hidden])")).toHaveLength(2);
  expect(host.querySelectorAll(".schedule-result .ai > [hidden]")).toHaveLength(2);
  await click(/^展开全文/);
  expect(host.querySelectorAll(".schedule-result .ai > [hidden]")).toHaveLength(0);
  expect(host.querySelectorAll(".schedule-result .ai > p")).toHaveLength(4);
  media.mockReturnValue({ matches: true } as MediaQueryList);
  await act(async () => root!.render(<ScheduleDetail key="wide" remote={r} machineId="mac" id={t.id} go={() => {}} onBack={() => {}} />));
  await settle();
  expect(host.querySelectorAll(".schedule-result .ai > [hidden]")).toHaveLength(0);
  expect(host.querySelector(".schedule-result .schedule-expand")).toBeNull();
  measure.mockRestore();
});

it.each(["one large paragraph", "| A | B |\n| --- | --- |\n| one | two |"])("retains the first oversized Markdown block: %s", async (text) => {
  vi.spyOn(window, "matchMedia").mockReturnValue({ matches: false } as MediaQueryList);
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(() => new DOMRect(0, 0, 300, 400));
  const t = task({ runs: [run("large", { notified: true, session_id: undefined, final_summary: text })] });
  const r = remote([t]);
  await mount(<ScheduleDetail remote={r} machineId="mac" id={t.id} go={() => {}} onBack={() => {}} />);
  const first = host.querySelector<HTMLElement>(".schedule-result .ai > :first-child")!;
  expect(first.hidden).toBe(false);
  expect(first.textContent).not.toBe("");
  expect(first.classList.contains("schedule-first-block-clipped")).toBe(true);
  await click(/^展开全文/);
  expect(first.hidden).toBe(false);
  expect(first.classList.contains("schedule-first-block-clipped")).toBe(false);
});

it("marks the selected wide row unread through its context menu and exits the detail", async () => {
  const t = task({ runs: [run("latest", { notified: true })] });
  const r = remote([t]);
  const core = getCoreHost(r);
  const go = vi.fn();
  vi.spyOn(window, "matchMedia").mockReturnValue({ matches: true } as MediaQueryList);
  await mount(<SchedulesPage remote={r} go={go} sidebar selected="tasks/mac/task-1" />);
  await act(async () => host.querySelector(".schedule-line")!.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true })));
  expect(document.querySelector(".schedule-menu")).not.toBeNull();
  await click(message("schedule.mark_as_unread"));
  expect(taskHasUnread(core, t.id)).toBe(true);
  expect(go).toHaveBeenCalledWith("tasks");
});

it("re-arms a cancelled one-shot from the wide row menu with a new time before submitting", async () => {
  const fixedNow = Date.UTC(2026, 10, 15, 10, 0, 0);
  const nowSpy = vi.spyOn(Date, "now").mockReturnValue(fixedNow);
  try {
    const t = task({
      status: "cancelled",
      reason: "message_cancelled",
      spec: { ...task().spec, trigger: { type: "at", at: new Date(fixedNow + 3600_000).toISOString() } },
    });
    const r = remote([t]);
    vi.spyOn(window, "matchMedia").mockReturnValue({ matches: true } as MediaQueryList);
    await mount(<SchedulesPage remote={r} go={() => {}} sidebar />);
    await act(async () => host.querySelector(".schedule-line")!.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true })));
    await click(message("schedule.resume"));
    expect(scheduleCalls(r, "update")).toHaveLength(0);
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain(message("schedule.when"));
    await click(message("common.done"));
    const updates = scheduleCalls(r, "update");
    expect(updates).toHaveLength(1);
    expect(updates[0].kind.value.expectedRevision).toBe(BigInt(t.revision));
    const spec = JSON.parse(new TextDecoder().decode(updates[0].kind.value.specJson));
    expect(spec.trigger.type).toBe("at");
  } finally {
    nowSpy.mockRestore();
  }
});

it("protects a name-only schedule draft after leaving the creation form", async () => {
  const r = remote([]);
  const core = getCoreHost(r);
  await mount(<ScheduleCreate remote={r} go={() => {}} onBack={() => {}} />);
  const name = host.querySelector<HTMLInputElement>(".schedule-name input")!;
  await input(name, "还没有提交的任务名");
  await act(async () => root!.render(<SchedulesPage remote={r} go={() => {}} />));
  await settle();
  expect(core.hasUnsavedScheduleDrafts()).toBe(true);
  await act(async () => root!.render(<ScheduleCreate remote={r} go={() => {}} onBack={() => {}} />));
  await settle();
  core.scheduleFormClose("create:new", true);
  expect(core.hasUnsavedScheduleDrafts()).toBe(false);
});

it("clears the schedule draft when explicitly discarding ScheduleCreate via Close button", async () => {
  const r = remote([]);
  const core = getCoreHost(r);
  const onBack = vi.fn();
  await mount(<ScheduleCreate remote={r} go={() => {}} onBack={onBack} />);
  const name = host.querySelector<HTMLInputElement>(".schedule-name input")!;
  await input(name, "即将放弃的任务");
  expect(core.hasUnsavedScheduleDrafts()).toBe(true);

  const closeBtn = host.querySelector<HTMLButtonElement>(`button[aria-label="${message("common.close")}"]`)!;
  await act(async () => { closeBtn.click(); });
  const discardDialog = document.querySelector('[role="alertdialog"]')!;
  expect(discardDialog).not.toBeNull();
  const confirmBtn = discardDialog.querySelector<HTMLButtonElement>(".btn.red, .ab.red, button.danger") ??
    [...discardDialog.querySelectorAll<HTMLButtonElement>("button")].at(-1)!;
  await act(async () => { confirmBtn.click(); });
  await settle();

  expect(onBack).toHaveBeenCalledTimes(1);
  expect(core.hasUnsavedScheduleDrafts()).toBe(false);

  // Re-opening ScheduleCreate starts fresh with an empty name input.
  await act(async () => root!.render(<SchedulesPage remote={r} go={() => {}} />));
  await act(async () => root!.render(<ScheduleCreate remote={r} go={() => {}} onBack={() => {}} />));
  await settle();
  expect(host.querySelector<HTMLInputElement>(".schedule-name input")!.value).toBe("");
});

it.each(["light", "dark"])("aligns the inline attention callout, compact recovery button and cards within the same capped column (%s)", async (theme) => {
  const t = task({
    status: "failed",
    reason: "relay_session_limit",
    runs: [run("failure", { notified: true, session_id: undefined, final_summary: "运行失败" })],
  });
  const r = remote([t]);
  document.documentElement.dataset.theme = theme;
  await mount(
    <div className="desk">
      <main className="dm">
        <ScheduleDetail remote={r} machineId="mac" id={t.id} go={() => {}} onBack={() => {}} />
      </main>
    </div>,
  );
  const style = document.createElement("style");
  style.textContent = styles;
  host.append(style);
  const callout = host.querySelector<HTMLElement>(".schedule-attention")!;
  const recover = host.querySelector<HTMLButtonElement>(".schedule-attention .schedule-recover-btn")!;
  const card = host.querySelector<HTMLElement>(".schedule-result")!;
  const spec = host.querySelector<HTMLElement>(".schedule-spec")!;
  const column = host.querySelector<HTMLElement>(".schedule-detail-content")!;
  expect(callout.parentElement).toBe(column);
  expect(callout.contains(recover)).toBe(true);
  expect(host.querySelector(".schedule-recovery")).toBeNull();
  expect(card.parentElement).toBe(column);
  expect(spec.parentElement).toBe(column);
  expect(callout.nextElementSibling?.classList.contains("label")).toBe(true);
  expect(callout.nextElementSibling?.nextElementSibling).toBe(card);
  const alertStyle = getComputedStyle(callout);
  const recoverStyle = getComputedStyle(recover);
  const cardStyle = getComputedStyle(card);
  const specStyle = getComputedStyle(spec);
  expect(getComputedStyle(column).maxWidth).toBe("640px");
  expect(alertStyle.marginLeft).toBe(cardStyle.marginLeft);
  expect(alertStyle.marginRight).toBe(cardStyle.marginRight);
  expect(specStyle.marginLeft).toBe(cardStyle.marginLeft);
  expect(specStyle.marginRight).toBe(cardStyle.marginRight);
  expect(alertStyle.paddingLeft).toBe(cardStyle.paddingLeft);
  expect(alertStyle.borderRadius).toBe("16px");
  expect(cardStyle.borderRadius).toBe("16px");
  expect(recoverStyle.flexGrow).toBe("0");
  expect(recoverStyle.borderRadius).toBe("17px");
  expect(alertStyle.backgroundColor).not.toBe(getComputedStyle(column.parentElement!).backgroundColor);
  expect(alertStyle.fontSize).toBe("14px");
  expect(callout.querySelector(".ban-ic.is-wt")).not.toBeNull();
  delete document.documentElement.dataset.theme;
});

it("opens a running task's conversation, and its settings only when there is none yet", async () => {
  const active = (session_id?: string) => run("now", { status: "running", ended_at: undefined, notified: false, session_id });
  const r = remote([]);
  await setTasks(r, [task({ id: "t-run", runs: [], active_run: active("s-now") })]);
  const go = vi.fn(), open = vi.spyOn(getCoreHost(r), "scheduleDetailOpenRun");
  await mount(<SchedulesPage remote={r} go={go} />);
  const row = () => host.querySelector<HTMLButtonElement>(".sched-tile.is-on")!;
  expect(row()).not.toBeNull();
  await act(async () => row().click());
  expect(open).toHaveBeenCalledWith("mac", "t-run", "now");
  open.mockClear();
  await setTasks(r, [task({ id: "t-run", runs: [], active_run: active() })]);
  await act(async () => row().click());
  expect(open).not.toHaveBeenCalled();
  expect(go).toHaveBeenLastCalledWith("tasks/mac/t-run");
});

it("keeps wide sidebar rows compact and deduplicated without redundant banners, scope filter or 1-item fold buttons", async () => {
  const stopped = task({
    id: "t-stop",
    status: "failed",
    reason: "background_timeout",
    spec: { ...task().spec, title: "早盘巡检", trigger: { type: "interval", interval_seconds: 600 } },
    runs: Array.from({ length: 7 }, (_, i) =>
      run(`r${i}`, { notified: true, started_at: new Date(1792828800000 + i * 600000).toISOString() }),
    ),
  });
  const oncePending = task({
    id: "t-once",
    spec: {
      ...task().spec,
      title: "核查微信配置",
      message: Array.from({ length: 6 }, (_, i) => `步骤 ${i + 1}`).join("\n"),
      trigger: { type: "at", at: "2027-12-23T06:40:00Z" },
    },
    next_run_at: "2027-12-23T06:40:00Z",
    runs: [],
  });
  const dailyZoned = task({
    id: "t-daily",
    spec: {
      ...task().spec,
      title: "每日简报",
      trigger: { type: "calendar", time: "08:00", timezone: "Asia/Shanghai" },
    },
    runs: [run("d1", { notified: false, final_summary: "一切正常" })],
  });
  const origResolved = Intl.DateTimeFormat.prototype.resolvedOptions;
  vi.spyOn(Intl.DateTimeFormat.prototype, "resolvedOptions").mockImplementation(function (this: Intl.DateTimeFormat) {
    return { ...origResolved.call(this), timeZone: "America/Los_Angeles" };
  });
  const r = remote([stopped, oncePending, dailyZoned]);
  await mount(<Sidebar remote={r} active="tasks" selectedTask="tasks/mac/t-stop" go={() => {}} />);

  // Wide sidebar hides non-functional scope filter and giant stopped headline/card.
  expect(host.querySelector(".side-top .scp")).toBeNull();
  expect(host.querySelector(".side-top .side-title")?.textContent).toBe(message("home.schedules_tab"));
  expect(host.querySelector(".side .whl")).toBeNull();
  expect([...host.querySelectorAll(".side .sec")].map((x) => x.textContent)).toEqual([message("schedule.up_next")]);

  const rows = [...host.querySelectorAll<HTMLElement>(".side .sess.schedule-line")];
  expect(rows).toHaveLength(3);
  // The daemon's reason code reads as a sentence, and a stopped task is not dimmed like a paused one.
  const stopRow = rows.find((el) => el.textContent?.includes("早盘巡检"))!;
  expect(stopRow.classList.contains("paused")).toBe(false);
  expect(stopRow.querySelector(".pv")?.textContent).toBe(`${message("schedule.stopped")} · ${message("schedule.background_timeout_compact")}`);
  // A task that has not run says its time once, on the right.
  const onceRow = rows.find((el) => el.textContent?.includes("核查微信配置"))!;
  expect(onceRow.querySelector(".row1 > span")?.textContent).toMatch(/\d/);
  expect(onceRow.querySelector(".pv")?.textContent).toBe(message("schedule.opens_new_conversation"));

  // Detail for stopped task with 6 earlier runs: shows stopped lead + cadence + machine in subtitle and all 6 earlier runs without "查看全部 6 次".
  await act(async () => root!.render(<ScheduleDetail remote={r} machineId="mac" id="t-stop" go={() => {}} onBack={() => {}} />));
  await settle();
  expect(host.querySelector(".navbar .title > span")?.textContent).toBe(`${message("schedule.stopped")} · 每 10 分钟 · MacBook`);
  expect(host.querySelectorAll(".schedule-run")).toHaveLength(6);
  expect(host.querySelector(".schedule-runs .schedule-more")).toBeNull();

  // Detail for 6-line prompt (<= 7-line hysteresis) & one-shot schedule: shows full prompt with no expand button and deduplicated one-shot subtitle.
  await act(async () => root!.render(<ScheduleDetail remote={r} machineId="mac" id="t-once" go={() => {}} onBack={() => {}} />));
  await settle();
  expect(host.querySelector(".navbar .title > span")?.textContent).not.toContain("下次");
  expect(host.querySelector(".schedule-prompt-card .schedule-expand")).toBeNull();
  expect(host.querySelector(".schedule-none")?.textContent).toContain(message("schedule.has_not_run_yet"));

  // Detail for zoned daily task still displays full timezone in specification row.
  await act(async () => root!.render(<ScheduleDetail remote={r} machineId="mac" id="t-daily" go={() => {}} onBack={() => {}} />));
  await settle();
  expect(host.querySelector(".schedule-spec")?.textContent).toContain("北京时间");

  // Wide 0-task empty state omits duplicate empty text in the narrow sidebar.
  await setTasks(r, []);
  await act(async () => root!.render(<Sidebar remote={r} active="tasks" go={() => {}} />));
  await settle();
  expect(host.querySelector(".side .schedule-list .home-note")).toBeNull();
});

it.each(["offline", "list-error"])("shows the latest cached result without reading it or showing entry dots (%s)", async (mode) => {
  const t = task({
    runs: [
      run("cached", {
        notified: true,
        session_id: "s-idle",
        notification_source: "agent",
        notification_text: "缓存结论",
        final_summary: "缓存正文",
      }),
    ],
  });
  const r = remote([], { cached: [t], listError: true });
  const core = getCoreHost(r);
  localStorage.setItem("ra-schedule-seen:" + JSON.stringify([r.account.server, r.account.deviceId, "mac"]), "[]");
  const prev = (r as unknown as { evs: Map<string, ReturnType<typeof create<typeof EventSchema>>[]> }).evs.get("s-idle") ?? [];
  const baseSeq = BigInt(prev.length);
  const evs = [
    ...prev,
    create(EventSchema, {
      seq: baseSeq + 1n,
      sessionId: "s-idle",
      origin: create(OriginSchema, { scheduledTaskId: "task-1", scheduledRunId: "cached" }),
      kind: { case: "userMessage", value: { text: "定时检查" } },
    }),
    create(EventSchema, {
      seq: baseSeq + 2n,
      sessionId: "s-idle",
      kind: { case: "agentMessage", value: { phase: "final_answer", text: "缓存的完整回复" } },
    }),
  ];
  (r as unknown as { evs: Map<string, typeof evs> }).evs.set("s-idle", evs);
  (r as unknown as { demoSessions: Map<string, { lastSeq: bigint }> }).demoSessions.get("s-idle")!.lastSeq = baseSeq + 2n;
  r.syncDemoToCore();
  if (mode === "offline") {
    patchSyncState(r, {
      conn: "offline",
      machines: new Map([...demoMachines(r)].map(([id, m]) => [id, id === "mac" ? { ...m, online: false } : m])),
    });
  } else {
    core.scheduleRefresh("mac");
  }
  await settle();
  await mount(<ScheduleDetail remote={r} machineId="mac" id={t.id} go={() => {}} onBack={() => {}} />);
  expect(core.viewScheduleDetail("mac", t.id)).toBeTruthy();
  expect(host.querySelector(".schedule-result h4")?.textContent).toBe("缓存结论");
  expect(host.querySelector(".schedule-result .ai")?.textContent).toBe("缓存的完整回复");
  expect(host.querySelector(".schedule-unread-dot")).toBeNull();
  expect(core.viewScheduleDetail("mac", t.id).resultCard?.unreadOnEntry).toBe(false);
});

it("passes open menu actions directly to CoreHost even if snapshot advanced while menu was open", async () => {
  const old = run("old", { notified: true, session_id: undefined, ended_at: "2026-11-01T08:00:00Z" });
  const next = run("next", { notified: true, session_id: undefined, ended_at: "2026-11-01T09:00:00Z" });
  const before = task({ runs: [old] });
  const current = { ...before, runs: [old, next] };
  const r = remote([before]);
  const core = getCoreHost(r);
  const go = vi.fn();
  await mount(<ScheduleDetail remote={r} machineId="mac" id={before.id} go={go} onBack={() => {}} />);
  await act(async () => host.querySelector<HTMLButtonElement>('[aria-label="更多"]')!.click());
  const control = [...document.querySelectorAll<HTMLButtonElement>(".schedule-menu .mi")].find(
    (b) => b.textContent === message("schedule.mark_as_unread"),
  )!;
  await setTasks(r, [current]);
  await act(async () => control.click());
  await settle();
  expect(taskHasUnread(core, before.id)).toBe(true);
  expect(go).toHaveBeenCalledWith("tasks");
});

it("renders machine errors, unsupported notice, and offline notice inside wide schedule sidebar .home-banners", async () => {
  const { SchedulesListView } = await import("./Schedules");
  const { SchedulesViewModelSchema, ScheduleMachineErrorViewSchema } = await import("../gen/remoteagent/core/v1/schedules_view_pb");
  const { TextSchema } = await import("../gen/remoteagent/core/v1/text_pb");
  const onRetryMachine = vi.fn();
  const vm = create(SchedulesViewModelSchema, {
    anyMachineSupported: false,
    unsupportedNotice: create(TextSchema, { literal: "请升级电脑上的 daemon" }),
    offlineNotice: create(TextSchema, { literal: "当前离线，显示缓存任务" }),
    machineErrors: [
      create(ScheduleMachineErrorViewSchema, {
        machineId: "mac",
        canRetry: true,
        error: create(TextSchema, { literal: "MacBook 读取定时失败" }),
      }),
    ],
  });
  await mount(
    <SchedulesListView
      vm={vm}
      sidebar
      actions={{
        onSelectTask: vi.fn(),
        onOpenRun: vi.fn(),
        onMarkAllRead: vi.fn(),
        onMarkRead: vi.fn(),
        onMarkUnread: vi.fn(),
        onOperate: vi.fn(),
        onRetryMachine,
      }}
    />,
  );
  const bannerBox = host.querySelector(".schedule-sidebar .home-banners")!;
  expect(bannerBox).not.toBeNull();
  expect(bannerBox.textContent).toContain("MacBook 读取定时失败");
  expect(bannerBox.textContent).toContain("请升级电脑上的 daemon");
  expect(bannerBox.textContent).toContain("当前离线，显示缓存任务");
  const retryBtn = bannerBox.querySelector<HTMLButtonElement>(".banner button")!;
  expect(retryBtn).not.toBeNull();
  await act(async () => retryBtn.click());
  expect(onRetryMachine).toHaveBeenCalledWith("mac");
});

it("draws running tasks on an offline computer as translucent disconnected tiles and gray sidebar icons and never lifts empty-menu tiles", async () => {
  const activeRun = run("run-off", { status: "running", ended_at: undefined, notified: false, session_id: "s-idle", started_at: "2026-12-23T06:05:00Z" });
  const runningTask = task({ id: "t-disc-run", spec: { ...task().spec, title: "离线巡检" }, runs: [], active_run: activeRun });
  const r = remote([runningTask], { cached: [runningTask] });

  // While online: renders white active tile (.is-on).
  await mount(<SchedulesPage remote={r} go={() => {}} />);
  expect(host.querySelector(".sched-tile.is-on")).not.toBeNull();
  expect(host.querySelector(".sched-tile.is-disc")).toBeNull();

  // Machine goes offline: Core emits SCHEDULE_TILE_KIND_DISCONNECTED + ScheduleTaskItemView.disconnected = true.
  await act(async () => {
    patchSyncState(r, {
      conn: "online",
      machines: new Map([...demoMachines(r)].map(([id, m]) => [id, id === "mac" ? { ...m, online: false } : m])),
    });
  });
  await settle();

  const discTile = host.querySelector<HTMLButtonElement>(".sched-tile.is-disc")!;
  expect(discTile).not.toBeNull();
  expect(host.querySelector(".sched-tile.is-on")).toBeNull();
  expect(discTile.querySelector(".sched-st-txt")?.textContent).toBe(message("list_state.unlinked"));
  expect(discTile.querySelector(".sched-time")?.textContent).toContain("开始");
  expect(discTile.getAttribute("aria-label")).toContain(message("list_state.unlinked"));

  // Wide sidebar row also uses .sr-ic.is-disc (not .is-on) and shows 未连接 on second line.
  await act(async () => root!.render(<Sidebar remote={r} active="tasks" go={() => {}} />));
  await settle();
  const sideRow = [...host.querySelectorAll<HTMLElement>(".side .sess.schedule-line")].find((el) =>
    el.textContent?.includes("离线巡检"),
  )!;
  expect(sideRow).toBeTruthy();
  const srIc = sideRow.querySelector<HTMLElement>(".sr-ic")!;
  expect(srIc.classList.contains("is-disc")).toBe(true);
  expect(srIc.classList.contains("is-on")).toBe(false);
  expect(srIc.getAttribute("aria-label")).toBe(message("list_state.unlinked"));
  expect(sideRow.querySelector(".pv")?.textContent).toContain(message("list_state.unlinked"));

  // Empty menuItems on a schedule tile never lifts (.is-lifted) or opens ScheduleMenu on contextmenu / long-press.
  const { SchedulesListView } = await import("./Schedules");
  const { SchedulesViewModelSchema, ScheduleTileKind, ScheduleTileSpan, ScheduleTileViewSchema } = await import(
    "../gen/remoteagent/core/v1/schedules_view_pb"
  );
  const emptyMenuVm = create(SchedulesViewModelSchema, {
    tiles: [
      create(ScheduleTileViewSchema, {
        machineId: "mac",
        taskId: "t-nomenu",
        title: "无菜单磁贴",
        kind: ScheduleTileKind.DISCONNECTED,
        span: ScheduleTileSpan.FULL,
        statusText: create(TextSchema, { key: "list_state.unlinked" }),
      }),
    ],
  });
  await act(async () =>
    root!.render(
      <SchedulesListView
        vm={emptyMenuVm}
        actions={{
          onSelectTask: vi.fn(),
          onOpenRun: vi.fn(),
          onMarkAllRead: vi.fn(),
          onMarkRead: vi.fn(),
          onMarkUnread: vi.fn(),
          onOperate: vi.fn(),
          onRetryMachine: vi.fn(),
        }}
      />,
    ),
  );
  const noMenuTile = host.querySelector<HTMLButtonElement>(".sched-tile.is-disc")!;
  const ctxEv = new MouseEvent("contextmenu", { bubbles: true, cancelable: true });
  await act(async () => { noMenuTile.dispatchEvent(ctxEv); });
  expect(ctxEv.defaultPrevented).toBe(false);
  expect(noMenuTile.classList.contains("is-lifted")).toBe(false);
  expect(document.querySelector(".schedule-menu")).toBeNull();
  expect(document.querySelector(".tile-pop")).toBeNull();

  // A schedule tile with menu items opens the in-place lifted TilePopoverMenu (without a menu title/subtitle) and triggers delete confirmation.
  const { ScheduleMenuItemViewSchema, ScheduleTaskActionsViewSchema } = await import(
    "../gen/remoteagent/core/v1/schedules_view_pb"
  );
  const onOperate = vi.fn();
  const withMenuVm = create(SchedulesViewModelSchema, {
    tiles: [
      create(ScheduleTileViewSchema, {
        machineId: "mac",
        taskId: "t-menu",
        title: "整理收藏文章",
        kind: ScheduleTileKind.UPCOMING,
        span: ScheduleTileSpan.HALF,
        statusText: create(TextSchema, { literal: "已暂停" }),
        actions: create(ScheduleTaskActionsViewSchema, {
          menuItems: [
            create(ScheduleMenuItemViewSchema, { kind: 1, group: 0, enabled: true, label: create(TextSchema, { key: "schedule.run_once_now" }) }),
            create(ScheduleMenuItemViewSchema, { kind: 3, group: 0, enabled: true, label: create(TextSchema, { literal: "恢复" }) }),
            create(ScheduleMenuItemViewSchema, { kind: 6, group: 1, enabled: true, label: create(TextSchema, { key: "schedule.delete_task" }) }),
          ],
        }),
      }),
    ],
  });
  await act(async () =>
    root!.render(
      <SchedulesListView
        vm={withMenuVm}
        actions={{
          onSelectTask: vi.fn(),
          onOpenRun: vi.fn(),
          onMarkAllRead: vi.fn(),
          onMarkRead: vi.fn(),
          onMarkUnread: vi.fn(),
          onOperate,
          onRetryMachine: vi.fn(),
        }}
      />,
    ),
  );
  const menuTile = host.querySelector<HTMLButtonElement>(".sched-tile")!;
  await act(async () => { menuTile.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true })); });
  expect(document.querySelector(".tile-lift-slot .sched-tile.is-lifted")).not.toBeNull();
  const pop = document.querySelector<HTMLElement>(".tile-pop")!;
  expect(pop).not.toBeNull();
  expect(pop.querySelector(".menu-info")).toBeNull();
  expect(pop.querySelectorAll("svg.ic").length).toBe(3);
  await act(async () => { pop.querySelector<HTMLButtonElement>(".tile-pop-mi.danger")!.click(); });
  expect(document.querySelector('[role="alertdialog"]')).not.toBeNull();
});

it("reactively updates DraftImageViewer and ScheduleResultCard when viewport crosses 900px breakpoint", async () => {
  const { DraftImageViewer } = await import("./Images");
  const { AttachmentDraftItemViewSchema, DraftImageViewerViewSchema } = await import(
    "../gen/remoteagent/core/v1/attachments_pb"
  );
  const { ScheduleResultCardViewSchema } = await import("../gen/remoteagent/core/v1/schedules_view_pb");
  const { ScheduleResultCard } = await import("./Schedules");

  let wide = false;
  const listeners = new Set<() => void>();
  vi.spyOn(window, "matchMedia").mockImplementation((query) => ({
    get matches() { return query === "(min-width: 900px)" ? wide : false; },
    media: query,
    addEventListener: (_e: string, fn: () => void) => { listeners.add(fn); },
    removeEventListener: (_e: string, fn: () => void) => { listeners.delete(fn); },
  }) as unknown as MediaQueryList);

  const viewer = create(DraftImageViewerViewSchema, {
    open: true,
    totalCount: 1,
    currentIndex: 0,
    currentImage: create(AttachmentDraftItemViewSchema, { itemId: "d1" }),
  });
  const card = create(ScheduleResultCardViewSchema, {
    hasResult: true,
    markdownBody: "Line 1\n\nLine 2",
  });
  const rectSpy = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
    return { height: this.tagName === "P" ? 150 : 0 } as DOMRect;
  });
  try {
    await mount(
      <div>
        <DraftImageViewer viewer={viewer} onClose={() => undefined} />
        <ScheduleResultCard card={card} onOpenSession={() => undefined} />
      </div>,
    );
    expect(host.querySelector(".viewer")).not.toBeNull();
    expect(host.querySelector(".lightbox")).toBeNull();
    expect(host.querySelector(".schedule-expand")).not.toBeNull();

    // Cross into wide viewport -> DraftImageViewer switches to lightbox and ScheduleResultCard hides expand button.
    await act(async () => {
      wide = true;
      for (const fn of listeners) fn();
    });
    expect(host.querySelector(".lightbox")).not.toBeNull();
    expect(host.querySelector(".viewer")).toBeNull();
    expect(host.querySelector(".schedule-expand")).toBeNull();
  } finally {
    rectSpy.mockRestore();
  }
});
