import { t as message } from "../i18n";
// @vitest-environment happy-dom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import {
  AttachmentItemKind,
  OutboxAttachmentSummarySchema,
} from "../gen/remoteagent/core/v1/attachments_pb";
import {
  SessionComposerViewSchema,
  SessionPendingTrayViewSchema,
  SessionTrayDot,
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
import { PendingBubbles } from "./PendingBubbles";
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

const words = (literal: string) => create(TextSchema, { literal });
const waiting = (requestId: string, init: MessageInitShape<typeof SessionTrayItemViewSchema>) =>
  create(SessionTrayItemViewSchema, { requestId, bodyText: words(requestId), ...init });
const trayOf = (...groups: MessageInitShape<typeof SessionTrayGroupViewSchema>[]) => {
  const made = groups.map((g) => create(SessionTrayGroupViewSchema, g));
  const orderedItems = made.flatMap((g) => g.items);
  return create(SessionPendingTrayViewSchema, { totalCount: orderedItems.length, orderedItems, groups: made });
};
const handlers = () => ({
  onTerminal: vi.fn(),
  onCancelItem: vi.fn(),
  onIgnoreItem: vi.fn(),
  onPromoteItem: vi.fn(),
  onRestoreItem: vi.fn(),
  onRetryItem: vi.fn(),
  onResumeItem: vi.fn(),
  onCancelAllPaused: vi.fn(),
});
const rowOf = (id: string) => host.querySelector<HTMLElement>(`[data-pending="${id}"]`)!;
const labels = (row: Element) => [...row.querySelectorAll("button")].map((b) => b.textContent);
const press = (row: Element, label: string) =>
  act(() => [...row.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent === label)!.click());

it("draws a waiting message as Core gives it: what it carries over its words, where it stands and its actions underneath", () => {
  const on = handlers();
  render(
    <PendingBubbles
      {...on}
      tray={trayOf(
        {
          kind: SessionTrayGroupKind.STEER,
          items: [
            waiting("next", { dot: SessionTrayDot.PULSING, statusText: words("本步后插入"), canCancel: true, canRestore: true }),
            waiting("held", { dot: SessionTrayDot.STILL, statusText: words("等终端清空"), canCancel: true }),
          ],
        },
        {
          kind: SessionTrayGroupKind.QUEUE,
          title: words("本轮结束后"),
          items: [
            waiting("queued", {
              canCancel: true,
              canPromote: true,
              canRestore: true,
              localAttachments: [
                create(OutboxAttachmentSummarySchema, { itemId: "f1", kind: AttachmentItemKind.FILE, displayName: "spec.md" }),
                create(OutboxAttachmentSummarySchema, { itemId: "i1", kind: AttachmentItemKind.IMAGE, clampedAspectRatio: 1.5 }),
              ],
            }),
          ],
        },
        {
          kind: SessionTrayGroupKind.PAUSED,
          title: words("已中断，先不发"),
          canCancelAll: true,
          items: [waiting("paused", { canCancel: true, canResume: true, canRestore: true })],
        },
      )}
    />,
  );
  const [insert, send, edit, remove, all] = (["queue.send_now", "composer.send", "queue.edit", "queue.delete", "queue.cancel_all"] as const).map((k) => message(k));

  expect(rowOf("next").querySelector(".me-foot .st")?.textContent).toBe("本步后插入");
  expect(rowOf("next").querySelector(".pdot.pulse")).toBeTruthy();
  expect(labels(rowOf("next"))).toEqual([edit, remove]);
  expect(rowOf("held").querySelector(".pdot:not(.pulse)")).toBeTruthy();
  expect(labels(rowOf("held"))).toEqual([remove]);

  expect([...rowOf("queued").children].map((c) => c.className.split(" ")[0])).toEqual(["pics", "file-chips", "bub", "me-foot"]);
  expect(rowOf("queued").querySelector(".file-chip")?.textContent).toContain("spec.md");
  expect(rowOf("queued").querySelector(".pdot")).toBeNull();
  expect(labels(rowOf("queued"))).toEqual([insert, edit, remove]);
  expect(labels(rowOf("paused"))).toEqual([send, edit, remove]);

  const rules = [...host.querySelectorAll(".sep")];
  expect(rules.map((r) => r.textContent)).toEqual(["本轮结束后", "已中断，先不发" + all]);

  press(rowOf("queued"), insert);
  expect(on.onPromoteItem).toHaveBeenCalledWith("queued");
  press(rowOf("queued"), edit);
  expect(on.onRestoreItem).toHaveBeenCalledWith("queued");
  press(rowOf("paused"), send);
  expect(on.onResumeItem).toHaveBeenCalledWith("paused");
  press(rowOf("next"), remove);
  expect(on.onCancelItem).toHaveBeenCalledWith("next");
  press(rules[1], all);
  expect(on.onCancelAllPaused).toHaveBeenCalledTimes(1);
});

it("colours what went wrong and offers what Core allows for it", () => {
  const on = handlers();
  render(
    <PendingBubbles
      {...on}
      tray={trayOf({
        kind: SessionTrayGroupKind.FAILED,
        items: [
          waiting("failed", { tone: SessionTrayTone.RED, dot: SessionTrayDot.STILL, statusText: words("没发出去"), canRetry: true, canRestore: true, canCancel: true }),
          waiting("unsure", { tone: SessionTrayTone.ORANGE, dot: SessionTrayDot.STILL, statusText: words("可能没发出去"), canOpenTerminal: true, canIgnore: true }),
        ],
      })}
    />,
  );
  const [retry, edit, remove, terminal, ignore] = (["common.retry", "queue.edit", "queue.delete", "session.go_terminal", "queue.ignore"] as const).map((k) => message(k));
  expect(rowOf("failed").querySelector(".me-foot.err .st")?.textContent).toBe("没发出去");
  expect(labels(rowOf("failed"))).toEqual([retry, edit, remove]);
  expect(rowOf("unsure").querySelector(".me-foot.warn .st")?.textContent).toBe("可能没发出去");
  expect(labels(rowOf("unsure"))).toEqual([terminal, ignore]);

  press(rowOf("failed"), retry);
  expect(on.onRetryItem).toHaveBeenCalledWith("failed");
  press(rowOf("unsure"), terminal);
  expect(on.onTerminal).toHaveBeenCalledTimes(1);
  press(rowOf("unsure"), ignore);
  expect(on.onIgnoreItem).toHaveBeenCalledWith("unsure");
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

  const firstItem = host.querySelector<HTMLElement>("[data-pending]")!;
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
  const secondItem = host.querySelectorAll<HTMLElement>("[data-pending]")[1]!;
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
