import type { UsageStripPointView } from "./gen/remoteagent/core/v1/usage_view_pb";

export interface StripPaths {
  d: string;
  dots: Array<{ x: number; y: number }>;
  coords: Array<{ x: number; y: number } | null>;
}

export function buildStripPaths(
  points: readonly UsageStripPointView[],
  scaleMin: number,
  scaleMax: number,
  width: number,
  height: number,
): StripPaths {
  const n = points.length;
  if (n === 0 || width <= 0 || height <= 0) {
    return { d: "", dots: [], coords: [] };
  }
  const span = Math.max(scaleMax - scaleMin, 1e-9);
  const innerH = Math.max(1, height - 6);
  const coords = points.map((pt, i) => {
    if (!pt.hasValue) return null;
    const x = ((i + 0.5) / n) * width;
    const y = height - 3 - ((pt.value - scaleMin) / span) * innerH;
    return { x, y };
  });

  let d = "";
  const dots: Array<{ x: number; y: number }> = [];
  let pen = false;
  for (let i = 0; i < coords.length; i++) {
    const c = coords[i];
    if (!c) {
      pen = false;
      continue;
    }
    const prev = i > 0 ? coords[i - 1] : null;
    const next = i + 1 < coords.length ? coords[i + 1] : null;
    if (!prev && !next) {
      dots.push(c);
      pen = false;
      continue;
    }
    d += `${pen ? "L" : "M"}${c.x.toFixed(1)} ${c.y.toFixed(1)}`;
    pen = true;
  }
  return { d, dots, coords };
}
