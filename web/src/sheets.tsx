import * as i18n from "./i18n";
// The sheets and the dialog of a session's ⋯ menu: 审批模式, 会话设置 (context,
// model and reasoning effort) and 重命名会话.

import { useEffect, useRef, useState } from "react";
import { renderText } from "./core/text";
import {
  SessionModelSheetState,
  type SessionActionsView,
  type SessionHeaderView,
} from "./gen/remoteagent/core/v1/session_view_pb";
import { ApprovalMode } from "./gen/remoteagent/v1/event_pb";
import { Check, ChevronDown, ChevronRight, LoaderCircle } from "./icons";
import { Alert, Banner, InputDialog, LoadingRow, Segmented, Sheet } from "./ui";

/** Asks before switching to full access; used wherever it can be chosen. */
export function FullAccessAlert({
  onOk,
  onCancel,
  forNew,
  title,
  text,
  ok,
}: {
  onOk: () => void;
  onCancel: () => void;
  forNew?: boolean;
  title?: string;
  text?: string;
  ok?: string;
}) {
  return (
    <Alert
      title={title ?? i18n.t("modes.full_title")}
      text={text ?? (forNew ? i18n.t("modes.full_new_note") : i18n.t("modes.full_current_note"))}
      ok={ok ?? i18n.t("modes.switch")}
      danger
      onCancel={onCancel}
      onOk={onOk}
    />
  );
}

/** Renames a session. The title the user gives wins over the automatic
 * one; an empty one goes back to it. */
export function RenameDialog({
  header,
  actions,
  onClose,
  onRename,
}: {
  header?: SessionHeaderView;
  actions?: SessionActionsView;
  onClose: () => void;
  onRename: (title: string) => void;
}) {
  const maxLen = actions?.renameMaxCodePoints ?? 0;
  const clamp = (s: string) => (maxLen > 0 ? [...s].slice(0, maxLen).join("") : s);
  const [title, setTitle] = useState(() => clamp(renderText(header?.title).trim()));
  const initialSeq = useRef(actions?.rename?.succeededSeq ?? 0n);
  const succeededSeq = actions?.rename?.succeededSeq ?? 0n;

  useEffect(() => {
    if (succeededSeq > initialSeq.current) onClose();
  }, [succeededSeq, onClose]);

  return (
    <InputDialog
      title={i18n.t("session.rename_title")}
      label={i18n.t("session.title_label")}
      value={title}
      note={i18n.t("session.auto_title_hint")}
      error={renderText(actions?.renameErrorText)}
      busy={!!actions?.rename?.busy}
      onChange={(v) => setTitle(clamp(v))}
      onSave={() => onRename(title)}
      onClose={onClose}
    />
  );
}

export function ModeSheet({
  actions,
  onClose,
  onSetMode,
  onTerminal,
}: {
  actions?: SessionActionsView;
  onClose: () => void;
  onSetMode: (mode: ApprovalMode) => void;
  onTerminal?: () => void;
}) {
  const [confirmFull, setConfirmFull] = useState(false);
  const initialSeq = useRef(actions?.setMode?.succeededSeq ?? 0n);
  const succeededSeq = actions?.setMode?.succeededSeq ?? 0n;

  useEffect(() => {
    if (succeededSeq > initialSeq.current) onClose();
  }, [succeededSeq, onClose]);

  if (confirmFull) {
    return (
      <FullAccessAlert
        onCancel={() => setConfirmFull(false)}
        onOk={() => {
          setConfirmFull(false);
          onSetMode(ApprovalMode.FULL_ACCESS);
        }}
      />
    );
  }

  const choices = actions?.modeChoices ?? [];
  const terminalNotice = renderText(actions?.modeTerminalNotice);
  const errorText = renderText(actions?.modeErrorText);
  const footerText = renderText(actions?.modeFooterText);

  return (
    <Sheet onClose={onClose} title={i18n.t("modes.title")}>
      {terminalNotice && <div className="hint over">{terminalNotice}</div>}
      <div className="list">
        {choices.map((m) => (
          <button
            key={m.mode}
            className={"mi" + (m.danger ? " danger" : "") + (!m.enabled ? " dis" : "")}
            disabled={!m.enabled}
            onClick={() => (m.selected ? onClose() : m.confirmRequired ? setConfirmFull(true) : onSetMode(m.mode))}
          >
            <div className="mt">
              <b>{renderText(m.label)}</b>
              <div className="md">{renderText(m.note)}</div>
            </div>
            {m.selected && (
              <span className="ck">
                <Check />
              </span>
            )}
          </button>
        ))}
      </div>
      {footerText && <div className="hint">{footerText}</div>}
      {errorText && (
        <Banner
          kind="err"
          action={onTerminal ? i18n.t("session.go_terminal") : undefined}
          onAction={onTerminal}
        >
          {errorText}
        </Banner>
      )}
    </Sheet>
  );
}

function SessionUsageEntryRow({
  ue,
  onClose,
  onOpenUsage,
}: {
  ue: NonNullable<SessionActionsView["usageEntry"]>;
  onClose: () => void;
  onOpenUsage?: () => void;
}) {
  const titleText = i18n.t("session.usage_entry_title");
  const val = renderText(ue.valueText);
  const sub = renderText(ue.subtitle);
  const foot = renderText(ue.footnote);
  const canNav = ue.supported && !!onOpenUsage;
  const a11yLabel = [titleText, sub, val].filter(Boolean).join(" · ");
  const words = (
    <div className="mt">
      <b>{titleText}</b>
      {sub && <div className="md">{sub}</div>}
    </div>
  );
  return (
    <>
      <div className="list session-usage-entry">
        {ue.loading ? (
          <div className="mi">{words}<span className="mv"><LoaderCircle /></span></div>
        ) : (
          <button type="button" className={"mi" + (canNav ? "" : " dis")} aria-label={a11yLabel} disabled={!canNav} onClick={() => { onClose(); onOpenUsage?.(); }}>
            {words}
            {val && <span className="mv">{val}</span>}
            <ChevronRight className="chev" />
          </button>
        )}
      </div>
      {foot && <div className="hint">{foot}</div>}
    </>
  );
}

/** What the session runs with where its CLI cannot change it: read, not chosen. */
function LockedRows({ actions }: { actions?: SessionActionsView }) {
  const rows: [string, string][] = actions?.hasLockedOrchestrator
    ? [
        [i18n.t("models.orchestrator_planner"), renderText(actions.lockedOrchestratorPlanner)],
        [i18n.t("models.orchestrator_executor"), renderText(actions.lockedOrchestratorExecutor)],
      ]
    : [[i18n.t("models.effort"), renderText(actions?.lockedEffortLabel)]];
  rows.unshift([i18n.t("models.title"), renderText(actions?.lockedModelLabel)]);
  return (
    <div className="list">
      {rows.map(([name, value]) => (
        <div className="mi" key={name}><div className="mt">{name}</div><span className="mv">{value}</span></div>
      ))}
    </div>
  );
}

export function SessionSheet({
  header,
  actions,
  onClose,
  onRefreshModels,
  onSetModel,
  onCompact,
  onAbandonCommand,
  onOpenUsage,
}: {
  header?: SessionHeaderView;
  actions?: SessionActionsView;
  onClose: () => void;
  onRefreshModels: () => void;
  onSetModel: (model: string, effort: string) => void;
  onCompact: () => void;
  onAbandonCommand?: (slotKey: string) => void;
  onOpenUsage?: () => void;
}) {
  const [all, setAll] = useState(false);
  const initialCompactSeq = useRef(actions?.compact?.succeededSeq ?? 0n);

  const compactCmd = actions?.compact;
  const compactBusy = !!compactCmd?.busy;
  const compactSucceededSeq = compactCmd?.succeededSeq ?? 0n;

  useEffect(() => {
    if (compactSucceededSeq > initialCompactSeq.current) onClose();
  }, [compactSucceededSeq, onClose]);

  const choices = actions?.modelChoices ?? [];
  const folded = actions?.foldedModelChoices ?? [];
  const effortChoices = actions?.effortChoices ?? [];
  const shown = all || folded.length === 0 ? choices : folded;
  const state = actions?.modelSheetState ?? SessionModelSheetState.READY;
  const canSwitch = !!actions?.canSwitchModel;
  const modelsError = renderText(actions?.modelsError);
  const effortNote = renderText(actions?.effortNote);
  const switchingText = renderText(actions?.modelSwitchingText);
  const footerText = renderText(actions?.modelFooterText);
  const modelErr = renderText(actions?.modelErrorText);
  const compactErr = renderText(actions?.compactErrorText);
  const compactNote = renderText(actions?.compactNoteText);
  const bannerError = modelErr || compactErr;
  const errorSlot = modelErr ? actions?.setModel?.slotKey : compactErr ? compactCmd?.slotKey : undefined;
  const pct = header?.hasContext ? header.contextPercent : undefined;
  const contextText = renderText(header?.contextText);
  const more = !all && !!actions?.hasMoreModels;

  return (
    <Sheet onClose={onClose} title={i18n.t("session.settings")}>
      {pct !== undefined && (
        <div className="ctxbox">
          <div className="ctxn">
            <b className={header?.highContextWarning ? "warn-text" : undefined}>{pct}%</b>
            <small>{contextText}</small>
          </div>
          <button className="link" disabled={!actions?.canCompact || compactBusy} onClick={onCompact}>
            {compactBusy ? i18n.t("session.compacting") : i18n.t("session.compact")}
          </button>
        </div>
      )}
      {pct !== undefined && compactNote && <div className="hint">{compactNote}</div>}
      {modelsError && (
        <Banner kind="err" action={i18n.t("common.retry")} onAction={onRefreshModels}>
          {modelsError}
        </Banner>
      )}
      {state === SessionModelSheetState.LOCKED && <LockedRows actions={actions} />}
      {state === SessionModelSheetState.LOADING && <LoadingRow text={i18n.t("session.reading_models")} />}
      {state === SessionModelSheetState.READY && (
        <>
          {effortChoices.length > 0 && (
            <>
              <div className="fl">{i18n.t("models.effort")}</div>
              <Segmented
                className="full even"
                label={i18n.t("models.effort")}
                value={effortChoices.find((c) => c.selected)?.id}
                onChange={(id) => onSetModel("", id)}
                options={effortChoices.map((c) => ({ value: c.id, disabled: !canSwitch, label: renderText(c.label) }))}
              />
            </>
          )}
          <div className="fl">{i18n.t("models.title")}</div>
          <div className="list">
            {shown.map((m) => {
              const note = renderText(m.note);
              return (
                <button key={m.slug} className={"mi" + (canSwitch ? "" : " dis")} disabled={!canSwitch} onClick={() => !m.selected && onSetModel(m.slug, "")}>
                  <div className="mt">{m.displayName}{note && <small>{note}</small>}</div>
                  {m.selected && <span className="ck"><Check /></span>}
                </button>
              );
            })}
            {more && <button className="mi link-row" onClick={() => setAll(true)}><div className="mt">{i18n.t("models.all")}</div><ChevronDown className="chev" /></button>}
          </div>
          {effortChoices.length === 0 && effortNote && <div className="hint">{effortNote}</div>}
        </>
      )}
      {footerText && <div className="hint">{footerText}</div>}
      {switchingText && <div className="hint">{switchingText}</div>}
      {bannerError && (
        <Banner kind="err" action={errorSlot && onAbandonCommand ? i18n.t("common.got_it") : undefined} onAction={errorSlot && onAbandonCommand ? () => onAbandonCommand(errorSlot) : undefined}>
          {bannerError}
        </Banner>
      )}
      {actions?.usageEntry?.visible && (
        <SessionUsageEntryRow ue={actions.usageEntry} onClose={onClose} onOpenUsage={onOpenUsage} />
      )}
    </Sheet>
  );
}
