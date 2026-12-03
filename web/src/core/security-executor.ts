import { create, type DescMessage, type MessageInitShape, type MessageShape } from "@bufbuild/protobuf";
import { apiBase, errorMessage } from "../crypto";
import {
  EventSchema as CoreEventSchema,
  type Event as CoreEvent,
  type SecurityEffect,
  type SecurityEvent,
  type TransportEffect,
} from "../gen/remoteagent/core/v1/app_pb";
import {
  RelayRpcResultEventSchema,
  RelayTransportErrorKind,
  type RelayRpcCancelEffect,
  type RelayRpcEffect,
  type RelayRpcResultEvent,
} from "../gen/remoteagent/core/v1/relay_pipe_pb";
import {
  SecurityCryptoBatchDoneEventSchema,
  SecurityCryptoBatchResultSchema,
  SecurityKeyAgreedEventSchema,
  SecurityKeyGeneratedEventSchema,
  SecurityKeyKind,
  SecurityKeyEncapsulatedEventSchema,
  SecurityKeySignedEventSchema,
  SecurityStorageOp,
  SecurityStorageResultEventSchema,
  type SecurityCryptoBatchEffect,
  type SecurityCryptoBatchResult,
  type SecurityKeyAgreeEffect,
  type SecurityKeyDiscardEffect,
  type SecurityKeyEncapsulateEffect,
  type SecurityKeyGenerateEffect,
  type SecurityKeySignEffect,
  type SecurityStorageEffect,
} from "../gen/remoteagent/core/v1/security_pb";
import { relayFetch } from "../transport";
import { loadLoginToken, SecurityStoreV4, securityStoreV4 } from "./security-store-v4";

const RELAY_EPOCH_HEADER = "Remote-Agent-Relay-Epoch";
const HEALTHZ_PATH = "/healthz";
const DEFAULT_RELAY_RPC_TIMEOUT_MS = 45_000;

export interface RelayRpcUnaryParams {
  opId?: bigint;
  path: string;
  server?: string;
  authToken?: string;
  timeoutMs?: number;
  attemptHeader?: string;
  requestBytes?: Uint8Array;
  fetch?: typeof fetch;
  signal?: AbortSignal;
}

/** Executes a single unary relay ConnectRPC/HTTP call and returns raw response/error bytes to Core. */
export async function executeRelayRpcUnary(params: RelayRpcUnaryParams): Promise<RelayRpcResultEvent> {
  const opId = params.opId ?? 0n;
  const path = params.path || "";
  if (!path) {
    return create(RelayRpcResultEventSchema, {
      opId,
      transportErrorKind: RelayTransportErrorKind.INVALID_INPUT,
      diagnosticMessage: "missing relay rpc path",
    });
  }
  const server = params.server || "";
  if (!server) {
    return create(RelayRpcResultEventSchema, {
      opId,
      transportErrorKind: RelayTransportErrorKind.INVALID_INPUT,
      diagnosticMessage: "missing relay server",
    });
  }
  let baseUrl: string;
  try {
    baseUrl = apiBase(server);
  } catch (err) {
    return create(RelayRpcResultEventSchema, {
      opId,
      transportErrorKind: RelayTransportErrorKind.INVALID_INPUT,
      diagnosticMessage: errorMessage(err),
    });
  }
  const ctrl = new AbortController();
  let timedOut = false;
  const onExternalAbort = () => ctrl.abort(params.signal?.reason);
  if (params.signal) {
    if (params.signal.aborted) ctrl.abort(params.signal.reason);
    else params.signal.addEventListener("abort", onExternalAbort, { once: true });
  }
  const effectiveTimeoutMs = params.timeoutMs && params.timeoutMs > 0 ? params.timeoutMs : DEFAULT_RELAY_RPC_TIMEOUT_MS;
  const timer = setTimeout(() => {
    timedOut = true;
    ctrl.abort(new Error("timeout"));
  }, effectiveTimeoutMs);
  try {
    const isHealthz = path === HEALTHZ_PATH;
    const headers: Record<string, string> = isHealthz
      ? {}
      : { "Content-Type": "application/proto", "Connect-Protocol-Version": "1" };
    if (!isHealthz && params.authToken) headers["Authorization"] = `Bearer ${params.authToken}`;
    if (!isHealthz && params.attemptHeader) headers["Remote-Agent-Attempt"] = params.attemptHeader;
    const res = await (params.fetch ?? relayFetch)(baseUrl + path, {
      method: isHealthz ? "GET" : "POST",
      ...(isHealthz ? { cache: "no-store" as const } : { body: new Uint8Array(params.requestBytes ?? new Uint8Array()) }),
      headers,
      signal: ctrl.signal,
    });
    const relayEpoch = res.headers?.get(RELAY_EPOCH_HEADER)?.trim() ?? "";
    const bodyBytes = new Uint8Array(await res.arrayBuffer());
    if (!res.ok) {
      return create(RelayRpcResultEventSchema, {
        opId,
        relayEpoch,
        httpStatus: res.status,
        contentType: res.headers?.get("Content-Type") ?? "",
        rawErrorBody: bodyBytes,
      });
    }
    return create(RelayRpcResultEventSchema, {
      opId,
      responseBytes: bodyBytes,
      relayEpoch,
    });
  } catch (err) {
    const isAbort = ctrl.signal.aborted || (err instanceof Error && err.name === "AbortError");
    return create(RelayRpcResultEventSchema, {
      opId,
      transportErrorKind: timedOut
        ? RelayTransportErrorKind.TIMEOUT
        : isAbort
          ? RelayTransportErrorKind.CANCELED
          : RelayTransportErrorKind.NETWORK,
      diagnosticMessage: timedOut || isAbort ? "" : errorMessage(err),
    });
  } finally {
    if (timer !== undefined) clearTimeout(timer);
    params.signal?.removeEventListener("abort", onExternalAbort);
  }
}

export interface SecurityEffectHandler {
  securityKeyGenerate?(eff: SecurityKeyGenerateEffect): void;
  securityKeySign?(eff: SecurityKeySignEffect): void;
  securityKeyAgree?(eff: SecurityKeyAgreeEffect): void;
  securityKeyEncapsulate?(eff: SecurityKeyEncapsulateEffect): void;
  securityKeyDiscard?(eff: SecurityKeyDiscardEffect): void;
  securityStorage?(eff: SecurityStorageEffect): void;
  securityCryptoBatch?(eff: SecurityCryptoBatchEffect): void;
}

/** Routes Go `security*` effects to a `WebSecurityExecutor` or mock `HostExecutor`. */
export function dispatchSecurityEffect(
  exec: SecurityEffectHandler | WebSecurityExecutor | undefined,
  eff: SecurityEffect["effect"] | TransportEffect["effect"],
): boolean {
  if (!exec) return false;
  if (exec instanceof WebSecurityExecutor) {
    const h: Record<string, ((v: never) => void) | undefined> = {
      securityKeyGenerate: (v) => void exec.keyGenerate(v),
      securityKeySign: (v) => void exec.keySign(v),
      securityKeyAgree: (v) => void exec.keyAgree(v),
      securityKeyEncapsulate: (v) => void exec.keyEncapsulate(v),
      securityKeyDiscard: (v) => void exec.keyDiscard(v),
      securityStorage: (v) => void exec.storage(v),
      securityCryptoBatch: (v) => void exec.cryptoBatch(v),
      relayRpc: (v) => void exec.relayRpc(v),
      relayRpcCancel: (v) => exec.relayRpcCancel(v),
    };
    const fn = eff.case ? h[eff.case] : undefined;
    if (!fn) return false;
    fn(eff.value as never);
    return true;
  }
  switch (eff.case) {
    case "securityKeyGenerate": exec.securityKeyGenerate?.(eff.value); return true;
    case "securityKeySign": exec.securityKeySign?.(eff.value); return true;
    case "securityKeyAgree": exec.securityKeyAgree?.(eff.value); return true;
    case "securityKeyEncapsulate": exec.securityKeyEncapsulate?.(eff.value); return true;
    case "securityKeyDiscard": exec.securityKeyDiscard?.(eff.value); return true;
    case "securityStorage": exec.securityStorage?.(eff.value); return true;
    case "securityCryptoBatch": exec.securityCryptoBatch?.(eff.value); return true;
    default: return false;
  }
}

/**
 * Executes asynchronous non-extractable WebCrypto operations, v4 IndexedDB CAS storage,
 * and universal unary Connect-RPC / HTTP byte-pipe calls requested by clientcore.
 */
export class WebSecurityExecutor {
  private readonly caches = new Map<string, Promise<CryptoKey>>();
  private readonly activeRpcs = new Map<bigint, { ctrl: AbortController; canceled: boolean }>();
  private readonly store: SecurityStoreV4;
  private readonly fetchFn: typeof fetch;
  private readonly defaultServer?: string;
  private readonly defaultDeviceId?: string;
  private closed = false;

  constructor(
    private readonly options: {
      store?: SecurityStoreV4;
      fetch?: typeof fetch;
      defaultServer?: string;
      defaultDeviceId?: string;
      devicePrivate?: () => CryptoKey | undefined;
      xPrivate?: () => CryptoKey | undefined;
      emit: (ev: CoreEvent) => void;
    },
  ) {
    this.store = options.store ?? securityStoreV4;
    this.fetchFn = options.fetch ?? relayFetch;
    this.defaultServer = options.defaultServer;
    this.defaultDeviceId = options.defaultDeviceId;
  }

  close() {
    this.closed = true;
    for (const entry of this.activeRpcs.values()) {
      entry.canceled = true;
      entry.ctrl.abort(new Error("closed"));
    }
    this.activeRpcs.clear();
    this.caches.clear();
  }

  clearKeyCache() {
    this.store.clearMemoryCache();
  }

  private emitSecurity(event: SecurityEvent["event"]) {
    if (!this.closed) {
      this.options.emit(create(CoreEventSchema, { domain: { case: "security", value: { event } } }));
    }
  }

  private async runEvent<K extends NonNullable<SecurityEvent["event"]["case"]>, D extends DescMessage>(
    caseName: K,
    schema: D,
    opId: bigint,
    fn: () => Promise<MessageInitShape<D>>,
    makeValue?: (ok: MessageShape<D>) => unknown,
  ): Promise<void> {
    try {
      const value = makeValue ? makeValue((await fn()) as MessageShape<D>) : create(schema, await fn());
      this.emitSecurity({ case: caseName, value } as SecurityEvent["event"]);
    } catch (err) {
      this.emitSecurity({ case: caseName, value: create(schema, { opId, error: errorMessage(err) } as unknown as MessageInitShape<D>) } as SecurityEvent["event"]);
    }
  }

  private importCached(tag: string, key: Uint8Array, alg: string, usages: KeyUsage[]): Promise<CryptoKey> {
    const id = tag + Array.from(key, (x) => x.toString(16).padStart(2, "0")).join("");
    let p = this.caches.get(id);
    if (!p) {
      if (this.caches.size >= 512) this.caches.clear();
      p = crypto.subtle.importKey("raw", new Uint8Array(key), alg, false, usages);
      p.catch(() => {
        if (this.caches.get(id) === p) this.caches.delete(id);
      });
      this.caches.set(id, p);
    }
    return p;
  }

  keyGenerate(eff: SecurityKeyGenerateEffect): Promise<void> {
    return this.runEvent("securityKeyGenerated", SecurityKeyGeneratedEventSchema, eff.opId, async () => ({
      opId: eff.opId,
      publicKey: await this.store.generateKey(eff.keyKind, eff.slot, eff.persist),
    }));
  }

  keySign(eff: SecurityKeySignEffect): Promise<void> {
    return this.runEvent("securityKeySigned", SecurityKeySignedEventSchema, eff.opId, async () => {
      const override = !eff.slot && eff.keyKind === SecurityKeyKind.DEVICE_ED ? this.options.devicePrivate?.() : undefined;
      const signature = override
        ? new Uint8Array(await crypto.subtle.sign("Ed25519", override, new Uint8Array(eff.message)))
        : await this.store.signKey(eff.keyKind || SecurityKeyKind.DEVICE_ED, eff.slot, eff.message);
      return { opId: eff.opId, signature };
    });
  }

  keyAgree(eff: SecurityKeyAgreeEffect): Promise<void> {
    return this.runEvent("securityKeyAgreed", SecurityKeyAgreedEventSchema, eff.opId, async () => {
      const override = !eff.slot && (!eff.keyKind || eff.keyKind === SecurityKeyKind.DEVICE_X) ? this.options.xPrivate?.() : undefined;
      if (override) {
        if (eff.peerPublic.byteLength !== 32) throw new Error("invalid peer public");
        const pub = await this.importCached("x:", eff.peerPublic, "X25519", []);
        return { opId: eff.opId, shared: new Uint8Array(await crypto.subtle.deriveBits({ name: "X25519", public: pub }, override, 256)) };
      }
      return { opId: eff.opId, shared: await this.store.agreeKey(eff.keyKind || SecurityKeyKind.DEVICE_X, eff.slot, eff.peerPublic) };
    });
  }

  keyEncapsulate(eff: SecurityKeyEncapsulateEffect): Promise<void> {
    return this.runEvent("securityKeyEncapsulated", SecurityKeyEncapsulatedEventSchema, eff.opId, async () => ({
      opId: eff.opId,
      pairs: await this.store.encapsulate(eff.recipients),
    }));
  }

  async keyDiscard(eff: SecurityKeyDiscardEffect): Promise<void> {
    await this.store.discardKey(eff).catch(() => undefined);
  }

  storage(eff: SecurityStorageEffect): Promise<void> {
    return this.runEvent(
      "securityStorageResult",
      SecurityStorageResultEventSchema,
      eff.opId,
      async () => {
        const res = await this.store.executeStorage(eff);
        if (eff.op === SecurityStorageOp.READ_BOOTSTRAP && this.defaultServer && this.defaultDeviceId && !res.loginToken) {
          try {
            const saved = await loadLoginToken(this.defaultServer, this.defaultDeviceId, 0);
            if (saved && saved.token) {
              res.loginToken = saved.token;
              res.loginTokenExpiresMs = BigInt(Math.trunc(saved.expiresMs));
            }
          } catch {
            /* Ignore unreadable login token; Core will run login challenge. */
          }
        }
        return res;
      },
      (v) => v,
    );
  }

  relayRpcCancel(eff: RelayRpcCancelEffect): void {
    const entry = this.activeRpcs.get(eff.opId);
    if (entry) {
      entry.canceled = true;
      this.activeRpcs.delete(eff.opId);
      entry.ctrl.abort(new DOMException("canceled", "AbortError"));
    }
  }

  async executeUnary(params: {
    opId: bigint;
    path: string;
    server: string;
    authToken?: string;
    timeoutMs?: number;
    attemptHeader?: string;
    requestBytes?: Uint8Array;
    trackCancel?: boolean;
  }): Promise<RelayRpcResultEvent> {
    const entry = params.trackCancel ? { ctrl: new AbortController(), canceled: false } : undefined;
    if (entry) this.activeRpcs.set(params.opId, entry);
    try {
      return await executeRelayRpcUnary({
        opId: params.opId,
        path: params.path,
        server: params.server || this.defaultServer || "",
        authToken: params.authToken,
        timeoutMs: params.timeoutMs,
        attemptHeader: params.attemptHeader,
        requestBytes: params.requestBytes,
        fetch: this.fetchFn,
        signal: entry?.ctrl.signal,
      });
    } finally {
      if (entry && this.activeRpcs.get(params.opId) === entry) {
        this.activeRpcs.delete(params.opId);
      }
    }
  }

  async relayRpc(eff: RelayRpcEffect): Promise<void> {
    const entry = { ctrl: new AbortController(), canceled: false };
    this.activeRpcs.set(eff.opId, entry);
    let res: RelayRpcResultEvent;
    try {
      res = await executeRelayRpcUnary({
        opId: eff.opId,
        path: eff.path,
        server: eff.server || this.defaultServer || "",
        authToken: eff.authToken,
        timeoutMs: Number(eff.timeoutMs),
        attemptHeader: eff.attemptHeader,
        requestBytes: eff.requestBytes,
        fetch: this.fetchFn,
        signal: entry.ctrl.signal,
      });
    } finally {
      if (this.activeRpcs.get(eff.opId) === entry) {
        this.activeRpcs.delete(eff.opId);
      }
    }
    if (!this.closed && !entry.canceled) {
      this.options.emit(
        create(CoreEventSchema, {
          domain: { case: "transport", value: { event: { case: "relayRpcResult", value: res } } },
        }),
      );
    }
  }

  cryptoBatch(eff: SecurityCryptoBatchEffect): Promise<void> {
    return this.runEvent("securityCryptoBatchDone", SecurityCryptoBatchDoneEventSchema, eff.opId, async () => ({
      opId: eff.opId,
      results: await Promise.all(eff.items.map((item): Promise<SecurityCryptoBatchResult> => this.runBatchItem(item))),
    }));
  }

  private async runBatchItem(item: SecurityCryptoBatchEffect["items"][number]): Promise<SecurityCryptoBatchResult> {
    try {
      switch (item.kind.case) {
        case "verify": {
          const v = item.kind.value;
          if (v.publicKey.byteLength !== 32 || v.signature.byteLength !== 64) return create(SecurityCryptoBatchResultSchema, { ok: false });
          const pub = await this.importCached("ed:", v.publicKey, "Ed25519", ["verify"]);
          return create(SecurityCryptoBatchResultSchema, {
            ok: await crypto.subtle.verify("Ed25519", pub, new Uint8Array(v.signature), new Uint8Array(v.message)),
          });
        }
        case "aeadOpen":
        case "aeadSeal": {
          const a = item.kind.value;
          const decrypt = item.kind.case === "aeadOpen";
          const key = await this.importCached(decrypt ? "ao:" : "as:", a.key, "AES-GCM", [decrypt ? "decrypt" : "encrypt"]);
          const params = { name: "AES-GCM", iv: new Uint8Array(a.nonce), additionalData: new Uint8Array(a.aad) };
          const raw = item.kind.case === "aeadOpen" ? item.kind.value.ciphertext : item.kind.value.plaintext;
          const out = new Uint8Array(await (decrypt ? crypto.subtle.decrypt(params, key, new Uint8Array(raw)) : crypto.subtle.encrypt(params, key, new Uint8Array(raw))));
          return create(SecurityCryptoBatchResultSchema, { ok: true, data: out });
        }
        case "sha256":
          return create(SecurityCryptoBatchResultSchema, {
            ok: true,
            data: new Uint8Array(await crypto.subtle.digest("SHA-256", new Uint8Array(item.kind.value.data))),
          });
        default:
          return create(SecurityCryptoBatchResultSchema, { ok: false, error: "unsupported batch op" });
      }
    } catch (err) {
      return create(SecurityCryptoBatchResultSchema, { ok: false, error: errorMessage(err) });
    }
  }
}
