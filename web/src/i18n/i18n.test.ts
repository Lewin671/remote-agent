// @vitest-environment happy-dom
import { afterEach, expect, it, vi } from "vitest";
import vectors from "./locale-vectors.json";
import { localeStore, loadLocale, resolveLocale, t } from "./index";

afterEach(() => { localeStore.overrideForTesting(); localStorage.removeItem("ra.language"); });
it("uses the shared language matching contract", () => {
  for (const vector of vectors) expect(resolveLocale(vector.preference, vector.system)).toBe(vector.expected);
});
it("pins stage 0 to Chinese, including saved English and English system preferences", () => {
  localeStore.setPreference("en");
  expect(localeStore.snapshot()).toBe("zh-CN");
  expect(t("common.cancel")).toBe("取消");
});
it("renders reviewed-source Chinese byte for byte and draft English only with an override", () => {
  expect(t("common.copy")).toBe("复制");
  expect(t("image.attach_failed", { count: 2 })).toBe("2 张图没加上，点图片看原因");
  localeStore.overrideForTesting("en");
  expect(t("common.copy")).toBe("Copy");
  expect(t("image.attach_failed", { count: 2 })).toBe("2 images could not be attached. Tap an image for details.");
  expect(t("image.image_dimensions_are_too_large_resize_it_and_retry")).toBe("Image dimensions are too large. Resize it and retry.");
});
it("selects native plural categories for zero, one, two and a large count", () => {
  expect(t("image.attach_failed", { count: 1 }, "en")).toBe("1 image could not be attached. Tap it for details.");
  for (const count of [0, 2, 1000]) {
    expect(t("image.attach_failed", { count }, "en")).toBe(`${count} images could not be attached. Tap an image for details.`);
    expect(t("image.attach_failed", { count }, "zh-CN")).toBe(`${count} 张图没加上，点图片看原因`);
  }
  expect(() => t("image.attach_failed", { count: -1 })).toThrow("Invalid plural count");
  expect(() => t("image.attach_failed", { count: 1.5 })).toThrow("Invalid plural count");
});
it("memoizes Intl.PluralRules per locale", () => {
  const RealPluralRules = Intl.PluralRules;
  let constructed = 0;
  const spy = vi.spyOn(Intl, "PluralRules").mockImplementation(function (locales?: string | string[], options?: Intl.PluralRulesOptions) {
    constructed++;
    return new RealPluralRules(locales, options);
  } as unknown as typeof Intl.PluralRules);
  try {
    // Prime with a fresh unused locale key? Existing locales may already be cached by earlier tests,
    // so assert repeated calls do not allocate additional instances.
    t("image.attach_failed", { count: 1 }, "en");
    const afterFirst = constructed;
    t("image.attach_failed", { count: 2 }, "en");
    t("image.attach_failed", { count: 5 }, "en");
    expect(constructed).toBe(afterFirst);
  } finally {
    spy.mockRestore();
  }
});
it("notifies subscribers and updates document language", () => {
  let calls = 0;
  const stop = localeStore.subscribe(() => calls++);
  localeStore.overrideForTesting("en");
  expect(document.documentElement.lang).toBe("en");
  expect(calls).toBe(1);
  stop();
  localeStore.overrideForTesting();
  expect(calls).toBe(1);
});
it("supports explicit on-demand locale loading", async () => {
  await loadLocale("en");
  expect(t("common.copy", undefined, "en")).toBe("Copy");
});
// Compile-time contracts checked by the web build, without executing invalid calls.
function typeContracts() {
  // @ts-expect-error unknown key
  t("unknown.key");
  // @ts-expect-error required count
  t("image.attach_failed");
  // @ts-expect-error count type
  t("image.attach_failed", { count: "2" });
  // @ts-expect-error extra parameter
  t("common.cancel", { extra: true });
}
void typeContracts;
