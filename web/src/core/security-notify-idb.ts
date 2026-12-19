// Side-effect-free read-only IndexedDB access for the Service Worker push
// notification path (zero protobuf/React dependencies).

export const V4_DB_NAME = "remote-agent-security-v4";
export const V4_STORE_BUCKETS = "buckets";
export const V4_STORE_KEYS = "keys";
export const V4_STORE_META = "meta";

// Matches SecurityStoreBucket.RECORD (= 1), SecurityKeyKind.DEVICE_X (= 2), and DEVICE_MLKEM (= 6) in security.proto.
const RECORD_ID = "1:record";
const DEVICE_X_KEY_ID = "2:";
const DEVICE_MLKEM_KEY_ID = "6:";

interface StoredNotifyRecordRow {
  revision: string;
  data: Uint8Array;
}

interface StoredNotifyKeyRow {
  privateKey?: CryptoKey;
  publicKey?: Uint8Array;
  sealedSeed?: {
    binding: string;
    key: CryptoKey;
    iv: Uint8Array<ArrayBuffer>;
    ciphertext: ArrayBuffer;
  };
}

/** Read-only Service Worker helper: reads v4 RECORD, DEVICE_X, and optional wrapped DEVICE_MLKEM seed without writes or network. */
export async function readV4RecordForNotify(): Promise<
  { recordBlob: Uint8Array; revision: string; xPrivate: CryptoKey; xPublic?: Uint8Array; mlkemSeed?: Uint8Array } | undefined
> {
  if (typeof indexedDB === "undefined") return undefined;
  let hasV4 = true;
  try {
    if (typeof indexedDB.databases === "function") hasV4 = (await indexedDB.databases()).some((d) => d.name === V4_DB_NAME);
  } catch { hasV4 = true; }
  if (!hasV4) return undefined;
  const raw = await new Promise<
    { recordBlob: Uint8Array; revision: string; xPrivate: CryptoKey; xPublic?: Uint8Array; sealedMLKem?: StoredNotifyKeyRow["sealedSeed"] } | undefined
  >((resolve, reject) => {
    const req = indexedDB.open(V4_DB_NAME, 1);
    req.onupgradeneeded = () => req.transaction?.abort();
    req.onerror = () => reject(req.error ?? new Error());
    req.onsuccess = () => {
      const db = req.result;
      db.onversionchange = () => db.close();
      if (!db.objectStoreNames.contains(V4_STORE_BUCKETS) || !db.objectStoreNames.contains(V4_STORE_KEYS)) {
        db.close();
        resolve(undefined);
        return;
      }
      const tx = db.transaction([V4_STORE_BUCKETS, V4_STORE_KEYS], "readonly");
      const rReq = tx.objectStore(V4_STORE_BUCKETS).get(RECORD_ID) as IDBRequest<StoredNotifyRecordRow | undefined>;
      const xReq = tx.objectStore(V4_STORE_KEYS).get(DEVICE_X_KEY_ID) as IDBRequest<StoredNotifyKeyRow | undefined>;
      const mReq = tx.objectStore(V4_STORE_KEYS).get(DEVICE_MLKEM_KEY_ID) as IDBRequest<StoredNotifyKeyRow | undefined>;
      tx.oncomplete = () => {
        db.close();
        const rec = rReq.result;
        const x = xReq.result;
        if (!rec?.data.byteLength || !x?.privateKey) {
          resolve(undefined);
          return;
        }
        resolve({
          recordBlob: new Uint8Array(rec.data),
          revision: rec.revision,
          xPrivate: x.privateKey,
          xPublic: x.publicKey ? new Uint8Array(x.publicKey) : undefined,
          sealedMLKem: mReq.result?.sealedSeed,
        });
      };
      tx.onabort = tx.onerror = () => { db.close(); reject(tx.error ?? new Error()); };
    };
  });
  if (!raw) return undefined;
  let mlkemSeed: Uint8Array | undefined;
  const s = raw.sealedMLKem;
  if (s && s.key instanceof CryptoKey && !s.key.extractable) {
    try {
      const plain = await crypto.subtle.decrypt(
        { name: "AES-GCM", iv: s.iv, additionalData: new TextEncoder().encode(s.binding) },
        s.key,
        s.ciphertext,
      );
      mlkemSeed = new Uint8Array(plain);
    } catch {
      mlkemSeed = undefined;
    }
  }
  return {
    recordBlob: raw.recordBlob,
    revision: raw.revision,
    xPrivate: raw.xPrivate,
    xPublic: raw.xPublic,
    mlkemSeed,
  };
}
