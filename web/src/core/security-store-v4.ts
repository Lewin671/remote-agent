import { create } from "@bufbuild/protobuf";
import { errorMessage, hex } from "../crypto";
import { clearEventCache } from "../eventcache";
import { RemoteAgentCore } from "./projection";
import {
  SecurityEncapsulatedPairSchema,
  SecurityKeyKind,
  SecurityStorageEntrySchema,
  SecurityStorageOp,
  SecurityStorageResultEventSchema,
  SecurityStoreBucket,
  type SecurityEncapsulatedPair,
  type SecurityEncapsulateRecipient,
  type SecurityKeyDiscardEffect,
  type SecurityStorageEffect,
  type SecurityStorageResultEvent,
} from "../gen/remoteagent/core/v1/security_pb";

import {
  V4_DB_NAME,
  V4_STORE_BUCKETS,
  V4_STORE_KEYS,
  V4_STORE_META,
  readV4RecordForNotify,
} from "./security-notify-idb";
export {
  V4_DB_NAME,
  V4_STORE_BUCKETS,
  V4_STORE_KEYS,
  V4_STORE_META,
  readV4RecordForNotify,
};

type B = Uint8Array<ArrayBuffer>;

const LEGACY_DBS = ["remote-agent-security-v3", "remote-agent-security-v2"] as const;
const LEGACY_ACCOUNT_DB = "remote-agent";
const LEGACY_ACCOUNT_STORE = "kv";
const UPGRADE_NOTICE_KEY = "ra-upgrade-repair-v4";
const LOGIN_TOKEN_KEY = "login-token";
const RECORD_ID = `${SecurityStoreBucket.RECORD}:record`;

export interface LoginToken {
  token: string;
  expiresMs: number;
}

interface StoredBucketRow {
  bucket: SecurityStoreBucket;
  key: string;
  revision: string;
  data: Uint8Array;
}

interface StoredKeyRow {
  privateKey?: CryptoKey;
  sealedSeed?: SealedLocalValue;
  rawSeed?: Uint8Array;
  publicKey: Uint8Array;
}

const MLKEM_SEED_SIZE = 64;
const MLDSA_SEED_SIZE = 32;
const MLKEM_HYBRID_ENC_SIZE = 1120;
const MLKEM_CIPHERTEXT_SIZE = 1088;

function isMLKemKind(kind: SecurityKeyKind): boolean {
  return (
    kind === SecurityKeyKind.DEVICE_MLKEM ||
    kind === SecurityKeyKind.CANDIDATE_MLKEM ||
    kind === SecurityKeyKind.EPHEMERAL_MLKEM
  );
}

function isMLDSAKind(kind: SecurityKeyKind): boolean {
  return kind === SecurityKeyKind.DEVICE_MLDSA || kind === SecurityKeyKind.CANDIDATE_MLDSA;
}

function isEphemeralKind(kind: SecurityKeyKind): boolean {
  return kind === SecurityKeyKind.EPHEMERAL_X || kind === SecurityKeyKind.EPHEMERAL_MLKEM;
}

function hasStoredKeyMaterial(row: StoredKeyRow | undefined): boolean {
  return !!(row && (row.privateKey || row.sealedSeed || row.rawSeed));
}

function zeroRowSeed(row: StoredKeyRow | undefined): void {
  if (row?.rawSeed) row.rawSeed.fill(0);
}

interface SealedLocalValue {
  binding: string;
  key: CryptoKey;
  iv: B;
  ciphertext: ArrayBuffer;
}

const toAB = (src: Uint8Array): B => new Uint8Array(src);
const bucketId = (bucket: SecurityStoreBucket, key: string) => `${bucket}:${key}`;
const keyId = (kind: SecurityKeyKind, slot: string) => `${kind}:${slot}`;

function parseBucketId(id: string): { bucket: SecurityStoreBucket; key: string } | undefined {
  const idx = id.indexOf(":");
  return idx <= 0 ? undefined : { bucket: Number(id.slice(0, idx)) as SecurityStoreBucket, key: id.slice(idx + 1) };
}

function keyAlgForKind(kind: SecurityKeyKind): "Ed25519" | "X25519" {
  if (kind === SecurityKeyKind.DEVICE_ED || kind === SecurityKeyKind.CANDIDATE_ED) return "Ed25519";
  if (kind === SecurityKeyKind.DEVICE_X || kind === SecurityKeyKind.CANDIDATE_X || kind === SecurityKeyKind.EPHEMERAL_X) return "X25519";
  throw new Error("unsupported key kind");
}

function openV4DB(idb: IDBFactory = indexedDB): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    const req = idb.open(V4_DB_NAME, 1);
    req.onupgradeneeded = () => {
      for (const name of [V4_STORE_BUCKETS, V4_STORE_KEYS, V4_STORE_META]) {
        if (!req.result.objectStoreNames.contains(name)) req.result.createObjectStore(name);
      }
    };
    req.onerror = () => reject(req.error ?? new Error("indexeddb open failed"));
    req.onsuccess = () => {
      req.result.onversionchange = () => req.result.close();
      resolve(req.result);
    };
  });
}

async function withDB<T>(idb: IDBFactory, run: (db: IDBDatabase) => Promise<T>): Promise<T> {
  const db = await openV4DB(idb);
  try {
    return await run(db);
  } finally {
    db.close();
  }
}

function runTx<T>(
  db: IDBDatabase,
  stores: string | string[],
  mode: IDBTransactionMode,
  failMsg: string,
  setup: (tx: IDBTransaction) => () => T,
): Promise<T> {
  return new Promise((resolve, reject) => {
    const tx = mode === "readwrite" ? db.transaction(stores, mode, { durability: "strict" }) : db.transaction(stores, mode);
    const read = setup(tx);
    tx.oncomplete = () => resolve(read());
    tx.onabort = tx.onerror = () => reject(tx.error ?? new Error(failMsg));
  });
}

function tryGetLocalFlag(): boolean {
  try {
    return typeof localStorage !== "undefined" && localStorage.getItem(UPGRADE_NOTICE_KEY) === "1";
  } catch {
    return false;
  }
}

function trySetLocalFlag(on: boolean): void {
  try {
    if (typeof localStorage === "undefined") return;
    if (on) localStorage.setItem(UPGRADE_NOTICE_KEY, "1");
    else localStorage.removeItem(UPGRADE_NOTICE_KEY);
  } catch { /* ignore restricted storage contexts */ }
}

let logoutChannel: BroadcastChannel | undefined;

/** Stops every open copy of this browser account after an explicit logout. */
export function watchAccountLogout(onLogout: () => void): () => void {
  const channel = new BroadcastChannel("ra-account-logout");
  logoutChannel = channel;
  channel.onmessage = (e) => {
    if (e.data === "logout") {
      securityStoreV4.clearMemoryCache();
      onLogout();
    }
  };
  return () => {
    channel.close();
    if (logoutChannel === channel) logoutChannel = undefined;
  };
}

function broadcastLogout(): void {
  try {
    if (logoutChannel) {
      logoutChannel.postMessage("logout");
      return;
    }
    if (typeof BroadcastChannel !== "undefined") {
      const ch = new BroadcastChannel("ra-account-logout");
      ch.postMessage("logout");
      ch.close();
    }
  } catch { /* ignore */ }
}

const activeEventCacheClearers = new Set<(opts: { blockWrites: boolean }) => Promise<void>>();
const activeCacheWriteBlockers = new Set<() => void>();
const activeSharedFileClearers = new Set<() => Promise<void>>();
const activeAttachmentClearers = new Set<() => Promise<void>>();

/** Registers an active CoreHost's queued event-cache drain+clear barrier for legacy v3 wipe coordination. */
export function registerActiveEventCacheClearer(fn: (opts: { blockWrites: boolean }) => Promise<void>): () => void {
  activeEventCacheClearers.add(fn);
  return () => { activeEventCacheClearers.delete(fn); };
}

/** Registers an active CoreHost's synchronous write barrier invoked once CLEAR_ALL wipes security storage. */
export function registerActiveCacheWriteBlocker(fn: () => void): () => void {
  activeCacheWriteBlockers.add(fn);
  return () => { activeCacheWriteBlockers.delete(fn); };
}

/** Registers an active CoreHost's queued shared-file ClearAll handler for logout/legacy wipe coordination. */
export function registerActiveSharedFileClearer(fn: () => Promise<void>): () => void {
  activeSharedFileClearers.add(fn);
  return () => { activeSharedFileClearers.delete(fn); };
}

/** Registers an active CoreHost's queued attachment/draft ClearAll handler for logout/legacy wipe coordination. */
export function registerActiveAttachmentClearer(fn: () => Promise<void>): () => void {
  activeAttachmentClearers.add(fn);
  return () => { activeAttachmentClearers.delete(fn); };
}

/** Drains and clears shared-file and attachment/draft storage through active CoreHosts (or default stores). */
export async function clearAccountMediaCaches(): Promise<void> {
  const sharedClear =
    activeSharedFileClearers.size > 0
      ? Promise.all([...activeSharedFileClearers].map((fn) => fn().catch(() => undefined)))
      : import("../shared-file-store").then((m) => m.sharedFileStore.clearAll()).catch(() => undefined);
  const attClear =
    activeAttachmentClearers.size > 0
      ? Promise.all([...activeAttachmentClearers].map((fn) => fn().catch(() => undefined)))
      : import("../attachment-store").then((m) => m.clearDefaultAttachmentOpfs()).catch(() => undefined);
  await Promise.all([sharedClear, attClear]);
}

async function clearLegacyAccountCaches(): Promise<void> {
  const eventClear =
    activeEventCacheClearers.size > 0
      ? Promise.all([...activeEventCacheClearers].map((fn) => fn({ blockWrites: false }).catch(() => undefined)))
      : clearEventCache().catch(() => undefined);
  await Promise.all([eventClear, clearAccountMediaCaches()]);
}

function isCasConflict(cur: StoredBucketRow | undefined, expectedRevision: string, createOnly: boolean, remove = false): boolean {
  if (remove) return expectedRevision !== "" && !!cur && cur.revision !== expectedRevision;
  return (createOnly && !!cur) || (expectedRevision !== "" && (!cur || cur.revision !== expectedRevision));
}

function readPubsFromTx(tx: IDBTransaction) {
  const kStore = tx.objectStore(V4_STORE_KEYS);
  const edReq = kStore.get(keyId(SecurityKeyKind.DEVICE_ED, "")) as IDBRequest<StoredKeyRow | undefined>;
  const xReq = kStore.get(keyId(SecurityKeyKind.DEVICE_X, "")) as IDBRequest<StoredKeyRow | undefined>;
  const mlkemReq = kStore.get(keyId(SecurityKeyKind.DEVICE_MLKEM, "")) as IDBRequest<StoredKeyRow | undefined>;
  const mldsaReq = kStore.get(keyId(SecurityKeyKind.DEVICE_MLDSA, "")) as IDBRequest<StoredKeyRow | undefined>;
  return () => {
    const edRow = edReq.result;
    const xRow = xReq.result;
    const mlkemRow = mlkemReq.result;
    const mldsaRow = mldsaReq.result;
    return {
      edRow,
      xRow,
      mlkemRow,
      mldsaRow,
      pubs: {
        hasDeviceEd: !!edRow?.privateKey,
        deviceEdPub: edRow?.publicKey ? toAB(edRow.publicKey) : new Uint8Array(),
        hasDeviceX: !!xRow?.privateKey,
        deviceXPub: xRow?.publicKey ? toAB(xRow.publicKey) : new Uint8Array(),
        hasDeviceMlkem: hasStoredKeyMaterial(mlkemRow),
        deviceMlkemPub: mlkemRow?.publicKey ? toAB(mlkemRow.publicKey) : new Uint8Array(),
        hasDeviceMldsa: hasStoredKeyMaterial(mldsaRow),
        deviceMldsaPub: mldsaRow?.publicKey ? toAB(mldsaRow.publicKey) : new Uint8Array(),
      },
    };
  };
}

/**
 * Pure dumb v4 IndexedDB + non-extractable WebCrypto store.
 * All security protocol rules, verification, and workflow state transitions live in Go clientcore.
 */
export class SecurityStoreV4 {
  private readonly ephemeralKeys = new Map<string, StoredKeyRow>();
  private readonly persistentKeys = new Map<string, StoredKeyRow>();
  private cachedIDB?: IDBFactory;
  private cacheGeneration = 0;
  private legacyClearedFlag = tryGetLocalFlag();

  constructor(private readonly getIDB: () => IDBFactory = () => indexedDB) {}

  clearMemoryCache(): void {
    this.cacheGeneration++;
    for (const row of this.ephemeralKeys.values()) zeroRowSeed(row);
    this.ephemeralKeys.clear();
    this.persistentKeys.clear();
  }

  private ensureIDBCache(idb: IDBFactory): void {
    if (this.cachedIDB !== idb) {
      this.cachedIDB = idb;
      this.cacheGeneration++;
      this.persistentKeys.clear();
    }
  }

  private syncDeviceKeyCache(
    pubsInfo: { edRow?: StoredKeyRow; xRow?: StoredKeyRow; mlkemRow?: StoredKeyRow; mldsaRow?: StoredKeyRow },
    gen: number,
  ): void {
    if (this.cacheGeneration !== gen) return;
    const entries: Array<[SecurityKeyKind, StoredKeyRow | undefined]> = [
      [SecurityKeyKind.DEVICE_ED, pubsInfo.edRow],
      [SecurityKeyKind.DEVICE_X, pubsInfo.xRow],
      [SecurityKeyKind.DEVICE_MLKEM, pubsInfo.mlkemRow],
      [SecurityKeyKind.DEVICE_MLDSA, pubsInfo.mldsaRow],
    ];
    for (const [kind, row] of entries) {
      const id = keyId(kind, "");
      if (hasStoredKeyMaterial(row)) this.persistentKeys.set(id, row!);
      else this.persistentKeys.delete(id);
    }
  }

  private idbOrUndefined(): IDBFactory | undefined {
    try { return this.getIDB(); } catch { return undefined; }
  }

  private async probeDatabaseExists(name: string, idb: IDBFactory): Promise<boolean> {
    return new Promise((resolve) => {
      try {
        const req = idb.open(name);
        let existed = true;
        req.onupgradeneeded = () => {
          existed = false;
          try { req.transaction?.abort(); } catch { /* ignore */ }
        };
        req.onerror = () => resolve(false);
        req.onsuccess = () => {
          req.result.close();
          resolve(existed);
        };
      } catch {
        resolve(false);
      }
    });
  }

  /** Detects legacy v3/v2 IndexedDB state or legacy kv account, wipes them while keeping ra-server, and records the repair notice flag. */
  async detectAndClearLegacySecurityV3(): Promise<boolean> {
    const idb = this.idbOrUndefined();
    if (!idb) return this.legacyClearedFlag;
    let listedNames: Set<string> | undefined;
    try {
      if (typeof idb.databases === "function") {
        listedNames = new Set((await idb.databases()).flatMap((d) => (d.name ? [d.name] : [])));
      }
    } catch { listedNames = undefined; }

    let foundLegacy = false;
    for (const legacyDb of LEGACY_DBS) {
      if (listedNames ? listedNames.has(legacyDb) : await this.probeDatabaseExists(legacyDb, idb)) {
        foundLegacy = true;
        await new Promise<void>((resolve) => {
          try {
            const req = idb.deleteDatabase(legacyDb);
            req.onsuccess = req.onerror = req.onblocked = () => resolve();
          } catch { resolve(); }
        });
      }
    }

    if (listedNames ? listedNames.has(LEGACY_ACCOUNT_DB) : await this.probeDatabaseExists(LEGACY_ACCOUNT_DB, idb)) {
      const cleared = await new Promise<boolean>((resolve) => {
        try {
          const req = idb.open(LEGACY_ACCOUNT_DB);
          req.onupgradeneeded = () => req.transaction?.abort();
          req.onerror = () => resolve(false);
          req.onsuccess = () => {
            const db = req.result;
            db.onversionchange = () => db.close();
            if (!db.objectStoreNames.contains(LEGACY_ACCOUNT_STORE)) {
              db.close();
              resolve(false);
              return;
            }
            let saw = false;
            const tx = db.transaction(LEGACY_ACCOUNT_STORE, "readwrite");
            const cur = tx.objectStore(LEGACY_ACCOUNT_STORE).openCursor();
            cur.onsuccess = () => {
              const e = cur.result;
              if (!e) return;
              const k = e.key;
              if (k === "account" || k === "registration" || (typeof k === "string" && k.startsWith("account-public/"))) {
                saw = true;
                e.delete();
              }
              e.continue();
            };
            tx.oncomplete = () => { db.close(); resolve(saw); };
            tx.onabort = tx.onerror = () => { db.close(); resolve(false); };
          };
        } catch { resolve(false); }
      });
      if (cleared) foundLegacy = true;
    }

    if (foundLegacy) {
      this.legacyClearedFlag = true;
      trySetLocalFlag(true);
      await clearLegacyAccountCaches();
    }
    return this.legacyClearedFlag || tryGetLocalFlag();
  }

  dismissUpgradeNotice(): void {
    this.legacyClearedFlag = false;
    trySetLocalFlag(false);
  }

  private async openRowSeed(row: StoredKeyRow): Promise<Uint8Array> {
    if (row.rawSeed) return new Uint8Array(row.rawSeed);
    if (!row.sealedSeed) throw new Error("missing pq seed");
    return openLocalValue(row.sealedSeed);
  }

  async generateKey(kind: SecurityKeyKind, slot: string, persist: boolean): Promise<Uint8Array> {
    const id = keyId(kind, slot);
    let row: StoredKeyRow;
    let publicKey: Uint8Array;
    if (isMLKemKind(kind) || isMLDSAKind(kind)) {
      const core = RemoteAgentCore.fromGlobal();
      const seed = crypto.getRandomValues(new Uint8Array(isMLKemKind(kind) ? MLKEM_SEED_SIZE : MLDSA_SEED_SIZE));
      try {
        publicKey = isMLKemKind(kind) ? core.mlkem768PublicKey(seed) : core.mldsa65PublicKey(seed);
        if (!persist || isEphemeralKind(kind)) {
          row = { rawSeed: new Uint8Array(seed), publicKey };
        } else {
          const binding = `${isMLKemKind(kind) ? "pq-seed:mlkem:" : "pq-seed:mldsa:"}${hex(publicKey)}`;
          const sealedSeed = await sealLocalValue(binding, seed);
          row = { sealedSeed, publicKey };
        }
      } finally {
        seed.fill(0);
      }
    } else {
      const alg = keyAlgForKind(kind);
      const pair = (await crypto.subtle.generateKey({ name: alg }, false, alg === "Ed25519" ? ["sign", "verify"] : ["deriveBits"])) as CryptoKeyPair;
      publicKey = new Uint8Array(await crypto.subtle.exportKey("raw", pair.publicKey));
      row = { privateKey: pair.privateKey, publicKey };
    }
    if (!persist || isEphemeralKind(kind)) {
      this.persistentKeys.delete(id);
      zeroRowSeed(this.ephemeralKeys.get(id));
      this.ephemeralKeys.set(id, row);
      return publicKey;
    }
    const idb = this.getIDB();
    this.ensureIDBCache(idb);
    this.persistentKeys.delete(id);
    const gen = ++this.cacheGeneration;
    await withDB(idb, (db) =>
      runTx(db, V4_STORE_KEYS, "readwrite", "key store write failed", (tx) => {
        tx.objectStore(V4_STORE_KEYS).put(row, id);
        return () => undefined;
      }),
    );
    if (this.cacheGeneration === gen) {
      this.persistentKeys.set(id, row);
    }
    return publicKey;
  }

  private async loadKey(kind: SecurityKeyKind, slot: string): Promise<StoredKeyRow | undefined> {
    const id = keyId(kind, slot);
    const mem = this.ephemeralKeys.get(id);
    if (mem || isEphemeralKind(kind)) return mem;
    const idb = this.getIDB();
    this.ensureIDBCache(idb);
    const cached = this.persistentKeys.get(id);
    if (cached) return cached;
    const gen = this.cacheGeneration;
    const row = await withDB(idb, (db) =>
      runTx(db, V4_STORE_KEYS, "readonly", "key store read failed", (tx) => {
        const req = tx.objectStore(V4_STORE_KEYS).get(id) as IDBRequest<StoredKeyRow | undefined>;
        return () => req.result;
      }),
    );
    if (hasStoredKeyMaterial(row) && this.cacheGeneration === gen) {
      this.persistentKeys.set(id, row!);
    }
    return row;
  }

  async signKey(kind: SecurityKeyKind, slot: string, message: Uint8Array, context = ""): Promise<Uint8Array> {
    const row = await this.loadKey(kind, slot);
    if (!row) throw new Error("missing signing key");
    if (isMLDSAKind(kind)) {
      const seed = await this.openRowSeed(row);
      try {
        return RemoteAgentCore.fromGlobal().mldsa65Sign(seed, message, context);
      } finally {
        seed.fill(0);
      }
    }
    if (!row.privateKey) throw new Error("missing signing key");
    return new Uint8Array(await crypto.subtle.sign("Ed25519", row.privateKey, toAB(message)));
  }

  async agreeKey(
    kind: SecurityKeyKind,
    slot: string,
    peerPublic: Uint8Array,
    mlkem?: { kind: SecurityKeyKind; slot: string; info: Uint8Array; exportLabel: Uint8Array },
  ): Promise<Uint8Array> {
    const row = await this.loadKey(kind, slot);
    if (!row?.privateKey) throw new Error("missing agreement key");
    if (mlkem && mlkem.kind !== SecurityKeyKind.UNSPECIFIED) {
      if (peerPublic.byteLength !== MLKEM_HYBRID_ENC_SIZE || row.publicKey.byteLength !== 32) {
        throw new Error("invalid hybrid kem encapsulation");
      }
      const mlkemRow = await this.loadKey(mlkem.kind, mlkem.slot);
      if (!mlkemRow) throw new Error("missing mlkem agreement key");
      const epkX = peerPublic.subarray(MLKEM_CIPHERTEXT_SIZE, MLKEM_HYBRID_ENC_SIZE);
      const peer = await crypto.subtle.importKey("raw", toAB(epkX), "X25519", false, []);
      const dh = new Uint8Array(await crypto.subtle.deriveBits({ name: "X25519", public: peer }, row.privateKey, 256));
      const seed = await this.openRowSeed(mlkemRow);
      try {
        return RemoteAgentCore.fromGlobal().hpkeHybridExportOpenWithDH(
          seed,
          row.publicKey,
          epkX,
          dh,
          peerPublic,
          mlkem.info,
          mlkem.exportLabel,
        );
      } finally {
        seed.fill(0);
        dh.fill(0);
      }
    }
    if (peerPublic.byteLength !== 32) throw new Error("missing agreement key or invalid peer public key");
    const peer = await crypto.subtle.importKey("raw", toAB(peerPublic), "X25519", false, []);
    return new Uint8Array(await crypto.subtle.deriveBits({ name: "X25519", public: peer }, row.privateKey, 256));
  }

  async encapsulate(recipients: SecurityEncapsulateRecipient[]): Promise<SecurityEncapsulatedPair[]> {
    return Promise.all(
      recipients.map(async (r) => {
        if (r.xPublic.byteLength !== 32) throw new Error("invalid recipient x25519 public key");
        if (r.mlkemPublic.byteLength > 0) {
          const out = RemoteAgentCore.fromGlobal().hpkeHybridExportSeal(r.mlkemPublic, r.xPublic, r.info, r.exportLabel);
          if (out.byteLength !== MLKEM_HYBRID_ENC_SIZE + 32) throw new Error("invalid hybrid seal output");
          return create(SecurityEncapsulatedPairSchema, {
            memberId: r.memberId,
            enc: out.slice(0, MLKEM_HYBRID_ENC_SIZE),
            exportedKey: out.slice(MLKEM_HYBRID_ENC_SIZE, MLKEM_HYBRID_ENC_SIZE + 32),
          });
        }
        const eph = (await crypto.subtle.generateKey({ name: "X25519" }, false, ["deriveBits"])) as CryptoKeyPair;
        const enc = new Uint8Array(await crypto.subtle.exportKey("raw", eph.publicKey));
        const peer = await crypto.subtle.importKey("raw", toAB(r.xPublic), "X25519", false, []);
        const dh = new Uint8Array(await crypto.subtle.deriveBits({ name: "X25519", public: peer }, eph.privateKey, 256));
        return create(SecurityEncapsulatedPairSchema, { memberId: r.memberId, enc, dh });
      }),
    );
  }

  async discardKey(eff: SecurityKeyDiscardEffect): Promise<void> {
    const id = keyId(eff.keyKind, eff.slot);
    this.cacheGeneration++;
    zeroRowSeed(this.ephemeralKeys.get(id));
    this.ephemeralKeys.delete(id);
    this.persistentKeys.delete(id);
    if (isEphemeralKind(eff.keyKind)) return;
    const idb = this.getIDB();
    this.ensureIDBCache(idb);
    await withDB(idb, (db) =>
      runTx(db, V4_STORE_KEYS, "readwrite", "key discard failed", (tx) => {
        tx.objectStore(V4_STORE_KEYS).delete(id);
        return () => undefined;
      }),
    );
  }

  async executeStorage(
    eff: SecurityStorageEffect,
    opts?: { defaultServer?: string; defaultDeviceId?: string },
  ): Promise<SecurityStorageResultEvent> {
    const idb = this.getIDB();
    this.ensureIDBCache(idb);
    if (eff.op === SecurityStorageOp.CLEAR_ALL) {
      this.clearMemoryCache();
      this.dismissUpgradeNotice();
      await withDB(idb, (db) =>
        runTx(db, [V4_STORE_BUCKETS, V4_STORE_KEYS, V4_STORE_META], "readwrite", "clear all failed", (tx) => {
          for (const s of [V4_STORE_BUCKETS, V4_STORE_KEYS, V4_STORE_META]) tx.objectStore(s).clear();
          return () => undefined;
        }),
      );
      for (const block of activeCacheWriteBlockers) {
        try { block(); } catch { /* ignore */ }
      }
      broadcastLogout();
      return create(SecurityStorageResultEventSchema, { opId: eff.opId });
    }

    const gen = this.cacheGeneration;
    return withDB(idb, async (db) => {
      if (eff.op === SecurityStorageOp.READ) {
        return runTx(db, [V4_STORE_BUCKETS, V4_STORE_KEYS], "readonly", "storage read failed", (tx) => {
          const bReq = tx.objectStore(V4_STORE_BUCKETS).get(bucketId(eff.bucket, eff.key)) as IDBRequest<StoredBucketRow | undefined>;
          const readPubs = readPubsFromTx(tx);
          return () => {
            const row = bReq.result;
            const pubsInfo = readPubs();
            this.syncDeviceKeyCache(pubsInfo, gen);
            return create(SecurityStorageResultEventSchema, {
              opId: eff.opId,
              found: !!row,
              revision: row?.revision ?? "",
              data: row?.data ? toAB(row.data) : new Uint8Array(),
              ...pubsInfo.pubs,
            });
          };
        });
      }

      if (eff.op === SecurityStorageOp.READ_BOOTSTRAP) {
        const res = await runTx(db, [V4_STORE_BUCKETS, V4_STORE_KEYS, V4_STORE_META], "readonly", "bootstrap read failed", (tx) => {
          const bStore = tx.objectStore(V4_STORE_BUCKETS);
          const allReq = bStore.getAll() as IDBRequest<StoredBucketRow[]>;
          const keysReq = bStore.getAllKeys() as IDBRequest<string[]>;
          const loginReq = tx.objectStore(V4_STORE_META).get(LOGIN_TOKEN_KEY) as IDBRequest<SealedLocalValue | undefined>;
          const readPubs = readPubsFromTx(tx);
          return () => {
            const entries: StoredBucketRow[] = [];
            const vals = allReq.result ?? [];
            const keys = keysReq.result ?? [];
            for (let i = 0; i < vals.length; i++) {
              const parsed = typeof keys[i] === "string" ? parseBucketId(keys[i]) : undefined;
              const bucket = vals[i].bucket || parsed?.bucket || SecurityStoreBucket.UNSPECIFIED;
              const key = vals[i].key || parsed?.key || "";
              if (eff.bucket !== SecurityStoreBucket.UNSPECIFIED && bucket !== eff.bucket) continue;
              entries.push({ bucket, key, revision: vals[i].revision, data: vals[i].data });
            }
            const pubsInfo = readPubs();
            this.syncDeviceKeyCache(pubsInfo, gen);
            return { entries, pubs: pubsInfo.pubs, sealedLogin: loginReq.result };
          };
        });
        const hasRecord = res.entries.some(
          (e) => e.bucket === SecurityStoreBucket.RECORD && e.data.byteLength > 0,
        );
        const hasV4 = res.entries.some(
          (e) =>
            e.data.byteLength > 0 &&
            (e.bucket === SecurityStoreBucket.RECORD || e.bucket === SecurityStoreBucket.OPERATION || e.bucket === SecurityStoreBucket.REGISTRATION_INTENT),
        );
        const legacyCleared = !hasV4 ? await this.detectAndClearLegacySecurityV3() : (this.dismissUpgradeNotice(), false);
        let loginToken = "";
        let loginTokenExpiresMs = 0n;
        if (hasRecord && res.sealedLogin) {
          const expectedBinding = opts?.defaultServer && opts?.defaultDeviceId
            ? JSON.stringify([opts.defaultServer, opts.defaultDeviceId])
            : undefined;
          if (!expectedBinding || res.sealedLogin.binding === expectedBinding) {
            try {
              const parsed = JSON.parse(new TextDecoder().decode(await openLocalValue(res.sealedLogin))) as LoginToken;
              if (typeof parsed.token === "string" && parsed.token && Number.isFinite(parsed.expiresMs)) {
                loginToken = parsed.token;
                loginTokenExpiresMs = BigInt(Math.trunc(parsed.expiresMs));
              }
            } catch {
              /* Ignore unreadable login token; Core will run login challenge. */
            }
          }
        }
        return create(SecurityStorageResultEventSchema, {
          opId: eff.opId,
          entries: res.entries.map((e) => create(SecurityStorageEntrySchema, { bucket: e.bucket, key: e.key, revision: e.revision, data: toAB(e.data) })),
          legacyCleared,
          ...(loginToken ? { loginToken, loginTokenExpiresMs } : {}),
          ...res.pubs,
        });
      }

      if (eff.op === SecurityStorageOp.WRITE_CAS || eff.op === SecurityStorageOp.DELETE_CAS) {
        return runTx(db, [V4_STORE_BUCKETS, V4_STORE_KEYS], "readwrite", "cas write failed", (tx) => {
          const store = tx.objectStore(V4_STORE_BUCKETS);
          const id = bucketId(eff.bucket, eff.key);
          const getReq = store.get(id) as IDBRequest<StoredBucketRow | undefined>;
          const readPubs = readPubsFromTx(tx);
          let conflict = false;
          let dismissNotice = false;
          getReq.onsuccess = () => {
            conflict = isCasConflict(getReq.result, eff.expectedRevision, eff.createOnly, eff.op === SecurityStorageOp.DELETE_CAS);
            if (conflict) return;
            if (eff.op === SecurityStorageOp.DELETE_CAS) {
              store.delete(id);
            } else {
              store.put({ bucket: eff.bucket, key: eff.key, revision: eff.nextRevision, data: toAB(eff.data) } satisfies StoredBucketRow, id);
              if (eff.bucket === SecurityStoreBucket.RECORD) dismissNotice = true;
            }
          };
          return () => {
            if (dismissNotice) this.dismissUpgradeNotice();
            const pubsInfo = readPubs();
            this.syncDeviceKeyCache(pubsInfo, gen);
            return create(SecurityStorageResultEventSchema, {
              opId: eff.opId,
              conflict,
              revision: conflict || eff.op === SecurityStorageOp.DELETE_CAS ? "" : eff.nextRevision,
              ...pubsInfo.pubs,
            });
          };
        });
      }

      if (eff.op === SecurityStorageOp.BATCH_COMMIT) {
        return new Promise<SecurityStorageResultEvent>((resolve, reject) => {
          const tx = db.transaction([V4_STORE_BUCKETS, V4_STORE_KEYS, V4_STORE_META], "readwrite", { durability: "strict" });
          const bStore = tx.objectStore(V4_STORE_BUCKETS);
          const kStore = tx.objectStore(V4_STORE_KEYS);
          const mStore = tx.objectStore(V4_STORE_META);
          let conflict = false;
          let outcomeErr = "";
          let onCommitted: (() => void) | undefined;
          let readPubs: ReturnType<typeof readPubsFromTx> | undefined;

          const curReqs = eff.batch.map((w) => bStore.get(bucketId(w.bucket, w.key)) as IDBRequest<StoredBucketRow | undefined>);
          const candEdId = eff.promoteEdSlot ? keyId(SecurityKeyKind.CANDIDATE_ED, eff.promoteEdSlot) : "";
          const candXId = eff.promoteXSlot ? keyId(SecurityKeyKind.CANDIDATE_X, eff.promoteXSlot) : "";
          const candMLKemId = eff.promoteMlkemSlot ? keyId(SecurityKeyKind.CANDIDATE_MLKEM, eff.promoteMlkemSlot) : "";
          const candMLDSAId = eff.promoteMldsaSlot ? keyId(SecurityKeyKind.CANDIDATE_MLDSA, eff.promoteMldsaSlot) : "";
          const edCandReq = candEdId ? (kStore.get(candEdId) as IDBRequest<StoredKeyRow | undefined>) : undefined;
          const xCandReq = candXId ? (kStore.get(candXId) as IDBRequest<StoredKeyRow | undefined>) : undefined;
          const mlkemCandReq = candMLKemId ? (kStore.get(candMLKemId) as IDBRequest<StoredKeyRow | undefined>) : undefined;
          const mldsaCandReq = candMLDSAId ? (kStore.get(candMLDSAId) as IDBRequest<StoredKeyRow | undefined>) : undefined;
          let pendingReads =
            curReqs.length +
            (edCandReq ? 1 : 0) +
            (xCandReq ? 1 : 0) +
            (mlkemCandReq ? 1 : 0) +
            (mldsaCandReq ? 1 : 0);

          const applyCommit = () => {
            try {
              conflict = eff.batch.some((w, i) => isCasConflict(curReqs[i].result, w.expectedRevision, w.createOnly, w.remove));
              if (conflict) {
                readPubs = readPubsFromTx(tx);
                return;
              }
              const ephemeralDeletes: string[] = [];
              const persistentDeletes: string[] = [];
              const promotedKeys: Array<[string, StoredKeyRow]> = [];
              let recordCommitted = false;
              const promote = (slot: string, id: string, req: IDBRequest<StoredKeyRow | undefined> | undefined, target: SecurityKeyKind, label: string) => {
                if (!slot) return;
                const cand = req?.result ?? this.ephemeralKeys.get(id);
                if (!hasStoredKeyMaterial(cand)) throw new Error(`missing promote ${label} slot`);
                const targetId = keyId(target, "");
                kStore.put(cand, targetId);
                kStore.delete(id);
                ephemeralDeletes.push(id);
                persistentDeletes.push(id);
                promotedKeys.push([targetId, cand!]);
              };
              promote(eff.promoteEdSlot, candEdId, edCandReq, SecurityKeyKind.DEVICE_ED, "ed");
              promote(eff.promoteXSlot, candXId, xCandReq, SecurityKeyKind.DEVICE_X, "x");
              promote(eff.promoteMlkemSlot, candMLKemId, mlkemCandReq, SecurityKeyKind.DEVICE_MLKEM, "mlkem");
              promote(eff.promoteMldsaSlot, candMLDSAId, mldsaCandReq, SecurityKeyKind.DEVICE_MLDSA, "mldsa");
              for (const w of eff.batch) {
                const id = bucketId(w.bucket, w.key);
                if (w.remove) bStore.delete(id);
                else {
                  bStore.put({ bucket: w.bucket, key: w.key, revision: w.nextRevision, data: toAB(w.data) } satisfies StoredBucketRow, id);
                  if (w.bucket === SecurityStoreBucket.RECORD) recordCommitted = true;
                }
              }
              for (const slot of eff.discardSlots) {
                for (const kind of [
                  SecurityKeyKind.CANDIDATE_ED,
                  SecurityKeyKind.CANDIDATE_X,
                  SecurityKeyKind.EPHEMERAL_X,
                  SecurityKeyKind.CANDIDATE_MLKEM,
                  SecurityKeyKind.EPHEMERAL_MLKEM,
                  SecurityKeyKind.CANDIDATE_MLDSA,
                ]) {
                  const id = keyId(kind, slot);
                  ephemeralDeletes.push(id);
                  if (!isEphemeralKind(kind)) {
                    kStore.delete(id);
                    persistentDeletes.push(id);
                  }
                }
              }
              if (eff.clearLoginToken) mStore.delete(LOGIN_TOKEN_KEY);
              onCommitted = () => {
                this.cacheGeneration++;
                for (const id of ephemeralDeletes) {
                  zeroRowSeed(this.ephemeralKeys.get(id));
                  this.ephemeralKeys.delete(id);
                }
                for (const id of persistentDeletes) this.persistentKeys.delete(id);
                for (const [id, row] of promotedKeys) this.persistentKeys.set(id, row);
                if (recordCommitted) this.dismissUpgradeNotice();
              };
              readPubs = readPubsFromTx(tx);
            } catch (e) {
              outcomeErr = errorMessage(e);
              try { tx.abort(); } catch { /* ignore */ }
            }
          };

          const onReadDone = () => { if (--pendingReads === 0) applyCommit(); };
          if (pendingReads === 0) applyCommit();
          else {
            for (const req of curReqs) req.onsuccess = onReadDone;
            if (edCandReq) edCandReq.onsuccess = onReadDone;
            if (xCandReq) xCandReq.onsuccess = onReadDone;
            if (mlkemCandReq) mlkemCandReq.onsuccess = onReadDone;
            if (mldsaCandReq) mldsaCandReq.onsuccess = onReadDone;
          }
          tx.oncomplete = () => {
            onCommitted?.();
            const pubsInfo = readPubs?.();
            if (pubsInfo) {
              this.syncDeviceKeyCache(pubsInfo, onCommitted ? this.cacheGeneration : gen);
            }
            resolve(create(SecurityStorageResultEventSchema, {
              opId: eff.opId,
              conflict,
              error: outcomeErr,
              ...(pubsInfo ? pubsInfo.pubs : {}),
            }));
          };
          tx.onabort = tx.onerror = () => {
            if (outcomeErr) resolve(create(SecurityStorageResultEventSchema, { opId: eff.opId, error: outcomeErr }));
            else reject(tx.error ?? new Error("batch commit failed"));
          };
        });
      }

      return create(SecurityStorageResultEventSchema, { opId: eff.opId, error: "unsupported storage op" });
    });
  }
}

export const securityStoreV4 = new SecurityStoreV4();

async function sealLocalValue(binding: string, bytes: Uint8Array): Promise<SealedLocalValue> {
  const key = await crypto.subtle.generateKey({ name: "AES-GCM", length: 256 }, false, ["encrypt", "decrypt"]);
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const ciphertext = await crypto.subtle.encrypt({ name: "AES-GCM", iv, additionalData: new TextEncoder().encode(binding) }, key, toAB(bytes));
  return { binding, key, iv, ciphertext };
}

async function openLocalValue(stored: SealedLocalValue): Promise<Uint8Array> {
  if (!(stored.key instanceof CryptoKey) || stored.key.extractable) throw new Error("corrupt wrapped key");
  return new Uint8Array(await crypto.subtle.decrypt({ name: "AES-GCM", iv: stored.iv, additionalData: new TextEncoder().encode(stored.binding) }, stored.key, stored.ciphertext));
}

function readMetaIfHasRecord<T = SealedLocalValue>(db: IDBDatabase, metaKey: string, failMsg: string): Promise<T | undefined> {
  return runTx(db, [V4_STORE_BUCKETS, V4_STORE_META], "readonly", failMsg, (tx) => {
    const bReq = tx.objectStore(V4_STORE_BUCKETS).get(RECORD_ID) as IDBRequest<StoredBucketRow | undefined>;
    const mReq = tx.objectStore(V4_STORE_META).get(metaKey) as IDBRequest<T | undefined>;
    return () => (bReq.result?.data.byteLength ? mReq.result : undefined);
  });
}

function writeMetaIfHasRecord(
  failMsg: string,
  abortOnMissing: boolean,
  apply: (mStore: IDBObjectStore) => void,
  idb: IDBFactory = indexedDB,
): Promise<void> {
  return withDB(idb, (db) =>
    runTx(db, [V4_STORE_BUCKETS, V4_STORE_META], "readwrite", failMsg, (tx) => {
      const bReq = tx.objectStore(V4_STORE_BUCKETS).get(RECORD_ID) as IDBRequest<StoredBucketRow | undefined>;
      bReq.onsuccess = () => {
        if (bReq.result?.data.byteLength) apply(tx.objectStore(V4_STORE_META));
        else if (abortOnMissing) tx.abort();
      };
      return () => undefined;
    }),
  );
}

export async function saveLoginToken(server: string, memberID: string, token: LoginToken, idb: IDBFactory = indexedDB): Promise<void> {
  const sealed = await sealLocalValue(JSON.stringify([server, memberID]), new TextEncoder().encode(JSON.stringify(token)));
  await writeMetaIfHasRecord("save login token failed", false, (mStore) => mStore.put(sealed, LOGIN_TOKEN_KEY), idb);
}

export async function clearLoginToken(server: string, memberID: string, idb: IDBFactory = indexedDB): Promise<void> {
  const binding = JSON.stringify([server, memberID]);
  await withDB(idb, (db) =>
    new Promise<void>((resolve) => {
      const tx = db.transaction(V4_STORE_META, "readwrite", { durability: "strict" });
      const mStore = tx.objectStore(V4_STORE_META);
      const getReq = mStore.get(LOGIN_TOKEN_KEY) as IDBRequest<SealedLocalValue | undefined>;
      getReq.onsuccess = () => { if (getReq.result?.binding === binding) mStore.delete(LOGIN_TOKEN_KEY); };
      tx.oncomplete = tx.onabort = tx.onerror = () => resolve();
    }),
  );
}

export async function loadLoginToken(server: string, memberID: string, now = Date.now(), idb: IDBFactory = indexedDB): Promise<LoginToken | undefined> {
  const binding = JSON.stringify([server, memberID]);
  const stored = await withDB(idb, (db) => readMetaIfHasRecord(db, LOGIN_TOKEN_KEY, "load login token failed"));
  if (!stored || stored.binding !== binding) return undefined;
  try {
    const token = JSON.parse(new TextDecoder().decode(await openLocalValue(stored))) as LoginToken;
    if (typeof token.token !== "string" || !token.token || !Number.isFinite(token.expiresMs)) {
      await clearLoginToken(server, memberID, idb);
      return undefined;
    }
    if (now > 0 && token.expiresMs < now + 86_400_000) {
      await clearLoginToken(server, memberID, idb);
      return undefined;
    }
    return token;
  } catch {
    await clearLoginToken(server, memberID, idb);
    return undefined;
  }
}

const LEGACY_COMPOSER_PREFIX = "local-content:composer";

/** Drops pre-3C-1 sealed composer drafts & image bytes from META without migrating (Contract §0.5). */
export async function purgeLegacyComposerLocalData(idb: IDBFactory = indexedDB): Promise<void> {
  await withDB(idb, (db) =>
    runTx(db, V4_STORE_META, "readwrite", "purge legacy composer drafts failed", (tx) => {
      const mStore = tx.objectStore(V4_STORE_META);
      mStore.delete(LEGACY_COMPOSER_PREFIX);
      const cur = mStore.openCursor(IDBKeyRange.bound(LEGACY_COMPOSER_PREFIX + "/", LEGACY_COMPOSER_PREFIX + "/\uffff"));
      cur.onsuccess = () => {
        if (cur.result) {
          cur.result.delete();
          cur.result.continue();
        }
      };
      return () => undefined;
    }),
  );
}

const DRAFT_V1_PREFIX = "draft-v1:";
const BLOB_KEY_META_KEY = `${DRAFT_V1_PREFIX}blob-key`;

interface StoredAttachmentBlobKey {
  binding: string;
  key: CryptoKey;
}

export async function loadAttachmentBlobKey(
  server: string,
  memberID: string,
  idb: IDBFactory = indexedDB,
): Promise<CryptoKey | undefined> {
  const owner = JSON.stringify([server, memberID]);
  const stored = await withDB(idb, (db) => readMetaIfHasRecord<StoredAttachmentBlobKey>(db, BLOB_KEY_META_KEY, "load attachment blob key failed"));
  if (!stored || stored.binding !== owner || !(stored.key instanceof CryptoKey) || stored.key.extractable) {
    return undefined;
  }
  return stored.key;
}

export async function getOrCreateAttachmentBlobKey(
  server: string,
  memberID: string,
  idb: IDBFactory = indexedDB,
): Promise<CryptoKey> {
  const existing = await loadAttachmentBlobKey(server, memberID, idb);
  if (existing) return existing;
  const owner = JSON.stringify([server, memberID]);
  const fresh = await crypto.subtle.generateKey({ name: "AES-GCM", length: 256 }, false, ["encrypt", "decrypt"]);
  return withDB(idb, (db) =>
    runTx(db, [V4_STORE_BUCKETS, V4_STORE_META], "readwrite", "save attachment blob key failed", (tx) => {
      const bStore = tx.objectStore(V4_STORE_BUCKETS);
      const mStore = tx.objectStore(V4_STORE_META);
      const bReq = bStore.get(RECORD_ID) as IDBRequest<StoredBucketRow | undefined>;
      const mReq = mStore.get(BLOB_KEY_META_KEY) as IDBRequest<StoredAttachmentBlobKey | undefined>;
      let chosen = fresh;
      let pending = 2;
      const decide = () => {
        if (--pending !== 0) return;
        if (!bReq.result?.data.byteLength) {
          tx.abort();
          return;
        }
        const cur = mReq.result;
        if (cur && cur.binding === owner && cur.key instanceof CryptoKey && !cur.key.extractable) {
          chosen = cur.key;
          return;
        }
        mStore.put({ binding: owner, key: fresh } satisfies StoredAttachmentBlobKey, BLOB_KEY_META_KEY);
      };
      bReq.onsuccess = decide;
      mReq.onsuccess = decide;
      return () => chosen;
    }),
  );
}

export type DraftRecordBucketName = "draft" | "outbox";

export interface SealedDraftRecordEntry {
  bucket: DraftRecordBucketName;
  key: string;
  data: Uint8Array;
  corrupt: boolean;
}

function draftMetaKey(bucket: DraftRecordBucketName, key: string): string {
  return `${DRAFT_V1_PREFIX}${bucket}:${key}`;
}

function parseDraftMetaKey(rawKey: string): { bucket: DraftRecordBucketName; key: string } | undefined {
  if (!rawKey.startsWith(DRAFT_V1_PREFIX)) return undefined;
  const rest = rawKey.slice(DRAFT_V1_PREFIX.length);
  if (rest.startsWith("draft:")) return { bucket: "draft", key: rest.slice("draft:".length) };
  if (rest.startsWith("outbox:")) return { bucket: "outbox", key: rest.slice("outbox:".length) };
  return undefined;
}

export async function listDraftRecords(
  server: string,
  memberID: string,
  idb: IDBFactory = indexedDB,
): Promise<SealedDraftRecordEntry[]> {
  const owner = JSON.stringify([server, memberID]);
  const rawEntries = await withDB(idb, (db) =>
    runTx(db, [V4_STORE_BUCKETS, V4_STORE_META], "readonly", "list draft records failed", (tx) => {
      const bReq = tx.objectStore(V4_STORE_BUCKETS).get(RECORD_ID) as IDBRequest<StoredBucketRow | undefined>;
      const mStore = tx.objectStore(V4_STORE_META);
      const range = IDBKeyRange.bound(DRAFT_V1_PREFIX, DRAFT_V1_PREFIX + "\uffff");
      const items: Array<{ metaKey: string; value: SealedLocalValue }> = [];
      const cur = mStore.openCursor(range);
      cur.onsuccess = () => {
        const e = cur.result;
        if (!e) return;
        if (typeof e.key === "string") {
          items.push({ metaKey: e.key, value: e.value as SealedLocalValue });
        }
        e.continue();
      };
      return () => (bReq.result?.data.byteLength ? items : []);
    }),
  );
  const out: SealedDraftRecordEntry[] = [];
  for (const { metaKey, value } of rawEntries) {
    const parsed = parseDraftMetaKey(metaKey);
    if (!parsed || !parsed.key) continue;
    const expectedBinding = JSON.stringify([owner, metaKey]);
    if (!value || value.binding !== expectedBinding || !(value.key instanceof CryptoKey) || value.key.extractable) {
      out.push({ bucket: parsed.bucket, key: parsed.key, data: new Uint8Array(), corrupt: true });
      continue;
    }
    try {
      const data = await openLocalValue(value);
      out.push({ bucket: parsed.bucket, key: parsed.key, data, corrupt: false });
    } catch {
      out.push({ bucket: parsed.bucket, key: parsed.key, data: new Uint8Array(), corrupt: true });
    }
  }
  return out;
}

export async function readDraftRecord(
  server: string,
  memberID: string,
  bucket: DraftRecordBucketName,
  key: string,
  idb: IDBFactory = indexedDB,
): Promise<{ found: boolean; data?: Uint8Array; corrupt?: boolean }> {
  const metaKey = draftMetaKey(bucket, key);
  const expectedBinding = JSON.stringify([JSON.stringify([server, memberID]), metaKey]);
  const stored = await withDB(idb, (db) => readMetaIfHasRecord(db, metaKey, "read draft record failed"));
  if (!stored) return { found: false };
  if (stored.binding !== expectedBinding || !(stored.key instanceof CryptoKey) || stored.key.extractable) {
    return { found: false, corrupt: true };
  }
  try {
    return { found: true, data: await openLocalValue(stored) };
  } catch {
    return { found: false, corrupt: true };
  }
}

export async function writeDraftRecord(
  server: string,
  memberID: string,
  bucket: DraftRecordBucketName,
  key: string,
  data: Uint8Array,
  idb: IDBFactory = indexedDB,
): Promise<void> {
  const metaKey = draftMetaKey(bucket, key);
  const binding = JSON.stringify([JSON.stringify([server, memberID]), metaKey]);
  const sealed = await sealLocalValue(binding, data);
  await writeMetaIfHasRecord("write draft record failed", true, (mStore) => mStore.put(sealed, metaKey), idb);
}

export async function deleteDraftRecord(
  bucket: DraftRecordBucketName,
  key: string,
  idb: IDBFactory = indexedDB,
): Promise<void> {
  const metaKey = draftMetaKey(bucket, key);
  await withDB(idb, (db) =>
    runTx(db, V4_STORE_META, "readwrite", "delete draft record failed", (tx) => {
      tx.objectStore(V4_STORE_META).delete(metaKey);
      return () => undefined;
    }),
  );
}

export async function clearAllDraftRecords(idb: IDBFactory = indexedDB): Promise<void> {
  await withDB(idb, (db) =>
    runTx(db, V4_STORE_META, "readwrite", "clear draft records failed", (tx) => {
      const mStore = tx.objectStore(V4_STORE_META);
      const cur = mStore.openCursor(IDBKeyRange.bound(DRAFT_V1_PREFIX, DRAFT_V1_PREFIX + "\uffff"));
      cur.onsuccess = () => {
        const e = cur.result;
        if (!e) return;
        e.delete();
        e.continue();
      };
      return () => undefined;
    }),
  );
}
