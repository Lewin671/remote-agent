// @vitest-environment happy-dom
// Checks on the stylesheet's cascade that layout-free tests can make.

import { beforeAll, expect, it } from "vitest";

// Vitest leaves CSS out of modules, so read the file itself (tests run in
// web/). Typed here:
// the browser build has no Node types.
const fs = "node:fs";
const { readFileSync } = (await import(/* @vite-ignore */ fs)) as { readFileSync(path: string, enc: string): string };

beforeAll(() => {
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

it("keeps an approval's or a plan's buttons to 480 on a wide window", () => {
  document.body.innerHTML = `<div class="dock"><div class="btns decide"><button class="btn no">拒绝</button><button class="btn pri">允许</button></div></div>`;
  expect(innerWidth).toBeGreaterThanOrEqual(900);
  expect(getComputedStyle(document.querySelector(".btns.decide")!).maxWidth).toBe("480px");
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
  expect(css).toContain(".home-flow, .chatwrap, .list.dirs, .side .scroll {");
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
    '<div class="home-flow"></div>',
    '<div class="chatwrap"></div>',
    '<div class="list dirs fade-top fade-bottom"></div>',
    '<aside class="side"><div class="scroll"></div></aside>',
  ].join("");
  const homeFlow = getComputedStyle(document.querySelector(".home-flow")!);
  expect(homeFlow.getPropertyValue("--fade-bottom").trim()).toBe("56px");
  expect(homeFlow.getPropertyValue("--fade-bottom-clear").trim()).toBe("calc(90px + env(safe-area-inset-bottom))");
  expect(homeFlow.maskImage).toContain("linear-gradient");

  const chatWrap = getComputedStyle(document.querySelector(".chatwrap")!);
  expect(chatWrap.getPropertyValue("--fade-top").trim()).toBe("24px");
  expect(chatWrap.getPropertyValue("--fade-bottom").trim()).toBe("24px");

  const dirs = getComputedStyle(document.querySelector(".list.dirs")!);
  expect(dirs.getPropertyValue("--fade-top").trim()).toBe("24px");
  expect(dirs.getPropertyValue("--fade-bottom").trim()).toBe("24px");

  const sideScroll = getComputedStyle(document.querySelector(".side .scroll")!);
  expect(sideScroll.getPropertyValue("--fade-bottom").trim()).toBe("24px");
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

it("draws glass opaque when the system asks for less transparency, including wide .desk .glass and .sf-menu", () => {
  const css = readFileSync("src/styles.css", "utf8");
  const reduced = css.split("\n").find((l) => l.startsWith("@media (prefers-reduced-transparency: reduce) { .glass {")) ?? "";
  expect(reduced).toContain("background: var(--pop);");
  expect(reduced).toContain("backdrop-filter: none;");
  expect(css).toContain("@media (prefers-reduced-transparency: reduce) { .desk .glass { background: var(--pop); } }");
  expect(css).toContain("@media (prefers-reduced-transparency: reduce) { .sf-menu { background: var(--pop);");
});

it("uses zero-specificity :where() for specular-rim relative positioning, border on .rcheck-dot for high-contrast, scrollable .tile-pop, and unmasked .chat-stage", () => {
  const css = readFileSync("src/styles.css", "utf8");
  expect(css).toContain(":where(.glass, .gbtn,");
  expect(css).not.toContain(":is(.glass, .gbtn,");
  // #187: press feedback and .desk :disabled keep :is() specificity so phone :active overrides .btn.pri, .fab.pri, .tc .btn, .tdraft .btn, .tstate .btn, .viewer .gbtn, .pbox .acc .tok
  expect(css).toContain(":is(.gbtn, .navbar button.back, .navbar button.more, .fbtn, .ib, .btn:not(.pri):not(.danger),");
  expect(css).toContain(":is(.btn.pri, .fab.pri):active:not(:disabled)");
  expect(css).toContain(".desk :is(button, [role=\"button\"], select, input, textarea):disabled");

  document.body.innerHTML = [
    '<div class="attach-menu glass"></div>',
    '<div class="alt-send-menu glass"></div>',
    '<div class="tstate glass"></div>',
    '<div class="pop"></div>',
    '<div class="desk"><div class="attach-menu glass"></div><div class="alt-send-menu glass"></div></div>',
    '<div class="dpop"></div>',
    '<div class="viewer"><div class="vact"><button class="glass">保存</button></div></div>',
    '<span class="rcheck"><input type="checkbox"><span class="rcheck-dot"></span></span>',
    '<div class="tile-pop"></div>',
    '<div class="chat-stage"><div class="chatwrap"><div class="body chat"></div></div><button class="newmsg">新消息</button></div>',
  ].join("");

  expect(getComputedStyle(document.querySelector(".attach-menu")!).position).toBe("absolute");
  expect(getComputedStyle(document.querySelector(".alt-send-menu")!).position).toBe("absolute");
  expect(getComputedStyle(document.querySelector(".tstate")!).position).toBe("absolute");

  const popBg = getComputedStyle(document.querySelector(".pop")!).backgroundColor;
  expect(popBg).not.toBe("");
  expect(getComputedStyle(document.querySelector(".desk .attach-menu.glass")!).backgroundColor).toBe(popBg);
  expect(getComputedStyle(document.querySelector(".desk .alt-send-menu.glass")!).backgroundColor).toBe(popBg);
  expect(getComputedStyle(document.querySelector(".dpop")!).backgroundColor).toBe(popBg);
  expect(getComputedStyle(document.querySelector(".viewer .vact button")!).justifyContent).toBe("center");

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
