import { t } from "../i18n";
import { useRef } from "react";
import { renderText as fmt } from "../core/text";
import type { DirPickerView } from "../gen/remoteagent/core/v1/project_view_pb";
import { ChevronLeft, ChevronRight } from "../icons";
import { Banner, useScrollEdgeFade } from "../ui";

/** Pure folder browser presentation for Core's DirPickerView. */
export function DirBrowserView({
  picker,
  onOpenDir,
  onRetry,
  onConfirm,
}: {
  picker: DirPickerView;
  onOpenDir: (path: string) => void;
  onRetry: () => void;
  onConfirm: () => void;
}) {
  const listRef = useRef<HTMLDivElement>(null);
  const { fadeClass, onScroll } = useScrollEdgeFade(listRef, [picker.dirs, picker.loading]);
  const crumbs = picker.crumbs.map((c) => { return fmt(c.label); });
  const lastName = crumbs[crumbs.length - 1] || "/";
  const errMsg = fmt(picker.error);
  const hintMsg = fmt(picker.statusNote);
  return (
    <>
      <div className="crumb">
        {crumbs.length > 0 ? (
          <>
            {crumbs.slice(0, -1).join(" / ")}
            {crumbs.length > 1 && " / "}
            <b>{lastName}</b>
          </>
        ) : (
          "…"
        )}
      </div>
      {errMsg && (
        <Banner kind="err" action={t("common.retry")} onAction={onRetry}>
          {errMsg}
        </Banner>
      )}
      <div
        className={"list dirs" + fadeClass}
        ref={listRef}
        onScroll={onScroll}
      >
        {picker.parentPath && (
          <button className="mi" disabled={picker.loading} onClick={() => onOpenDir(picker.parentPath)}>
            <ChevronLeft className="lead" />
            <div className="mt">{t("projects.parent_directory")}</div>
          </button>
        )}
        {picker.dirs.map((d) => (
          <button key={d.path} className="mi" disabled={picker.loading} onClick={() => onOpenDir(d.path)}>
            <div className="mt">{d.name}</div>
            <ChevronRight className="chev" />
          </button>
        ))}
        {hintMsg && <div className="mi note">{hintMsg}</div>}
      </div>
      <div className="btns sheet-foot">
        <button className="btn pri" disabled={!picker.canConfirm} onClick={onConfirm}>
          {fmt(picker.confirmLabel)}
        </button>
      </div>
    </>
  );
}
