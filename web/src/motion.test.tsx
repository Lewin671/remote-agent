// @vitest-environment happy-dom
// What may play an entrance (useFresh), and the stylesheet's motion tokens.
// The animations themselves need a browser; see docs/design-system.md §4.
import { act, useRef } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import { Swap, useFresh, useHeightFlip } from "./motion";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

type Opts = Parameters<typeof useFresh>[2];

/** Renders useFresh over a list that changes step by step; returns the keys
 * it called fresh after each step. */
async function run(steps: { keys: string[]; armed?: boolean }[], opts?: Opts): Promise<string[][]> {
  const host = document.createElement("div");
  const root = createRoot(host);
  const out: string[][] = [];
  function Probe({ keys, armed }: { keys: string[]; armed: boolean }) {
    const fresh = useFresh(keys, armed, opts);
    out.push(keys.filter(fresh));
    return null;
  }
  try {
    for (const s of steps) await act(async () => root.render(<Probe keys={s.keys} armed={s.armed ?? true} />));
  } finally {
    await act(async () => root.unmount());
  }
  return out;
}

it("plays nothing for what a list opens with", async () => {
  expect((await run([{ keys: ["a", "b", "c"] }]))[0]).toEqual([]);
});

it("plays the entrance of a row that arrives at the end", async () => {
  const r = await run([{ keys: ["a", "b"] }, { keys: ["a", "b", "c"] }]);
  expect(r[1]).toEqual(["c"]);
});

it("plays nothing for older rows loaded above", async () => {
  const r = await run([{ keys: ["c", "d"] }, { keys: ["a", "b", "c", "d"] }]);
  expect(r[1]).toEqual([]);
});

it("plays nothing for a burst, which is a load", async () => {
  const many = Array.from({ length: 20 }, (_, i) => "n" + i);
  const r = await run([{ keys: ["a"] }, { keys: ["a", ...many] }]);
  expect(r[1]).toEqual([]);
});

it("plays nothing while what is shown is still incomplete", async () => {
  const r = await run([{ keys: ["a"], armed: false }, { keys: ["a", "b"], armed: false }, { keys: ["a", "b", "c"] }]);
  expect(r[1]).toEqual([]);
  expect(r[2]).toEqual(["c"]);
});

it("keeps a row's entrance on across later renders, so its class is not taken away mid-play", async () => {
  const r = await run([{ keys: ["a"] }, { keys: ["a", "b"] }, { keys: ["a", "b"] }]);
  expect(r[1]).toEqual(["b"]);
  expect(r[2]).toEqual(["b"]);
});

// The stylesheet is where durations and the curve live (design-system §4 动效).
// Vitest leaves CSS out of modules, so the file itself is read (tests run in
// web/); typed here because the browser build has no Node types.
const fs = "node:fs";
const { readFileSync } = (await import(/* @vite-ignore */ fs)) as { readFileSync(path: string, enc: string): string };
const css = readFileSync("src/styles.css", "utf8");

it("defines the three durations, the exits at 0.8 of them and one curve", () => {
  for (const decl of [
    "--m-fast: 120ms", "--m-base: 200ms", "--m-slow: 280ms",
    "--m-fast-out: 96ms", "--m-base-out: 160ms", "--m-slow-out: 224ms",
    "--ease-out: cubic-bezier(.2, .8, .2, 1)", "--ease-in: ease-in",
  ])
    expect(css).toContain(decl);
});

it("takes distance, scale and size out under reduced motion, and keeps fades to 120ms", () => {
  const block = /@media \(prefers-reduced-motion: reduce\) \{\s*:root \{([^}]*)\}/.exec(css)?.[1] ?? "";
  for (const decl of ["--m-base: 120ms", "--m-slow: 120ms", "--m-size: 0ms", "--m-dy: 0px", "--m-dy-lg: 0px", "--m-slide: 0%", "--m-scale: 1"])
    expect(block).toContain(decl);
});

it("writes no duration or curve of its own in the motion rules", () => {
  // Everything that moves takes its time and curve from the variables.
  const motion = css.slice(css.indexOf("/* ---------- motion"));
  const literal = motion.match(/(?:animation|transition)[^;{}]*?\b\d*\.?\d+m?s\b/g) ?? [];
  expect(literal.filter((x) => !x.includes("var(")).filter((x) => !/animation-duration/.test(x))).toEqual([]);
});

it("copies the old content of a swap only for the render that changes its key", async () => {
  vi.stubEnv("MODE", "production");
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  // Copies of the swap's content: what the DOM itself clones inside is not counted.
  const copied: string[] = [];
  const real = Node.prototype.cloneNode;
  const clones = vi.spyOn(Node.prototype, "cloneNode").mockImplementation(function (this: Node, deep?: boolean) {
    if (this instanceof HTMLElement && this.classList.contains("mo-swap-cur")) copied.push(this.textContent ?? "");
    return real.call(this, deep);
  });
  try {
    const page = (k: string, text: string) => <Swap k={k}><b>{text}</b></Swap>;
    await act(async () => root.render(page("send", "a")));
    for (const text of ["b", "c", "d", "e"]) await act(async () => root.render(page("send", text)));
    // Drawn again with the same key: nothing is copied.
    expect(copied).toEqual([]);
    await act(async () => root.render(page("stop", "x")));
    expect(copied).toEqual(["e"]);
    // What it leaves by is the content it had, and the new one is in place.
    expect(host.querySelector(".mo-swap-out")?.textContent).toBe("e");
    expect(host.querySelector(".mo-swap-cur")?.textContent).toBe("x");
  } finally {
    clones.mockRestore();
    vi.unstubAllEnvs();
    await act(async () => root.unmount());
    host.remove();
  }
});

it("useHeightFlip performs zero DOM clones while idle instead of polling on a 500ms interval", async () => {
  vi.useFakeTimers();
  vi.stubEnv("MODE", "production");
  const origRO = globalThis.ResizeObserver;
  vi.stubGlobal("ResizeObserver", class {
    observe() {}
    unobserve() {}
    disconnect() {}
  });
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  function Box({ label }: { label: string }) {
    const ref = useRef<HTMLDivElement>(null);
    useHeightFlip(ref);
    return <div ref={ref}><div className="card">{label}</div></div>;
  }
  const cloneSpy = vi.spyOn(Node.prototype, "cloneNode");
  try {
    await act(async () => root.render(<Box label="initial" />));
    // Clear the initial mount snapshot; idle time must incur zero clones.
    cloneSpy.mockClear();
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000); });
    expect(cloneSpy).not.toHaveBeenCalled();

    // A content mutation refreshes the snapshot once after throttle, then stays idle.
    await act(async () => root.render(<Box label="updated" />));
    await act(async () => { await vi.advanceTimersByTimeAsync(500); });
    const afterMutation = cloneSpy.mock.calls.length;
    expect(afterMutation).toBeGreaterThan(0);

    await act(async () => { await vi.advanceTimersByTimeAsync(10_000); });
    expect(cloneSpy.mock.calls.length).toBe(afterMutation);
  } finally {
    cloneSpy.mockRestore();
    vi.stubGlobal("ResizeObserver", origRO);
    vi.unstubAllEnvs();
    vi.useRealTimers();
    await act(async () => root.unmount());
    host.remove();
  }
});
