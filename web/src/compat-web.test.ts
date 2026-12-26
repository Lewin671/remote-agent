import { describe, expect, it } from "vitest";
import { compatWebBase, compatWebHref, isArchivedWeb, normalizeBasePath, protocolMismatchWebAction } from "./compat-web";

describe("compat-web", () => {
  it("normalizes root and subpath bases", () => {
    expect(normalizeBasePath(undefined)).toBe("/");
    expect(normalizeBasePath("")).toBe("/");
    expect(normalizeBasePath("/")).toBe("/");
    expect(normalizeBasePath("p18")).toBe("/p18/");
    expect(normalizeBasePath("/p18/")).toBe("/p18/");
  });

  it("identifies archived subpath builds and offers compat base only on root", () => {
    expect(isArchivedWeb("/")).toBe(false);
    expect(isArchivedWeb("/p18/")).toBe(true);
    expect(compatWebBase("18", "/")).toBe("/p18/");
    expect(compatWebBase("18", "/p18/")).toBeUndefined();
    expect(compatWebBase("", "/")).toBeUndefined();
    expect(compatWebBase("abc", "/")).toBeUndefined();
  });

  it("preserves query string and hash route when switching between root and compat base", () => {
    const loc = { search: "?lang=en", hash: "#/s/abc123" };
    expect(compatWebHref("/p18/", loc)).toBe("/p18/?lang=en#/s/abc123");
    expect(compatWebHref("/", loc)).toBe("/?lang=en#/s/abc123");
  });

  it("classifies signed protocol_mismatch values into compat/latest web actions", () => {
    expect(protocolMismatchWebAction(-1, "18", "/")).toBe("open_compat");
    expect(protocolMismatchWebAction(-1, "", "/")).toBeUndefined();
    expect(protocolMismatchWebAction(-1, "18", "/p18/")).toBeUndefined();

    expect(protocolMismatchWebAction(1, "18", "/p18/")).toBe("open_latest");
    expect(protocolMismatchWebAction(1, "18", "/")).toBeUndefined();
    expect(protocolMismatchWebAction(0, "18", "/")).toBeUndefined();
    expect(protocolMismatchWebAction(undefined, "18", "/")).toBeUndefined();
  });
});
