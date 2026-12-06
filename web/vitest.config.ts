import { availableParallelism } from "node:os";
import { defineConfig, mergeConfig } from "vitest/config";
import viteConfig from "./vite.config.ts";

export default mergeConfig(viteConfig, defineConfig({
  test: {
    // Crypto fixtures launch Go processes too. Leave CPU capacity for them and
    // other suites instead of starting one JS worker per reported core.
    maxWorkers: Math.min(4, availableParallelism()),
    // Suite-level hang guard for unbounded condition waits and Go fixture startup
    // under concurrent workers.
    testTimeout: 30_000,
    globalSetup: ["./src/test/global-setup.ts"],
    setupFiles: ["./src/test/core-wasm.ts"],
  },
}));
