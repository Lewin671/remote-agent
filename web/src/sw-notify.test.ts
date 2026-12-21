import { t as message, localeStore } from "./i18n";
import { afterEach, expect, it, vi } from "vitest";
import { create, toBinary } from "@bufbuild/protobuf";
import { deflateRawSync } from "node:zlib";
import { IDBFactory } from "fake-indexeddb";
import { NotifyContentSchema, type NotifyContent } from "./gen/remoteagent/v1/remote_pb";
import { EnvelopeSchema, type Envelope } from "./gen/remoteagent/v1/envelope_pb";
import { NotifyKind } from "./gen/remoteagent/v1/relay_pb";
import { SecurityStoreBucket } from "./gen/remoteagent/core/v1/security_pb";
import { fromHex } from "./crypto";
import {
  encodeV4Record,
  parseTestHeader,
  rawV4Buckets,
  sealTestEnvelope,
  seedV4Database,
  stateHash,
  storedSecurity,
  type SecurityHeader,
} from "./test/stored-security-fixture";
import { GoSecurityFixture, recordFromJSON } from "./test/security-fixture";
import vectors from "../../internal/deviceauth/testdata/domain-v3.json";
import { pushContent, resolveCachedCoreWasm } from "./sw-notify";
import rawSource from "./sw.js?raw";

afterEach(() => { localeStore.overrideForTesting(); vi.restoreAllMocks(); vi.unstubAllGlobals(); vi.useRealTimers(); });
const generic = { title: "remote-agent", body: message("notifications.scheduled_tasks_have_new_results") };

it("opens the actual Go sender's signed and compressed NotifyContent using stored browser keys", async () => {
  const phoneSeed = fromHex(vectors.phone_seed);
  const f = await GoSecurityFixture.create(phoneSeed);
  try {
    const idb = new IDBFactory();
    vi.stubGlobal("indexedDB", idb);
    const { recordBlob, edPublic, xPublic, xPrivate, mlkemSeed, mlkemPublic } = await recordFromJSON(
      await f.fixture.record(f.phone.json.member),
    );
    const edPrivate = await crypto.subtle.importKey(
      "pkcs8",
      new Uint8Array([...fromHex("302e020100300506032b657004220420"), ...phoneSeed]),
      "Ed25519",
      false,
      ["sign"],
    );
    await seedV4Database(idb, { recordBlob, edPrivate, xPrivate, edPublic, xPublic });
    // Store the real PQ ML-KEM seed sealed with a non-extractable AES-GCM key, matching SecurityStoreV4.
    const sealKey = await crypto.subtle.generateKey({ name: "AES-GCM", length: 256 }, false, ["encrypt", "decrypt"]);
    const iv = crypto.getRandomValues(new Uint8Array(12));
    const ciphertext = await crypto.subtle.encrypt({ name: "AES-GCM", iv, additionalData: new TextEncoder().encode("seed") }, sealKey, mlkemSeed);
    const idbDb = await new Promise<IDBDatabase>((resolve, reject) => {
      const open = idb.open("remote-agent-security-v4", 1);
      open.onsuccess = () => resolve(open.result);
      open.onerror = () => reject(open.error);
    });
    await new Promise<void>((resolve, reject) => {
      const tx = idbDb.transaction("keys", "readwrite");
      tx.objectStore("keys").put({ sealedSeed: { binding: "seed", key: sealKey, iv, ciphertext }, publicKey: mlkemPublic }, "6:");
      tx.oncomplete = () => resolve();
      tx.onerror = () => reject(tx.error);
    });
    idbDb.close();
    const decrypt = vi.spyOn(crypto.subtle, "decrypt");
    const text = "结果摘要".repeat(40);
    const env = await f.fixture.seal(f.machine, { kind: 10, machineId: f.machine,
      sessionId: "session", requestId: "scheduled:7", sender: f.machine },
      new Uint8Array(toBinary(NotifyContentSchema, create(NotifyContentSchema, {
        kind: NotifyKind.SCHEDULED, machineId: f.machine, sessionId: "session",
        title: "Go 端任务名", text, sourceEventSeq: 7n,
      }))));
    expect(parseTestHeader(new Uint8Array(env.securityHeader)).compression).toBe(1);
    expect(await pushContent({ session: "session", tag: "session/scheduled:7/NOTIFY_KIND_SCHEDULED",
      content: btoa(String.fromCharCode(...toBinary(EnvelopeSchema, env))) })).toEqual({ title: "Go 端任务名", body: text });
    const turn = await f.fixture.seal(f.machine, { kind: 10, machineId: f.machine,
      sessionId: "session", requestId: "notify:2:8", sender: f.machine },
      new Uint8Array(toBinary(NotifyContentSchema, create(NotifyContentSchema, {
        kind: NotifyKind.TURN_ENDED, machineId: f.machine, sessionId: "session",
        text, sourceEventSeq: 8n, sharedFileCount: 2,
      }))));
    expect(await pushContent({ session: "session", tag: "session/NOTIFY_KIND_TURN_ENDED", body: "A turn ended",
      content: btoa(String.fromCharCode(...toBinary(EnvelopeSchema, turn))) })).toEqual({ title: "remote-agent", body: "A turn ended 附 2 个文件" });
    expect(decrypt).toHaveBeenCalled();
  } finally { await f.fixture.close(); }
}, 20000);

async function notification(fields: Partial<NotifyContent> = {}, header: Partial<SecurityHeader> = {}, compressed = false, wrongKey = false) {
  const f = await storedSecurity();
  const head = f.states.at(-1)!, machine = head.core.members.find((m) => m.kind === 1)!.id;
  let body = toBinary(NotifyContentSchema, create(NotifyContentSchema, {
    machineId: machine, sessionId: "session", kind: NotifyKind.SCHEDULED,
    machineName:"", title: "每天的研究任务", text: "结果摘要", sourceEventSeq: 7n, sharedFileCount: 0, ...fields,
  }));
  if (compressed) body = deflateRawSync(body);
  const env = await sealTestEnvelope(wrongKey ? new Uint8Array(32) : f.secret, undefined, {
    account: f.pin.account, domain: f.pin.domain, epoch: head.core.epoch,
    state: await stateHash(head), contentEpoch: head.core.contentEpoch, sender: machine,
    kind: 10, purpose: 10, machine, session: "session", request: fields.kind === NotifyKind.TURN_ENDED ? "notify:2:7" : "scheduled:7", seq: 0n,
    deadline: 0n, compression: compressed ? 1 : 0, ...header,
  }, new Uint8Array(body), f.machineEd);
  const payload = (envelope: Envelope = env) => ({
    title: "remote-agent", body: generic.body, session: "session",
    tag: fields.kind === NotifyKind.TURN_ENDED ? "session/NOTIFY_KIND_TURN_ENDED" : "session/scheduled:7/NOTIFY_KIND_SCHEDULED",
    content: btoa(String.fromCharCode(...toBinary(EnvelopeSchema, envelope))),
  });
  return { env, payload, f };
}

it.each([false, true])("verifies and decrypts signed scheduled content from IndexedDB (compressed=%s)", async (compressed) => {
  const { payload } = await notification({}, {}, compressed);
  expect(await pushContent(payload())).toEqual({ title: "每天的研究任务", body: "结果摘要" });
});

it("the actual push handler shows decrypted title/summary and falls back after signature tampering", async () => {
  const { env, payload } = await notification();
  const handlers: Record<string, (e: any) => void> = {};
  const showNotification = vi.fn();
  const self = { addEventListener: (kind: string, fn: (e: any) => void) => { handlers[kind] = fn; },
    clients: { matchAll: async () => [] }, registration: { showNotification } };
  new Function("pushContent", "self", "caches", "fetch", rawSource.replace(/^import .*$/m, ""))(
    pushContent, self, {}, vi.fn());
  let work!: Promise<void>;
  const push = () => handlers.push({ data: { json: payload }, waitUntil: (p: Promise<void>) => { work = p; } });
  push(); await work;
  expect(showNotification).toHaveBeenLastCalledWith("每天的研究任务", expect.objectContaining({ body: "结果摘要", data: { session: "session", security: false } }));
  env.signature[0] ^= 1;
  push(); await work;
  expect(showNotification).toHaveBeenLastCalledWith("remote-agent", expect.objectContaining({ body: generic.body }));
});

it("falls back on missing storage, missing content, malformed/oversized payloads, or an invalid signature", async () => {
  const { env, payload } = await notification();
  expect(await pushContent({ ...payload(), content: undefined })).toEqual(generic);
  expect(await pushContent({ ...payload(), content: "invalid base64" })).toEqual(generic);
  expect(await pushContent({ ...payload(), content: "A".repeat(4000) })).toEqual(generic);
  env.signature[0] ^= 1;
  expect(await pushContent(payload())).toEqual(generic);
  const wrongKey = await notification({}, {}, false, true);
  expect(await pushContent(wrongKey.payload())).toEqual(generic);
  await rawV4Buckets("readwrite", (s) => s.delete(`${SecurityStoreBucket.RECORD}:record`));
  expect(await pushContent(payload())).toEqual(generic);
});

it.each([
  { kind: NotifyKind.ATTENTION }, { machineId: "other" }, { sessionId: "other" },
  { sourceEventSeq: 8n }, { title: "" }, { text: "x".repeat(201) },
])("rejects signed content with the wrong type, route or event: %#", async (fields) => {
  const { payload } = await notification(fields);
  expect(await pushContent(payload())).toEqual(generic);
});

it("rejects an unknown future state, a stale lease, and an unavailable key", async () => {
  let n = await notification({}, { epoch: 3n });
  expect(await pushContent(n.payload())).toEqual(generic);
  n = await notification();
  const expiredBlob = encodeV4Record({
    pin: n.f.pin,
    memberID: n.f.memberID,
    rawStates: n.f.rawStates,
    rawLease: n.f.lease.raw,
    floorMs: n.f.lease.notAfter + 1n,
    contentKeys: [{ epoch: 2n, secret: n.f.secret }],
  });
  await rawV4Buckets("readwrite", (s) =>
    s.put({ bucket: SecurityStoreBucket.RECORD, key: "record", revision: crypto.randomUUID(), data: expiredBlob }, `${SecurityStoreBucket.RECORD}:record`),
  );
  expect(await pushContent(n.payload())).toEqual(generic);
  n = await notification();
  const badSecretBlob = encodeV4Record({
    pin: n.f.pin,
    memberID: n.f.memberID,
    rawStates: n.f.rawStates,
    rawLease: n.f.lease.raw,
    floorMs: n.f.lease.issuedAt,
    contentKeys: [{ epoch: 2n, secret: new Uint8Array(32) }],
  });
  await rawV4Buckets("readwrite", (s) =>
    s.put({ bucket: SecurityStoreBucket.RECORD, key: "record", revision: crypto.randomUUID(), data: badSecretBlob }, `${SecurityStoreBucket.RECORD}:record`),
  );
  expect(await pushContent(n.payload())).toEqual(generic);
});

it("does not decrypt attention or security Web Push kinds even if ciphertext is attached", async () => {
  const { payload } = await notification();
  for (const kind of ["ATTENTION", "SECURITY"]) {
    expect(await pushContent({ ...payload(), tag: `session/NOTIFY_KIND_${kind}`, body: "generic" })).toEqual({ title: "remote-agent", body: "generic" });
  }
});

const turnGeneric = { title: "remote-agent", body: "A turn ended" };
it.each([
  { count: undefined, body: "A turn ended", suffix: "" },
  { count: 0, body: "A turn ended", suffix: "" },
  { count: 0, body: "", suffix: "" },
  { count: 1, body: "A turn ended", suffix: "附 1 个文件" },
  { count: 2, body: "", suffix: "附 2 个文件" },
])("appends authenticated turn file count, leaving existing title/body intact: %#", async ({ count, body, suffix }) => {
  const { payload } = await notification({ kind: NotifyKind.TURN_ENDED, sharedFileCount: count }, {}, true);
  expect(await pushContent({ ...payload(), body })).toEqual({ title: "remote-agent", body: [body, suffix].filter(Boolean).join(" ") });
});

it("shows the generic turn body when content is absent, tampered, or misrouted", async () => {
  const { env, payload } = await notification({ kind: NotifyKind.TURN_ENDED, sharedFileCount: 2 });
  const data = () => ({ ...payload(), body: turnGeneric.body });
  expect(await pushContent({ ...data(), content: undefined })).toEqual(turnGeneric);
  expect(await pushContent({ ...data(), session: "other" })).toEqual(turnGeneric);
  const wrongEvent = await notification({ kind: NotifyKind.TURN_ENDED, sharedFileCount: 2 }, { request: "notify:2:8" });
  expect(await pushContent({ ...wrongEvent.payload(), body: turnGeneric.body })).toEqual(turnGeneric);
  env.signature[0] ^= 1;
  expect(await pushContent(data())).toEqual(turnGeneric);
});

it("the push handler displays the file count from an encrypted turn notification", async () => {
  const { payload } = await notification({ kind: NotifyKind.TURN_ENDED, sharedFileCount: 2 });
  const handlers: Record<string, (e: any) => void> = {};
  const showNotification = vi.fn();
  const self = { addEventListener: (kind: string, fn: (e: any) => void) => { handlers[kind] = fn; },
    clients: { matchAll: async () => [] }, registration: { showNotification } };
  new Function("pushContent", "self", "caches", "fetch", rawSource.replace(/^import .*$/m, ""))(
    pushContent, self, {}, vi.fn());
  let work!: Promise<void>;
  handlers.push({ data: { json: () => ({ ...payload(), body: "A turn ended" }) }, waitUntil: (p: Promise<void>) => { work = p; } });
  await work;
  expect(showNotification).toHaveBeenLastCalledWith("remote-agent", expect.objectContaining({ body: "A turn ended 附 2 个文件" }));
});

it.each([1, 2])("uses the English file plural for count %s", async (sharedFileCount) => {
  localeStore.overrideForTesting("en");
  const { payload } = await notification({ kind: NotifyKind.TURN_ENDED, sharedFileCount });
  expect(await pushContent({ ...payload(), body: "" })).toEqual({ title: "remote-agent", body: sharedFileCount === 1 ? "1 file attached" : "2 files attached" });
});

it.each(["zh-CN","en"] as const)("receives verified machine-scoped data-only push in %s",async locale=>{
 localeStore.overrideForTesting(locale);
 const f = await storedSecurity(), head = f.states.at(-1)!, machine = head.core.members.find((m) => m.kind === 1)!.id;
 const content=create(NotifyContentSchema,{kind:NotifyKind.MACHINE_DISK,machineId:machine,machineName:"电脑 A",diskStatus:{observedMs:1700000000000n,availableBytes:1_500_000_000n,pressure:3}});
 const env=await sealTestEnvelope(f.secret,undefined,{account:f.pin.account,domain:f.pin.domain,epoch:head.core.epoch,state:await stateHash(head),contentEpoch:head.core.contentEpoch,sender:machine,kind:10,purpose:10,machine,session:"",request:"disk:1700000000000:3",seq:0n,deadline:0n,compression:0},toBinary(NotifyContentSchema,content),f.machineEd);
 const payload={session:"",machine,tag:`${machine}/NOTIFY_KIND_MACHINE_DISK`,content:btoa(String.fromCharCode(...toBinary(EnvelopeSchema,env)))};
 const result=await pushContent(payload);
 expect(result.machineId).toBe(machine);
 expect(result.tag).toBe(`${machine}/NOTIFY_KIND_MACHINE_DISK`);
 expect(result.title).toContain("电脑 A");
 expect(result.title).toContain("1.5");
 expect(result.body).toBe(locale==="en"?"Clean up now or sessions may not start.":"现在清理，否则会话可能启动不了。");
 expect((await pushContent({...payload,machine:"other"})).machineId).toBeUndefined();
 env.signature[0]^=1;expect((await pushContent({...payload,content:btoa(String.fromCharCode(...toBinary(EnvelopeSchema,env)))})).machineId).toBeUndefined();
});

it("reassembles split core.wasm parts in exact index order and rejects incomplete multi-part sets", async () => {
  const entries = new Map<string, Response>();
  const fakeCache = {
    match: async (req: RequestInfo | URL) => {
      const path = typeof req === "string" ? req : req instanceof URL ? req.pathname : new URL(req.url).pathname;
      return entries.get(path)?.clone();
    },
    keys: async () => [...entries.keys()].map((p) => new Request("https://app.example.com" + p)),
  };

  entries.set("/", new Response('<meta name="app-files" content="/assets/core-a1b2c3d4-01-02-BBBBBBBB.wasm /assets/core-a1b2c3d4-00-02-AAAAAAAA.wasm">'));
  entries.set("/assets/core-a1b2c3d4-00-02-AAAAAAAA.wasm", new Response(new Uint8Array([0, 97, 115, 109])));
  entries.set("/assets/core-deadbeef-01-02-CCCCCCCC.wasm", new Response(new Uint8Array([9, 9, 9, 9])));
  await expect(resolveCachedCoreWasm(fakeCache)).rejects.toThrow("core wasm unavailable");

  entries.set("/assets/core-a1b2c3d4-01-02-BBBBBBBB.wasm", new Response(new Uint8Array([1, 0, 0, 0])));
  const res = await resolveCachedCoreWasm(fakeCache);
  expect(res.headers.get("content-type")).toBe("application/wasm");
  expect(new Uint8Array(await res.arrayBuffer())).toEqual(new Uint8Array([0, 97, 115, 109, 1, 0, 0, 0]));

  entries.delete("/");
  const fallbackRes = await resolveCachedCoreWasm(fakeCache);
  expect(new Uint8Array(await fallbackRes.arrayBuffer())).toEqual(new Uint8Array([0, 97, 115, 109, 1, 0, 0, 0]));
});

it("encodes session IDs containing special characters in notificationclick navigation URLs", async () => {
  const handlers: Record<string, (e: any) => void> = {};
  const openWindow = vi.fn(async () => undefined);
  const self = {
    addEventListener: (kind: string, fn: (e: any) => void) => { handlers[kind] = fn; },
    clients: { matchAll: async () => [], openWindow },
    registration: { showNotification: vi.fn() },
  };
  new Function("pushContent", "self", "caches", "fetch", rawSource.replace(/^import .*$/m, ""))(
    pushContent, self, {}, vi.fn(),
  );
  const session = "team/a%20?x=1#frag";
  let work!: Promise<void>;
  handlers.notificationclick({
    notification: { close: vi.fn(), data: { session, security: false } },
    waitUntil: (p: Promise<void>) => { work = p; },
  });
  await work;
  expect(openWindow).toHaveBeenCalledWith(`/#/s/${encodeURIComponent(session)}`);
});
