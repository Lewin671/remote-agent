// @vitest-environment happy-dom
// Checks on the stylesheet's cascade that layout-free tests can make.

import { create } from "@bufbuild/protobuf";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { beforeAll, expect, it } from "vitest";
import { SessionPendingTrayViewSchema, SessionTrayItemViewSchema } from "../gen/remoteagent/core/v1/session_view_pb";
import { useTopScrollFade } from "../ui";
import { PendingBubbles } from "./PendingBubbles";

// Vitest leaves CSS out of modules, so read the file itself (tests run in
// web/). Typed here:
// the browser build has no Node types.
const fs = "node:fs";
const { readFileSync } = (await import(/* @vite-ignore */ fs)) as { readFileSync(path: string, enc: string): string };

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  const style = document.createElement("style");
  style.textContent = readFileSync("src/palettes.generated.css", "utf8") + "\n" + readFileSync("src/styles.css", "utf8");
  document.head.append(style);
});

const open = (cls = "") =>
  (document.body.innerHTML = `<div class="dockwrap" style="--content-max: 60px"><div class="dock pending open ${cls}"><div class="tc"><div class="k pending-head"><button class="pending-sum">…</button></div><div class="pending-content"><div class="pending-scroll">…</div><div class="pending-actions"><textarea class="inp"></textarea><div class="btns"><button class="btn">取消</button><button class="btn pri">拒绝</button></div></div></div></div></div></div>`);

it("scrolls an open dock's content, never its actions, within the room it has", () => {
  open();
  const content = getComputedStyle(document.querySelector(".pending-content")!);
  // What Dock measured: a share of the chat column within the room it has.
  expect(content.maxHeight).toBe("60px");
  const scroll = getComputedStyle(document.querySelector(".pending-scroll")!);
  expect(scroll.overflowY).toBe("auto");
  expect(scroll.flexShrink).toBe("1");
  expect(getComputedStyle(document.querySelector(".pending-actions")!).flexShrink).toBe("0");
});

it("does not cap a dock whose reason is being written, only the content above it", () => {
  open("reasoning");
  expect(getComputedStyle(document.querySelector(".pending-content")!).maxHeight).toBe("none");
  expect(getComputedStyle(document.querySelector(".pending-scroll")!).maxHeight).toBe("60px");
  const field = getComputedStyle(document.querySelector(".tc .inp")!);
  expect(field.minHeight).toBe("48px");
  expect(field.maxHeight).toBe("140px");
});

it("scrolls a waiting item's page content, not its buttons, as high as the page allows", () => {
  document.body.innerHTML = '<div class="page dpage"><div class="tc"><div class="k">…</div><div class="pending-content"><div class="pending-scroll">…</div><div class="pending-actions"><div class="btns"><button class="btn pri">提交</button></div></div></div></div></div>';
  expect(getComputedStyle(document.querySelector(".page")!).display).toBe("flex");
  const card = getComputedStyle(document.querySelector(".dpage > .tc")!);
  expect(card.minHeight).toBe("0");
  expect(card.flexShrink).toBe("1");
  expect(getComputedStyle(document.querySelector(".pending-content")!).maxHeight).toBe("none");
  const content = getComputedStyle(document.querySelector(".pending-scroll")!);
  expect(content.overflowY).toBe("auto");
  expect(content.minHeight).toBe("0");
  expect(getComputedStyle(document.querySelector(".pending-actions")!).flexShrink).toBe("0");
});

it("keeps the tray's thumbnails square on a wide page", () => {
  document.body.innerHTML = `<div class="desk"><div class="cbar"><div class="att-tray"><span class="pic tthumb"></span></div></div><span class="pics"><span class="pic local"></span></span></div>`;
  const thumb = getComputedStyle(document.querySelector(".tthumb")!);
  expect([thumb.width, thumb.height]).toEqual(["56px", "56px"]);
  // Message preview geometry is now supplied from each image, not fixed in CSS.
});

it("stands what the dock opens as a page in the middle of a wide window", () => {
  document.body.innerHTML = `<div class="desk"><div class="page dpage"><div class="tc"></div></div><div class="page ppage"><div class="pfoot"></div></div></div>`;
  for (const at of [".dpage > .tc", ".pfoot"]) {
    const s = getComputedStyle(document.querySelector(at)!);
    expect([s.marginLeft, s.marginRight]).toEqual(["auto", "auto"]);
  }
});

it("wraps a docked approval command anywhere without clamping lines or scrolling inside pre", () => {
  const css = readFileSync("src/styles.css", "utf8");
  const rule = (sel: string) => css.split("\n").find((l) => l.startsWith(sel + " {")) ?? "";
  expect(rule(".tc .cmd.clamp")).toBe("");
  const whole = rule(".tc .cmd");
  expect(whole).toContain("white-space: pre-wrap;");
  expect(whole).toContain("overflow-wrap: anywhere;");
  expect(whole).not.toContain("overflow-y");
});

it("uses one shared 5-segment ease-in-out scroll-edge mask (56px above bottom bar, >=24px elsewhere)", () => {
  const css = readFileSync("src/styles.css", "utf8");
  expect(css).toContain(".home-flow, .chatwrap, .list.dirs, .pending-scroll, .model-panel-body, .side .scroll, .body:not(.chat):not(.settings) {");
  expect(css).toContain("--scroll-edge-mask: linear-gradient(");
  // Must NOT sit on :root where var(--fade-top/--fade-bottom) would freeze at 0px before inheritance.
  expect(getComputedStyle(document.documentElement).getPropertyValue("--scroll-edge-mask").trim()).toBe("");
  expect(css).toContain("rgba(0, 0, 0, .1) calc(var(--fade-top) * .2)");
  expect(css).toContain("rgba(0, 0, 0, .35) calc(var(--fade-top) * .4)");
  expect(css).toContain("rgba(0, 0, 0, .65) calc(var(--fade-top) * .6)");
  expect(css).toContain("rgba(0, 0, 0, .9) calc(var(--fade-top) * .8)");
  expect(css).toContain("rgba(0, 0, 0, .9) calc(100% - var(--fade-bottom-clear) - var(--fade-bottom) * .8)");
  expect(css).toContain("rgba(0, 0, 0, .65) calc(100% - var(--fade-bottom-clear) - var(--fade-bottom) * .6)");
  expect(css).toContain("rgba(0, 0, 0, .35) calc(100% - var(--fade-bottom-clear) - var(--fade-bottom) * .4)");
  expect(css).toContain("rgba(0, 0, 0, .1) calc(100% - var(--fade-bottom-clear) - var(--fade-bottom) * .2)");

  document.body.innerHTML = [
    '<div class="body home-flow under-bar"></div>',
    '<div class="body set"></div>',
    '<div class="body set settings"></div>',
    '<div class="chatwrap"></div>',
    '<div class="list dirs fade-top fade-bottom"></div>',
    '<div class="pending-scroll fade-top fade-bottom"></div>',
    '<aside class="side"><div class="scroll"></div></aside>',
    '<div id="fade-hook-probe"></div>',
  ].join("");
  const homeFlowEl = document.querySelector<HTMLElement>(".home-flow")!;
  const homeFlow = getComputedStyle(homeFlowEl);
  expect(homeFlow.getPropertyValue("--fade-top").trim()).toBe("0px");
  expect(homeFlow.getPropertyValue("--fade-bottom").trim()).toBe("56px");
  expect(homeFlow.getPropertyValue("--fade-bottom-clear").trim()).toBe("calc(90px + env(safe-area-inset-bottom))");
  expect(homeFlow.maskImage).toContain("linear-gradient");

  const bodySetEl = document.querySelector<HTMLElement>(".body.set:not(.settings)")!;
  const bodySet = getComputedStyle(bodySetEl);
  expect(bodySet.getPropertyValue("--fade-top").trim()).toBe("0px");
  expect(bodySet.maskImage).toContain("linear-gradient");

  const settingsEl = document.querySelector<HTMLElement>(".body.settings")!;
  const settingsStyle = getComputedStyle(settingsEl);
  expect(settingsStyle.maskImage === "" || settingsStyle.maskImage === "none").toBe(true);

  const chatWrap = getComputedStyle(document.querySelector(".chatwrap")!);
  expect(chatWrap.getPropertyValue("--fade-top").trim()).toBe("24px");
  expect(chatWrap.getPropertyValue("--fade-bottom").trim()).toBe("24px");

  const dirs = getComputedStyle(document.querySelector(".list.dirs")!);
  expect(dirs.getPropertyValue("--fade-top").trim()).toBe("24px");
  expect(dirs.getPropertyValue("--fade-bottom").trim()).toBe("24px");

  const pendingScroll = getComputedStyle(document.querySelector(".pending-scroll")!);
  expect(pendingScroll.getPropertyValue("--fade-top").trim()).toBe("24px");
  expect(pendingScroll.getPropertyValue("--fade-bottom").trim()).toBe("24px");
  expect(pendingScroll.maskImage).toContain("linear-gradient");

  const sideScrollEl = document.querySelector<HTMLElement>(".side .scroll")!;
  const sideScroll = getComputedStyle(sideScrollEl);
  expect(sideScroll.getPropertyValue("--fade-top").trim()).toBe("0px");
  expect(sideScroll.getPropertyValue("--fade-bottom").trim()).toBe("24px");

  function Probe({ route }: { route: string }) {
    useTopScrollFade(route);
    return null;
  }
  const probeRoot = createRoot(document.getElementById("fade-hook-probe")!);
  act(() => probeRoot.render(<Probe route="a" />));
  try {
    Object.defineProperty(bodySetEl, "scrollTop", { configurable: true, writable: true, value: 14 });
    bodySetEl.dispatchEvent(new Event("scroll"));
    expect(bodySetEl.style.getPropertyValue("--fade-top")).toBe("14px");

    Object.defineProperty(homeFlowEl, "scrollTop", { configurable: true, writable: true, value: 60 });
    homeFlowEl.dispatchEvent(new Event("scroll"));
    expect(homeFlowEl.style.getPropertyValue("--fade-top")).toBe("24px");

    Object.defineProperty(sideScrollEl, "scrollTop", { configurable: true, writable: true, value: 60 });
    sideScrollEl.dispatchEvent(new Event("scroll"));
    expect(sideScrollEl.style.getPropertyValue("--fade-top")).toBe("24px");

    Object.defineProperty(settingsEl, "scrollTop", { configurable: true, writable: true, value: 60 });
    settingsEl.dispatchEvent(new Event("scroll"));
    expect(settingsEl.style.getPropertyValue("--fade-top")).toBe("");

    Object.defineProperty(bodySetEl, "scrollTop", { configurable: true, writable: true, value: 0 });
    act(() => probeRoot.render(<Probe route="b" />));
    expect(bodySetEl.style.getPropertyValue("--fade-top")).toBe("0px");
  } finally {
    act(() => probeRoot.unmount());
  }
});

it("expands terminal key-bar buttons to a 44px touch target while keeping 40px visual height and truncates 60-char wide project names", () => {
  document.body.innerHTML = [
    '<div class="keys"><div class="keyrow"><button class="kb">键盘</button></div></div>',
    '<div class="desk"><div class="wstart"><div class="sent"><span class="g"><span class="sent-lit">在 </span><b>' + "超长项目名".repeat(12) + '</b></span></div></div></div>',
  ].join("");
  const keyBtn = getComputedStyle(document.querySelector(".keys button")!);
  expect(keyBtn.height).toBe("40px");
  expect(keyBtn.minWidth).toBe("44px");
  expect(keyBtn.position).toBe("relative");
  const css = readFileSync("src/styles.css", "utf8");
  expect(css).toContain('.keys button::before { content: ""; position: absolute; inset: -2px 0; }');

  const projBold = getComputedStyle(document.querySelector(".desk .sent b")!);
  expect(projBold.display).toBe("inline-block");
  expect(projBold.maxWidth).toBe("100%");
  expect(projBold.overflow).toBe("hidden");
  expect(projBold.textOverflow).toBe("ellipsis");
  expect(getComputedStyle(document.querySelector(".sent-lit")!).flexShrink).toBe("0");
});

it("draws glass opaque when the system asks for less transparency, including wide .desk .glass", () => {
  const css = readFileSync("src/styles.css", "utf8");
  const reduced = css.split("\n").find((l) => l.startsWith("@media (prefers-reduced-transparency: reduce) { .glass {")) ?? "";
  expect(reduced).toContain("background: var(--pop);");
  expect(reduced).toContain("backdrop-filter: none;");
  expect(css).toContain("@media (prefers-reduced-transparency: reduce) { .desk .glass { background: var(--pop); } }");
});

it("uses zero-specificity :where() for specular-rim relative positioning, border on .rcheck-dot for high-contrast, scrollable .tile-pop, and unmasked .chat-stage", () => {
  const css = readFileSync("src/styles.css", "utf8");
  expect(css).toContain(":where(.glass, .gbtn,");
  expect(css).not.toContain(":is(.glass, .gbtn,");
  // Press feedback and .desk :disabled keep :is() specificity so phone :active overrides .btn.pri, .fab.pri, .tc .btn, .tdraft .btn, .tstate .btn, .viewer .gbtn, .pbox .acc .tok
  expect(css).toContain(":is(.gbtn, .navbar button.back, .navbar button.more, .fbtn, .ib, .btn:not(.pri):not(.danger),");
  expect(css).toContain(":is(.btn.pri, .fab.pri):active:not(:disabled)");
  expect(css).toContain(".desk :is(button, [role=\"button\"], select, input, textarea):disabled");

  document.body.innerHTML = [
    '<div class="attach-menu"></div>',
    '<div class="alt-send-menu"></div>',
    '<div class="tstate glass"></div>',
    '<div class="pop"></div>',
    '<div class="dpop"></div>',
    '<div class="viewer"><div class="vact"><button class="glass">保存</button></div></div>',
    '<div class="composer-picker"><div class="list"><button class="mi">Codex</button></div></div>',
    '<div class="desk"><div class="sheet anchored"><div class="list"><button class="mi">Codex</button></div></div></div>',
    '<div class="desk"><div class="page usage-page u-two"><div class="navbar"><div class="title"><b>Usage &amp; speed</b><span>MacBook</span></div></div></div></div>',
    '<div class="side-top"><button class="scp"><b>All projects</b></button><div class="sp"></div></div>',
    '<span class="rcheck"><input type="checkbox"><span class="rcheck-dot"></span></span>',
    '<div class="tile-pop"></div>',
    '<div class="chat-stage"><div class="chatwrap"><div class="body chat"></div></div><button class="newmsg">新消息</button></div>',
  ].join("");

  expect(getComputedStyle(document.querySelector(".attach-menu")!).position).toBe("absolute");
  expect(getComputedStyle(document.querySelector(".alt-send-menu")!).position).toBe("absolute");
  expect(getComputedStyle(document.querySelector(".tstate")!).position).toBe("absolute");

  const popBg = getComputedStyle(document.querySelector(".pop")!).backgroundColor;
  expect(popBg).not.toBe("");
  expect(getComputedStyle(document.querySelector(".attach-menu")!).backgroundColor).toBe(popBg);
  expect(getComputedStyle(document.querySelector(".alt-send-menu")!).backgroundColor).toBe(popBg);
  expect(getComputedStyle(document.querySelector(".dpop")!).backgroundColor).toBe(popBg);
  expect(getComputedStyle(document.querySelector(".viewer .vact button")!).justifyContent).toBe("center");
  expect(getComputedStyle(document.querySelector(".composer-picker")!).borderRadius).toBe("26px");
  expect(getComputedStyle(document.querySelector(".composer-picker .list .mi")!).borderRadius).toBe("20px");
  // A menu on a wide window: 8 round items, 6 from an edge of 14.
  expect(getComputedStyle(document.querySelector(".desk .sheet.anchored")!).borderRadius).toBe("14px");
  expect(getComputedStyle(document.querySelector(".desk .sheet.anchored .mi")!).borderRadius).toBe("8px");
  expect(getComputedStyle(document.querySelector(".usage-page.u-two .navbar .title b")!).maxWidth).toBe("none");
  expect(getComputedStyle(document.querySelector(".side-top .scp")!).paddingRight).toBe("6px");

  const dot = getComputedStyle(document.querySelector(".rcheck-dot")!);
  expect(dot.borderTopStyle).toBe("solid");
  expect(dot.borderTopWidth).toBe("1.5px");
  expect(dot.boxShadow === "" || dot.boxShadow === "none").toBe(true);

  const pop = getComputedStyle(document.querySelector(".tile-pop")!);
  expect(pop.maxHeight).toBe("calc(100dvh - 32px)");
  expect(pop.overflowY).toBe("auto");

  const stage = getComputedStyle(document.querySelector(".chat-stage")!);
  expect(stage.maskImage === "" || stage.maskImage === "none").toBe(true);
  expect(document.querySelector(".newmsg")!.closest(".chatwrap")).toBeNull();
});

it("keeps the running ring still when the system asks for less motion", () => {
  const css = readFileSync("src/styles.css", "utf8");
  expect(css).toContain("@media (prefers-reduced-motion: reduce) { .mark.run { animation: none; } }");
  expect(css).toContain("@media (prefers-reduced-motion: reduce) { .ic.spin { animation: none; } }");
});

it("sizes shared controls to the design tokens (26/54 groups, 50 buttons, 60 bottom bar, 7px tab dots)", () => {
  document.body.innerHTML = [
    '<div class="phone"><div class="page home-page">',
    '<div class="grp"><div class="row">外观</div></div>',
    '<div class="btns"><button class="btn">拒绝</button><button class="btn pri">允许</button><button class="btn danger">删除</button></div>',
    '<div class="bbar"><div class="tabs glass"><button class="on">会话</button><button>定时<span class="tab-dot wait"></span></button></div><button class="fab glass">新任务</button></div>',
    '</div></div>',
  ].join("");
  expect(getComputedStyle(document.querySelector(".phone .grp")!).borderRadius).toBe("26px");
  expect(getComputedStyle(document.querySelector(".phone .row")!).minHeight).toBe("54px");
  expect(getComputedStyle(document.querySelector(".phone .btn")!).minHeight).toBe("50px");
  expect(getComputedStyle(document.querySelector(".phone .btn.pri")!).backgroundColor).toBe(
    getComputedStyle(document.documentElement).getPropertyValue("--pri").trim(),
  );
  expect(getComputedStyle(document.querySelector(".phone .btn.danger")!).backgroundColor).toBe(
    getComputedStyle(document.documentElement).getPropertyValue("--red-fill").trim(),
  );
  expect(getComputedStyle(document.querySelector(".tabs")!).height).toBe("60px");
  expect(getComputedStyle(document.querySelector(".fab")!).height).toBe("60px");
  const dot = getComputedStyle(document.querySelector(".tab-dot.wait")!);
  expect([dot.width, dot.height]).toEqual(["7px", "7px"]);
});

it("keeps the scrim's and the sidebar's rules off a waiting message's bubble and buttons", () => {
  document.body.innerHTML = '<div id="pending-probe"></div>';
  const root = createRoot(document.querySelector("#pending-probe")!);
  const orderedItems = [create(SessionTrayItemViewSchema, { requestId: "r", bodyText: { literal: "hi" }, dimmed: true, canPromote: true, canRestore: true, canCancel: true })];
  act(() => {
    root.render(
      <PendingBubbles
        tray={create(SessionPendingTrayViewSchema, { totalCount: 1, orderedItems, groups: [{ items: orderedItems }] })}
        onCancelItem={() => undefined}
        onIgnoreItem={() => undefined}
        onPromoteItem={() => undefined}
        onRestoreItem={() => undefined}
        onRetryItem={() => undefined}
        onResumeItem={() => undefined}
        onCancelAllPaused={() => undefined}
      />,
    );
  });
  expect(getComputedStyle(document.querySelector(".me > .bub")!).position).not.toBe("absolute");
  const buttons = [...document.querySelectorAll(".me-foot button")].map((b) => getComputedStyle(b));
  expect(buttons).toHaveLength(3);
  for (const b of buttons) {
    expect(b.flexDirection).not.toBe("column");
    expect(b.borderRadius).toBe("999px");
  }
  act(() => { root.unmount(); });
});

it("defines every CSS custom property referenced without a fallback", () => {
  const strip = (s: string) => s.replace(/\/\*[\s\S]*?\*\//g, "");
  const pal = strip(readFileSync("src/palettes.generated.css", "utf8"));
  const main = strip(readFileSync("src/styles.css", "utf8"));
  const defined = new Set<string>();
  for (const m of (pal + "\n" + main).matchAll(/(--[a-zA-Z0-9_-]+)\s*:/g)) defined.add(m[1]);
  const missing = new Set<string>();
  for (const m of main.matchAll(/var\(\s*(--[a-zA-Z0-9_-]+)\s*\)/g)) {
    if (!defined.has(m[1])) missing.add(m[1]);
  }
  expect([...missing].sort()).toEqual([]);
});

it("keeps a picked answer readable while it is sent on a wide window", () => {
  document.body.innerHTML = `<div class="desk"><div class="tc"><button class="opt" disabled></button><button class="opt on" disabled></button><button class="btn" disabled></button></div></div>`;
  expect([...document.querySelectorAll("button")].map((b) => getComputedStyle(b).opacity)).toEqual([".6", "1", ".4"]);
});
