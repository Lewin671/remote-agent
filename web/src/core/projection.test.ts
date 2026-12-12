import { describe, expect, it, vi } from "vitest";
import { CoreHost } from "./host";
import { CoreWasmExitError, RemoteAgentCore } from "./projection";
import * as coreRuntimeModule from "./runtime";
import { getCore } from "./runtime";

describe("core WASM app binding smoke", () => {
  it("closes WasmAppCore handle on CoreHost dispose", () => {
    const core = getCore();
    const appCore = core.newAppCore();
    const closeSpy = vi.spyOn(appCore, "close");
    const newAppSpy = vi.spyOn(core, "newAppCore").mockReturnValue(appCore);
    vi.spyOn(coreRuntimeModule, "getCore").mockReturnValue(core);
    const host = new CoreHost();
    try {
      expect(newAppSpy).toHaveBeenCalledTimes(1);
      host.dispose();
      expect(closeSpy).toHaveBeenCalledTimes(1);
    } finally {
      vi.restoreAllMocks();
    }
  });

  it("rejects RemoteAgentCore.load and clears __remoteAgentCoreReady when go.run rejects or exits early", async () => {
    const prevCore = globalThis.__remoteAgentCore;
    const prevGo = globalThis.Go;
    const prevReady = globalThis.__remoteAgentCoreReady;
    const fakeInstantiated = {
      instance: {} as WebAssembly.Instance,
      module: {} as WebAssembly.Module,
    };
    try {
      globalThis.__remoteAgentCore = undefined;

      // Case 1: go.run rejects.
      globalThis.Go = class {
        importObject = {};
        run() {
          return Promise.reject(new Error("wasm panic"));
        }
      };
      await expect(RemoteAgentCore.load(fakeInstantiated)).rejects.toThrow("wasm panic");
      expect(globalThis.__remoteAgentCoreReady).toBeUndefined();

      // Case 2: go.run resolves (exits) without ever invoking __remoteAgentCoreReady.
      globalThis.Go = class {
        importObject = {};
        run() {
          return Promise.resolve();
        }
      };
      await expect(RemoteAgentCore.load(fakeInstantiated)).rejects.toThrow(CoreWasmExitError);
      expect(globalThis.__remoteAgentCoreReady).toBeUndefined();
    } finally {
      globalThis.__remoteAgentCore = prevCore;
      globalThis.Go = prevGo;
      globalThis.__remoteAgentCoreReady = prevReady;
    }
  });
});
