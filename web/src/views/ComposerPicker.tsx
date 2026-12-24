import { t } from "../i18n";
import { useExit } from "../motion";
import { useEscape } from "../ui";
import { useEffect, useLayoutEffect, useRef, useState, type MouseEvent, type PointerEvent, type ReactNode, type RefObject } from "react";
import { createPortal } from "react-dom";

/** Cancel pointer focus, not clicks or touch scrolling. Never focus the
 * textarea: a picker opened with the keyboard down must leave it down. */
export function keepComposerFocus(e: PointerEvent | MouseEvent) {
  if (document.activeElement instanceof HTMLTextAreaElement && document.activeElement.closest(".ntask, .cbar")) e.preventDefault();
}

/** A press on an empty part of a message box starts typing in it, like one on
 * its text. What stands over the box (a viewer, a dialog) is not part of it. */
export function pressToType(e: MouseEvent<HTMLElement>) {
  const box = e.currentTarget, at = e.target as Element;
  if (e.button !== 0 || !box.contains(at) || at.closest("button, textarea, input, a, audio, video, [role='menu']")) return;
  e.preventDefault();
  box.querySelector("textarea")?.focus();
}

export type ComposerAnchor = {
  anchor: RefObject<HTMLElement | null>;
  boundary: RefObject<HTMLElement | null>;
};

/** A nonmodal picker in the phone composer's hierarchy. Content wraps up to
 * the available viewport; the anchor never participates in its layout. */
export function ComposerPicker({ anchor, boundary, title, onClose, children }: ComposerAnchor & {
  title?: string;
  onClose: () => void;
  children: ReactNode;
}) {
  const root = useRef<HTMLDivElement>(null);
  useExit(root, { tier: "fast", leave: "mo-leave" });
  const [place, setPlace] = useState({ left: 0, bottom: 0, width: 0, height: 0 });
  useLayoutEffect(() => {
    const measure = () => {
      const box = boundary.current;
      const at = anchor.current;
      if (!box || !at) return;
      const parent = box.getBoundingClientRect();
      const rect = at.getBoundingClientRect();
      const head = box.querySelector(".nt-hd")?.getBoundingClientRect().bottom ?? parent.top;
      const top = head + 8;
      const width = title ? rect.width : Math.min(240, parent.width - 24);
      setPlace({
        left: Math.max(12, Math.min(rect.left - parent.left, parent.width - width - 12)),
        bottom: parent.bottom - rect.top + 8,
        width,
        height: Math.max(0, Math.min(600, rect.top - top - 8)),
      });
    };
    measure();
    const observer = new ResizeObserver(measure);
    if (boundary.current) observer.observe(boundary.current);
    if (anchor.current) observer.observe(anchor.current);
    window.visualViewport?.addEventListener("resize", measure);
    window.visualViewport?.addEventListener("scroll", measure);
    return () => {
      observer.disconnect();
      window.visualViewport?.removeEventListener("resize", measure);
      window.visualViewport?.removeEventListener("scroll", measure);
    };
  }, [anchor, boundary, title]);
  useComposerMenuDismiss(true, root, onClose, boundary);
  if (!boundary.current) return null;
  return createPortal(
    <div ref={root} className={"composer-picker" + (title ? " model-picker" : "") + (place.width ? " mo-in" : "")} role="dialog" aria-label={title ?? t("new_session.cli_picker_label")}
      onPointerDown={keepComposerFocus} onMouseDown={keepComposerFocus}
      style={{ left: place.left, bottom: place.bottom, width: place.width, maxHeight: place.height, visibility: place.width ? undefined : "hidden" }}>
      {title ? children : <div className="composer-picker-scroll">{children}</div>}
    </div>, boundary.current,
  );
}

/** Keep focus through compatibility mouse events, then dismiss on outside click or typing. */
export function useComposerMenuDismiss(open: boolean, root: RefObject<HTMLElement | null>, onClose: () => void, boundary?: RefObject<HTMLElement | null>) {
  useEscape(onClose, open);
  useEffect(() => {
    if (!open) return;
    const ownsField = (field: HTMLTextAreaElement) => boundary
      ? !!boundary.current?.contains(field)
      : !!field.closest(".ntask, .cbar")?.contains(root.current);
    const guard = (e: globalThis.MouseEvent) => {
      if (!(e.target instanceof Element) || e.target.closest("input, textarea, [contenteditable]")) return;
      if (document.activeElement instanceof HTMLTextAreaElement && ownsField(document.activeElement)) e.preventDefault();
    };
    const outside = (e: Event) => {
      const target = e.target;
      if (!(target instanceof Element) || root.current?.contains(target)) return;
      // Let the chips toggle/switch in their click handlers, without an
      // outside dismissal reopening the same picker in that click.
      if (boundary?.current?.contains(target) && target.closest("[data-composer-picker]")) return;
      onClose();
    };
    const typing = (e: Event) => {
      if (e.target instanceof HTMLTextAreaElement && ownsField(e.target)) onClose();
    };
    // Keep the guard installed through the compatibility mouse events.
    // Closing on pointerdown would unmount it before Safari's mousedown,
    // which can blur the field even after pointerdown was cancelled.
    document.addEventListener("pointerdown", guard, true);
    document.addEventListener("mousedown", guard, true);
    document.addEventListener("click", outside, true);
    document.addEventListener("focusin", outside);
    document.addEventListener("beforeinput", typing);
    return () => {
      document.removeEventListener("pointerdown", guard, true);
      document.removeEventListener("mousedown", guard, true);
      document.removeEventListener("click", outside, true);
      document.removeEventListener("focusin", outside);
      document.removeEventListener("beforeinput", typing);
    };
  }, [open, root, boundary, onClose]);
}
