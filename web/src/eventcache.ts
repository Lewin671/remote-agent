// Sealed events kept in this browser, so that opening a session again
// downloads only what is new. They are stored as the server sent them:
// still encrypted, and opened and checked like a fresh download. Next to
// them are the last listing of machines and sessions and the account's
// project preferences, sealed likewise, the login token, and the model
// lists and settings the machines last reported (decoded: they name
// models and defaults), so that the page shows what it knew and reaches
// the server without logging in again.

import { fromBinary, toBinary } from "@bufbuild/protobuf";
import { EnvelopeSchema, type Envelope } from "./gen/remoteagent/v1/envelope_pb";

export interface CachedEvent {
  seq: bigint;
  envelope: Envelope;
}

export const CACHE_PAGE_SIZE = 128;

export interface EventCache {
  /** At most `limit` contiguous events after a previously restored prefix. */
  read(sid: string, afterSeq?: bigint, limit?: number): Promise<CachedEvent[]>;
  /** At most `limit` newest contiguous events ending at the highest stored seq, ordered ascending. */
  readNewest(sid: string, limit?: number): Promise<CachedEvent[]>;
  /** At most `limit` contiguous events ending strictly at `beforeSeq - 1`, ordered ascending. */
  readBefore?(sid: string, beforeSeq: bigint, limit?: number): Promise<CachedEvent[]>;
  append(sid: string, events: CachedEvent[]): Promise<void>;
  drop(sid: string): Promise<void>;
  /** Forgets the least recently opened sessions until the rest fits the
   * budget. Which sessions the server still has is not known here: the
   * listing comes a page at a time. */
  trim(): Promise<void>;
  /** Small values by name: the last listings, the login token. */
  get(name: string): Promise<unknown>;
  set(name: string, value: unknown): Promise<void>;
}

const DB = "remote-agent-events";
const EVENTS = "events"; // [session ID, seq] -> envelope bytes
const SESSIONS = "sessions"; // session ID -> Usage
const VALUES = "values"; // name -> value
const BUDGET = 256 * 1024 * 1024;

interface Usage {
  bytes: number;
  usedAt: number;
}

let opening: Promise<IDBDatabase> | undefined;
let trimJob: Promise<void> | undefined;
let trimTimer: ReturnType<typeof setTimeout> | undefined;

function scheduleTrim() {
  if (trimTimer !== undefined) return;
  trimTimer = setTimeout(() => {
    trimTimer = undefined;
    // An append during a trim needs a pass after that trim's snapshot.
    void (async () => {
      await trimJob?.catch(() => undefined);
      await idbCache.trim();
    })().catch(() => undefined);
  }, 1000);
}

function db(): Promise<IDBDatabase> {
  return (opening ??= new Promise<IDBDatabase>((resolve, reject) => {
    const req = indexedDB.open(DB, 2);
    req.onupgradeneeded = () => {
      for (const name of [EVENTS, SESSIONS, VALUES]) if (!req.result.objectStoreNames.contains(name)) req.result.createObjectStore(name);
    };
    req.onsuccess = () => {
      // Deleting the database (forgetting the account) must not wait for
      // this connection.
      req.result.onversionchange = () => {
        req.result.close();
        opening = undefined;
      };
      resolve(req.result);
    };
    req.onerror = () => reject(req.error);
  }).catch((e) => {
    opening = undefined;
    throw e;
  }));
}

function done(tx: IDBTransaction): Promise<void> {
  return new Promise((resolve, reject) => {
    tx.oncomplete = () => resolve();
    tx.onerror = tx.onabort = () => reject(tx.error);
  });
}

function result<T>(req: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });
}

const of = (sid: string) => IDBKeyRange.bound([sid, 0], [sid, Infinity]);

function forget(tx: IDBTransaction, sid: string) {
  tx.objectStore(EVENTS).delete(of(sid));
  tx.objectStore(SESSIONS).delete(sid);
  if (tx.objectStoreNames.contains(VALUES)) {
    tx.objectStore(VALUES).delete("snapshot:" + sid);
  }
}

const idbCache: EventCache = {
  async read(sid, afterSeq = 0n, limit = CACHE_PAGE_SIZE) {
    const cap = limit > 0 ? limit : CACHE_PAGE_SIZE;
    const start = Number(afterSeq) + 1;
    const range = IDBKeyRange.bound([sid, start], [sid, start + cap - 1]);
    const tx = (await db()).transaction([EVENTS], "readonly");
    const store = tx.objectStore(EVENTS);
    const [keys, values] = await Promise.all([
      result(store.getAllKeys(range, cap)),
      result(store.getAll(range, cap) as IDBRequest<Uint8Array[]>),
    ]);
    const out: CachedEvent[] = [];
    for (let i = 0; i < values.length && i < keys.length; i++) {
      if ((keys[i] as [string, number])[1] !== start + i) break;
      try {
        out.push({ seq: afterSeq + BigInt(i) + 1n, envelope: fromBinary(EnvelopeSchema, values[i]) });
      } catch { break; }
    }
    return out;
  },
  async readNewest(sid, limit = CACHE_PAGE_SIZE) {
    const cap = limit > 0 ? limit : CACHE_PAGE_SIZE;
    const tx = (await db()).transaction([EVENTS, SESSIONS], "readwrite");
    const finished = done(tx);
    const rows = new Promise<Array<{ seq: bigint; bytes: Uint8Array }>>((resolve, reject) => {
      const out: Array<{ seq: bigint; bytes: Uint8Array }> = [];
      const req = tx.objectStore(EVENTS).openCursor(IDBKeyRange.bound([sid, 1], [sid, Infinity]), "prev");
      req.onerror = () => reject(req.error);
      req.onsuccess = () => {
        const cursor = req.result;
        if (!cursor || out.length === cap) {
          resolve(out);
          return;
        }
        const seq = (cursor.key as [string, number])[1];
        if (out.length > 0 && seq !== Number(out[out.length - 1].seq) - 1) {
          resolve(out);
          return;
        }
        out.push({ seq: BigInt(seq), bytes: cursor.value as Uint8Array });
        cursor.continue();
      };
    });
    const usage = (await result(tx.objectStore(SESSIONS).get(sid) as IDBRequest<Usage | undefined>)) ?? { bytes: 0, usedAt: 0 };
    tx.objectStore(SESSIONS).put({ ...usage, usedAt: Date.now() }, sid);
    const [values] = await Promise.all([rows, finished]);
    const out: CachedEvent[] = [];
    for (const row of values) {
      try {
        out.push({ seq: row.seq, envelope: fromBinary(EnvelopeSchema, row.bytes) });
      } catch { break; }
    }
    out.reverse();
    return out;
  },
  async readBefore(sid, beforeSeq, limit = 200) {
    if (beforeSeq <= 1n) return [];
    const cap = limit > 0 ? limit : 200;
    const upper = Number(beforeSeq) - 1;
    const tx = (await db()).transaction([EVENTS], "readonly");
    const rows = await new Promise<Array<{ seq: bigint; bytes: Uint8Array }>>((resolve, reject) => {
      const out: Array<{ seq: bigint; bytes: Uint8Array }> = [];
      const req = tx.objectStore(EVENTS).openCursor(IDBKeyRange.bound([sid, 1], [sid, upper]), "prev");
      req.onerror = () => reject(req.error);
      req.onsuccess = () => {
        const cursor = req.result;
        if (!cursor || out.length === cap) {
          resolve(out);
          return;
        }
        const seq = (cursor.key as [string, number])[1];
        const want = out.length === 0 ? upper : Number(out[out.length - 1].seq) - 1;
        if (seq !== want) {
          resolve(out);
          return;
        }
        out.push({ seq: BigInt(seq), bytes: cursor.value as Uint8Array });
        cursor.continue();
      };
    });
    const out: CachedEvent[] = [];
    for (const row of rows) {
      try {
        out.push({ seq: row.seq, envelope: fromBinary(EnvelopeSchema, row.bytes) });
      } catch {
        break;
      }
    }
    out.reverse();
    return out;
  },
  async append(sid, events) {
    const bySeq = new Map<number, Uint8Array>();
    for (const e of events) bySeq.set(Number(e.seq), toBinary(EnvelopeSchema, e.envelope));
    const entries = [...bySeq.entries()];
    const tx = (await db()).transaction([EVENTS, SESSIONS], "readwrite");
    const eventStore = tx.objectStore(EVENTS);
    const sessionStore = tx.objectStore(SESSIONS);
    const [usage, ...existing] = await Promise.all([
      result(sessionStore.get(sid) as IDBRequest<Usage | undefined>),
      ...entries.map(([seq]) => result(eventStore.get([sid, seq]) as IDBRequest<Uint8Array | undefined>)),
    ]);
    let delta = 0;
    for (let i = 0; i < entries.length; i++) {
      const [seq, bytes] = entries[i];
      const prev = existing[i];
      delta += bytes.byteLength - (prev instanceof Uint8Array ? prev.byteLength : 0);
      eventStore.put(bytes, [sid, seq]);
    }
    sessionStore.put({ bytes: Math.max(0, (usage?.bytes ?? 0) + delta), usedAt: Date.now() }, sid);
    await done(tx);
    scheduleTrim();
  },
  async drop(sid) {
    const tx = (await db()).transaction([EVENTS, SESSIONS, VALUES], "readwrite");
    forget(tx, sid);
    await done(tx);
  },
  trim() {
    if (trimJob) return trimJob;
    trimJob = trimCache().finally(() => { trimJob = undefined; });
    return trimJob;
  },
  async get(name) {
    return result((await db()).transaction(VALUES).objectStore(VALUES).get(name));
  },
  async set(name, value) {
    const tx = (await db()).transaction(VALUES, "readwrite");
    if (value === undefined) tx.objectStore(VALUES).delete(name);
    else tx.objectStore(VALUES).put(value, name);
    await done(tx);
  },
};

async function trimCache() {
  const tx = (await db()).transaction([EVENTS, SESSIONS, VALUES], "readwrite");
  const ids = result(tx.objectStore(SESSIONS).getAllKeys() as IDBRequest<string[]>);
  const usages = await result(tx.objectStore(SESSIONS).getAll() as IDBRequest<Usage[]>);
  const kept = (await ids).map((sid, i) => ({ sid, ...usages[i] }));
  kept.sort((a, b) => a.usedAt - b.usedAt);
  let total = kept.reduce((n, s) => n + s.bytes, 0);
  for (const s of kept) {
    if (total <= BUDGET) break;
    forget(tx, s.sid);
    total -= s.bytes;
  }
  await done(tx);
}

/** The cache in this browser's IndexedDB; none where there is no IndexedDB. */
export function eventCache(): EventCache | undefined {
  return typeof indexedDB === "undefined" ? undefined : idbCache;
}

/** Deletes every cached event, with the account they belong to. */
export async function clearEventCache(): Promise<void> {
  clearTimeout(trimTimer);
  trimTimer = undefined;
  await trimJob?.catch(() => undefined);
  if (typeof indexedDB === "undefined") return Promise.resolve();
  return new Promise((resolve) => {
    const req = indexedDB.deleteDatabase(DB);
    req.onsuccess = req.onerror = req.onblocked = () => resolve();
  });
}
