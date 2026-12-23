import { t as message } from "../i18n";
// @vitest-environment happy-dom
import { beforeAll, expect, it } from "vitest";
const fs = "node:fs";
const { readFileSync } = (await import(/* @vite-ignore */ fs)) as { readFileSync(path: string, enc: string): string };
let cachedDoc: Document | undefined;
function design(): Document {
  if (cachedDoc) return cachedDoc;
  const html = readFileSync("../docs/design/client-v69.html", "utf8");
  const start = html.indexOf('<section id="schedules"');
  const end = start >= 0 ? html.indexOf("</section>", start) : -1;
  const slice = start >= 0 && end >= 0 ? html.slice(start, end + "</section>".length) : html;
  cachedDoc = new DOMParser().parseFromString(slice, "text/html");
  return cachedDoc;
}
beforeAll(() => {
  design();
});
it("shows full/half schedule tiles, plain ended rows, dot-only tab indicators and the wide empty state", () => {
  const doc = design(), chapter = doc.querySelector("#schedules")!;
  const list = chapter.querySelector("#p-daily")!;
  expect(list.querySelectorAll(".tile.wt.span2")).toHaveLength(1);
  expect(list.querySelectorAll(".tile.on.span2")).toHaveLength(1);
  expect(list.querySelectorAll(".tile.span2 .ldot")).toHaveLength(2);
  expect(list.querySelectorAll(".tile:not(.span2)")).toHaveLength(2);
  expect(list.querySelectorAll(".elist .erow")).toHaveLength(1);
  expect(chapter.querySelector("#p-swipe .egroup")?.textContent).toContain(message("schedule.mark_all_as_read"));
  expect(chapter.querySelector("#schedule-wide-empty .wempty > span:first-child")?.textContent).toContain(message("home.ios_choose_task"));
  expect(chapter.querySelector("#schedule-wide-empty .sel")).toBeNull();
  const badges = chapter.querySelector("#schedule-badges + .hint + .screens")!;
  expect(badges.querySelectorAll(".tabs .d:not(.w)")).toHaveLength(1);
  expect(badges.querySelectorAll(".tabs .d.w")).toHaveLength(1);
  expect(badges.querySelectorAll(".tabs .n")).toHaveLength(0);
});
it("puts the result above plain-text history, prompt and settings, and includes running and menu examples", () => {
  const doc = design(), detail = doc.querySelector("#d-new .scroll")!;
  expect(detail.children[1]?.className).toBe("res");
  expect(detail.textContent!.indexOf(message("schedule.earlier"))).toBeLessThan(detail.textContent!.indexOf(message("schedule.what_should_the_agent_do")));
  expect(detail.textContent!.indexOf(message("schedule.what_should_the_agent_do"))).toBeLessThan(detail.textContent!.indexOf(message("common.settings")));
  expect(detail.querySelector(".ear-list .ear-row .ldot")).not.toBeNull();
  expect(detail.querySelector(".grp .ear-row")).toBeNull();
  expect(detail.querySelector(".res table")).not.toBeNull();
  expect(doc.querySelector("#d-run .res")?.textContent).toContain(message("schedule.running"));
  expect(doc.querySelector("#d-menu .sheet")?.textContent).toContain(message("schedule.mark_as_unread"));
  expect(doc.querySelector("#d-menu .sheet .red")?.textContent).toBe(message("schedule.delete_task"));
  expect(doc.querySelector("#schedule-create")!.nextElementSibling!.textContent).toContain(message("models.title"));
});
