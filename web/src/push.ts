import * as l10n from "./i18n";
// Web Push: subscribe this browser and choose which notifications to get.

import { isArchivedWeb } from "./compat-web";
import { defaultRaceTimeout, getCoreHost } from "./core/host";
import { NotifyKind } from "./gen/remoteagent/v1/relay_pb";
import type { Remote } from "./remote";

export const SW_READY_TIMEOUT_MS = 10_000;

export class PushSyncError extends Error {
  constructor(message: string, readonly retryable: boolean) {
    super(message);
    this.name = "PushSyncError";
  }
}

async function getReadyRegistration(timeoutMs = SW_READY_TIMEOUT_MS): Promise<ServiceWorkerRegistration | undefined> {
  if (typeof navigator === "undefined" || !("serviceWorker" in navigator)) return undefined;
  const sw = navigator.serviceWorker;
  if (!sw) return undefined;
  if (typeof sw.getRegistration === "function") {
    const existing = await defaultRaceTimeout(
      Promise.resolve().then(() => sw.getRegistration()).catch(() => undefined),
      timeoutMs,
    );
    if (existing?.active) return existing;
    if (!existing) return undefined;
  }
  return defaultRaceTimeout(
    Promise.resolve().then(() => sw.ready),
    timeoutMs,
  );
}

/** A run only identifies its last execution-log notification. Never match a
 * session prefix: other unread runs may share that session. */
export async function closeScheduleNotification(run: { sessionId: string; notificationSeq: bigint | number }): Promise<void> {
  try {
    const seq = Number(run.notificationSeq);
    if (!run.sessionId || !Number.isSafeInteger(seq) || seq <= 0 ||
        typeof navigator === "undefined" || !("serviceWorker" in navigator)) return;
    const tag = `${run.sessionId}/scheduled:${seq}/NOTIFY_KIND_SCHEDULED`;
    const registration = await getReadyRegistration();
    if (!registration) return;
    for (const notification of await registration.getNotifications({ tag })) {
      if (notification.tag === tag) {
        try { notification.close(); } catch { /* Continue closing other exact matches. */ }
      }
    }
  } catch { /* Unsupported, denied or failed cleanup must not affect reading. */ }
}

export interface PushPrefs {
  attention: boolean;
  turns: boolean;
  scheduled?: boolean;
}

const KEY = "ra-push";

export function pushSupported(): boolean {
  return "serviceWorker" in navigator && "PushManager" in window && "Notification" in window;
}

type PushState = "ok" | "default" | "denied" | "unsupported" | "ios-browser";

/** Whether push can work here: iPhones only allow it for pages added to
 * the home screen, and the browser may have refused permission. */
export function pushState(): PushState {
  const ios = /iPhone|iPad|iPod/.test(navigator.userAgent);
  const standalone = matchMedia("(display-mode: standalone)").matches || (navigator as { standalone?: boolean }).standalone === true;
  if (ios && !standalone) return "ios-browser";
  if (!pushSupported()) return "unsupported";
  if (Notification.permission === "denied") return "denied";
  return Notification.permission === "granted" ? "ok" : "default";
}

export function pushPrefs(): PushPrefs {
  try {
    return { attention: false, turns: false, scheduled: true, ...JSON.parse(localStorage.getItem(KEY) || "{}") };
  } catch {
    return { attention: false, turns: false, scheduled: true };
  }
}

export function registerWorker() {
  if (!isArchivedWeb() && "serviceWorker" in navigator) return navigator.serviceWorker.register("/sw.js").catch(() => undefined);
}

function keyBytes(b64url: string): Uint8Array<ArrayBuffer> {
  const b64 = b64url.replace(/-/g, "+").replace(/_/g, "/") + "===".slice((b64url.length + 3) % 4);
  return Uint8Array.from(atob(b64), (c) => c.charCodeAt(0));
}

// Restoring the saved choices and changing them both read the browser's
// subscription and then write the server's. One runs at a time, in the
// order asked, so that the server ends with what was chosen last: a
// restore that began with the old choices is never what lands after them.
let turn: Promise<unknown> = Promise.resolve();
function inTurn<T>(work: () => Promise<T>): Promise<T> {
  const next = turn.then(work, work);
  turn = next.catch(() => undefined);
  return next;
}

function notifyKinds(prefs: PushPrefs): NotifyKind[] {
  return [
    ...(prefs.attention ? [NotifyKind.ATTENTION] : []),
    ...(prefs.turns ? [NotifyKind.TURN_ENDED] : []),
    NotifyKind.SECURITY,
    ...(prefs.scheduled !== false ? [NotifyKind.SCHEDULED] : []),
  ];
}

async function ensureSubscription(remote: Remote, isCurrent: () => boolean): Promise<PushSubscription | undefined> {
  if (!isCurrent()) return undefined;
  const reg = await getReadyRegistration();
  if (!isCurrent()) return undefined;
  if (!reg?.pushManager) throw new PushSyncError(l10n.t("settings.notifications_summary_unreachable"), true);
  let sub = await reg.pushManager.getSubscription();
  if (!isCurrent()) return undefined;
  if (!sub) {
    const key = await remote.pushKey();
    if (!isCurrent()) return undefined;
    sub = await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: keyBytes(key) });
    if (!isCurrent()) return undefined;
  }
  return sub;
}

/** Registers this browser's saved choices for the current device after
 * connecting, including when it has joined again under a new device ID. */
export function restorePushPrefs(remote: Remote, isCurrent?: () => boolean): Promise<boolean> {
  return inTurn(async () => {
    if (!pushSupported() || Notification.permission !== "granted") return false;
    // As saved when its turn comes, not when the connection opened.
    const prefs = pushPrefs();
    const current = isCurrent ?? (() => {
      if (remote.isDisposed) return false;
      const c = getCoreHost(remote).viewConnection();
      return !remote.removed && !c.removed && c.connected;
    });
    if (!current()) return false;
    const sub = await ensureSubscription(remote, current);
    if (!sub || !current()) return false;
    await remote.setPushSubscription(JSON.stringify(sub), notifyKinds(prefs));
    return true;
  });
}

/** Subscribes or unsubscribes to match prefs. Returns true if synced to the relay for the current account. */
export function setPushPrefs(remote: Remote, prefs: PushPrefs, isCurrent: () => boolean = () => true): Promise<boolean> {
  return inTurn(async () => {
    if (!isCurrent()) return false;
    if (Notification.permission !== "granted") {
      const permission = await Notification.requestPermission();
      if (!isCurrent()) return false;
      if (permission !== "granted") {
        throw new PushSyncError(l10n.t("notifications.the_browser_did_not_allow_notifications"), false);
      }
    }
    const sub = await ensureSubscription(remote, isCurrent);
    if (!sub || !isCurrent()) return false;
    await remote.setPushSubscription(JSON.stringify(sub), notifyKinds(prefs));
    if (!isCurrent()) return false;
    try {
      localStorage.setItem(KEY, JSON.stringify(prefs));
    } catch {
      /* ignore restricted storage */
    }
    return true;
  });
}

/** Best-effort local browser push teardown before clearing local keys on exit.
 * Relay-side push unregistration (SetPushSubscription) is driven by clientcore
 * via RelayRpcEffect; this only unsubscribes the browser PushSubscription so
 * the Service Worker stops receiving notifications for an exited account. */
export async function unregisterPushOnExit(timeoutMs = 5000): Promise<void> {
  await defaultRaceTimeout((async () => {
    if (typeof navigator !== "undefined" && "serviceWorker" in navigator) {
      try {
        const reg = await navigator.serviceWorker.getRegistration();
        const sub = await reg?.pushManager?.getSubscription();
        if (sub) await sub.unsubscribe();
      } catch {
        // Best effort: never block local key erasure.
      }
    }
  })(), timeoutMs);
}

/** A foreground signal carries no private material; always pull the signed
 * chain and recovery hints, including when both session switches are off. */
export function watchSecurityPush(sync: () => void): () => void {
  if (typeof navigator === "undefined" || typeof navigator.serviceWorker?.addEventListener !== "function") return () => undefined;
  const onMessage = (event: MessageEvent) => {
    if (event.data?.type === "security") sync();
  };
  navigator.serviceWorker.addEventListener("message", onMessage);
  return () => navigator.serviceWorker.removeEventListener("message", onMessage);
}
