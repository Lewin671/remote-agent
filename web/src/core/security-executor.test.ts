// @vitest-environment happy-dom

import { create } from "@bufbuild/protobuf";
import { IDBFactory } from "fake-indexeddb";
import { afterEach, describe, expect, it, vi } from "vitest";
import { CoreHost, type CoreExecutor } from "./host";
import { WebSecurityExecutor, executeRelayRpcUnary } from "./security-executor";
import {
  CacheBootstrapLoadedEventSchema,
  CacheEventsLoadedEventSchema,
  CommandOutcomeEventSchema,
  EventSchema as CoreEventSchema,
  type Event as CoreEvent,
  OutcomeSource,
  type SecurityEvent,
  type TransportEvent,
} from "../gen/remoteagent/core/v1/app_pb";
import {
  RelayRpcCancelEffectSchema,
  RelayRpcEffectSchema,
  RelayRpcMethod,
  RelayTransportErrorKind,
} from "../gen/remoteagent/core/v1/relay_pipe_pb";
import { Remote } from "../remote";
import { saveLoginToken, SecurityStoreV4 } from "./security-store-v4";
import {
  CryptoBatchAeadOpenItemSchema,
  CryptoBatchAeadSealItemSchema,
  CryptoBatchVerifyItemSchema,
  SecurityCryptoBatchEffectSchema,
  SecurityCryptoBatchItemSchema,
  SecurityKeyAgreeEffectSchema,
  SecurityKeyKind,
  SecurityKeySignEffectSchema,
  SecurityStorageEffectSchema,
  SecurityStorageOp,
  SecurityStorageResultEventSchema,
  SecurityStoreBucket,
} from "../gen/remoteagent/core/v1/security_pb";
import { RelayErrorDetailSchema, RelayErrorReason } from "../gen/remoteagent/v1/relay_pb";
import { toBinary } from "@bufbuild/protobuf";
import vectors from "../../../internal/deviceauth/testdata/domain-v3.json";
import { fromHex } from "../crypto";
import { concat, utf8 } from "../test/bytes";

const fromB64Url = (s: string): Uint8Array<ArrayBuffer> =>
  Uint8Array.from(atob(s.replace(/-/g, "+").replace(/_/g, "/") + "===".slice((s.length + 3) % 4)), (c) => c.charCodeAt(0));

type EmittedInner = SecurityEvent["event"] | TransportEvent["event"];

function unwrapInner(ev: CoreEvent): EmittedInner {
  if (ev.domain.case === "security" || ev.domain.case === "transport") return ev.domain.value.event;
  throw new Error("unexpected event domain: " + ev.domain.case);
}

function createEventLog() {
  const events: EmittedInner[] = [];
  const waiters: Array<{ predicate: (ev: EmittedInner) => boolean; resolve: (ev: EmittedInner) => void }> = [];
  return {
    emit(ev: CoreEvent) {
      const inner = unwrapInner(ev);
      events.push(inner);
      for (let i = waiters.length - 1; i >= 0; i--) {
        if (waiters[i]!.predicate(inner)) {
          waiters.splice(i, 1)[0]!.resolve(inner);
        }
      }
    },
    waitFor(predicate: (ev: EmittedInner) => boolean): Promise<EmittedInner> {
      const found = events.find(predicate);
      if (found) return Promise.resolve(found);
      return new Promise<EmittedInner>((resolve) => {
        waiters.push({ predicate, resolve });
      });
    },
  };
}

describe("WebSecurityExecutor", () => {
  const executors: WebSecurityExecutor[] = [];
  const track = (exec: WebSecurityExecutor) => {
    executors.push(exec);
    return exec;
  };
  afterEach(() => {
    while (executors.length) executors.pop()!.close();
  });

  it("signs payloads with devicePrivate and reports missing signing key", async () => {
    const seed = fromHex(vectors.phone_seed);
    const pkcs8Signer = await crypto.subtle.importKey(
      "pkcs8",
      concat(fromHex("302e020100300506032b657004220420"), seed),
      "Ed25519",
      true,
      ["sign"],
    );
    const jwk = await crypto.subtle.exportKey("jwk", pkcs8Signer);
    const rawPub = fromB64Url(jwk.x!);

    const log = createEventLog();
    let currentKey: CryptoKey | undefined = pkcs8Signer;
    const exec = track(new WebSecurityExecutor({
      devicePrivate: () => currentKey,
      xPrivate: () => undefined,
      emit: log.emit,
    }));

    const msg = utf8("test-sign-payload");
    await exec.keySign(create(SecurityKeySignEffectSchema, {
      opId: 1n,
      keyKind: SecurityKeyKind.DEVICE_ED,
      message: msg,
    }));
    const okEv = await log.waitFor((e) => e.case === "securityKeySigned" && e.value.opId === 1n);
    if (okEv.case !== "securityKeySigned") throw new Error("unexpected event");
    expect(okEv.value.error).toBe("");
    const verifyKey = await crypto.subtle.importKey("raw", rawPub, "Ed25519", false, ["verify"]);
    const valid = await crypto.subtle.verify(
      "Ed25519",
      verifyKey,
      new Uint8Array(okEv.value.signature),
      msg,
    );
    expect(valid).toBe(true);

    currentKey = undefined;
    await exec.keySign(create(SecurityKeySignEffectSchema, {
      opId: 2n,
      keyKind: SecurityKeyKind.DEVICE_ED,
      message: msg,
    }));
    const errEv = await log.waitFor((e) => e.case === "securityKeySigned" && e.value.opId === 2n);
    if (errEv.case !== "securityKeySigned") throw new Error("unexpected event");
    expect(errEv.value.error).toBeTruthy();
  });

  it("derives X25519 shared secret and handles missing private key or invalid peer key", async () => {
    const alice = await crypto.subtle.generateKey("X25519", false, ["deriveBits"]) as CryptoKeyPair;
    const bob = await crypto.subtle.generateKey("X25519", false, ["deriveBits"]) as CryptoKeyPair;
    const bobPub = new Uint8Array(await crypto.subtle.exportKey("raw", bob.publicKey));
    const alicePub = new Uint8Array(await crypto.subtle.exportKey("raw", alice.publicKey));
    const expected = new Uint8Array(await crypto.subtle.deriveBits({ name: "X25519", public: alice.publicKey }, bob.privateKey, 256));
    void alicePub;

    const log = createEventLog();
    let currentX: CryptoKey | undefined = alice.privateKey;
    const exec = track(new WebSecurityExecutor({
      devicePrivate: () => undefined,
      xPrivate: () => currentX,
      emit: log.emit,
    }));

    await exec.keyAgree(create(SecurityKeyAgreeEffectSchema, {
      opId: 10n,
      keyKind: SecurityKeyKind.DEVICE_X,
      peerPublic: bobPub,
    }));
    const okEv = await log.waitFor((e) => e.case === "securityKeyAgreed" && e.value.opId === 10n);
    if (okEv.case !== "securityKeyAgreed") throw new Error("unexpected event");
    expect(okEv.value.error).toBe("");
    expect(new Uint8Array(okEv.value.shared)).toEqual(expected);

    await exec.keyAgree(create(SecurityKeyAgreeEffectSchema, {
      opId: 11n,
      keyKind: SecurityKeyKind.DEVICE_X,
      peerPublic: new Uint8Array(16),
    }));
    const badPeer = await log.waitFor((e) => e.case === "securityKeyAgreed" && e.value.opId === 11n);
    if (badPeer.case !== "securityKeyAgreed") throw new Error("unexpected event");
    expect(badPeer.value.error).toBeTruthy();

    currentX = undefined;
    await exec.keyAgree(create(SecurityKeyAgreeEffectSchema, {
      opId: 12n,
      keyKind: SecurityKeyKind.DEVICE_X,
      peerPublic: bobPub,
    }));
    const noKey = await log.waitFor((e) => e.case === "securityKeyAgreed" && e.value.opId === 12n);
    if (noKey.case !== "securityKeyAgreed") throw new Error("unexpected event");
    expect(noKey.value.error).toBeTruthy();
  });

  it("executes mixed verify, aeadSeal, and aeadOpen items in cryptoBatch", async () => {
    const keyPair = await crypto.subtle.generateKey("Ed25519", false, ["sign", "verify"]) as CryptoKeyPair;
    const rawPub = new Uint8Array(await crypto.subtle.exportKey("raw", keyPair.publicKey));
    const msg = utf8("batch-verify-msg");
    const sig = new Uint8Array(await crypto.subtle.sign("Ed25519", keyPair.privateKey, msg));
    const badSig = sig.slice();
    badSig[0] ^= 1;

    const aesKey = crypto.getRandomValues(new Uint8Array(32));
    const nonce = crypto.getRandomValues(new Uint8Array(12));
    const aad = utf8("batch-aad");
    const plain = utf8("batch-secret-payload");

    const log = createEventLog();
    const exec = track(new WebSecurityExecutor({
      devicePrivate: () => undefined,
      xPrivate: () => undefined,
      emit: log.emit,
    }));

    await exec.cryptoBatch(create(SecurityCryptoBatchEffectSchema, {
      opId: 20n,
      items: [
        create(SecurityCryptoBatchItemSchema, {
          kind: { case: "aeadSeal", value: create(CryptoBatchAeadSealItemSchema, { key: aesKey, nonce, aad, plaintext: plain }) },
        }),
        create(SecurityCryptoBatchItemSchema, {
          kind: { case: "verify", value: create(CryptoBatchVerifyItemSchema, { publicKey: rawPub, message: msg, signature: sig }) },
        }),
        create(SecurityCryptoBatchItemSchema, {
          kind: { case: "verify", value: create(CryptoBatchVerifyItemSchema, { publicKey: rawPub, message: msg, signature: badSig }) },
        }),
      ],
    }));

    const batch1 = await log.waitFor((e) => e.case === "securityCryptoBatchDone" && e.value.opId === 20n);
    if (batch1.case !== "securityCryptoBatchDone") throw new Error("unexpected event");
    expect(batch1.value.error).toBe("");
    const r1 = batch1.value.results;
    expect(r1).toHaveLength(3);
    expect(r1[0].ok).toBe(true);
    expect(r1[1].ok).toBe(true);
    expect(r1[2].ok).toBe(false);

    const ct = new Uint8Array(r1[0].data);
    await exec.cryptoBatch(create(SecurityCryptoBatchEffectSchema, {
      opId: 21n,
      items: [
        create(SecurityCryptoBatchItemSchema, {
          kind: { case: "aeadOpen", value: create(CryptoBatchAeadOpenItemSchema, { key: aesKey, nonce, aad, ciphertext: ct }) },
        }),
        create(SecurityCryptoBatchItemSchema, {
          kind: { case: "aeadOpen", value: create(CryptoBatchAeadOpenItemSchema, { key: aesKey, nonce, aad: utf8("wrong-aad"), ciphertext: ct }) },
        }),
      ],
    }));

    const batch2 = await log.waitFor((e) => e.case === "securityCryptoBatchDone" && e.value.opId === 21n);
    if (batch2.case !== "securityCryptoBatchDone") throw new Error("unexpected event");
    expect(batch2.value.results[0].ok).toBe(true);
    expect(new Uint8Array(batch2.value.results[0].data)).toEqual(plain);
    expect(batch2.value.results[1].ok).toBe(false);
  });

  it("forwards raw HTTP error status, content-type, and error body in relayRpcResult", async () => {
    const detailBytes = toBinary(
      RelayErrorDetailSchema,
      create(RelayErrorDetailSchema, { reason: RelayErrorReason.PROTOCOL_MISMATCH, serverRelayVersion: 17 }),
    );
    let bin = "";
    for (const b of detailBytes) bin += String.fromCharCode(b);
    const unpadded = btoa(bin).replace(/=+$/, "");
    const rawBody = JSON.stringify({
      code: "failed_precondition",
      message: "relay protocol mismatch",
      details: [
        { type: "remoteagent.v1.RelayErrorDetail", value: unpadded },
        { type: "ignored.bad", value: "!!!" },
      ],
    });

    const log = createEventLog();
    const exec = track(new WebSecurityExecutor({
      devicePrivate: () => undefined,
      xPrivate: () => undefined,
      emit: log.emit,
      fetch: async () =>
        new Response(rawBody, {
          status: 412,
          headers: { "Content-Type": "application/json", "Remote-Agent-Relay-Epoch": "ep-1" },
        }),
    }));

    await exec.relayRpc(
      create(RelayRpcEffectSchema, {
        opId: 99n,
        method: RelayRpcMethod.LOGIN,
        path: "/remoteagent.v1.AuthService/Login",
        server: "https://example.com",
      }),
    );

    const resEv = await log.waitFor((e) => e.case === "relayRpcResult" && e.value.opId === 99n);
    if (resEv.case !== "relayRpcResult") throw new Error("unexpected event");
    expect(resEv.value.httpStatus).toBe(412);
    expect(resEv.value.contentType).toBe("application/json");
    expect(resEv.value.relayEpoch).toBe("ep-1");
    expect(new TextDecoder().decode(resEv.value.rawErrorBody)).toBe(rawBody);
  });

  it("reports structured transportErrorKind instead of hardcoded connectCode", async () => {
    const missingServer = await executeRelayRpcUnary({
      opId: 101n,
      path: "/healthz",
      server: "",
    });
    expect(missingServer.transportErrorKind).toBe(RelayTransportErrorKind.INVALID_INPUT);

    const netErr = await executeRelayRpcUnary({
      opId: 102n,
      path: "/healthz",
      server: "https://example.com",
      timeoutMs: 5000,
      fetch: async () => {
        throw new TypeError("Failed to fetch");
      },
    });
    expect(netErr.transportErrorKind).toBe(RelayTransportErrorKind.NETWORK);
    expect(netErr.diagnosticMessage).toContain("Failed to fetch");

    const ctrl = new AbortController();
    ctrl.abort(new DOMException("canceled", "AbortError"));
    const canceled = await executeRelayRpcUnary({
      opId: 103n,
      path: "/healthz",
      server: "https://example.com",
      signal: ctrl.signal,
      fetch: async (_url, init) => {
        if (init?.signal?.aborted) throw new DOMException("aborted", "AbortError");
        return new Response();
      },
    });
    expect(canceled.transportErrorKind).toBe(RelayTransportErrorKind.CANCELED);

    vi.useFakeTimers();
    try {
      const pending = executeRelayRpcUnary({
        opId: 104n,
        path: "/healthz",
        server: "https://example.com",
        timeoutMs: 250,
        fetch: (_url, init) =>
          new Promise<Response>((_resolve, reject) => {
            init?.signal?.addEventListener("abort", () => reject(new DOMException("aborted", "AbortError")), { once: true });
          }),
      });
      await vi.advanceTimersByTimeAsync(250);
      const timedOut = await pending;
      expect(timedOut.transportErrorKind).toBe(RelayTransportErrorKind.TIMEOUT);
    } finally {
      vi.useRealTimers();
    }
  });

  it("classifies invalid server URL as INVALID_INPUT, enforces default timeout when timeoutMs<=0, and suppresses result on relayRpcCancel (F11)", async () => {
    // 1) Invalid / insecure server URL -> INVALID_INPUT (not NETWORK).
    for (const badServer of ["http://relay.example", "ftp://relay.example", "not a url"]) {
      const bad = await executeRelayRpcUnary({
        opId: 201n,
        path: "/healthz",
        server: badServer,
        timeoutMs: 5000,
      });
      expect(bad.transportErrorKind).toBe(RelayTransportErrorKind.INVALID_INPUT);
    }

    // 2) timeoutMs <= 0 still enforces the default whole-call timeout (45s), never unbounded.
    vi.useFakeTimers();
    try {
      const pending = executeRelayRpcUnary({
        opId: 202n,
        path: "/healthz",
        server: "https://example.com",
        timeoutMs: 0,
        fetch: (_url, init) =>
          new Promise<Response>((_resolve, reject) => {
            init?.signal?.addEventListener("abort", () => reject(new DOMException("aborted", "AbortError")), { once: true });
          }),
      });
      await vi.advanceTimersByTimeAsync(45_000);
      const res = await pending;
      expect(res.transportErrorKind).toBe(RelayTransportErrorKind.TIMEOUT);
    } finally {
      vi.useRealTimers();
    }

    // 3) relayRpcCancel aborts the in-flight request without emitting a redundant RelayRpcResultEvent.
    const emitted: CoreEvent[] = [];
    let aborted = false;
    const exec = track(new WebSecurityExecutor({
      emit: (ev) => emitted.push(ev),
      fetch: (_url, init) =>
        new Promise<Response>((_resolve, reject) => {
          init?.signal?.addEventListener("abort", () => {
            aborted = true;
            reject(new DOMException("aborted", "AbortError"));
          }, { once: true });
        }),
    }));
    const p = exec.relayRpc(
      create(RelayRpcEffectSchema, {
        opId: 203n,
        method: RelayRpcMethod.HEALTHZ,
        path: "/healthz",
        server: "https://example.com",
        timeoutMs: 5000n,
      }),
    );
    exec.relayRpcCancel({ opId: 203n } as never);
    await p;
    expect(aborted).toBe(true);
    expect(emitted).toHaveLength(0);
  });
});

describe("CoreHost cold-boot security ordering", () => {
  const hosts: CoreHost[] = [];
  afterEach(() => {
    vi.restoreAllMocks();
    while (hosts.length) hosts.pop()!.dispose();
  });

  it("dispatches securityConfig -> security bootstrap before cacheBootstrapLoaded during warmLocalCache", async () => {
    const dispatched: Array<string | undefined> = [];
    const origDispatch = (CoreHost.prototype as unknown as { dispatch(ev: CoreEvent, cb?: () => void): void }).dispatch;
    vi.spyOn(CoreHost.prototype as unknown as { dispatch(ev: CoreEvent, cb?: () => void): void }, "dispatch").mockImplementation(function (
      this: CoreHost,
      ev: CoreEvent,
      cb?: () => void,
    ) {
      dispatched.push(ev.domain.value?.event.case);
      return origDispatch.call(this, ev, cb);
    });

    let host!: CoreHost;
    const exec: CoreExecutor = {
      openStreamLeg() {},
      closeStreamLeg() {},
      securityConfig() {
        return { account: vectors.account, deviceId: "dev-client" };
      },
      securityEffect(eff) {
        if (eff.case === "securityStorage") {
          host.dispatch(
            create(CoreEventSchema, {
              domain: { case: "security", value: { event: {
                case: "securityStorageResult",
                value: create(SecurityStorageResultEventSchema, { opId: eff.value.opId }),
              } } },
            }),
          );
        }
      },
      async readBootstrapCache(opId) {
        return create(CacheBootstrapLoadedEventSchema, {
          opId,
          homeScopeToken: "all",
          scopeHmacKey: new Uint8Array(32).fill(5),
        });
      },
      async readEventsCache(opId, sessionId) {
        return create(CacheEventsLoadedEventSchema, { opId, sessionId });
      },
      async writeCache() {},
      async deleteCache() {},
      async executeCommandAttempt(eff) {
        return create(CommandOutcomeEventSchema, { requestId: eff.requestId, attemptId: eff.attemptId, source: OutcomeSource.DAEMON });
      },
    };

    host = new CoreHost(undefined, { executor: exec });
    hosts.push(host);
    await host.warmLocalCache("/");

    const cfgIdx = dispatched.indexOf("securityConfig");
    const actIdx = dispatched.indexOf("securityAction");
    const bootIdx = dispatched.indexOf("cacheBootstrapLoaded");
    expect(cfgIdx).toBeGreaterThanOrEqual(0);
    expect(actIdx).toBeGreaterThan(cfgIdx);
    expect(bootIdx).toBeGreaterThan(actIdx);
  });

  it("unifies WebSecurityExecutor on HostStorageBridge so pre-attach relayRpc cancels after attachRemote and READ_BOOTSTRAP loads login token in one tx", async () => {
    const idb = new IDBFactory();
    const store = new SecurityStoreV4(() => idb);
    let aborted = false;
    let seenUrl = "";
    const fetchFn: typeof fetch = (input, init) => {
      seenUrl = String(input);
      return new Promise<Response>((_resolve, reject) => {
        init?.signal?.addEventListener("abort", () => {
          aborted = true;
          reject(new DOMException("aborted", "AbortError"));
        }, { once: true });
      });
    };

    const host = new CoreHost(undefined, { securityStore: store, securityFetch: fetchFn });
    hosts.push(host);
    const transport = (host as unknown as {
      transport: { handleEffect(eff: unknown): boolean };
    }).transport;

    // 1) Start relayRpc BEFORE attachRemote -> tracked on HostStorageBridge's single secExec.
    transport.handleEffect({
      effect: {
        case: "relayRpc",
        value: create(RelayRpcEffectSchema, {
          opId: 777n,
          method: RelayRpcMethod.HEALTHZ,
          path: "/healthz",
          server: "https://pre.example.com",
          timeoutMs: 5000n,
        }),
      },
    });
    await Promise.resolve();
    expect(seenUrl).toBe("https://pre.example.com/healthz");

    // 2) Attach a Remote -> updates account defaults on the SAME secExec; relayRpcCancel must abort opId=777n!
    class PlainRemote extends Remote {
      constructor() { super({ server: "https://acct.example.com", deviceId: "dev-unified" }); }
      override securityConfig() { return undefined; }
    }
    const remote = new PlainRemote();
    host.attachRemote(remote);
    transport.handleEffect({
      effect: {
        case: "relayRpcCancel",
        value: create(RelayRpcCancelEffectSchema, { opId: 777n }),
      },
    });
    expect(aborted).toBe(true);

    // 3) Single-tx READ_BOOTSTRAP loads saved login token directly without calling loadLoginToken() again.
    await store.executeStorage(
      create(SecurityStorageEffectSchema, {
        opId: 1n,
        op: SecurityStorageOp.WRITE_CAS,
        bucket: SecurityStoreBucket.RECORD,
        key: "record",
        nextRevision: "rev-1",
        createOnly: true,
        data: new Uint8Array([1, 2, 3]),
      }),
    );
    await saveLoginToken("https://acct.example.com", "dev-unified", { token: "single-tx-tok", expiresMs: 9_999_999_999 }, idb);
    const bootRes = await store.executeStorage(
      create(SecurityStorageEffectSchema, { opId: 2n, op: SecurityStorageOp.READ_BOOTSTRAP }),
      { defaultServer: "https://acct.example.com", defaultDeviceId: "dev-unified" },
    );
    expect(bootRes.loginToken).toBe("single-tx-tok");
    expect(bootRes.loginTokenExpiresMs).toBe(9_999_999_999n);

    // Mismatched account binding must not load the token.
    const otherRes = await store.executeStorage(
      create(SecurityStorageEffectSchema, { opId: 3n, op: SecurityStorageOp.READ_BOOTSTRAP }),
      { defaultServer: "https://other.example.com", defaultDeviceId: "dev-other" },
    );
    expect(otherRes.loginToken).toBe("");
  });

  it("evicts cached CryptoKeys on clearKeyCache and clearAccountDefaults", async () => {
    const log = createEventLog();
    const idb = new IDBFactory();
    const exec = new WebSecurityExecutor({ store: new SecurityStoreV4(() => idb), emit: (ev) => log.emit(ev) });
    const key = new Uint8Array(32).fill(0x42);
    const nonce = new Uint8Array(12).fill(0x11);
    const aad = utf8("aad");
    const pt = utf8("secret");
    const importSpy = vi.spyOn(crypto.subtle, "importKey");

    const sealOnce = async (opId: bigint) => {
      await exec.cryptoBatch(
        create(SecurityCryptoBatchEffectSchema, {
          opId,
          items: [
            create(SecurityCryptoBatchItemSchema, {
              kind: {
                case: "aeadSeal",
                value: create(CryptoBatchAeadSealItemSchema, { key, nonce, aad, plaintext: pt }),
              },
            }),
          ],
        }),
      );
    };

    try {
      await sealOnce(1n);
      expect(importSpy).toHaveBeenCalledTimes(1);
      await sealOnce(2n);
      expect(importSpy).toHaveBeenCalledTimes(1); // cache hit

      exec.clearKeyCache();
      await sealOnce(3n);
      expect(importSpy).toHaveBeenCalledTimes(2); // evicted by clearKeyCache

      exec.clearAccountDefaults();
      await sealOnce(4n);
      expect(importSpy).toHaveBeenCalledTimes(3); // evicted by clearAccountDefaults
    } finally {
      exec.close();
      importSpy.mockRestore();
    }
  });
});
