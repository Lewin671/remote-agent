// @vitest-environment happy-dom
import { act, createRef } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { VirtuosoMockContext } from "react-virtuoso";
import type { Remote } from "../remote";
import { HistoryRows } from "./HistoryRows";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let root: Root | undefined;
let host: HTMLElement;
beforeEach(() => { vi.useFakeTimers(); });
afterEach(() => { act(() => root?.unmount()); host?.remove(); root = undefined; vi.useRealTimers(); });

const flushFrames = async (ms = 20) => {
  await act(async () => { await vi.advanceTimersByTimeAsync(ms); });
};

const waitUntil = async (check: () => void, { maxSteps = 50, stepMs = 20 } = {}) => {
  let lastError: unknown;
  for (let i = 0; i < maxSteps; i++) {
    await flushFrames(stepMs);
    try {
      check();
      return;
    } catch (err) {
      lastError = err;
    }
  }
  throw lastError;
};

it("mounts a bounded window of a long history, including the pending footer", async () => {
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  const scroller = createRef<HTMLDivElement>();
  const remote = { scroll: new Map() } as unknown as Remote;
  const items = Array.from({ length: 10000 }, (_, i) => ({ key: String(i), text: "message " + (i + 1) }));
  const page = (rows: typeof items) => <VirtuosoMockContext.Provider value={{ viewportHeight: 600, itemHeight: 60 }}>
    <div ref={(el) => {
      scroller.current = el;
      if (!el) return;
      Object.defineProperties(el, {
        offsetHeight: { configurable: true, get: () => 600 },
        scrollHeight: { configurable: true, get: () => Number.parseFloat((el.querySelector(".virtual-history") as HTMLElement)?.style.height || "600") },
      });
      el.getBoundingClientRect = () => new DOMRect(0, 0, 600, 600);
      el.scrollTo = (options) => { if (typeof options === "object") el.scrollTop = options.top ?? 0; el.dispatchEvent(new Event("scroll")); };
    }}><HistoryRows items={rows} render={(it) => <p>{it.text}</p>} scroller={scroller} remote={remote} sid="s" follow={() => true} loaded ready header={<p>start</p>} footer={<p>pending message</p>} /></div>
  </VirtuosoMockContext.Provider>;
  await act(async () => root!.render(page(items)));
  await waitUntil(() => expect(host.textContent).toContain("message 10000"));
  expect(host.querySelectorAll('[data-item-index]').length).toBeLessThan(40);
  expect(host.textContent).toContain("pending message");
  expect(host.querySelectorAll("p").length).toBeLessThan(40);
  await act(async () => root!.render(page([...items, { key: "10000", text: "message 10001" }])));
  await waitUntil(() => expect(host.textContent).toContain("message 10001"));
  expect(host.querySelectorAll('[data-item-index]').length).toBeLessThan(40);
});

it("keeps short history and empty history headers and footers visible", async () => {
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  const scroller = createRef<HTMLDivElement>(); const remote = { scroll: new Map() } as unknown as Remote;
  const page = (items: {key:string}[]) => <div ref={scroller}><HistoryRows items={items} render={(it) => <p>{it.key}</p>} scroller={scroller} remote={remote} sid="s" follow={() => true} loaded ready header={<p>start</p>} footer={<p>pending</p>} /></div>;
  await act(async () => root!.render(page([])));
  expect(host.textContent).toBe("startpending");
  await act(async () => root!.render(page([{ key: "hello" }])));
  expect(host.textContent).toBe("starthellopending");
});

it("preserves the reading row when a small history crosses the virtual threshold", async () => {
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  const scroller = createRef<HTMLDivElement>(); const remote = { scroll: new Map() } as unknown as Remote;
  let following = true;
  const rows = Array.from({ length: 100 }, (_, i) => ({ key: String(i), text: "row " + (i + 1) }));
  const page = (items: typeof rows) => <VirtuosoMockContext.Provider value={{ viewportHeight: 600, itemHeight: 60 }}><div ref={(el) => {
    scroller.current = el; if (!el) return;
    Object.defineProperties(el, {
      offsetHeight: { configurable: true, get: () => 600 },
      scrollHeight: { configurable: true, get: () => Number.parseFloat((el.querySelector(".virtual-history") as HTMLElement)?.style.height || "6120") || 6120 },
    });
    el.getBoundingClientRect = () => new DOMRect(0, 0, 600, 600);
    el.scrollTo = (options) => { if (typeof options === "object") el.scrollTop = options.top ?? 0; el.dispatchEvent(new Event("scroll")); };
  }}><HistoryRows items={items} render={(it) => <p>{it.text}</p>} scroller={scroller} remote={remote} sid="s" follow={() => following} loaded ready header={<p>start</p>} footer={<p>pending</p>} /></div></VirtuosoMockContext.Provider>;
  await act(async () => root!.render(page(rows)));
  scroller.current!.scrollTop = 1230;
  following = false;
  remote.scroll.set("s", { top: 1230, stick: false });
  for (const el of host.querySelectorAll<HTMLElement>("[data-history-index]")) {
    const index = Number(el.dataset.historyIndex);
    el.getBoundingClientRect = () => el.classList.contains("history-row")
      ? new DOMRect(0, index * 60 - scroller.current!.scrollTop, 600, 60)
      : new DOMRect(0, -scroller.current!.scrollTop, 600, scroller.current!.scrollHeight);
  }
  await act(async () => root!.render(page([...rows, { key: "100", text: "row 101" }])));
  await waitUntil(() => expect(host.textContent).toContain("row 20"));
  expect(host.textContent).not.toContain("row 101");
  expect(scroller.current!.scrollTop).toBe(1230);
});

it("waits for full history before restoring a reclaimed reading position", async () => {
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  const scroller = createRef<HTMLDivElement>();
  const remote = { scroll: new Map([["s", { top: 1200, stick: false }]]) } as unknown as Remote;
  const page = (n: number, loaded: boolean) => <div ref={scroller}><HistoryRows items={Array.from({ length: n }, (_, i) => ({ key: String(i) }))} render={(it) => <p>{it.key}</p>} scroller={scroller} remote={remote} sid="s" follow={() => false} loaded={loaded} ready={loaded} header={<p>start</p>} footer={<p>pending</p>} /></div>;
  await act(async () => root!.render(page(0, false)));
  expect(host.textContent).toBe("");
  expect(scroller.current!.classList.contains("mo-hold")).toBe(true);
  await act(async () => root!.render(page(500, false)));
  expect(host.textContent).toBe("");
  expect(scroller.current!.classList.contains("mo-hold")).toBe(true);
  expect(host.querySelector(".virtual-history")).toBeNull();
  await act(async () => root!.render(page(5000, true)));
  expect(host.querySelector(".virtual-history")).toBeTruthy();
});

it("restores a short but tall history after its cold load finishes", async () => {
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  const scroller = createRef<HTMLDivElement>();
  const remote = { scroll: new Map([["s", { top: 1200, stick: false }]]) } as unknown as Remote;
  const page = (n: number, loaded: boolean) => <div ref={scroller}><HistoryRows items={Array.from({ length: n }, (_, i) => ({ key: String(i) }))} render={(it) => <p>{it.key}</p>} scroller={scroller} remote={remote} sid="s" follow={() => false} loaded={loaded} ready={loaded} header={<p>start</p>} footer={<p>pending</p>} /></div>;
  await act(async () => root!.render(page(0, false)));
  remote.scroll.set("s", { top: 0, stick: true }); // Empty loading DOM must not erase the original target.
  await act(async () => root!.render(page(20, true)));
  expect(scroller.current!.scrollTop).toBe(1200);
});

it("reveals the selected run after cold loading without restoring the previous reading offset", async () => {
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  const scroller = createRef<HTMLDivElement>();
  const remote = { scroll: new Map([["s", { top: 1200, stick: false }]]) } as unknown as Remote;
  const selected: string[] = [];
  const page = (loaded: boolean) => <div ref={scroller}><HistoryRows items={loaded ? ["1", "2", "3"].map(key => ({ key })) : []} focusKey="2" loaded={loaded} ready={loaded} remote={remote} sid="s" scroller={scroller} follow={() => false} header={null} footer={null} render={it => <p ref={el => { if (el?.parentElement) el.parentElement.scrollIntoView = () => { selected.push(it.key); scroller.current!.scrollTop = 222; }; }}>{it.key}</p>} /></div>;
  await act(async () => root!.render(page(false)));
  await act(async () => root!.render(page(true)));
  expect(selected).toEqual(["2"]);
  expect(scroller.current!.scrollTop).toBe(222);
  await act(async () => root!.render(null));
  selected.length = 0;
  await act(async () => root!.render(page(true)));
  expect(selected).toEqual(["2"]);
  expect(scroller.current!.scrollTop).toBe(222);
});
it("initially reveals the selected row within a virtual history instead of the old offset", async () => {
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  const scroller = createRef<HTMLDivElement>();
  const remote = { scroll: new Map([["s", { top: 1200, stick: false }]]) } as unknown as Remote;
  const items = Array.from({ length: 10000 }, (_, i) => ({ key: String(i), text: "selected row " + i }));
  await act(async () => root!.render(<VirtuosoMockContext.Provider value={{ viewportHeight: 600, itemHeight: 60 }}><div ref={el => {
    scroller.current = el; if (!el) return;
    Object.defineProperties(el, { offsetHeight: { configurable: true, get: () => 600 }, scrollHeight: { configurable: true, get: () => Number.parseFloat((el.querySelector(".virtual-history") as HTMLElement)?.style.height || "600") } });
    el.getBoundingClientRect = () => new DOMRect(0, 0, 600, 600);
    el.scrollTo = options => { if (typeof options === "object") el.scrollTop = options.top ?? 0; el.dispatchEvent(new Event("scroll")); };
  }}><HistoryRows items={items} render={it => <p>{it.text}</p>} scroller={scroller} remote={remote} sid="s" follow={() => false} loaded ready focusKey="5432" header={null} footer={null} /></div></VirtuosoMockContext.Provider>));
  await waitUntil(() => expect(host.textContent).toContain("selected row 5432"));
  expect(host.querySelectorAll('[data-item-index]').length).toBeLessThan(40);
});

it("shows the list as soon as the latest page is in, without waiting for the older records", async () => {
  // A row in the mock list is as tall as the list says it is.
  const height = vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockImplementation(function (this: HTMLElement) { return Number(this.dataset.knownSize ?? 600); });
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  const scroller = createRef<HTMLDivElement>(); const remote = { scroll: new Map() } as unknown as Remote;
  const items = Array.from({ length: 150 }, (_, i) => ({ key: String(i), text: "message " + (i + 1) }));
  const page = (ready: boolean, loaded: boolean) => <VirtuosoMockContext.Provider value={{ viewportHeight: 600, itemHeight: 60 }}>
    <div ref={(el) => {
      scroller.current = el;
      if (!el) return;
      Object.defineProperties(el, {
        clientHeight: { configurable: true, get: () => 600 },
        offsetHeight: { configurable: true, get: () => 600 },
        scrollHeight: { configurable: true, get: () => Number.parseFloat((el.querySelector(".virtual-history") as HTMLElement)?.style.height || "600") },
      });
      el.getBoundingClientRect = () => new DOMRect(0, 0, 600, 600);
      el.scrollTo = options => { if (typeof options === "object") el.scrollTop = options.top ?? 0; el.dispatchEvent(new Event("scroll")); };
    }}><HistoryRows items={items} render={(it) => <p>{it.text}</p>} scroller={scroller} remote={remote} sid="s" follow={() => true} loaded={loaded} ready={ready} long header={<p>start</p>} footer={<p>end</p>} /></div>
  </VirtuosoMockContext.Provider>;
  await act(async () => root!.render(page(false, false)));
  await flushFrames(150);
  // Nothing to end on yet: the placeholder stays.
  expect(scroller.current!.classList.contains("mo-hold")).toBe(true);
  await act(async () => root!.render(page(true, false)));
  // The latest page is here and the rest is not: drawn at once.
  await waitUntil(() => expect(scroller.current!.classList.contains("mo-hold")).toBe(false));
  height.mockRestore();
});

it("keeps the rows on screen when older records join above", async () => {
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  const scroller = createRef<HTMLDivElement>(); const remote = { scroll: new Map() } as unknown as Remote;
  const all = Array.from({ length: 300 }, (_, i) => ({ key: String(i), text: "message " + (i + 1) }));
  const page = (items: typeof all) => <VirtuosoMockContext.Provider value={{ viewportHeight: 600, itemHeight: 60 }}>
    <div ref={(el) => {
      scroller.current = el;
      if (!el) return;
      Object.defineProperties(el, {
        clientHeight: { configurable: true, get: () => 600 },
        offsetHeight: { configurable: true, get: () => 600 },
        scrollHeight: { configurable: true, get: () => Number.parseFloat((el.querySelector(".virtual-history") as HTMLElement)?.style.height || "600") },
      });
      el.getBoundingClientRect = () => new DOMRect(0, 0, 600, 600);
      el.scrollTo = (options) => { if (typeof options === "object") el.scrollTop = options.top ?? 0; el.dispatchEvent(new Event("scroll")); };
    }}><HistoryRows items={items} render={(it) => <p>{it.text}</p>} scroller={scroller} remote={remote} sid="s" follow={() => true} loaded ready long header={<p>start</p>} footer={<p>end</p>} /></div>
  </VirtuosoMockContext.Provider>;
  await act(async () => root!.render(page(all.slice(200))));
  await waitUntil(() => expect(host.textContent).toContain("message 300"));
  // The rows are keyed and indexed from the first one: 100 more above change none of their keys.
  const before = [...host.querySelectorAll("p")].map((p) => p.textContent);
  await act(async () => root!.render(page(all.slice(100))));
  await waitUntil(() => expect(host.textContent).toContain("message 300"));
  const after = [...host.querySelectorAll("p")].map((p) => p.textContent);
  expect(after.filter((x) => x?.startsWith("message ")).slice(-3)).toEqual(before.filter((x) => x?.startsWith("message ")).slice(-3));
  expect(host.querySelectorAll("[data-item-index]").length).toBeLessThan(40);
});

it("shows a short chat in a long session at once: a list no taller than the page has nothing to wait for", async () => {
  const height = vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockImplementation(function (this: HTMLElement) { return Number(this.dataset.knownSize ?? 600); });
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  const scroller = createRef<HTMLDivElement>(); const remote = { scroll: new Map() } as unknown as Remote;
  const items = Array.from({ length: 3 }, (_, i) => ({ key: String(i), text: "message " + (i + 1) }));
  await act(async () => root!.render(<VirtuosoMockContext.Provider value={{ viewportHeight: 600, itemHeight: 60 }}>
    <div ref={(el) => {
      scroller.current = el;
      if (!el) return;
      Object.defineProperties(el, { clientHeight: { configurable: true, get: () => 600 }, offsetHeight: { configurable: true, get: () => 600 }, scrollHeight: { configurable: true, get: () => 600 } });
      el.getBoundingClientRect = () => new DOMRect(0, 0, 600, 600);
    }}><HistoryRows items={items} render={(it) => <p>{it.text}</p>} scroller={scroller} remote={remote} sid="s" follow={() => true} loaded ready long header={<p>start</p>} footer={<p>end</p>} /></div>
  </VirtuosoMockContext.Provider>));
  await waitUntil(() => expect(scroller.current!.classList.contains("mo-hold")).toBe(false), { maxSteps: 75 });
  height.mockRestore();
});

it("opens at the latest row when an empty long history first restores a cached prefix", async () => {
  const height = vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockImplementation(function (this: HTMLElement) { return Number(this.dataset.knownSize ?? 600); });
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  const scroller = createRef<HTMLDivElement>();
  const remote = { scroll: new Map() } as unknown as Remote;
  const all = Array.from({ length: 300 }, (_, i) => ({ key: String(i), text: `reply ${i + 1}` }));
  const page = (items: typeof all, ready: boolean) => <VirtuosoMockContext.Provider value={{ viewportHeight: 600, itemHeight: 60 }}>
    <div ref={el => {
      scroller.current = el;
      if (!el) return;
      Object.defineProperties(el, {
        clientHeight: { configurable: true, get: () => 600 },
        scrollHeight: { configurable: true, get: () => Number.parseFloat((el.querySelector(".virtual-history") as HTMLElement)?.style.height || "600") },
      });
      el.getBoundingClientRect = () => new DOMRect(0, 0, 600, 600);
      el.scrollTo = options => { if (typeof options === "object") el.scrollTop = options.top ?? 0; el.dispatchEvent(new Event("scroll")); };
    }}><HistoryRows items={items} render={it => <p>{it.text}</p>} scroller={scroller} remote={remote} sid="s" follow={() => true} loaded={ready} ready={ready} long header={<p>start</p>} footer={<p>end</p>} /></div>
  </VirtuosoMockContext.Provider>;
  try {
    await act(async () => root!.render(page([], false)));
    await flushFrames(100);
    await act(async () => root!.render(page(all.slice(0, 50), false)));
    await flushFrames(100);
    await act(async () => root!.render(page(all, true)));
    await waitUntil(() => {
      expect(host.textContent).toContain("reply 300");
      expect(scroller.current!.classList.contains("mo-hold")).toBe(false);
    });
    expect(host.textContent).not.toContain("reply 1");
  } finally { height.mockRestore(); }
});

it("restores the reading row after a prepended history is remounted with new height estimates", async () => {
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  const scroller = createRef<HTMLDivElement>();
  const remote = { scroll: new Map() } as unknown as Remote;
  const all = Array.from({ length: 300 }, (_, i) => ({ key: String(i), text: `saved reply ${i + 1}` }));
  let following = true, first = 1_000_000, itemHeight = 60;
  const bounds = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
    return this.dataset.itemIndex !== undefined
      ? new DOMRect(0, (Number(this.dataset.itemIndex) - first) * itemHeight - scroller.current!.scrollTop, 600, itemHeight)
      : new DOMRect(0, 0, 600, 600);
  });
  const page = (items: typeof all) => <VirtuosoMockContext.Provider value={{ viewportHeight: 600, itemHeight }}>
    <div ref={el => {
      scroller.current = el; if (!el) return;
      Object.defineProperties(el, {
        clientWidth: { configurable: true, get: () => 600 },
        clientHeight: { configurable: true, get: () => 600 },
        offsetHeight: { configurable: true, get: () => 600 },
        scrollHeight: { configurable: true, get: () => Number.parseFloat((el.querySelector(".virtual-history") as HTMLElement)?.style.height || "600") },
      });
      el.scrollTo = options => { if (typeof options === "object") el.scrollTop = options.top ?? 0; el.dispatchEvent(new Event("scroll")); };
    }}><HistoryRows items={items} render={it => <p>{it.text}</p>} scroller={scroller} remote={remote} sid="s" follow={() => following} loaded ready long header={<p>start</p>} footer={<p>end</p>} /></div>
  </VirtuosoMockContext.Provider>;
  const settle = () => flushFrames(100);
  try {
    await act(async () => root!.render(page(all.slice(200)))); await settle();
    first -= 200;
    await act(async () => root!.render(page(all))); await settle();
    following = false;
    await act(async () => { scroller.current!.scrollTo({ top: 251 * 60 + 15 }); }); await settle();
    remote.scroll.set("s", { top: scroller.current!.scrollTop, stick: false });
    expect(host.textContent).toContain("saved reply 251");
    await act(async () => root!.render(null));
    // A new list has no measured rows; a different probe height must not
    // turn a saved pixel offset into a different message.
    first = 1_000_000; itemHeight = 100;
    await act(async () => root!.render(page(all))); await settle();
    expect(host.textContent).toContain("saved reply 251");
    const row = [...host.querySelectorAll<HTMLElement>("[data-item-index]")].find(el => el.getBoundingClientRect().bottom > 0);
    expect(row?.textContent).toBe("saved reply 251");
    expect(row!.getBoundingClientRect().top).toBe(-15);
  } finally { bounds.mockRestore(); }
});

it("debounces scroll anchor saves by 50ms and flushes pending save on unmount", async () => {
  vi.useFakeTimers();
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  const scroller = createRef<HTMLDivElement>();
  const remote = { scroll: new Map() } as unknown as Remote;
  const all = Array.from({ length: 120 }, (_, i) => ({ key: String(i), text: `row ${i + 1}` }));
  const bounds = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
    return this.dataset.itemIndex !== undefined
      ? new DOMRect(0, (Number(this.dataset.itemIndex) - 1_000_000) * 60 - (scroller.current?.scrollTop ?? 0), 600, 60)
      : new DOMRect(0, 0, 600, 600);
  });
  try {
    await act(async () => root!.render(
      <VirtuosoMockContext.Provider value={{ viewportHeight: 600, itemHeight: 60 }}>
        <div ref={el => {
          scroller.current = el; if (!el) return;
          Object.defineProperties(el, {
            clientWidth: { configurable: true, get: () => 600 },
            clientHeight: { configurable: true, get: () => 600 },
            offsetHeight: { configurable: true, get: () => 600 },
            scrollHeight: { configurable: true, get: () => Number.parseFloat((el.querySelector(".virtual-history") as HTMLElement)?.style.height || "600") },
          });
        }}>
          <HistoryRows items={all} render={it => <p>{it.text}</p>} scroller={scroller} remote={remote} sid="s-deb" follow={() => false} loaded ready long header={null} footer={null} />
        </div>
      </VirtuosoMockContext.Provider>,
    ));
    await act(async () => { await vi.advanceTimersByTimeAsync(20); });
    const listEl = host.querySelector(".virtual-history");
    expect(listEl).toBeTruthy();

    // Scroll once and verify save hasn't run immediately before 50ms, then flushes on unmount.
    const posSpy = vi.spyOn(Map.prototype, "set");
    const savedCalls = () => posSpy.mock.calls.filter(([k]) => k === "s-deb").length;
    const callsBefore = savedCalls();
    await act(async () => {
      scroller.current!.scrollTop = 300;
      scroller.current!.dispatchEvent(new Event("scroll"));
    });
    expect(savedCalls()).toBe(callsBefore);
    await act(async () => { root!.unmount(); });
    expect(savedCalls()).toBeGreaterThan(callsBefore);
  } finally {
    bounds.mockRestore();
    vi.useRealTimers();
  }
});

it("keeps mo-hold active while tall unmeasured rows are still growing, then releases once measured", async () => {
  let measuredTall = false;
  let dynamicHeight = 9000;
  const heightSpy = vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockImplementation(function (this: HTMLElement) {
    if (this.dataset.itemIndex !== undefined) {
      return measuredTall ? Number(this.dataset.knownSize ?? 840) : 840;
    }
    return 600;
  });
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  const scroller = createRef<HTMLDivElement>();
  const remote = { scroll: new Map() } as unknown as Remote;
  const items = Array.from({ length: 150 }, (_, i) => ({ key: String(i), text: "long markdown row " + (i + 1) }));
  try {
    await act(async () => root!.render(
      <VirtuosoMockContext.Provider value={{ viewportHeight: 600, itemHeight: 60 }}>
        <div ref={(el) => {
          scroller.current = el;
          if (!el) return;
          Object.defineProperties(el, {
            clientHeight: { configurable: true, get: () => 600 },
            scrollHeight: { configurable: true, get: () => dynamicHeight },
          });
          el.getBoundingClientRect = () => new DOMRect(0, 0, 600, 600);
          el.scrollTo = (options) => { if (typeof options === "object") el.scrollTop = options.top ?? 0; el.dispatchEvent(new Event("scroll")); };
        }}>
          <HistoryRows items={items} contentVersion={() => "tall-v1"} render={(it) => <p>{it.text}</p>} scroller={scroller} remote={remote} sid="s-tall" follow={() => true} loaded ready long header={<p>start</p>} footer={<p>end</p>} />
        </div>
      </VirtuosoMockContext.Provider>,
    ));
    // Simulate 5 frames where scrollHeight keeps growing as tall markdown rows are measured.
    for (let f = 0; f < 5; f++) {
      dynamicHeight += 400;
      await flushFrames(20);
      expect(scroller.current!.classList.contains("mo-hold")).toBe(true);
    }
    // Once Virtuoso finishes measuring the tall rows and height stabilizes, mo-hold releases cleanly.
    measuredTall = true;
    scroller.current!.scrollTop = dynamicHeight - 600;
    await waitUntil(() => expect(scroller.current!.classList.contains("mo-hold")).toBe(false));
  } finally {
    heightSpy.mockRestore();
  }
});

it("skips mo-hold on cached mid-history return only when contentVersion matches", async () => {
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  const scroller = createRef<HTMLDivElement>();
  const remote = { scroll: new Map() } as unknown as Remote;
  const items = Array.from({ length: 150 }, (_, i) => ({ key: String(i), text: "row " + (i + 1) }));
  const bounds = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
    return this.dataset.itemIndex !== undefined
      ? new DOMRect(0, (Number(this.dataset.itemIndex) - 1_000_000) * 60 - (scroller.current?.scrollTop ?? 0), 600, 60)
      : new DOMRect(0, 0, 600, 600);
  });
  const heightSpy = vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockImplementation(function (this: HTMLElement) {
    return this.dataset.itemIndex !== undefined ? 480 : 600;
  });
  const renderList = (version: string) => (
    <VirtuosoMockContext.Provider value={{ viewportHeight: 600, itemHeight: 60 }}>
      <div ref={(el) => {
        scroller.current = el;
        if (!el) return;
        Object.defineProperties(el, {
          clientWidth: { configurable: true, get: () => 600 },
          clientHeight: { configurable: true, get: () => 600 },
          scrollHeight: { configurable: true, get: () => Number.parseFloat((el.querySelector(".virtual-history") as HTMLElement)?.style.height || "9120") },
        });
        el.scrollTo = (options) => { if (typeof options === "object") el.scrollTop = options.top ?? 0; el.dispatchEvent(new Event("scroll")); };
      }}>
        <HistoryRows items={items} contentVersion={() => version} render={(it) => <p>{it.text}</p>} scroller={scroller} remote={remote} sid="s-ver" follow={() => false} loaded ready long header={<p>start</p>} footer={<p>end</p>} />
      </div>
    </VirtuosoMockContext.Provider>
  );
  try {
    await act(async () => root!.render(renderList("v1")));
    await flushFrames(100);
    await act(async () => { scroller.current!.scrollTo({ top: 1800 }); });
    await flushFrames(100);
    remote.scroll.set("s-ver", { top: 1800, stick: false });
    await act(async () => root!.render(null));

    // Exact match (same count, width, first, AND contentVersion="v1"): skips mo-hold immediately.
    await act(async () => root!.render(renderList("v1")));
    expect(scroller.current!.classList.contains("mo-hold")).toBe(false);
    await act(async () => root!.render(null));

    // Same count/width/first, but contentVersion changed ("v2"): must engage mo-hold to re-measure.
    await act(async () => root!.render(renderList("v2")));
    expect(scroller.current!.classList.contains("mo-hold")).toBe(true);
  } finally {
    heightSpy.mockRestore();
    bounds.mockRestore();
  }
});
