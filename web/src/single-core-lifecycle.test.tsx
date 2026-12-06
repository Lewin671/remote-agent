// @vitest-environment happy-dom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { waitForDom } from "./test/wait";
import { App } from "./App";
// Preload Workspace so dynamic import("./Workspace") in App does not pay cold
// Vite transform cost inside vi.waitFor under heavy CPU load.
import "./Workspace";
import {
  AppRootStage,
  CoreHost,
  ExitConfirmStep,
  ExitIntentKind,
  OnboardingMode,
} from "./core/host";
import * as coreRuntime from "./core/runtime";
import { Remote } from "./remote";
import { storedSecurity } from "./test/stored-security-fixture";

vi.mock("./eventcache", () => ({
  clearEventCache: vi.fn(async () => undefined),
  clearOpenSessions: vi.fn(),
  eventCache: () => undefined,
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let container: HTMLDivElement | undefined;
let root: Root | undefined;

afterEach(async () => {
  if (root) await act(async () => root!.unmount());
  root = undefined;
  container?.remove();
  container = undefined;
  localStorage.clear();
  history.replaceState(null, "", "/");
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("creates exactly 1 WasmAppCore across startup -> ready (Workspace) -> exit -> onboarding and never calls location.reload", async () => {
  await coreRuntime.ensureCore();
  await storedSecurity();
  vi.stubGlobal("fetch", vi.fn(async () => {
    throw new Error("offline");
  }));
  const realCoreMod = coreRuntime.getCore();
  const newAppCoreSpy = vi.spyOn(realCoreMod, "newAppCore");
  const reloadSpy = vi.spyOn(location, "reload").mockImplementation(() => undefined);

  // Capture the singleton CoreHost instance created by App.
  let capturedHost: CoreHost | undefined;
  const origClientInit = CoreHost.prototype.clientInit;
  vi.spyOn(CoreHost.prototype, "clientInit").mockImplementation(function (this: CoreHost, params) {
    capturedHost = this;
    return origClientInit.call(this, params);
  });

  const realLoad = Remote.load.bind(Remote);
  const loadSpy = vi.spyOn(Remote, "load").mockImplementation(async (acct, sharedHost, status) => {
    const r = await realLoad(acct, sharedHost, status);
    if (r) {
      vi.spyOn(r, "start").mockImplementation(() => undefined);
      vi.spyOn(r, "stop").mockImplementation(() => undefined);
    }
    return r;
  });

  newAppCoreSpy.mockClear();

  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);

  await act(async () => {
    root!.render(<App />);
  });

  // Drive all the way into READY -> Remote.load -> attachRemote -> Workspace mounted on the singleton CoreHost.
  await waitForDom(() => {
    expect(capturedHost).toBeDefined();
    expect(capturedHost!.viewAppRoot().stage).toBe(AppRootStage.READY);
    expect(loadSpy).toHaveBeenCalledTimes(1);
    expect(container!.querySelector(".phone, .desk")).not.toBeNull();
  });
  expect(newAppCoreSpy).toHaveBeenCalledTimes(1);

  // Trigger an in-place exit (LEAVE_ACCOUNT) -> confirm -> reset -> back to ONBOARDING!
  await act(async () => {
    capturedHost!.exitRequest(ExitIntentKind.LEAVE_ACCOUNT, "https://ra.example.com");
  });
  await waitForDom(() => {
    expect(capturedHost!.viewExitConfirm().step).toBe(ExitConfirmStep.AWAITING_CONFIRM);
  });
  await act(async () => {
    capturedHost!.exitConfirm(true);
  });
  await waitForDom(() => {
    expect(capturedHost!.viewAppRoot().stage).toBe(AppRootStage.ONBOARDING);
    expect(capturedHost!.viewOnboarding().mode).toBe(OnboardingMode.ENTRY);
    expect(capturedHost!.viewOnboarding().create?.serverInput).toBe("https://ra.example.com");
    expect(container!.querySelector(".phone, .desk")).toBeNull();
  });

  // Core invariants: exactly 1 WasmAppCore instance and ZERO location.reload() calls!
  expect(newAppCoreSpy).toHaveBeenCalledTimes(1);
  expect(reloadSpy).not.toHaveBeenCalled();
});

it("boots ?demo variants through CoreDrivenApp and SeedDemoWorld on a single WasmAppCore", async () => {
  await coreRuntime.ensureCore();
  const realCoreMod = coreRuntime.getCore();
  const newAppCoreSpy = vi.spyOn(realCoreMod, "newAppCore");

  for (const [query, expectedStage, selector] of [
    ["/?demo", AppRootStage.READY, ".phone, .desk"],
    ["/?demo&empty=1", AppRootStage.READY, ".phone, .desk"],
    ["/?demo&conn=removed", AppRootStage.REMOVED, ".removed-card, .center"],
  ] as const) {
    newAppCoreSpy.mockClear();
    let capturedHost: CoreHost | undefined;
    const origAttach = CoreHost.prototype.attachRemote;
    const attachSpy = vi.spyOn(CoreHost.prototype, "attachRemote").mockImplementation(function (this: CoreHost, r) {
      capturedHost = this;
      return origAttach.call(this, r);
    });
    const viewAppRootSpy = vi.spyOn(CoreHost.prototype, "viewAppRoot");

    history.replaceState(null, "", query);
    container = document.createElement("div");
    document.body.append(container);
    root = createRoot(container);
    await act(async () => {
      root!.render(<App />);
    });

    await waitForDom(() => {
      expect(capturedHost).toBeDefined();
      expect(viewAppRootSpy).toHaveBeenCalled();
      expect(capturedHost!.viewAppRoot().stage).toBe(expectedStage);
      expect(container!.querySelector(selector)).not.toBeNull();
    });
    expect(newAppCoreSpy).toHaveBeenCalledTimes(1);

    await act(async () => root!.unmount());
    root = undefined;
    container.remove();
    container = undefined;
    attachSpy.mockRestore();
    viewAppRootSpy.mockRestore();
  }
});
