import * as i18n from "../i18n";
// The session composer (design-system §6 输入框): chosen attachments,
// auto-growing draft, and a single right-hand action button (↑ using the
// configured default mode, with right-click / long-press / Alt+Enter to send
// in the alternate mode once, or a low-noise ■ interrupt button when empty).

import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type HTMLAttributes,
  type PointerEvent,
  type ReactNode,
  type RefObject,
} from "react";
import { renderText } from "../core/text";
import type { AttachmentDraftView } from "../gen/remoteagent/core/v1/attachments_pb";
import type { SessionComposerView } from "../gen/remoteagent/core/v1/session_view_pb";
import { SendMode } from "../gen/remoteagent/v1/event_pb";
import { ArrowUp, Square } from "../icons";
import { easeBetween, easing, heightNow, stopEasing, Swap } from "../motion";
import { Alert, Banner, queueKeys, sendKeys, usePointerFine } from "../ui";
import { keepComposerFocus, useComposerMenuDismiss } from "./ComposerPicker";

/** The draft grows to about six lines (17 / 1.4, and its padding), then
 * scrolls inside. */
const DRAFT_MAX = 150;
const LONG_PRESS_MS = 420;

export function needsSlashWarning(raw: string, allowed?: readonly string[]): boolean {
  const t = raw.trim();
  if (!t.startsWith("/")) return false;
  if (!allowed || allowed.length === 0) return true;
  const ws = t.search(/[ \t\r\n]/);
  const cmd = ws >= 0 ? t.slice(0, ws) : t;
  const rest = ws >= 0 ? t.slice(ws).trim() : "";
  if (!allowed.includes(cmd)) return true;
  if (cmd === "/plan") return rest === "";
  if (cmd === "/swarm") return rest === "board" || /^board[ \t\r\n]/.test(rest);
  return false;
}

function sizesItself(el: HTMLElement): boolean {
  return typeof CSS !== "undefined" && !!CSS.supports?.("field-sizing", "content") && getComputedStyle(el).getPropertyValue("field-sizing") === "content";
}

export function useAutoGrow(ref: RefObject<HTMLTextAreaElement | null>, text: string, max = DRAFT_MAX) {
  const state = useRef<{ native: boolean; height: number }>(undefined);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const s = (state.current ??= { native: sizesItself(el), height: 0 });
    if (!s.native || typeof ResizeObserver === "undefined") return;
    s.height = el.offsetHeight;
    const ro = new ResizeObserver((entries) => {
      if (easing(el)) return;
      const to = entries[entries.length - 1].borderBoxSize?.[0]?.blockSize ?? el.offsetHeight;
      const from = s.height;
      s.height = to;
      if (from > 0) easeBetween(el, from, to);
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, [ref]);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const s = (state.current ??= { native: sizesItself(el), height: 0 });
    if (s.native) return;
    const from = easing(el) ? heightNow(el) : s.height;
    stopEasing(el);
    el.style.height = "auto";
    const to = Math.min(max, el.scrollHeight);
    el.style.height = `${to}px`;
    s.height = to;
    if (from > 0) easeBetween(el, from, to);
  }, [ref, text, max]);
}

export function Composer({
  ref,
  composer,
  onSend,
  onInterrupt,
  onEditLatest,
  onSetSwarm,
  draft,
  onDraft,
  draftView,
  trayView,
  attach,
  cardProps,
  dropping,
  demoted = false,
  wide = false,
  onFocusChange,
}: {
  ref: RefObject<HTMLTextAreaElement | null>;
  composer?: SessionComposerView;
  onSend: (text: string, mode: SendMode) => void;
  onInterrupt: () => void;
  onEditLatest?: () => void;
  onSetSwarm?: (enabled: boolean) => void;
  draft: string;
  onDraft: (text: string) => void;
  draftView?: AttachmentDraftView;
  trayView?: ReactNode;
  attach?: ReactNode;
  cardProps?: HTMLAttributes<HTMLDivElement>;
  dropping?: boolean;
  demoted?: boolean;
  wide?: boolean;
  onFocusChange?: (focused: boolean) => void;
}) {
  const [text, setTextState] = useState(draft);
  useLayoutEffect(() => setTextState(draft), [draft, draftView?.textRevision]);
  const setText = (v: string) => {
    setTextState(v);
    onDraft(v);
  };
  const fine = usePointerFine();
  const [slash, setSlash] = useState(undefined as SendMode | undefined);
  const [altOpen, setAltOpen] = useState(false);
  const sendWrapRef = useRef<HTMLDivElement>(null);
  const longPressTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const longPressed = useRef(false);
  const pressOrigin = useRef<{ x: number; y: number } | undefined>(undefined);
  useComposerMenuDismiss(altOpen, sendWrapRef, () => setAltOpen(false));

  const input = ref;
  useAutoGrow(input, text);

  const offline = composer ? !composer.enabled : false;
  const t = text.trim();
  const itemCount = draftView?.items.length ?? 0;
  const hasDraft = !!(t || itemCount || draftView?.hasPendingPicks);
  const canSend = !!composer?.canSend;
  const twoRow = t.length > 20 || text.includes("\n");

  const defaultMode = composer && composer.defaultSendMode !== SendMode.UNSPECIFIED ? composer.defaultSendMode : SendMode.STEER;
  const altMode = composer?.alternateSendMode ?? SendMode.UNSPECIFIED;
  const hasAltMode = altMode !== SendMode.UNSPECIFIED && hasDraft && canSend;

  useEffect(() => {
    if (!hasAltMode && altOpen) setAltOpen(false);
  }, [hasAltMode, altOpen]);

  useEffect(() => {
    return () => {
      if (longPressTimer.current) clearTimeout(longPressTimer.current);
    };
  }, []);

  const clearLongPress = () => {
    if (longPressTimer.current) {
      clearTimeout(longPressTimer.current);
      longPressTimer.current = undefined;
    }
    pressOrigin.current = undefined;
  };

  const submit = (force = false, sendMode: SendMode = defaultMode) => {
    setAltOpen(false);
    if (!canSend) return;
    if (needsSlashWarning(t, composer?.promptSlashCommands) && !force && !itemCount) return setSlash(sendMode);
    onSend(t, sendMode);
    if (!draftView) setText("");
  };

  const keys = sendKeys(fine);
  const qKeys = wide ? queueKeys(fine) : "";
  const interruptError = renderText(composer?.interruptError);
  const imagesWaitIdleNote = composer?.imagesWaitIdle ? renderText(composer.imagesWaitIdleText) : "";
  const corePlaceholder = renderText(composer?.placeholder);
  const placeholder =
    corePlaceholder && !composer?.isDefaultPlaceholder
      ? corePlaceholder
      : keys
        ? i18n.t("composer.shortcut", { keys })
        : corePlaceholder || i18n.t("composer.message");

  const demoteCls = demoted ? " demote" : "";
  const stopping = !!composer?.interruptVisible && !hasDraft;
  const stopEnabled = !!composer?.canInterrupt;
  const altLabel = altMode === SendMode.STEER ? i18n.t("composer.alt_steer") : i18n.t("composer.alt_queue");

  const onSendPointerDown = (e: PointerEvent<HTMLButtonElement>) => {
    keepComposerFocus(e);
    longPressed.current = false;
    clearLongPress();
    if (!hasAltMode || e.button !== 0) return;
    pressOrigin.current = { x: e.clientX, y: e.clientY };
    longPressTimer.current = setTimeout(() => {
      longPressTimer.current = undefined;
      longPressed.current = true;
      setAltOpen(true);
    }, LONG_PRESS_MS);
  };

  const onSendPointerMove = (e: PointerEvent<HTMLButtonElement>) => {
    const start = pressOrigin.current;
    if (!start || !longPressTimer.current) return;
    if (Math.hypot(e.clientX - start.x, e.clientY - start.y) > 8) {
      clearLongPress();
    }
  };

  const send = stopping ? (
    <button
      type="button"
      className={"snd stop" + demoteCls}
      disabled={!stopEnabled}
      onMouseDown={keepComposerFocus}
      onPointerDown={keepComposerFocus}
      onClick={onInterrupt}
      aria-label={i18n.t("session.interrupt_turn")}
    >
      <Square />
    </button>
  ) : (
    <div className="send-wrap" ref={sendWrapRef}>
      {altOpen && hasAltMode && (
        <div className="alt-send-menu glass" role="menu">
          <button
            type="button"
            role="menuitem"
            onPointerDown={keepComposerFocus}
            onMouseDown={keepComposerFocus}
            onClick={() => submit(false, altMode)}
          >
            <span>{altLabel}</span>
            {qKeys && <kbd>{qKeys}</kbd>}
          </button>
        </div>
      )}
      <button
        type="button"
        className={"snd" + (canSend ? "" : " off") + demoteCls}
        disabled={!canSend}
        onMouseDown={keepComposerFocus}
        onPointerDown={onSendPointerDown}
        onPointerMove={onSendPointerMove}
        onPointerUp={clearLongPress}
        onPointerCancel={clearLongPress}
        onPointerLeave={clearLongPress}
        onContextMenu={(e) => {
          if (!hasAltMode) return;
          e.preventDefault();
          clearLongPress();
          setAltOpen((open) => !open);
        }}
        onClick={() => {
          if (longPressed.current) {
            longPressed.current = false;
            return;
          }
          submit(false, defaultMode);
        }}
        aria-label={i18n.t("composer.send")}
        aria-haspopup={hasAltMode ? "menu" : undefined}
        aria-expanded={hasAltMode ? altOpen : undefined}
      >
        <ArrowUp />
      </button>
    </div>
  );

  return (
    <div
      className={"cbar glass" + (offline ? " offline" : "") + (dropping ? " drop" : "")}
      data-drop-label={i18n.t("attachment.release_to_add")}
      {...cardProps}
    >
      {trayView}
      {imagesWaitIdleNote && <div className="draft-wait-note">{imagesWaitIdleNote}</div>}
      {interruptError && <Banner kind="err">{interruptError}</Banner>}
      <div className={"cline" + (twoRow ? " wrap" : "")}>
        {attach}
        <textarea
          ref={input}
          className={"draft" + (t ? " typed" : "")}
          value={text}
          rows={1}
          placeholder={placeholder}
          onFocus={() => onFocusChange?.(true)}
          onBlur={() => onFocusChange?.(false)}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && (e.metaKey || e.ctrlKey) && !e.nativeEvent.isComposing) {
              e.preventDefault();
              submit(false, defaultMode);
            } else if (e.key === "Enter" && e.altKey && altMode !== SendMode.UNSPECIFIED && !e.nativeEvent.isComposing) {
              e.preventDefault();
              submit(false, altMode);
            } else if (
              e.key === "ArrowUp" &&
              !hasDraft &&
              !e.altKey &&
              !e.ctrlKey &&
              !e.metaKey &&
              !e.shiftKey &&
              !e.nativeEvent.isComposing &&
              onEditLatest
            ) {
              e.preventDefault();
              onEditLatest();
            }
          }}
          aria-label={i18n.t("composer.message")}
        />
        {composer?.supportsSwarm && (
          <div className="cbar-tools">
            <button
              type="button"
              className={"tok swarm-toggle" + (composer.swarmEnabled ? " on" : "")}
              disabled={offline}
              aria-pressed={composer.swarmEnabled}
              aria-label={renderText(composer.swarmA11yLabel) || i18n.t("composer.swarm_a11y")}
              onPointerDown={keepComposerFocus}
              onMouseDown={keepComposerFocus}
              onClick={() => onSetSwarm?.(!composer.swarmEnabled)}
            >
              <span className="swarm-dot" aria-hidden="true" />
              <span>{renderText(composer.swarmLabel) || i18n.t("composer.swarm_label")}</span>
            </button>
          </div>
        )}
        <Swap k={stopping ? "stop" : "send"} className="mo-send" hold>
          {send}
        </Swap>
      </div>
      {slash !== undefined && (
        <Alert
          title={renderText(composer?.slashWarningTitle) || i18n.t("composer.slash_title")}
          text={renderText(composer?.slashWarningText) || i18n.t("composer.slash_note")}
          ok={i18n.t("composer.send")}
          onCancel={() => setSlash(undefined)}
          onOk={() => {
            const choice = slash;
            setSlash(undefined);
            submit(true, choice);
          }}
        />
      )}
    </div>
  );
}
