import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { OverlayPortal, useDialogFocus, useEscape, useOverlayExit } from "../ui";

export interface TilePopoverMenuRect {
  left: number;
  top: number;
  bottom: number;
  width: number;
  height: number;
}

export interface TilePopoverMenuItem {
  key: string;
  group: number;
  label: string;
  note?: string;
  noteError?: boolean;
  danger?: boolean;
  disabled?: boolean;
  icon?: ReactNode;
  onClick: () => void;
}

export function TilePopoverMenu({
  rect,
  isTile,
  liftSlot,
  items,
  onClose,
}: {
  rect: TilePopoverMenuRect;
  isTile: boolean;
  liftSlot?: ReactNode;
  items: readonly TilePopoverMenuItem[];
  onClose: () => void;
}) {
  const rootRef = useRef<HTMLDivElement>(null);
  const popRef = useRef<HTMLDivElement>(null);
  const gap = isTile ? 12 : 6;
  const [pos, setPos] = useState({
    left: Math.max(16, rect.left),
    top: rect.bottom + gap,
  });

  useEscape(onClose);
  useOverlayExit(rootRef);
  useDialogFocus(rootRef);
  // It lies where its tile was when it opened. A window of another width moves the tile; the keyboard does not.
  useEffect(() => {
    const width = innerWidth;
    const check = () => { if (innerWidth !== width) onClose(); };
    addEventListener("resize", check);
    return () => removeEventListener("resize", check);
  }, [onClose]);

  useLayoutEffect(() => {
    if (typeof window === "undefined") return;
    const popW = popRef.current?.offsetWidth || 236;
    const popH = popRef.current?.offsetHeight || 196;
    const margin = isTile ? 16 : 8;
    const left = Math.max(margin, Math.min(rect.left, window.innerWidth - popW - margin));
    const roomBelow = window.innerHeight - rect.bottom - 24;
    const rawTop = roomBelow < popH && rect.top > popH + 24 ? rect.top - popH - gap : rect.bottom + gap;
    const top = Math.max(margin, Math.min(rawTop, window.innerHeight - popH - margin));
    setPos({ left, top });
  }, [rect, isTile, gap]);

  return (
    <OverlayPortal>
      <div ref={rootRef} className={isTile ? "overlay tile-menu-overlay" : "overlay tile-menu-overlay anchored-menu"}>
        <div className="dim" onClick={onClose} />
        {isTile && liftSlot && (
          <div
            className="tile-lift-slot"
            style={{
              left: `${rect.left}px`,
              top: `${rect.top}px`,
              width: `${rect.width}px`,
              height: `${rect.height}px`,
            }}
            aria-hidden="true"
            inert
          >
            {liftSlot}
          </div>
        )}
        <div
          ref={popRef}
          className="tile-pop"
          style={{ left: `${pos.left}px`, top: `${pos.top}px` }}
          role="dialog"
          aria-modal="true"
        >
          {items.map((item, idx) => {
            const showSep = idx > 0 && item.group !== items[idx - 1].group;
            return (
              <div key={item.key} className="tile-pop-item-wrap">
                {showSep && <div className="tile-pop-sep" />}
                <button
                  type="button"
                  className={item.danger ? "tile-pop-mi danger" : "tile-pop-mi"}
                  disabled={item.disabled}
                  onClick={item.onClick}
                >
                  <span className="tile-pop-lbl">
                    <span>{item.label}</span>
                    {item.note && <small className={item.noteError ? "red" : undefined}>{item.note}</small>}
                  </span>
                  {item.icon}
                </button>
              </div>
            );
          })}
        </div>
      </div>
    </OverlayPortal>
  );
}
