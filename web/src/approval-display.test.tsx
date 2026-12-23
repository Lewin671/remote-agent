import { t as message } from "./i18n";
// @vitest-environment happy-dom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { create } from "@bufbuild/protobuf";
import { expect, it, vi } from "vitest";
import {
  ApprovalActionsViewSchema,
  SessionCommandStateSchema,
  SessionCommandStatus,
} from "./gen/remoteagent/core/v1/home_view_pb";
import {
  SessionApprovalDockViewSchema,
  SessionDockKind,
  SessionDockViewSchema,
} from "./gen/remoteagent/core/v1/session_view_pb";
import { TextSchema } from "./gen/remoteagent/core/v1/text_pb";
import { AppErrorBoundary } from "./App";
import { ApprovalPage } from "./views/Dock";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

it("renders core-escaped approval text and submits allow decision with observed seq", async () => {
  const approval = create(SessionApprovalDockViewSchema, {
    approvalId: "security-approval",
    body: "printf '\\u202e'; dangerous",
    description: "desc\\u2066hidden\\u2069",
    pageActions: create(ApprovalActionsViewSchema, {
      allowEnabled: true,
      showAlwaysAllow: false,
    }),
  });
  const dock = create(SessionDockViewSchema, {
    hasItem: true,
    kind: SessionDockKind.APPROVAL,
    itemId: approval.approvalId,
    observedSeq: 5n,
    title: create(TextSchema, { key: "list_state.request_command_plain" }),
    command: create(SessionCommandStateSchema, {
      slotKey: "approval:s-appr:" + approval.approvalId,
      status: SessionCommandStatus.IDLE,
    }),
    detail: { case: "approval", value: approval },
  });
  const onResolveApproval = vi.fn();
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  try {
    act(() =>
      root.render(
        <ApprovalPage
          dock={dock}
          approval={approval}
          title="session"
          onBack={() => undefined}
          onResolveApproval={onResolveApproval}
          onAbandonCommand={() => undefined}
        />,
      ),
    );
    expect(host.querySelector("pre")!.textContent).toBe("❯ " + approval.body);
    expect(host.textContent).toContain("desc\\u2066hidden\\u2069");
    expect(host.textContent).not.toContain("以后不再问");
    act(() => [...host.querySelectorAll("button")].find((b) => b.textContent === message("approval.allow"))!.click());
    expect(onResolveApproval).toHaveBeenCalledTimes(1);
    expect(onResolveApproval).toHaveBeenCalledWith(approval.approvalId, true, false, "", true);
  } finally {
    act(() => root.unmount());
    host.remove();
  }
});

it("blocks allow and allow-always when approval payload was truncated", async () => {
  const approval = create(SessionApprovalDockViewSchema, {
    approvalId: "oversized",
    body: "safe prefix",
    bodyTruncated: true,
    alwaysLabel: create(TextSchema, { key: "approval.always_allow" }),
    pageActions: create(ApprovalActionsViewSchema, {
      allowEnabled: false,
      showAlwaysAllow: false,
    }),
  });
  const dock = create(SessionDockViewSchema, {
    hasItem: true,
    kind: SessionDockKind.APPROVAL,
    itemId: approval.approvalId,
    observedSeq: 2n,
    title: create(TextSchema, { key: "approval.title" }),
    command: create(SessionCommandStateSchema, {
      slotKey: "approval:s-appr:" + approval.approvalId,
      status: SessionCommandStatus.IDLE,
    }),
    detail: { case: "approval", value: approval },
  });
  const onResolveApproval = vi.fn();
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  try {
    act(() =>
      root.render(
        <ApprovalPage
          dock={dock}
          approval={approval}
          title="session"
          onBack={() => undefined}
          onResolveApproval={onResolveApproval}
          onAbandonCommand={() => undefined}
        />,
      ),
    );
    expect(host.textContent).toContain(message("approval.truncated"));
    const allowBtn = [...host.querySelectorAll("button")].find((b) => b.textContent === message("approval.allow"))!;
    expect(allowBtn.disabled).toBe(true);
    expect([...host.querySelectorAll("button")].find((b) => b.textContent === message("approval.always_allow"))).toBeUndefined();
    act(() => allowBtn.click());
    expect(onResolveApproval).not.toHaveBeenCalled();
    // Refusing remains possible without approving an incomplete request.
    const onEditApprovalDeny = vi.fn();
    act(() =>
      root.render(
        <ApprovalPage
          dock={dock}
          approval={approval}
          title="session"
          onBack={() => undefined}
          onEditApprovalDeny={onEditApprovalDeny}
          onResolveApproval={onResolveApproval}
          onAbandonCommand={() => undefined}
        />,
      ),
    );
    act(() => [...host.querySelectorAll("button")].find((b) => b.textContent === message("approval.deny"))!.click());
    expect(onEditApprovalDeny).toHaveBeenCalledWith(approval.approvalId, true);
  } finally {
    act(() => root.unmount());
    host.remove();
  }
});

it("AppErrorBoundary catches render errors and recovers on retry", () => {
  let shouldThrow = true;
  function FlakyChild() {
    if (shouldThrow) throw new Error("render boom");
    return <div className="ok">recovered</div>;
  }
  const reportSpy = typeof globalThis.reportError === "function"
    ? vi.spyOn(globalThis, "reportError").mockImplementation(() => undefined)
    : undefined;
  const consoleSpy = vi.spyOn(console, "error").mockImplementation(() => undefined);
  const el = document.createElement("div");
  document.body.append(el);
  const root = createRoot(el);
  try {
    act(() => {
      root.render(
        <AppErrorBoundary>
          <FlakyChild />
        </AppErrorBoundary>,
      );
    });
    const alert = el.querySelector('[role="alert"]');
    expect(alert).not.toBeNull();
    expect(alert!.textContent).toContain(message("startup.the_page_could_not_load_check_your_connection_and"));

    shouldThrow = false;
    const retryBtn = [...el.querySelectorAll("button")].find((b) => b.textContent === message("common.retry"))!;
    act(() => retryBtn.click());
    expect(el.querySelector(".ok")?.textContent).toBe("recovered");
  } finally {
    act(() => root.unmount());
    el.remove();
    reportSpy?.mockRestore();
    consoleSpy.mockRestore();
  }
});
