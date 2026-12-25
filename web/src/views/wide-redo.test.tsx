// @vitest-environment happy-dom
// The wide redo (design-system §2 宽屏表面, §6 宽屏) in what a layout-free test can see:
// the surfaces .desk maps the tokens to, what a path does when it is cut, the language
// a code block carries, and where focus goes in a dialog.
import { act, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeAll, expect, it } from "vitest";
import { Markdown } from "../markdown";
import { PathText, Sheet } from "../ui";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
const fs = "node:fs";
const { readFileSync } = (await import(/* @vite-ignore */ fs)) as { readFileSync(path: string, enc: string): string };

beforeAll(() => {
  const style = document.createElement("style");
  style.textContent = readFileSync("src/palettes.generated.css", "utf8") + "\n" + readFileSync("src/styles.css", "utf8");
  document.head.append(style);
});
afterEach(() => {
  document.body.innerHTML = "";
  delete document.documentElement.dataset.theme;
  delete document.documentElement.dataset.palette;
});

const bg = (sel: string) => getComputedStyle(document.querySelector(sel)!).backgroundColor;
const bgImg = (sel: string) => getComputedStyle(document.querySelector(sel)!).backgroundImage;
const token = (name: string) => getComputedStyle(document.documentElement).getPropertyValue(name).trim();

it.each([
  ["dark", "mono"],
  ["light", "mono"],
  ["dark", "wine"],
  ["light", "teal"],
] as const)("draws the wide window with a single wall-wide backdrop and unified palette tokens (%s / %s)", (theme, palette) => {
  document.documentElement.dataset.theme = theme;
  document.documentElement.dataset.palette = palette;
  document.body.innerHTML = `<div class="desk"><aside class="side"></aside><main class="dm"><div class="page"><div class="grp"></div><div class="me"><div class="bub">hi</div></div></div></main><div class="overlay"><div class="sheet"></div></div></div><div class="phone"><div class="page home-page"></div><div class="page"></div></div>`;
  // Black and white stands on its plain --base; the others have a wall over it.
  const wall = palette === "mono" ? "none" : expect.stringContaining("gradient");
  // Wide draws wall-wide once on .desk; .dm and inner .page stay transparent without a panel frame.
  expect(bgImg(".desk")).toEqual(wall);
  expect(bg(".dm")).toBe("transparent");
  expect(bg(".desk .page")).toBe("transparent");
  expect(bg(".side")).toBe(token("--side"));
  expect(bg(".dm .grp")).toBe(token("--card"));
  expect(bg(".dm .me > .bub")).toBe(token("--soft"));
  expect(bg(".desk .sheet")).toBe(token("--sheet"));
  // Phone pages carry their own opaque base + wall-home or wall-read backdrop.
  expect(bg(".phone .page.home-page")).toBe(token("--base"));
  expect(bgImg(".phone .page.home-page")).toEqual(wall);
  expect(bg(".phone .page:not(.home-page)")).toBe(token("--base"));
  expect(bgImg(".phone .page:not(.home-page)")).toEqual(wall);
});

it("cuts a path in the middle: its start and its last piece stay", () => {
  const out = renderToStaticMarkup(<PathText path="~/Code/ai-bot/remote-agent" />);
  expect(out).toContain('title="~/Code/ai-bot/remote-agent"');
  expect(out).toContain('<span class="pth-head">~/Code/ai-bot/</span>');
  expect(out).toContain('<span class="pth-tail">remote-agent</span>');
  // Nothing to cut in a name with no folder, or a folder that ends in a slash.
  expect(renderToStaticMarkup(<PathText path="foo" />)).toBe("foo");
  expect(renderToStaticMarkup(<PathText path="~/Code/" />)).toBe("~/Code/");
});

it("carries a code block's language for the line above it", () => {
  expect(renderToStaticMarkup(<Markdown text={"```go\nx := 1\n```"} />)).toContain('class="cb" data-lang="go"');
  expect(renderToStaticMarkup(<Markdown text={"```\nx := 1\n```"} />)).not.toContain("data-lang");
});

function Host({ onClose }: { onClose: () => void }) {
  return (
    <>
      <button id="opener">open</button>
      <Sheet onClose={onClose} title="设置" action={{ label: "完成", onClick: onClose }}>
        <button id="first">一</button>
        <button id="last">二</button>
      </Sheet>
    </>
  );
}

it("moves focus into a dialog, keeps Tab inside it and gives focus back when it closes", async () => {
  const host = document.createElement("div"); document.body.append(host); const root = createRoot(host);
  const Probe = () => {
    const [open, setOpen] = useState(false);
    const ref = useRef<HTMLButtonElement>(null);
    return <><button id="outer" ref={ref} onClick={() => setOpen(true)}>x</button>{open && <Host onClose={() => setOpen(false)} />}</>;
  };
  await act(async () => root.render(<Probe />));
  const outer = host.querySelector<HTMLElement>("#outer")!;
  outer.focus();
  await act(async () => outer.click());
  const panel = document.querySelector<HTMLElement>(".sheet")!;
  expect(document.activeElement).toBe(panel);
  const tab = (shift = false) => { const e = new KeyboardEvent("keydown", { key: "Tab", shiftKey: shift, bubbles: true, cancelable: true }); (document.activeElement ?? document.body).dispatchEvent(e); return e.defaultPrevented; };
  // From the panel, Shift+Tab goes round to the last control; Tab from the last goes to the first.
  expect(tab(true)).toBe(true);
  expect((document.activeElement as HTMLElement).id).toBe("last");
  expect(tab()).toBe(true);
  expect(document.activeElement).not.toBe(outer);
  expect(panel.contains(document.activeElement)).toBe(true);
  // Closing hands focus back to what had it.
  await act(async () => (document.querySelector("button.side-act") as HTMLElement).click());
  expect(document.activeElement).toBe(outer);
  await act(async () => root.unmount());
});

it("resolves open tile and sidebar menus live from HomeViewModel, closes when session disappears, and marks lifted clone inert", async () => {
  const { create } = await import("@bufbuild/protobuf");
  const {
    HomeTileState,
    HomeTileViewSchema,
    HomeViewModelSchema,
    SessionDisplayStatus,
    SessionMenuItemKind,
    SessionMenuItemViewSchema,
    SessionRowViewSchema,
  } = await import("../gen/remoteagent/core/v1/home_view_pb");
  const { TextSchema } = await import("../gen/remoteagent/core/v1/text_pb");
  const { HomeView, SidebarView } = await import("./Home");

  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);

  const mkVm = (forkBusy: boolean, includeSession = true) =>
    create(HomeViewModelSchema, {
      scopeTitle: create(TextSchema, { literal: "全部项目" }),
      tiles: includeSession
        ? [
            create(HomeTileViewSchema, {
              sessionId: "s-live",
              state: HomeTileState.RUNNING,
              title: create(TextSchema, { literal: "修复登录超时" }),
              statusText: create(TextSchema, { literal: "运行中" }),
              menuItems: [
                create(SessionMenuItemViewSchema, {
                  kind: SessionMenuItemKind.FORK,
                  label: create(TextSchema, { literal: "分叉会话" }),
                  noteText: forkBusy ? create(TextSchema, { literal: "正在分叉…" }) : undefined,
                  enabled: !forkBusy,
                  busy: forkBusy,
                  keepMenuOpen: true,
                  group: 1,
                }),
              ],
            }),
          ]
        : [],
      running: includeSession
        ? [
            create(SessionRowViewSchema, {
              sessionId: "s-live",
              status: SessionDisplayStatus.RUNNING,
              title: create(TextSchema, { literal: "修复登录超时" }),
              menuItems: [
                create(SessionMenuItemViewSchema, {
                  kind: SessionMenuItemKind.FORK,
                  label: create(TextSchema, { literal: "分叉会话" }),
                  noteText: forkBusy ? create(TextSchema, { literal: "正在分叉…" }) : undefined,
                  enabled: !forkBusy,
                  busy: forkBusy,
                  keepMenuOpen: true,
                  group: 1,
                }),
              ],
            }),
          ]
        : [],
    });

  const noop = () => undefined;
  await act(async () =>
    root.render(
      <HomeView
        vm={mkVm(false)}
        onSelectScope={noop}
        onSetFilter={noop}
        onOpenSession={noop}
        onOpenSettings={noop}
        onManageProjects={noop}
        onAddDevice={noop}
        onStart={noop}
        onLoadMoreEnded={noop}
        onRetryLoad={noop}
        onOpenDetails={noop}
      />,
    ),
  );
  const tileBtn = host.querySelector<HTMLButtonElement>(".home-tile")!;
  await act(async () => {
    tileBtn.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true }));
  });
  const liftSlot = document.querySelector<HTMLElement>(".tile-lift-slot")!;
  expect(liftSlot).not.toBeNull();
  expect(liftSlot.hasAttribute("inert")).toBe(true);
  expect(liftSlot.querySelector<HTMLButtonElement>(".home-tile")!.tabIndex).toBe(-1);
  expect(document.querySelector<HTMLButtonElement>(".tile-pop-mi")!.disabled).toBe(false);

  // Live update while menu stays open: FORK becomes busy with progress note.
  await act(async () =>
    root.render(
      <HomeView
        vm={mkVm(true)}
        onSelectScope={noop}
        onSetFilter={noop}
        onOpenSession={noop}
        onOpenSettings={noop}
        onManageProjects={noop}
        onAddDevice={noop}
        onStart={noop}
        onLoadMoreEnded={noop}
        onRetryLoad={noop}
        onOpenDetails={noop}
      />,
    ),
  );
  const updatedMi = document.querySelector<HTMLButtonElement>(".tile-pop-mi")!;
  expect(updatedMi.disabled).toBe(true);
  expect(updatedMi.textContent).toContain("正在分叉…");

  // Session disappears from HomeViewModel -> menu closes automatically.
  await act(async () =>
    root.render(
      <HomeView
        vm={mkVm(true, false)}
        onSelectScope={noop}
        onSetFilter={noop}
        onOpenSession={noop}
        onOpenSettings={noop}
        onManageProjects={noop}
        onAddDevice={noop}
        onStart={noop}
        onLoadMoreEnded={noop}
        onRetryLoad={noop}
        onOpenDetails={noop}
      />,
    ),
  );
  expect(document.querySelector(".tile-pop")).toBeNull();

  // Wide sidebar row context menu also updates live and closes on session removal.
  await act(async () =>
    root.render(
      <SidebarView
        vm={mkVm(false)}
        onSelectScope={noop}
        onSetFilter={noop}
        onSelectSession={noop}
        onNewTask={noop}
        onToggleTasks={noop}
        onOpenSettings={noop}
        onManageProjects={noop}
        onOpenConnCheck={noop}
        onLoadMoreEnded={noop}
        onRetryLoad={noop}
      />,
    ),
  );
  await act(async () => {
    host.querySelector<HTMLButtonElement>(".side .sess")!.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true }));
  });
  expect(document.querySelector<HTMLButtonElement>(".tile-pop-mi")!.disabled).toBe(false);
  await act(async () =>
    root.render(
      <SidebarView
        vm={mkVm(true)}
        onSelectScope={noop}
        onSetFilter={noop}
        onSelectSession={noop}
        onNewTask={noop}
        onToggleTasks={noop}
        onOpenSettings={noop}
        onManageProjects={noop}
        onOpenConnCheck={noop}
        onLoadMoreEnded={noop}
        onRetryLoad={noop}
      />,
    ),
  );
  expect(document.querySelector<HTMLButtonElement>(".tile-pop-mi")!.textContent).toContain("正在分叉…");
  await act(async () =>
    root.render(
      <SidebarView
        vm={mkVm(true, false)}
        onSelectScope={noop}
        onSetFilter={noop}
        onSelectSession={noop}
        onNewTask={noop}
        onToggleTasks={noop}
        onOpenSettings={noop}
        onManageProjects={noop}
        onOpenConnCheck={noop}
        onLoadMoreEnded={noop}
        onRetryLoad={noop}
      />,
    ),
  );
  expect(document.querySelector(".tile-pop")).toBeNull();
  await act(async () => root.unmount());
});

it("preserves all wide new-task capabilities (image+file attach, Swarm, shortcut send, draft, offline choices, 60-char project name) and drops dead ApprovalCard clamp code", async () => {
  const { create } = await import("@bufbuild/protobuf");
  const { AttachmentDraftViewSchema } = await import("../gen/remoteagent/core/v1/attachments_pb");
  const { Agent } = await import("../gen/remoteagent/v1/event_pb");
  const {
    NewSessionConfigSchema,
    NewSessionNoticeViewSchema,
    NewSessionViewModelSchema,
    NoticeKind,
    NoticeSeverity,
    OfflineMachineChoiceViewSchema,
  } = await import("../gen/remoteagent/core/v1/new_session_view_pb");
  const { TextSchema } = await import("../gen/remoteagent/core/v1/text_pb");
  const { NewBoxView } = await import("./NewSession");
  const ApprovalCardMod = await import("./ApprovalCard");

  expect("CARD_LINES" in ApprovalCardMod).toBe(false);

  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  const longName = "六十个字的超长项目名称用来验证宽屏新建任务标题句在窄分屏下也绝不越界并且会在末尾干净省略收尾测试项目名称甲乙丙丁戊己庚辛";
  expect(longName.length).toBe(60);

  let submitted = 0;
  let swarmVal: boolean | undefined;
  let shownBlocked = "";
  const vm = create(NewSessionViewModelSchema, {
    projectKey: "/Users/me/Code/long",
    projectName: create(TextSchema, { literal: longName }),
    config: create(NewSessionConfigSchema, { machineId: "mac", agent: Agent.CLAUDE }),
    agentName: "Claude Code",
    modelLabel: create(TextSchema, { literal: "Opus 4.7" }),
    canStart: true,
    settled: true,
    supportsSwarm: true,
    swarmEnabled: true,
    swarmLabel: create(TextSchema, { literal: "Swarm" }),
    notices: [
      create(NewSessionNoticeViewSchema, {
        kind: NoticeKind.MACHINE_OFFLINE,
        severity: NoticeSeverity.WARN,
        text: create(TextSchema, { literal: "MacBook 当前离线" }),
        draftChoices: [
          create(OfflineMachineChoiceViewSchema, {
            machineId: "linux",
            title: create(TextSchema, { literal: "改用开发机 Linux" }),
          }),
        ],
      }),
    ],
  });
  const draft = create(AttachmentDraftViewSchema, {
    text: "恢复的草稿内容",
    canSend: true,
    canAttach: true,
  });

  const noop = () => undefined;
  await act(async () =>
    root.render(
      <div className="desk">
        <NewBoxView
          vm={vm}
          draft={draft}
          variant="start"
          fixed
          onSelectMachine={noop}
          onSelectAgent={noop}
          onSelectModel={noop}
          onSetSwarm={(on) => { swarmVal = on; }}
          onRetryModels={noop}
          onRetrySaveConfig={noop}
          onSetPrompt={noop}
          onSubmit={() => { submitted += 1; }}
          onAbandonStart={noop}
          onOpenMachineSettings={noop}
          onOpenDiskUsage={noop}
          onReaddProject={noop}
          onPickFiles={noop}
          onShowDraftNotice={(why) => { shownBlocked = why; }}
        />
      </div>,
    ),
  );

  // 60-char project name wrapped inside .sent .g with .sent-lit surrounding text.
  expect(host.querySelector(".wstart .sent b")?.textContent).toBe(longName);
  expect(host.querySelectorAll(".wstart .sent .sent-lit").length).toBeGreaterThan(0);
  // Restored draft text & offline machine choice notice.
  const ask = host.querySelector<HTMLTextAreaElement>(".wstart textarea.ask")!;
  expect(ask.value).toBe("恢复的草稿内容");
  expect(host.querySelector(".nt-banners")?.textContent).toContain("MacBook 当前离线");
  expect(host.querySelector(".nt-banners")?.textContent).toContain("改用开发机 Linux");
  // Swarm toggle works.
  const swarmBtn = host.querySelector<HTMLButtonElement>(".wstart .swarm-toggle")!;
  expect(swarmBtn).not.toBeNull();
  await act(async () => swarmBtn.click());
  expect(swarmVal).toBe(false);
  // Attach button exposes BOTH photo/image and generic file inputs on wide.
  const plusBtn = host.querySelector<HTMLButtonElement>(".wstart .cm-plus")!;
  expect(plusBtn).not.toBeNull();
  const fileInputs = host.querySelectorAll<HTMLInputElement>('input[type="file"]');
  expect(fileInputs.length).toBeGreaterThanOrEqual(2);
  // Hardware Ctrl/Cmd+Enter submits; Shift+Enter does not submit.
  await act(async () => {
    ask.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", shiftKey: true, bubbles: true, cancelable: true }));
  });
  expect(submitted).toBe(0);
  await act(async () => {
    ask.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", metaKey: true, bubbles: true, cancelable: true }));
  });
  expect(submitted).toBe(1);

  // Blocked attachment reason surfaces through onBlocked -> onShowDraftNotice.
  const blockedDraft = create(AttachmentDraftViewSchema, {
    text: "恢复的草稿内容",
    canSend: true,
    canAttach: false,
    attachBlockedReason: create(TextSchema, { literal: "当前 CLI 不支持发附件" }),
  });
  await act(async () =>
    root.render(
      <div className="desk">
        <NewBoxView
          vm={vm}
          draft={blockedDraft}
          variant="start"
          fixed
          onSelectMachine={noop}
          onSelectAgent={noop}
          onSelectModel={noop}
          onRetryModels={noop}
          onRetrySaveConfig={noop}
          onSetPrompt={noop}
          onSubmit={noop}
          onAbandonStart={noop}
          onOpenMachineSettings={noop}
          onOpenDiskUsage={noop}
          onReaddProject={noop}
          onPickFiles={noop}
          onShowDraftNotice={(why) => { shownBlocked = why; }}
        />
      </div>,
    ),
  );
  await act(async () => host.querySelector<HTMLButtonElement>(".wstart .cm-plus")!.click());
  expect(shownBlocked).toBe("当前 CLI 不支持发附件");
  await act(async () => root.unmount());
});

it("surfaces all non-tile Home notices in the wide sidebar including prefs retry_load, clock skew, disk reminders, and connection badge", async () => {
  const { create } = await import("@bufbuild/protobuf");
  const {
    BannerAction,
    BannerViewSchema,
    ConnectionStatusViewSchema,
    ConnState,
    HomeViewModelSchema,
  } = await import("../gen/remoteagent/core/v1/home_view_pb");
  const { TextSchema } = await import("../gen/remoteagent/core/v1/text_pb");
  const { DemoRemote } = await import("../dev/demo");
  const { getCoreHost } = await import("../core/host");
  const { HomeBanners, SidebarView } = await import("./Home");

  const r = DemoRemote.create(new URLSearchParams("demo=full&ms=low"));
  r.start();
  const coreHost = getCoreHost(r);
  const retrySpy = (await import("vitest")).vi.spyOn(coreHost, "homeRetryLoad");
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);

  const vm = create(HomeViewModelSchema, {
    scopeTitle: create(TextSchema, { literal: "全部项目" }),
    connection: create(ConnectionStatusViewSchema, {
      state: ConnState.RECONNECTING,
      sidebarBadgeText: create(TextSchema, { literal: "正在重连…" }),
    }),
    banners: [
      create(BannerViewSchema, {
        kind: "clock_skew",
        warnTone: true,
        clockIcon: true,
        showInSidebar: true,
        text: create(TextSchema, { literal: "本机时间落后于账户状态" }),
      }),
      create(BannerViewSchema, {
        kind: "prefs_load_failed",
        errorTone: true,
        showInSidebar: false,
        showInEmpty: true,
        text: create(TextSchema, { literal: "项目列表读取失败" }),
        actionLabel: create(TextSchema, { literal: "重试" }),
        action: BannerAction.RETRY_LOAD,
      }),
    ],
  });

  const noop = () => undefined;
  await act(async () =>
    root.render(
      <SidebarView
        vm={vm}
        remote={r}
        onSelectScope={noop}
        onSetFilter={noop}
        onSelectSession={noop}
        onNewTask={noop}
        onToggleTasks={noop}
        onOpenSettings={noop}
        onManageProjects={noop}
        onOpenConnCheck={noop}
        onLoadMoreEnded={noop}
        onRetryLoad={noop}
        banners={<HomeBanners vm={vm} remote={r} go={noop} quiet />}
      />,
    ),
  );
  for (let i = 0; i < 4; i++) {
    await act(async () => {
      await Promise.resolve();
    });
  }
  expect(host.querySelector(".side .home-banners")?.textContent).toContain("本机时间落后于账户状态");
  expect(host.querySelector(".side .home-banners")?.textContent).toContain("项目列表读取失败");
  expect(host.querySelector(".side .home-banners")?.textContent).toContain("磁盘空间不多了");
  expect(host.querySelector(".side .conn")?.textContent).toContain("正在重连…");
  const retryBtn = [...host.querySelectorAll<HTMLButtonElement>(".side .home-banners .banner button")].find((b) =>
    b.textContent?.includes("重试"),
  )!;
  expect(retryBtn).not.toBeNull();
  await act(async () => retryBtn.click());
  expect(retrySpy).toHaveBeenCalledTimes(1);

  await act(async () => root.unmount());
  r.dispose();
});

it("portals Sheet and Alert out of masked scroll containers to .desk or document.body while preserving Esc stacking, focus restoration, and phone pull-to-close", async () => {
  const { useState } = await import("react");
  const { vi } = await import("vitest");
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);

  // 1) Wide (.desk): portals to .desk outside .side .scroll mask-image, traps & restores focus, and Esc pops only top Alert.
  const mediaSpy = vi.spyOn(window, "matchMedia").mockImplementation(
    (q: string) => ({ matches: q.includes("min-width: 900px"), media: q, addEventListener: () => undefined, removeEventListener: () => undefined }) as unknown as MediaQueryList,
  );
  let closed = 0;
  function WideNested() {
    const [open, setOpen] = useState(false);
    return (
      <div className="desk">
        <aside className="side">
          <div className="scroll">
            <button type="button" className="opener" onClick={() => setOpen(true)}>打开弹层</button>
            {open && (
              <Sheet title="编辑定时" dirty onClose={() => { closed++; setOpen(false); }}>
                <button type="button" className="inside-btn">内容按钮</button>
              </Sheet>
            )}
          </div>
        </aside>
      </div>
    );
  }
  await act(async () => root.render(<WideNested />));
  const opener = host.querySelector<HTMLButtonElement>(".opener")!;
  opener.focus();
  await act(async () => opener.click());

  const deskEl = host.querySelector<HTMLElement>(".desk")!;
  const sheetEl = document.querySelector<HTMLElement>(".sheet")!;
  expect(sheetEl).not.toBeNull();
  expect(sheetEl.closest(".scroll")).toBeNull();
  expect(sheetEl.parentElement?.parentElement).toBe(deskEl);

  // Press Escape on dirty sheet -> opens confirmDiscard Alert on top without closing Sheet.
  await act(async () => {
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
  });
  const alertEl = document.querySelector<HTMLElement>('[role="alertdialog"]')!;
  expect(alertEl).not.toBeNull();
  expect(alertEl.closest(".scroll")).toBeNull();
  expect(alertEl.parentElement?.parentElement).toBe(deskEl);
  expect(closed).toBe(0);

  // Press Escape while Alert is on top -> closes ONLY Alert, leaving Sheet open!
  await act(async () => {
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
  });
  expect(document.querySelector('[role="alertdialog"]')).toBeNull();
  expect(document.querySelector(".sheet")).not.toBeNull();
  expect(closed).toBe(0);

  // Confirm discard -> closes Sheet and restores focus to opener button!
  await act(async () => {
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
  });
  const discardOk = document.querySelector<HTMLButtonElement>('[role="alertdialog"] .btn.danger')!;
  await act(async () => discardOk.click());
  expect(document.querySelector(".sheet")).toBeNull();
  expect(closed).toBe(1);
  expect(document.activeElement).toBe(opener);

  // 2) Phone: portals to document.body outside .home-flow mask-image and closes on downward drag.
  mediaSpy.mockImplementation(
    (q: string) => ({ matches: false, media: q, addEventListener: () => undefined, removeEventListener: () => undefined }) as unknown as MediaQueryList,
  );
  let phoneClosed = 0;
  await act(async () =>
    root.render(
      <div className="phone">
        <div className="home-flow">
          <Sheet title="手机弹层" onClose={() => { phoneClosed++; }}>
            <div>弹层内容</div>
          </Sheet>
        </div>
      </div>,
    ),
  );
  const phoneSheet = document.querySelector<HTMLElement>(".sheet")!;
  expect(phoneSheet.closest(".home-flow")).toBeNull();
  expect(phoneSheet.parentElement?.parentElement).toBe(document.body);
  const head = phoneSheet.querySelector<HTMLElement>(".sheet-head")!;
  await act(async () => {
    head.dispatchEvent(new TouchEvent("touchstart", { bubbles: true, touches: [{ clientY: 100 } as Touch] }));
    head.dispatchEvent(new TouchEvent("touchmove", { bubbles: true, touches: [{ clientY: 220 } as Touch] }));
    head.dispatchEvent(new TouchEvent("touchend", { bubbles: true, touches: [] }));
  });
  expect(phoneClosed).toBe(1);

  mediaSpy.mockRestore();
  await act(async () => root.unmount());
  host.remove();
});

it("clamps tile long-press menu inside short landscape viewports and ignores long-press/contextmenu when menuItems is empty", async () => {
  const { create } = await import("@bufbuild/protobuf");
  const { vi } = await import("vitest");
  const { Agent } = await import("../gen/remoteagent/v1/event_pb");
  const {
    HomeTileState,
    HomeTileViewSchema,
    HomeViewModelSchema,
    SessionMenuItemKind,
    SessionMenuItemViewSchema,
  } = await import("../gen/remoteagent/core/v1/home_view_pb");
  const { TextSchema } = await import("../gen/remoteagent/core/v1/text_pb");
  const { HomeView } = await import("./Home");

  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  const noop = () => undefined;

  // 1) Empty menuItems: neither right-click nor touch long-press opens a popover, lifts, or swallows tap onClick.
  vi.useFakeTimers();
  let openedCount = 0;
  const emptyVm = create(HomeViewModelSchema, {
    scopeTitle: create(TextSchema, { literal: "全部项目" }),
    tiles: [
      create(HomeTileViewSchema, {
        sessionId: "s-off",
        cli: Agent.CODEX,
        state: HomeTileState.DISCONNECTED,
        statusText: create(TextSchema, { literal: "未连接" }),
        title: create(TextSchema, { literal: "离线会话" }),
        menuItems: [],
      }),
    ],
  });
  await act(async () =>
    root.render(
      <HomeView
        vm={emptyVm}
        onSelectScope={noop}
        onSetFilter={noop}
        onOpenSession={() => { openedCount++; }}
        onOpenSettings={noop}
        onManageProjects={noop}
        onAddDevice={noop}
        onStart={noop}
        onLoadMoreEnded={noop}
        onRetryLoad={noop}
        onOpenDetails={noop}
      />,
    ),
  );
  const offTile = host.querySelector<HTMLButtonElement>(".home-tile.is-disc")!;
  const ctxEvent = new MouseEvent("contextmenu", { bubbles: true, cancelable: true });
  await act(async () => { offTile.dispatchEvent(ctxEvent); });
  expect(ctxEvent.defaultPrevented).toBe(false);
  expect(document.querySelector(".tile-pop")).toBeNull();
  expect(document.querySelector(".tile-lift-slot")).toBeNull();

  await act(async () => {
    offTile.dispatchEvent(new TouchEvent("touchstart", { bubbles: true, touches: [{ clientX: 40, clientY: 40 } as Touch] }));
    await vi.advanceTimersByTimeAsync(600);
    offTile.dispatchEvent(new TouchEvent("touchend", { bubbles: true, touches: [] }));
    offTile.click();
  });
  expect(document.querySelector(".tile-pop")).toBeNull();
  expect(openedCount).toBe(1);
  vi.useRealTimers();

  // 2) Short landscape viewport (innerHeight = 320): neither above nor below fits 240px menu -> top clamps to <= 320 - 240 - 16 = 64.
  const origInnerHeight = window.innerHeight;
  Object.defineProperty(window, "innerHeight", { value: 320, configurable: true });
  const origOffsetHeight = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "offsetHeight");
  Object.defineProperty(HTMLElement.prototype, "offsetHeight", {
    configurable: true,
    get() {
      return (this as HTMLElement).classList?.contains("tile-pop") ? 240 : 0;
    },
  });
  try {
    const fullVm = create(HomeViewModelSchema, {
      scopeTitle: create(TextSchema, { literal: "全部项目" }),
      tiles: [
        create(HomeTileViewSchema, {
          sessionId: "s-live",
          cli: Agent.CODEX,
          state: HomeTileState.RUNNING,
          statusText: create(TextSchema, { literal: "正在运行" }),
          title: create(TextSchema, { literal: "横屏会话" }),
          menuItems: [
            create(SessionMenuItemViewSchema, { kind: SessionMenuItemKind.GO_TERMINAL, group: 0, label: create(TextSchema, { literal: "去终端" }), enabled: true }),
            create(SessionMenuItemViewSchema, { kind: SessionMenuItemKind.END_SESSION, group: 2, label: create(TextSchema, { literal: "结束会话" }), enabled: true, danger: true }),
          ],
        }),
      ],
    });
    await act(async () =>
      root.render(
        <HomeView
          vm={fullVm}
          onSelectScope={noop}
          onSetFilter={noop}
          onOpenSession={noop}
          onOpenSettings={noop}
          onManageProjects={noop}
          onAddDevice={noop}
          onStart={noop}
          onLoadMoreEnded={noop}
          onRetryLoad={noop}
          onOpenDetails={noop}
        />,
      ),
    );
    const liveTile = host.querySelector<HTMLButtonElement>(".home-tile.is-on")!;
    liveTile.getBoundingClientRect = () => new DOMRect(24, 110, 180, 106); // top=110, bottom=216 -> neither side has 240+24 room!
    await act(async () => {
      liveTile.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true }));
    });
    const pop = document.querySelector<HTMLElement>(".tile-pop")!;
    expect(pop).not.toBeNull();
    const topPx = parseFloat(pop.style.top);
    expect(topPx).toBeGreaterThanOrEqual(16);
    expect(topPx + 240).toBeLessThanOrEqual(320 - 16);
  } finally {
    Object.defineProperty(window, "innerHeight", { value: origInnerHeight, configurable: true });
    if (origOffsetHeight) Object.defineProperty(HTMLElement.prototype, "offsetHeight", origOffsetHeight);
  }

  await act(async () => root.unmount());
  host.remove();
});
