import { createElement, Suspense } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { routeForMachineSettings } from "../core/host-routes";
import { parseRoute, safeDecodeURIComponent } from "../Workspace";
import { inOwnFile, page } from "./pages";

it("tells a route whose page is in a file of its own from one drawn at once", async () => {
  // The home, a chat and a project are in the first file.
  for (const route of ["", "s/abc", "p/%2Fwork", "projects"]) expect(inOwnFile(route)).toBe(false);
  for (const route of ["settings", "settings/notifications", "settings/clients", "settings/licenses", "settings/security", "settings/add-device/x", "tasks", "tasks/new", "devices", "m/1", "m/1/storage", "m/1/direct", "m/1/cli/1", "machine-status/1", "q/1", "c/1"]) expect(inOwnFile(route)).toBe(true);
});

it("renders a preloaded lazy page synchronously without falling back to Suspense", async () => {
  const Sample = page(() => Promise.resolve({ default: () => createElement("span", null, "ready") }));
  await Sample.preload();
  const html = renderToStaticMarkup(createElement(Suspense, { fallback: createElement("span", null, "loading") }, createElement(Sample)));
  expect(html).toContain("ready");
  expect(html).not.toContain("loading");
});

it("tolerates malformed percent-encoding in hash routes without throwing URIError", () => {
  expect(safeDecodeURIComponent("%E0%A4%A")).toBe("%E0%A4%A");
  expect(safeDecodeURIComponent("a%2Fb")).toBe("a/b");
  expect(parseRoute("s/%E0%A4%A")).toMatchObject({ kind: "s", arg: "%E0%A4%A" });
  expect(parseRoute("tasks/%E0%A4%A/%ZZ")).toMatchObject({ kind: "tasks", rest: ["%E0%A4%A", "%ZZ"] });
  expect(routeForMachineSettings("mac/1?x#y")).toBe("m/" + encodeURIComponent("mac/1?x#y"));
});
