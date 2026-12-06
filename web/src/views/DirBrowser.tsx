import { t } from "../i18n";
import { useEffect, useRef, useState } from "react";
import { renderText } from "../core/text";
import type { DirPickerView } from "../gen/remoteagent/core/v1/project_view_pb";
import { ChevronLeft, ChevronRight } from "../icons";
import { Banner } from "../ui";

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
  const [edges, setEdges] = useState({ up: false, down: false });
  const measure = () => {
    const el = listRef.current;
    if (!el) return;
    const up = el.scrollTop > 0;
    const down = el.scrollTop + el.clientHeight < el.scrollHeight - 1;
    setEdges((e) => (e.up === up && e.down === down ? e : { up, down }));
  };
  useEffect(measure, [picker.dirs, picker.loading]);
  const crumbs = picker.crumbs.map((c) => renderText(c.label));
  const lastName = crumbs[crumbs.length - 1] || "/";
  const error = renderText(picker.error);
  const confirmLabel = renderText(picker.confirmLabel) || t("projects.use_directory", { name: lastName });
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
      {error && (
        <Banner kind="err" action={t("common.retry")} onAction={onRetry}>
          {error}
        </Banner>
      )}
      <div
        className={"list dirs" + (edges.up ? " fade-top" : "") + (edges.down ? " fade-bottom" : "")}
        ref={listRef}
        onScroll={measure}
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
        {!picker.loading && !error && picker.dirs.length === 0 && (
          <div className="mi note">{t("projects.no_subdirectories")}</div>
        )}
        {picker.loading && picker.dirs.length === 0 && !error && (
          <div className="mi note">{t("projects.reading_directory")}</div>
        )}
      </div>
      <div className="btns sheet-foot">
        <button className="btn pri" disabled={!picker.canConfirm || picker.loading} onClick={onConfirm}>
          {confirmLabel}
        </button>
      </div>
    </>
  );
}
