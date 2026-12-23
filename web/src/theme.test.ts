// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from "vitest";
import { chunkMissing, fetchAhead, watchChunks } from "./chunks";
import { applyPalette, applyTheme, getPalette, getTheme, PALETTES, setPalette, setTheme, setWallKind, shiftedWeights, watchThemeColorViewport } from "./theme";
import { getView, setView } from "./view";

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  localStorage.clear();
  document.head.innerHTML = "";
  delete document.documentElement.dataset.theme;
  delete document.documentElement.dataset.palette;
  delete document.documentElement.dataset.themeSwitch;
  delete document.documentElement.dataset.wall;
});

describe("shiftedWeights", () => {
  it("keeps the mockup's weights on Apple devices", () => {
    expect(shiftedWeights("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/140.0 Safari/537.36")).toBe(false);
    expect(shiftedWeights("Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148")).toBe(false);
  });
  it("shifts them where Chinese comes from Noto or YaHei", () => {
    expect(shiftedWeights("Mozilla/5.0 (Linux; Android 16; Pixel 9) AppleWebKit/537.36 Chrome/140.0 Mobile Safari/537.36")).toBe(true);
    expect(shiftedWeights("Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/140.0 Safari/537.36")).toBe(true);
  });
});

describe("palette and theme-color synchronization", () => {
  it("defaults to blue, persists ra-palette, and updates theme-color without transition", () => {
    document.head.innerHTML = [
      '<meta name="theme-color" content="#000000" media="(prefers-color-scheme: light)">',
      '<meta name="theme-color" content="#000000" media="(prefers-color-scheme: dark)">',
    ].join("");
    const metas = () => [...document.querySelectorAll<HTMLMetaElement>('meta[name="theme-color"]')].map((m) => m.content);

    expect(PALETTES).toEqual(["blue", "teal", "green", "gray", "wine"]);
    expect(getPalette()).toBe("blue");
    applyTheme();
    expect(document.documentElement.dataset.palette).toBe("blue");
    expect(metas()).toEqual(["#e0f0fe", "#0a2758"]);

    const frames: FrameRequestCallback[] = [];
    vi.stubGlobal("requestAnimationFrame", (cb: FrameRequestCallback) => {
      frames.push(cb);
      return frames.length;
    });

    setPalette("wine");
    expect(localStorage.getItem("ra-palette")).toBe("wine");
    expect(document.documentElement.dataset.palette).toBe("wine");
    expect(document.documentElement.dataset.themeSwitch).toBe("");
    expect(metas()).toEqual(["#fce9ea", "#44192a"]);

    // Flush the double rAF guard.
    frames.shift()?.(0);
    expect(document.documentElement.dataset.themeSwitch).toBe("");
    frames.shift()?.(16);
    expect(document.documentElement.dataset.themeSwitch).toBeUndefined();

    setTheme("dark");
    expect(metas()).toEqual(["#44192a", "#44192a"]);
    setPalette("teal");
    expect(metas()).toEqual(["#00313f", "#00313f"]);
    setTheme("light");
    expect(metas()).toEqual(["#def3f4", "#def3f4"]);

    localStorage.setItem("ra-palette", "unknown");
    expect(getPalette()).toBe("blue");
    applyPalette();
    expect(document.documentElement.dataset.palette).toBe("blue");
  });

  it("uses topHome and topRead on narrow screens and switches back to base when crossing 900px", () => {
    document.head.innerHTML = [
      '<meta name="theme-color" content="#000000" media="(prefers-color-scheme: light)">',
      '<meta name="theme-color" content="#000000" media="(prefers-color-scheme: dark)">',
    ].join("");
    const metas = () => [...document.querySelectorAll<HTMLMetaElement>('meta[name="theme-color"]')].map((m) => m.content);

    let wide = false;
    const listeners = new Set<() => void>();
    vi.stubGlobal("matchMedia", (q: string) => ({
      matches: q.includes("min-width: 900px") ? wide : false,
      media: q,
      addEventListener: (_: string, cb: () => void) => listeners.add(cb),
      removeEventListener: (_: string, cb: () => void) => listeners.delete(cb),
    }));

    const stop = watchThemeColorViewport();
    try {
      applyTheme("auto", "blue");
      expect(metas()).toEqual(["#a8ddfd", "#2787c1"]);

      setWallKind("read");
      expect(metas()).toEqual(["#c2e3fb", "#0a5488"]);

      wide = true;
      for (const cb of listeners) cb();
      expect(metas()).toEqual(["#e0f0fe", "#0a2758"]);

      wide = false;
      for (const cb of listeners) cb();
      expect(metas()).toEqual(["#c2e3fb", "#0a5488"]);

      setWallKind("home");
      expect(metas()).toEqual(["#a8ddfd", "#2787c1"]);
    } finally {
      stop();
    }
  });
});

describe("restricted Web Storage guards and scoped fetchAhead", () => {
  it("tolerates throwing localStorage/sessionStorage in theme, palette, view, and chunks", async () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => { throw new Error("SecurityError"); });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new Error("SecurityError"); });
    vi.spyOn(Storage.prototype, "removeItem").mockImplementation(() => { throw new Error("SecurityError"); });
    const reloadSpy = vi.spyOn(location, "reload").mockImplementation(() => undefined);

    expect(getTheme()).toBe("auto");
    expect(getPalette()).toBe("blue");
    expect(() => setTheme("dark")).not.toThrow();
    expect(() => setPalette("green")).not.toThrow();
    expect(getView()).toBe("chat");
    expect(() => setView("split")).not.toThrow();
    await expect(chunkMissing(true)).resolves.toBe(true);
    expect(reloadSpy).toHaveBeenCalledTimes(1);
  });

  it("scopes fetchAhead suppression to individual part() calls, not across idle() sleeps", async () => {
    vi.useFakeTimers();
    const reloadSpy = vi.spyOn(location, "reload").mockImplementation(() => undefined);
    sessionStorage.clear();
    let runIdle!: () => void;
    vi.stubGlobal("requestIdleCallback", (cb: () => void) => {
      runIdle = cb;
      return 1;
    });
    watchChunks();
    const part = vi.fn(async () => undefined);
    fetchAhead([part], 10);

    // Advance past `after`, now suspended inside `await idle()`.
    await vi.advanceTimersByTimeAsync(10);
    expect(part).not.toHaveBeenCalled();

    // A preloadError fired during the idle() wait is a real user navigation and MUST trigger reload.
    window.dispatchEvent(new Event("vite:preloadError"));
    await Promise.resolve();
    await Promise.resolve();
    expect(reloadSpy).toHaveBeenCalledTimes(1);

    runIdle();
    await Promise.resolve();
    expect(part).toHaveBeenCalledTimes(1);
  });
});
