import { t as message } from "../i18n";
// @vitest-environment happy-dom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import {
  AttachmentItemKind,
  OutboxAttachmentSummarySchema,
} from "../gen/remoteagent/core/v1/attachments_pb";
import {
  SessionComposerViewSchema,
  SessionPendingTrayViewSchema,
  SessionTrayGroupKind,
  SessionTrayGroupViewSchema,
  SessionTrayItemViewSchema,
  SessionTrayTone,
} from "../gen/remoteagent/core/v1/session_view_pb";
import { RunningSendPreference } from "../gen/remoteagent/core/v1/settings_view_pb";
import { TextSchema } from "../gen/remoteagent/core/v1/text_pb";
import { InputStatus, SendMode } from "../gen/remoteagent/v1/event_pb";
import { getCoreHost, sessionDraftScope } from "../core/host";
import { DemoRemote } from "../dev/demo";
import { Composer } from "./Composer";
import { PendingTray } from "./Queue";
import { SessionPage } from "./Session";
import { Settings } from "./Settings";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;
let host: HTMLElement;
const remotes: DemoRemote[] = [];

afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = undefined;
  for (const r of remotes.splice(0)) r.dispose();
  localStorage.clear();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

function render(node: React.ReactNode) {
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  act(() => root!.render(node));
}

async function mountAsync(node: React.ReactNode) {
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  await act(async () => root!.render(node));
}

it("renders Form A in-stream bubbles, hairline dividers, and explicit monochrome actions", () => {
  const onCancelItem = vi.fn();
  const onIgnoreItem = vi.fn();
  const onPromoteItem = vi.fn();
  const onRestoreItem = vi.fn();
  const onRetryItem = vi.fn();
  const onResumeItem = vi.fn();
  const onCancelAllPaused = vi.fn();

  const steer = create(SessionTrayItemViewSchema, {
    requestId: "m1",
    group: SessionTrayGroupKind.STEER,
    tone: SessionTrayTone.NEUTRAL,
    showSpinner: true,
    statusText: create(TextSchema, { key: "queue.status_steer" }),
    text: "运行中插一句",
    bodyText: create(TextSchema, { literal: "运行中插一句" }),
    mode: SendMode.STEER,
    canCancel: true,
    canRestore: true,
    serverBacked: true,
  });
  const steerBlocked = create(SessionTrayItemViewSchema, {
    requestId: "m1b",
    group: SessionTrayGroupKind.STEER,
    tone: SessionTrayTone.NEUTRAL,
    showSpinner: false,
    statusText: create(TextSchema, { key: "queue.wait_terminal_draft" }),
    text: "等终端清空",
    bodyText: create(TextSchema, { literal: "等终端清空" }),
    mode: SendMode.STEER,
    canCancel: true,
    canRestore: false,
    serverBacked: true,
  });
  const queued = create(SessionTrayItemViewSchema, {
    requestId: "m2",
    group: SessionTrayGroupKind.QUEUE,
    tone: SessionTrayTone.NEUTRAL,
    queueNumber: 1,
    text: "排队消息",
    bodyText: create(TextSchema, { literal: "排队消息" }),
    mode: SendMode.QUEUE,
    canCancel: true,
    canPromote: true,
    canRestore: true,
    serverBacked: true,
    localAttachments: [
      create(OutboxAttachmentSummarySchema, {
        itemId: "f1",
        kind: AttachmentItemKind.FILE,
        displayName: "spec.md",
      }),
    ],
  });
  const queuedImageWait = create(SessionTrayItemViewSchema, {
    requestId: "m2img",
    group: SessionTrayGroupKind.QUEUE,
    tone: SessionTrayTone.NEUTRAL,
    queueNumber: 2,
    imagesWaitIdle: true,
    statusText: create(TextSchema, { key: "queue.status_image_wait_idle" }),
    text: "带图排着",
    bodyText: create(TextSchema, { literal: "带图排着" }),
    mode: SendMode.QUEUE,
    canCancel: true,
    canPromote: false,
    canRestore: true,
    serverBacked: true,
  });
  const paused1 = create(SessionTrayItemViewSchema, {
    requestId: "m3",
    group: SessionTrayGroupKind.PAUSED,
    tone: SessionTrayTone.NEUTRAL,
    text: "Paused message",
    bodyText: create(TextSchema, { literal: "Paused message" }),
    mode: SendMode.QUEUE,
    canCancel: true,
    canResume: true,
    canRestore: true,
    serverBacked: true,
  });

  const tray = create(SessionPendingTrayViewSchema, {
    totalCount: 5,
    orderedItems: [steer, steerBlocked, queued, queuedImageWait, paused1],
    groups: [
      create(SessionTrayGroupViewSchema, {
        kind: SessionTrayGroupKind.STEER,
        tone: SessionTrayTone.NEUTRAL,
        title: create(TextSchema, { key: "queue.group_steer" }),
        totalCount: 2,
        items: [steer, steerBlocked],
      }),
      create(SessionTrayGroupViewSchema, {
        kind: SessionTrayGroupKind.QUEUE,
        tone: SessionTrayTone.NEUTRAL,
        title: create(TextSchema, { key: "queue.group_queue" }),
        totalCount: 2,
        items: [queued, queuedImageWait],
      }),
      create(SessionTrayGroupViewSchema, {
        kind: SessionTrayGroupKind.PAUSED,
        tone: SessionTrayTone.NEUTRAL,
        title: create(TextSchema, { key: "queue.group_paused" }),
        totalCount: 1,
        canCancelAll: true,
        items: [paused1],
      }),
    ],
  });

  render(
    <PendingTray
      tray={tray}
      onCancelItem={onCancelItem}
      onIgnoreItem={onIgnoreItem}
      onPromoteItem={onPromoteItem}
      onRestoreItem={onRestoreItem}
      onRetryItem={onRetryItem}
      onResumeItem={onResumeItem}
      onCancelAllPaused={onCancelAllPaused}
    />,
  );

  const items = [...host.querySelectorAll<HTMLElement>(".pstream-item")];
  expect(items).toHaveLength(5);
  expect(host.querySelector(".ptray-undo")).toBeNull();

  // Steer head pulses; blocked steer uses static dot and hides Edit when canRestore=false
  expect(items[0].querySelector(".pdot.pulse")).toBeTruthy();
  expect(items[0].textContent).toContain(message("queue.status_steer"));
  expect(items[1].querySelector(".pdot.pulse")).toBeNull();
  expect(items[1].querySelector(".pdot")).toBeTruthy();
  expect(items[1].textContent).toContain(message("queue.wait_terminal_draft"));
  expect([...items[1].querySelectorAll("button")].some((b) => b.textContent?.includes(message("queue.edit")))).toBe(false);

  // Queue divider + inline file chip + direct 立即插入 / 编辑 / 删除 buttons (no expand needed)
  const rules = [...host.querySelectorAll(".stream-rule")];
  expect(rules.map((r) => r.textContent)).toContain(message("queue.divider_after_turn"));
  expect(items[2].querySelector(".pstream-file")?.textContent).toContain("spec.md");
  const promoteBtn = [...items[2].querySelectorAll<HTMLButtonElement>("button")].find(
    (b) => b.textContent === message("queue.send_now"),
  )!;
  act(() => promoteBtn.click());
  expect(onPromoteItem).toHaveBeenCalledWith("m2");

  const editBtn = [...items[2].querySelectorAll<HTMLButtonElement>("button")].find(
    (b) => b.textContent?.includes(message("queue.edit")),
  )!;
  act(() => editBtn.click());
  expect(onRestoreItem).toHaveBeenCalledWith("m2");

  // Image-wait-idle queued item hides 立即插入 and shows quiet status text without dot
  expect(items[3].textContent).toContain(message("queue.status_image_wait_idle"));
  expect(items[3].querySelector(".pdot")).toBeNull();
  expect([...items[3].querySelectorAll("button")].some((b) => b.textContent === message("queue.send_now"))).toBe(false);

  // Paused item: 发送 + 全部删除 on divider + 删除
  const sendBtn = [...items[4].querySelectorAll<HTMLButtonElement>("button")].find(
    (b) => b.textContent === message("composer.send"),
  )!;
  act(() => sendBtn.click());
  expect(onResumeItem).toHaveBeenCalledWith("m3");

  const deleteAllBtn = [...host.querySelectorAll<HTMLButtonElement>(".stream-rule button")].find(
    (b) => b.textContent === message("queue.cancel_all"),
  )!;
  act(() => deleteAllBtn.click());
  expect(onCancelAllPaused).toHaveBeenCalledTimes(1);

  const deleteBtn = [...items[0].querySelectorAll<HTMLButtonElement>("button")].find(
    (b) => b.textContent === message("queue.delete"),
  )!;
  act(() => deleteBtn.click());
  expect(onCancelItem).toHaveBeenCalledWith("m1");
});

it("renders failed and unsure bubbles with distinct actions and hides Edit on non-crash unsure", () => {
  const onRetryItem = vi.fn();
  const onIgnoreItem = vi.fn();
  const onRestoreItem = vi.fn();
  const onTerminal = vi.fn();

  const failed = create(SessionTrayItemViewSchema, {
    requestId: "req-fail",
    slotKey: "send:s-qr:req-fail",
    text: "failed text",
    bodyText: create(TextSchema, { literal: "failed text" }),
    statusText: create(TextSchema, { key: "queue.group_failed" }),
    group: SessionTrayGroupKind.FAILED,
    tone: SessionTrayTone.RED,
    mode: SendMode.STEER,
    canRetry: true,
    canRestore: true,
    canCancel: true,
    reasonText: create(TextSchema, { literal: "disconnected" }),
  });
  const unsure = create(SessionTrayItemViewSchema, {
    requestId: "req-unk",
    slotKey: "send:s-qr:req-unk",
    text: "unknown text",
    bodyText: create(TextSchema, { literal: "unknown text" }),
    statusText: create(TextSchema, { key: "queue.group_unsure" }),
    group: SessionTrayGroupKind.UNSURE,
    tone: SessionTrayTone.ORANGE,
    mode: SendMode.QUEUE,
    canOpenTerminal: true,
    canIgnore: true,
    canRestore: true,
    restoredFromCrash: false,
    reasonText: create(TextSchema, { literal: "unknown" }),
  });
  const unsureCrash = create(SessionTrayItemViewSchema, {
    requestId: "req-crash",
    slotKey: "send:s-qr:req-crash",
    text: "crash text",
    bodyText: create(TextSchema, { literal: "crash text" }),
    statusText: create(TextSchema, { key: "queue.group_unsure" }),
    group: SessionTrayGroupKind.UNSURE,
    tone: SessionTrayTone.ORANGE,
    mode: SendMode.QUEUE,
    canOpenTerminal: true,
    canIgnore: true,
    canRestore: true,
    restoredFromCrash: true,
    reasonText: create(TextSchema, { literal: "restarted" }),
  });

  const tray = create(SessionPendingTrayViewSchema, {
    totalCount: 3,
    failedCount: 3,
    orderedItems: [failed, unsure, unsureCrash],
    groups: [
      create(SessionTrayGroupViewSchema, {
        kind: SessionTrayGroupKind.FAILED,
        tone: SessionTrayTone.RED,
        totalCount: 1,
        items: [failed],
      }),
      create(SessionTrayGroupViewSchema, {
        kind: SessionTrayGroupKind.UNSURE,
        tone: SessionTrayTone.ORANGE,
        totalCount: 2,
        items: [unsure, unsureCrash],
      }),
    ],
  });

  render(
    <PendingTray
      tray={tray}
      onTerminal={onTerminal}
      onCancelItem={vi.fn()}
      onIgnoreItem={onIgnoreItem}
      onPromoteItem={vi.fn()}
      onRestoreItem={onRestoreItem}
      onRetryItem={onRetryItem}
      onResumeItem={vi.fn()}
      onCancelAllPaused={vi.fn()}
    />,
  );

  const items = [...host.querySelectorAll<HTMLElement>(".pstream-item")];
  expect(items[0].querySelector(".pstream-st.err")?.textContent).toContain("disconnected");
  expect(items[1].querySelector(".pstream-st.warn")?.textContent).toContain("unknown");

  // Unsure has 去终端 & 忽略, NEVER 删除, and hides 编辑 unless restoredFromCrash
  expect([...items[1].querySelectorAll("button")].some((b) => b.textContent === message("queue.delete"))).toBe(false);
  expect([...items[1].querySelectorAll("button")].some((b) => b.textContent?.includes(message("queue.edit")))).toBe(false);
  expect([...items[2].querySelectorAll("button")].some((b) => b.textContent?.includes(message("queue.edit")))).toBe(true);

  act(() => [...items[0].querySelectorAll("button")].find((b) => b.textContent === message("common.retry"))!.click());
  expect(onRetryItem).toHaveBeenCalledWith("req-fail");
  act(() => [...items[1].querySelectorAll("button")].find((b) => b.textContent === message("session.go_terminal"))!.click());
  expect(onTerminal).toHaveBeenCalledTimes(1);
  act(() => [...items[1].querySelectorAll("button")].find((b) => b.textContent === message("queue.ignore"))!.click());
  expect(onIgnoreItem).toHaveBeenCalledWith("req-unk");
  act(() => [...items[2].querySelectorAll("button")].find((b) => b.textContent?.includes(message("queue.edit")))!.click());
  expect(onRestoreItem).toHaveBeenCalledWith("req-crash");
});

it("supports Composer long-press alternate popover, ArrowUp quick edit, and imagesWaitIdle note", () => {
  vi.useFakeTimers();
  const onSend = vi.fn();
  const onEditLatest = vi.fn();
  const ref = { current: null as HTMLTextAreaElement | null };

  // Empty composer: ArrowUp triggers onEditLatest
  render(
    <Composer
      ref={ref}
      draft=""
      onDraft={() => undefined}
      onSend={onSend}
      onInterrupt={() => undefined}
      onEditLatest={onEditLatest}
      composer={create(SessionComposerViewSchema, {
        enabled: true,
        canSend: false,
        hasActiveTurn: true,
        interruptVisible: true,
        canInterrupt: true,
        defaultSendMode: SendMode.STEER,
        alternateSendMode: SendMode.QUEUE,
      })}
    />,
  );
  const ta = host.querySelector<HTMLTextAreaElement>("textarea.draft")!;
  act(() => {
    ta.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowUp", bubbles: true, cancelable: true }));
  });
  expect(onEditLatest).toHaveBeenCalledTimes(1);

  // Non-empty draft: long-press ↑ opens alternate-mode popover
  act(() => {
    root!.render(
      <Composer
        ref={ref}
        draft="follow up"
        onDraft={() => undefined}
        onSend={onSend}
        onInterrupt={() => undefined}
        onEditLatest={onEditLatest}
        composer={create(SessionComposerViewSchema, {
          enabled: true,
          canSend: true,
          hasActiveTurn: true,
          defaultSendMode: SendMode.QUEUE,
          alternateSendMode: SendMode.STEER,
        })}
      />,
    );
  });
  const sendBtn = host.querySelector<HTMLButtonElement>("button.snd")!;
  act(() => {
    sendBtn.dispatchEvent(new PointerEvent("pointerdown", { button: 0, clientX: 10, clientY: 10, bubbles: true }));
    vi.advanceTimersByTime(450);
  });
  const menuBtn = host.querySelector<HTMLButtonElement>(".alt-send-menu button")!;
  expect(menuBtn.textContent).toContain(message("composer.alt_steer"));
  act(() => menuBtn.click());
  expect(onSend).toHaveBeenCalledWith("follow up", SendMode.STEER);

  // imagesWaitIdle note shown and alternate popover suppressed when alternateSendMode is UNSPECIFIED
  act(() => {
    root!.render(
      <Composer
        ref={ref}
        draft="with pic"
        onDraft={() => undefined}
        onSend={onSend}
        onInterrupt={() => undefined}
        composer={create(SessionComposerViewSchema, {
          enabled: true,
          canSend: true,
          hasActiveTurn: true,
          defaultSendMode: SendMode.QUEUE,
          alternateSendMode: SendMode.UNSPECIFIED,
          imagesWaitIdle: true,
          imagesWaitIdleText: create(TextSchema, { key: "composer.images_wait_idle_note" }),
        })}
      />,
    );
  });
  expect(host.querySelector(".draft-wait-note")?.textContent).toBe(message("composer.images_wait_idle_note"));
  const imgSendBtn = host.querySelector<HTMLButtonElement>("button.snd")!;
  act(() => {
    imgSendBtn.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true }));
  });
  expect(host.querySelector(".alt-send-menu")).toBeNull();
});

it("shows 3-button draft-conflict dialog on Edit when composer is non-empty and handles merge/replace/cancel", async () => {
  const r = DemoRemote.create(new URLSearchParams());
  remotes.push(r);
  r.start();
  r.command = async (sid, cmd) => {
    if (cmd?.case === "cancelInput") {
      const evs = (r as unknown as { evs: Map<string, unknown[]> }).evs.get(sid) ?? [];
      evs.push({
        seq: BigInt(evs.length + 1),
        kind: { case: "inputState", value: { requestId: cmd.value.requestId, status: InputStatus.CANCELED } },
      });
    }
    return {} as never;
  };
  await mountAsync(<SessionPage remote={r} sessionId="s-multi" onBack={() => undefined} wide={false} />);

  const core = getCoreHost(r);
  const scope = sessionDraftScope("s-multi");
  const ta = host.querySelector<HTMLTextAreaElement>("textarea.draft")!;

  // Put text in composer -> clicking Edit opens conflict dialog
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(ta, "current draft");
    ta.dispatchEvent(new Event("input", { bubbles: true }));
  });

  const firstItem = host.querySelector<HTMLElement>(".pstream-item")!;
  const editBtn = [...firstItem.querySelectorAll<HTMLButtonElement>("button")].find(
    (b) => b.textContent?.includes(message("queue.edit")),
  )!;
  await act(async () => editBtn.click());

  const dialog = document.querySelector<HTMLElement>(".dialog")!;
  expect(dialog).toBeTruthy();
  expect(dialog.textContent).toContain(message("queue.edit_conflict_title"));

  // Cancel keeps draft untouched
  const cancelBtn = [...dialog.querySelectorAll<HTMLButtonElement>("button")].find(
    (b) => b.textContent === message("common.cancel"),
  )!;
  await act(async () => cancelBtn.click());
  expect(document.querySelector(".dialog")).toBeNull();
  expect(ta.value).toBe("current draft");

  // Re-open and choose Replace -> replaces current draft with item text
  await act(async () => editBtn.click());
  const replaceBtn = [...document.querySelectorAll<HTMLButtonElement>(".dialog button")].find(
    (b) => b.textContent === message("queue.edit_conflict_replace"),
  )!;
  await act(async () => replaceBtn.click());
  expect(document.querySelector(".dialog")).toBeNull();
  expect(core.viewAttachmentDraft(scope).draft?.text).not.toContain("current draft");

  // Now draft has restored item's text -> clicking Edit on another item and choosing Merge keeps both
  const secondItem = host.querySelectorAll<HTMLElement>(".pstream-item")[1]!;
  const secondEdit = [...secondItem.querySelectorAll<HTMLButtonElement>("button")].find(
    (b) => b.textContent?.includes(message("queue.edit")),
  )!;
  const beforeMerge = core.viewAttachmentDraft(scope).draft?.text ?? "";
  await act(async () => secondEdit.click());
  const mergeBtn = [...document.querySelectorAll<HTMLButtonElement>(".dialog button")].find(
    (b) => b.textContent === message("queue.edit_conflict_merge"),
  )!;
  await act(async () => mergeBtn.click());
  expect(core.viewAttachmentDraft(scope).draft?.text).toContain(beforeMerge);
});

it("persists running send preference in Settings and updates session composer default mode", async () => {
  const r = DemoRemote.create(new URLSearchParams());
  remotes.push(r);
  r.start();
  const core = getCoreHost(r);
  await mountAsync(<Settings remote={r} go={() => undefined} />);

  const group = host.querySelector<HTMLElement>(`[aria-label="${message("settings.running_send")}"]`)!;
  expect(group).toBeTruthy();
  const buttons = [...group.querySelectorAll<HTMLButtonElement>("button")];
  expect(buttons).toHaveLength(2);
  expect(buttons[0].classList.contains("on")).toBe(true);
  expect(core.viewSettings().runningSendMode).toBe(RunningSendPreference.STEER);

  await act(async () => buttons[1].click());
  expect(localStorage.getItem("ra-running-send")).toBe("queue");
  expect(core.viewSettings().runningSendMode).toBe(RunningSendPreference.QUEUE);
  expect(core.viewSession("s-run").composer?.defaultSendMode).toBe(SendMode.QUEUE);
  expect(core.viewSession("s-run").composer?.alternateSendMode).toBe(SendMode.STEER);
});
