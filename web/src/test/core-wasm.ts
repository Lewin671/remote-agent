import { existsSync, readFileSync } from "node:fs";
import { resolve } from "node:path";
import { create, toBinary } from "@bufbuild/protobuf";
import "../../../build/core/web/wasm_exec.js";
import { RemoteAgentCore } from "../core/projection";
import { EventSchema, HomeScreenRequestSchema, ScreenSchema } from "../gen/remoteagent/core/v1/app_pb";

function wasmPath(): string {
  const fromWeb = resolve(process.cwd(), "../build/core/web/core.wasm");
  return existsSync(fromWeb) ? fromWeb : resolve(process.cwd(), "build/core/web/core.wasm");
}

if (!globalThis.__remoteAgentCore) {
  const core = await RemoteAgentCore.load(new Uint8Array(readFileSync(wasmPath())));
  // Warm up Go WASM dispatch/view paths during worker setup rather than
  // charging one-time JIT/heap init to whichever test runs first under load.
  const warm = core.newAppCore();
  warm.dispatch(toBinary(EventSchema, create(EventSchema)));
  warm.view(toBinary(ScreenSchema, create(ScreenSchema, { screen: { case: "home", value: create(HomeScreenRequestSchema) } })));
  warm.close();
}
