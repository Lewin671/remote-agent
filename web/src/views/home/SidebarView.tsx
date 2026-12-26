import { useEffect, useRef, useState, type ReactNode } from "react";
import { useCoreHost, useHomeView, useSchedulesView, type Go } from "../../core/host";
import { renderText } from "../../core/text";
import {
  ConnState,
  HeadlineKind,
  HomeEmptyKind,
  type HomeViewModel,
} from "../../gen/remoteagent/core/v1/home_view_pb";
import { t } from "../../i18n";
import { ChevronDown, Plus, Search, Settings, SquarePen } from "../../icons";
import { useFresh } from "../../motion";
import type { Remote } from "../../remote";
import { Segmented, StateMark, useRemote } from "../../ui";
import { ConnCheck } from "../ConnCheck";
import { NewFlow } from "../NewSession";
import { SchedulesPage } from "../Schedules";
import {
  resolveSessionListMenu,
  ScopeMenuSheet,
  SessionListActionModals,
  type ActiveSessionListMenu,
} from "./HomeMenus";
import { AttentionSidebarRow, connMark, EndedGroups, FilterBar, SessionRow, TabDot, TailRow } from "./HomeTile";
import { HomeBanners } from "./HomeView";

/** Pure desktop Sidebar view driven by HomeViewModel. */
export function SidebarView(p: {
  vm: HomeViewModel;
  remote?: Remote;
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
  onOpenSessionTerminal?: (sessionId: string) => void;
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
  const { vm, remote, selected, tasks = false } = p;
  const emptyNote = renderText(vm.empty?.sidebarNote);
  const [scopeOpen, setScopeOpen] = useState(false);
  const [searchOpen, setSearchOpen] = useState(false);
  const [rowMenu, setRowMenu] = useState<ActiveSessionListMenu | undefined>(undefined);
  const [renamingSid, setRenamingSid] = useState("");
  const [endingSid, setEndingSid] = useState("");
  const resolvedRowMenu = resolveSessionListMenu(vm, rowMenu);

  useEffect(() => {
    if (rowMenu && !resolvedRowMenu) setRowMenu(undefined);
  }, [rowMenu, resolvedRowMenu]);
  const scopeBtn = useRef<HTMLButtonElement>(null);
  const scopeTitle = renderText(vm.scopeTitle);
  const connText = renderText(vm.connection?.sidebarBadgeText);
  const runningIds = vm.running.map((r) => r.sessionId);
  const fresh = useFresh(runningIds, vm.headline?.kind !== HeadlineKind.UNSPECIFIED);

  const showInlineFilter = !tasks && (searchOpen || Boolean(vm.filterQuery));
  const canShowSearchBtn = Boolean(vm.canFilter || vm.attention.length || vm.running.length || vm.endedGroups.length);
  const canStartTask = vm.canStart && (!vm.connection || vm.connection.state === ConnState.CONNECTED);

  const sessionsDot = vm.sessionsTabDot;
  const schedulesDot = vm.schedulesTabDot;
  const waitingHeading = renderText(vm.waitingSectionTitle);
  const filterTitle = t("home.filter_title");
  const connCheckTitle = t("home.connection_check");
  const settingsBtnCls = "ib" + (p.settingsActive ? " on" : "");
  const btnType = "button" as const;

  const openRowMenu = (sessionId: string, el: HTMLElement) => {
    const r = el.getBoundingClientRect();
    const candidate: ActiveSessionListMenu = {
      sessionId,
      kind: "row",
      rect: { left: r.left, top: r.top, bottom: r.bottom, width: r.width, height: r.height },
    };
    if (!resolveSessionListMenu(vm, candidate)) return;
    setRowMenu(candidate);
  };

  let topContent: ReactNode;
  if (tasks) {
    topContent = (
      <>
        <span className="side-title">{t("home.schedules_tab")}</span>
        <div className="sp" />
        <button type={btnType} className="mini" disabled={p.canCreateSchedule === false} onClick={p.onNewSchedule ?? p.onNewTask}>
          <Plus />{t("home.new_schedule")}
        </button>
      </>
    );
  } else if (showInlineFilter) {
    topContent = (
      <FilterBar
        query={vm.filterQuery}
        autoFocus={searchOpen}
        onChange={p.onSetFilter}
        onClose={() => { setSearchOpen(false); }}
      />
    );
  } else {
    topContent = (
      <>
        {vm.scopeSelectable ? (
          <button
            ref={scopeBtn}
            type={btnType}
            className={"scp" + (scopeOpen ? " open" : "")}
            aria-label={t("home.scope_label", { name: scopeTitle })}
            onClick={() => { setScopeOpen((o) => !o); }}
          >
            <b>{scopeTitle}</b>
            <ChevronDown />
          </button>
        ) : (
          <div className="scp static">
            <b>{scopeTitle}</b>
          </div>
        )}
        <div className="sp" />
        {canShowSearchBtn && (
          <button
            type={btnType}
            className="ib side-seek"
            onClick={() => { setSearchOpen(true); }}
            aria-label={filterTitle}
            title={filterTitle}
          >
            <Search />
          </button>
        )}
        <button type={btnType} className="mini" disabled={!canStartTask} onClick={p.onNewTask}>
          <SquarePen />{t("home.new_task")}
        </button>
      </>
    );
  }

  return (
    <aside className="side">
      <div className={showInlineFilter ? "side-top searching" : "side-top"}>{topContent}</div>
      {tasks && p.scheduleSidebar ? p.scheduleSidebar : (
        <div className="scroll">
          {p.banners}
          {Boolean(vm.attention.length) && (
            <>
              {Boolean(waitingHeading) && <div className="sec">{waitingHeading}</div>}
              {vm.attention.map((row) => (
                <AttentionSidebarRow
                  key={row.sessionId}
                  row={row}
                  selected={selected ? selected === row.sessionId : row.selected}
                  onSelect={() => { p.onSelectSession(row.sessionId); }}
                  onOpenMenu={openRowMenu}
                  menuOpen={resolvedRowMenu?.sessionId === row.sessionId}
                />
              ))}
            </>
          )}
          {Boolean(vm.running.length) && (
            <>
              <div className="sec">{t("home.live")}</div>
              {vm.running.map((row, idx) => (
                <SessionRow
                  key={row.sessionId}
                  row={selected ? { ...row, selected: row.sessionId === selected } : row}
                  last={idx === vm.running.length - 1}
                  fresh={fresh(row.sessionId)}
                  onSelect={() => { p.onSelectSession(row.sessionId); }}
                  onOpenMenu={openRowMenu}
                  menuOpen={resolvedRowMenu?.sessionId === row.sessionId}
                />
              ))}
            </>
          )}
          {!vm.filterQuery && vm.attention.length === 0 && vm.running.length === 0 && vm.endedGroups.length === 0 && emptyNote && (
            <div className={vm.empty?.kind === HomeEmptyKind.LOADING ? "home-note late" : "home-note"}>{emptyNote}</div>
          )}
          <EndedGroups groups={vm.endedGroups} onOpenSession={p.onSelectSession} />
          <TailRow tail={vm.endedTail} onLoadMore={p.onLoadMoreEnded} onRetry={p.onRetryLoad} />
        </div>
      )}
      {connText && (
        <button type={btnType} className="conn" onClick={p.onOpenConnCheck} aria-label={t("home.connection_label", { state: connText })} title={connCheckTitle}>
          <StateMark kind={connMark(vm.connection)} /><span>{connText}</span>
        </button>
      )}
      <div className="sfoot">
        <Segmented
          value={tasks ? "tasks" : "sessions"}
          onChange={(v) => { p.onToggleTasks(v === "tasks"); }}
          options={[
            { value: "sessions", label: <>{t("home.sessions_tab")}{tasks && <TabDot kind={sessionsDot} count={vm.waitingTotal || vm.attention.length} />}</> },
            { value: "tasks", label: <>{t("home.schedules_tab")}{!tasks && <TabDot kind={schedulesDot} count={p.scheduleAttention} isSchedules />}</> },
          ]}
          label={t("home.sessions_or_schedules")}
        />
        <button type={btnType} className={settingsBtnCls} onClick={p.onOpenSettings} aria-label={t("common.settings")}><Settings /></button>
      </div>
      {scopeOpen && <ScopeMenuSheet rows={vm.scopeMenu} anchor={scopeBtn} onSelectScope={p.onSelectScope} onManageProjects={p.onManageProjects} onClose={() => { setScopeOpen(false); }} />}
      <SessionListActionModals
        activeMenu={resolvedRowMenu}
        renamingSid={renamingSid}
        endingSid={endingSid}
        remote={remote}
        onOpenTerminal={p.onOpenSessionTerminal ?? p.onSelectSession}
        onRequestRename={(sid) => { setRenamingSid(sid); }}
        onRequestEnd={(sid) => { setEndingSid(sid); }}
        onCloseMenu={() => { setRowMenu(undefined); }}
        onCloseRename={() => { setRenamingSid(""); }}
        onCloseEnd={() => { setEndingSid(""); }}
      />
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
  const [picking, setPicking] = useState(false);
  const showTasks = active === "tasks";

  useEffect(() => { host.homeSelectSession(selected ?? ""); }, [host, selected]);

  const activeScope = project ?? vm.scopeKey;

  return (
    <>
      <SidebarView
        vm={vm}
        remote={remote}
        selected={selected}
        tasks={showTasks}
        scheduleSidebar={showTasks ? <SchedulesPage remote={remote} go={go} sidebar selected={selectedTask} /> : undefined}
        scheduleAttention={schedVm.attentionCount}
        scheduleNew={schedVm.hasNewResults}
        canCreateSchedule={schedVm.canCreate}
        settingsActive={active === "settings"}
        onSelectScope={(scopeKey) => { host.homeSetScope(scopeKey); if (project !== undefined) go(""); }}
        onSetFilter={host.homeSetFilter}
        onSelectSession={(sid) => { go("s/" + encodeURIComponent(sid)); }}
        onOpenSessionTerminal={(sid) => {
          remote.termFirst.add(sid);
          go("s/" + encodeURIComponent(sid));
        }}
        onNewTask={() => {
          if (!activeScope && !vm.sidebarProjects?.pinned.length && !vm.sidebarProjects?.others.length) setPicking(true);
          else go(activeScope ? "p/" + encodeURIComponent(activeScope) : "");
        }}
        onNewSchedule={() => { go("tasks/new"); }}
        onToggleTasks={(on) => { go(on ? "tasks" : ""); }}
        onOpenSettings={() => { go("settings"); }}
        onManageProjects={() => { go("projects"); }}
        onOpenConnCheck={() => { setConnOpen(true); }}
        onLoadMoreEnded={() => { host.homeLoadMoreEnded(); }}
        onRetryLoad={() => { host.homeRetryLoad(); }}
        banners={<HomeBanners vm={vm} remote={remote} go={go} quiet />}
      />
      {picking && <NewFlow remote={remote} go={go} onClose={() => { setPicking(false); }} onPicked={(key) => { setPicking(false); remote.focusProject = key; host.homeSetScope(key); go(""); }} />}
      {connOpen && <ConnCheck remote={remote} onClose={() => { setConnOpen(false); }} />}
    </>
  );
}
