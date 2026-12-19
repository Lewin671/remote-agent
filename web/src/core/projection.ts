// Minimal loader and wrapper for the Go WASM core (built by scripts/core/build.sh web).

export interface WireTextArg {
  readonly name: string;
  readonly str?: string;
  readonly int?: number;
  readonly float?: number;
  readonly text?: WireText;
  readonly timestamp?: { readonly unixMs: number; readonly style: number };
}

export interface WireText {
  readonly key?: string;
  readonly literal?: string;
  readonly separatorKey?: string;
  readonly separatorLiteral?: string;
  readonly join?: readonly WireText[];
  readonly args?: readonly WireTextArg[];
  readonly timestamp?: { readonly unixMs: number; readonly style: number };
}

export interface WireNotifyDisplay {
  readonly valid: boolean;
  readonly kind: number;
  readonly machineId: string;
  readonly tag: string;
  readonly title?: WireText;
  readonly body?: WireText;
  readonly fullGenericBody?: WireText;
}

export type NotifyStepResult =
  | { readonly error: string }
  | { readonly step: "none" }
  | {
      readonly step: "agree";
      readonly opId: number;
      readonly peerPublic: Uint8Array;
      readonly mlkemKeyKind?: number;
      readonly info?: Uint8Array;
      readonly exportLabel?: Uint8Array;
    }
  | { readonly step: "opened"; readonly error: string; readonly verifyRecordUnchanged: boolean; readonly display?: WireNotifyDisplay };

export type NotifyStepSuccess = Extract<NotifyStepResult, { readonly step: string }>;

export interface CoreWasmApi {
  readonly new: () => number;
  dispatch(handle: number, eventBytes?: Uint8Array): CoreWasmResult;
  view(handle: number, screenBytes?: Uint8Array): CoreWasmResult;
  close(handle: number): void;
  openNotifyStart(
    handle: number,
    nowMs: number,
    recordBlob: Uint8Array,
    rawEnvelope: Uint8Array,
    expectedKind: number,
    sessionId: string,
    machineId: string,
    tag: string,
    eventKey: string,
    fallbackBody: string,
  ): NotifyStepResult;
  openNotifyKeyAgreed(
    handle: number,
    nowMs: number,
    opId: number,
    shared: Uint8Array | undefined,
    errMsg: string,
  ): NotifyStepResult;
  parseMarkdown(md: string): CoreWasmResult;
  sniffImageFormat(header?: Uint8Array): number;
  imagePlanMaxSteps(totalLen: number): number;
  newImagePlan(mode: number, expectedFormat: number, totalLen: number): number;
  imagePlanStep(handle: number, offset: number, buf?: Uint8Array): CoreWasmResult;
  imagePlanFree(handle: number): void;
  mlkem768PublicKey(seed: Uint8Array): CoreWasmResult;
  mldsa65PublicKey(seed: Uint8Array): CoreWasmResult;
  mldsa65Sign(seed: Uint8Array, message: Uint8Array, context: string): CoreWasmResult;
  hpkeHybridPublicKey(mlkemPub: Uint8Array, xPub: Uint8Array): CoreWasmResult;
  hpkeHybridExportSeal(mlkemOrHybridPub: Uint8Array, xPub: Uint8Array, info: Uint8Array, exportLabel: Uint8Array): CoreWasmResult;
  hpkeHybridExportOpenWithDH(
    mlkemSeed: Uint8Array,
    xPublic: Uint8Array,
    expectedPeerX: Uint8Array,
    precomputedDH: Uint8Array,
    enc: Uint8Array,
    info: Uint8Array,
    exportLabel: Uint8Array,
  ): CoreWasmResult;
}

type CoreWasmResult = { data: Uint8Array } | { error: string };

interface GoRuntime {
  importObject: WebAssembly.Imports;
  run(instance: WebAssembly.Instance): Promise<void>;
}

declare global {
  interface Window {
    Go?: new () => GoRuntime;
  }
  // Provided by wasm_exec.js in both browser and worker/node contexts.
  // eslint-disable-next-line no-var
  var Go: (new () => GoRuntime) | undefined;
  // eslint-disable-next-line no-var
  var __remoteAgentCore: CoreWasmApi | undefined;
  // eslint-disable-next-line no-var
  var __remoteAgentCoreReady: ((api: CoreWasmApi) => void) | undefined;
}

function unwrap(res: CoreWasmResult): Uint8Array {
  if ("error" in res) {
    throw new Error(res.error);
  }
  return res.data;
}

export class WasmAppCore {
  private readonly api: CoreWasmApi;
  private readonly handle: number;
  private closed = false;

  constructor(api: CoreWasmApi) {
    this.api = api;
    this.handle = api.new();
  }

  dispatch(eventBytes?: Uint8Array): Uint8Array {
    this.assertAlive();
    return unwrap(this.api.dispatch(this.handle, eventBytes));
  }

  view(screenBytes?: Uint8Array): Uint8Array {
    this.assertAlive();
    return unwrap(this.api.view(this.handle, screenBytes));
  }

  openNotifyStart(
    nowMs: number,
    recordBlob: Uint8Array,
    rawEnvelope: Uint8Array,
    expectedKind: number,
    sessionId: string,
    machineId: string,
    tag: string,
    eventKey: string,
    fallbackBody: string,
  ): NotifyStepSuccess {
    this.assertAlive();
    const res = this.api.openNotifyStart(
      this.handle,
      nowMs,
      recordBlob,
      rawEnvelope,
      expectedKind,
      sessionId,
      machineId,
      tag,
      eventKey,
      fallbackBody,
    );
    if ("error" in res && !("step" in res)) throw new Error(res.error);
    return res as NotifyStepSuccess;
  }

  openNotifyKeyAgreed(
    nowMs: number,
    opId: number,
    shared: Uint8Array | undefined,
    errMsg: string,
  ): NotifyStepSuccess {
    this.assertAlive();
    const res = this.api.openNotifyKeyAgreed(this.handle, nowMs, opId, shared, errMsg);
    if ("error" in res && !("step" in res)) throw new Error(res.error);
    return res as NotifyStepSuccess;
  }

  close(): void {
    if (!this.closed) {
      this.closed = true;
      this.api.close(this.handle);
    }
  }

  private assertAlive(): void {
    if (this.closed) {
      throw new Error("WasmAppCore already closed");
    }
  }
}

/**
 * Settles as `work` does, or rejects once `ms` pass without it: a read from a
 * damaged cache entry or a dead connection can otherwise wait for minutes.
 * `late` aborts whatever `work` was waiting on and gives the error to fail with.
 */
export function withinTime<T>(work: Promise<T>, ms: number, late: () => Error): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    const timer = setTimeout(() => reject(late()), ms);
    work.then(
      (value) => {
        clearTimeout(timer);
        resolve(value);
      },
      (error) => {
        clearTimeout(timer);
        reject(error);
      },
    );
  });
}

/**
 * Joins one or more ordered WASM HTTP/Cache responses into a single streaming
 * `application/wasm` Response so static hosts with per-file limits (e.g. 25 MiB
 * on Cloudflare Pages) can serve large WASM binaries as content-hashed parts
 * without giving up `WebAssembly.instantiateStreaming`. With `stall`, a read
 * that brings nothing for `stall.ms` fails the stream; time the consumer
 * spends not asking for more is not counted.
 */
export async function concatWasmResponses(
  sources: readonly Promise<Response | undefined>[],
  stall?: { ms: number; late: () => Error },
): Promise<Response> {
  if (sources.length === 0) {
    throw new Error("core wasm unavailable");
  }
  const resolved = await Promise.all(sources);
  for (const res of resolved) {
    if (!res) throw new Error("core wasm unavailable");
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
  }
  const parts = resolved as Response[];
  if (!stall && parts.length === 1 && parts[0].headers.get("content-type")?.includes("application/wasm")) {
    return parts[0];
  }
  let index = 0;
  let reader: ReadableStreamDefaultReader<Uint8Array> | undefined;
  let stallTimer: ReturnType<typeof setTimeout> | undefined;
  let rejectStall: ((err: Error) => void) | undefined;
  const clearStall = () => {
    if (stallTimer !== undefined) {
      clearTimeout(stallTimer);
      stallTimer = undefined;
    }
    rejectStall = undefined;
  };
  const armStall = <T,>(work: Promise<T>): Promise<T> => {
    if (!stall) return work;
    return new Promise<T>((resolve, reject) => {
      rejectStall = reject;
      stallTimer = setTimeout(() => {
        stallTimer = undefined;
        rejectStall = undefined;
        reject(stall.late());
      }, stall.ms);
      work.then(
        (value) => {
          clearStall();
          resolve(value);
        },
        (error) => {
          clearStall();
          reject(error);
        },
      );
    });
  };
  const stream = new ReadableStream<Uint8Array>({
    async pull(controller) {
      while (index < parts.length) {
        if (!reader) {
          const body = parts[index].body;
          if (!body) {
            const buf = new Uint8Array(await armStall(parts[index].arrayBuffer()));
            index++;
            if (buf.byteLength > 0) {
              controller.enqueue(buf);
              return;
            }
            continue;
          }
          reader = body.getReader();
        }
        const { done, value } = await armStall(reader.read());
        if (!done) {
          if (value && value.byteLength > 0) {
            controller.enqueue(value);
            return;
          }
          continue;
        }
        reader.releaseLock();
        reader = undefined;
        index++;
      }
      clearStall();
      controller.close();
    },
    async cancel(reason) {
      clearStall();
      if (rejectStall) rejectStall = undefined;
      if (reader) {
        await reader.cancel(reason).catch(() => undefined);
        reader = undefined;
      }
      for (let i = index + 1; i < parts.length; i++) {
        await parts[i].body?.cancel(reason).catch(() => undefined);
      }
    },
  });
  return new Response(stream, {
    status: 200,
    headers: { "Content-Type": "application/wasm" },
  });
}

export class CoreWasmExitError extends Error {
  constructor() {
    super();
    this.name = "CoreWasmExitError";
  }
}

export class RemoteAgentCore {
  private readonly api: CoreWasmApi;

  private constructor(api: CoreWasmApi) {
    this.api = api;
  }

  static fromGlobal(): RemoteAgentCore {
    if (!globalThis.__remoteAgentCore) {
      throw new Error("RemoteAgentCore is not loaded yet");
    }
    return new RemoteAgentCore(globalThis.__remoteAgentCore);
  }

  /**
   * Instantiates core.wasm after wasm_exec.js has registered globalThis.Go.
   * Pass either a fetch Response/Promise<Response> or raw WebAssembly bytes.
   */
  static async load(source: WebAssembly.WebAssemblyInstantiatedSource | BufferSource | Promise<Response>): Promise<RemoteAgentCore> {
    if (globalThis.__remoteAgentCore) {
      return new RemoteAgentCore(globalThis.__remoteAgentCore);
    }
    const GoCtor = globalThis.Go;
    if (!GoCtor) {
      throw new Error("wasm_exec.js must be loaded before RemoteAgentCore.load()");
    }
    const go = new GoCtor();
    let instantiated: WebAssembly.WebAssemblyInstantiatedSource;
    if ("instance" in source) {
      instantiated = source;
    } else if (source instanceof Promise) {
      const streaming = typeof WebAssembly.instantiateStreaming === "function";
      const response = await source;
      const isWasm = response.headers.get("content-type")?.includes("application/wasm");
      if (!response.ok) {
        throw new Error(`HTTP ${response.status}`);
      }
      if (streaming && isWasm) {
        instantiated = await WebAssembly.instantiateStreaming(response, go.importObject);
      } else {
        const bytes = await response.arrayBuffer();
        instantiated = await WebAssembly.instantiate(bytes, go.importObject);
      }
    } else {
      instantiated = await WebAssembly.instantiate(source, go.importObject);
    }

    let resolveReady!: (api: CoreWasmApi) => void;
    let rejectReady!: (err: unknown) => void;
    const ready = new Promise<CoreWasmApi>((resolve, reject) => {
      resolveReady = resolve;
      rejectReady = reject;
    });
    globalThis.__remoteAgentCoreReady = resolveReady;
    let api: CoreWasmApi;
    try {
      let runPromise: Promise<void>;
      try {
        runPromise = Promise.resolve(go.run(instantiated.instance));
      } catch (err) {
        runPromise = Promise.reject(err);
      }
      void runPromise.then(
        () => {
          if (!globalThis.__remoteAgentCore) {
            rejectReady(new CoreWasmExitError());
          }
        },
        (err) => {
          rejectReady(err);
        },
      );
      if (globalThis.__remoteAgentCore) {
        ready.catch(() => undefined);
        api = globalThis.__remoteAgentCore;
      } else {
        api = await ready;
      }
    } finally {
      if (globalThis.__remoteAgentCoreReady === resolveReady) {
        globalThis.__remoteAgentCoreReady = undefined;
      }
    }
    return new RemoteAgentCore(api);
  }

  newAppCore(): WasmAppCore {
    return new WasmAppCore(this.api);
  }

  parseMarkdown(md: string): Uint8Array {
    return unwrap(this.api.parseMarkdown(md));
  }

  sniffImageFormat(header: Uint8Array): number {
    return this.api.sniffImageFormat(header);
  }

  imagePlanMaxSteps(totalLen: number): number {
    return this.api.imagePlanMaxSteps(totalLen);
  }

  newImagePlan(mode: number, expectedFormat: number, totalLen: number): WasmImagePlan {
    return new WasmImagePlan(this.api, mode, expectedFormat, totalLen);
  }

  mlkem768PublicKey(seed: Uint8Array): Uint8Array {
    return unwrap(this.api.mlkem768PublicKey(seed));
  }

  mldsa65PublicKey(seed: Uint8Array): Uint8Array {
    return unwrap(this.api.mldsa65PublicKey(seed));
  }

  mldsa65Sign(seed: Uint8Array, message: Uint8Array, context: string): Uint8Array {
    return unwrap(this.api.mldsa65Sign(seed, message, context));
  }

  hpkeHybridPublicKey(mlkemPub: Uint8Array, xPub: Uint8Array): Uint8Array {
    return unwrap(this.api.hpkeHybridPublicKey(mlkemPub, xPub));
  }

  hpkeHybridExportSeal(mlkemOrHybridPub: Uint8Array, xPub: Uint8Array, info: Uint8Array, exportLabel: Uint8Array): Uint8Array {
    return unwrap(this.api.hpkeHybridExportSeal(mlkemOrHybridPub, xPub, info, exportLabel));
  }

  hpkeHybridExportOpenWithDH(
    mlkemSeed: Uint8Array,
    xPublic: Uint8Array,
    expectedPeerX: Uint8Array,
    precomputedDH: Uint8Array,
    enc: Uint8Array,
    info: Uint8Array,
    exportLabel: Uint8Array,
  ): Uint8Array {
    return unwrap(this.api.hpkeHybridExportOpenWithDH(mlkemSeed, xPublic, expectedPeerX, precomputedDH, enc, info, exportLabel));
  }
}

export class WasmImagePlan {
  private readonly api: CoreWasmApi;
  private readonly handle: number;
  private freed = false;

  constructor(api: CoreWasmApi, mode: number, expectedFormat: number, totalLen: number) {
    this.api = api;
    this.handle = api.newImagePlan(mode, expectedFormat, totalLen);
  }

  step(offset: number, buf?: Uint8Array): Uint8Array {
    if (this.freed) throw new Error("WasmImagePlan:freed");
    return unwrap(this.api.imagePlanStep(this.handle, offset, buf));
  }

  free(): void {
    if (!this.freed) {
      this.freed = true;
      this.api.imagePlanFree(this.handle);
    }
  }
}
