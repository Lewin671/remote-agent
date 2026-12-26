import * as i18n from "../i18n";
// Pictures in a session (client-v2 会话里的图片): previews under messages
// and tool rows, the card of a generated image, and the viewer that
// fetches the display copy on demand. Viewer indexing, paging, source
// labels, paths, and empty state come from Core's SessionImageViewerView.

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type CSSProperties,
} from "react";
import type { AttachmentExecutor } from "../attachment-executor";
import { getCoreHost } from "../core/host";
import { renderText } from "../core/text";
import { ScreenTarget } from "../gen/remoteagent/core/v1/app_pb";
import {
  AttachmentItemState,
  type AttachmentDraftItemView,
  type DraftImageViewerView,
  type OutboxAttachmentSummary,
} from "../gen/remoteagent/core/v1/attachments_pb";
import { SessionImageLoadStatus } from "../gen/remoteagent/core/v1/relay_pipe_pb";
import {
  SessionImageSyncState,
  type SessionImageView,
  type SessionImageViewerView,
  type SessionViewerImageView,
} from "../gen/remoteagent/core/v1/session_view_pb";
import type { Text } from "../gen/remoteagent/core/v1/text_pb";
import { ImageFormat } from "../gen/remoteagent/v1/event_pb";
import { ChevronLeft, ChevronRight, X } from "../icons";
import { matchesFormat, mimeOf } from "../imageview";
import { errorText, type Remote } from "../remote";
import { saveBlobAsDownload } from "../shared-files";
import { Exp, GlassButton, useDialogFocus, useEscape } from "../ui";
import { useRowExpanded } from "./RowState";

export interface ImageAnchor {
  seq: bigint;
  imageIndex: number;
}

/** Opens the session image viewer anchored to an event image; provided by SessionScreenView. */
export const OpenImage = createContext<(anchor: ImageAnchor) => void>(
  () => undefined,
);

function bytesEqual(a: Uint8Array | undefined, b: Uint8Array | undefined): boolean {
  if (a === b) return true;
  if (!a || !b || a.byteLength !== b.byteLength) return false;
  for (let i = 0; i < a.byteLength; i++) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

function useStableBytes(bytes: Uint8Array | undefined): Uint8Array | undefined {
  const stableRef = useRef<Uint8Array | undefined>(undefined);
  if (!bytesEqual(stableRef.current, bytes)) {
    stableRef.current = bytes;
  }
  return stableRef.current;
}

/** A blob: URL for bytes, made while mounted and revoked after. Made in
 * an effect, not during render, so no URL outlives what shows it. Equal
 * byte slices across view refreshes reuse the same URL without flashing. */
export function useBlobUrl(
  bytes: Uint8Array | undefined,
  type: string,
): string | undefined {
  const stableBytes = useStableBytes(bytes);
  const [shown, setShown] = useState<{ bytes: Uint8Array; type: string; url: string }>();
  useEffect(() => {
    if (!stableBytes || !stableBytes.length || !type) return setShown(undefined);
    const u = URL.createObjectURL(
      new Blob([stableBytes as Uint8Array<ArrayBuffer>], { type }),
    );
    setShown({ bytes: stableBytes, type, url: u });
    return () => URL.revokeObjectURL(u);
  }, [stableBytes, type]);
  return shown && shown.bytes === stableBytes && shown.type === type ? shown.url : undefined;
}

/** The URL of a blob while mounted. */
export function useObjectUrl(blob: Blob | undefined): string | undefined {
  const [shown, setShown] = useState<{ blob: Blob; url: string }>();
  useEffect(() => {
    if (!blob) return setShown(undefined);
    const u = URL.createObjectURL(blob);
    setShown({ blob, url: u });
    return () => URL.revokeObjectURL(u);
  }, [blob]);
  return shown?.blob === blob ? shown?.url : undefined;
}

/** Resolves an opaque local attachment handle (source_ref/prepared_ref/thumb_ref) via AttachmentExecutor. */
export function useLocalAttachmentBlob(
  attachments: AttachmentExecutor | undefined,
  ref: string | undefined,
): Blob | undefined {
  const [blob, setBlob] = useState<Blob | undefined>(() => (ref ? attachments?.cachedBlob(ref) : undefined));
  useEffect(() => {
    if (!attachments || !ref) {
      setBlob(undefined);
      return;
    }
    let alive = true;
    let loaded = false;
    let loadedEpoch = attachments.blobClearEpoch;
    let inFlight = false;
    const loadFromStore = () => {
      if (inFlight) return;
      inFlight = true;
      const reqEpoch = attachments.blobClearEpoch;
      void attachments.ensureBlob(ref).then((resolved) => {
        inFlight = false;
        if (!alive) return;
        if (reqEpoch === attachments.blobClearEpoch) {
          loaded = true;
          loadedEpoch = reqEpoch;
          setBlob(resolved);
        } else {
          sync();
        }
      });
    };
    const sync = () => {
      const curEpoch = attachments.blobClearEpoch;
      const hit = attachments.cachedBlob(ref);
      if (hit) {
        loaded = true;
        loadedEpoch = curEpoch;
        if (alive) setBlob(hit);
        return;
      }
      // Do not re-fetch on LRU cache eviction while this component already holds the loaded Blob;
      // only reload after an explicit clear/release (clearEpoch change) or initial load.
      if (loaded && curEpoch === loadedEpoch) return;
      loaded = false;
      if (alive) setBlob(undefined);
      loadFromStore();
    };
    sync();
    const unsub = attachments.subscribeBlobs(sync);
    return () => {
      alive = false;
      unsub();
    };
  }, [attachments, ref]);
  return blob;
}

/** A view's embedded preview, if it is what it claims to be.
 * Validates format inside an effect (never during render) and only when bytes or format change. */
function usePreview(
  img: { preview: Uint8Array; previewFormat: ImageFormat } | undefined,
): string | undefined {
  const stablePreview = useStableBytes(img?.preview);
  const format = img?.previewFormat;
  const [shown, setShown] = useState<{ bytes: Uint8Array; format: ImageFormat; url: string }>();
  useEffect(() => {
    if (!stablePreview || !stablePreview.length || format === undefined) {
      setShown(undefined);
      return;
    }
    if (!matchesFormat(stablePreview, format)) {
      setShown(undefined);
      return;
    }
    const type = mimeOf(format);
    if (!type) {
      setShown(undefined);
      return;
    }
    const u = URL.createObjectURL(
      new Blob([stablePreview as Uint8Array<ArrayBuffer>], { type }),
    );
    setShown({ bytes: stablePreview, format, url: u });
    return () => URL.revokeObjectURL(u);
  }, [stablePreview, format]);
  return shown && shown.bytes === stablePreview && shown.format === format ? shown.url : undefined;
}

/** One preview, laid out at its own proportions before it loads. */
export function Pic({
  image: r,
  height = 88,
  number,
  badge,
  onOpen,
  className = "",
}: {
  image: SessionImageView;
  height?: number;
  number?: number;
  badge?: string;
  onOpen?: () => void;
  className?: string;
}) {
  const url = usePreview(r);
  const miss = r.syncState === SessionImageSyncState.NAME_ONLY || (!url && r.syncState !== SessionImageSyncState.SYNCED);
  const aspect = height
    ? (r.clampedAspectRatio || r.aspectRatio || 4 / 3)
    : (r.aspectRatio || 4 / 3);
  // Words in place of a picture need 120 to stand in.
  const style: CSSProperties = height
    ? previewGeometry(miss ? Math.max(aspect, 120 / height) : aspect, height)
    : { aspectRatio: String(aspect) };
  const name = r.displayName;
  if (miss)
    return (
      <button
        className={"pic miss " + className}
        style={style}
        onClick={onOpen}
        aria-label={i18n.t("image.unsynced")}
      >
        {i18n.t("image.unsynced")}{name && <code>{name}</code>}
      </button>
    );
  return (
    <button
      className={"pic " + className}
      style={style}
      onClick={onOpen}
      aria-label={name ? i18n.t("image.named", { name }) : i18n.t("image.title")}
    >
      {url && <img src={url} alt="" draggable={false} />}
      {number ? <span className="n">{number}</span> : null}
      {(badge ?? (r.syncState === SessionImageSyncState.PREVIEW_ONLY ? i18n.t("image.preview_only") : "")) && (
        <span className="badge">{badge ?? i18n.t("image.preview_only")}</span>
      )}
    </button>
  );
}

/** A row of previews: at most four, the rest folded into +N. */
export function ImageStrip({
  refs,
  seq = 0n,
  anchors,
  numbered,
  className = "",
  height,
}: {
  refs: readonly SessionImageView[];
  seq?: bigint;
  anchors?: readonly ImageAnchor[];
  numbered?: boolean;
  className?: string;
  height?: number;
}) {
  const open = useContext(OpenImage);
  if (!refs.length) return null;
  const shown = refs.slice(0, 4);
  const more = refs.length - shown.length;
  return (
    <span className={"pics " + className}>
      {shown.map((r, i) => {
        const anchor = anchors?.[i] ?? { seq, imageIndex: i };
        return (
          <span key={i} className="picwrap">
            <Pic
              image={r}
              height={height}
              number={numbered && r.cliIndex ? r.cliIndex : undefined}
              onOpen={() => open(anchor)}
            />
            {more > 0 && i === shown.length - 1 && (
              <button
                className="more"
                onClick={() => open(anchor)}
                aria-label={i18n.t("image.more", { count: more })}
              >
                +{more}
              </button>
            )}
          </span>
        );
      })}
    </span>
  );
}

/** An image the agent made: full width, with its rewritten prompt. */
export function GenCard({
  refs,
  seq = 0n,
  prompt,
  sourceLabel,
}: {
  refs: readonly SessionImageView[];
  seq?: bigint;
  prompt: string;
  sourceLabel?: Text;
}) {
  const open = useContext(OpenImage);
  const [shown, setShown] = useRowExpanded("image-prompt");
  const heading = renderText(sourceLabel);
  return (
    <>
      {refs.map((r, i) => {
        const anchor = { seq, imageIndex: i };
        const size = r.sizeText;
        return (
          <div key={i} className="gen-card">
            <Pic image={r} className="lg" height={0} onOpen={() => open(anchor)} />
            <div className="meta">
              <span>{heading}{size && ` · ${size}`}</span>
              {prompt && i === 0 && (
                <button
                  className="link"
                  onClick={() => setShown(!shown)}
                  aria-expanded={shown}
                >
                  {i18n.t("image.prompt")}<Exp up={shown} />
                </button>
              )}
            </div>
            {shown && i === 0 && <div className="gen-prompt">{prompt}</div>}
          </div>
        );
      })}
    </>
  );
}

type Load =
  | { kind: "idle" | "loading" }
  | { kind: "ok"; blob: Blob }
  | { kind: "note"; text: string; canRetry: boolean };

function noteState(caption: string, canRetry = false): Load {
  return { kind: "note", text: caption, canRetry };
}

/** Fetches the display copy of the picture shown, once per picture. */
const NOOP_SUB = () => () => {};
const NOOP_ONLINE = () => false;

function useDisplay(
  remote: Remote | undefined,
  sid: string,
  img: SessionViewerImageView | undefined,
  attempt: number,
  local?: AttachmentDraftItemView,
  localBlob?: Blob,
): Load {
  const host = remote ? getCoreHost(remote) : undefined;
  const subscribeConn = useCallback(
    (cb: () => void) => (host ? host.subscribe(ScreenTarget.CONNECTION, cb) : NOOP_SUB()),
    [host],
  );
  const getConnSnapshot = useCallback(
    () => (host ? host.viewConnection().connected : NOOP_ONLINE()),
    [host],
  );
  const isOnline = useSyncExternalStore(subscribeConn, getConnSnapshot);
  const [state, setState] = useState<Load>({ kind: "idle" });
  const localLoad = useMemo<Load | undefined>(() => {
    if (!local) return;
    if (localBlob) {
      return { kind: "ok", blob: localBlob };
    }
    return { kind: local.state === AttachmentItemState.FAILED ? "idle" : "loading" };
  }, [local, localBlob]);
  const imageId = img?.imageId ?? "";
  const hasDisplayCopy = !!img?.hasDisplayCopy;
  const unsyncedCopy = renderText(img?.unsyncedNote);
  useEffect(() => {
    if (local) return;
    if (!img) return;
    if (!hasDisplayCopy || !imageId) return setState(noteState(unsyncedCopy));
    if (!remote) return setState({ kind: "idle" });
    const cached = remote.cachedImage(sid, imageId);
    if (cached) return setState(cached);
    let alive = true;
    setState({ kind: "loading" });
    remote.getImage(sid, imageId).then(
      (res) => alive && setState(res),
      (e) => {
        if (!alive || !host || host.isClosed) return;
        const online = host.viewConnection().connected;
        void remote
          .reportImageOutcome(
            sid,
            imageId,
            SessionImageLoadStatus.ERROR,
            online ? "" : "offline",
            online ? errorText(e) : "",
          )
          .then((res) => alive && setState(res), () => {});
      },
    );
    return () => {
      alive = false;
    };
    // Offline, it waits for the connection and then fetches by itself.
  }, [remote, host, sid, local ? undefined : imageId, hasDisplayCopy, unsyncedCopy, attempt, isOnline]); // eslint-disable-line react-hooks/exhaustive-deps
  return localLoad ?? state;
}

/** The viewer: Core-driven session pictures (via SessionImageViewerView),
 * Core-driven draft pictures (via DraftImageViewerView), or a downloaded shared-file image. */
export function ImageViewer({
  remote,
  sid = "",
  viewer,
  wide,
  onNavigate,
  onClose,
  draftViewer,
  attachments,
  onDraftPause,
  onDraftResume,
  onDraftRetry,
  onDraftRemove,
  sharedFile,
}: {
  remote?: Remote;
  sid?: string;
  viewer?: SessionImageViewerView;
  wide: boolean;
  onNavigate?: (delta: number) => void;
  onClose: () => void;
  draftViewer?: DraftImageViewerView;
  attachments?: AttachmentExecutor;
  onDraftPause?: (itemId: string) => void;
  onDraftResume?: (itemId: string) => void;
  onDraftRetry?: (itemId: string) => void;
  onDraftRemove?: (itemId: string) => void;
  sharedFile?: { blob: Blob; name: string; path: string; sizeText: string };
}) {
  const [attempt, setAttempt] = useState(0);
  const [note, setNote] = useState("");
  const [zoom, setZoom] = useState(1);

  const local = draftViewer?.currentImage;
  const localBlob = useLocalAttachmentBlob(
    attachments,
    local ? local.preparedRef || local.sourceRef || local.thumbRef : undefined,
  );

  const img = !sharedFile && !draftViewer ? viewer?.currentImage : undefined;
  const hasPrev = draftViewer ? draftViewer.hasPrev : !!viewer?.hasPrev;
  const hasNext = draftViewer ? draftViewer.hasNext : !!viewer?.hasNext;
  const positionText = draftViewer
    ? renderText(draftViewer.positionText)
    : renderText(img?.positionText);
  const activeKey = sharedFile
    ? `sf:${sharedFile.name}`
    : draftViewer
      ? `draft:${draftViewer.currentIndex}:${local?.itemId ?? ""}`
      : `session:${viewer?.currentIndex ?? 0}`;

  useEffect(() => {
    setZoom(1);
    setNote("");
  }, [activeKey]);

  const fetched = useDisplay(remote, sid, img, attempt, local, localBlob);
  const load: Load = sharedFile
    ? { kind: "ok", blob: sharedFile.blob }
    : fetched;
  const full = useObjectUrl(load.kind === "ok" ? load.blob : undefined);
  const unavailable = !local && load.kind === "note" ? load : undefined;
  const status = unavailable?.text ?? "";
  const retryable = !!unavailable?.canRetry;
  const previewBytes = viewer?.open
    ? viewer.previews.find((p) => { return p.viewerIndex === viewer.currentIndex; })?.preview
    : undefined;
  const preview = usePreview(
    previewBytes?.length && img
      ? { preview: previewBytes, previewFormat: img.previewFormat }
      : undefined,
  );

  const step = (d: number) => {
    if (d < 0 && !hasPrev) return;
    if (d > 0 && !hasNext) return;
    setNote("");
    onNavigate?.(d);
  };

  useEscape(onClose);
  const box = useRef<HTMLDivElement>(null);
  useDialogFocus(box);
  const isSharedFile = Boolean(sharedFile);
  const stepRef = useRef(step);
  stepRef.current = step;
  useEffect(() => {
    if (isSharedFile) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "ArrowLeft") stepRef.current(-1);
      else if (e.key === "ArrowRight") stepRef.current(1);
    };
    addEventListener("keydown", onKey);
    return () => removeEventListener("keydown", onKey);
  }, [isSharedFile]);

  const name = sharedFile
    ? sharedFile.name
    : draftViewer
      ? ""
      : (img?.downloadName ?? "");
  const blob = load.kind === "ok" ? load.blob : undefined;
  const file = useMemo(
    () => (blob ? new File([blob], name, { type: blob.type }) : undefined),
    [blob, name],
  );
  const canSave = !!full && (sharedFile ? true : !!img?.canSaveOrShare);
  const canShareFile = useMemo(
    () =>
      !!file &&
      typeof navigator !== "undefined" &&
      typeof navigator.canShare === "function" &&
      navigator.canShare({ files: [file] }),
    [file],
  );
  const canShare = canSave && canShareFile;

  // Swipes: sideways to page (dispatched on pointerup/settle), down to close. Two fingers zoom.
  const touch = useRef<{ x: number; y: number; d?: number } | undefined>(undefined);

  if (!sharedFile && !draftViewer && (!viewer || viewer.totalCount === 0 || !img)) {
    const emptyText = renderText(viewer?.emptyText) || i18n.t("image.viewer_empty");
    return (
      <div
        className={wide ? "lightbox on-dark" : "viewer on-dark"}
        role="dialog"
        aria-modal="true"
        aria-label={i18n.t("image.view")}
        ref={box}
      >
        <div className={wide ? "lb-top" : "vbar"}>
          {!wide && (
            <GlassButton label={i18n.t("common.close")} onClick={onClose}>
              <X />
            </GlassButton>
          )}
          <span>{emptyText}</span>
          {wide ? (
            <GlassButton label={i18n.t("common.close")} onClick={onClose}>
              <X />
            </GlassButton>
          ) : (
            <span />
          )}
        </div>
        <div className="vimg">
          <div className="vnote">{emptyText}</div>
        </div>
      </div>
    );
  }
  if (draftViewer && (!local || draftViewer.totalCount === 0)) return null;

  const sourceLabel = draftViewer
    ? i18n.t("image.draft")
    : renderText(img?.sourceLabel);
  const save = () => {
    // Agent-sent files are always saved as application/octet-stream, never with the preview MIME.
    if (sharedFile) return saveBlobAsDownload(sharedFile.blob, sharedFile.name);
    if (!full) return;
    const a = document.createElement("a");
    a.href = full;
    a.download = name;
    a.click();
  };
  const share = async () => {
    if (!file) return;
    try {
      await navigator.share({ files: [file] });
    } catch (e) {
      if ((e as Error).name !== "AbortError")
        setNote(i18n.t("image.share_failed", { reason: errorText(e) }));
    }
  };
  const copy = async () => {
    if (!blob) return;
    try {
      // Clipboards take PNG; other formats are converted first.
      const png = blob.type === "image/png" ? blob : await toPng(blob);
      await navigator.clipboard.write([
        new ClipboardItem({ "image/png": png }),
      ]);
      setNote(i18n.t("common.copied"));
    } catch (e) {
      setNote(i18n.t("image.copy_failed", { reason: errorText(e) }));
    }
  };
  const draftActions = local && draftViewer && (
    <>
      {local.canPause && onDraftPause && (
        <button type="button" className="glass" onClick={() => onDraftPause(local.itemId)}>
          {i18n.t("attachment.pause_upload")}
        </button>
      )}
      {local.canResume && onDraftResume && (
        <button type="button" className="glass" onClick={() => onDraftResume(local.itemId)}>
          {i18n.t("attachment.resume_upload")}
        </button>
      )}
      {local.canRetry && onDraftRetry && (
        <button type="button" className="glass" onClick={() => onDraftRetry(local.itemId)}>
          {i18n.t("common.retry")}
        </button>
      )}
      {local.canRemove && onDraftRemove && (
        <button type="button" className="glass" onClick={() => onDraftRemove(local.itemId)}>
          {i18n.t("common.remove")}
        </button>
      )}
    </>
  );
  const picture = (
    <div
      className="vimg"
      onPointerDown={(e) => (touch.current = { x: e.clientX, y: e.clientY })}
      onPointerUp={(e) => {
        const pt = touch.current;
        touch.current = undefined;
        if (!pt || zoom > 1) return;
        const dx = e.clientX - pt.x;
        const dy = e.clientY - pt.y;
        if (!sharedFile && Math.abs(dx) > 60 && Math.abs(dx) > Math.abs(dy))
          step(dx < 0 ? 1 : -1);
        else if (!wide && dy > 90) onClose();
      }}
      onTouchMove={(e) => {
        if (e.touches.length !== 2) return;
        const d = Math.hypot(
          e.touches[0].clientX - e.touches[1].clientX,
          e.touches[0].clientY - e.touches[1].clientY,
        );
        const pt = touch.current ?? { x: 0, y: 0 };
        if (pt.d) setZoom((z) => Math.max(1, Math.min(4, (z * d) / pt.d!)));
        touch.current = { ...pt, d };
      }}
      onDoubleClick={() => setZoom((z) => (z > 1 ? 1 : 2))}
    >
      {(full || preview) && (
        <img
          src={full ?? preview}
          alt=""
          style={{ transform: `scale(${zoom})` }}
          draggable={false}
          className={full ? "" : "soft"}
        />
      )}
      {load.kind === "loading" && !local?.errorCaption && <span className="ring" aria-label={i18n.t("common.loading")} />}
      {status && (
        <button
          className="vnote"
          onClick={retryable ? () => setAttempt((a) => a + 1) : undefined}
          disabled={!retryable}
        >
          {status}
        </button>
      )}
    </div>
  );
  const metaTail = renderText(img?.metaText);
  const info = (() => {
    if (sharedFile) {
      return (
        <span>
          {sharedFile.name}
          {sharedFile.path && (
            <>
              {" · "}
              <code>{sharedFile.path}</code>
            </>
          )}
          {" · "}
          {sharedFile.sizeText}
        </span>
      );
    }
    if (local && draftViewer) {
      return (
        <>
          <b>{renderText(draftViewer.positionA11y) || renderText(local.positionA11y)}</b>
          {local.displayName && <div>{local.displayName}</div>}
          <div>
            {renderText(local.errorCaption) || renderText(local.statusText) || i18n.t("image.draft")}
          </div>
        </>
      );
    }
    return (
      <>
        {sourceLabel}
        {img?.displayPath && (
          <>
            {" · "}
            <code>{img.displayPath}</code>
          </>
        )}
        {metaTail && (
          <>
            {" · "}
            {metaTail}
          </>
        )}
      </>
    );
  })();
  // Dark in both themes, its buttons dark glass (design-system §2, §4).
  if (wide)
    return (
      <div
        className="lightbox on-dark"
        role="dialog"
        aria-modal="true"
        aria-label={i18n.t("image.view")}
        ref={box}
      >
        <div className="lb-top">
          <span>
            {sharedFile ? sharedFile.name : `${positionText} · ${sourceLabel}`}
          </span>
          <GlassButton label={i18n.t("common.close")} onClick={onClose}>
            <X />
          </GlassButton>
        </div>
        <div className="lb-mid">
          {!sharedFile && (
            <GlassButton label={i18n.t("image.previous")} onClick={() => step(-1)} disabled={!hasPrev}>
              <ChevronLeft />
            </GlassButton>
          )}
          <div className="lb-img">{picture}</div>
          {!sharedFile && (
            <GlassButton label={i18n.t("image.next")} onClick={() => step(1)} disabled={!hasNext}>
              <ChevronRight />
            </GlassButton>
          )}
        </div>
        <div className="lb-foot">
          <span className="lb-info">{info}</span>
          {note && <span className="lb-note">{note}</span>}
          {draftViewer ? draftActions : <>
            <button className="glass" onClick={save} disabled={!canSave}>
              {i18n.t("common.save")}
            </button>
            <button
              className="glass"
              onClick={() => void copy()}
              disabled={!blob || typeof ClipboardItem === "undefined"}
            >
              {i18n.t("common.copy")}
            </button>
            <button className="glass" onClick={onClose}>{i18n.t("image.back_message")}</button>
          </>}
        </div>
      </div>
    );
  return (
    <div
      className="viewer on-dark"
      role="dialog"
      aria-modal="true"
      aria-label={i18n.t("image.view")}
      ref={box}
    >
      <div className="vbar">
        <GlassButton label={i18n.t("common.close")} onClick={onClose}>
          <X />
        </GlassButton>
        <b>
          {sharedFile ? sharedFile.name : positionText}
        </b>
        <span />
      </div>
      {picture}
      <div className="vinfo">
        {sharedFile && (
          <div>
            <b>{sharedFile.name}</b>
            {sharedFile.path && <code>{sharedFile.path}</code>}
            <div>{sharedFile.sizeText}</div>
          </div>
        )}
        {!sharedFile && local && info}
        {!sharedFile && !local && img && (
          <div>
            <b>{sourceLabel}</b>
            {img.displayPath && <code>{img.displayPath}</code>}
            {metaTail && <div>{metaTail}</div>}
            {img.revisedPrompt && <div className="vprompt">{img.revisedPrompt}</div>}
          </div>
        )}
        {note && <div>{note}</div>}
      </div>
      <div className="vact">
        {draftViewer ? draftActions : <>
          <button className="glass" onClick={save} disabled={!canSave}>
            {i18n.t("common.save")}
          </button>
          {canShare && <button className="glass" onClick={() => void share()}>{i18n.t("image.share")}</button>}
          <button className="glass" onClick={onClose}>{i18n.t("image.back_message")}</button>
        </>}
      </div>
    </div>
  );
}

/** Draft and message pictures use the same zooming, paging and dialog. Only
 * their source/available actions differ; drafts never fetch a server image. */
export function DraftImageViewer({
  viewer,
  attachments,
  onNavigate,
  onPause,
  onResume,
  onRetry,
  onRemove,
  onClose,
}: {
  viewer: DraftImageViewerView;
  attachments?: AttachmentExecutor;
  onNavigate?: (delta: number) => void;
  onPause?: (itemId: string) => void;
  onResume?: (itemId: string) => void;
  onRetry?: (itemId: string) => void;
  onRemove?: (itemId: string) => void;
  onClose: () => void;
}) {
  return (
    <ImageViewer
      wide={matchMedia("(min-width: 900px)").matches}
      draftViewer={viewer}
      attachments={attachments}
      onNavigate={onNavigate}
      onDraftPause={onPause}
      onDraftResume={onResume}
      onDraftRetry={onRetry}
      onDraftRemove={onRemove}
      onClose={onClose}
    />
  );
}

async function toPng(blob: Blob): Promise<Blob> {
  const bmp = await createImageBitmap(blob);
  const c = document.createElement("canvas");
  c.width = bmp.width;
  c.height = bmp.height;
  c.getContext("2d")!.drawImage(bmp, 0, 0);
  bmp.close();
  return new Promise((res, rej) =>
    c.toBlob((b) => (b ? res(b) : rej(new Error(i18n.t("image.convert_failed")))), "image/png"),
  );
}

/** A picture's box in a row: its own proportions at the height of the row, 180 wide at most. */
export function previewGeometry(aspect: number, height = 88): { width: number; aspectRatio: string } {
  const width = Math.min(180, Math.round(height * Math.min(2.5, Math.max(0.4, aspect))));
  return { width, aspectRatio: `${width} / ${height}` };
}

/** The images of a message on its way, from this device's copies: the row
 * the chat will show once the CLI has it. */
export function PendingImages({
  images,
  attachments,
}: {
  images: readonly OutboxAttachmentSummary[];
  attachments?: AttachmentExecutor;
}) {
  if (!images.length) return null;
  const shown = images.slice(0, 4);
  const more = images.length - shown.length;
  return (
    <span className="pics" role="img" aria-label={i18n.t("image.count", { count: images.length })}>
      {shown.map((it, i) => (
        <span key={it.itemId} className="picwrap">
          <PendingPic image={it} attachments={attachments} />
          {more > 0 && i === shown.length - 1 && <span className="more">+{more}</span>}
        </span>
      ))}
    </span>
  );
}

function PendingPic({ image, attachments }: { image: OutboxAttachmentSummary; attachments?: AttachmentExecutor }) {
  const url = useObjectUrl(useLocalAttachmentBlob(attachments, image.thumbRef));
  return (
    <span className="pic" style={previewGeometry(image.clampedAspectRatio || 4 / 3)}>
      {url && <img src={url} alt="" draggable={false} />}
    </span>
  );
}
