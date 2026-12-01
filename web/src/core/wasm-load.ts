import * as l10n from "../i18n";
import { concatWasmResponses, withinTime } from "./projection";

/** How long the answer to a request for a part may take to begin. */
const HEADERS_MS = 30_000;
/** How long a part being read may bring nothing. */
const STALL_MS = 15_000;

export interface CoreWasmLoad<T> {
  urls: readonly string[];
  fetch: (url: string, init: RequestInit) => Promise<Response>;
  instantiate: (response: Promise<Response>) => Promise<T>;
  /** Skip the caches from the start: an earlier load has already failed. */
  pastCaches: boolean;
}

/**
 * Fetches the core's parts and instantiates them. The parts carry a content
 * hash and are cached for good, so a damaged copy (a download cut short) would
 * be read again on every visit: a load that stalls or fails is given up and
 * made once more past the caches, which also replaces the damaged copy.
 */
export async function loadCoreWasm<T>(load: CoreWasmLoad<T>): Promise<T> {
  if (load.pastCaches) return attempt(load, "reload");
  try {
    return await attempt(load, undefined);
  } catch {
    return attempt(load, "reload");
  }
}

async function attempt<T>(load: CoreWasmLoad<T>, cache: RequestCache | undefined): Promise<T> {
  const ctl = new AbortController();
  const late = () => {
    ctl.abort();
    return new Error(l10n.t("errors.core_download_stalled"));
  };
  const init: RequestInit = cache ? { cache, signal: ctl.signal } : { signal: ctl.signal };
  try {
    const parts = load.urls.map((url) => withinTime(load.fetch(url, init), HEADERS_MS, late));
    return await load.instantiate(concatWasmResponses(parts, { ms: STALL_MS, late }));
  } catch (error) {
    ctl.abort();
    throw error;
  }
}
