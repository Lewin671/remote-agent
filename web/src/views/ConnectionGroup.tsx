import { useEffect, useRef, useState, type ReactNode } from "react";
import { t } from "../i18n";
import { Swap, useGrow } from "../motion";
import { useCoreHost, useDirectDiagnosticsView } from "../core/host";
import { renderText as renderCoreMsg } from "../core/text";
import {
  ConnectionGroupStage,
  DiagCheckMark,
  type ConnectionGroupView,
} from "../gen/remoteagent/core/v1/settings_view_pb";
import { Check, Copy, LoaderCircle } from "../icons";
import { Banner, Sheet, StateMark, Switch, type Mark } from "../ui";
import type { Remote } from "../remote";
import { stageToMark } from "./direct-status";

function checkMarkKind(mark: DiagCheckMark): Mark {
  switch (mark) {
    case DiagCheckMark.ONLINE: return "online";
    case DiagCheckMark.RUN: return "run";
    default: return "off";
  }
}

function GroupRow({ className, enter, children }: { className: string; enter: boolean; children: ReactNode }) {
  const ref = useRef<HTMLDivElement>(null);
  useGrow(ref, { enter });
  return <div ref={ref} className={className}>{children}</div>;
}

function SubLine({ text, enter }: { text: string; enter: boolean }) {
  const ref = useRef<HTMLElement>(null);
  useGrow(ref, { enter });
  return <small ref={ref}><Swap k={text} tier="base">{text}</Swap></small>;
}

function DiagCheckItem({ mark, label, detail, status }: { mark: DiagCheckMark; label: string; detail: string; status: string }) {
  return (
    <div className="diag-check">
      <StateMark kind={checkMarkKind(mark)} />
      <div className="diag-check-b">
        <b>{label}</b>
        {detail && <small>{detail}</small>}
      </div>
      <span className="diag-check-st">{status}</span>
    </div>
  );
}

/** Unified Direct Settings Sheet: switch + route status + inline Core-driven self-check diagnostics & retry/copy. */
export function DirectSettingsSheet({
  remote,
  id,
  connection: cg,
  onClose,
}: {
  remote: Remote;
  id: string;
  connection?: ConnectionGroupView;
  onClose: () => void;
}) {
  const host = useCoreHost(remote);
  const diagVm = useDirectDiagnosticsView(host, id);
  const [copied, setCopied] = useState<"" | "ok" | "fail">("");
  const [liveMsg, setLiveMsg] = useState("");
  const armed = useRef(false);
  const prevTrying = useRef(false);

  useEffect(() => {
    armed.current = true;
  }, []);

  useEffect(() => {
    prevTrying.current = false;
    host.watchDirectDiagnostics(id, true);
    return () => host.watchDirectDiagnostics(id, false);
  }, [host, id]);

  useEffect(() => {
    if (prevTrying.current && !diagVm.trying && !diagVm.connected && diagVm.showDiagnostics) {
      const title = renderCoreMsg(diagVm.titleText);
      if (title) setLiveMsg(title);
    }
    prevTrying.current = diagVm.trying;
  }, [diagVm.trying, diagVm.connected, diagVm.showDiagnostics, diagVm.titleText]);

  useEffect(() => {
    if (!copied) return;
    const timer = setTimeout(() => setCopied(""), copied === "fail" ? 2500 : 1500);
    return () => clearTimeout(timer);
  }, [copied]);

  if (!cg) return null;

  const error = renderCoreMsg(diagVm.prefError);
  const statusText = renderCoreMsg(cg.statusText);
  const detailText = renderCoreMsg(cg.detailText);
  const metricText = renderCoreMsg(cg.metricText);
  const footer = renderCoreMsg(cg.footerText) || t("transport.footer");
  const showStatus =
    cg.stage !== ConnectionGroupStage.OFFLINE &&
    (cg.stage !== ConnectionGroupStage.DISABLED || !!detailText);
  const enter = armed.current;
  const diagBody = renderCoreMsg(diagVm.bodyText);
  const showDiag = diagVm.showDiagnostics && diagVm.checks.length > 0;
  const retryLabel = renderCoreMsg(diagVm.retryLabel) || t("transport.row_retry_direct");

  const copyDiag = () => {
    if (typeof navigator === "undefined" || !navigator.clipboard) {
      setCopied("fail");
      setLiveMsg(t("transport.diag_copy_permission"));
      return;
    }
    const report = diagVm.reportLines.map((line) => renderCoreMsg(line)).filter(Boolean).join("\n");
    navigator.clipboard.writeText(report).then(
      () => {
        setCopied("ok");
        setLiveMsg(t("transport.row_diag_copied"));
      },
      () => {
        setCopied("fail");
        setLiveMsg(t("transport.diag_copy_permission"));
      },
    );
  };

  return (
    <Sheet onClose={onClose} title={t("transport.direct")} action={{ label: t("common.done"), onClick: onClose }}>
      {error && <Banner kind="err">{error}</Banner>}
      <div className="grp conn-grp" aria-live="polite">
        <div className="row">
          {t("transport.row_allow_direct")}
          <Switch
            on={cg.toggleChecked}
            disabled={!cg.toggleEnabled}
            onChange={(next) => host.updateDirectPreference(id, next)}
            label={t("transport.row_allow_direct")}
          />
        </div>
        {showStatus && (
          <GroupRow className="row dx" enter={enter}>
            <span className="dx-mark">
              <StateMark kind={stageToMark(cg.stage)} />
            </span>
            <span className="dx-text">
              <Swap k={`${cg.stage}:${statusText}`} tier="base">{statusText}</Swap>
              {detailText && <SubLine text={detailText} enter={enter} />}
            </span>
            {metricText && <span className="v dx-rtt">{metricText}</span>}
          </GroupRow>
        )}
      </div>
      {showDiag ? (
        <>
          <div className="fl">{t("transport.diag_section_auto")}</div>
          {diagBody && <p className="diag-body" aria-live="polite">{diagBody}</p>}
          <div className="diag-checks">
            {diagVm.checks.map((c, i) => (
              <DiagCheckItem
                key={i}
                mark={c.mark}
                label={renderCoreMsg(c.labelText)}
                detail={renderCoreMsg(c.detailText)}
                status={renderCoreMsg(c.statusText)}
              />
            ))}
          </div>
          <div className="diag-actions">
            <button
              type="button"
              className="diag-retry"
              disabled={!diagVm.canRetry}
              onClick={() => {
                if (!diagVm.canRetry) return;
                setLiveMsg(t("transport.diag_retrying"));
                void host.retryDirectNow(id);
              }}
            >
              {diagVm.trying && <LoaderCircle />}
              <span>{retryLabel}</span>
            </button>
            <button
              type="button"
              className={"diag-copy" + (copied === "ok" ? " ok" : copied === "fail" ? " err" : "")}
              onClick={copyDiag}
            >
              {copied === "ok" ? <Check /> : !copied ? <Copy /> : null}
              <span>
                {copied === "ok"
                  ? t("transport.row_diag_copied")
                  : copied === "fail"
                    ? t("transport.diag_copy_permission")
                    : t("transport.row_diag_copy_support")}
              </span>
            </button>
          </div>
          <p className="gf">{t("transport.diag_privacy_footer")}</p>
          <span className="sr-only" aria-live="polite">{liveMsg}</span>
        </>
      ) : (
        <p className="gf">{footer}</p>
      )}
    </Sheet>
  );
}
