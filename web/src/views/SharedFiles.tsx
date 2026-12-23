import {
  createContext,
  useContext,
  useEffect,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent as ReactMouseEvent,
  type PointerEvent as ReactPointerEvent,
  type ReactElement,
} from "react";
import { getCoreHost } from "../core/host";
import { renderText } from "../core/text";
import {
  SharedFileCardStatus,
  SharedFileKind,
  SharedFileMenuAction,
  SharedFilePrimaryAction,
  SharedFileWebPreviewKind,
  type SessionSharedFileItem,
  type SharedFileMenuItemView,
} from "../gen/remoteagent/core/v1/session_view_pb";
import * as i18n from "../i18n";
import {
  ArrowDown,
  DownloadIcon,
  FileArchiveIcon,
  FileIcon,
  FileTextIcon,
  ImageIcon,
  MusicIcon,
  PlayIcon,
  ShareIcon,
  TrashIcon,
  VideoIcon,
  X,
} from "../icons";
import { errorText, type Remote } from "../remote";
import { saveBlobAsDownload } from "../shared-files";
import { GlassButton, Sheet, useDialogFocus, useEscape, useWide } from "../ui";
import { ImageViewer, useObjectUrl } from "./Images";

export interface SharedFilePreviewTarget {
  file: SessionSharedFileItem;
  blob: Blob;
  kind: SharedFileWebPreviewKind;
  previewBlob: Blob;
}

export interface SharedFileViewContextValue {
  openFile: (file: SessionSharedFileItem, blob: Blob) => void;
  onToast: (msg: string) => void;
}

export const SharedFileViewContext = createContext<SharedFileViewContextValue>({
  openFile: () => undefined,
  onToast: () => undefined,
});

function useLocalBlob(
  remote: Remote | undefined,
  sessionId: string,
  file: SessionSharedFileItem,
): Blob | undefined {
  const executor = remote ? getCoreHost(remote).sharedFiles : undefined;
  const isDownloaded = file.status === SharedFileCardStatus.DOWNLOADED;
  const [blob, setBlob] = useState<Blob | undefined>(() =>
    executor && isDownloaded ? executor.cachedBlob(sessionId, file.fileId) : undefined,
  );
  useEffect(() => {
    if (!executor || !isDownloaded) {
      setBlob(undefined);
      return;
    }
    let alive = true;
    let loaded = false;
    let loadedEpoch = executor.blobClearEpoch;
    let inFlight = false;
    const load = () => {
      if (inFlight) return;
      inFlight = true;
      const reqEpoch = executor.blobClearEpoch;
      void executor.ensureBlob(sessionId, file.fileId, { reportMissing: true }).then((resolved) => {
        inFlight = false;
        if (!alive) return;
        if (reqEpoch === executor.blobClearEpoch) {
          loaded = true;
          loadedEpoch = reqEpoch;
          setBlob(resolved);
        } else {
          sync();
        }
      });
    };
    const sync = () => {
      const curEpoch = executor.blobClearEpoch;
      const hit = executor.cachedBlob(sessionId, file.fileId);
      if (hit) {
        loaded = true;
        loadedEpoch = curEpoch;
        if (alive) setBlob(hit);
        return;
      }
      // Retain mounted card's loaded blob across LRU cache evictions; only reload/clear when deleted/cleared.
      if (loaded && curEpoch === loadedEpoch) return;
      loaded = false;
      if (alive) setBlob(undefined);
      load();
    };
    sync();
    const unsub = executor.subscribeBlobs(sync);
    return () => {
      alive = false;
      unsub();
    };
  }, [executor, isDownloaded, sessionId, file.fileId]);
  return blob;
}

function useLocalMediaThumb(
  remote: Remote | undefined,
  sessionId: string,
  file: SessionSharedFileItem,
  blob?: Blob,
): string | undefined {
  const [thumbUrl, setThumbUrl] = useState<string | undefined>(undefined);

  useEffect(() => {
    if (
      !blob ||
      file.status !== SharedFileCardStatus.DOWNLOADED ||
      file.webPreviewKind === SharedFileWebPreviewKind.UNSPECIFIED ||
      !file.webPreviewMime
    ) {
      setThumbUrl(undefined);
      return;
    }
    const previewBlob = new Blob([blob], { type: file.webPreviewMime });
    let alive = true;
    const activeUrls = new Set<string>();
    const createTrackedUrl = (b: Blob) => {
      const u = URL.createObjectURL(b);
      activeUrls.add(u);
      return u;
    };
    const revokeTrackedUrl = (u: string) => {
      if (activeUrls.delete(u)) URL.revokeObjectURL(u);
    };
    const cleanups: Array<() => void> = [];
    const reportDuration = (durationSec: number | undefined) => {
      if (remote && !remote.isDisposed && file.hasMediaDuration && durationSec !== undefined && Number.isFinite(durationSec) && durationSec > 0) {
        getCoreHost(remote).sharedFileDurationProbed(sessionId, file.fileId, durationSec * 1000);
      }
    };

    if (file.webPreviewKind === SharedFileWebPreviewKind.IMAGE) {
      const url = createTrackedUrl(previewBlob);
      setThumbUrl(url);
    } else if (file.webPreviewKind === SharedFileWebPreviewKind.VIDEO) {
      const videoUrl = createTrackedUrl(previewBlob);
      const video = document.createElement("video");
      video.preload = "auto";
      video.muted = true;
      video.playsInline = true;
      let captured = false;
      let fallbackTimer: ReturnType<typeof setTimeout> | undefined;
      const releaseVideo = () => {
        if (fallbackTimer !== undefined) {
          clearTimeout(fallbackTimer);
          fallbackTimer = undefined;
        }
        video.onloadeddata = null;
        video.onseeked = null;
        video.onerror = null;
        video.removeAttribute("src");
        try { video.load(); } catch { /* ignore */ }
        revokeTrackedUrl(videoUrl);
      };
      cleanups.push(releaseVideo);
      const captureFrame = () => {
        if (captured || !alive) {
          releaseVideo();
          return;
        }
        captured = true;
        if (fallbackTimer !== undefined) {
          clearTimeout(fallbackTimer);
          fallbackTimer = undefined;
        }
        const durationSec = Number.isFinite(video.duration) && video.duration > 0 ? video.duration : undefined;
        reportDuration(durationSec);
        let drew = false;
        try {
          if (video.videoWidth > 0 && video.videoHeight > 0) {
            const canvas = document.createElement("canvas");
            canvas.width = 88;
            canvas.height = 88;
            const ctx = canvas.getContext("2d");
            if (ctx) {
              const scale = Math.max(88 / video.videoWidth, 88 / video.videoHeight);
              const w = video.videoWidth * scale;
              const h = video.videoHeight * scale;
              ctx.drawImage(video, (88 - w) / 2, (88 - h) / 2, w, h);
              drew = true;
              releaseVideo();
              canvas.toBlob(
                (thumbBlob) => {
                  if (!alive) return;
                  if (thumbBlob) {
                    const url = createTrackedUrl(thumbBlob);
                    setThumbUrl(url);
                  } else {
                    setThumbUrl(undefined);
                  }
                },
                "image/jpeg",
                0.85,
              );
            }
          }
        } catch {
          drew = false;
        }
        if (!drew) {
          releaseVideo();
          if (alive) setThumbUrl(undefined);
        }
      };
      video.onloadeddata = () => {
        if (!alive) {
          releaseVideo();
          return;
        }
        const seekTo = Number.isFinite(video.duration) && video.duration > 0 ? Math.min(0.25, video.duration / 2) : 0;
        if (seekTo > 0) {
          video.onseeked = captureFrame;
          video.currentTime = seekTo;
          fallbackTimer = setTimeout(captureFrame, 450);
        } else {
          captureFrame();
        }
      };
      video.onerror = releaseVideo;
      video.src = videoUrl;
    } else if (file.webPreviewKind === SharedFileWebPreviewKind.AUDIO) {
      setThumbUrl(undefined);
      const audioUrl = createTrackedUrl(previewBlob);
      const audio = document.createElement("audio");
      audio.preload = "metadata";
      const releaseAudio = () => {
        audio.onloadedmetadata = null;
        audio.onerror = null;
        audio.removeAttribute("src");
        try { audio.load(); } catch { /* ignore */ }
        revokeTrackedUrl(audioUrl);
      };
      cleanups.push(releaseAudio);
      audio.onloadedmetadata = () => {
        const durationSec = Number.isFinite(audio.duration) && audio.duration > 0 ? audio.duration : undefined;
        releaseAudio();
        if (alive) reportDuration(durationSec);
      };
      audio.onerror = releaseAudio;
      audio.src = audioUrl;
    }

    return () => {
      alive = false;
      for (const fn of cleanups) fn();
      for (const u of [...activeUrls]) revokeTrackedUrl(u);
    };
  }, [remote, sessionId, file.fileId, file.status, file.webPreviewKind, file.webPreviewMime, file.hasMediaDuration, blob]);

  return thumbUrl;
}

function tileAppearance(kind: SharedFileKind): { cls: string; icon: ReactElement } {
  switch (kind) {
    case SharedFileKind.VIDEO:
      return { cls: "v", icon: <VideoIcon /> };
    case SharedFileKind.IMAGE:
      return { cls: "p", icon: <ImageIcon /> };
    case SharedFileKind.AUDIO:
      return { cls: "d", icon: <MusicIcon /> };
    case SharedFileKind.ARCHIVE:
      return { cls: "z", icon: <FileArchiveIcon /> };
    case SharedFileKind.PDF:
    case SharedFileKind.DOC:
      return { cls: "d", icon: <FileTextIcon /> };
    default:
      return { cls: "d", icon: <FileIcon /> };
  }
}

function cardClass(status: SharedFileCardStatus): string {
  if (status === SharedFileCardStatus.FAILED) return "sf-fc sf-fail";
  if (status === SharedFileCardStatus.OFFLINE) return "sf-fc sf-off";
  if (status === SharedFileCardStatus.CLEANED) return "sf-fc sf-gone";
  return "sf-fc";
}

function CardVisuals({
  file,
  thumbUrl,
  caption,
}: {
  file: SessionSharedFileItem;
  thumbUrl?: string;
  caption: string;
}) {
  const nameHead = file.nameHead || file.displayName;
  const nameTail = file.nameTail;
  const { cls, icon } = tileAppearance(file.kind);
  const showThumb = file.status === SharedFileCardStatus.DOWNLOADED && !!thumbUrl;
  const isVideo = file.kind === SharedFileKind.VIDEO;
  const ringDash = `${Math.max(2, file.progress * 81.68).toFixed(1)} 82`;
  const primaryLabel = renderText(file.primaryLabel);

  return (
    <>
      {showThumb ? (
        <span className={"sf-tile thumb" + (isVideo ? " video" : "")}>
          <img src={thumbUrl} draggable={false} aria-hidden />
          {isVideo && <PlayIcon />}
        </span>
      ) : (
        <span className={"sf-tile " + cls}>{icon}</span>
      )}
      <div className="sf-fi">
        <div className="sf-fn">
          <span>{nameHead}</span>
          {nameTail && <span>{nameTail}</span>}
        </div>
        <div className="sf-fs">{caption}</div>
      </div>
      {(file.status === SharedFileCardStatus.AVAILABLE || file.status === SharedFileCardStatus.OFFLINE) && (
        <span className="sf-act" aria-hidden>
          <ArrowDown />
        </span>
      )}
      {(file.status === SharedFileCardStatus.DOWNLOADING || file.status === SharedFileCardStatus.PAUSED) && (
        <span className="sf-ring" aria-hidden>
          <svg viewBox="0 0 30 30">
            <circle className="t" cx="15" cy="15" r="13" />
            <circle className="p" cx="15" cy="15" r="13" strokeDasharray={ringDash} />
          </svg>
          {file.status === SharedFileCardStatus.DOWNLOADING ? <i /> : <PlayIcon className="sf-ring-play" />}
        </span>
      )}
      {(file.status === SharedFileCardStatus.DOWNLOADED || file.status === SharedFileCardStatus.FAILED) && primaryLabel && (
        <span className="sf-pill">{primaryLabel}</span>
      )}
    </>
  );
}

interface MenuItemSpec {
  id: number;
  label: string;
  icon?: ReactElement;
  red: boolean;
  disabled: boolean;
  disabledReason?: string;
  group: number;
  onClick: () => void;
}

function menuIconFor(action: SharedFileMenuAction): ReactElement | undefined {
  switch (action) {
    case SharedFileMenuAction.DOWNLOAD:
    case SharedFileMenuAction.SAVE:
      return <DownloadIcon />;
    case SharedFileMenuAction.SHARE:
      return <ShareIcon />;
    case SharedFileMenuAction.DELETE_LOCAL:
      return <TrashIcon />;
    default:
      return undefined;
  }
}

function overlayCoordinates(cardRect: DOMRect, itemCount: number): { top: number; left: number } {
  const estHeight = 140 + itemCount * 44;
  const maxTop = Math.max(16, window.innerHeight - estHeight - 16);
  const top = Math.min(Math.max(16, cardRect.top), maxTop);
  const left = Math.min(Math.max(16, cardRect.left), Math.max(16, window.innerWidth - cardRect.width - 16));
  return { top, left };
}

function menuSeparatorFlags(items: MenuItemSpec[], idx: number): { showGap: boolean; noSep: boolean } {
  const item = items[idx];
  const prevGroup = idx ? items[idx - 1].group : item.group;
  const nextGroup = idx + 1 === items.length ? item.group : items[idx + 1].group;
  return {
    showGap: Boolean(idx) && item.group !== prevGroup,
    noSep: idx === items.length - 1 || nextGroup !== item.group,
  };
}

function PhoneContextOverlay({
  file,
  thumbUrl,
  sub,
  fullPath,
  sourceCaption,
  cardRect,
  items,
  onClose,
}: {
  file: SessionSharedFileItem;
  thumbUrl?: string;
  sub: string;
  fullPath: string;
  sourceCaption: string;
  cardRect: DOMRect;
  items: MenuItemSpec[];
  onClose: () => void;
}) {
  useEscape(onClose);
  const rootRef = useRef<HTMLDivElement>(null);
  useDialogFocus(rootRef);
  const { top, left } = overlayCoordinates(cardRect, items.length);
  const overlayDialogProps = {
    role: "dialog" as const,
    "aria-modal": true,
    "aria-label": i18n.t("shared_file.menu_a11y_label"),
  };

  return (
    <div className="sf-ctx-overlay" ref={rootRef} {...overlayDialogProps}>
      <div className="sf-blur" onClick={onClose} />
      <div className="sf-ctx" style={{ top, left }}>
        <div className={cardClass(file.status)} onClick={onClose}>
          <CardVisuals file={file} thumbUrl={thumbUrl} caption={sub} />
        </div>
        <div className="sf-menu" role="menu">
          <div className="sf-mh">
            <div>{fullPath}</div>
            {sourceCaption && <small>{sourceCaption}</small>}
            {file.subtitleIsError && <small className="sf-mh-err">{sub}</small>}
          </div>
          {items.map((item, idx) => {
            const { showGap, noSep } = menuSeparatorFlags(items, idx);
            return (
              <div key={item.id}>
                {showGap && <div className="sf-mgap" />}
                <button
                  type="button"
                  role="menuitem"
                  disabled={item.disabled}
                  title={item.disabledReason}
                  className={"sf-mi" + (item.red ? " red" : "") + (noSep ? " no-sep" : "")}
                  onClick={() => {
                    if (item.disabled) return;
                    onClose();
                    item.onClick();
                  }}
                >
                  <span>{item.label}</span>
                  {item.icon}
                </button>
              </div>
            );
          })}
        </div>
      </div>
    </div>
  );
}

function canSystemShareBlob(blob: Blob, displayName: string, previewMime: string): boolean {
  if (typeof navigator === "undefined" || typeof navigator.canShare !== "function") return false;
  try {
    const f = new File([blob], displayName || "file", {
      type: previewMime || "application/octet-stream",
    });
    return navigator.canShare({ files: [f] });
  } catch {
    return false;
  }
}

async function systemShareBlob(
  blob: Blob,
  displayName: string,
  previewMime: string,
  onToast: (msg: string) => void,
) {
  try {
    const f = new File([blob], displayName || "file", {
      type: previewMime || "application/octet-stream",
    });
    await navigator.share({ files: [f] });
  } catch (e) {
    if ((e as Error).name !== "AbortError") {
      onToast(i18n.t("shared_file.toast_share_failed", { reason: errorText(e) }));
    }
  }
}

/** A single agent-shared file card rendered from Core's SessionSharedFileItem. */
export function SharedFileCard({
  remote,
  sessionId,
  file,
}: {
  remote?: Remote;
  sessionId: string;
  file: SessionSharedFileItem;
}) {
  const blob = useLocalBlob(remote, sessionId, file);
  const thumbUrl = useLocalMediaThumb(remote, sessionId, file, blob);
  const { openFile, onToast } = useContext(SharedFileViewContext);
  const wide = useWide();

  const suppressNextClick = useRef(false);
  const cardRef = useRef(null as HTMLDivElement | null);
  const longPressTimer = useRef(undefined as ReturnType<typeof setTimeout> | undefined);
  const pressOrigin = useRef(undefined as { x: number; y: number } | undefined);
  const [menuState, setMenuState] = useState(undefined as { rect: DOMRect } | undefined);

  useEffect(() => {
    return () => clearTimeout(longPressTimer.current);
  }, []);

  const displayName = file.displayName;
  const subtitle = renderText(file.subtitle);
  const fullPath = file.displayPath || displayName;
  const sourceCaption = renderText(file.sourceCaption);
  const a11yLabel = renderText(file.a11yLabel) || displayName;
  const canShare =
    file.status === SharedFileCardStatus.DOWNLOADED && blob
      ? canSystemShareBlob(blob, displayName, file.webPreviewMime)
      : false;

  const runMenuAction = (action: SharedFileMenuAction) => {
    if (!remote) return;
    const host = getCoreHost(remote);
    switch (action) {
      case SharedFileMenuAction.DOWNLOAD:
      case SharedFileMenuAction.RESUME:
      case SharedFileMenuAction.RETRY:
        host.sharedFileStartDownload(sessionId, file.fileId, true);
        break;
      case SharedFileMenuAction.PAUSE:
        host.sharedFilePauseDownload(sessionId, file.fileId);
        break;
      case SharedFileMenuAction.CANCEL_DOWNLOAD:
        host.sharedFileCancelDownload(sessionId, file.fileId);
        break;
      case SharedFileMenuAction.SAVE:
        if (blob) saveBlobAsDownload(blob, displayName);
        else void host.sharedFiles.ensureBlob(sessionId, file.fileId, { reportMissing: true }).then((b) => {
          if (b) saveBlobAsDownload(b, displayName);
        });
        break;
      case SharedFileMenuAction.SHARE:
        if (blob) void systemShareBlob(blob, displayName, file.webPreviewMime, onToast);
        else void host.sharedFiles.ensureBlob(sessionId, file.fileId, { reportMissing: true }).then((b) => {
          if (b) void systemShareBlob(b, displayName, file.webPreviewMime, onToast);
        });
        break;
      case SharedFileMenuAction.DELETE_LOCAL:
        host.sharedFileDeleteLocal(sessionId, file.fileId);
        break;
      default:
        break;
    }
  };

  const menuItems: MenuItemSpec[] = [];
  let group = 0;
  for (const m of file.menuItems as readonly SharedFileMenuItemView[]) {
    if (
      m.action === SharedFileMenuAction.SAVE_TO_ALBUM ||
      m.action === SharedFileMenuAction.OPEN_WITH ||
      (m.action === SharedFileMenuAction.SHARE && !canShare)
    ) {
      continue;
    }
    if (m.separated && menuItems.length > 0) group++;
    menuItems.push({
      id: m.action,
      label: renderText(m.label),
      icon: menuIconFor(m.action),
      red: m.destructive,
      disabled: !m.enabled,
      disabledReason: renderText(m.disabledReason) || undefined,
      group,
      onClick: () => runMenuAction(m.action),
    });
  }

  const interactive =
    file.primaryEnabled && file.primaryAction !== SharedFilePrimaryAction.UNSPECIFIED;

  const handlePrimaryAction = () => {
    if (suppressNextClick.current) {
      suppressNextClick.current = false;
      return;
    }
    if (!interactive || !remote) return;
    const host = getCoreHost(remote);
    switch (file.primaryAction) {
      case SharedFilePrimaryAction.DOWNLOAD:
      case SharedFilePrimaryAction.RESUME:
      case SharedFilePrimaryAction.RETRY:
        host.sharedFileStartDownload(sessionId, file.fileId, true);
        break;
      case SharedFilePrimaryAction.PAUSE:
        host.sharedFilePauseDownload(sessionId, file.fileId);
        break;
      case SharedFilePrimaryAction.OPEN:
        if (blob) openFile(file, blob);
        else void host.sharedFiles.ensureBlob(sessionId, file.fileId, { reportMissing: true }).then((b) => {
          if (b) openFile(file, b);
        });
        break;
      default:
        break;
    }
  };

  const openMenuAtCard = () => {
    const rect = cardRef.current?.getBoundingClientRect();
    if (rect) setMenuState({ rect });
  };

  const onPointerDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (e.pointerType === "mouse" && e.button !== 0) return;
    suppressNextClick.current = false;
    pressOrigin.current = { x: e.clientX, y: e.clientY };
    clearTimeout(longPressTimer.current);
    longPressTimer.current = setTimeout(() => {
      suppressNextClick.current = true;
      openMenuAtCard();
    }, 480);
  };

  const onPointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const origin = pressOrigin.current;
    if (!origin) return;
    if (Math.hypot(e.clientX - origin.x, e.clientY - origin.y) > 8) {
      clearTimeout(longPressTimer.current);
      pressOrigin.current = undefined;
    }
  };

  const clearLongPress = () => {
    clearTimeout(longPressTimer.current);
    pressOrigin.current = undefined;
  };

  const onContextMenu = (e: ReactMouseEvent<HTMLDivElement>) => {
    e.preventDefault();
    clearLongPress();
    openMenuAtCard();
  };

  const onKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    if (e.key === "Enter" || e.key === " ") {
      e.preventDefault();
      handlePrimaryAction();
    } else if (e.key === "ContextMenu" || (e.shiftKey && e.key === "F10")) {
      e.preventDefault();
      openMenuAtCard();
    }
  };

  const menuGroups: MenuItemSpec[][] = [];
  for (const item of menuItems) {
    if (!menuGroups.length || menuGroups[menuGroups.length - 1][0].group !== item.group) {
      menuGroups.push([item]);
    } else {
      menuGroups[menuGroups.length - 1].push(item);
    }
  }

  return (
    <>
      <div
        ref={cardRef}
        role="button"
        tabIndex={0}
        aria-disabled={interactive ? undefined : true}
        aria-label={a11yLabel}
        className={cardClass(file.status)}
        onClick={handlePrimaryAction}
        onKeyDown={onKeyDown}
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={clearLongPress}
        onPointerCancel={clearLongPress}
        onContextMenu={onContextMenu}
      >
        <CardVisuals file={file} thumbUrl={thumbUrl} caption={subtitle} />
      </div>

      {menuState && !wide && (
        <PhoneContextOverlay
          file={file}
          thumbUrl={thumbUrl}
          sub={subtitle}
          fullPath={fullPath}
          sourceCaption={sourceCaption}
          cardRect={menuState.rect}
          items={menuItems}
          onClose={() => setMenuState(undefined)}
        />
      )}

      {menuState && wide && (
        <Sheet anchor={cardRef} onClose={() => setMenuState(undefined)} className="menu">
          <div className="menu-info">
            <span className="mono sf-wide-path">{fullPath}</span>
            {sourceCaption && <span>{sourceCaption}</span>}
            {file.subtitleIsError && <span className="red">{subtitle}</span>}
          </div>
          {menuGroups.map((grp, g) => (
            <div className="list" role="menu" key={g}>
              {grp.map((item) => (
                <button
                  key={item.id}
                  type="button"
                  role="menuitem"
                  disabled={item.disabled}
                  title={item.disabledReason}
                  className={"mi" + (item.red ? " danger" : "")}
                  onClick={() => {
                    if (item.disabled) return;
                    setMenuState(undefined);
                    item.onClick();
                  }}
                >
                  <div className="mt">{item.label}</div>
                </button>
              ))}
            </div>
          ))}
        </Sheet>
      )}
    </>
  );
}

/** Renders the stack of shared-file cards in place of the send_file tool call row. */
export function SharedFileCards({
  remote,
  sessionId,
  files,
}: {
  remote?: Remote;
  sessionId: string;
  files: readonly SessionSharedFileItem[];
}) {
  return (
    <div className="sf-files">
      {files.map((f) => (
        <SharedFileCard
          key={f.fileId}
          remote={remote}
          sessionId={sessionId}
          file={f}
        />
      ))}
    </div>
  );
}

/** Session-scoped overlay hosting image viewer or audio/video player for opened shared files. */
export function SharedFilePreviewOverlay({
  remote,
  sessionId,
  wide,
  target,
  onClose,
}: {
  remote: Remote;
  sessionId: string;
  wide: boolean;
  target: SharedFilePreviewTarget;
  onClose: () => void;
}) {
  const mediaUrl = useObjectUrl(target.kind === SharedFileWebPreviewKind.IMAGE ? undefined : target.previewBlob);
  const boxRef = useRef<HTMLDivElement>(null);
  useEscape(onClose);
  useDialogFocus(boxRef);

  const safeName = target.file.displayName;
  const pathText = target.file.displayPath || safeName;
  const sizeText = renderText(target.file.sizeText);

  if (target.kind === SharedFileWebPreviewKind.IMAGE) {
    return (
      <ImageViewer
        remote={remote}
        sid={sessionId}
        wide={wide}
        onClose={onClose}
        sharedFile={{
          blob: target.previewBlob,
          name: safeName,
          path: pathText,
          sizeText,
        }}
      />
    );
  }

  const dialogProps = {
    role: "dialog" as const,
    "aria-modal": true,
    "aria-label": safeName,
  };
  const media = (
    <>
      {target.kind === SharedFileWebPreviewKind.VIDEO && mediaUrl && (
        <video className="sf-media-video" src={mediaUrl} controls autoPlay playsInline />
      )}
      {target.kind === SharedFileWebPreviewKind.AUDIO && mediaUrl && (
        <div className="sf-media-audio-wrap">
          <MusicIcon />
          <b>{safeName}</b>
          <audio className="sf-media-audio" src={mediaUrl} controls autoPlay />
        </div>
      )}
    </>
  );

  if (wide) {
    return (
      <div className="lightbox on-dark" ref={boxRef} {...dialogProps}>
        <div className="lb-top">
          <span>{safeName}</span>
          <GlassButton label={i18n.t("shared_file.preview_close")} onClick={onClose}>
            <X />
          </GlassButton>
        </div>
        <div className="lb-mid sf-media-mid">{media}</div>
        <div className="lb-foot">
          <span className="lb-info">
            {safeName} · <code>{pathText}</code> · {sizeText}
          </span>
          <button className="glass" onClick={() => saveBlobAsDownload(target.blob, safeName)}>
            {i18n.t("shared_file.menu_save_to_device")}
          </button>
          <button className="glass" onClick={onClose}>
            {i18n.t("shared_file.preview_close")}
          </button>
        </div>
      </div>
    );
  }

  return (
    <div className="viewer on-dark" ref={boxRef} {...dialogProps}>
      <div className="vbar">
        <GlassButton label={i18n.t("shared_file.preview_close")} onClick={onClose}>
          <X />
        </GlassButton>
        <b>{safeName}</b>
        <span />
      </div>
      <div className="vimg sf-media-mid">{media}</div>
      <div className="vinfo">
        <b>{safeName}</b>
        <code>{pathText}</code>
        <div>{sizeText}</div>
      </div>
      <div className="vact">
        <button className="glass" onClick={() => saveBlobAsDownload(target.blob, safeName)}>
          {i18n.t("shared_file.menu_save_to_device")}
        </button>
        <button className="glass" onClick={onClose}>
          {i18n.t("shared_file.preview_close")}
        </button>
      </div>
    </div>
  );
}
