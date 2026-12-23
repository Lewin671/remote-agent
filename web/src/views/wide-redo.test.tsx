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
  ["dark", "blue"],
  ["light", "blue"],
  ["dark", "wine"],
  ["light", "teal"],
] as const)("draws the wide window with a single wall-wide backdrop and unified palette tokens (%s / %s)", (theme, palette) => {
  document.documentElement.dataset.theme = theme;
  document.documentElement.dataset.palette = palette;
  document.body.innerHTML = `<div class="desk"><aside class="side"></aside><main class="dm"><div class="page"><div class="grp"></div><div class="me"><div>hi</div></div></div></main><div class="overlay"><div class="sheet"></div></div></div><div class="phone"><div class="page home-page"></div><div class="page"></div></div>`;
  // Wide draws wall-wide once on .desk; .dm and inner .page stay transparent without a panel frame.
  expect(bgImg(".desk")).toContain("gradient");
  expect(bg(".dm")).toBe("transparent");
  expect(bg(".desk .page")).toBe("transparent");
  expect(bg(".side")).toBe(token("--side"));
  expect(bg(".dm .grp")).toBe(token("--card"));
  expect(bg(".dm .me > div")).toBe(token("--soft"));
  expect(bg(".desk .sheet")).toBe(token("--pop"));
  // Phone pages carry their own opaque base + wall-home or wall-read backdrop.
  expect(bg(".phone .page.home-page")).toBe(token("--base"));
  expect(bgImg(".phone .page.home-page")).toContain("gradient");
  expect(bg(".phone .page:not(.home-page)")).toBe(token("--base"));
  expect(bgImg(".phone .page:not(.home-page)")).toContain("gradient");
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
  const liftSlot = host.querySelector<HTMLElement>(".tile-lift-slot")!;
  expect(liftSlot).not.toBeNull();
  expect(liftSlot.hasAttribute("inert")).toBe(true);
  expect(liftSlot.querySelector<HTMLButtonElement>(".home-tile")!.tabIndex).toBe(-1);
  expect(host.querySelector<HTMLButtonElement>(".tile-pop-mi")!.disabled).toBe(false);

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
  const updatedMi = host.querySelector<HTMLButtonElement>(".tile-pop-mi")!;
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
  expect(host.querySelector(".tile-pop")).toBeNull();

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
  expect(host.querySelector<HTMLButtonElement>(".tile-pop-mi")!.disabled).toBe(false);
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
  expect(host.querySelector<HTMLButtonElement>(".tile-pop-mi")!.textContent).toContain("正在分叉…");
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
  expect(host.querySelector(".tile-pop")).toBeNull();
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
        kind: NoticeKind.OFFLINE_DRAFT_CHOICES,
        severity: NoticeSeverity.WARN,
        hasDraftChoices: true,
        draftTitle: create(TextSchema, { literal: "MacBook 当前离线" }),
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
  expect(host.querySelector(".offline-draft")?.textContent).toContain("MacBook 当前离线");
  expect(host.querySelector(".offline-draft")?.textContent).toContain("改用开发机 Linux");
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
