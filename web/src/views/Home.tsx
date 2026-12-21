// The home screen: scope, headline, what waits, what runs, what ended,
// sidebar, and wide main area — all rendered straight from HomeViewModel.

import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { AgentMark } from "../agent-mark";
import { isArchivedWeb, openLatestWeb } from "../compat-web";
import { getCoreHost, useCoreHost, useHomeView, useNewSessionView, useProjectView, useSchedulesView, type Go } from "../core/host";
import { renderText } from "../core/text";
import {
  BannerAction,
  ConnState,
  HeadlineKind,
  HomeEmptyKind,
  HomeFocusPhase,
  TailKind,
  type AttentionCardView,
  type ConnectionStatusView,
  type EndedGroupView,
  type HomeEmptyView,
  type HomeHeadlineView,
  type HomeQuestionCardView,
  type HomeViewModel,
  type ScopeRowView,
  type SessionRowView,
  type TailRowView,
} from "../gen/remoteagent/core/v1/home_view_pb";
import { t } from "../i18n";
import { Check, ChevronDown, ChevronRight, Clock, LoaderCircle, MessageCircle, Plus, Search, Settings, X } from "../icons";
import { useFresh } from "../motion";
import { type Remote } from "../remote";
import { Avatar, Banner, ConnBar, GlassButton, PathText, Segmented, Sheet, Skeleton, StateMark, useRemote, type Mark } from "../ui";
import { applyUpdate, useUpdate } from "../update";
import { ApprovalCard } from "./ApprovalCard";
import { ConnCheck } from "./ConnCheck";
import { DiskReminders } from "./DiskReminders";
import { NewBox, NewFlow } from "./NewSession";
import { CoreBanners, RemovedNotice } from "./Projects";
import { SchedulesPage } from "./Schedules";
import { SESSION_MARKS } from "./session/SessionHeader";

export type { Go } from "../core/host";

function connMark(c?: ConnectionStatusView): Mark {
  if (!c || c.state === ConnState.CONNECTED) return "online";
  return c.state === ConnState.RECONNECTING || c.state === ConnState.CONNECTING ? "run" : "off";
}

function highlightTitle(text: string, n: number): ReactNode {
  const s = n > 0 ? String(n) : "";
  const idx = s ? text.indexOf(s) : -1;
  if (idx < 0) return text;
  return <>{text.slice(0, idx)}<em>{s}</em>{text.slice(idx + s.length)}</>;
}

function UpdateBanner() {
  const ready = useUpdate() === "ready";
  if (isArchivedWeb()) {
    return <Banner action={t("common.web_open_latest")} onAction={openLatestWeb}>{t("home.compat_web_notice")}</Banner>;
  }
  return ready ? <Banner action={t("common.reload")} onAction={applyUpdate}>{t("home.update_ready")}</Banner> : null;
}

function HomeBanners({ vm, remote, go, quiet, hideClockSkew }: { vm: HomeViewModel; remote: Remote; go: Go; quiet?: boolean; hideClockSkew?: boolean }) {
  const host = useCoreHost(remote);
  let banners = quiet ? vm.banners.filter((b) => b.showInSidebar) : vm.banners;
  if (hideClockSkew) banners = banners.filter((b) => b.kind !== "clock_skew");
  const onBannerAction = (act: BannerAction) => {
    if (act === BannerAction.OPEN_SECURITY) go("settings/security");
    else if (act === BannerAction.RETRY_LOAD) host.homeRetryLoad();
  };
  return (
    <div className="home-banners">
      <UpdateBanner />
      <CoreBanners banners={banners} onAction={onBannerAction} />
      <DiskReminders remote={remote} go={go} />
    </div>
  );
}

function Headline({ vm, onDetails }: { vm?: HomeHeadlineView; onDetails?: () => void }) {
  const prevKind = useRef<HeadlineKind | undefined>(undefined);
  const [crossfade, setCrossfade] = useState(false);

  useEffect(() => {
    const kind = vm?.kind;
    if (prevKind.current === HeadlineKind.WAITING && kind !== undefined && kind !== HeadlineKind.WAITING) {
      setCrossfade(true);
      const timer = setTimeout(() => setCrossfade(false), 200);
      prevKind.current = kind;
      return () => clearTimeout(timer);
    }
    prevKind.current = kind;
    return undefined;
  }, [vm?.kind]);

  if (!vm) return null;
  const hlClass = crossfade ? "hl-wrap crossfade" : "hl-wrap";
  const subText = renderText(vm.sub);
  return (
    <div className={hlClass}>
      <h1 className="hl">{highlightTitle(renderText(vm.title), vm.highlightCount)}</h1>
      {(subText || vm.detailsAction) && (
        <div className={"hl-sub" + (vm.subError ? " err" : "") + (vm.subPath ? " path" : "")}>
          {vm.subPath && subText ? <PathText path={subText} /> : subText}
          {vm.detailsAction && onDetails && <button type="button" onClick={onDetails}>{t("common.details")}</button>}
        </div>
      )}
    </div>
  );
}

function HomeEmpty({ empty, onAddDevice, onStartFirst, onRetry }: { empty?: HomeEmptyView; onAddDevice: () => void; onStartFirst: (machineId: string) => void; onRetry: () => void }) {
  if (!empty || empty.kind === HomeEmptyKind.UNSPECIFIED || empty.kind === HomeEmptyKind.NONE || empty.kind === HomeEmptyKind.LOADING) return null;
  const msg = renderText(empty.message);
  return (
    <div className="home-note">
      {msg && <div>{msg}</div>}
      {empty.canAddDevice && <button type="button" className="btn pri" onClick={onAddDevice}>{t("home.add_device")}</button>}
      {empty.canStartFirst && <button type="button" className="btn pri" onClick={() => onStartFirst(empty.readyMachineId)}>{t("home.start_first")}</button>}
      {empty.canRetry && <button type="button" className="btn pri" onClick={onRetry}>{t("common.retry")}</button>}
    </div>
  );
}

function TopQuestionSlot({
  question,
  remote,
  onOpen,
  onOpenTerminal,
}: {
  question?: HomeQuestionCardView;
  remote?: Remote;
  onOpen: (sessionId: string) => void;
  onOpenTerminal: (sessionId: string) => void;
}) {
  // Pure visual state: 150ms spinner delay during SUBMITTING and 160ms collapse fade after Core's 900ms hold ends.
  const [showSpinner, setShowSpinner] = useState(false);
  const [exiting, setExiting] = useState<{ label: string; checked: boolean } | undefined>(undefined);
  const prevResolved = useRef<{ label: string; checked: boolean } | undefined>(undefined);

  const phase = question?.phase ?? HomeFocusPhase.IDLE;
  const sending = phase === HomeFocusPhase.SUBMITTING;
  const resolved =
    phase === HomeFocusPhase.RESOLVED_THIS_CLIENT || phase === HomeFocusPhase.RESOLVED_ELSEWHERE;

  useEffect(() => {
    if (!sending) {
      setShowSpinner(false);
      return;
    }
    const timer = setTimeout(() => setShowSpinner(true), 150);
    return () => clearTimeout(timer);
  }, [sending, question?.sessionId, question?.questionId, question?.pickedOptionNum]);

  useEffect(() => {
    if (resolved && question) {
      prevResolved.current = {
        label: renderText(question.resolutionText),
        checked: phase === HomeFocusPhase.RESOLVED_THIS_CLIENT,
      };
      setExiting(undefined);
      return;
    }
    if (!question && prevResolved.current) {
      const snap = prevResolved.current;
      prevResolved.current = undefined;
      setExiting(snap);
      const timer = setTimeout(() => setExiting(undefined), 160);
      return () => clearTimeout(timer);
    }
    if (question) {
      prevResolved.current = undefined;
      setExiting(undefined);
    }
    return undefined;
  }, [question, resolved, phase]);

  if (!question) {
    if (!exiting) return null;
    return (
      <div className="tc line q-exit" role="status">
        <div className="k">
          {exiting.checked && <Check />}
          <span>{exiting.label}</span>
        </div>
      </div>
    );
  }

  if (resolved) {
    return (
      <div className="tc line" role="status">
        <div className="k">
          {phase === HomeFocusPhase.RESOLVED_THIS_CLIENT && <Check />}
          <span>{renderText(question.resolutionText)}</span>
        </div>
      </div>
    );
  }

  const host = remote ? getCoreHost(remote) : undefined;
  const errMsg = renderText(question.errorText);
  const where = renderText(question.where);
  const rightMeta = !question.canAnswer
    ? renderText(question.offlineNote) || t("list_state.unlinked")
    : renderText(question.timeText);

  return (
    <div className="tc">
      <div className="k">
        <i />
        {renderText(question.badgeText) || t("dock.answer_title")}
        {rightMeta && <span>{rightMeta}</span>}
      </div>
      <h4>
        <button type="button" onClick={() => onOpen(question.sessionId)}>
          <span>{renderText(question.title)}</span>
          <ChevronRight />
        </button>
      </h4>
      {where && <div className="m">{where}</div>}
      {question.header && <div className="q-hdr">{question.header}</div>}
      <div className="q">{question.questionText}</div>
      <div className="q-opts">
        {question.options.map((opt) => {
          const isPicked = question.highlightedOptionNum === opt.optionNum;
          const cls = "q-opt" + (isPicked ? " picking" : sending ? " dimmed" : "");
          return (
            <button
              key={opt.optionNum}
              type="button"
              className={cls}
              disabled={!question.canAnswer || sending}
              onClick={() => host?.homeAnswerQuestion(question.sessionId, question.questionId, opt.optionNum)}
            >
              <div>
                <b>
                  {opt.label}
                  {opt.recommended ? ` · ${t("dock.recommended")}` : ""}
                </b>
                {opt.description && <small>{opt.description}</small>}
              </div>
              {sending && isPicked && showSpinner && <LoaderCircle />}
            </button>
          );
        })}
      </div>
      {errMsg && (
        <div className="q-err" role="alert">
          <span>{errMsg}</span>
          {question.canRetry && (
            <button
              type="button"
              onClick={() => host?.homeRetryAttention(question.sessionId, question.questionId)}
            >
              {t("common.retry")}
            </button>
          )}
        </div>
      )}
      <div className="q-foot">
        <span>{t("dock.none_fit")}</span>
        <button type="button" onClick={() => onOpenTerminal(question.sessionId)}>
          {t("home.question_answer_in_terminal")}
          <ChevronRight />
        </button>
      </div>
    </div>
  );
}

function TopApprovalActive({ card, remote, onOpen }: { card: AttentionCardView; remote: Remote; onOpen: () => void }) {
  const host = getCoreHost(remote);
  const reason = remote.approvalReasons.get(card.approvalId) ?? "";
  const handleHomeLayout = useCallback(
    (aid: string, ver: string, measured: boolean, overflows: boolean, atBottom: boolean, expanded?: boolean) => {
      host.sessionReportApprovalLayout(card.sessionId, aid, true, false, ver, measured, overflows, atBottom, expanded);
    },
    [host, card.sessionId],
  );
  return (
    <ApprovalCard
      approvalId={card.approvalId}
      kind={renderText(card.kindText)}
      body={card.body || card.toolName}
      description={card.description}
      truncated={card.truncated}
      isSkeleton={card.isSkeleton}
      alwaysLabel={renderText(card.alwaysLabel)}
      denyReasonPlaceholder={renderText(card.denyReasonPlaceholder)}
      timeText={renderText(card.time)}
      hot={card.hot}
      locked={card.locked}
      actions={card.actions}
      command={card.command}
      reason={reason}
      onReasonChange={(v) => {
        if (v) remote.approvalReasons.set(card.approvalId, v);
        else remote.approvalReasons.delete(card.approvalId);
        remote.touch();
      }}
      title={renderText(card.title)}
      where={renderText(card.where)}
      onOpen={onOpen}
      onReportLayout={handleHomeLayout}
      onDenying={(open) => host.homeEditApprovalDeny(card.sessionId, card.approvalId, open)}
      onResolve={(allow, why, always) => host.homeResolveApproval(card.sessionId, card.approvalId, allow, always, why)}
      onRetry={() => host.homeRetryAttention(card.sessionId, card.approvalId)}
      onAbandon={() => host.homeAbandonAttention(card.sessionId, card.approvalId)}
    />
  );
}

export function TopApproval({ card, remote, onOpen }: { card: AttentionCardView; remote?: Remote; onOpen: () => void }) {
  if (card.phase === HomeFocusPhase.RESOLVED_THIS_CLIENT || card.phase === HomeFocusPhase.RESOLVED_ELSEWHERE) {
    return (
      <div className="tc line" role="status">
        <div className="k">
          {card.phase === HomeFocusPhase.RESOLVED_THIS_CLIENT && <Check />}
          <span>{renderText(card.resolutionText)}</span>
        </div>
      </div>
    );
  }
  if (!remote) return <TopApprovalPreview card={card} onOpen={onOpen} />;
  return <TopApprovalActive card={card} remote={remote} onOpen={onOpen} />;
}

function TopApprovalPreview({ card, onOpen }: { card: AttentionCardView; onOpen: () => void }) {
  const timeText = renderText(card.time);
  const where = renderText(card.where);
  const alwaysLabel = renderText(card.alwaysLabel);
  return (
    <div className="tc">
      <div className="k"><i />{renderText(card.kindText)}{timeText && <span className={card.hot ? "hot" : undefined}>{timeText}</span>}</div>
      <h4><button type="button" onClick={onOpen}><span>{renderText(card.title)}</span><ChevronRight /></button></h4>
      {where && <div className="m">{where}</div>}
      {card.body && <pre className="cmd clamp">{card.body}</pre>}
      {alwaysLabel && <div className="ml">{alwaysLabel}</div>}
      <div className="btns"><button type="button" className="btn pri" onClick={onOpen}>{t("common.details")}</button></div>
    </div>
  );
}

/** One session row in the running/waiting list, driven by SessionRowView. */
export function SessionRow({ row, onSelect, last, fresh }: { row: SessionRowView; onSelect: () => void; last?: boolean; fresh?: boolean }) {
  const timeText = renderText(row.time);
  const second = renderText(row.secondLine) || renderText(row.preview);
  const meta = renderText(row.metaLine);
  return (
    <button type="button" className={"sess" + (last ? " last" : "") + (row.selected ? " sel" : "") + (fresh ? " fresh" : "")} onClick={onSelect}>
      <div className="gut"><StateMark kind={SESSION_MARKS[row.status] ?? "off"} /></div>
      <div className="sm">
        <div className="row1"><b>{renderText(row.title)}</b>{timeText && <span>{timeText}</span>}</div>
        {second && <div className="pv">{second}</div>}
        {(row.multipleAgents || meta) && <div className="mc">{row.multipleAgents && <AgentMark agent={row.agent} />}{meta}</div>}
      </div>
    </button>
  );
}

function EndedGroups({ groups, onOpenSession }: { groups: readonly EndedGroupView[]; onOpenSession: (sessionId: string) => void }) {
  return (
    <>
      {groups.map((g) => (
        <div key={g.groupKey}>
          <div className="sec d">{renderText(g.label)}</div>
          {g.items.map((row) => (
            <button key={row.sessionId} type="button" className={"old" + (row.selected ? " sel" : "")} onClick={() => onOpenSession(row.sessionId)}>
              <div className="sm"><span>{renderText(row.title)}</span><span>{renderText(row.right)}</span></div>
            </button>
          ))}
        </div>
      ))}
    </>
  );
}

function TailRow({ tail, onLoadMore, onRetry }: { tail?: TailRowView; onLoadMore?: () => void; onRetry: () => void }) {
  const ref = useRef<HTMLDivElement>(null);
  const lastToken = useRef("");
  const onLoadMoreRef = useRef(onLoadMore);
  onLoadMoreRef.current = onLoadMore;
  const token = tail?.autoLoadToken ?? "";

  useEffect(() => {
    if (!token || !onLoadMoreRef.current || typeof IntersectionObserver === "undefined") return;
    const el = ref.current;
    if (!el) return;
    const obs = new IntersectionObserver((entries) => {
      if (entries.some((e) => e.isIntersecting) && lastToken.current !== token) {
        lastToken.current = token;
        onLoadMoreRef.current?.();
      }
    });
    obs.observe(el);
    return () => obs.disconnect();
  }, [token]);

  if (!tail || tail.kind === TailKind.UNSPECIFIED) return null;
  const summary = renderText(tail.summaryText);
  const body = renderText(tail.text);
  if (!summary && !body) return null;
  let content: ReactNode = null;
  if (body) {
    if (tail.canLoadMore && onLoadMore) {
      content = <button type="button" className="tail" onClick={onLoadMore}>{body}</button>;
    } else if (tail.retry) {
      content = <div className="tail">{body} <button type="button" onClick={onRetry}>{t("common.retry")}</button></div>;
    } else {
      content = <div className="tail">{body}</div>;
    }
  }
  return (
    <div ref={ref}>
      {summary && <div className="tail">{summary}</div>}
      {content}
    </div>
  );
}

function ScopeMenuSheet({ rows, anchor, onSelectScope, onManageProjects, onClose }: { rows: readonly ScopeRowView[]; anchor?: React.RefObject<HTMLElement | null>; onSelectScope: (scopeKey: string) => void; onManageProjects: () => void; onClose: () => void }) {
  return (
    <Sheet onClose={onClose} anchor={anchor} className={anchor ? "with-head" : undefined} title={t("home.choose_scope")}>
      <div className="plist">
        <div className="grp">
          {rows.map((r) => {
            const name = renderText(r.name);
            const sub = renderText(r.subtitle);
            return (
              <button key={r.allProjects ? "__all__" : r.key} type="button" className="pi" onClick={() => { onSelectScope(r.allProjects ? "" : r.key); onClose(); }}>
                <Avatar name={name} all={r.allProjects} />
                <div className="pn"><b>{name}</b>{sub && <small className={r.allOffline ? "off" : undefined}>{sub}</small>}</div>
                {r.checked && <span className="ck"><Check /></span>}
              </button>
            );
          })}
        </div>
        <div className="grp">
          <button type="button" className="pi add" onClick={() => { onClose(); onManageProjects(); }}>{t("home.manage_projects")}<ChevronRight className="chev" /></button>
        </div>
      </div>
    </Sheet>
  );
}

function FilterBar({ query, onChange }: { query: string; onChange: (q: string) => void }) {
  return (
    <div className="find">
      <Search />
      <input value={query} onChange={(e) => onChange(e.target.value)} placeholder={t("home.filter_title")} aria-label={t("home.filter_title")} />
      {query && <button type="button" className="x" aria-label={t("home.clear_filter")} onClick={() => onChange("")}><X /></button>}
    </div>
  );
}

function ScheduleBadges({ attention, hasNew }: { attention: number; hasNew: boolean }) {
  if (attention > 0) return <span className="schedule-attention-badge" aria-label={t("home.ios_badge_tasks", { count: attention })}>{attention > 99 ? "99+" : attention}</span>;
  if (hasNew) return <span className="schedule-new-badge" aria-label={t("home.ios_new_results")} />;
  return null;
}

/** Pure phone Home screen rendered directly from HomeViewModel. */
export function HomeView(p: {
  vm: HomeViewModel;
  remote?: Remote;
  onSelectScope: (scopeKey: string) => void;
  onSetFilter: (query: string) => void;
  onOpenSession: (sessionId: string) => void;
  onOpenSessionTerminal?: (sessionId: string) => void;
  onOpenSettings: () => void;
  onManageProjects: () => void;
  onAddDevice: () => void;
  onStart: (machineId?: string) => void;
  onLoadMoreEnded: () => void;
  onRetryLoad: () => void;
  onOpenDetails: () => void;
  banners?: ReactNode;
  connBar?: ReactNode;
  bottomBar?: ReactNode;
}) {
  const { vm, remote } = p;
  const [scopeOpen, setScopeOpen] = useState(false);
  const [allTodo, setAllTodo] = useState(false);
  const [allLive, setAllLive] = useState(false);
  const scopeTitle = renderText(vm.scopeTitle) || t("home.all_projects");
  const isAllScope = !vm.scopeKey;
  const card = vm.topAttentionCard;
  const qCard = !card ? vm.topAttentionQuestion : undefined;
  const showTopCard = Boolean(card && card.sessionId);
  const restAttention = vm.attention.filter((a) => !a.promotedToTop);
  const shownAttention = !allTodo && vm.attentionFoldLimit > 0 ? restAttention.slice(0, vm.attentionFoldLimit) : restAttention;
  const hiddenAttention = restAttention.length - shownAttention.length;
  const shownRunning = !allLive && vm.runningFoldLimit > 0 ? vm.running.slice(0, vm.runningFoldLimit) : vm.running;
  const hiddenRunning = vm.running.length - shownRunning.length;
  const fresh = useFresh(shownRunning.map((r) => r.sessionId), vm.headline?.kind !== HeadlineKind.UNSPECIFIED);

  return (
    <div className="page">
      <div className="body under-bar">
        <div className="tbar">
          {vm.scopeSelectable ? (
            <button type="button" className="gcap glass scope" aria-label={t("home.scope_label", { name: scopeTitle })} onClick={() => setScopeOpen(true)}>
              <Avatar name={scopeTitle} size="xs" all={isAllScope} /><b>{scopeTitle}</b><ChevronDown />
            </button>
          ) : (
            <div className="gcap glass scope"><Avatar name={scopeTitle} size="xs" all={isAllScope} /><b>{scopeTitle}</b></div>
          )}
          <div className="sp" />
          <GlassButton label={t("common.settings")} onClick={p.onOpenSettings}><Settings /></GlassButton>
        </div>
        {p.connBar}
        <Headline vm={vm.headline} onDetails={p.onOpenDetails} />
        {p.banners}
        <HomeEmpty empty={vm.empty} onAddDevice={p.onAddDevice} onStartFirst={p.onStart} onRetry={p.onRetryLoad} />
        {vm.canFilter && <FilterBar query={vm.filterQuery} onChange={p.onSetFilter} />}
        {showTopCard && card && <TopApproval card={card} remote={remote} onOpen={() => p.onOpenSession(card.sessionId)} />}
        {!showTopCard && (
          <TopQuestionSlot
            question={qCard}
            remote={remote}
            onOpen={p.onOpenSession}
            onOpenTerminal={p.onOpenSessionTerminal ?? p.onOpenSession}
          />
        )}
        {shownAttention.length > 0 && (
          <div className="pl">
            {shownAttention.map((row) => {
              const summary = renderText(row.summary);
              return (
                <button key={row.sessionId} type="button" className="pr" onClick={() => p.onOpenSession(row.sessionId)}>
                  <StateMark kind="wait" /><div className="nb"><b>{renderText(row.title)}</b>{summary && <span>{summary}</span>}</div><ChevronRight className="chev" />
                </button>
              );
            })}
            {hiddenAttention > 0 && <button type="button" className="pr all" onClick={() => setAllTodo(true)}>{t("home.more_waiting", { count: hiddenAttention })}</button>}
          </div>
        )}
        {shownRunning.length > 0 && (
          <>
            <div className="sec">{t("home.live")}<span>{vm.running.length}</span></div>
            {shownRunning.map((row, idx) => (
              <SessionRow key={row.sessionId} row={row} last={idx === shownRunning.length - 1 && hiddenRunning === 0} fresh={fresh(row.sessionId)} onSelect={() => p.onOpenSession(row.sessionId)} />
            ))}
            {hiddenRunning > 0 && <button type="button" className="more-row" onClick={() => setAllLive(true)}>{t("home.more_live", { count: hiddenRunning })}<ChevronRight /></button>}
          </>
        )}
        <EndedGroups groups={vm.endedGroups} onOpenSession={p.onOpenSession} />
        <TailRow tail={vm.endedTail} onLoadMore={p.onLoadMoreEnded} onRetry={p.onRetryLoad} />
      </div>
      <div className="edge-b" />
      {p.bottomBar}
      {scopeOpen && <ScopeMenuSheet rows={vm.scopeMenu} onSelectScope={p.onSelectScope} onManageProjects={p.onManageProjects} onClose={() => setScopeOpen(false)} />}
    </div>
  );
}

/** Connected phone Home screen wired to CoreHost. */
export function Home({ remote, go }: { remote: Remote; go: Go }) {
  const host = useCoreHost(remote, go);
  const vm = useHomeView(host);
  const [connOpen, setConnOpen] = useState(false);
  const [picking, setPicking] = useState(false);

  const startTask = () => {
    if (vm.scopeKey) { remote.focusProject = vm.scopeKey; go("p/" + encodeURIComponent(vm.scopeKey)); }
    else setPicking(true);
  };

  return (
    <>
      <HomeView
        vm={vm}
        remote={remote}
        onSelectScope={host.homeSetScope}
        onSetFilter={host.homeSetFilter}
        onOpenSession={(sid) => go("s/" + encodeURIComponent(sid))}
        onOpenSessionTerminal={(sid) => {
          remote.termFirst.add(sid);
          go("s/" + encodeURIComponent(sid));
        }}
        onOpenSettings={() => go("settings")}
        onManageProjects={() => go("projects")}
        onAddDevice={() => go("devices")}
        onStart={startTask}
        onLoadMoreEnded={() => host.homeLoadMoreEnded()}
        onRetryLoad={() => host.homeRetryLoad()}
        onOpenDetails={() => setConnOpen(true)}
        connBar={<ConnBar remote={remote} />}
        banners={<HomeBanners vm={vm} remote={remote} go={go} hideClockSkew />}
        bottomBar={<BottomBar remote={remote} active="sessions" waiting={vm.waitingTotal} canStart={vm.canStart && vm.connection?.state === ConnState.CONNECTED} onStart={startTask} go={go} />}
      />
      {picking && <NewFlow remote={remote} go={go} onClose={() => setPicking(false)} />}
      {connOpen && <ConnCheck remote={remote} onClose={() => setConnOpen(false)} />}
    </>
  );
}

/** Pure desktop Sidebar view driven by HomeViewModel. */
export function SidebarView(p: {
  vm: HomeViewModel;
  selected?: string;
  tasks?: boolean;
  scheduleSidebar?: ReactNode;
  scheduleAttention?: number;
  scheduleNew?: boolean;
  canCreateSchedule?: boolean;
  settingsActive?: boolean;
  onSelectScope: (scopeKey: string) => void;
  onSetFilter: (query: string) => void;
  onSelectSession: (sessionId: string) => void;
  onNewTask: () => void;
  onNewSchedule?: () => void;
  onToggleTasks: (showTasks: boolean) => void;
  onOpenSettings: () => void;
  onManageProjects: () => void;
  onOpenConnCheck: () => void;
  onLoadMoreEnded: () => void;
  onRetryLoad: () => void;
  banners?: ReactNode;
}) {
  const { vm, selected, tasks = false } = p;
  const [scopeOpen, setScopeOpen] = useState(false);
  const scopeBtn = useRef<HTMLButtonElement>(null);
  const scopeTitle = renderText(vm.scopeTitle) || t("home.all_projects");
  const isAllScope = !vm.scopeKey;
  const connText = renderText(vm.connection?.sidebarBadgeText);
  const fresh = useFresh(vm.running.map((r) => r.sessionId), vm.headline?.kind !== HeadlineKind.UNSPECIFIED);

  return (
    <aside className="side">
      <div className="side-top">
        {tasks ? (
          <span className="side-title">{t("home.schedules_tab")}</span>
        ) : (
          <button ref={scopeBtn} type="button" className={"scp" + (scopeOpen ? " open" : "")} disabled={!vm.scopeSelectable} aria-label={t("home.scope_label", { name: scopeTitle })} onClick={() => vm.scopeSelectable && setScopeOpen((o) => !o)}>
            <Avatar name={scopeTitle} size="xs" all={isAllScope} /><b>{scopeTitle}</b><ChevronDown />
          </button>
        )}
        <div className="sp" />
        {tasks ? (
          <button type="button" className="mini" disabled={p.canCreateSchedule === false} onClick={p.onNewSchedule ?? p.onNewTask}><Plus />{t("home.new_schedule")}</button>
        ) : (
          <button type="button" className="ib" aria-label={t("home.new_task")} disabled={!vm.canStart} onClick={p.onNewTask}><Plus /></button>
        )}
      </div>
      {!tasks && vm.canFilter && <FilterBar query={vm.filterQuery} onChange={p.onSetFilter} />}
      {tasks && p.scheduleSidebar ? p.scheduleSidebar : (
        <div className="scroll">
          {p.banners}
          {vm.attention.length > 0 && (
            <>
              <div className="sec">{t("home.pending_label", { count: vm.attention.length })}</div>
              {vm.attention.map((row) => (
                <button key={row.sessionId} type="button" className={"sess" + (selected === row.sessionId ? " sel" : "")} onClick={() => p.onSelectSession(row.sessionId)}>
                  <div className="gut"><StateMark kind="wait" /></div>
                  <div className="sm"><div className="row1"><b>{renderText(row.title)}</b></div>{row.summary && <div className="pv">{renderText(row.summary)}</div>}</div>
                </button>
              ))}
            </>
          )}
          {vm.running.length > 0 && (
            <>
              <div className="sec">{t("home.live")}</div>
              {vm.running.map((row, idx) => (
                <SessionRow key={row.sessionId} row={selected && row.sessionId === selected ? { ...row, selected: true } : row} last={idx === vm.running.length - 1} fresh={fresh(row.sessionId)} onSelect={() => p.onSelectSession(row.sessionId)} />
              ))}
            </>
          )}
          {!vm.filterQuery && vm.attention.length === 0 && vm.running.length === 0 && vm.endedGroups.length === 0 && vm.empty?.message && (
            <div className={vm.empty.kind === HomeEmptyKind.LOADING ? "home-note late" : "home-note"}>{renderText(vm.empty.message)}</div>
          )}
          <EndedGroups groups={vm.endedGroups} onOpenSession={p.onSelectSession} />
          <TailRow tail={vm.endedTail} onLoadMore={p.onLoadMoreEnded} onRetry={p.onRetryLoad} />
        </div>
      )}
      {connText && (
        <button type="button" className="conn" aria-label={t("home.connection_label", { state: connText })} title={t("home.connection_check")} onClick={p.onOpenConnCheck}>
          <StateMark kind={connMark(vm.connection)} /><span>{connText}</span>
        </button>
      )}
      <div className="sfoot">
        <Segmented label={t("home.sessions_or_schedules")} value={tasks ? "tasks" : "sessions"} onChange={(v) => p.onToggleTasks(v === "tasks")} options={[{ value: "sessions", label: t("home.sessions_tab") }, { value: "tasks", label: <>{t("home.schedules_tab")}<ScheduleBadges attention={p.scheduleAttention ?? 0} hasNew={!!p.scheduleNew} /></> }]} />
        <button type="button" className={"ib" + (p.settingsActive ? " on" : "")} aria-label={t("common.settings")} onClick={p.onOpenSettings}><Settings /></button>
      </div>
      {scopeOpen && <ScopeMenuSheet rows={vm.scopeMenu} anchor={scopeBtn} onSelectScope={p.onSelectScope} onManageProjects={p.onManageProjects} onClose={() => setScopeOpen(false)} />}
    </aside>
  );
}

/** Connected wide sidebar backed by CoreHost. */
export function Sidebar({ remote, selected, project, active = "sessions", selectedTask, go }: { remote: Remote; selected?: string; project?: string; active?: "sessions" | "tasks" | "settings"; selectedTask?: string; go: Go }) {
  useRemote(remote);
  const host = useCoreHost(remote, go);
  const vm = useHomeView(host);
  const schedVm = useSchedulesView(host, 1);
  const [connOpen, setConnOpen] = useState(false);
  const showTasks = active === "tasks";

  useEffect(() => { host.homeSelectSession(selected ?? ""); }, [host, selected]);

  const activeScope = project ?? vm.scopeKey;

  return (
    <>
      <SidebarView
        vm={vm}
        selected={selected}
        tasks={showTasks}
        scheduleSidebar={showTasks ? <SchedulesPage remote={remote} go={go} sidebar selected={selectedTask} /> : undefined}
        scheduleAttention={schedVm.attentionCount}
        scheduleNew={schedVm.hasNewResults}
        canCreateSchedule={schedVm.canCreate}
        settingsActive={active === "settings"}
        onSelectScope={(scopeKey) => { host.homeSetScope(scopeKey); if (project !== undefined) go(""); }}
        onSetFilter={host.homeSetFilter}
        onSelectSession={(sid) => go("s/" + encodeURIComponent(sid))}
        onNewTask={() => go(activeScope ? "p/" + encodeURIComponent(activeScope) : "")}
        onNewSchedule={() => go("tasks/new")}
        onToggleTasks={(on) => go(on ? "tasks" : "")}
        onOpenSettings={() => go("settings")}
        onManageProjects={() => go("projects")}
        onOpenConnCheck={() => setConnOpen(true)}
        onLoadMoreEnded={() => host.homeLoadMoreEnded()}
        onRetryLoad={() => host.homeRetryLoad()}
        banners={<HomeBanners vm={vm} remote={remote} go={go} quiet />}
      />
      {connOpen && <ConnCheck remote={remote} onClose={() => setConnOpen(false)} />}
    </>
  );
}

/** Wide main area: start a new session directly (for all projects or a picked project). */
export function WideHome({ remote, go, project }: { remote: Remote; go: Go; project?: string }) {
  const host = useCoreHost(remote, go);
  const homeVm = useHomeView(host, 1);
  const scopedProject = project || homeVm.scopeKey;
  const [draftKey, setDraftKey] = useState("");
  const projectKey = scopedProject || draftKey;
  const newVm = useNewSessionView(host, projectKey);
  const hiddenNotice = useProjectView(host, projectKey, false).detail?.hiddenNotice;
  const [picking, setPicking] = useState(false);

  useEffect(() => {
    if (draftKey && (scopedProject || (!newVm.drafting && !hiddenNotice?.active))) setDraftKey("");
  }, [draftKey, scopedProject, newVm.drafting, hiddenNotice?.active]);

  if (!homeVm.canStart) {
    const blocking = homeVm.banners.filter((b) => b.blocksLoadingSkeleton);
    const loadBanners = homeVm.banners.filter((b) => b.showInEmpty);
    const onEmptyBannerAction = (act: BannerAction) => {
      if (act === BannerAction.RETRY_LOAD) host.homeRetryLoad();
      else if (act === BannerAction.OPEN_SECURITY) go("settings/security");
    };
    if (homeVm.empty?.kind === HomeEmptyKind.LOADING || homeVm.empty?.kind === HomeEmptyKind.NONE) {
      return <div className="page wnew"><div className="wstart">{blocking.length > 0 ? <CoreBanners banners={blocking} onAction={onEmptyBannerAction} /> : <div data-late="1"><Skeleton /></div>}</div></div>;
    }
    return (
      <div className="page wnew">
        <div className="wstart">
          <Headline vm={homeVm.headline} />
          <div className="home-banners"><CoreBanners banners={loadBanners} onAction={onEmptyBannerAction} /></div>
          <HomeEmpty empty={homeVm.empty} onAddDevice={() => go("devices")} onStartFirst={() => {}} onRetry={() => host.homeRetryLoad()} />
        </div>
      </div>
    );
  }
  return (
    <div className="page wnew">
      <NewBox
        remote={remote}
        projectKey={projectKey}
        go={go}
        variant="start"
        fixed={Boolean(scopedProject)}
        onPickProject={scopedProject ? undefined : () => setPicking(true)}
        notice={hiddenNotice?.active ? <RemovedNotice notice={hiddenNotice} onReadd={() => host.projectToggleHide(projectKey)} /> : undefined}
        onDraft={() => { if (!scopedProject && newVm.projectKey) setDraftKey(newVm.projectKey); }}
      />
      {picking && <NewFlow remote={remote} go={go} onClose={() => setPicking(false)} onPicked={(key) => { setPicking(false); host.homeSetScope(key); }} />}
    </div>
  );
}

interface BottomBarAction { label: string; icon: ReactNode; onClick: () => void; disabled?: boolean; }

/** Floating bottom tabs + primary pill on phone. */
export function BottomBar(p: { remote: Remote; active: "sessions" | "tasks"; action?: BottomBarAction; waiting?: number; canStart?: boolean; onStart?: () => void; go: Go }) {
  const host = useCoreHost(p.remote, p.go);
  const vm = useHomeView(host, 1);
  const schedVm = useSchedulesView(host, 1);
  const waiting = p.waiting ?? vm.waitingTotal;
  const canStart = p.canStart ?? (vm.canStart && vm.connection?.state === ConnState.CONNECTED);
  const prevWaiting = useRef(waiting);
  const [exitingBadge, setExitingBadge] = useState(undefined as number | undefined);

  useEffect(() => {
    if (prevWaiting.current > 0 && waiting === 0) {
      setExitingBadge(prevWaiting.current);
      const timer = setTimeout(() => setExitingBadge(undefined), 120);
      prevWaiting.current = waiting;
      return () => clearTimeout(timer);
    }
    if (waiting > 0) setExitingBadge(undefined);
    prevWaiting.current = waiting;
    return undefined;
  }, [waiting]);

  const badgeNum = waiting ? waiting : exitingBadge;

  return (
    <div className="bbar">
      <div className="tabs glass">
        <button type="button" className={p.active === "sessions" ? "on" : undefined} onClick={() => p.go("")}>
          <MessageCircle />{t("home.sessions_tab")}{badgeNum !== undefined && <span className={"count" + (waiting === 0 ? " exit" : "")}>{badgeNum > 99 ? "99+" : badgeNum}</span>}
        </button>
        <button type="button" className={p.active === "tasks" ? "on" : undefined} onClick={() => p.go("tasks")}>
          <Clock />{t("home.schedules_tab")}<ScheduleBadges attention={schedVm.attentionCount} hasNew={schedVm.hasNewResults} />
        </button>
      </div>
      <button type="button" className="fab" disabled={p.action ? p.action.disabled : !canStart} onClick={p.action ? p.action.onClick : p.onStart}>
        {p.action ? p.action.icon : <Plus />}{p.action ? p.action.label : t("home.new_task")}
      </button>
    </div>
  );
}
