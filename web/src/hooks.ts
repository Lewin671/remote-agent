import { useCallback, useEffect, useRef, useState } from "react";

export interface BlobStoreSubscriber {
  readonly blobInvalidateEpoch: number;
  subscribeBlobs(listener: () => void): () => void;
}

/** Subscribes to a blob executor's cache/invalidation notifications and loads
 *  the blob on demand when missing or after an explicit invalidation. */
export function useCachedBlob(
  source: BlobStoreSubscriber | undefined,
  cacheKey: string,
  peek: () => Blob | undefined,
  load: () => Promise<Blob | undefined>,
): Blob | undefined {
  const peekRef = useRef(peek);
  peekRef.current = peek;
  const loadRef = useRef(load);
  loadRef.current = load;

  const [blob, setBlob] = useState<Blob | undefined>(() => (source && cacheKey ? peek() : undefined));

  useEffect(() => {
    if (!source || !cacheKey) {
      setBlob(undefined);
      return;
    }
    let alive = true;
    let loaded = false;
    let loadedEpoch = source.blobInvalidateEpoch;
    let inFlight = false;
    const loadFromStore = () => {
      if (inFlight) return;
      inFlight = true;
      const reqEpoch = source.blobInvalidateEpoch;
      void loadRef.current().then((resolved) => {
        inFlight = false;
        if (!alive) return;
        if (reqEpoch === source.blobInvalidateEpoch) {
          loaded = true;
          loadedEpoch = reqEpoch;
          setBlob(resolved);
        } else {
          sync();
        }
      });
    };
    const sync = () => {
      const curEpoch = source.blobInvalidateEpoch;
      const hit = peekRef.current();
      if (hit) {
        loaded = true;
        loadedEpoch = curEpoch;
        if (alive) setBlob(hit);
        return;
      }
      // Retain the mounted component's loaded blob across LRU evictions; only reload on explicit invalidation.
      if (loaded && curEpoch === loadedEpoch) return;
      loaded = false;
      if (alive) setBlob(undefined);
      loadFromStore();
    };
    sync();
    const unsub = source.subscribeBlobs(sync);
    return () => {
      alive = false;
      unsub();
    };
  }, [source, cacheKey]);

  return blob;
}

export interface LongPressController<T> {
  start(x: number, y: number, payload: T): void;
  move(x: number, y: number): void;
  cancel(): void;
  resetSuppressed(): void;
  consumeSuppressed(): boolean;
}

/** Shared long-press gesture controller supporting both touch and pointer events
 *  with movement cancellation, click suppression, and unmount timer cleanup. */
export function useLongPress<T = void>({
  delayMs,
  moveThresholdPx,
  onLongPress,
}: {
  delayMs: number;
  moveThresholdPx: number;
  onLongPress: (payload: T) => void;
}): LongPressController<T> {
  const timerRef = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const originRef = useRef<{ x: number; y: number } | undefined>(undefined);
  const suppressedRef = useRef(false);
  const cbRef = useRef(onLongPress);
  cbRef.current = onLongPress;

  const cancel = useCallback(() => {
    if (timerRef.current !== undefined) {
      clearTimeout(timerRef.current);
      timerRef.current = undefined;
    }
    originRef.current = undefined;
  }, []);

  useEffect(() => cancel, [cancel]);

  const start = useCallback(
    (x: number, y: number, payload: T) => {
      suppressedRef.current = false;
      cancel();
      originRef.current = { x, y };
      timerRef.current = setTimeout(() => {
        timerRef.current = undefined;
        originRef.current = undefined;
        suppressedRef.current = true;
        cbRef.current(payload);
      }, delayMs);
    },
    [cancel, delayMs],
  );

  const move = useCallback(
    (x: number, y: number) => {
      const origin = originRef.current;
      if (!origin || timerRef.current === undefined) return;
      const dx = x - origin.x;
      const dy = y - origin.y;
      if (dx * dx + dy * dy >= moveThresholdPx * moveThresholdPx) {
        cancel();
      }
    },
    [cancel, moveThresholdPx],
  );

  const resetSuppressed = useCallback(() => {
    suppressedRef.current = false;
  }, []);

  const consumeSuppressed = useCallback(() => {
    if (!suppressedRef.current) return false;
    suppressedRef.current = false;
    return true;
  }, []);

  return { start, move, cancel, resetSuppressed, consumeSuppressed };
}

export type ClipboardCopyState = "" | "ok" | "fail";

const COPY_IDLE: ClipboardCopyState = "";
const COPY_OK = "ok" as const;
const COPY_FAIL = "fail" as const;

/** Copies text to the clipboard with a guarded navigator.clipboard check and
 *  automatic feedback reset timer cleaned up on unmount. */
export function useClipboardCopy(opts?: {
  okMs?: number;
  failMs?: number;
  onResult?: (state: "ok" | "fail") => void;
}): { state: ClipboardCopyState; copy: (value: string) => void } {
  const okMs = opts?.okMs ?? 1500;
  const failMs = opts?.failMs ?? 1500;
  const onResultRef = useRef(opts?.onResult);
  onResultRef.current = opts?.onResult;
  const [state, setState] = useState<ClipboardCopyState>(COPY_IDLE);

  useEffect(() => {
    if (!state) return;
    const timer = setTimeout(() => setState(COPY_IDLE), state === COPY_FAIL ? failMs : okMs);
    return () => clearTimeout(timer);
  }, [state, okMs, failMs]);

  const copy = useCallback((value: string) => {
    if (typeof navigator === "undefined" || !navigator.clipboard?.writeText) {
      setState(COPY_FAIL);
      onResultRef.current?.(COPY_FAIL);
      return;
    }
    navigator.clipboard.writeText(value).then(
      () => {
        setState(COPY_OK);
        onResultRef.current?.(COPY_OK);
      },
      () => {
        setState(COPY_FAIL);
        onResultRef.current?.(COPY_FAIL);
      },
    );
  }, []);

  return { state, copy };
}
