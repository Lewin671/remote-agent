import { create } from "@bufbuild/protobuf";
import {
  LocalCalendarSchema,
  MonthStartSchema,
  NavigateRoute,
  type LocalCalendar,
  type MonthStart,
  type TimerKind,
} from "../gen/remoteagent/core/v1/app_pb";
import {
  ScheduleLocalContextEventSchema,
  ScheduleNavigateRoute,
  type ScheduleNavigateEffect,
} from "../gen/remoteagent/core/v1/schedules_view_pb";
import type { Agent } from "../gen/remoteagent/v1/event_pb";
import { UsageRangePreset } from "../gen/remoteagent/v1/local_pb";

export const CLOCK_TICK_MS = 60_000;
export const INITIAL_ENTROPY_COUNT = 32;

export const USAGE_CACHE_PRESETS: UsageRangePreset[] = [
  UsageRangePreset.TODAY,
  UsageRangePreset.SEVEN_DAYS,
  UsageRangePreset.THIRTY_DAYS,
];

export type Go = (route: string, replace?: boolean) => void;

/** Current browser IANA timezone ID (falls back to UTC when unavailable). */
export function localTimeZoneId(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
}

/** Computes local timezone and tomorrow/day-after-tomorrow day boundaries for Core's ScheduleLocalContextEvent. */
export function scheduleLocalContext(nowMs = Date.now()) {
  const d = new Date(nowMs);
  const tomorrow = new Date(d.getFullYear(), d.getMonth(), d.getDate() + 1).getTime();
  const dayAfter = new Date(d.getFullYear(), d.getMonth(), d.getDate() + 2).getTime();
  return create(ScheduleLocalContextEventSchema, {
    localTimezone: localTimeZoneId(),
    tomorrowStartMs: BigInt(tomorrow),
    dayAfterTomorrowStartMs: BigInt(dayAfter),
  });
}

interface CachedCalendarDay {
  key: string;
  todayStartMs: bigint;
  yesterdayStartMs: bigint;
  weekStartMs: bigint;
  nowYear: number;
  months: MonthStart[];
  timezone: string;
  tzOffsetMinutes: number;
  dayStartsMs: bigint[];
  tzTransitionAtMs: bigint[];
  tzTransitionOffsetMinutes: number[];
}

let cachedCalendarDay: CachedCalendarDay | undefined;

/** Computes local-timezone calendar boundaries (months + DST-exact day midnights) sized by Core's shell_requirements. */
export function localCalendar(nowMs = Date.now(), monthHistory = 0, dayHistory = 0): LocalCalendar {
  const d = new Date(nowMs);
  const y = d.getFullYear();
  const m = d.getMonth();
  const day = d.getDate();
  const timezone = localTimeZoneId();
  const tzOffsetMinutes = localTzOffsetMinutes(nowMs);
  const cacheKey = `${y}-${m}-${day}|${timezone}|${tzOffsetMinutes}|${monthHistory}|${dayHistory}`;
  if (cachedCalendarDay?.key !== cacheKey) {
    const todayStart = new Date(y, m, day).getTime();
    const yesterdayStart = new Date(y, m, day - 1).getTime();
    const weekStart = new Date(y, m, day - 6).getTime();
    const months: MonthStart[] = [];
    for (let i = monthHistory - 1; i >= 0; i--) {
      const md = new Date(y, m - i, 1);
      months.push(
        create(MonthStartSchema, {
          year: md.getFullYear(),
          month: md.getMonth() + 1,
          startMs: BigInt(md.getTime()),
        }),
      );
    }
    const dayStartsMs: bigint[] = [];
    const tzTransitionAtMs: bigint[] = [];
    const tzTransitionOffsetMinutes: number[] = [];
    if (dayHistory > 0) {
      let prevMs = 0;
      let prevOff = 0;
      for (let off = -(dayHistory - 1); off <= 1; off++) {
        const ms = new Date(y, m, day + off).getTime();
        const tzOff = localTzOffsetMinutes(ms);
        dayStartsMs.push(BigInt(ms));
        if (tzTransitionAtMs.length === 0) {
          tzTransitionAtMs.push(BigInt(ms));
          tzTransitionOffsetMinutes.push(tzOff);
        } else if (tzOff !== prevOff) {
          let lo = Math.floor(prevMs / 60_000);
          let hi = Math.floor(ms / 60_000);
          while (lo < hi) {
            const mid = Math.floor((lo + hi) / 2);
            if (localTzOffsetMinutes(mid * 60_000) === prevOff) lo = mid + 1;
            else hi = mid;
          }
          tzTransitionAtMs.push(BigInt(lo * 60_000));
          tzTransitionOffsetMinutes.push(tzOff);
        }
        prevMs = ms;
        prevOff = tzOff;
      }
    }
    cachedCalendarDay = {
      key: cacheKey,
      todayStartMs: BigInt(todayStart),
      yesterdayStartMs: BigInt(yesterdayStart),
      weekStartMs: BigInt(weekStart),
      nowYear: y,
      months,
      timezone,
      tzOffsetMinutes,
      dayStartsMs,
      tzTransitionAtMs,
      tzTransitionOffsetMinutes,
    };
  }
  return create(LocalCalendarSchema, {
    nowMs: BigInt(nowMs),
    todayStartMs: cachedCalendarDay.todayStartMs,
    yesterdayStartMs: cachedCalendarDay.yesterdayStartMs,
    weekStartMs: cachedCalendarDay.weekStartMs,
    nowYear: cachedCalendarDay.nowYear,
    months: cachedCalendarDay.months,
    timezone: cachedCalendarDay.timezone,
    tzOffsetMinutes: cachedCalendarDay.tzOffsetMinutes,
    hasTzOffset: true,
    dayStartsMs: cachedCalendarDay.dayStartsMs,
    tzTransitionAtMs: cachedCalendarDay.tzTransitionAtMs,
    tzTransitionOffsetMinutes: cachedCalendarDay.tzTransitionOffsetMinutes,
  });
}

export function defaultRaceTimeout<T>(work: Promise<T>, ms: number): Promise<T | undefined> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  return Promise.race([
    work.finally(() => clearTimeout(timer)),
    new Promise<undefined>((resolve) => {
      timer = setTimeout(() => resolve(undefined), ms);
    }),
  ]);
}

export function timerKey(kind: TimerKind, key: string): string {
  return `${kind}:${key}`;
}

export function encodeBytesBase64(bytes: Uint8Array): string {
  let bin = "";
  for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
  return btoa(bin);
}

export function decodeBytesBase64(b64: string): Uint8Array {
  const bin = atob(b64);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

// --- Route builders, parsers & navigation dispatchers ---

export function routeForSession(sessionId: string): string {
  return "s/" + encodeURIComponent(sessionId);
}

export function routeForProject(projectKey: string): string {
  return projectKey ? "p/" + encodeURIComponent(projectKey) : "projects";
}

export function routeForProjects(machineId = ""): string {
  return machineId ? "projects/" + encodeURIComponent(machineId) : "projects";
}

export function routeForMachineSettings(machineId: string): string {
  return "m/" + encodeURIComponent(machineId);
}

export function routeForMachineStorage(machineId: string): string {
  return "m/" + encodeURIComponent(machineId) + "/storage";
}

export function routeForMachineCli(machineId: string, agent: Agent): string {
  return "m/" + encodeURIComponent(machineId) + "/cli/" + encodeURIComponent(String(agent));
}

export function routeForMachineStatus(machineId: string): string {
  return "machine-status/" + encodeURIComponent(machineId);
}

export function routeForTask(machineId: string, taskId: string): string {
  return "tasks/" + encodeURIComponent(machineId) + "/" + encodeURIComponent(taskId);
}

export function routeForUsage(machineId: string, focusAgent?: Agent, focusModel?: string): string {
  const base = "u/" + encodeURIComponent(machineId);
  if (focusAgent && focusModel) {
    return `${base}/${encodeURIComponent(String(focusAgent))}/${encodeURIComponent(focusModel)}`;
  }
  return base;
}

export interface ParsedWarmTaskRoute {
  isTasks: boolean;
  machineId: string;
  taskId: string;
}

export function safeDecodeRouteSegment(part: string): string {
  try {
    return decodeURIComponent(part);
  } catch {
    return part;
  }
}

/** Parses an initial hash route to detect `#/tasks` and optional `#/tasks/:machineId/:taskId` detail warmups. */
export function parseWarmTaskRoute(route: string): ParsedWarmTaskRoute {
  const [kind, ...rest] = route.split("/");
  if (kind !== "tasks") {
    return { isTasks: false, machineId: "", taskId: "" };
  }
  const [mid = "", tid = ""] = rest.map(safeDecodeRouteSegment);
  if (mid && tid && mid !== "new") {
    return { isTasks: true, machineId: mid, taskId: tid };
  }
  return { isTasks: true, machineId: "", taskId: "" };
}

/** Maps Core's NavigateEffect route enum to browser hash route strings. */
export function navigateToCoreRoute(
  go: Go | undefined,
  route: NavigateRoute,
  projectKey: string,
  sessionId: string,
  _machineId: string,
  replace = false,
): void {
  if (!go) return;
  switch (route) {
    case NavigateRoute.SESSION:
      if (sessionId) go(routeForSession(sessionId), replace || undefined);
      break;
    case NavigateRoute.PROJECT:
      go(routeForProject(projectKey));
      break;
    case NavigateRoute.UNSPECIFIED:
      break;
  }
}

export interface ScheduleNavigationContext {
  go?: Go;
  scheduleFocus: Map<string, { runId: string; seq: bigint }>;
  openFormKeys: Set<string>;
  scheduleFormTimingListeners: Map<string, Set<(formKey: string) => void>>;
  scheduleFormCloseListeners: Map<string, Set<() => void>>;
}

/** Dispatches Core's ScheduleNavigateEffect to hash navigation and form-sheet listeners. */
export function dispatchScheduleNavigate(nav: ScheduleNavigateEffect, ctx: ScheduleNavigationContext): void {
  switch (nav.route) {
    case ScheduleNavigateRoute.LIST:
      ctx.go?.("tasks");
      break;
    case ScheduleNavigateRoute.DETAIL:
      if (nav.machineId && nav.taskId) ctx.go?.(routeForTask(nav.machineId, nav.taskId));
      break;
    case ScheduleNavigateRoute.SESSION:
      if (nav.sessionId && (nav.runId || nav.firstSeq > 0n)) {
        ctx.scheduleFocus.set(nav.sessionId, { runId: nav.runId, seq: nav.firstSeq });
      }
      if (nav.sessionId) ctx.go?.(routeForSession(nav.sessionId));
      break;
    case ScheduleNavigateRoute.FORM_TIMING:
      for (const key of nav.formKey ? [nav.formKey, ""] : [""]) {
        const set = ctx.scheduleFormTimingListeners.get(key);
        if (set) for (const fn of [...set]) fn(nav.formKey);
      }
      break;
    case ScheduleNavigateRoute.CLOSE_FORM:
      if (nav.formKey) ctx.openFormKeys.delete(nav.formKey);
      for (const key of nav.formKey ? [nav.formKey, ""] : [""]) {
        const set = ctx.scheduleFormCloseListeners.get(key);
        if (set) for (const fn of [...set]) fn();
      }
      break;
    case ScheduleNavigateRoute.UNSPECIFIED:
      break;
  }
}

// --- Local timezone offset ---

export function localTzOffsetMinutes(nowMs = Date.now()): number {
  return -new Date(nowMs).getTimezoneOffset();
}
