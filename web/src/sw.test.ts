// The service worker's keeping of the page (src/sw.js), run against a
// made-up cache, network and set of open pages.
import { afterEach, expect, it, vi } from "vitest";
import rawSource from "./sw.js?raw";
import { pushContent } from "./sw-notify";
const source = rawSource.replace(/^import .*$/m, "");
function worker(...args: unknown[]) {
  const body = args.pop() as string;
  const fn = new Function("pushContent", ...args as string[], body);
  return (...values: unknown[]) => fn(pushContent, ...values);
}

const PAGE = '<script type="module" src="/assets/index-new.js"></script><link rel="stylesheet" href="/assets/index-new.css">';

type Answer = Response | "stall" | "fail";

function load(answers: Record<string, Answer[]>) {
  const stored = new Map<string, Response>();
  const puts: string[] = [];
  const cache = {
    match: async (key: string | { url: string }) => stored.get(typeof key === "string" ? key : new URL(key.url).pathname)?.clone(),
    put: async (key: string, res: Response) => {
      const body = await res.blob();
      puts.push(key);
      stored.set(key, new Response(body, { status: res.status, statusText: res.statusText, headers: res.headers }));
    },
    keys: async () => [...stored.keys()].map((k) => ({ url: "https://app.example.com" + k })),
    delete: async (key: { url: string }) => stored.delete(new URL(key.url).pathname),
  };
  const asked: string[] = [];
  // Stalled fetches as they are made: the clock moves on only after them,
  // as on a slow machine they come later than the test's own steps.
  let stalls = 0;
  const waiting: [number, () => void][] = [];
  const stalled = (n: number) => new Promise<void>((resolve) => (stalls >= n ? resolve() : waiting.push([n, resolve])));
  const modes: (string | undefined)[] = [];
  const fetch = vi.fn((target: string | { url: string; cache?: string }, init?: { signal?: AbortSignal; cache?: string }) => {
    const path = typeof target === "string" ? target : new URL(target.url).pathname;
    asked.push(path);
    modes.push(typeof target === "string" ? init?.cache : target.cache);
    const a = answers[path]?.shift() ?? "fail";
    if (a === "fail") return Promise.reject(new TypeError("network"));
    if (a === "stall") {
      stalls++;
      for (const [n, resolve] of waiting) if (stalls >= n) resolve();
      return new Promise<Response>((_, reject) => init?.signal?.addEventListener("abort", () => reject(new DOMException("aborted", "AbortError"))));
    }
    return Promise.resolve(a);
  });
  const told: unknown[] = [];
  const handlers: Record<string, (e: unknown) => void> = {};
  const self = {
    addEventListener: (type: string, fn: (e: unknown) => void) => (handlers[type] = fn),
    clients: { matchAll: async () => [{ postMessage: (m: unknown) => told.push(m) }] },
    location: { origin: "https://app.example.com" },
  };
  const caches = { open: async () => cache };
  worker("self", "caches", "fetch", source)(self, caches, fetch);
  // A page asks for the newest build; the answer comes on the port.
  const ask = () =>
    new Promise<unknown>((resolve) => {
      const work: Promise<unknown>[] = [];
      handlers.message({ data: { type: "refresh" }, ports: [{ postMessage: resolve }], waitUntil: (p: Promise<unknown>) => work.push(p) });
    });
  // A page's request for one of its files; the answer, and the work that goes on after it.
  const request = (path: string, cache = "default") => {
    const work: Promise<unknown>[] = [];
    let answer!: Promise<Response>;
    handlers.fetch({
      request: { url: "https://app.example.com" + path, method: "GET", mode: "cors", cache },
      respondWith: (p: Promise<Response>) => (answer = p),
      waitUntil: (p: Promise<unknown>) => work.push(p),
    });
    return { answer, settled: () => Promise.all(work) };
  };
  const navigate = () => {
    const work: Promise<unknown>[] = [];
    let answer!: Promise<Response>;
    handlers.fetch({
      request: { url: "https://app.example.com/", method: "GET", mode: "navigate", cache: "default" },
      respondWith: (p: Promise<Response>) => (answer = p),
      waitUntil: (p: Promise<unknown>) => work.push(p),
    });
    return { answer, settled: () => Promise.all(work) };
  };
  return { stored, puts, asked, modes, told, ask, stalled, request, navigate };
}

const html = () => new Response(PAGE, { headers: { "content-type": "text/html" } });
const js = () => new Response("x", { headers: { "content-type": "text/javascript" } });

afterEach(() => vi.useRealTimers());

it("gives a stalled file up after a while and tries it again", async () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  const sw = load({ "/": [html()], "/assets/index-new.js": ["stall", js()], "/assets/index-new.css": [js()] });
  const answer = sw.ask();
  await sw.stalled(1);
  await vi.advanceTimersByTimeAsync(30_000);
  expect(await answer).toEqual({ ok: true });
  expect(sw.stored.has("/")).toBe(true);
  expect(sw.told).toEqual([{ type: "shell" }]);
});

it("tries a stalled file again past the browser's cache", async () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  const sw = load({ "/": [html()], "/assets/index-new.js": ["stall", js()], "/assets/index-new.css": [js()] });
  const answer = sw.ask();
  await sw.stalled(1);
  await vi.advanceTimersByTimeAsync(30_000);
  await answer;
  const tries = sw.asked.flatMap((path, i) => (path === "/assets/index-new.js" ? [sw.modes[i]] : []));
  expect(tries).toEqual([undefined, "reload"]);
});

it("hands a file not yet kept to the page before it is all in, and keeps it once it is", async () => {
  let finish!: () => void;
  const body = new ReadableStream<Uint8Array>({
    start(controller) {
      controller.enqueue(new TextEncoder().encode("first"));
      finish = () => controller.close();
    },
  });
  const sw = load({ "/assets/core-1.wasm": [new Response(body, { headers: { "content-type": "application/wasm" } })] });
  const req = sw.request("/assets/core-1.wasm");
  const res = await req.answer;
  expect(sw.stored.has("/assets/core-1.wasm")).toBe(false);
  finish();
  expect(await res.text()).toBe("first");
  await req.settled();
  expect(await sw.stored.get("/assets/core-1.wasm")!.text()).toBe("first");
});

it("fetches a kept file anew for a page that asks past the caches, and replaces the copy", async () => {
  const sw = load({ "/assets/core-1.wasm": [new Response("old"), new Response("new")] });
  const first = sw.request("/assets/core-1.wasm");
  await first.answer;
  await first.settled();
  expect(await (await sw.request("/assets/core-1.wasm").answer).text()).toBe("old");
  expect(sw.asked).toHaveLength(1);
  const again = sw.request("/assets/core-1.wasm", "reload");
  expect(await (await again.answer).text()).toBe("new");
  await again.settled();
  expect(sw.modes).toEqual(["default", "reload"]);
  expect(await sw.stored.get("/assets/core-1.wasm")!.text()).toBe("new");
});

it("keeps the old page when one of the new one's files cannot be had", async () => {
  const sw = load({ "/": [html()], "/assets/index-new.js": [js()], "/assets/index-new.css": ["fail", "fail", "fail"] });
  expect(await sw.ask()).toEqual({ ok: false });
  expect(sw.stored.has("/")).toBe(false);
  expect(sw.told).toEqual([]);
});

it("keeps the files of the parts fetched on demand, and the page even when one of them cannot be had", async () => {
  const page = PAGE + '<meta name="on-demand-files" content="/assets/Settings-a.js /assets/Terminal-b.js">';
  const sw = load({
    "/": [new Response(page, { headers: { "content-type": "text/html" } })],
    "/assets/index-new.js": [js()], "/assets/index-new.css": [js()], "/assets/Settings-a.js": [js()], "/assets/Terminal-b.js": ["fail"],
  });
  expect(await sw.ask()).toEqual({ ok: true });
  expect(sw.stored.has("/assets/Settings-a.js")).toBe(true);
  expect(sw.stored.has("/assets/Terminal-b.js")).toBe(false);
  expect(sw.stored.has("/")).toBe(true);
});

it("fetches the files side by side, and once for checks asked together", async () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  const sw = load({ "/": [html()], "/assets/index-new.js": ["stall", js()], "/assets/index-new.css": ["stall", js()] });
  const answers = [sw.ask(), sw.ask()];
  await sw.stalled(2);
  await vi.advanceTimersByTimeAsync(30_000);
  expect(await Promise.all(answers)).toEqual([{ ok: true }, { ok: true }]);
  expect(sw.asked.filter((p) => p === "/")).toHaveLength(1);
  expect(sw.asked.filter((p) => p.startsWith("/assets/"))).toHaveLength(4);
});

it("skips rewriting cached assets and unchanged html on repeat navigations, while writing newly added assets", async () => {
  const pageV1 =
    '<script type="module" src="/assets/index-v1.js"></script><link rel="preload" href="/assets/core-same.wasm">' +
    '<meta name="on-demand-files" content="/assets/Settings-a.js /assets/Terminal-b.js">';
  const pageV2 =
    '<script type="module" src="/assets/index-v2.js"></script><link rel="preload" href="/assets/core-same.wasm">' +
    '<meta name="on-demand-files" content="/assets/Settings-a.js /assets/Terminal-b.js">';
  const htmlRes = (body: string) => new Response(body, { headers: { "content-type": "text/html" } });
  const wasm = () => new Response("wasm-bytes", { headers: { "content-type": "application/wasm" } });
  const sw = load({
    "/": [htmlRes(pageV1), htmlRes(pageV1), htmlRes(pageV1), htmlRes(pageV1), htmlRes(pageV2)],
    "/assets/index-v1.js": [js()],
    "/assets/core-same.wasm": [wasm()],
    "/assets/Settings-a.js": [js()],
    "/assets/Terminal-b.js": ["fail", "fail", "fail", js()],
    "/assets/index-v2.js": [js()],
  });

  // First refresh caches v1 required + available on-demand + "/" and broadcasts "shell".
  expect(await sw.ask()).toEqual({ ok: true });
  expect(sw.puts).toEqual(["/assets/index-v1.js", "/assets/core-same.wasm", "/assets/Settings-a.js", "/"]);
  expect(sw.told).toEqual([{ type: "shell" }]);

  // Repeat navigation with unchanged HTML and no new assets: zero cache.put calls and no redundant broadcast.
  sw.puts.length = 0;
  sw.told.length = 0;
  const nav1 = sw.navigate();
  expect(await (await nav1.answer).text()).toBe(pageV1);
  await nav1.settled();
  expect(sw.puts).toEqual([]);
  expect(sw.told).toEqual([]);

  // Explicit refresh with unchanged HTML still reports { ok: true } so update checks report "latest".
  expect(await sw.ask()).toEqual({ ok: true });
  expect(sw.puts).toEqual([]);
  expect(sw.told).toEqual([]);

  // Repeat navigation when a previously missing on-demand asset becomes available: writes ONLY the new asset.
  const nav2 = sw.navigate();
  await nav2.answer;
  await nav2.settled();
  expect(sw.puts).toEqual(["/assets/Terminal-b.js"]);
  expect(sw.told).toEqual([]);

  // New build sharing core-same.wasm: writes only the new JS and new "/", and broadcasts "shell".
  sw.puts.length = 0;
  const nav3 = sw.navigate();
  await nav3.answer;
  await nav3.settled();
  expect(sw.puts).toEqual(["/assets/index-v2.js", "/"]);
  expect(sw.told).toEqual([{ type: "shell" }]);
});

it("never prunes assets referenced by the current page even if they are older than 120 newer entries", async () => {
  const page =
    '<script type="module" src="/assets/index-active.js"></script><link rel="preload" href="/assets/core-active.wasm">' +
    '<meta name="on-demand-files" content="/assets/Settings-active.js">';
  const sw = load({
    "/": [new Response(page, { headers: { "content-type": "text/html" } })],
    "/assets/lazy-extra.js": [js()],
  });
  const kept = (body: string, contentType: string, at: number) =>
    new Response(body, { headers: { "content-type": contentType, "x-kept-at": String(at) } });

  // Seed current page's assets with very old timestamps (at = 1).
  sw.stored.set("/assets/index-active.js", kept("js", "text/javascript", 1));
  sw.stored.set("/assets/core-active.wasm", kept("wasm", "application/wasm", 1));
  sw.stored.set("/assets/Settings-active.js", kept("settings", "text/javascript", 1));
  // Seed 125 strictly newer unused assets (at = 1000..1124).
  for (let i = 0; i < 125; i++) {
    const id = String(i).padStart(3, "0");
    sw.stored.set(`/assets/unused-${id}.js`, kept("old", "text/javascript", 1000 + i));
  }

  expect(await sw.ask()).toEqual({ ok: true });
  const assetKeys = () => [...sw.stored.keys()].filter((k) => k.startsWith("/assets/"));
  expect(assetKeys()).toHaveLength(120);
  expect(sw.stored.has("/assets/index-active.js")).toBe(true);
  expect(sw.stored.has("/assets/core-active.wasm")).toBe(true);
  expect(sw.stored.has("/assets/Settings-active.js")).toBe(true);
  // 3 active + 117 newest unused kept => unused-000..unused-007 (8 oldest) evicted, unused-008..unused-124 kept.
  expect(sw.stored.has("/assets/unused-007.js")).toBe(false);
  expect(sw.stored.has("/assets/unused-008.js")).toBe(true);
  expect(sw.stored.has("/assets/unused-124.js")).toBe(true);

  // Live fetch of a new asset also prunes without evicting active assets referenced by cached "/".
  const live = sw.request("/assets/lazy-extra.js");
  await live.answer;
  await live.settled();
  expect(assetKeys()).toHaveLength(120);
  expect(sw.stored.has("/assets/index-active.js")).toBe(true);
  expect(sw.stored.has("/assets/core-active.wasm")).toBe(true);
  expect(sw.stored.has("/assets/Settings-active.js")).toBe(true);
  expect(sw.stored.has("/assets/lazy-extra.js")).toBe(true);
  expect(sw.stored.has("/assets/unused-008.js")).toBe(false);
  expect(sw.stored.has("/assets/unused-009.js")).toBe(true);
});

it("signals foreground security sync with no visible notification and routes background security clicks", async () => {
  const handlers: Record<string, (event: any) => void> = {};
  const postMessage = vi.fn(), navigate = vi.fn(), focus = vi.fn();
  const window = { visibilityState: "visible", focused: true, postMessage, navigate, focus };
  const showNotification = vi.fn(), openWindow = vi.fn();
  const self = {
    addEventListener: (kind: string, work: (event: any) => void) => { handlers[kind] = work; },
    clients: { matchAll: async () => [window], openWindow },
    registration: { showNotification }, location: { origin: "https://app.example.com" },
  };
  worker("self", "caches", "fetch", source)(self, {}, vi.fn());
  let work!: Promise<void>;
  const push = { data: { json: () => ({ tag: "/NOTIFY_KIND_SECURITY", body: "security" }) }, waitUntil: (p: Promise<void>) => { work = p; } };
  handlers.push(push); await work;
  expect(postMessage).toHaveBeenCalledWith({ type: "security" });
  expect(showNotification).not.toHaveBeenCalled();
  window.focused = false;
  handlers.push(push); await work;
  expect(showNotification.mock.calls[0][1].data).toEqual({ session: "", security: true });
  handlers.notificationclick({ notification: { data: showNotification.mock.calls[0][1].data, close: vi.fn() }, waitUntil: (p: Promise<void>) => { work = p; } });
  await work;
  expect(navigate).toHaveBeenCalledWith("/#/settings/security");
  expect(openWindow).not.toHaveBeenCalled();
});

it("shows push for a hidden client even when it still has a focused window", async () => {
  const handlers: Record<string, (event: any) => void> = {};
  const showNotification = vi.fn();
  const self = {
    addEventListener: (kind: string, work: (event: any) => void) => { handlers[kind] = work; },
    clients: { matchAll: async () => [{ visibilityState: "hidden", focused: true }] },
    registration: { showNotification }, location: { origin: "https://app.example.com" },
  };
  worker("self", "caches", "fetch", source)(self, {}, vi.fn());
  let work!: Promise<void>;
  handlers.push({ data: { json: () => ({ tag: "s/NOTIFY_KIND_ATTENTION", body: "attention" }) }, waitUntil: (p: Promise<void>) => { work = p; } });
  await work;
  expect(showNotification).toHaveBeenCalledOnce();
});

// Run the actual push listener, so restoring the old early return fails here.
type PushWindow = { url: string; visibilityState: string; focused: boolean };
function pushWorker(windows: PushWindow[]) {
  const handlers: Record<string, (event: any) => void> = {};
  const showNotification = vi.fn();
  const self = {
    addEventListener: (kind: string, work: (event: any) => void) => { handlers[kind] = work; },
    clients: { matchAll: async () => windows.map((w) => ({ ...w, postMessage: vi.fn() })) },
    registration: { showNotification }, location: { origin: "https://app.example.com" },
  };
  worker("self", "caches", "fetch", source)(self, {}, vi.fn());
  return {
    showNotification,
    push: async (kind: string, session = "target-session", event = "scheduled:1") => {
      let work!: Promise<void>;
      handlers.push({ data: { json: () => ({ title: "remote-agent", tag: session + (kind === "NOTIFY_KIND_SCHEDULED" ? "/" + event : "") + "/" + kind, session, body: "定时任务有新结果" }) }, waitUntil: (p: Promise<void>) => { work = p; } });
      await work;
    },
  };
}

const pushWindows = [
  { name: "home", route: "", focused: true, visible: true, viewing: false },
  { name: "another session", route: "s/other-session", focused: true, visible: true, viewing: false },
  { name: "this session", route: "s/target-session", focused: true, visible: true, viewing: true },
  { name: "unfocused session", route: "s/target-session", focused: false, visible: true, viewing: false },
  { name: "hidden session", route: "s/target-session", focused: true, visible: false, viewing: false },
  { name: "session ID prefix", route: "s/target-session-more", focused: true, visible: true, viewing: false },
  { name: "session child route", route: "s/target-session/approval", focused: true, visible: true, viewing: false },
  { name: "encoded session", route: "s/%74arget-session", focused: true, visible: true, viewing: true },
  { name: "invalid encoding", route: "s/%not-encoded", focused: true, visible: true, viewing: false },
];
for (const kind of ["NOTIFY_KIND_SCHEDULED", "NOTIFY_KIND_ATTENTION", "NOTIFY_KIND_TURN_ENDED", "NOTIFY_KIND_SECURITY"]) {
  it.each(pushWindows)(`${kind} foreground delivery on $name`, async (w) => {
    const sw = pushWorker([{ url: "https://app.example.com/#/" + w.route, visibilityState: w.visible ? "visible" : "hidden", focused: w.focused }]);
    await sw.push(kind);
    const suppressed = kind === "NOTIFY_KIND_SCHEDULED" ? w.viewing : w.visible && w.focused;
    expect(sw.showNotification).toHaveBeenCalledTimes(suppressed ? 0 : 1);
    if (!suppressed) {
      expect(sw.showNotification).toHaveBeenCalledWith("remote-agent", expect.objectContaining({
        body: "定时任务有新结果", tag: "target-session/" + (kind === "NOTIFY_KIND_SCHEDULED" ? "scheduled:1/" : "") + kind,
        data: { session: "target-session", security: kind === "NOTIFY_KIND_SECURITY" },
      }));
    }
  });
}

it("scheduled push checks focus and route on the same window", async () => {
  const sw = pushWorker([
    { url: "https://app.example.com/#/", visibilityState: "visible", focused: true },
    { url: "https://app.example.com/#/s/target-session", visibilityState: "visible", focused: false },
  ]);
  await sw.push("NOTIFY_KIND_SCHEDULED");
  expect(sw.showNotification).toHaveBeenCalledOnce();
});

it("scheduled push is suppressed when any focused visible window opens the exact session", async () => {
  const sw = pushWorker([
    { url: "https://app.example.com/#/", visibilityState: "visible", focused: false },
    { url: "https://app.example.com/#/s/target-session", visibilityState: "visible", focused: true },
  ]);
  await sw.push("NOTIFY_KIND_SCHEDULED");
  expect(sw.showNotification).not.toHaveBeenCalled();
});

it("scheduled push without a session or with an invalid client URL still shows", async () => {
  const sw = pushWorker([{ url: "invalid-url", visibilityState: "visible", focused: true }]);
  await sw.push("NOTIFY_KIND_SCHEDULED");
  await sw.push("NOTIFY_KIND_SCHEDULED", "");
  expect(sw.showNotification).toHaveBeenCalledTimes(2);
});

it("scheduled event tags retain separate results and replace only redelivery of the same event", async () => {
  const sw = pushWorker([{ url: "https://app.example.com/#/", visibilityState: "visible", focused: true }]);
  await sw.push("NOTIFY_KIND_SCHEDULED", "target-session", "scheduled:7");
  await sw.push("NOTIFY_KIND_SCHEDULED", "target-session", "scheduled:8");
  await sw.push("NOTIFY_KIND_SCHEDULED", "target-session", "scheduled:7");
  expect(sw.showNotification).toHaveBeenCalledTimes(3);
  const tags = sw.showNotification.mock.calls.map((call) => call[1].tag);
  expect(new Set(tags).size).toBe(2);
  expect(tags[0]).toBe(tags[2]);
  expect(tags[0]).not.toBe(tags[1]);
  for (const [, options] of sw.showNotification.mock.calls) expect(options.data).toEqual({ session: "target-session", security: false });
});

it("does not wait for old tabs to close before activating and claiming clients", async () => {
  const handlers: Record<string, (e?: any) => void> = {};
  const skipWaiting = vi.fn(), claim = vi.fn().mockResolvedValue(undefined), waitUntil = vi.fn();
  worker("self", "caches", "fetch", source)({ addEventListener: (type: string, fn: (e?: any) => void) => { handlers[type] = fn; }, skipWaiting, clients: { claim } }, {}, vi.fn());
  handlers.install();
  handlers.activate({ waitUntil });
  expect(skipWaiting).toHaveBeenCalledOnce();
  expect(claim).toHaveBeenCalledOnce();
  expect(waitUntil).toHaveBeenCalledOnce();
  await waitUntil.mock.calls[0][0];
});

it("first activation claims clients without navigating pages or fetching a replacement document", async () => {
  const handlers: Record<string, (e?: any) => void> = {};
  const navigate = vi.fn(), fetch = vi.fn();
  const self = { addEventListener: (kind: string, fn: (e?: any) => void) => { handlers[kind] = fn; }, clients: { claim: async () => {}, matchAll: async () => [{ url: "https://app.example.com/#/tasks", navigate }] } };
  worker("self", "caches", "fetch", source)(self, {}, fetch);
  let work!: Promise<void>;
  handlers.activate({ waitUntil: (pending: Promise<void>) => { work = pending; } });
  await work;
  expect(navigate).not.toHaveBeenCalled();
  expect(fetch).not.toHaveBeenCalled();
});

it("opens the computer's status when a disk notification is clicked, in an open window or a new one", async () => {
  const handlers: Record<string, (event: any) => void> = {};
  const navigate = vi.fn(), focus = vi.fn(), openWindow = vi.fn();
  let windows: unknown[] = [{ focus, navigate }];
  const self = {
    addEventListener: (kind: string, work: (event: any) => void) => { handlers[kind] = work; },
    clients: { matchAll: async () => windows, openWindow }, location: { origin: "https://app.example.com" },
  };
  worker("self", "caches", "fetch", source)(self, {}, vi.fn());
  const click = async () => {
    let work!: Promise<void>;
    handlers.notificationclick({ notification: { data: { machineStatus: "mac/1" }, close: vi.fn() }, waitUntil: (p: Promise<void>) => { work = p; } });
    await work;
  };
  await click();
  expect(navigate).toHaveBeenCalledWith("/#/machine-status/mac%2F1");
  windows = [];
  await click();
  expect(openWindow).toHaveBeenCalledWith("/#/machine-status/mac%2F1");
});
