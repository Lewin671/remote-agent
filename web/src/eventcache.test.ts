import { IDBFactory, IDBKeyRange } from "fake-indexeddb";
import { afterEach, expect, it, vi } from "vitest";
import { CACHE_DB_VERSION, clearEventCache, eventCache } from "./eventcache";

const ACCOUNT = { deviceId: "dev-1", server: "https://example.com" };
const row = (seq: bigint, tag = Number(seq & 0xffn)) => ({ seq, raw: new Uint8Array([tag, 1, 2, 3]) });

async function setUsage(sid: string, bytes: number, usedAt: number) {
  const db = await new Promise<IDBDatabase>((resolve, reject) => {
    const req = indexedDB.open("remote-agent-events", CACHE_DB_VERSION);
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });
  await new Promise<void>((resolve, reject) => {
    const tx = db.transaction("usage", "readwrite");
    tx.objectStore("usage").put({ bytes, usedAt }, sid);
    tx.oncomplete = () => resolve();
    tx.onerror = () => reject(tx.error);
  });
  db.close();
}

afterEach(async () => {
  await clearEventCache();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

it("trims closed sessions over budget, protects open sessions, and serializes explicit trims", async () => {
  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  const cache = eventCache()!;

  await cache.append("open-old", [row(1n)]);
  await cache.append("closed-old", [row(2n)]);
  await cache.setSessionOpen("open-old", true);
  await setUsage("open-old", 200 * 1024 * 1024, 1);
  await setUsage("closed-old", 100 * 1024 * 1024, 2);

  const trim = vi.spyOn(cache, "trim");
  await cache.append("new", [row(1n)]);
  await cache.append("new", [row(2n)]);
  await cache.readNewest("new");
  expect(trim).not.toHaveBeenCalled();

  await vi.advanceTimersByTimeAsync(1000);
  expect(trim).toHaveBeenCalledTimes(1);
  await trim.mock.results[0].value;

  // open-old is protected despite being oldest; closed-old is evicted instead.
  expect(await cache.read("open-old")).toHaveLength(1);
  expect(await cache.read("closed-old")).toEqual([]);
  expect(await cache.read("new")).toHaveLength(2);

  // Closing open-old schedules a trim pass that can now evict it if over budget.
  await setUsage("open-old", 260 * 1024 * 1024, 1);
  await cache.setSessionOpen("open-old", false);
  await vi.advanceTimersByTimeAsync(1000);
  expect(trim).toHaveBeenCalledTimes(2);
  await trim.mock.results[1].value;
  expect(await cache.read("open-old")).toEqual([]);

  const first = cache.trim();
  expect(cache.trim()).toBe(first);
  await first;
});

it("performs pure unsigned 64-bit seq range queries across 2^53, Int64.max, and Uint64.max without parsing", async () => {
  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);
  const cache = eventCache()!;

  const safePlus1 = BigInt(Number.MAX_SAFE_INTEGER) + 1n;
  const safePlus2 = BigInt(Number.MAX_SAFE_INTEGER) + 2n;
  const int64Max = (1n << 63n) - 1n;
  const int64High = 1n << 63n;
  const uint64Max = (1n << 64n) - 1n;

  const seqs = [1n, safePlus1, safePlus2, int64Max, int64High, uint64Max - 1n, uint64Max];
  await cache.append("u64", seqs.map((s, i) => ({ seq: s, raw: new Uint8Array([i + 10]) })));

  // read (afterSeq) returns ascending unsigned uint64 order without shell-side gap truncation.
  expect((await cache.read("u64", 0n, 10)).map((b) => b[0])).toEqual([10, 11, 12, 13, 14, 15, 16]);
  expect((await cache.read("u64", safePlus1, 2)).map((b) => b[0])).toEqual([12, 13]);
  expect((await cache.read("u64", int64Max, 10)).map((b) => b[0])).toEqual([14, 15, 16]);
  expect(await cache.read("u64", uint64Max, 10)).toEqual([]);

  // readNewest returns highest rows ordered ascending.
  expect((await cache.readNewest("u64", 3)).map((b) => b[0])).toEqual([14, 15, 16]);

  // readBefore returns highest rows strictly < beforeSeq ordered ascending.
  expect((await cache.readBefore("u64", int64High, 3)).map((b) => b[0])).toEqual([11, 12, 13]);
  expect((await cache.readBefore("u64", uint64Max, 2)).map((b) => b[0])).toEqual([14, 15]);
  expect(await cache.readBefore("u64", 1n, 10)).toEqual([]);
});

it("reads forward and before pages via readonly transactions without touching session usage", async () => {
  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);
  const cache = eventCache()!;
  await cache.append("ro", [row(1n), row(2n), row(3n)]);

  const db = await new Promise<IDBDatabase>((resolve, reject) => {
    const req = indexedDB.open("remote-agent-events", CACHE_DB_VERSION);
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });
  const txProto = Object.getPrototypeOf(db) as { transaction: IDBDatabase["transaction"] };
  const txSpy = vi.spyOn(txProto, "transaction");
  db.close();

  expect(await cache.read("ro", 0n, 2)).toHaveLength(2);
  expect(txSpy).toHaveBeenCalledWith(["events"], "readonly");

  txSpy.mockClear();
  expect(await cache.readBefore("ro", 3n, 2)).toHaveLength(2);
  expect(txSpy).toHaveBeenCalledWith(["events"], "readonly");
});

it("keeps first write on duplicate seq (INSERT OR IGNORE) and does not inflate usage bytes", async () => {
  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);
  const cache = eventCache()!;
  const readBytes = async (sid: string): Promise<number> => {
    const db = await new Promise<IDBDatabase>((resolve, reject) => {
      const req = indexedDB.open("remote-agent-events", CACHE_DB_VERSION);
      req.onsuccess = () => resolve(req.result);
      req.onerror = () => reject(req.error);
    });
    const bytes = await new Promise<number>((resolve, reject) => {
      const req = db.transaction("usage", "readonly").objectStore("usage").get(sid);
      req.onsuccess = () => resolve((req.result as { bytes: number } | undefined)?.bytes ?? 0);
      req.onerror = () => reject(req.error);
    });
    db.close();
    return bytes;
  };
  const first = { seq: 1n, raw: new Uint8Array([1, 2, 3, 4]) };
  const duplicateInBatch = { seq: 1n, raw: new Uint8Array(32).fill(9) };
  const laterOverwrite = { seq: 1n, raw: new Uint8Array(64).fill(7) };

  // Within a single batch, keep the first occurrence for a seq.
  await cache.append("dup", [first, duplicateInBatch, row(2n)]);
  const initial = await readBytes("dup");
  expect(initial).toBe(8);
  expect((await cache.read("dup", 0n, 10))[0]).toEqual(first.raw);

  // Subsequent appends for an existing seq must keep the first stored bytes and keep usage unchanged.
  await cache.append("dup", [laterOverwrite, row(2n)]);
  expect(await readBytes("dup")).toBe(initial);
  expect((await cache.read("dup", 0n, 10))[0]).toEqual(first.raw);
});

it("stores machines/sessions per key, preserves events on unlist, and drops owner-only sessions on machine prune", async () => {
  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);
  const cache = eventCache()!;

  const m1Raw = new Uint8Array([11, 12]);
  const s1Raw = new Uint8Array([21, 22]);
  const s2Raw = new Uint8Array([31, 32]);
  const prefsRaw = new Uint8Array([41, 42]);
  const snapRaw = new Uint8Array([51, 52]);

  await cache.putMachine("m1", m1Raw, ACCOUNT);
  await cache.putSession("s1", "m1", s1Raw, ACCOUNT);
  await cache.putSession("s2", "m1", s2Raw, ACCOUNT);
  await cache.keepSessionOwner("s-owner-only", "m1", ACCOUNT);
  // keepSessionOwner must not overwrite an existing listed session.
  await cache.keepSessionOwner("s1", "m1", ACCOUNT);
  await cache.putPrefs(prefsRaw, ACCOUNT);
  await cache.append("s1", [row(1n)], snapRaw);
  await cache.append("s2", [row(1n)], snapRaw);
  await cache.append("s-owner-only", [row(1n)], snapRaw);

  const boot1 = await cache.readBootstrap(ACCOUNT);
  expect(boot1.machines).toEqual([m1Raw]);
  expect(boot1.sessions).toHaveLength(2);
  expect(boot1.prefs).toEqual(prefsRaw);

  // Unlisting s2 hides it from bootstrap but preserves its cached events & snapshot.
  await cache.unlistSession("s2");
  const boot2 = await cache.readBootstrap(ACCOUNT);
  expect(boot2.sessions).toEqual([s1Raw]);
  expect(await cache.read("s2")).toHaveLength(1);
  expect(await cache.get("snapshot:s2")).toEqual(snapRaw);

  // dropMachineEventCaches clears events/snapshots for listed, unlisted, AND owner-only sessions.
  await cache.dropMachineEventCaches("m1");
  expect(await cache.read("s1")).toEqual([]);
  expect(await cache.read("s2")).toEqual([]);
  expect(await cache.read("s-owner-only")).toEqual([]);
  expect(await cache.get("snapshot:s2")).toBeUndefined();

  // removeMachine clears machine row, sessions, and schedules.
  await cache.set("schedules:m1", { blob: new Uint8Array([9]) });
  await cache.removeMachine("m1");
  const boot3 = await cache.readBootstrap(ACCOUNT);
  expect(boot3.machines).toEqual([]);
  expect(boot3.sessions).toEqual([]);
  expect(await cache.get("schedules:m1")).toBeUndefined();
});

it("clears and rebuilds cleanly when upgrading from schema v2 to v3 without migration", async () => {
  const factory = new IDBFactory();
  vi.stubGlobal("indexedDB", factory);
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);

  // Create a legacy v2 database with legacy stores and data.
  const v2 = await new Promise<IDBDatabase>((resolve, reject) => {
    const req = factory.open("remote-agent-events", 2);
    req.onupgradeneeded = () => {
      req.result.createObjectStore("events");
      req.result.createObjectStore("sessions");
      req.result.createObjectStore("values");
    };
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });
  await new Promise<void>((resolve, reject) => {
    const tx = v2.transaction(["events", "values"], "readwrite");
    tx.objectStore("events").put(new Uint8Array([9, 9]), ["old-s", 1]);
    tx.objectStore("values").put({ bytes: new Uint8Array([7]), ...ACCOUNT }, "machines");
    tx.oncomplete = () => resolve();
    tx.onerror = () => reject(tx.error);
  });
  v2.close();

  const cache = eventCache()!;
  expect(await cache.read("old-s")).toEqual([]);
  const boot = await cache.readBootstrap(ACCOUNT);
  expect(boot.machines).toEqual([]);
  expect(boot.sessions).toEqual([]);
});

it("resets stampedAccountSig on onversionchange and only stamps after transaction commit", async () => {
  const factory = new IDBFactory();
  vi.stubGlobal("indexedDB", factory);
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);
  const cache = eventCache()!;

  // 1. Seed initial machine -> stamps ACCOUNT.
  const m1 = new Uint8Array([1, 2]);
  await cache.putMachine("m1", m1, ACCOUNT);
  expect((await cache.readBootstrap(ACCOUNT)).machines).toEqual([m1]);

  // Simulate another tab deleting/upgrading the database, firing onversionchange on our open connection.
  await new Promise<void>((resolve, reject) => {
    const req = factory.deleteDatabase("remote-agent-events");
    req.onsuccess = () => resolve();
    req.onerror = () => reject(req.error);
  });

  // Writing again under the same ACCOUNT must re-stamp values["account"] in the recreated DB.
  const m2 = new Uint8Array([3, 4]);
  await cache.putMachine("m2", m2, ACCOUNT);
  expect((await cache.readBootstrap(ACCOUNT)).machines).toEqual([m2]);

  // 2. Abort a first write transaction on a fresh DB: stampedAccountSig must NOT be set before commit.
  await clearEventCache();
  const openOrig = factory.open.bind(factory);
  let abortOnce = true;
  vi.spyOn(factory, "open").mockImplementation((...args) => {
    const req = openOrig(...args);
    const origDesc = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(req), "onsuccess");
    req.addEventListener("success", () => {
      const db = req.result;
      const origTx = db.transaction.bind(db);
      db.transaction = ((storeNames: string | Iterable<string>, mode?: IDBTransactionMode) => {
        const tx = origTx(storeNames, mode);
        if (abortOnce && mode === "readwrite") {
          abortOnce = false;
          const origPut = tx.objectStore("machines").put.bind(tx.objectStore("machines"));
          tx.objectStore("machines").put = (...putArgs: Parameters<IDBObjectStore["put"]>) => {
            const r = origPut(...putArgs);
            tx.abort();
            return r;
          };
        }
        return tx;
      }) as typeof db.transaction;
    });
    void origDesc;
    return req;
  });

  await expect(cache.putMachine("m-abort", new Uint8Array([5]), ACCOUNT)).rejects.toBeDefined();
  const m3 = new Uint8Array([6, 7]);
  await cache.putMachine("m3", m3, ACCOUNT);
  expect((await cache.readBootstrap(ACCOUNT)).machines).toEqual([m3]);
});

it("clears snapshot:* and schedules:* in values store on account mismatch while preserving scope-hmac-key", async () => {
  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);
  const cache = eventCache()!;
  const otherAccount = { deviceId: "dev-2", server: "https://example.com" };
  const scopeKey = new Uint8Array(32).fill(9);

  await cache.set("scope-hmac-key", scopeKey);
  await cache.putMachine("m1", new Uint8Array([1]), ACCOUNT);
  await cache.putSession("s1", "m1", new Uint8Array([2]), ACCOUNT);
  await cache.putPrefs(new Uint8Array([3]), ACCOUNT);
  await cache.append("s1", [row(1n)], new Uint8Array([4, 5]));
  await cache.set("schedules:m1", { blob: new Uint8Array([6, 7]), ...ACCOUNT });

  // Switching account on write must wipe old machines, sessions, events, prefs, snapshot:*, and schedules:*.
  await cache.putMachine("m2", new Uint8Array([8]), otherAccount);

  expect(await cache.get("snapshot:s1")).toBeUndefined();
  expect(await cache.get("schedules:m1")).toBeUndefined();
  expect(await cache.get("prefs")).toBeUndefined();
  expect(await cache.read("s1")).toEqual([]);
  const boot = await cache.readBootstrap(otherAccount);
  expect(boot.machines).toEqual([new Uint8Array([8])]);
  expect(boot.sessions).toEqual([]);
  expect(boot.scopeHmacKey).toEqual(scopeKey);
});

it("readNewest does not create a 0-byte usage row for sessions without cached events", async () => {
  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);
  const cache = eventCache()!;

  expect(await cache.readNewest("empty-session")).toEqual([]);

  const db = await new Promise<IDBDatabase>((resolve, reject) => {
    const req = indexedDB.open("remote-agent-events", CACHE_DB_VERSION);
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });
  const usageRow = await new Promise<unknown>((resolve, reject) => {
    const req = db.transaction("usage", "readonly").objectStore("usage").get("empty-session");
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });
  db.close();
  expect(usageRow).toBeUndefined();
});

it("schedules a startup trim on readBootstrap without any append", async () => {
  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  const cache = eventCache()!;

  await cache.putMachine("m1", new Uint8Array([1]), ACCOUNT);
  await cache.append("over", [row(1n)]);
  await setUsage("over", 300 * 1024 * 1024, 1);
  // Drain the append-scheduled trim timer and re-seed usage so no timer is pending.
  await vi.advanceTimersByTimeAsync(1000);
  await cache.append("over", [row(2n)]);
  await vi.advanceTimersByTimeAsync(1000);
  await setUsage("over", 300 * 1024 * 1024, 1);

  const trimSpy = vi.spyOn(cache, "trim");
  await cache.readBootstrap(ACCOUNT);
  expect(trimSpy).not.toHaveBeenCalled();
  await vi.advanceTimersByTimeAsync(1000);
  expect(trimSpy).toHaveBeenCalledTimes(1);
  await trimSpy.mock.results[0].value;
  expect(await cache.read("over")).toEqual([]);
});

it("does not let background append refresh usedAt ahead of a more recently opened session", async () => {
  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);
  const cache = eventCache()!;

  // Background append to never-opened session "bg" and opened session "opened".
  await cache.append("bg", [row(1n)]);
  await cache.append("opened", [row(1n)]);
  await setUsage("opened", 200 * 1024 * 1024, 100);
  // Later background append to "bg" must NOT give it a newer usedAt than "opened".
  await cache.append("bg", [row(2n)]);
  await setUsage("bg", 100 * 1024 * 1024, (await (async () => {
    const db = await new Promise<IDBDatabase>((resolve, reject) => {
      const req = indexedDB.open("remote-agent-events", CACHE_DB_VERSION);
      req.onsuccess = () => resolve(req.result);
      req.onerror = () => reject(req.error);
    });
    const usedAt = await new Promise<number>((resolve, reject) => {
      const req = db.transaction("usage", "readonly").objectStore("usage").get("bg");
      req.onsuccess = () => resolve((req.result as { usedAt: number }).usedAt);
      req.onerror = () => reject(req.error);
    });
    db.close();
    return usedAt;
  })()));

  await cache.trim();
  // "bg" was never opened so its usedAt must remain below "opened" (100) and be evicted first.
  expect(await cache.read("bg")).toEqual([]);
  expect(await cache.read("opened")).toHaveLength(1);
});

it("removeSession and removeMachine clear in-memory openSessions pins", async () => {
  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);
  const cache = eventCache()!;

  await cache.putMachine("m1", new Uint8Array([1]), ACCOUNT);
  await cache.putSession("s1", "m1", new Uint8Array([2]), ACCOUNT);
  await cache.putSession("s2", "m1", new Uint8Array([3]), ACCOUNT);
  await cache.setSessionOpen("s1", true);
  await cache.setSessionOpen("s2", true);

  await cache.removeSession("s1");
  await cache.removeMachine("m1");

  // Re-adding events under the same session IDs without re-opening must NOT stay pinned.
  await cache.append("s1", [row(1n)]);
  await cache.append("s2", [row(1n)]);
  await setUsage("s1", 300 * 1024 * 1024, 1);
  await setUsage("s2", 300 * 1024 * 1024, 2);
  await cache.trim();

  expect(await cache.read("s1")).toEqual([]);
  expect(await cache.read("s2")).toEqual([]);
});

it("pinSessionOpen prevents concurrent trim from evicting a session before queued setSessionOpen runs (G10-6)", async () => {
  const { pinSessionOpen } = await import("./eventcache");
  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);
  const cache = eventCache()!;

  await cache.append("s-pinned", [row(1n)]);
  await setUsage("s-pinned", 300 * 1024 * 1024, 1);
  pinSessionOpen("s-pinned");
  await cache.trim();

  expect(await cache.read("s-pinned")).toHaveLength(1);
});

it("ensureAccountInTx clears unstamped stale entries while preserving scope-hmac-key (G10-10)", async () => {
  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);
  const cache = eventCache()!;
  const scopeKey = new Uint8Array(32).fill(5);
  await cache.set("scope-hmac-key", scopeKey);
  await cache.append("stale-s", [row(1n)]);

  await cache.putMachine("m-fresh", new Uint8Array([9, 8]), ACCOUNT);
  expect(await cache.read("stale-s")).toEqual([]);
  const boot = await cache.readBootstrap(ACCOUNT);
  expect(boot.machines).toEqual([new Uint8Array([9, 8])]);
  expect(boot.scopeHmacKey).toEqual(scopeKey);
});

it("scheduleTrim skips second trim pass after clearEventCache bumps dbEpoch (G10-4)", async () => {
  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.stubGlobal("IDBKeyRange", IDBKeyRange);
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  const cache = eventCache()!;

  await cache.append("s1", [row(1n)]);
  const trimSpy = vi.spyOn(cache, "trim");
  // Trigger clearEventCache while the scheduled trim timer is pending.
  await clearEventCache();
  await vi.advanceTimersByTimeAsync(1500);
  expect(trimSpy).not.toHaveBeenCalled();

  // Trigger the in-flight trimJob race: timer fires while trimJob is running, then clearEventCache runs before trimJob resolves.
  await cache.append("s2", [row(1n)]);
  const firstTrim = cache.trim();
  // Fire the 1000ms timer while firstTrim is still in-flight (so the timer callback awaits trimJob).
  vi.advanceTimersByTime(1000);
  // clearEventCache bumps dbEpoch and awaits firstTrim.
  await clearEventCache();
  await firstTrim;
  await Promise.resolve();
  await Promise.resolve();
  // Only our explicit cache.trim() call should have run; the scheduled second pass must be skipped.
  expect(trimSpy).toHaveBeenCalledTimes(1);
});
