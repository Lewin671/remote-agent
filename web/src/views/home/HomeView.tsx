import { useEffect, useState, type ReactNode } from "react";
import { isArchivedWeb, openLatestWeb } from "../../compat-web";
import { useCoreHost, useHomeView, useNewSessionView, useSchedulesView, type Go } from "../../core/host";
import { renderText } from "../../core/text";
import {
  BannerAction,
  ConnState,
  HomeEmptyKind,
  type HomeTileView,
  type HomeViewModel,
} from "../../gen/remoteagent/core/v1/home_view_pb";
import { NoticeKind } from "../../gen/remoteagent/core/v1/new_session_view_pb";
import { t } from "../../i18n";
import { ChevronDown, Clock, CloudOff, LoaderCircle, MessageCircle, Settings, SquarePen } from "../../icons";
import type { Remote } from "../../remote";
import { Banner, GlassButton, Skeleton } from "../../ui";
import { applyUpdate, useUpdate } from "../../update";
import { ConnCheck } from "../ConnCheck";
import { DiskReminders } from "../DiskReminders";
import { NewBox, NewFlow } from "../NewSession";
import { CoreBanners } from "../Projects";
import {
  resolveSessionListMenu,
  ScopeMenuSheet,
  SessionListActionModals,
  type ActiveSessionListMenu,
} from "./HomeMenus";
import { EndedGroups, FilterBar, HomeEmpty, HomeTile, TabDot, TailRow } from "./HomeTile";

function HomeUpdateNotice() {
  const ready = useUpdate() === "ready";
  if (isArchivedWeb()) {
    return <Banner action={t("common.web_open_latest")} onAction={openLatestWeb}>{t("home.compat_web_notice")}</Banner>;
  }
  return ready ? <Banner action={t("common.reload")} onAction={applyUpdate}>{t("home.update_ready")}</Banner> : null;
}

export function HomeBanners({ vm, remote, go, quiet }: { vm: HomeViewModel; remote: Remote; go: Go; quiet?: boolean }) {
  const host = useCoreHost(remote);
  const banners = quiet ? vm.banners.filter((b) => b.showInSidebar || b.action === BannerAction.RETRY_LOAD) : vm.banners;
  const onBannerAction = (act: BannerAction) => {
    if (act === BannerAction.OPEN_SECURITY) go("settings/security");
    else if (act === BannerAction.RETRY_LOAD) host.homeRetryLoad();
  };
  return (
    <div className="home-banners">
      <HomeUpdateNotice />
      <CoreBanners banners={banners} onAction={onBannerAction} />
      <DiskReminders remote={remote} go={go} />
    </div>
  );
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
  bottomBar?: ReactNode;
}) {
  const { vm, remote } = p;
  const [scopeOpen, setScopeOpen] = useState(false);
  const [tileMenu, setTileMenu] = useState<ActiveSessionListMenu | undefined>(undefined);
  const [renamingSid, setRenamingSid] = useState("");
  const [endingSid, setEndingSid] = useState("");
  const resolvedTileMenu = resolveSessionListMenu(vm, tileMenu);

  useEffect(() => {
    if (tileMenu && !resolvedTileMenu) setTileMenu(undefined);
  }, [tileMenu, resolvedTileMenu]);

  const scopeTitle = renderText(vm.scopeTitle);
  const subVal = renderText(vm.subtitle);
  const showDetails = vm.subtitleDetailsAction;
  const isOfflineSub = Boolean(vm.connection && vm.connection.state !== ConnState.CONNECTED && !vm.subtitleIsConnecting);
  const hasTiles = Boolean(vm.tiles.length);
  const showEmpty = !hasTiles && vm.endedGroups.length === 0 && !vm.empty?.saidAlready;

  const openTileMenu = (tile: HomeTileView, el: HTMLElement) => {
    if (tile.menuItems.length === 0) return;
    const r = el.getBoundingClientRect();
    setTileMenu({
      sessionId: tile.sessionId,
      kind: "tile",
      rect: { left: r.left, top: r.top, bottom: r.bottom, width: r.width, height: r.height },
    });
  };

  return (
    <div className="page home-page">
      <header className="tbar home-top">
        <div className="home-head">
          {vm.scopeSelectable ? (
            <button
              type="button"
              className="home-scope scope"
              aria-label={t("home.scope_label", { name: scopeTitle })}
              onClick={() => { setScopeOpen(true); }}
            >
              <h1>{scopeTitle}</h1>
              <ChevronDown />
            </button>
          ) : (
            <div className="home-scope scope">
              <h1>{scopeTitle}</h1>
            </div>
          )}
          {(subVal || showDetails) && (
            <div className="home-sub">
              {isOfflineSub && <CloudOff />}
              {vm.subtitleIsConnecting && <LoaderCircle className="spin" />}
              {subVal && <span>{subVal}</span>}
              {showDetails && (
                <button type="button" className="home-sub-act" onClick={p.onOpenDetails}>
                  {t("common.details")}
                </button>
              )}
            </div>
          )}
        </div>
        <GlassButton label={t("common.settings")} onClick={p.onOpenSettings}>
          <Settings />
        </GlassButton>
      </header>
      <div className="body home-flow under-bar">
        {p.banners}
        {vm.canFilter && <FilterBar query={vm.filterQuery} onChange={p.onSetFilter} />}
        {hasTiles && (
          <div className="tile-grid">
            {vm.tiles.map((tile) => (
              <HomeTile
                key={tile.sessionId}
                tile={tile}
                lifted={false}
                sourceHidden={resolvedTileMenu?.tile?.sessionId === tile.sessionId}
                onOpen={() => { p.onOpenSession(tile.sessionId); }}
                onOpenMenu={openTileMenu}
              />
            ))}
          </div>
        )}
        {showEmpty && (
          <HomeEmpty
            headingText={renderText(vm.headline?.title)}
            empty={vm.empty}
            onAddDevice={p.onAddDevice}
            onRetry={p.onRetryLoad}
          />
        )}
        <EndedGroups groups={vm.endedGroups} onOpenSession={p.onOpenSession} />
        <TailRow tail={vm.endedTail} onLoadMore={p.onLoadMoreEnded} onRetry={p.onRetryLoad} />
      </div>
      {p.bottomBar}
      {scopeOpen && (
        <ScopeMenuSheet
          rows={vm.scopeMenu}
          onSelectScope={p.onSelectScope}
          onManageProjects={p.onManageProjects}
          onClose={() => { setScopeOpen(false); }}
        />
      )}
      <SessionListActionModals
        activeMenu={resolvedTileMenu}
        renamingSid={renamingSid}
        endingSid={endingSid}
        remote={remote}
        onOpenTerminal={p.onOpenSessionTerminal ?? p.onOpenSession}
        onRequestRename={(sid) => { setRenamingSid(sid); }}
        onRequestEnd={(sid) => { setEndingSid(sid); }}
        onCloseMenu={() => { setTileMenu(undefined); }}
        onCloseRename={() => { setRenamingSid(""); }}
        onCloseEnd={() => { setEndingSid(""); }}
      />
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
        onOpenSession={(sid) => { go("s/" + encodeURIComponent(sid)); }}
        onOpenSessionTerminal={(sid) => {
          remote.termFirst.add(sid);
          go("s/" + encodeURIComponent(sid));
        }}
        onOpenSettings={() => { go("settings"); }}
        onManageProjects={() => { go("projects"); }}
        onAddDevice={() => { go("settings/add-device"); }}
        onStart={startTask}
        onLoadMoreEnded={() => { host.homeLoadMoreEnded(); }}
        onRetryLoad={() => { host.homeRetryLoad(); }}
        onOpenDetails={() => { setConnOpen(true); }}
        banners={<HomeBanners vm={vm} remote={remote} go={go} />}
        bottomBar={
          <BottomBar
            remote={remote}
            active="sessions"
            waiting={vm.waitingTotal}
            primary={vm.newTaskPrimary}
            canStart={vm.canStart && vm.connection?.state === ConnState.CONNECTED}
            onStart={startTask}
            go={go}
          />
        }
      />
      {picking && <NewFlow remote={remote} go={go} onClose={() => { setPicking(false); }} />}
      {connOpen && <ConnCheck remote={remote} onClose={() => { setConnOpen(false); }} />}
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
  const removed = newVm.notices.some((n) => n.kind === NoticeKind.PROJECT_REMOVED);
  const [picking, setPicking] = useState(false);
  // A project just picked: the cursor goes into its box.
  const focus = Boolean(projectKey) && remote.focusProject === projectKey;
  useEffect(() => { if (focus) remote.focusProject = ""; }, [remote, focus]);

  useEffect(() => {
    if (draftKey && (scopedProject || (!newVm.drafting && !removed))) setDraftKey("");
  }, [draftKey, scopedProject, newVm.drafting, removed]);

  // With sessions listed there is a project to start in, and the box itself says which computer is out of reach.
  if (!homeVm.canStart && homeVm.empty?.kind !== HomeEmptyKind.NONE) {
    const loadBanners = homeVm.banners.filter((b) => b.showInEmpty);
    const onEmptyBannerAction = (act: BannerAction) => {
      if (act === BannerAction.RETRY_LOAD) host.homeRetryLoad();
      else if (act === BannerAction.OPEN_SECURITY) go("settings/security");
    };
    if (homeVm.empty?.kind === HomeEmptyKind.LOADING) {
      return <div className="page wnew"><div className="wstart"><div data-late="1"><Skeleton /></div></div></div>;
    }
    const retryHome = () => { host.homeRetryLoad(); };
    const addDeviceRoute = "settings/add-device";
    return (
      <div className="page wnew">
        <div className="wstart">
          <div className="home-banners"><CoreBanners banners={loadBanners} onAction={onEmptyBannerAction} /></div>
          <HomeEmpty
            headingText={renderText(homeVm.headline?.title)}
            empty={homeVm.empty}
            onAddDevice={() => { go(addDeviceRoute); }}
            onRetry={retryHome}
          />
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
        autoFocus={focus}
        onPickProject={scopedProject ? undefined : () => { setPicking(true); }}
        onDraft={() => { if (!scopedProject && newVm.projectKey) setDraftKey(newVm.projectKey); }}
      />
      {picking && <NewFlow remote={remote} go={go} onClose={() => { setPicking(false); }} onPicked={(key) => { setPicking(false); remote.focusProject = key; host.homeSetScope(key); }} />}
    </div>
  );
}

interface BottomBarAction { label: string; icon: ReactNode; onClick: () => void; disabled?: boolean; }

/** Floating bottom tabs + primary/glass pill on phone. */
export function BottomBar(p: { remote: Remote; active: "sessions" | "tasks"; action?: BottomBarAction; waiting?: number; canStart?: boolean; primary?: boolean; onStart?: () => void; go: Go }) {
  const host = useCoreHost(p.remote, p.go);
  const vm = useHomeView(host, 1);
  const schedVm = useSchedulesView(host, 1);
  const waiting = p.waiting ?? vm.waitingTotal;
  const canStart = p.canStart ?? (vm.canStart && vm.connection?.state === ConnState.CONNECTED);
  const sessionsDot = vm.sessionsTabDot;
  const schedulesDot = vm.schedulesTabDot;
  const isPrimary = p.primary ?? (p.active === "sessions" ? vm.newTaskPrimary : schedVm.newSchedulePrimary);
  const fabClass = isPrimary ? "fab pri" : "fab glass";

  return (
    <div className="bbar">
      <div className="tabs glass">
        <button type="button" className={p.active === "sessions" ? "on" : undefined} onClick={() => { p.go(""); }}>
          <MessageCircle />{t("home.sessions_tab")}{p.active !== "sessions" && <TabDot kind={sessionsDot} count={waiting} />}
        </button>
        <button type="button" className={p.active === "tasks" ? "on" : undefined} onClick={() => { p.go("tasks"); }}>
          <Clock />{t("home.schedules_tab")}{p.active !== "tasks" && <TabDot kind={schedulesDot} count={schedVm.attentionCount} isSchedules />}
        </button>
      </div>
      <button type="button" className={fabClass} disabled={p.action ? p.action.disabled : !canStart} onClick={p.action ? p.action.onClick : p.onStart}>
        {p.action ? p.action.icon : <SquarePen />}{p.action ? p.action.label : t("home.new_task")}
      </button>
    </div>
  );
}
