import * as l10n from "./i18n";
import { startTransition, Suspense, useCallback, useEffect, useRef, useState, useSyncExternalStore } from "react";
import type { Remote } from "./remote";
import { BottomBar, Home, Sidebar, WideHome, type Go } from "./views/Home";
import { ProjectPage } from "./views/Project";
import { ManagePage } from "./views/Projects";
import { SessionPage, type SessionRouteMeta } from "./views/Session";
import {
  ClientPage, ClientsPage, LicensesPage, MachinePage, MachineStatusPage, NotificationsPage, PairCodePage, QuotaPage, RemovedScreen,
  ScheduleCreate, ScheduleDetail, SchedulesPage, SecurityPage, SettingsPage, UsagePage, inOwnFile, page,
} from "./views/pages";
import { useConnectionView, useCoreHost, useSchedulesView, type CoreHost } from "./core/host";
import { renderText } from "./core/text";
import { Plus } from "./icons";
import { setWallKind, type WallKind } from "./theme";
import { useTopScrollFade, useWide } from "./ui";

const str = renderText;

const Setup = page(() => import("./views/Pairing").then(m => ({ default: m.Setup })));
const loading = <div className="page" aria-hidden="true" />;

export function safeDecodeURIComponent(s: string): string {
  try {
    return decodeURIComponent(s);
  } catch {
    return s;
  }
}

export function parseRoute(route: string) {
  const [kind, ...rest] = route.split("/");
  const arg = safeDecodeURIComponent(rest.join("/"));
  const sub = rest[0] ? safeDecodeURIComponent(rest[0]) : "";
  const isTab = !kind || (kind === "tasks" && !sub);
  const isSheet = kind === "p" || (kind === "tasks" && sub === "new");
  const depth =
    isTab ? 0
    : kind === "settings" || kind === "devices" ? (sub ? 2 : 1)
    : kind === "projects" ? (sub ? 4 : 1)
    : kind === "s" || kind === "p" || kind === "tasks" ? 1
    : kind === "m" && rest[1] === "storage" ? 4
    : 3;
  return { kind, rest, arg, isTab, isSheet, depth };
}

/** Routes live in the hash: #/, #/p/<project>, #/s/<session>, #/settings,
 * #/m/<machine>. */
function useRoute(): [string, Go] {
  const read = () => location.hash.replace(/^#\/?/, "");
  const [route, setRoute] = useState(read);
  useEffect(() => {
    // A page in a file of its own: the one being left stays until it is here.
    // Any other route changes at once, not at a transition's pace.
    const on = () => {
      const next = read();
      if (inOwnFile(next)) startTransition(() => setRoute(next));
      else setRoute(next);
    };
    addEventListener("hashchange", on);
    return () => removeEventListener("hashchange", on);
  }, []);
  return [route, (r: string, replace?: boolean) => {
    if (replace) location.replace(location.pathname + location.search + "#/" + r);
    else location.hash = "/" + r;
  }];
}

/** The wide main area's toolbar gets a hairline under it once the page
 * beneath has scrolled (the stylesheet draws it over the content, so it takes
 * no room): data-scrolled is set while the page's own scroller is not at its
 * top, and cleared when the route changes, as a new page starts at the top. */
function useMainScrolled(route: string, wide: boolean) {
  const main = useRef<HTMLElement>(null);
  useEffect(() => {
    const el = main.current;
    if (!el) return;
    el.removeAttribute("data-scrolled");
    const on = (e: Event) => {
      const t = e.target;
      // Only a page with a toolbar over its scroller has a line to show.
      if (t instanceof HTMLElement && t.classList.contains("body") && el.contains(t) && el.querySelector(".dh, .navbar"))
        t.scrollTop > 0 ? el.setAttribute("data-scrolled", "") : el.removeAttribute("data-scrolled");
    };
    el.addEventListener("scroll", on, true);
    return () => el.removeEventListener("scroll", on, true);
  }, [route, wide]);
  return main;
}

function WideTasksEmpty({ host, go }: { host: CoreHost; go: Go }) {
  const vm = useSchedulesView(host, 1);
  if (vm.showEmptyHint) {
    const titleStr = str(vm.subtitle) || l10n.t("schedule.no_scheduled_tasks_yet");
    const hintStr = str(vm.emptyHint);
    return (
      <div className="center schedule-selection-empty schedule-zero-empty">
        {titleStr && <b className="et">{titleStr}</b>}
        {hintStr && <p className="muted">{hintStr}</p>}
        <button className="btn pri sm" disabled={!vm.canCreate} onClick={() => go("tasks/new")}>
          <Plus />{l10n.t("home.new_schedule")}
        </button>
      </div>
    );
  }
  // While it is not known whether there are any tasks, there is none to choose; the sidebar says that they are being read.
  if (vm.loading && vm.tiles.length === 0 && vm.endedGroups.length === 0) return null;
  return (
    <div className="center muted schedule-selection-empty">
      <span>{l10n.t("home.ios_choose_task")}</span>
      <button className="btn sm" disabled={!vm.canCreate} onClick={() => go("tasks/new")}>
        {l10n.t("home.new_schedule")}</button>
    </div>
  );
}

function TasksBottomBar({ host, remote, go }: { host: CoreHost; remote: Remote; go: Go }) {
  const scheduling = useSchedulesView(host, 1).canCreate;
  return (
    <BottomBar remote={remote} go={go} active="tasks" action={{ label: l10n.t("home.new_schedule"), icon: <Plus />, onClick: () => go("tasks/new"), disabled: !scheduling }} />
  );
}

export default function Workspace({ remote }: { remote: Remote }) {
  const [route, go] = useRoute();
  const host = useCoreHost(remote, go);
  const conn = useConnectionView(host);
  const remoteRemoved = useSyncExternalStore(remote.subscribe, () => remote.removed);
  const wide = useWide();
  const parsed = parseRoute(route);
  const { kind, rest, arg } = parsed;
  const [sessionRouteMeta, setSessionRouteMeta] = useState<SessionRouteMeta | null>(null);
  const handleSessionRouteMeta = useCallback((next: SessionRouteMeta | null) => {
    setSessionRouteMeta((prev) =>
      prev?.sessionId === next?.sessionId &&
      prev?.found === next?.found &&
      prev?.scheduleRoute === next?.scheduleRoute
        ? prev
        : next,
    );
  }, []);
  const activeSessionMeta = kind === "s" && sessionRouteMeta?.sessionId === arg ? sessionRouteMeta : null;
  const scheduleSession = activeSessionMeta?.found ? activeSessionMeta.scheduleRoute : undefined;
  const selectedSessionId = activeSessionMeta?.found ? arg : undefined;
  const wallKind: WallKind = !kind || (kind === "tasks" && !rest[0]) || (kind === "settings" && !arg) ? "home" : "read";
  useEffect(() => {
    setWallKind(wallKind);
  }, [wallKind]);
  useEffect(() => {
    host.syncBrowserPrefs();
  }, [host]);
  useEffect(() => {
    if (kind === "tasks" && wide && rest[0] !== "new" && !rest[1]) host.scheduleSelectTask("", "");
  }, [host, kind, wide, rest[0], rest[1]]);
  const back = () => (history.length > 1 ? history.back() : go(""));
  useTopScrollFade(`${route}|${wide}`);
  const main = useMainScrolled(route, wide);
  const prevRouteRef = useRef(parsed);
  const navDirRef = useRef("" as "" | "fwd" | "back");
  if (prevRouteRef.current.kind !== kind || prevRouteRef.current.arg !== arg) {
    const prev = prevRouteRef.current;
    prevRouteRef.current = parsed;
    navDirRef.current =
      (prev.isTab && parsed.isTab) || parsed.isSheet ? ""
      : prev.isSheet ? "back"
      : parsed.depth >= prev.depth ? "fwd" : "back";
  }
  if (conn.removed || remoteRemoved) return <Suspense fallback={loading}><RemovedScreen host={host} remote={remote} /></Suspense>;

  let page;
  if (kind === "s")
    page = (
      <SessionPage
        key={arg}
        remote={remote}
        sessionId={arg}
        onBack={back}
        wide={wide}
        go={go}
        onRouteMeta={handleSessionRouteMeta}
      />
    );
  else if (kind === "tasks") {
    const [machineId, taskId] = rest.map(safeDecodeURIComponent);
    page = machineId === "new" ? <ScheduleCreate remote={remote} go={go} onBack={() => go("tasks")} />
      : taskId ? <ScheduleDetail key={machineId + taskId} remote={remote} machineId={machineId} id={taskId} go={go} onBack={() => go("tasks")} />
      // Selecting a task marks its results read; a wide window starts with none selected.
      : wide ? (
        <WideTasksEmpty host={host} go={go} />
      ) : <SchedulesPage remote={remote} go={go} />;
  }
  // A wide window has no project page: its sidebar lists sessions and the main area starts one.
  else if (kind === "p")
    page = wide ? (
      <WideHome key={arg} remote={remote} go={go} project={arg} />
    ) : (
      <ProjectPage key={arg} remote={remote} pkey={arg} go={go} onBack={back} />
    );
  else if (kind === "projects") {
    page = <ManagePage remote={remote} machineId={rest[0] ? safeDecodeURIComponent(rest[0]) : ""} go={go} onBack={back} />;
  }
  else if (kind === "settings" && arg === "rejoin") {
    page = (
      <div className="page">
        <Suspense fallback={loading}><Setup host={host} title={l10n.t("security.pair_again")} onBack={back} existingServer={remote.account.server} /></Suspense>
      </div>
    );
  }
  else if (kind === "settings" && arg === "security") page = <SecurityPage remote={remote} go={go} onBack={back} />;
  else if (kind === "settings" && arg === "notifications") page = <NotificationsPage remote={remote} onBack={back} />;
  else if (kind === "settings" && arg === "clients") page = <ClientsPage remote={remote} go={go} onBack={back} />;
  else if (kind === "settings" && arg === "licenses") page = <LicensesPage onBack={back} />;
  else if (kind === "settings" && arg.startsWith("add-device")) page = <PairCodePage remote={remote} replaces={arg.split("/")[1]} onBack={back} />;
  else if (kind === "settings") page = <SettingsPage remote={remote} go={go} onBack={wide ? undefined : () => go("")} />;
  else if (kind === "devices")
    page = <ClientsPage remote={remote} go={go} onBack={back} />;
  else if (kind === "q")
    page = <QuotaPage remote={remote} id={arg} onBack={back} />;
  else if (kind === "c")
    page = <ClientPage remote={remote} id={arg} onBack={back} />;
  else if (kind === "m") {
    const [machineRaw = "", secRaw = "", subRaw = ""] = rest;
    page = <MachinePage remote={remote} id={safeDecodeURIComponent(machineRaw)} section={safeDecodeURIComponent(secRaw)} subParam={safeDecodeURIComponent(subRaw)} go={go} onBack={back} />;
  }
  else if (kind === "machine-status")
    page = <MachineStatusPage key={arg} remote={remote} id={arg} go={go} onBack={back} />;
  else if (kind === "u") {
    const [machineRaw = "", agentRaw = "", modelRaw = ""] = rest;
    const machineId = safeDecodeURIComponent(machineRaw);
    const parsedAgent = agentRaw ? Number(safeDecodeURIComponent(agentRaw)) : 0;
    const focusAgent = Number.isFinite(parsedAgent) ? (parsedAgent as import("./gen/remoteagent/v1/event_pb").Agent) : undefined;
    const focusModel = modelRaw ? safeDecodeURIComponent(modelRaw) : undefined;
    page = <UsagePage key={`${machineId}/${focusAgent ?? ""}/${focusModel ?? ""}`} remote={remote} machineId={machineId} focusAgent={focusAgent} focusModel={focusModel} wide={wide} go={go} onBack={back} />;
  }
  else if (kind.startsWith("pair"))
    page = (
      <div className="center muted">
        {l10n.t("errors.this_browser_has_already_joined_an_account_open_this")}</div>
    );
  else
    page = wide ? (
      <WideHome remote={remote} go={go} />
    ) : (
      <Home remote={remote} go={go} />
    );

  if (wide)
    return (
      <div className="desk">
        <Sidebar
          remote={remote}
          go={go}
          active={kind === "tasks" || scheduleSession ? "tasks" : kind === "settings" || kind === "devices" || kind === "m" || kind === "q" || kind === "c" ? "settings" : "sessions"}
          selectedTask={scheduleSession ?? route}
          selected={selectedSessionId}
          project={kind === "p" ? arg : undefined}
        />
        <main className="dm" ref={main}><Suspense fallback={loading}>{page}</Suspense></main>
      </div>
    );
  // The home draws its own bottom row; the task list gets the same one,
  // with 新定时 on the right.
  const navDir = navDirRef.current;
  const stageClass = navDir ? `phone-stage mo-page-${navDir}` : "phone-stage";
  const stageKey = parsed.isTab ? `tab-${kind}` : route;
  return (
    <div className="phone">
      <div key={stageKey} className={stageClass}>
        <Suspense fallback={loading}>{page}</Suspense>
      </div>
      {kind === "tasks" && !arg && (
        <TasksBottomBar host={host} remote={remote} go={go} />
      )}
    </div>
  );
}
