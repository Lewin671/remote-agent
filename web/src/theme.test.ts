// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from "vitest";
import { chunkMissing, fetchAhead, watchChunks } from "./chunks";
import { getTheme, setTheme, shiftedWeights } from "./theme";
import { getView, setView } from "./view";

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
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

describe("restricted Web Storage guards and scoped fetchAhead", () => {
  it("tolerates throwing localStorage/sessionStorage in theme, view, and chunks", async () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => { throw new Error("SecurityError"); });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new Error("SecurityError"); });
    vi.spyOn(Storage.prototype, "removeItem").mockImplementation(() => { throw new Error("SecurityError"); });
    const reloadSpy = vi.spyOn(location, "reload").mockImplementation(() => undefined);

    expect(getTheme()).toBe("auto");
    expect(() => setTheme("dark")).not.toThrow();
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
