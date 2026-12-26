import { clearEventCache } from "../eventcache";

const LOGOUT_CHANNEL = "ra-account-logout";
const LOGOUT_SIGNAL = "logout";

const logoutChannels = new Set<BroadcastChannel>();
const logoutMemoryCleaners = new Set<() => void>();

export function registerLogoutMemoryCleaner(fn: () => void): () => void {
  logoutMemoryCleaners.add(fn);
  return () => { logoutMemoryCleaners.delete(fn); };
}

/** Stops every open copy of this browser account after an explicit logout. */
export function watchAccountLogout(onLogout: () => void): () => void {
  if (typeof BroadcastChannel === "undefined") {
    return () => undefined;
  }
  const channel = new BroadcastChannel(LOGOUT_CHANNEL);
  logoutChannels.add(channel);
  channel.onmessage = (e) => {
    if (e.data === LOGOUT_SIGNAL) {
      for (const clear of logoutMemoryCleaners) clear();
      onLogout();
    }
  };
  return () => {
    logoutChannels.delete(channel);
    channel.close();
  };
}

export function broadcastLogout(): void {
  try {
    const active = logoutChannels.values().next().value;
    if (active) {
      active.postMessage(LOGOUT_SIGNAL);
      return;
    }
    if (typeof BroadcastChannel !== "undefined") {
      const ch = new BroadcastChannel(LOGOUT_CHANNEL);
      ch.postMessage(LOGOUT_SIGNAL);
      ch.close();
    }
  } catch { /* ignore */ }
}

const activeEventCacheClearers = new Set<(opts: { blockWrites: boolean }) => Promise<void>>();
const activeCacheWriteBlockers = new Set<() => void>();
const activeSharedFileClearers = new Set<() => Promise<void>>();
const activeAttachmentClearers = new Set<() => Promise<void>>();

/** Registers an active CoreHost's queued event-cache drain+clear barrier for legacy v3 wipe coordination. */
export function registerActiveEventCacheClearer(fn: (opts: { blockWrites: boolean }) => Promise<void>): () => void {
  activeEventCacheClearers.add(fn);
  return () => { activeEventCacheClearers.delete(fn); };
}

/** Registers an active CoreHost's synchronous write barrier invoked once CLEAR_ALL wipes security storage. */
export function registerActiveCacheWriteBlocker(fn: () => void): () => void {
  activeCacheWriteBlockers.add(fn);
  return () => { activeCacheWriteBlockers.delete(fn); };
}

/** Registers an active CoreHost's queued shared-file ClearAll handler for logout/legacy wipe coordination. */
export function registerActiveSharedFileClearer(fn: () => Promise<void>): () => void {
  activeSharedFileClearers.add(fn);
  return () => { activeSharedFileClearers.delete(fn); };
}

/** Registers an active CoreHost's queued attachment/draft ClearAll handler for logout/legacy wipe coordination. */
export function registerActiveAttachmentClearer(fn: () => Promise<void>): () => void {
  activeAttachmentClearers.add(fn);
  return () => { activeAttachmentClearers.delete(fn); };
}

export function invokeActiveCacheWriteBlockers(): void {
  for (const block of activeCacheWriteBlockers) {
    try { block(); } catch { /* ignore */ }
  }
}

/** Drains and clears shared-file and attachment/draft storage through active CoreHosts (or default stores). */
export async function clearAccountMediaCaches(): Promise<void> {
  const sharedClear =
    activeSharedFileClearers.size > 0
      ? Promise.all([...activeSharedFileClearers].map((fn) => fn().catch(() => undefined)))
      : import("../shared-file-store").then((m) => m.sharedFileStore.clearAll()).catch(() => undefined);
  const attClear =
    activeAttachmentClearers.size > 0
      ? Promise.all([...activeAttachmentClearers].map((fn) => fn().catch(() => undefined)))
      : import("../attachment-store").then((m) => m.clearDefaultAttachmentOpfs()).catch(() => undefined);
  await Promise.all([sharedClear, attClear]);
}

export async function clearLegacyAccountCaches(): Promise<void> {
  const eventClear =
    activeEventCacheClearers.size > 0
      ? Promise.all([...activeEventCacheClearers].map((fn) => fn({ blockWrites: false }).catch(() => undefined)))
      : clearEventCache().catch(() => undefined);
  await Promise.all([eventClear, clearAccountMediaCaches()]);
}
