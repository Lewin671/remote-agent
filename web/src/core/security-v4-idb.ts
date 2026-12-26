import { SecurityStoreBucket } from "../gen/remoteagent/core/v1/security_pb";
import {
  V4_DB_NAME,
  V4_STORE_BUCKETS,
  V4_STORE_KEYS,
  V4_STORE_META,
} from "./security-notify-idb";

export type B = Uint8Array<ArrayBuffer>;

export const RECORD_ID = `${SecurityStoreBucket.RECORD}:record`;

export interface StoredBucketRow {
  bucket: SecurityStoreBucket;
  key: string;
  revision: string;
  data: Uint8Array;
}

export interface SealedLocalValue {
  binding: string;
  key: CryptoKey;
  iv: B;
  ciphertext: ArrayBuffer;
}

export const toAB = (src: Uint8Array): B => new Uint8Array(src);

function makeFault(reason: string): Error {
  return new Error(reason);
}

export function openV4DB(idb: IDBFactory = indexedDB): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    const req = idb.open(V4_DB_NAME, 1);
    req.onupgradeneeded = () => {
      for (const name of [V4_STORE_BUCKETS, V4_STORE_KEYS, V4_STORE_META]) {
        if (!req.result.objectStoreNames.contains(name)) req.result.createObjectStore(name);
      }
    };
    req.onerror = () => reject(req.error ?? makeFault("indexeddb open failed"));
    req.onsuccess = () => {
      req.result.onversionchange = () => req.result.close();
      resolve(req.result);
    };
  });
}

export async function withDB<T>(idb: IDBFactory, run: (db: IDBDatabase) => Promise<T>): Promise<T> {
  const db = await openV4DB(idb);
  try {
    return await run(db);
  } finally {
    db.close();
  }
}

export function runTx<T>(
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
    tx.onabort = tx.onerror = () => reject(tx.error ?? makeFault(failMsg));
  });
}

export async function sealLocalValue(binding: string, bytes: Uint8Array): Promise<SealedLocalValue> {
  const key = await crypto.subtle.generateKey({ name: "AES-GCM", length: 256 }, false, ["encrypt", "decrypt"]);
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const sealed = await crypto.subtle.encrypt({ name: "AES-GCM", iv, additionalData: new TextEncoder().encode(binding) }, key, toAB(bytes));
  return { binding, key, iv, ciphertext: sealed };
}

export async function openLocalValue(stored: SealedLocalValue): Promise<Uint8Array> {
  if (!(stored.key instanceof CryptoKey) || stored.key.extractable) throw makeFault("corrupt wrapped key");
  return new Uint8Array(await crypto.subtle.decrypt({ name: "AES-GCM", iv: stored.iv, additionalData: new TextEncoder().encode(stored.binding) }, stored.key, stored.ciphertext));
}

export function readMetaIfHasRecord<T = SealedLocalValue>(db: IDBDatabase, metaKey: string, failMsg: string): Promise<T | undefined> {
  return runTx(db, [V4_STORE_BUCKETS, V4_STORE_META], "readonly", failMsg, (tx) => {
    const bReq = tx.objectStore(V4_STORE_BUCKETS).get(RECORD_ID) as IDBRequest<StoredBucketRow | undefined>;
    const mReq = tx.objectStore(V4_STORE_META).get(metaKey) as IDBRequest<T | undefined>;
    return () => (bReq.result?.data.byteLength ? mReq.result : undefined);
  });
}

export function writeMetaIfHasRecord(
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
