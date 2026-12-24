import * as l10n from "./i18n";
import {
  AppRootStage,
  CoreHost,
  getCoreHost,
  OnboardingMode,
  useAppRootView,
  type AccountRuntimeChangedEffect,
} from "./core/host";
import { ensureCore } from "./core/runtime";
import { renderText } from "./core/text";
import { useLocale } from "./i18n";
import { Startup } from "./Startup";
import { RetainedIdentityDeniedScreen } from "./Rejoin";
import { Component, lazy, Suspense, useEffect, useRef, useState, useSyncExternalStore, type ReactNode } from "react";
import { ExitConfirmDialog, SetupReset } from "./SetupReset";
import { Remote, errorText } from "./remote";
import { bindNetworkChanges, type NetworkConnection } from "./transport/network";
import { watchAccountLogout } from "./core/security-store-v4";
import { guardUpdateInput } from "./update";
import { setWallKind } from "./theme";
import { page, preloadRoute, RemovedScreen } from "./views/pages";

// Authenticated views are fetched only after a local identity has loaded.
const loadWorkspace = () => import("./Workspace");
const WorkspaceFallback = page(loadWorkspace);

// Entry/onboarding views are fetched only when needed.
const AccountEntry = lazy(() => import("./views/AuthoritySetup").then((m) => ({ default: m.AccountEntry })));
const loading = <Startup />;
// Keep brief tab/app switches from rebuilding the stream and terminal.
const HIDDEN_GRACE_MS = 60_000;

// ?demo in development seeds CoreDrivenApp via SeedDemoWorld with no server.
// It is compiled out of production builds.
function isDemoLocation(): boolean {
  return new URLSearchParams(location.search).has("demo");
}

function readDefaultServer(): string {
  try {
    return localStorage.getItem("ra-server") || import.meta.env.VITE_DEFAULT_SERVER || "";
  } catch {
    return import.meta.env.VITE_DEFAULT_SERVER || "";
  }
}

type WorkspaceModule = Awaited<ReturnType<typeof loadWorkspace>>;

function CoreDrivenApp({
  host,
  initialWorkspace,
}: {
  host: CoreHost;
  initialWorkspace?: WorkspaceModule;
}) {
  const appRoot = useAppRootView(host);
  useSyncExternalStore(host.subscribeRemote, host.getRemoteVersion);
  const [remote, setRemote] = useState<Remote | null>(() => host.remote ?? null);
  const activeRemote = remote && !remote.isDisposed && !host.isRemoteDetached(remote) ? remote : null;
  const [workspace, setWorkspace] = useState(initialWorkspace as WorkspaceModule | undefined);
  const activeGen = useRef(0);

  useEffect(() => {
    const onRuntime = (eff: AccountRuntimeChangedEffect) => {
      const gen = ++activeGen.current;
      if (!eff.active) {
        if (!eff.removed) {
          host.detachRemote();
          setRemote(null);
          const obMode = host.viewOnboarding().mode;
          location.hash = obMode === OnboardingMode.JOIN ? "/pair?" : "";
        }
        return;
      }
      if (!eff.server || !eff.deviceId) return;
      if (location.hash.replace(/^#\/?/, "").startsWith("pair")) {
        location.hash = "";
      }
      const initialRoute = location.hash.replace(/^#\/?/, "");
      const acct = { server: eff.server, deviceId: eff.deviceId, accountId: eff.accountId };
      const status = host.securityClient.status;
      void (async () => {
        const [loaded, ws] = await Promise.all([
          Remote.load(acct, host, status),
          loadWorkspace().catch(() => undefined),
          preloadRoute(initialRoute).catch(() => undefined),
        ]);
        if (gen !== activeGen.current) {
          loaded?.dispose(false);
          return;
        }
        if (loaded) {
          await host.warmLocalCache(initialRoute);
          if (gen !== activeGen.current) return;
        }
        if (ws) setWorkspace(ws);
        setRemote(loaded ?? null);
      })();
    };
    host.setOnAccountRuntimeChanged(onRuntime);
    return () => {
      activeGen.current++;
      host.setOnAccountRuntimeChanged(undefined);
    };
  }, [host]);

  useEffect(() => watchAccountLogout(() => host.externalLogout()), [host]);

  useEffect(() => {
    if (!activeRemote) setWallKind("home");
  }, [activeRemote]);

  useEffect(() => {
    if (!activeRemote) return;
    const activeHost = getCoreHost(activeRemote);
    return guardUpdateInput(
      () =>
        [...activeRemote.approvalReasons.values()].some((text) => text.length > 0) ||
        activeHost.hasUnsavedDrafts() ||
        activeHost.hasUnsavedScheduleDrafts(),
    );
  }, [activeRemote]);

  // Keep Core's foreground state synced across both pre-login (pairing/recovery polls) and active sessions.
  useEffect(() => {
    if (!activeRemote) {
      const onVis = () => host.setForeground(!document.hidden);
      const onHide = () => host.setForeground(false);
      document.addEventListener("visibilitychange", onVis);
      addEventListener("pagehide", onHide);
      addEventListener("pageshow", onVis);
      return () => {
        document.removeEventListener("visibilitychange", onVis);
        removeEventListener("pagehide", onHide);
        removeEventListener("pageshow", onVis);
      };
    }
    let running = false;
    let hiddenTimer: ReturnType<typeof setTimeout> | undefined;
    const cancelHidden = () => {
      clearTimeout(hiddenTimer);
      hiddenTimer = undefined;
    };
    const pause = () => {
      cancelHidden();
      if (!running) return;
      running = false;
      activeRemote.stop();
    };
    const netBinding = bindNetworkChanges(
      activeRemote,
      navigator as Navigator & { connection?: NetworkConnection },
      window,
      () => running,
    );
    const activeHost = getCoreHost(activeRemote);
    const resume = () => {
      if (document.hidden) return;
      cancelHidden();
      running = true;
      activeHost.setForeground(true);
      activeRemote.start();
      activeHost.syncBrowserPrefs();
      netBinding.report();
    };
    const visibility = () => {
      if (!document.hidden) {
        resume();
        return;
      }
      activeHost.setForeground(false);
      if (running && hiddenTimer === undefined) {
        hiddenTimer = setTimeout(pause, HIDDEN_GRACE_MS);
      }
    };
    document.addEventListener("visibilitychange", visibility);
    document.addEventListener("freeze", pause);
    document.addEventListener("resume", resume);
    addEventListener("pagehide", pause);
    addEventListener("pageshow", resume);
    resume();
    return () => {
      netBinding.dispose();
      document.removeEventListener("visibilitychange", visibility);
      document.removeEventListener("freeze", pause);
      document.removeEventListener("resume", resume);
      removeEventListener("pagehide", pause);
      removeEventListener("pageshow", resume);
      cancelHidden();
      activeRemote.stop();
    };
  }, [host, activeRemote]);

  let stageBody: React.ReactNode;
  if (appRoot.stage === AppRootStage.LOADING || appRoot.stage === AppRootStage.UNSPECIFIED) {
    stageBody = <div className="center muted">{l10n.t("security.loading")}</div>;
  } else if (appRoot.stage === AppRootStage.BOOTSTRAP_ERROR) {
    stageBody = (
      <StartupFailure message={renderText(appRoot.bootstrapError?.message)} onRetry={appRoot.bootstrapError?.canRetry !== false ? () => host.appRootRetryBootstrap() : undefined}>
        {appRoot.bootstrapError?.canReset && <SetupReset host={host} />}
      </StartupFailure>
    );
  } else if (appRoot.stage === AppRootStage.RETAINED_DENIED) {
    stageBody = <RetainedIdentityDeniedScreen host={host} />;
  } else if (appRoot.stage === AppRootStage.ONBOARDING) {
    stageBody = (
      <Suspense fallback={loading}>
        <AccountEntry host={host} />
      </Suspense>
    );
  } else if (appRoot.stage === AppRootStage.REMOVED) {
    stageBody = (
      <Suspense fallback={loading}>
        <RemovedScreen host={host} remote={activeRemote ?? undefined} />
      </Suspense>
    );
  } else if (!activeRemote) {
    stageBody = loading;
  } else {
    const Workspace = workspace?.default ?? WorkspaceFallback;
    stageBody = (
      <Suspense fallback={loading}>
        <Workspace remote={activeRemote} />
      </Suspense>
    );
  }
  return (
    <>
      {stageBody}
      <ExitConfirmDialog host={host} />
    </>
  );
}

/** The app could not start: what went wrong, and what can be done about it. */
function StartupFailure({ message, onRetry, children }: { message: string; onRetry?: () => void; children?: ReactNode }) {
  return (
    <div className="center">
      <div className="gone">
        <div className="et">{message}</div>
        {onRetry && <button className="btn pri" onClick={onRetry}>{l10n.t("common.retry")}</button>}
        {children}
      </div>
    </div>
  );
}

export class AppErrorBoundary extends Component<{ children: ReactNode }, { error: Error | null }> {
  override state: { error: Error | null } = { error: null };

  static getDerivedStateFromError(error: unknown): { error: Error } {
    return { error: error instanceof Error ? error : new Error(errorText(error)) };
  }

  override componentDidCatch(error: Error): void {
    if (globalThis.reportError) globalThis.reportError(error);
    else console.error(error);
  }

  private readonly handleRetry = () => {
    this.setState({ error: null });
  };

  private readonly handleReload = () => {
    location.reload();
  };

  override render() {
    if (this.state.error) {
      return (
        <div className="center" role="alert">
          <div>
            <p>{l10n.t("startup.the_page_could_not_load_check_your_connection_and")}</p>
            <div className="btns">
              <button type="button" className="btn" onClick={this.handleRetry}>
                {l10n.t("common.retry")}
              </button>
              <button type="button" className="btn pri" onClick={this.handleReload}>
                {l10n.t("common.reload")}
              </button>
            </div>
          </div>
        </div>
      );
    }
    return this.props.children;
  }
}

function AppRoot() {
  const [host, setHost] = useState(undefined as CoreHost | undefined);
  const [workspace, setWorkspace] = useState(undefined as WorkspaceModule | undefined);
  const [coreError, setCoreError] = useState("");
  const [bootAttempt, setBootAttempt] = useState(0);

  useEffect(() => {
    let alive = true;
    let ownedHost: CoreHost | undefined;
    setCoreError("");

    void (async () => {
      try {
        await ensureCore();
        if (!alive) return;
        const initialRoute = location.hash.replace(/^#\/?/, "");
        // Single-core startup: exactly 1 CoreHost / WasmAppCore for the entire app lifecycle (both live and ?demo).
        const h = new CoreHost(undefined);
        ownedHost = h;
        if (import.meta.env.DEV && isDemoLocation()) {
          const params = new URLSearchParams(location.search);
          // ?demo=full previews the test suite's rich sample world; plain ?demo stays minimal.
          const full = params.get("demo") === "full";
          const [{ seedDemoApp }, fullDemo, ws] = await Promise.all([
            import("./dev/demo-seed"),
            full ? import("./dev/demo") : undefined,
            loadWorkspace().catch(() => undefined),
            preloadRoute(initialRoute).catch(() => undefined),
          ]);
          if (!alive) {
            h.dispose();
            return;
          }
          if (fullDemo) fullDemo.DemoRemote.create(params, undefined, undefined, h).start();
          else seedDemoApp(h, params);
          await h.warmLocalCache(initialRoute);
          if (!alive) {
            h.dispose();
            return;
          }
          setWorkspace(ws);
          setHost(h);
          return;
        }

        h.clientInit({
          initialUrl: location.hash,
          defaultServer: readDefaultServer(),
          requestStoragePersist: true,
        });
        if (!alive) {
          h.dispose();
          return;
        }
        setHost(h);
      } catch (error) {
        if (!alive) return;
        ownedHost?.dispose();
        ownedHost = undefined;
        setCoreError(l10n.t("errors.core_load_failed", { reason: errorText(error) }));
      }
    })();

    return () => {
      alive = false;
      ownedHost?.dispose();
    };
  }, [bootAttempt]);

  if (coreError) return <StartupFailure message={coreError} onRetry={() => setBootAttempt((n) => n + 1)} />;
  if (!host) return loading;
  return <CoreDrivenApp host={host} initialWorkspace={workspace} />;
}

export function App() {
  useLocale();
  return (
    <AppErrorBoundary>
      <AppRoot />
    </AppErrorBoundary>
  );
}
