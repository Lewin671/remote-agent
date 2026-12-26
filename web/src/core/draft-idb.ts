import { V4_STORE_BUCKETS, V4_STORE_META } from "./security-notify-idb";
import {
  openLocalValue,
  readMetaIfHasRecord,
  RECORD_ID,
  runTx,
  sealLocalValue,
  withDB,
  writeMetaIfHasRecord,
  type SealedLocalValue,
  type StoredBucketRow,
} from "./security-v4-idb";

const LEGACY_COMPOSER_PREFIX = "local-content:composer";
const DRAFT_V1_PREFIX = "draft-v1:";
const BLOB_KEY_META_KEY = `${DRAFT_V1_PREFIX}blob-key`;

interface StoredAttachmentBlobKey {
  binding: string;
  key: CryptoKey;
}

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
