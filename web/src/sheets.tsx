import * as i18n from "./i18n";
// Sheets opened from a session's chips: the approval mode, and the
// model, reasoning effort and context use.

import { useEffect, useRef, useState } from "react";
import { renderText } from "./core/text";
import {
  SessionModelSheetState,
  type SessionActionsView,
  type SessionHeaderView,
} from "./gen/remoteagent/core/v1/session_view_pb";
import { ApprovalMode } from "./gen/remoteagent/v1/event_pb";
import { Check, ChevronRight, LoaderCircle } from "./icons";
import { Alert, Banner, OverlayPortal, Segmented, Sheet, useDialogFocus, useEscape, useOverlayExit } from "./ui";

/** A session sheet's head: what it sets in bold, and whose session. */
function SheetHead({ name, header }: { name: string; header?: SessionHeaderView }) {
  return (
    <div className="menu-info">
      <b>{name}</b>
      {header?.agentName ?? ""} · {renderText(header?.title)}
    </div>
  );
}

/** Asks before switching to full access; used wherever it can be chosen. */
function FullAccessAlert({ onOk, onCancel, forNew }: { onOk: () => void; onCancel: () => void; forNew?: boolean }) {
  return (
    <Alert
      title={i18n.t("modes.full_title")}
      text={forNew ? i18n.t("modes.full_new_note") : i18n.t("modes.full_current_note")}
      ok={i18n.t("modes.switch")}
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
  const clamp = (s: string) => {
    return maxLen > 0 ? [...s].slice(0, maxLen).join("") : s;
  };
  const current = renderText(header?.title).trim();
  const [title, setTitle] = useState(() => {
    return clamp(current);
  });
  const initialSeq = useRef(actions?.rename?.succeededSeq ?? 0n);
  const input = useRef<HTMLInputElement>(null);
  useEscape(onClose);
  const root = useRef<HTMLDivElement>(null);
  useOverlayExit(root);
  useDialogFocus(root);
  useEffect(() => {
    input.current?.focus();
    input.current?.select();
  }, []);

  const cmd = actions?.rename;
  const busy = !!cmd?.busy;
  const error = renderText(actions?.renameErrorText);
  const succeededSeq = cmd?.succeededSeq ?? 0n;

  useEffect(() => {
    if (succeededSeq > initialSeq.current) onClose();
  }, [succeededSeq, onClose]);

  return (
    <OverlayPortal>
      <div className="overlay" ref={root}>
        <div className="dim" onClick={onClose} />
        <form
          className="dialog rename"
          role="dialog"
          aria-modal="true"
          aria-label={i18n.t("session.rename_title")}
          onSubmit={(e) => {
            e.preventDefault();
            if (!busy) onRename(title);
          }}
        >
          <h5>{i18n.t("session.rename_title")}</h5>
          <input
            ref={input}
            className="field"
            aria-label={i18n.t("session.title_label")}
            value={title}
            enterKeyHint="done"
            onChange={(e) => setTitle(clamp(e.target.value))}
          />
          {error ? <p className="red">{error}</p> : <p>{i18n.t("session.auto_title_hint")}</p>}
          <div className="btns">
            <button type="button" className="btn" disabled={busy} onClick={onClose}>
              {i18n.t("common.cancel")}
            </button>
            <button type="submit" className="btn pri" disabled={busy}>
              {i18n.t("common.save")}
            </button>
          </div>
        </form>
      </div>
    </OverlayPortal>
  );
}

export function ModeSheet({
  header,
  actions,
  onClose,
  onSetMode,
  onTerminal,
}: {
  header?: SessionHeaderView;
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
  const permissionNotice = renderText(actions?.modePermissionNotice);
  const errorText = renderText(actions?.modeErrorText);
  const footerText = renderText(actions?.modeFooterText);

  return (
    <Sheet onClose={onClose}>
      <SheetHead name={i18n.t("modes.title")} header={header} />
      {terminalNotice && <div className="hint top">{terminalNotice}</div>}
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
      {permissionNotice && <div className="hint">{permissionNotice}</div>}
      {errorText && (
        <Banner
          kind="err"
          action={onTerminal ? i18n.t("session.go_terminal") : undefined}
          onAction={onTerminal}
        >
          {errorText}
        </Banner>
      )}
      {footerText && <div className="hint">{footerText}</div>}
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
  const renderContent = () => {
    return (
      <>
        <div className="mt">
          <b>{titleText}</b>
          {sub && <div className="md">{sub}</div>}
        </div>
        {val && <span className="mv">{val}</span>}
      </>
    );
  };
  return (
    <>
      <div className="list session-usage-entry">
        {canNav ? (
          <button
            type="button"
            className="mi"
            aria-label={a11yLabel}
            onClick={() => {
              onClose();
              onOpenUsage();
            }}
          >
            {renderContent()}
            <ChevronRight />
          </button>
        ) : (
          <div className="mi dis" aria-disabled="true" aria-label={a11yLabel}>{renderContent()}</div>
        )}
      </div>
      {foot && <div className="hint">{foot}</div>}
    </>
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
  const activeEffort = effortChoices.find((e) => { return e.selected; })?.id ?? "";
  const showEffort = state === SessionModelSheetState.READY && (effortChoices.length !== 0 || !!effortNote);

  return (
    <Sheet onClose={onClose}>
      <SheetHead name={i18n.t("session.settings")} header={header} />
      {pct !== undefined && header && (
        <div className="ctxbox">
          <div className="ctxn">
            <div className={"num" + (header.highContextWarning ? " warn-text" : "")}>{i18n.t("session.context_used", { percent: pct })}</div>
            <div className="muted small">
              {compactBusy ? (
                <>
                  <LoaderCircle /> {i18n.t("session.compacting")}
                </>
              ) : (
                contextText
              )}
            </div>
            <div className={"bar" + (header.highContextWarning ? " warn" : "")}>
              <i style={{ width: `${Math.min(100, pct)}%` }} />
            </div>
          </div>
          <button className="btn sm" disabled={!actions?.canCompact} onClick={onCompact}>
            {i18n.t("session.compact")}
          </button>
        </div>
      )}
      {pct !== undefined && header && compactNote && <div className="hint">{compactNote}</div>}
      {state === SessionModelSheetState.LOCKED ? (
        <>
          <div className="fl">{i18n.t("models.title")}</div>
          <div className="list">
            <div className="mi dis" aria-disabled="true">
              <div className="mt">
                <b>{renderText(actions?.lockedModelLabel)}</b>
                <div className="md">{i18n.t("session.model_locked")}</div>
              </div>
            </div>
          </div>
          {actions?.hasLockedOrchestrator ? (
            <>
              <div className="fl">{i18n.t("models.orchestrator_pair_title")}</div>
              <div className="list">
                <div className="mi dis" aria-disabled="true">
                  <div className="mt">
                    {renderText(actions.lockedOrchestratorPlanner) && (
                      <div><b>{renderText(actions.lockedOrchestratorPlanner)}</b></div>
                    )}
                    {renderText(actions.lockedOrchestratorExecutor) && (
                      <div><b>{renderText(actions.lockedOrchestratorExecutor)}</b></div>
                    )}
                    <div className="md">{i18n.t("session.effort_locked")}</div>
                  </div>
                </div>
              </div>
            </>
          ) : (
            <>
              <div className="fl">{i18n.t("models.effort")}</div>
              <div className="list">
                <div className="mi dis" aria-disabled="true">
                  <div className="mt">
                    <b>{renderText(actions?.lockedEffortLabel)}</b>
                    <div className="md">{i18n.t("session.effort_locked")}</div>
                  </div>
                </div>
              </div>
            </>
          )}
        </>
      ) : (
        <>
          <div className="fl">{i18n.t("models.title")}</div>
          {modelsError && (
            <Banner kind="err" action={i18n.t("common.retry")} onAction={onRefreshModels}>
              {modelsError}
            </Banner>
          )}
          {state === SessionModelSheetState.LOADING && <div className="hint">{i18n.t("session.reading_models")}</div>}
          {state === SessionModelSheetState.READY && shown.length > 0 && (
            <div className="list">
              {shown.map((m) => {
                const sub = renderText(m.note);
                return (
                  <button
                    key={m.slug}
                    className={"mi" + (!canSwitch ? " dis" : "")}
                    disabled={!canSwitch}
                    onClick={() => !m.selected && onSetModel(m.slug, "")}
                  >
                    <div className="mt">
                      {m.displayName}
                      {sub && <small>{sub}</small>}
                    </div>
                    {m.selected && (
                      <span className="ck">
                        <Check />
                      </span>
                    )}
                  </button>
                );
              })}
              {!all && !!actions?.hasMoreModels && (
                <button className="mi link-row" onClick={() => setAll(true)}>
                  {i18n.t("models.all")}
                  <ChevronRight />
                </button>
              )}
            </div>
          )}
          {showEffort && (
            <>
              <div className="fl">{i18n.t("models.effort")}</div>
              {effortChoices.length !== 0 ? (
                <Segmented
                  className="full wrap efforts"
                  label={i18n.t("models.effort")}
                  value={activeEffort}
                  onChange={(e) => onSetModel("", e)}
                  options={effortChoices.map((e) => ({
                    value: e.id,
                    label: renderText(e.label),
                    disabled: !canSwitch,
                  }))}
                />
              ) : (
                <div className="hint">{effortNote}</div>
              )}
            </>
          )}
          {switchingText && <Banner>{switchingText}</Banner>}
        </>
      )}
      {bannerError && (
        <Banner kind="err" action={errorSlot && onAbandonCommand ? i18n.t("common.got_it") : undefined} onAction={errorSlot && onAbandonCommand ? () => onAbandonCommand(errorSlot) : undefined}>
          {bannerError}
        </Banner>
      )}
      {footerText && <div className="hint">{footerText}</div>}
      {actions?.usageEntry?.visible && (
        <SessionUsageEntryRow ue={actions.usageEntry} onClose={onClose} onOpenUsage={onOpenUsage} />
      )}
    </Sheet>
  );
}
