// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { NewSessionViewModelSchema } from "../gen/remoteagent/core/v1/new_session_view_pb";
import { SessionComposerViewSchema } from "../gen/remoteagent/core/v1/session_view_pb";
import { TextSchema } from "../gen/remoteagent/core/v1/text_pb";
import { Agent, SendMode } from "../gen/remoteagent/v1/event_pb";
import { Composer } from "./Composer";
import { NewBoxView } from "./NewSession";

describe("Swarm UI & slash warning", () => {
  let host: HTMLDivElement | null = null;
  let root: ReturnType<typeof createRoot> | null = null;

  afterEach(() => {
    if (root) act(() => root!.unmount());
    host?.remove();
    root = null;
    host = null;
  });

  it("opens slash confirmation modal when Core sets showSlashWarning and submits on confirm", () => {
    const onSend = vi.fn();
    const composer = create(SessionComposerViewSchema, {
      enabled: true,
      canSend: true,
      defaultSendMode: SendMode.STEER,
      showSlashWarning: true,
    });
    host = document.createElement("div");
    document.body.appendChild(host);
    root = createRoot(host);
    act(() => {
      root!.render(
        <Composer
          ref={{ current: null }}
          composer={composer}
          onSend={onSend}
          onInterrupt={() => {}}
          draft="/compact"
          onDraft={() => {}}
        />,
      );
    });
    const sendBtn = host.querySelector<HTMLButtonElement>(".snd");
    act(() => { sendBtn!.click(); });
    expect(onSend).not.toHaveBeenCalled();
    const modal = document.body.querySelector('[role="alertdialog"]');
    expect(modal).not.toBeNull();
    const okBtn = modal!.querySelector<HTMLButtonElement>("button.pri");
    expect(okBtn).not.toBeNull();
    act(() => { okBtn!.click(); });
    expect(onSend).toHaveBeenCalledWith("/compact", SendMode.STEER);
  });

  it("renders Swarm toggle in NewBoxView when supported and toggles state", () => {
    const onSetSwarm = vi.fn();
    const vm = create(NewSessionViewModelSchema, {
      projectKey: "/work/app",
      projectName: create(TextSchema, { literal: "app" }),
      agentName: "Antigravity",
      config: { machineId: "m-1", agent: Agent.ANTIGRAVITY },
      supportsSwarm: true,
      swarmEnabled: false,
      swarmLabel: create(TextSchema, { key: "composer.swarm_label" }),
      swarmA11yLabel: create(TextSchema, { key: "composer.swarm_a11y" }),
      promptPlaceholder: create(TextSchema, { key: "new_session.prompt" }),
      canStart: true,
      settled: true,
    });
    host = document.createElement("div");
    document.body.appendChild(host);
    root = createRoot(host);
    act(() => {
      root!.render(
        <NewBoxView
          vm={vm}
          variant="start"
          onSelectMachine={() => {}}
          onSelectAgent={() => {}}
          onSelectModel={() => {}}
          onSetSwarm={onSetSwarm}
          onRetryModels={() => {}}
          onRetrySaveConfig={() => {}}
          onSetPrompt={() => {}}
          onSubmit={() => {}}
          onAbandonStart={() => {}}
          onOpenMachineSettings={() => {}}
          onOpenDiskUsage={() => {}}
          onReaddProject={() => {}}
        />,
      );
    });
    const btn = host.querySelector<HTMLButtonElement>(".swarm-toggle");
    expect(btn).not.toBeNull();
    expect(btn!.getAttribute("aria-pressed")).toBe("false");
    act(() => { btn!.click(); });
    expect(onSetSwarm).toHaveBeenCalledWith(true);
  });

  it("submits /swarm directly in Composer when showSlashWarning is false and exposes Swarm toggle", () => {
    const onSend = vi.fn();
    const onSetSwarm = vi.fn();
    const composer = create(SessionComposerViewSchema, {
      enabled: true,
      canSend: true,
      defaultSendMode: SendMode.STEER,
      supportsSwarm: true,
      swarmEnabled: true,
      swarmLabel: create(TextSchema, { key: "composer.swarm_label" }),
      swarmA11yLabel: create(TextSchema, { key: "composer.swarm_a11y" }),
      showSlashWarning: false,
    });
    host = document.createElement("div");
    document.body.appendChild(host);
    root = createRoot(host);
    act(() => {
      root!.render(
        <Composer
          ref={{ current: null }}
          composer={composer}
          onSend={onSend}
          onInterrupt={() => {}}
          onSetSwarm={onSetSwarm}
          draft="/swarm check auth"
          onDraft={() => {}}
        />,
      );
    });
    const toggle = host.querySelector<HTMLButtonElement>(".swarm-toggle");
    expect(toggle?.getAttribute("aria-pressed")).toBe("true");
    act(() => { toggle!.click(); });
    expect(onSetSwarm).toHaveBeenCalledWith(false);

    const sendBtn = host.querySelector<HTMLButtonElement>(".snd");
    act(() => { sendBtn!.click(); });
    expect(onSend).toHaveBeenCalledWith("/swarm check auth", SendMode.STEER);
    expect(document.body.querySelector('[role="alertdialog"]')).toBeNull();
  });
});
