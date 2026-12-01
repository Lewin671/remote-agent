import "../../../build/core/web/wasm_exec.js";
import coreWasmUrls from "virtual:core-wasm-urls";
import { RemoteAgentCore } from "./projection";
import { loadCoreWasm } from "./wasm-load";

let readyCore: RemoteAgentCore | undefined;
let loading: Promise<RemoteAgentCore> | undefined;
let failedBefore = false;

/** Loads the Go WASM core once in the browser; in Node tests, uses the preloaded global. */
export async function ensureCore(): Promise<RemoteAgentCore> {
  if (readyCore) return readyCore;
  if (globalThis.__remoteAgentCore) {
    readyCore = RemoteAgentCore.fromGlobal();
    return readyCore;
  }
  if (!loading) {
    loading = loadCoreWasm({
      urls: coreWasmUrls,
      fetch: (url, init) => fetch(url, init),
      instantiate: (response) => RemoteAgentCore.load(response),
      pastCaches: failedBefore,
    }).then(
      (core) => {
        readyCore = core;
        return core;
      },
      (error) => {
        loading = undefined;
        failedBefore = true;
        throw error;
      },
    );
  }
  return loading;
}

/** Returns the initialized WASM core synchronously; throws if ensureCore() has not completed. */
export function getCore(): RemoteAgentCore {
  if (readyCore) return readyCore;
  if (globalThis.__remoteAgentCore) {
    const core = RemoteAgentCore.fromGlobal();
    return core;
  }
  throw new Error("RemoteAgentCore is not loaded yet");
}
