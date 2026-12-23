import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App";
import { ensureCore } from "./core/runtime";
import "./palettes.generated.css";
import "./styles.css";
import { registerWorker } from "./push";
import { watchUpdates } from "./update";
import { fetchAhead, watchChunks } from "./chunks";
import { pagesAhead } from "./views/pages";
import { watchThemeColorViewport } from "./theme";
import { watchViewport } from "./viewport";

// Start downloading and streaming-compiling core.wasm immediately instead of
// waiting for React to mount and fire App's useEffect.
void ensureCore().catch(() => undefined);

const stopViewport = watchViewport();
const stopThemeViewport = watchThemeColorViewport();
if (import.meta.hot) {
  import.meta.hot.dispose(() => {
    stopViewport();
    stopThemeViewport();
  });
}

registerWorker();
watchUpdates();

watchChunks();

// The parts fetched on demand are fetched ahead once the page has settled:
// the terminal, pairing, attachment storage, the pages of settings and tasks.
fetchAhead([
  ...pagesAhead,
  function () { return import("./views/Pairing"); },
  function () { return import("./views/Terminal"); },
  function () { return import("./attachment-store"); },
  function () { return import("./core/attachment-prepare-default"); },
]);

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
