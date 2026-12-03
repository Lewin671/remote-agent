export class PathChanged extends Error {}

/** Combines multiple AbortSignals with a fallback for Safari < 17.4 (lacking AbortSignal.any). */
export function combineSignals(signals: Array<AbortSignal | undefined>): { signal: AbortSignal; dispose: () => void } {
  const active = signals.filter((s): s is AbortSignal => s !== undefined);
  if (active.length === 1) return { signal: active[0]!, dispose: () => {} };
  if (typeof AbortSignal.any === "function") {
    return { signal: AbortSignal.any(active), dispose: () => {} };
  }
  const controller = new AbortController();
  for (const s of active) {
    if (s.aborted) {
      controller.abort(s.reason);
      return { signal: controller.signal, dispose: () => {} };
    }
  }
  const onAbort = (event: Event) => {
    dispose();
    controller.abort((event.target as AbortSignal).reason);
  };
  const dispose = () => {
    for (const s of active) s.removeEventListener("abort", onAbort);
  };
  for (const s of active) s.addEventListener("abort", onAbort, { once: true });
  return { signal: controller.signal, dispose };
}

/** Cancel one waiter without canceling a shared credential/security owner. */
export async function abortable<T>(operation: Promise<T>, signal?: AbortSignal): Promise<T> {
  if (!signal) return operation;
  signal.throwIfAborted();
  let abort!: () => void;
  const canceled = new Promise<never>((_, reject) => {
    abort = () => reject(signal.reason);
    signal.addEventListener("abort", abort, { once: true });
  });
  try { return await Promise.race([operation, canceled]); }
  finally { signal.removeEventListener("abort", abort); }
}
