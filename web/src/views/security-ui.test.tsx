// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { waitForDom } from "../test/wait";
import { t as message } from "../i18n";
import { DemoRemote } from "../dev/demo";
import {
  AccountSecurityActionKind,
  AccountSecuritySubpage,
  AddDeviceActionKind,
  AddDeviceStep,
  AppRootStage,
  ExitConfirmStep,
  ExitIntentKind,
  getCoreHost,
  HandoffRole,
  type CoreHost,
} from "../core/host";
import {
  AccountSecurityPendingOpViewSchema,
  AccountSecurityViewModelSchema,
  AddDeviceViewModelSchema,
  AppRootViewModelSchema,
  ExitConfirmViewSchema,
  HandoffViewModelSchema,
  RemovedDeviceViewSchema,
} from "../gen/remoteagent/core/v1/security_view_pb";
import { TextSchema } from "../gen/remoteagent/core/v1/text_pb";
import { Settings, ClientsPage, RemovedScreen } from "./Settings";
import { DeviceActions, PairCodePage, SecurityPage } from "./Security";
import { ExitConfirmDialog } from "../SetupReset";
import { Home } from "./Home";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let hostEl: HTMLDivElement;
let root: Root;
const remotes: DemoRemote[] = [];

afterEach(() => {
  if (root) act(() => root.unmount());
  hostEl?.remove();
  for (const r of remotes.splice(0)) r.dispose();
  vi.restoreAllMocks();
});

async function mount(node: React.ReactNode) {
  hostEl = document.createElement("div");
  document.body.append(hostEl);
  root = createRoot(hostEl);
  await act(async () => root.render(node));
}

const button = (label: string) =>
  [...hostEl.querySelectorAll("button")].find(
    (b) => b.textContent?.replace(/›/g, "").trim() === label,
  )!;

async function click(label: string) {
  await act(async () => button(label).click());
}

function demo(q: string) {
  const r = DemoRemote.create(new URLSearchParams(q), async () => {});
  remotes.push(r);
  r.start();
  return r;
}

it("renders RemovedScreen from AppRootViewModel and wires retryLogin + gated verifyPendingOp", async () => {
  const r = demo("role=member");
  const coreHost = getCoreHost(r);
  const verifySpy = vi.spyOn(coreHost, "appRootVerifyPendingOp").mockImplementation(() => undefined);
  const retrySpy = vi.spyOn(coreHost, "retryLogin").mockImplementation(() => undefined);
  vi.spyOn(coreHost, "viewAppRoot").mockReturnValue(
    create(AppRootViewModelSchema, {
      stage: AppRootStage.REMOVED,
      server: r.account.server,
      removed: create(RemovedDeviceViewSchema, {
        removalVerified: false,
        server: r.account.server,
        title: create(TextSchema, { key: "settings.cannot_sign_in_to_the_relay_right_now" }),
        body: create(TextSchema, { key: "settings.the_device_may_have_been_removed_the_service_reset" }),
        canRetryLogin: true,
        hasPendingOp: true,
        canVerifyPending: true,
        verifyPendingLabel: create(TextSchema, { key: "settings.verify_and_continue_security_operation" }),
        verifyResultText: create(TextSchema, { key: "settings.the_original_security_operation_is_verified_complete_you_can" }),
      }),
    }),
  );
  await mount(<RemovedScreen host={coreHost} remote={r} />);
  expect(hostEl.textContent).toContain(message("settings.cannot_sign_in_to_the_relay_right_now"));
  await click(message("session.try_again"));
  expect(retrySpy).toHaveBeenCalledOnce();
  await click(message("settings.verify_and_continue_security_operation"));
  expect(verifySpy).toHaveBeenCalledOnce();
  expect(hostEl.textContent).toContain("原安全操作已核实完成");

  // Without hasPendingOp, verify button is omitted.
  vi.spyOn(coreHost, "viewAppRoot").mockReturnValue(
    create(AppRootViewModelSchema, {
      stage: AppRootStage.REMOVED,
      server: r.account.server,
      removed: create(RemovedDeviceViewSchema, {
        removalVerified: true,
        server: r.account.server,
        title: create(TextSchema, { key: "settings.this_device_was_removed_from_the_account" }),
        body: create(TextSchema, { key: "settings.signed_account_state_confirms_this_device_was_removed_sessions" }),
        canRetryLogin: false,
        hasPendingOp: false,
      }),
    }),
  );
  await act(async () => root.render(<RemovedScreen host={coreHost} remote={r} />));
  expect(button(message("settings.verify_and_continue_security_operation"))).toBeUndefined();
  expect(button(message("session.try_again"))).toBeUndefined();
});

it("renders pending handoff abandon confirmation from AccountSecurityViewModel", async () => {
  const r = demo("role=member");
  const coreHost = getCoreHost(r);
  vi.spyOn(coreHost, "accountSecurityOpen").mockImplementation(() => undefined);
  const actionSpy = vi.spyOn(coreHost, "accountSecurityAction").mockImplementation(() => undefined);
  vi.spyOn(coreHost, "viewAccountSecurity").mockReturnValue(
    create(AccountSecurityViewModelSchema, {
      subpage: AccountSecuritySubpage.PENDING_OP,
      hasPendingOp: true,
      pendingOp: create(AccountSecurityPendingOpViewSchema, {
        description: create(TextSchema, { key: "security.the_security_operation_s_outcome_is_unverified_continue_the" }),
        continueLabel: create(TextSchema, { key: "security.verify_and_continue" }),
        canContinue: true,
        showDiscard: true,
        discardEnabled: true,
        discardLabel: create(TextSchema, { key: "security.abandon_this_succession_preparation_security" }),
        discardRequiresConfirm: true,
        discardConfirmTitle: create(TextSchema, { key: "security.abandon_this_succession_preparation" }),
        discardConfirmBody: create(TextSchema, { key: "security.the_public_key_may_already_be_published_abandoning_only" }),
        discardConfirmOk: create(TextSchema, { key: "new_session.android_abandon" }),
      }),
    }),
  );
  vi.spyOn(coreHost, "viewHandoff").mockReturnValue(create(HandoffViewModelSchema, {}));

  await mount(<SecurityPage remote={r} onBack={() => {}} />);
  await click(message("security.abandon_this_succession_preparation_security"));
  expect(actionSpy).not.toHaveBeenCalled();
  expect(hostEl.textContent).toContain("公钥可能已经发布");
  await click(message("new_session.android_abandon"));
  expect(actionSpy).toHaveBeenCalledWith(AccountSecurityActionKind.DISCARD_PENDING, { flag: true });
});

it.each(["authority", "member", "machine"])(
  "shows management entries by verified role: %s",
  async (role) => {
    const r = demo(`role=${role}&empty=none`);
    const go = vi.fn();
    await mount(<Settings remote={r} go={go} />);
    expect(!!button(message("settings.add_first_computer"))).toBe(role === "authority");
    if (role !== "authority")
      expect(hostEl.textContent).toContain(
        message("settings.empty_computers_member_body", { name: "Android 16 · Pixel 9" }),
      );
    if (role === "authority") {
      const add = button(message("settings.add_first_computer"));
      expect(add.classList.contains("pri-btn")).toBe(true);
      expect(add.querySelector("svg")).toBeTruthy();
      await click(message("settings.add_first_computer"));
      expect(go).toHaveBeenCalledWith("settings/add-device");
    }
    await act(async () => root.render(<ClientsPage remote={r} go={go} onBack={() => {}} />));
    expect(!!button(message("settings.clients_add_client"))).toBe(role === "authority");
    await act(async () => root.render(<Home remote={r} go={go} />));
    expect(!!button(message("home.add_device"))).toBe(role === "authority");
    if (role !== "authority")
      expect(hostEl.textContent).toContain(
        message("home.add_via_manager", { name: "Android 16 · Pixel 9" }),
      );
  },
);

it.each(["authority", "member", "machine"])(
  "gates removal, archives and handoff: %s",
  async (role) => {
    const r = demo(`role=${role}&archive=1`);
    await mount(<DeviceActions remote={r} id="mini" machine go={() => {}} />);
    expect(!!button(message("security.rejoin_and_resume_sessions"))).toBe(role === "authority");
    expect(!!button(message("security.delete_this_computer_s_records"))).toBe(role === "authority");
    await act(async () => root.render(<SecurityPage remote={r} onBack={() => {}} />));
    expect(!!button(message("security.renew_now"))).toBe(role === "authority");
    expect(!!button(message("security.recovery_code"))).toBe(role === "authority");
    expect(!!button(message("security.take_over_management"))).toBe(role === "member");
  },
);

it("routes handoff public-profile repair to settings/rejoin instead of exitRequest", async () => {
  const r = demo("role=member");
  const coreHost = getCoreHost(r);
  const go = vi.fn();
  const exitSpy = vi.spyOn(coreHost, "exitRequest");
  vi.spyOn(coreHost, "handoffAction").mockImplementation(() => undefined);
  vi.spyOn(coreHost, "viewHandoff").mockReturnValue(
    create(HandoffViewModelSchema, {
      role: HandoffRole.INCOMING_CANDIDATE,
      needsPublicProfileRestore: true,
    }),
  );

  await mount(<SecurityPage remote={r} go={go} onBack={() => {}} />);
  await click(message("security.take_over_management"));
  await click(message("security.pair_again"));
  expect(go).toHaveBeenCalledWith("settings/rejoin");
  expect(exitSpy).not.toHaveBeenCalled();
});

it("separates device removal from archive deletion and retains the actions after an error", async () => {
  const {
    DeviceManagementActionViewSchema,
    DeviceManagementActionsViewSchema,
    MachineSettingsViewModelSchema,
  } = await import("../gen/remoteagent/core/v1/settings_view_pb");
  const { TextSchema } = await import("../gen/remoteagent/core/v1/text_pb");
  const r = demo("role=authority");
  const coreHost = getCoreHost(r);
  const baseMachine = coreHost.viewMachineSettings("mini");
  let failed = false;
  const origVersion = coreHost.version.bind(coreHost);
  vi.spyOn(coreHost, "version").mockImplementation((target) => origVersion(target) + (failed ? 1 : 0));
  vi.spyOn(coreHost, "viewMachineSettings").mockImplementation((mid) =>
    failed && mid === "mini"
      ? create(MachineSettingsViewModelSchema, {
          ...baseMachine,
          management: create(DeviceManagementActionsViewSchema, {
            ...(baseMachine.management ?? {}),
            $typeName: undefined,
            action: create(DeviceManagementActionViewSchema, {
              errorText: create(TextSchema, { literal: "storage failed" }),
            }),
          }),
        })
      : baseMachine,
  );
  const remove = vi.spyOn(coreHost, "removeDevice").mockImplementation(() => {
    failed = true;
  });
  const deletion = vi.spyOn(coreHost, "deleteMachineRecords").mockImplementation(() => undefined);
  await mount(<DeviceActions remote={r} id="mini" machine />);
  await click(message("settings.remove_computer_ellipsis"));
  expect(hostEl.textContent).toContain("历史档案仍保留");
  await click(message("common.remove"));
  await act(async () => root.render(<DeviceActions remote={r} id="mini" machine />));
  expect(remove).toHaveBeenCalledWith("mini");
  expect(deletion).not.toHaveBeenCalled();
  expect(hostEl.textContent).toContain("storage failed");
  expect(button(message("settings.remove_computer_ellipsis"))).toBeTruthy();
});

it("shows pending recovery on home and settings, with the actual ready time", async () => {
  const r = demo("role=authority&recovery=pending");
  const go = vi.fn();
  await mount(<Home remote={r} go={go} />);
  expect(hostEl.textContent).toContain("有人正在用恢复码申请接管管理权");
  expect(hostEl.textContent).not.toContain(message("security.duration_48_hours"));
  await click(message("dock.handle"));
  expect(go).toHaveBeenCalledWith("settings/security");
  await act(async () => root.render(<Settings remote={r} go={go} />));
  expect(hostEl.textContent).toContain("有人正在用恢复码申请接管管理权");
  expect(hostEl.textContent).not.toContain(message("security.duration_48_hours"));
});

it("renders PairCodePage from AddDeviceViewModel and dispatches SAS confirm + approve", async () => {
  const r = demo("role=authority");
  const coreHost = getCoreHost(r);
  vi.spyOn(coreHost, "addDeviceOpen").mockImplementation(() => undefined);
  vi.spyOn(coreHost, "addDeviceClose").mockImplementation(() => undefined);
  const addAction = vi.spyOn(coreHost, "addDeviceAction").mockImplementation(() => undefined);
  vi.spyOn(coreHost, "viewAddDevice").mockReturnValue(
    create(AddDeviceViewModelSchema, {
      step: AddDeviceStep.COMPARE_SAS,
      formattedCode: "1234 5678",
      qrUrl: "https://remote-agent.top/#/pair?code=12345678&s=https%3A%2F%2Fra.example.com",
      sasEmoji: ["🌲", "🍋", "🚲", "🐳"],
      sasConfirmedChecked: false,
      canApprove: false,
      canCancel: true,
    }),
  );
  await mount(<PairCodePage remote={r} onBack={() => {}} />);
  await waitForDom(async () => {
    await act(async () => {});
    expect(hostEl.querySelector('img[alt="添加设备的配对二维码"]')).toBeTruthy();
  });
  expect(hostEl.textContent).toContain("🌲 🍋 🚲 🐳");
  expect(button(message("security.allow_to_join")).disabled).toBe(true);
  await act(async () =>
    hostEl.querySelector<HTMLInputElement>('input[type="checkbox"]')!.click(),
  );
  expect(addAction).toHaveBeenCalledWith(AddDeviceActionKind.SET_SAS_CONFIRMED, { flag: true });
});

it("renders authority-specific exit warning in ExitConfirmDialog and dispatches exitConfirm", async () => {
  const fakeHost = {
    subscribe: () => () => {},
    version: () => 1,
    viewExitConfirm: () =>
      create(ExitConfirmViewSchema, {
        intent: ExitIntentKind.LEAVE_ACCOUNT,
        step: ExitConfirmStep.AWAITING_CONFIRM,
        showDialog: true,
        canConfirm: true,
        canDismiss: true,
        title: create(TextSchema, { key: "security.exit_and_delete_local_keys" }),
        confirmLabel: create(TextSchema, { key: "security.exit" }),
        warningBody: create(TextSchema, { key: "security.this_device_is_the_only_managing_client_transfer_management" }),
      }),
    exitRequest: vi.fn(),
    exitConfirm: vi.fn(),
  } as unknown as CoreHost;

  await mount(<ExitConfirmDialog host={fakeHost} />);
  expect(hostEl.textContent).toContain("本机是唯一管理端");
  await click(message("security.exit"));
  expect(fakeHost.exitConfirm).toHaveBeenCalledWith(true);
});

it.each(["authority", "member", "machine"])(
  "keeps the security overview ordered and hides absent pending operations: %s",
  async (role) => {
    const r = demo(`role=${role}&recovery=pending`);
    await mount(<SecurityPage remote={r} onBack={() => {}} />);
    const txt = hostEl.textContent!;
    expect(txt.indexOf("有人正在用恢复码")).toBeLessThan(txt.indexOf(message("security.current_managing_client")));
    expect(txt.indexOf(message("security.current_managing_client"))).toBeLessThan(txt.indexOf(message("security.remote_control_expiry")));
    expect(txt).not.toContain(message("security.unfinished_security_operation"));
    expect(txt).not.toContain("租约");
    expect(!!button(message("security.reject"))).toBe(role === "authority");
    expect(!!button(message("security.recovery_code"))).toBe(role === "authority");
    expect(!!button(message("security.take_over_management"))).toBe(role === "member");
  },
);

it("routes handoff public-profile repair to settings/rejoin instead of exitRequest", async () => {
  const r = demo("role=member");
  const coreHost = getCoreHost(r);
  const go = vi.fn();
  const exitSpy = vi.spyOn(coreHost, "exitRequest");
  vi.spyOn(coreHost, "handoffAction").mockImplementation(() => undefined);
  vi.spyOn(coreHost, "viewHandoff").mockReturnValue(
    create(HandoffViewModelSchema, {
      role: HandoffRole.INCOMING_CANDIDATE,
      needsPublicProfileRestore: true,
    }),
  );

  await mount(<SecurityPage remote={r} go={go} onBack={() => {}} />);
  await click(message("security.take_over_management"));
  await click(message("security.pair_again"));
  expect(go).toHaveBeenCalledWith("settings/rejoin");
  expect(exitSpy).not.toHaveBeenCalled();
});
