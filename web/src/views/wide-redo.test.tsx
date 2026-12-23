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
