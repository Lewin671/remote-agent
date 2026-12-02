// The loading of the core's parts (wasm-load.ts), against a made-up network.
import { afterEach, expect, it, vi } from "vitest";
import { t } from "../i18n";
import { loadCoreWasm } from "./wasm-load";

afterEach(() => vi.useRealTimers());

const bytes = (text: string) => new TextEncoder().encode(text);
const whole = (text: string) => new Response(bytes(text));
// A part whose copy was cut short: it begins, then brings nothing more.
const cutShort = (text: string, headers?: HeadersInit) =>
  new Response(new ReadableStream<Uint8Array>({ start: (controller) => controller.enqueue(bytes(text)) }), { headers });
const instantiate = async (response: Promise<Response>) => (await response).text();

it("gives a stalled part up and loads all parts again past the caches", async () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  const asked: [string, RequestCache | undefined][] = [];
  const signals: AbortSignal[] = [];
  const fetch = async (url: string, init: RequestInit) => {
    asked.push([url, init.cache]);
    signals.push(init.signal!);
    if (init.cache === "reload") return whole(url);
    return url === "b" ? cutShort("b-half") : whole(url);
  };
  const loaded = loadCoreWasm({ urls: ["a", "b"], fetch, instantiate, pastCaches: false });
  await vi.advanceTimersByTimeAsync(15_000);
  expect(await loaded).toBe("ab");
  expect(asked).toEqual([["a", undefined], ["b", undefined], ["a", "reload"], ["b", "reload"]]);
  expect(signals.map((s) => s.aborted)).toEqual([true, true, false, false]);
});

it("gives up a request that is never answered", async () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  const fetch = (url: string, init: RequestInit) =>
    init.cache === "reload" ? Promise.resolve(whole(url)) : new Promise<Response>(() => undefined);
  const loaded = loadCoreWasm({ urls: ["a"], fetch, instantiate, pastCaches: false });
  await vi.advanceTimersByTimeAsync(30_000);
  expect(await loaded).toBe("a");
});

it("goes past the caches at once after an earlier failure, and fails with the cause when that fails too", async () => {
  const asked: (RequestCache | undefined)[] = [];
  const fetch = async (_url: string, init: RequestInit) => {
    asked.push(init.cache);
    throw new TypeError("offline");
  };
  await expect(loadCoreWasm({ urls: ["a"], fetch, instantiate, pastCaches: true })).rejects.toThrow("offline");
  await expect(loadCoreWasm({ urls: ["a"], fetch, instantiate, pastCaches: false })).rejects.toThrow("offline");
  expect(asked).toEqual(["reload", undefined, "reload"]);
});

it("says the download stalled when it does so past the caches too", async () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  const loaded = loadCoreWasm({ urls: ["a"], fetch: async () => cutShort("half"), instantiate, pastCaches: false });
  const failure = expect(loaded).rejects.toThrow(t("errors.core_download_stalled"));
  await vi.advanceTimersByTimeAsync(30_000);
  await failure;
});

it("detects a stall on a single-part application/wasm response and retries past the caches", async () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  const asked: [string, RequestCache | undefined][] = [];
  const signals: AbortSignal[] = [];
  const wasmHeaders = { "Content-Type": "application/wasm" };
  const fetch = async (url: string, init: RequestInit) => {
    asked.push([url, init.cache]);
    signals.push(init.signal!);
    if (init.cache === "reload") return new Response(bytes(url), { headers: wasmHeaders });
    return cutShort("half", wasmHeaders);
  };
  let contentType: string | null = null;
  const loaded = loadCoreWasm({
    urls: ["core.wasm"],
    fetch,
    instantiate: async (response) => {
      const res = await response;
      contentType = res.headers.get("content-type");
      return res.text();
    },
    pastCaches: false,
  });
  await vi.advanceTimersByTimeAsync(15_000);
  expect(await loaded).toBe("core.wasm");
  expect(contentType).toBe("application/wasm");
  expect(asked).toEqual([["core.wasm", undefined], ["core.wasm", "reload"]]);
  expect(signals.map((s) => s.aborted)).toEqual([true, false]);
});
