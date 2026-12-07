// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { t as message } from "./i18n";
import { RejoinButton, RetainedIdentityDeniedScreen } from "./Rejoin";
import { ExitConfirmDialog } from "./SetupReset";
import { DemoRemote } from "./dev/demo";
import {
  AppRootStage,
  ExitConfirmStep,
  ExitIntentKind,
  getCoreHost,
  type CoreHost,
} from "./core/host";
import {
  AppRootViewModelSchema,
  ExitConfirmViewSchema,
  RetainedDeniedViewSchema,
} from "./gen/remoteagent/core/v1/security_view_pb";
import {
  DeviceManagementActionsViewSchema,
  MachineSettingsViewModelSchema,
} from "./gen/remoteagent/core/v1/settings_view_pb";
import { TextSchema } from "./gen/remoteagent/core/v1/text_pb";
import { MachinePage } from "./views/MachineSettings";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let container: HTMLDivElement;
let root: Root;

afterEach(() => {
  if (root) act(() => root.unmount());
  container?.remove();
  vi.restoreAllMocks();
});

function makeFakeHost() {
  let exitVm = create(ExitConfirmViewSchema, { step: ExitConfirmStep.CLOSED });
  const appRootVm = create(AppRootViewModelSchema, {
    stage: AppRootStage.RETAINED_DENIED,
    server: "https://relay.example.com",
    retainedDenied: create(RetainedDeniedViewSchema, {
      server: "https://relay.example.com",
    }),
  });
  let ver = 0;
  const listeners = new Set<() => void>();
  const setExitVm = (next: typeof exitVm) => {
    exitVm = next;
    ver++;
    for (const fn of listeners) fn();
  };
  const host = {
    subscribe: (_t: unknown, fn: () => void) => {
      listeners.add(fn);
      return () => listeners.delete(fn);
    },
    version: () => ver,
    viewAppRoot: () => appRootVm,
    viewExitConfirm: () => exitVm,
    exitRequest: vi.fn(),
    exitConfirm: vi.fn(),
    appRootDismissUpgradeNotice: vi.fn(),
  } as unknown as CoreHost;
  return { host, setExitVm };
}

it("renders RetainedIdentityDeniedScreen and wires REJOIN_PAIRING request + confirmation", async () => {
  const { host, setExitVm } = makeFakeHost();
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);

  await act(async () => root.render(<><RetainedIdentityDeniedScreen host={host} /><ExitConfirmDialog host={host} /></>));
  expect(container.textContent).toContain(message("security.the_server_does_not_recognize_this_device"));

  await act(async () => container.querySelector("button")!.click());
  expect(host.exitRequest).toHaveBeenCalledWith(ExitIntentKind.REJOIN_PAIRING, "https://relay.example.com");

  await act(async () => {
    setExitVm(
      create(ExitConfirmViewSchema, {
        intent: ExitIntentKind.REJOIN_PAIRING,
        step: ExitConfirmStep.AWAITING_CONFIRM,
        showDialog: true,
        canConfirm: true,
        canDismiss: true,
        title: create(TextSchema, { key: "security.delete_local_keys_and_rejoin" }),
        confirmLabel: create(TextSchema, { key: "security.rejoin" }),
        warningBody: create(TextSchema, { key: "security.this_deletes_the_account_keys_and_cache_on_this" }),
      }),
    );
  });

  const confirmBtn = [...container.querySelectorAll("button")].find(
    (b) => b.textContent === message("security.rejoin"),
  );
  expect(confirmBtn).toBeTruthy();
  await act(async () => confirmBtn!.click());
  expect(host.exitConfirm).toHaveBeenCalledWith(true);
});

it("RejoinButton dispatches REJOIN_PAIRING with the target server", async () => {
  const { host } = makeFakeHost();
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  await act(async () =>
    root.render(<RejoinButton host={host} server="https://relay.example.com">用配对码重新加入</RejoinButton>),
  );
  await act(async () => container.querySelector("button")!.click());
  expect(host.exitRequest).toHaveBeenCalledWith(ExitIntentKind.REJOIN_PAIRING, "https://relay.example.com");
});

it("removed MachinePage re-pairs the computer via DeviceActions without exiting the managing browser", async () => {
  vi.stubGlobal("RTCPeerConnection", class {});
  const remote = DemoRemote.create(new URLSearchParams(), async () => undefined);
  remote.start();
  const host = getCoreHost(remote);
  const exitSpy = vi.spyOn(host, "exitRequest");
  const go = vi.fn();
  const rejoinLabel = message("security.rejoin_and_resume_sessions");
  vi.spyOn(host, "viewMachineSettings").mockReturnValue(
    create(MachineSettingsViewModelSchema, {
      found: true,
      machineId: "mini",
      name: "Mac mini",
      member: false,
      online: false,
      shortId: "…8840cc19",
      management: create(DeviceManagementActionsViewSchema, {
        canRejoin: true,
        rejoinLabel: create(TextSchema, { literal: rejoinLabel }),
      }),
    }),
  );

  try {
    container = document.createElement("div");
    document.body.append(container);
    root = createRoot(container);
    await act(async () => root.render(<MachinePage remote={remote} id="mini" go={go} onBack={() => undefined} />));

    const buttons = [...container.querySelectorAll("button")];
    expect(buttons.some((b) => b.textContent === message("settings.rejoin_account"))).toBe(false);
    const rejoinComputer = buttons.find((b) => b.textContent === rejoinLabel);
    expect(rejoinComputer).toBeTruthy();

    await act(async () => rejoinComputer!.click());
    expect(go).toHaveBeenCalledWith("settings/add-device/mini");
    expect(exitSpy).not.toHaveBeenCalled();
  } finally {
    act(() => root.unmount());
    remote.dispose();
    vi.unstubAllGlobals();
  }
});
