// Browser WASM Intl timezone & DST resolution (WASM builds lack tzdata).
import * as l10n from "../../i18n";

const zoneFormatters = new Map<string, Intl.DateTimeFormat>();

function zonePartsFormatter(zone: string): Intl.DateTimeFormat {
  let fmt = zoneFormatters.get(zone);
  if (!fmt) {
    fmt = new Intl.DateTimeFormat("en-CA", {
      timeZone: zone, year: "numeric", month: "2-digit", day: "2-digit",
      hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23",
    });
    zoneFormatters.set(zone, fmt);
  }
  return fmt;
}

export function isValidZone(zone: string): boolean {
  const z = zone.trim();
  if (!z) return false;
  try { zonePartsFormatter(z); return true; } catch { return false; }
}

function zoneWallParts(ms: number, zone: string) {
  const out: Record<string, number> = {};
  for (const part of zonePartsFormatter(zone).formatToParts(new Date(ms))) {
    if (part.type !== "literal") out[part.type] = Number(part.value);
  }
  return { year: out.year, month: out.month, day: out.day, hour: out.hour === 24 ? 0 : out.hour, minute: out.minute, second: out.second };
}

const pad2 = (n: number) => String(n).padStart(2, "0");

export function formatZonedDate(ms: bigint | number, zone: string): string {
  const n = Number(ms);
  if (!Number.isFinite(n) || n <= 0 || !isValidZone(zone)) return "";
  const p = zoneWallParts(n, zone);
  return `${p.year}-${pad2(p.month)}-${pad2(p.day)}`;
}

export function formatZonedDatetimeLocal(ms: bigint | number, zone: string): string {
  const n = Number(ms);
  if (!Number.isFinite(n) || n <= 0 || !isValidZone(zone)) return "";
  const p = zoneWallParts(n, zone);
  return `${p.year}-${pad2(p.month)}-${pad2(p.day)}T${pad2(p.hour)}:${pad2(p.minute)}`;
}

export function resolveZonedWall(dateStr: string, timeStr: string, zone: string, second = 0): { valid: boolean; ms?: bigint; gap?: boolean } {
  const dm = /^(\d{4})-(\d{2})-(\d{2})$/.exec(dateStr.trim()), tm = /^(\d{2}):(\d{2})$/.exec(timeStr.trim()), z = zone.trim();
  if (!dm || !tm || !isValidZone(z) || !Number.isInteger(second) || second < 0 || second > 59) return { valid: false };
  const year = Number(dm[1]), month = Number(dm[2]), day = Number(dm[3]), hour = Number(tm[1]), minute = Number(tm[2]);
  const check = new Date(Date.UTC(year, month - 1, day));
  if (check.getUTCFullYear() !== year || check.getUTCMonth() + 1 !== month || check.getUTCDate() !== day || hour < 0 || hour > 23 || minute < 0 || minute > 59) {
    return { valid: false };
  }
  const utcWall = Date.UTC(year, month - 1, day, hour, minute, second);
  const offsetAt = (probeMs: number) => {
    const p = zoneWallParts(probeMs, z);
    return Date.UTC(p.year, p.month - 1, p.day, p.hour, p.minute, p.second) - probeMs;
  };
  const cand = utcWall - offsetAt(utcWall - offsetAt(utcWall));
  const matchesWall = (ms: number) => {
    const p = zoneWallParts(ms, z);
    return p.year === year && p.month === month && p.day === day && p.hour === hour && p.minute === minute && p.second === second;
  };
  if (!matchesWall(cand)) return { valid: true, gap: true };
  // Prefer the earlier instant when a DST fall-back repeats the same wall time.
  let best = cand;
  for (const offset of [3600_000, 1800_000]) {
    const earlier = cand - offset;
    if (matchesWall(earlier) && earlier < best) best = earlier;
  }
  return { valid: true, ms: BigInt(best), gap: false };
}

const weekdayFormatters = new Map<string, Intl.DateTimeFormat>();

export function weekdayShortLabel(day: number): string {
  const loc = l10n.localeStore.snapshot();
  let fmt = weekdayFormatters.get(loc);
  if (!fmt) {
    if (weekdayFormatters.size >= 16) weekdayFormatters.clear();
    fmt = new Intl.DateTimeFormat(loc, { weekday: "short", timeZone: "UTC" });
    weekdayFormatters.set(loc, fmt);
  }
  return fmt.format(new Date(Date.UTC(2024, 0, 7 + (day % 7))));
}
