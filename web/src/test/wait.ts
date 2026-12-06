import { vi } from "vitest";
import type { CoreHost } from "../core/host";
import type { ScreenTarget } from "../gen/remoteagent/core/v1/app_pb";

export interface Deferred<T = void> {
  readonly promise: Promise<T>;
  readonly resolve: (value: T | PromiseLike<T>) => void;
  readonly reject: (reason?: unknown) => void;
}

export function deferred<T = void>(): Deferred<T> {
  let resolve!: (value: T | PromiseLike<T>) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

/**
 * Event-driven waiter backed by `CoreHost.subscribe`. Resolves as soon as
 * `predicate()` returns true with no polling interval and no short wall-clock
 * deadline; Vitest's test timeout guards genuine hangs.
 */
export function waitForScreen(
  host: Pick<CoreHost, "subscribe">,
  targets: ScreenTarget | readonly ScreenTarget[],
  predicate: () => boolean,
): Promise<void> {
  if (predicate()) return Promise.resolve();
  const list = Array.isArray(targets) ? targets : [targets];
  return new Promise<void>((resolve, reject) => {
    let settled = false;
    const unsubs: (() => void)[] = [];
    const cleanup = () => {
      for (const unsub of unsubs) unsub();
      unsubs.length = 0;
    };
    const check = () => {
      if (settled) return;
      try {
        if (predicate()) {
          settled = true;
          cleanup();
          resolve();
        }
      } catch (err) {
        settled = true;
        cleanup();
        reject(err);
      }
    };
    for (const target of list) {
      unsubs.push(host.subscribe(target, check));
    }
    check();
  });
}

/**
 * Pure-DOM rendering waiter with enough budget for React + happy-dom under
 * 4-worker concurrency and host CPU contention (Vitest's default is 1000ms).
 */
export function waitForDom<T>(
  callback: () => T | Promise<T>,
  options?: { timeout?: number; interval?: number },
): Promise<T> {
  return vi.waitFor(callback, { timeout: 15_000, ...options });
}
