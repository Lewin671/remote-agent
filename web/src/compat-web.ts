// Helpers for archived previous-PeerVersion web deployments hosted under /p<N>/
// on the same origin as the latest root deployment (/).

export function normalizeBasePath(raw?: string): string {
  const s = (raw ?? "/").trim();
  if (!s || s === "/") return "/";
  return "/" + s.replace(/^\/+|\/+$/g, "") + "/";
}

export function isArchivedWeb(baseUrl = import.meta.env.BASE_URL): boolean {
  return normalizeBasePath(baseUrl) !== "/";
}

export function compatWebBase(
  compatPeer = import.meta.env.VITE_COMPAT_PEER,
  baseUrl = import.meta.env.BASE_URL,
): string | undefined {
  const s = String(compatPeer ?? "").trim();
  if (!/^[1-9]\d*$/.test(s)) return undefined;
  if (isArchivedWeb(baseUrl)) return undefined;
  return `/p${s}/`;
}

export function compatWebHref(
  targetBase: string,
  loc: Pick<Location, "search" | "hash"> = location,
): string {
  return normalizeBasePath(targetBase) + loc.search + loc.hash;
}

export function openCompatWeb(targetBase?: string): void {
  const base = targetBase ?? compatWebBase();
  if (!base) return;
  location.assign(compatWebHref(base));
}

export function openLatestWeb(): void {
  location.assign(compatWebHref("/"));
}

export type ProtocolMismatchWebAction = "open_compat" | "open_latest";

const OUTDATED_DAEMON_NOTICE_KEYS = new Set([
  "session.update_computer",
  "errors.remote_agent_on_is_out_of_date_update_it",
]);

const OUTDATED_CLIENT_NOTICE_KEYS = new Set([
  "common.android_this_app_version_is_old_update_and_retry",
  "errors.client_out_of_date",
]);

/** Maps a Core protocol-mismatch notice Text key to the applicable web-shell recovery action. */
export function protocolMismatchWebAction(
  textKey?: string,
  compatPeer = import.meta.env.VITE_COMPAT_PEER,
  baseUrl = import.meta.env.BASE_URL,
): ProtocolMismatchWebAction | undefined {
  if (!textKey) return undefined;
  if (OUTDATED_DAEMON_NOTICE_KEYS.has(textKey) && compatWebBase(compatPeer, baseUrl)) {
    return "open_compat";
  }
  if (OUTDATED_CLIENT_NOTICE_KEYS.has(textKey) && isArchivedWeb(baseUrl)) {
    return "open_latest";
  }
  return undefined;
}
