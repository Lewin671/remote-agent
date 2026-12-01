import { fileURLToPath } from "node:url";
import { runInNewContext } from "node:vm";
import { build, type Plugin, type Rollup } from "vite";

// A worker whose script throws as it is first run is never installed, and
// the browser says so nowhere a release would see: pages keep whichever
// worker they had, new ones get none. The built script is therefore run
// once here, with a worker's globals and nothing of Node's.
function assertEvaluates(code: string): void {
  const scope: Record<string, unknown> = {
    addEventListener() {}, location: { origin: "https://app.example.com" }, navigator: { language: "en", languages: ["en"] },
    console, crypto, performance, setTimeout, clearTimeout, fetch, WebAssembly,
    URL, Headers, Request, Response, TextEncoder, TextDecoder, AbortController, ReadableStream,
  };
  scope.self = scope;
  try {
    runInNewContext(code, scope, { filename: "sw.js" });
  } catch (cause) {
    throw new Error("The built service worker fails as it starts: " + String(cause), { cause });
  }
}

// A self-contained classic worker works in Safari and requires no runtime
// imports. Use the same bundler/dependencies as the page, in dev and releases.
async function bundleWorker(): Promise<string> {
  const result = await build({
    configFile: false,
    logLevel: "error",
    // A library build leaves this for the bundler of whoever uses the
    // library; here nobody does, and a worker has no `process.env`.
    define: { "process.env.NODE_ENV": JSON.stringify("production") },
    build: {
      write: false,
      copyPublicDir: false,
      lib: { entry: fileURLToPath(new URL("./src/sw.js", import.meta.url)), formats: ["iife"], name: "RemoteAgentWorker", fileName: () => "sw.js" },
    },
  });
  const output = (Array.isArray(result) ? result[0] : result) as Rollup.RollupOutput;
  const script = output.output.find((item) => item.type === "chunk" && item.fileName === "sw.js");
  if (!script || script.type !== "chunk" || output.output.length !== 1) throw new Error("Expected one self-contained service worker");
  assertEvaluates(script.code);
  return script.code;
}

export function serviceWorker(): Plugin {
  return {
    name: "service-worker",
    async generateBundle() {
      this.emitFile({ type: "asset", fileName: "sw.js", source: await bundleWorker() });
    },
    configureServer(server) {
      server.middlewares.use("/sw.js", async (_req, res, next) => {
        try {
          const code = await bundleWorker();
          res.setHeader("Content-Type", "text/javascript");
          res.setHeader("Cache-Control", "no-cache");
          res.end(code);
        } catch (e) { next(e); }
      });
    },
  };
}
