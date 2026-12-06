// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { waitForDom } from "./test/wait";
import { App } from "./App";
// Preload Workspace so dynamic import("./Workspace") in App does not pay cold
// Vite transform cost inside the test's 5s timeout under heavy CPU load.
import "./Workspace";
import { CoreHost } from "./core/host";
import { Remote } from "./remote";
import { securityStoreV4, type SecurityStoreV4 } from "./core/security-store-v4";
import { SecurityStorageEffectSchema, SecurityStorageOp } from "./gen/remoteagent/core/v1/security_pb";
import { mockAppReadyBootstrap } from "./test/security-host-fixture";

const clearSecurity = (store: SecurityStoreV4) =>
  store.executeStorage(create(SecurityStorageEffectSchema, { opId: 0n, op: SecurityStorageOp.CLEAR_ALL }));

vi.mock("./eventcache", () => ({
  clearEventCache: vi.fn(async () => undefined),
  clearOpenSessions: vi.fn(),
  eventCache: () => undefined,
}));
vi.mock("./views/Pairing", () => ({ Setup: () => <p>加入账户</p> }));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

class Channel {
  static all = new Set<Channel>();
  onmessage?: (event: MessageEvent) => void;
  constructor(readonly name: string) {
    Channel.all.add(this);
  }
  postMessage(data: unknown) {
    for (const c of Channel.all)
      if (c !== this && c.name === this.name) {
        const e = new MessageEvent("message", { data });
        c.onmessage?.(e);
      }
  }
  close() {
    Channel.all.delete(this);
  }
}

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  Channel.all.clear();
});

it("stops another tab and resets in-place via CoreHost without calling location.reload", async () => {
  vi.stubGlobal("BroadcastChannel", Channel);
  mockAppReadyBootstrap();
  const externalLogoutSpy = vi.spyOn(CoreHost.prototype, "externalLogout");

  const deleted = vi.fn();
  vi.stubGlobal("indexedDB", {
    deleteDatabase: () => {
      const req = { onsuccess: () => undefined };
      queueMicrotask(() => req.onsuccess());
      return req;
    },
    open: () => {
      let scheduled = false;
      const tx = {
        oncomplete: () => undefined,
        objectStore: () => {
          const finish = () => {
            if (!scheduled) {
              scheduled = true;
              queueMicrotask(() => tx.oncomplete());
            }
          };
          return {
            clear: () => {
              deleted();
              finish();
              return {};
            },
            openCursor: () => {
              const req = { result: null, onsuccess: () => undefined };
              queueMicrotask(() => { req.onsuccess(); finish(); });
              return req;
            },
            delete: () => {
              deleted();
              finish();
              return { result: undefined };
            },
          };
        },
      };
      const req = {
        result: { objectStoreNames: { contains: () => true }, transaction: () => tx, close: () => undefined },
        onsuccess: () => undefined,
      };
      queueMicrotask(() => req.onsuccess());
      return req;
    },
  });
  let resolveStart!: () => void;
  const started = new Promise<void>((r) => {
    resolveStart = r;
  });
  const start = vi.fn(() => resolveStart());
  const stop = vi.fn();
  const realLoad = Remote.load.bind(Remote);
  vi.spyOn(Remote, "load").mockImplementation(async (acct, sharedHost, status) => {
    const remote = await realLoad(acct, sharedHost, status);
    if (remote) {
      vi.spyOn(remote, "start").mockImplementation(start);
      vi.spyOn(remote, "stop").mockImplementation(stop);
    }
    return remote;
  });
  const reload = vi.spyOn(location, "reload").mockImplementation(() => undefined);
  const root = createRoot(document.createElement("div"));
  try {
    await act(async () => root.render(<App />));
    await started;
    expect(start).toHaveBeenCalled();
    location.hash = "/settings";
    await act(async () => clearSecurity(securityStoreV4));
    expect(stop).not.toHaveBeenCalled();
    expect(reload).not.toHaveBeenCalled();

    // A separate module instance models the other tab's own channel.
    vi.resetModules();
    const other = await import("./core/security-store-v4");
    await act(async () => clearSecurity(other.securityStoreV4));
    await waitForDom(() => {
      expect(externalLogoutSpy).toHaveBeenCalledOnce();
      expect(stop).toHaveBeenCalled();
      expect(location.hash).toBe("");
    });
    expect(reload).not.toHaveBeenCalled();
  } finally {
    act(() => root.unmount());
  }
  expect(Channel.all.size).toBe(0);
});

for (const failure of ["onabort", "onerror"] as const) {
  it(`keeps the account available when security erasure fails: ${failure}`, async () => {
    vi.stubGlobal("indexedDB", {
      open: () => {
        const tx: Record<string, unknown> = {
          error: new Error("erase failed"),
          objectStore: () => ({ clear: () => ({}) }),
        };
        const req: Record<string, unknown> = {
          result: { transaction: () => tx, close: () => undefined },
          onsuccess: () => undefined,
        };
        queueMicrotask(() => {
          (req.onsuccess as () => void)();
          queueMicrotask(() => (tx[failure] as () => void)?.());
        });
        return req;
      },
    });
    await expect(clearSecurity(securityStoreV4)).rejects.toBeDefined();
  });
}
