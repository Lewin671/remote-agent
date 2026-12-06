import { describe, expect as want, it } from "vitest";
import {
  checkServer,
  fromHex,
  hex,
  newRequestID,
} from "./crypto";
import { concat, utf8 } from "./test/bytes";

describe("web crypto helpers", () => {
  it("encodes hex, utf8, concat, and random request IDs", () => {
    const raw = utf8("hello");
    const joined = concat(raw, new Uint8Array([0, 255]));
    want(fromHex(hex(joined))).toEqual(joined);
    want(newRequestID()).toMatch(/^[0-9a-f]{32}$/);
  });

  it("enforces HTTPS except local origins in checkServer", () => {
    want(checkServer("https://relay.example.com/")).toBe("https://relay.example.com");
    want(checkServer("http://127.0.0.1:8080")).toBe("http://127.0.0.1:8080");
    want(() => checkServer("http://relay.example.com")).toThrow();
    want(() => checkServer("https://user:pass@relay.example.com")).toThrow();
  });
});