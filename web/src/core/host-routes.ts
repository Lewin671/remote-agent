import { create } from "@bufbuild/protobuf";
import { newRequestID } from "../crypto";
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
export const CALENDAR_MONTH_HISTORY = 36;
export const INITIAL_ENTROPY_COUNT = 32;
export const USAGE_RETENTION_DAYS = 90;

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

/** Computes local-timezone calendar boundaries + 36 month starts for Core's ClockUpdated event. */
export function localCalendar(nowMs = Date.now()): LocalCalendar {
  const d = new Date(nowMs);
  const todayStart = new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
  const yesterdayStart = new Date(d.getFullYear(), d.getMonth(), d.getDate() - 1).getTime();
  const weekStart = new Date(d.getFullYear(), d.getMonth(), d.getDate() - 6).getTime();
  const months: MonthStart[] = [];
  for (let i = CALENDAR_MONTH_HISTORY - 1; i >= 0; i--) {
    const md = new Date(d.getFullYear(), d.getMonth() - i, 1);
    months.push(
      create(MonthStartSchema, {
        year: md.getFullYear(),
        month: md.getMonth() + 1,
        startMs: BigInt(md.getTime()),
      }),
    );
  }
  return create(LocalCalendarSchema, {
    nowMs: BigInt(nowMs),
    todayStartMs: BigInt(todayStart),
    yesterdayStartMs: BigInt(yesterdayStart),
    weekStartMs: BigInt(weekStart),
    nowYear: d.getFullYear(),
    months,
  });
}

export function randomFloats(count: number): number[] {
  const arr = new Uint32Array(count);
  crypto.getRandomValues(arr);
  return Array.from(arr, (n) => n / 0x1_0000_0000);
}

export function randomIds(count: number): string[] {
  return Array.from({ length: count }, () => newRequestID());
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

export function errorMessage(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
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
  return "m/" + machineId;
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

function safeDecodeRouteSegment(part: string): string {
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
  machineId: string,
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
    case NavigateRoute.MACHINE_SETTINGS:
      if (machineId) go(routeForMachineSettings(machineId));
      break;
    case NavigateRoute.MACHINE_STATUS:
      if (machineId) go(routeForMachineStatus(machineId));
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

// --- Local timezone & usage range bucket builders ---

export interface UsageOpenParams {
  preset: UsageRangePreset;
  customStartMs: bigint;
  customEndMs: bigint;
  timezone: string;
  tzOffsetMinutes: number;
  bucketBoundsMs: bigint[];
  prevStartMs: bigint;
}

export function localTzOffsetMinutes(nowMs = Date.now()): number {
  return -new Date(nowMs).getTimezoneOffset();
}

export function clampUsageCustomRange(
  customStartMs: bigint,
  customEndMs: bigint,
  nowMs = Date.now(),
): { startMs: bigint; endMs: bigint } {
  const now = new Date(nowMs);
  const todayStart = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  const minDay = new Date(now.getFullYear(), now.getMonth(), now.getDate() - (USAGE_RETENTION_DAYS - 1)).getTime();
  const sDate =
    customStartMs > 0n
      ? new Date(Number(customStartMs))
      : new Date(now.getFullYear(), now.getMonth(), now.getDate() - 6);
  const eDate = customEndMs > 0n ? new Date(Number(customEndMs)) : new Date(todayStart);
  let sDay = new Date(sDate.getFullYear(), sDate.getMonth(), sDate.getDate()).getTime();
  let eDay = new Date(eDate.getFullYear(), eDate.getMonth(), eDate.getDate()).getTime();
  if (eDay < sDay) eDay = sDay;
  if (sDay < minDay) sDay = minDay;
  if (eDay > todayStart) eDay = todayStart;
  if (eDay < sDay) sDay = eDay;
  return { startMs: BigInt(sDay), endMs: BigInt(eDay) };
}

export function buildUsageOpenParams(
  preset: UsageRangePreset,
  customStartMs = 0n,
  customEndMs = 0n,
  nowMs = Date.now(),
): UsageOpenParams {
  const effectivePreset = preset === UsageRangePreset.UNSPECIFIED ? UsageRangePreset.SEVEN_DAYS : preset;
  const now = new Date(nowMs);
  const todayStartDate = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  const tomorrowStartDate = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1);

  let startDayDate: Date;
  let endExclDate: Date;
  let normCustomStart = 0n;
  let normCustomEnd = 0n;

  if (effectivePreset === UsageRangePreset.TODAY) {
    startDayDate = todayStartDate;
    endExclDate = tomorrowStartDate;
  } else if (effectivePreset === UsageRangePreset.THIRTY_DAYS) {
    startDayDate = new Date(now.getFullYear(), now.getMonth(), now.getDate() - 29);
    endExclDate = tomorrowStartDate;
  } else if (effectivePreset === UsageRangePreset.CUSTOM) {
    const clamped = clampUsageCustomRange(customStartMs, customEndMs, nowMs);
    normCustomStart = clamped.startMs;
    normCustomEnd = clamped.endMs;
    startDayDate = new Date(Number(clamped.startMs));
    const endIncDate = new Date(Number(clamped.endMs));
    endExclDate = new Date(endIncDate.getFullYear(), endIncDate.getMonth(), endIncDate.getDate() + 1);
  } else {
    startDayDate = new Date(now.getFullYear(), now.getMonth(), now.getDate() - 6);
    endExclDate = tomorrowStartDate;
  }

  let numDays = 0;
  for (
    let d = new Date(startDayDate.getFullYear(), startDayDate.getMonth(), startDayDate.getDate());
    d.getTime() < endExclDate.getTime() && numDays <= USAGE_RETENTION_DAYS + 2;
    d = new Date(d.getFullYear(), d.getMonth(), d.getDate() + 1)
  ) {
    numDays++;
  }

  const bounds: bigint[] = [];
  if (numDays <= 1) {
    const endMs = endExclDate.getTime();
    for (let cur = startDayDate.getTime(); cur < endMs; cur += 3600_000) {
      bounds.push(BigInt(cur));
    }
    bounds.push(BigInt(endMs));
  } else if (numDays <= 7) {
    let day = new Date(startDayDate.getFullYear(), startDayDate.getMonth(), startDayDate.getDate());
    while (day.getTime() < endExclDate.getTime()) {
      const nextDay = new Date(day.getFullYear(), day.getMonth(), day.getDate() + 1);
      const span = nextDay.getTime() - day.getTime();
      for (let q = 0; q < 4; q++) {
        bounds.push(BigInt(Math.round(day.getTime() + (span * q) / 4)));
      }
      day = nextDay;
    }
    bounds.push(BigInt(endExclDate.getTime()));
  } else {
    let cur = new Date(startDayDate.getFullYear(), startDayDate.getMonth(), startDayDate.getDate());
    while (cur.getTime() < endExclDate.getTime()) {
      bounds.push(BigInt(cur.getTime()));
      cur = new Date(cur.getFullYear(), cur.getMonth(), cur.getDate() + 1);
    }
    bounds.push(BigInt(endExclDate.getTime()));
  }

  const prevStartDate = new Date(
    startDayDate.getFullYear(),
    startDayDate.getMonth(),
    startDayDate.getDate() - numDays,
  );
  return {
    preset: effectivePreset,
    customStartMs: normCustomStart,
    customEndMs: normCustomEnd,
    timezone: localTimeZoneId(),
    tzOffsetMinutes: localTzOffsetMinutes(nowMs),
    bucketBoundsMs: bounds,
    prevStartMs: BigInt(prevStartDate.getTime()),
  };
}
