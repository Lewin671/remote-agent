import { afterEach, describe, expect, it } from "vitest";
import { describeBrowser } from "./devices";
import { localeStore } from "./i18n";

describe("device browser description", () => {
  afterEach(() => {
    localeStore.overrideForTesting(undefined);
  });

  it("describes this browser without its version", () => {
    expect(describeBrowser("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0 Safari/537.36")).toBe("Chrome on macOS");
    expect(describeBrowser("Mozilla/5.0 (iPhone; CPU iPhone OS 19_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/19.0 Mobile/15E148 Safari/604.1")).toBe("Safari on iOS");
  });

  it("localizes unknown browsers using the active locale instead of hardcoding zh-CN", async () => {
    await localeStore.overrideForTesting("en");
    expect(describeBrowser("CustomUA/1.0 (Linux)")).toBe("Browser on Linux");
    await localeStore.overrideForTesting("zh-CN");
    expect(describeBrowser("CustomUA/1.0 (Linux)")).toBe("浏览器 on Linux");
  });
});
