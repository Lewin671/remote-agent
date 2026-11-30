import "../../../build/core/web/wasm_exec.js";
import coreWasmUrls from "virtual:core-wasm-urls";
import { concatWasmResponses, RemoteAgentCore } from "./projection";

let readyCore: RemoteAgentCore | undefined;
let loading: Promise<RemoteAgentCore> | undefined;

/** Loads the Go WASM core once in the browser; in Node tests, uses the preloaded global. */
export async function ensureCore(): Promise<RemoteAgentCore> {
  if (readyCore) return readyCore;
  if (globalThis.__remoteAgentCore) {
    readyCore = RemoteAgentCore.fromGlobal();
    return readyCore;
  }
  if (!loading) {
    loading = (async () => {
      const core = await RemoteAgentCore.load(concatWasmResponses(coreWasmUrls.map((u) => fetch(u))));
      readyCore = core;
      return core;
    })().catch((error) => {
      loading = undefined;
      throw error;
    });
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
