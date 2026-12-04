// Sealed objects kept in this browser, so that opening a session again
// downloads only what is new. All payloads are stored verbatim as opaque
// ciphertext bytes produced by clientcore; this module never parses or
// re-encodes wire protobuf messages.

export interface CachedEventRow {
  seq: bigint;
  raw: Uint8Array;
}

export interface CacheAccountKey {
  deviceId: string;
  server: string;
}

export interface BootstrapCacheData {
  scopeHmacKey?: Uint8Array;
  machines: Uint8Array[];
  sessions: Uint8Array[];
  prefs?: Uint8Array;
}

export const CACHE_PAGE_SIZE = 128;
export const CACHE_DB_VERSION = 3;

export interface EventCache {
  /** Pure range query: at most `limit` opaque stored-event blobs with seq > afterSeq, ordered ascending by unsigned uint64 seq. */
  read(sid: string, afterSeq?: bigint, limit?: number): Promise<Uint8Array[]>;
  /** Pure range query: at most `limit` newest opaque stored-event blobs ordered ascending by unsigned uint64 seq; updates LRU timestamp. */
  readNewest(sid: string, limit?: number): Promise<Uint8Array[]>;
  /** Pure range query: at most `limit` highest opaque stored-event blobs with seq < beforeSeq, ordered ascending by unsigned uint64 seq. */
  readBefore(sid: string, beforeSeq: bigint, limit?: number): Promise<Uint8Array[]>;
  append(sid: string, events: readonly CachedEventRow[], rawSnapshot?: Uint8Array): Promise<void>;
  drop(sid: string): Promise<void>;
  /** Protects an open session from LRU eviction while open; closing triggers a debounced trim check. */
  setSessionOpen(sid: string, open: boolean): Promise<void>;
  putMachine(machineId: string, raw: Uint8Array, account: CacheAccountKey): Promise<void>;
  putSession(sessionId: string, machineId: string, raw: Uint8Array, account: CacheAccountKey): Promise<void>;
  keepSessionOwner(sessionId: string, machineId: string, account: CacheAccountKey): Promise<void>;
  putPrefs(raw: Uint8Array, account: CacheAccountKey): Promise<void>;
  unlistSession(sessionId: string): Promise<void>;
  removeSession(sessionId: string): Promise<void>;
  dropMachineEventCaches(machineId: string): Promise<void>;
  removeMachine(machineId: string): Promise<void>;
  readBootstrap(account: CacheAccountKey): Promise<BootstrapCacheData>;
  /** Forgets the least recently opened closed sessions until the rest fits the budget. */
  trim(): Promise<void>;
  /** Small auxiliary values by name (prefs, schedules, snapshots, scope HMAC key). */
  get(name: string): Promise<unknown>;
  set(name: string, value: unknown): Promise<void>;
}

const DB = "remote-agent-events";
const MACHINES = "machines"; // machineId -> Uint8Array (v1.Machine)
const SESSIONS = "sessions"; // SessionRecord keyed by sessionId, indexed by machineId
const EVENTS = "events";     // [sessionId, seqHex16] -> Uint8Array (v1.StoredEvent)
const USAGE = "usage";       // sessionId -> Usage
const VALUES = "values";     // name -> auxiliary value
const SESSION_MACHINE_INDEX = "by_machine";
const ACCOUNT_KEY = "account";
const SCOPE_HMAC_KEY = "scope-hmac-key";
const BUDGET = 256 * 1024 * 1024;

const MAX_UINT64 = (1n << 64n) - 1n;
const MIN_SEQ_KEY = "0000000000000001";
const MAX_SEQ_KEY = "ffffffffffffffff";

interface Usage {
  bytes: number;
  usedAt: number;
}

interface SessionRecord {
  sessionId: string;
  machineId: string;
  raw?: Uint8Array;
  listed: boolean;
}

export function encodeUint64SeqKey(seq: bigint): string {
  return (seq & MAX_UINT64).toString(16).padStart(16, "0");
}

function accountMatches(stored: unknown, account: CacheAccountKey): boolean {
  return (
    !!stored &&
    typeof stored === "object" &&
    (stored as { deviceId?: string }).deviceId === account.deviceId &&
    (stored as { server?: string }).server === account.server
  );
}

let opening: Promise<IDBDatabase> | undefined;
let trimJob: Promise<void> | undefined;
let trimTimer: ReturnType<typeof setTimeout> | undefined;
let stampedAccountSig: string | undefined;
let dbEpoch = 0;
const openSessions = new Set<string>();

function accountSig(account: CacheAccountKey): string {
  return `${account.server}\0${account.deviceId}`;
}

function scheduleTrim() {
  if (trimTimer !== undefined) return;
  const epoch = dbEpoch;
  trimTimer = setTimeout(() => {
    trimTimer = undefined;
    if (epoch !== dbEpoch) return;
    // An append during a trim needs a pass after that trim's snapshot.
    void (async () => {
      await trimJob?.catch(() => undefined);
      if (epoch !== dbEpoch) return;
      await idbCache.trim();
    })().catch(() => undefined);
  }, 1000);
}

function db(): Promise<IDBDatabase> {
  return (opening ??= new Promise<IDBDatabase>((resolve, reject) => {
    const req = indexedDB.open(DB, CACHE_DB_VERSION);
    req.onupgradeneeded = () => {
      // Cache is rebuildable ciphertext: drop all prior stores and recreate clean v3 schema.
      const conn = req.result;
      for (const name of Array.from(conn.objectStoreNames)) {
        conn.deleteObjectStore(name);
      }
      conn.createObjectStore(MACHINES);
      const sessStore = conn.createObjectStore(SESSIONS, { keyPath: "sessionId" });
      sessStore.createIndex(SESSION_MACHINE_INDEX, "machineId", { unique: false });
      conn.createObjectStore(EVENTS);
      conn.createObjectStore(USAGE);
      conn.createObjectStore(VALUES);
    };
    req.onsuccess = () => {
      // Deleting the database (forgetting the account) must not wait for this connection.
      req.result.onversionchange = () => {
        req.result.close();
        opening = undefined;
        stampedAccountSig = undefined;
        dbEpoch++;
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

const eventsOf = (sid: string) => IDBKeyRange.bound([sid, "0000000000000000"], [sid, MAX_SEQ_KEY]);

function forgetEvents(tx: IDBTransaction, sid: string) {
  tx.objectStore(EVENTS).delete(eventsOf(sid));
  tx.objectStore(USAGE).delete(sid);
  tx.objectStore(VALUES).delete("snapshot:" + sid);
}

async function ensureAccountInTx(tx: IDBTransaction, account: CacheAccountKey): Promise<void> {
  const sig = accountSig(account);
  if (stampedAccountSig === sig) return;
  const values = tx.objectStore(VALUES);
  const existing = await result(values.get(ACCOUNT_KEY));
  if (!accountMatches(existing, account)) {
    const scopeKey = await result(values.get(SCOPE_HMAC_KEY));
    tx.objectStore(MACHINES).clear();
    tx.objectStore(SESSIONS).clear();
    tx.objectStore(EVENTS).clear();
    tx.objectStore(USAGE).clear();
    values.clear();
    if (scopeKey !== undefined) values.put(scopeKey, SCOPE_HMAC_KEY);
  }
  values.put({ deviceId: account.deviceId, server: account.server }, ACCOUNT_KEY);
}

function readPrevBytes(store: IDBObjectStore, range: IDBKeyRange, cap: number): Promise<Uint8Array[]> {
  return new Promise<Uint8Array[]>((resolve, reject) => {
    const out: Uint8Array[] = [];
    const req = store.openCursor(range, "prev");
    req.onerror = () => reject(req.error);
    req.onsuccess = () => {
      const cursor = req.result;
      if (!cursor || out.length === cap) {
        out.reverse();
        resolve(out);
        return;
      }
      if (cursor.value instanceof Uint8Array && cursor.value.byteLength > 0) {
        out.push(cursor.value);
      }
      cursor.continue();
    };
  });
}

const idbCache: EventCache = {
  async read(sid, afterSeq = 0n, limit = CACHE_PAGE_SIZE) {
    if (afterSeq >= MAX_UINT64) return [];
    const cap = limit > 0 ? limit : CACHE_PAGE_SIZE;
    const lowerKey = afterSeq <= 0n ? MIN_SEQ_KEY : encodeUint64SeqKey(afterSeq);
    const range = IDBKeyRange.bound([sid, lowerKey], [sid, MAX_SEQ_KEY], afterSeq > 0n, false);
    const tx = (await db()).transaction([EVENTS], "readonly");
    const values = await result(tx.objectStore(EVENTS).getAll(range, cap) as IDBRequest<Uint8Array[]>);
    return values.filter((v) => v instanceof Uint8Array && v.byteLength > 0);
  },

  async readNewest(sid, limit = CACHE_PAGE_SIZE) {
    const cap = limit > 0 ? limit : CACHE_PAGE_SIZE;
    const tx = (await db()).transaction([EVENTS, USAGE], "readwrite");
    const finished = done(tx);
    const range = IDBKeyRange.bound([sid, MIN_SEQ_KEY], [sid, MAX_SEQ_KEY]);
    const rows = readPrevBytes(tx.objectStore(EVENTS), range, cap);
    const usage = await result(tx.objectStore(USAGE).get(sid) as IDBRequest<Usage | undefined>);
    if (usage) {
      tx.objectStore(USAGE).put({ ...usage, usedAt: Date.now() }, sid);
    }
    const [values] = await Promise.all([rows, finished]);
    return values;
  },

  async readBefore(sid, beforeSeq, limit = 200) {
    if (beforeSeq <= 1n) return [];
    const cap = limit > 0 ? limit : 200;
    const upperKey = encodeUint64SeqKey(beforeSeq > MAX_UINT64 ? MAX_UINT64 : beforeSeq);
    const upperOpen = beforeSeq <= MAX_UINT64;
    const range = IDBKeyRange.bound([sid, MIN_SEQ_KEY], [sid, upperKey], false, upperOpen);
    const tx = (await db()).transaction([EVENTS], "readonly");
    return readPrevBytes(tx.objectStore(EVENTS), range, cap);
  },

  async append(sid, events, rawSnapshot) {
    const bySeq = new Map<string, Uint8Array>();
    for (const e of events) {
      if (e.seq <= 0n || e.seq > MAX_UINT64 || e.raw.byteLength === 0) continue;
      const key = encodeUint64SeqKey(e.seq);
      if (!bySeq.has(key)) bySeq.set(key, e.raw);
    }
    const entries = [...bySeq.entries()];
    const hasSnap = rawSnapshot !== undefined && rawSnapshot.byteLength > 0;
    if (entries.length === 0 && !hasSnap) return;

    const stores = hasSnap ? [EVENTS, USAGE, VALUES] : [EVENTS, USAGE];
    const tx = (await db()).transaction(stores, "readwrite");
    if (entries.length > 0) {
      const eventStore = tx.objectStore(EVENTS);
      const usageStore = tx.objectStore(USAGE);
      const [usage, ...existing] = await Promise.all([
        result(usageStore.get(sid) as IDBRequest<Usage | undefined>),
        ...entries.map(([key]) => result(eventStore.get([sid, key]) as IDBRequest<Uint8Array | undefined>)),
      ]);
      let delta = 0;
      for (let i = 0; i < entries.length; i++) {
        const [key, bytes] = entries[i];
        const prev = existing[i];
        if (prev instanceof Uint8Array && prev.byteLength > 0) continue;
        delta += bytes.byteLength;
        eventStore.put(bytes, [sid, key]);
      }
      if (delta > 0 || !usage) {
        usageStore.put(
          { bytes: Math.max(0, (usage?.bytes ?? 0) + delta), usedAt: usage?.usedAt ?? (openSessions.has(sid) ? Date.now() : 0) },
          sid,
        );
      }
    }
    if (hasSnap) {
      tx.objectStore(VALUES).put(rawSnapshot, "snapshot:" + sid);
    }
    await done(tx);
    if (entries.length > 0) scheduleTrim();
  },

  async drop(sid) {
    const tx = (await db()).transaction([EVENTS, USAGE, VALUES], "readwrite");
    forgetEvents(tx, sid);
    await done(tx);
  },

  async setSessionOpen(sid, open) {
    if (!sid) return;
    if (open) {
      openSessions.add(sid);
      const tx = (await db()).transaction([USAGE], "readwrite");
      const usageStore = tx.objectStore(USAGE);
      const usage = await result(usageStore.get(sid) as IDBRequest<Usage | undefined>);
      if (usage) {
        usageStore.put({ ...usage, usedAt: Date.now() }, sid);
      }
      await done(tx);
    } else {
      openSessions.delete(sid);
      scheduleTrim();
    }
  },

  async putMachine(machineId, raw, account) {
    if (!machineId || raw.byteLength === 0) return;
    const sig = accountSig(account);
    const conn = await db();
    const epoch = dbEpoch;
    const needsStamp = stampedAccountSig !== sig;
    const tx = conn.transaction(needsStamp ? [MACHINES, SESSIONS, EVENTS, USAGE, VALUES] : [MACHINES], "readwrite");
    if (needsStamp) await ensureAccountInTx(tx, account);
    tx.objectStore(MACHINES).put(raw, machineId);
    await done(tx);
    if (needsStamp && epoch === dbEpoch) stampedAccountSig = sig;
  },

  async putSession(sessionId, machineId, raw, account) {
    if (!sessionId || raw.byteLength === 0) return;
    const sig = accountSig(account);
    const conn = await db();
    const epoch = dbEpoch;
    const needsStamp = stampedAccountSig !== sig;
    const tx = conn.transaction(needsStamp ? [MACHINES, SESSIONS, EVENTS, USAGE, VALUES] : [SESSIONS], "readwrite");
    if (needsStamp) await ensureAccountInTx(tx, account);
    const rec: SessionRecord = { sessionId, machineId, raw, listed: true };
    tx.objectStore(SESSIONS).put(rec);
    await done(tx);
    if (needsStamp && epoch === dbEpoch) stampedAccountSig = sig;
  },

  async keepSessionOwner(sessionId, machineId, account) {
    if (!sessionId || !machineId) return;
    const sig = accountSig(account);
    const conn = await db();
    const epoch = dbEpoch;
    const needsStamp = stampedAccountSig !== sig;
    const tx = conn.transaction(needsStamp ? [MACHINES, SESSIONS, EVENTS, USAGE, VALUES] : [SESSIONS], "readwrite");
    if (needsStamp) await ensureAccountInTx(tx, account);
    const store = tx.objectStore(SESSIONS);
    const existing = await result(store.get(sessionId) as IDBRequest<SessionRecord | undefined>);
    if (!existing) {
      store.put({ sessionId, machineId, listed: false } satisfies SessionRecord);
    }
    await done(tx);
    if (needsStamp && epoch === dbEpoch) stampedAccountSig = sig;
  },

  async putPrefs(raw, account) {
    if (raw.byteLength === 0) return;
    const sig = accountSig(account);
    const conn = await db();
    const epoch = dbEpoch;
    const needsStamp = stampedAccountSig !== sig;
    const tx = conn.transaction(needsStamp ? [MACHINES, SESSIONS, EVENTS, USAGE, VALUES] : [VALUES], "readwrite");
    if (needsStamp) await ensureAccountInTx(tx, account);
    tx.objectStore(VALUES).put({ bytes: raw, deviceId: account.deviceId, server: account.server }, "prefs");
    await done(tx);
    if (needsStamp && epoch === dbEpoch) stampedAccountSig = sig;
  },

  async unlistSession(sessionId) {
    if (!sessionId) return;
    const tx = (await db()).transaction([SESSIONS], "readwrite");
    const store = tx.objectStore(SESSIONS);
    const existing = await result(store.get(sessionId) as IDBRequest<SessionRecord | undefined>);
    if (existing && existing.listed) {
      store.put({ ...existing, listed: false } satisfies SessionRecord);
    }
    await done(tx);
  },

  async removeSession(sessionId) {
    if (!sessionId) return;
    openSessions.delete(sessionId);
    const tx = (await db()).transaction([SESSIONS, EVENTS, USAGE, VALUES], "readwrite");
    forgetEvents(tx, sessionId);
    tx.objectStore(SESSIONS).delete(sessionId);
    await done(tx);
  },

  async dropMachineEventCaches(machineId) {
    if (!machineId) return;
    const tx = (await db()).transaction([SESSIONS, EVENTS, USAGE, VALUES], "readwrite");
    const sids = await result(
      tx.objectStore(SESSIONS).index(SESSION_MACHINE_INDEX).getAllKeys(machineId) as IDBRequest<string[]>,
    );
    for (const sid of sids) {
      forgetEvents(tx, sid);
    }
    await done(tx);
  },

  async removeMachine(machineId) {
    if (!machineId) return;
    const tx = (await db()).transaction([MACHINES, SESSIONS, EVENTS, USAGE, VALUES], "readwrite");
    const sessStore = tx.objectStore(SESSIONS);
    const sids = await result(sessStore.index(SESSION_MACHINE_INDEX).getAllKeys(machineId) as IDBRequest<string[]>);
    for (const sid of sids) {
      openSessions.delete(sid);
      forgetEvents(tx, sid);
      sessStore.delete(sid);
    }
    tx.objectStore(MACHINES).delete(machineId);
    tx.objectStore(VALUES).delete("schedules:" + machineId);
    await done(tx);
  },

  async readBootstrap(account) {
    const epoch = dbEpoch;
    const tx = (await db()).transaction([MACHINES, SESSIONS, VALUES], "readonly");
    const values = tx.objectStore(VALUES);
    const [storedAccount, existingKey, rawMachines, allSessions, keptPrefs] = await Promise.all([
      result(values.get(ACCOUNT_KEY)),
      result(values.get(SCOPE_HMAC_KEY)),
      result(tx.objectStore(MACHINES).getAll() as IDBRequest<Uint8Array[]>),
      result(tx.objectStore(SESSIONS).getAll() as IDBRequest<SessionRecord[]>),
      result(values.get("prefs")),
    ]);
    const scopeHmacKey = existingKey instanceof Uint8Array && existingKey.length === 32 ? new Uint8Array(existingKey) : undefined;
    if (!accountMatches(storedAccount, account)) {
      return { scopeHmacKey, machines: [], sessions: [] };
    }
    if (epoch === dbEpoch) stampedAccountSig = accountSig(account);
    scheduleTrim();
    const machines = rawMachines.filter((b) => b instanceof Uint8Array && b.byteLength > 0);
    const sessions: Uint8Array[] = [];
    for (const row of allSessions) {
      if (row.listed && row.raw instanceof Uint8Array && row.raw.byteLength > 0) {
        sessions.push(row.raw);
      }
    }
    const prefs =
      accountMatches(keptPrefs, account) && (keptPrefs as { bytes?: unknown }).bytes instanceof Uint8Array
        ? new Uint8Array((keptPrefs as { bytes: Uint8Array }).bytes)
        : undefined;
    return { scopeHmacKey, machines, sessions, prefs };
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
  const tx = (await db()).transaction([EVENTS, USAGE, VALUES], "readwrite");
  const ids = result(tx.objectStore(USAGE).getAllKeys() as IDBRequest<string[]>);
  const usages = await result(tx.objectStore(USAGE).getAll() as IDBRequest<Usage[]>);
  const kept = (await ids).map((sid, i) => ({ sid, ...usages[i] }));
  kept.sort((a, b) => a.usedAt - b.usedAt || (a.sid < b.sid ? -1 : a.sid > b.sid ? 1 : 0));
  let total = kept.reduce((n, s) => n + s.bytes, 0);
  for (const s of kept) {
    if (total <= BUDGET) break;
    if (openSessions.has(s.sid)) continue;
    forgetEvents(tx, s.sid);
    total -= s.bytes;
  }
  await done(tx);
}

/** The cache in this browser's IndexedDB; none where there is no IndexedDB. */
export function eventCache(): EventCache | undefined {
  return typeof indexedDB === "undefined" ? undefined : idbCache;
}

/** Synchronously pins a session open before queued writes run so background trim cannot evict it. */
export function pinSessionOpen(sid: string): void {
  if (sid) openSessions.add(sid);
}

/** Releases all in-memory open-session eviction pins (e.g. on CoreHost dispose/detach). */
export function clearOpenSessions(): void {
  openSessions.clear();
}

/** Deletes every cached object, with the account they belong to. */
export async function clearEventCache(): Promise<void> {
  clearTimeout(trimTimer);
  trimTimer = undefined;
  openSessions.clear();
  stampedAccountSig = undefined;
  dbEpoch++;
  await trimJob?.catch(() => undefined);
  const openPromise = opening;
  opening = undefined;
  if (openPromise) {
    const conn = await openPromise.catch(() => undefined);
    conn?.close();
  }
  if (typeof indexedDB === "undefined") return Promise.resolve();
  return new Promise((resolve) => {
    const req = indexedDB.deleteDatabase(DB);
    req.onsuccess = req.onerror = req.onblocked = () => resolve();
  });
}
