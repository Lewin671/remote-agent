#!/usr/bin/env node
/**
 * Render the remote-agent keynote product animation from docs/assets/keynote-stage.html.
 *
 * Outputs:
 *   - docs/assets/keynote.webp        (inline auto-playing README hero, English)
 *   - docs/assets/keynote.zh-CN.webp  (inline auto-playing README hero, Simplified Chinese)
 *   - Optional 1080p MP4 masters when --mp4-dir <dir> is passed.
 *
 * Usage:
 *   node docs/assets/make-keynote.mjs [--mp4-dir /path/to/out]
 */
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import { createRequire } from "node:module";
import os from "node:os";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const HERE = path.dirname(fileURLToPath(import.meta.url));
const STAGE_URL = pathToFileURL(path.join(HERE, "keynote-stage.html")).href;

const DURATION = 25.0;
const FPS = 24;
const TOTAL_FRAMES = Math.round(DURATION * FPS); // 600 frames
const WORKERS = Math.min(6, Math.max(2, os.cpus().length >> 1));

const args = process.argv.slice(2);
const mp4Idx = args.indexOf("--mp4-dir");
const MP4_DIR = mp4Idx >= 0 ? path.resolve(args[mp4Idx + 1]) : null;

async function loadPlaywright() {
  const req = createRequire(import.meta.url);
  const searchBases = [
    HERE,
    ...(process.env.NODE_PATH ? process.env.NODE_PATH.split(path.delimiter) : []),
  ].filter(Boolean);
  for (const mod of ["playwright-core", "playwright"]) {
    try {
      const resolved = req.resolve(mod, { paths: searchBases });
      return req(resolved);
    } catch {}
  }
  throw new Error("playwright-core not found; set NODE_PATH to a Playwright installation");
}

function findChrome() {
  const candidates = [
    process.env.CHROME_PATH,
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
    "/usr/bin/google-chrome",
    "/usr/bin/chromium",
    "/usr/bin/chromium-browser",
  ].filter(Boolean);
  for (const c of candidates) {
    if (fs.existsSync(c)) return c;
  }
  return undefined;
}

/** Generate a subtle, tasteful 25s stereo WAV track (warm ambient studio pad + delicate UI taps). */
function writeKeynoteAudio(wavPath) {
  const sr = 44100;
  const samples = Math.round(DURATION * sr);
  const left = new Float32Array(samples);
  const right = new Float32Array(samples);

  // Warm, super-quiet ambient fifths pad (C3 130.81Hz, G3 196.00Hz, D4 293.66Hz, E4 329.63Hz)
  const freqs = [130.81, 196.0, 293.66, 329.63];
  for (let i = 0; i < samples; i++) {
    const t = i / sr;
    const envIn = Math.min(1, t / 1.8);
    const envOut = Math.min(1, (DURATION - t) / 1.8);
    const swell = 0.75 + 0.25 * Math.sin((2 * Math.PI * t) / 8.33);
    const amp = 0.022 * envIn * envOut * swell;
    let sL = 0;
    let sR = 0;
    for (let k = 0; k < freqs.length; k++) {
      const f = freqs[k];
      const detune = k % 2 === 0 ? 1.0008 : 0.9992;
      sL += Math.sin(2 * Math.PI * f * t) * (1 / (k + 1.4));
      sR += Math.sin(2 * Math.PI * f * detune * t + 0.3 * k) * (1 / (k + 1.4));
    }
    left[i] = sL * amp;
    right[i] = sR * amp;
  }

  // Soft tactile glass click helper
  const addTap = (t0, pitch = 1150, gain = 0.10) => {
    const start = Math.round(t0 * sr);
    const len = Math.round(0.055 * sr);
    for (let j = 0; j < len && start + j < samples; j++) {
      const dt = j / sr;
      const env = Math.exp(-dt * 95);
      const wave = Math.sin(2 * Math.PI * pitch * dt) * 0.7 + Math.sin(2 * Math.PI * pitch * 1.9 * dt) * 0.3;
      left[start + j] += wave * env * gain;
      right[start + j] += wave * env * gain;
    }
  };

  // Soft completion two-note harmonic chime (G4 -> D5) when tests pass at t = 9.25s
  const addChime = (t0, freq, gain = 0.055) => {
    const start = Math.round(t0 * sr);
    const len = Math.round(0.85 * sr);
    for (let j = 0; j < len && start + j < samples; j++) {
      const dt = j / sr;
      const attack = Math.min(1, dt / 0.012);
      const decay = Math.exp(-dt * 4.8);
      const wave = Math.sin(2 * Math.PI * freq * dt) + 0.25 * Math.sin(2 * Math.PI * freq * 2 * dt);
      left[start + j] += wave * attack * decay * gain;
      right[start + j] += wave * attack * decay * gain * 0.95;
    }
  };

  addTap(7.52, 1080, 0.11);   // Tap "Allow"
  addChime(9.22, 392.0, 0.045);
  addChime(9.34, 587.33, 0.05);
  addTap(12.18, 1240, 0.09);  // Tap "Terminal"

  // Encode 16-bit PCM WAV
  const dataBytes = samples * 4;
  const buf = Buffer.alloc(44 + dataBytes);
  buf.write("RIFF", 0);
  buf.writeUInt32LE(36 + dataBytes, 4);
  buf.write("WAVE", 8);
  buf.write("fmt ", 12);
  buf.writeUInt32LE(16, 16);
  buf.writeUInt16LE(1, 20);      // PCM
  buf.writeUInt16LE(2, 22);      // Stereo
  buf.writeUInt32LE(sr, 24);
  buf.writeUInt32LE(sr * 4, 28);
  buf.writeUInt16LE(4, 32);
  buf.writeUInt16LE(16, 34);
  buf.write("data", 36);
  buf.writeUInt32LE(dataBytes, 40);
  let off = 44;
  for (let i = 0; i < samples; i++) {
    const l = Math.max(-1, Math.min(1, left[i]));
    const r = Math.max(-1, Math.min(1, right[i]));
    buf.writeInt16LE(Math.round(l * 32767), off);
    buf.writeInt16LE(Math.round(r * 32767), off + 2);
    off += 4;
  }
  fs.writeFileSync(wavPath, buf);
}

async function renderLanguage(browser, lang, tmpBase, wavPath) {
  const frameDir = path.join(tmpBase, `frames-${lang}`);
  const webpFrameDir = path.join(tmpBase, `webp-${lang}`);
  fs.mkdirSync(frameDir, { recursive: true });
  fs.mkdirSync(webpFrameDir, { recursive: true });

  console.log(`[${lang}] Capturing ${TOTAL_FRAMES} frames across ${WORKERS} headless pages...`);
  const pages = await Promise.all(
    Array.from({ length: WORKERS }, async () => {
      const ctx = await browser.newContext({
        viewport: { width: 1920, height: 1080 },
        deviceScaleFactor: 1,
      });
      const p = await ctx.newPage();
      await p.goto(`${STAGE_URL}?lang=${lang}`);
      return { ctx, p };
    })
  );

  let nextFrame = 0;
  await Promise.all(
    pages.map(async ({ p }) => {
      while (true) {
        const idx = nextFrame++;
        if (idx >= TOTAL_FRAMES) break;
        const t = idx / FPS;
        await p.evaluate((ts) => window.setTime(ts), t);
        const out = path.join(frameDir, `f_${String(idx).padStart(4, "0")}.png`);
        await p.screenshot({ path: out, omitBackground: true });
      }
    })
  );

  await Promise.all(pages.map(({ ctx }) => ctx.close()));

  // 1) Downscale to 1152x648 15fps RGBA frames & assemble animated WebP via img2webp (-min_size delta optimization)
  console.log(`[${lang}] Encoding inline animated WebP...`);
  const suffix = lang === "zh" ? ".zh-CN" : "";
  const outWebp = path.join(HERE, `keynote${suffix}.webp`);
  const webpFps = 15;

  execFileSync(
    "ffmpeg",
    [
      "-y",
      "-loglevel", "error",
      "-framerate", String(FPS),
      "-start_number", "0",
      "-i", path.join(frameDir, "f_%04d.png"),
      "-vf", `fps=${webpFps},scale=1152:648:flags=lanczos`,
      path.join(webpFrameDir, "w_%04d.png"),
    ],
    { stdio: "inherit" }
  );

  const webpCount = Math.round(DURATION * webpFps);
  // Start inline README loop at t=5.0s (Act 2 Mac + E2EE + iPhone hero) so frame 0 shows the product UI immediately
  const startOffset = Math.round(5.0 * webpFps);
  const allFrames = Array.from({ length: webpCount }, (_, i) =>
    path.join(webpFrameDir, `w_${String(i + 1).padStart(4, "0")}.png`)
  );
  const frameFiles = [...allFrames.slice(startOffset), ...allFrames.slice(0, startOffset)];
  const frameMs = Math.round(1000 / webpFps);
  execFileSync(
    "img2webp",
    ["-loop", "0", "-min_size", "-kmin", "15", "-kmax", "45", "-d", String(frameMs), "-lossy", "-q", "72", "-m", "4", ...frameFiles, "-o", outWebp],
    { stdio: "inherit" }
  );
  const webpSizeMB = (fs.statSync(outWebp).size / (1024 * 1024)).toFixed(2);
  console.log(`[${lang}] Wrote ${outWebp} (${webpSizeMB} MiB)`);

  // 2) Optional 1080p MP4 master (composited over #050507 cinema backdrop + subtle audio track)
  if (MP4_DIR) {
    fs.mkdirSync(MP4_DIR, { recursive: true });
    const mp4Name = lang === "zh" ? "remote-agent-keynote-zh-CN.mp4" : "remote-agent-keynote-en.mp4";
    const outMp4 = path.join(MP4_DIR, mp4Name);
    console.log(`[${lang}] Encoding 1080p MP4 master -> ${outMp4}`);
    execFileSync(
      "ffmpeg",
      [
        "-y",
        "-loglevel", "error",
        "-f", "lavfi", "-i", `color=c=#050507:s=1920x1080:r=${FPS}:d=${DURATION}`,
        "-framerate", String(FPS), "-start_number", "0", "-i", path.join(frameDir, "f_%04d.png"),
        "-i", wavPath,
        "-filter_complex", "[0:v][1:v]overlay=0:0:format=auto,fps=60[v]",
        "-map", "[v]",
        "-map", "2:a",
        "-c:v", "libx264",
        "-profile:v", "high",
        "-crf", "17",
        "-preset", "slow",
        "-pix_fmt", "yuv420p",
        "-c:a", "aac",
        "-b:a", "192k",
        "-shortest",
        "-movflags", "+faststart",
        outMp4,
      ],
      { stdio: "inherit" }
    );
    // Also copy poster still (Act 2 Mac + iPhone hero frame at t=6.8s)
    const posterIdx = String(Math.round(6.8 * FPS)).padStart(4, "0");
    fs.copyFileSync(
      path.join(frameDir, `f_${posterIdx}.png`),
      path.join(MP4_DIR, lang === "zh" ? "poster-zh-CN.png" : "poster-en.png")
    );
    const mp4SizeMB = (fs.statSync(outMp4).size / (1024 * 1024)).toFixed(2);
    console.log(`[${lang}] Wrote ${outMp4} (${mp4SizeMB} MiB)`);
  }
}

const { chromium } = await loadPlaywright();
const tmpBase = fs.mkdtempSync(path.join(os.tmpdir(), "ra-keynote-"));
try {
  const wavPath = path.join(tmpBase, "keynote.wav");
  writeKeynoteAudio(wavPath);
  const browser = await chromium.launch({
    executablePath: findChrome(),
    headless: true,
  });
  try {
    for (const lang of ["en", "zh"]) {
      await renderLanguage(browser, lang, tmpBase, wavPath);
    }
  } finally {
    await browser.close();
  }
} finally {
  fs.rmSync(tmpBase, { recursive: true, force: true });
}
