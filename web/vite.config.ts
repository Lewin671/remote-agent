import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { execFileSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { contentSecurityPolicy } from "./src/content-security-policy.ts";
import react from "@vitejs/plugin-react";
import { serviceWorker } from "./service-worker.ts";
import { defineConfig, type Plugin } from "vite";

// The built page only runs its own scripts and only talks to the server.
// Builds carry the policy twice: in a meta tag, and in a _headers file for
// hosts like Cloudflare Pages, since frame-ancestors only works as a real
// header. It is left out of the dev server, which injects inline scripts.
// The small theme script runs before any network dependency. Authorize its
// exact bytes, in both policies, without allowing arbitrary inline scripts.
const themeScript = readFileSync(new URL("./index.html", import.meta.url), "utf8").match(/<script>([\s\S]*?)<\/script>/)![1];
const themeHash = createHash("sha256").update(themeScript).digest("base64");
const policy = contentSecurityPolicy(themeHash);

const CORE_WASM_VIRTUAL_ID = "virtual:core-wasm-urls";
const RESOLVED_CORE_WASM_VIRTUAL_ID = "\0" + CORE_WASM_VIRTUAL_ID;
const CORE_WASM_PATH = fileURLToPath(new URL("../build/core/web/core.wasm", import.meta.url));
// Cloudflare Pages rejects individual static assets above 25 MiB; cap built
// files at 24 MiB and split core.wasm into <=16 MiB content-hashed parts.
const MAX_PAGES_ASSET_BYTES = 24 * 1024 * 1024;
const WASM_PART_MAX_BYTES = 16 * 1024 * 1024;

function splitWasmBytes(raw: Buffer, maxPartBytes: number): Buffer[] {
  if (raw.length <= maxPartBytes) return [raw];
  if (raw.length < 8 || raw[0] !== 0x00 || raw[1] !== 0x61 || raw[2] !== 0x73 || raw[3] !== 0x6d) {
    throw new Error("core.wasm does not start with WebAssembly magic header");
  }
  const sections: Array<[number, number]> = [];
  let pos = 8;
  while (pos < raw.length) {
    const start = pos;
    pos += 1; // section id
    let size = 0;
    let shift = 0;
    while (true) {
      if (pos >= raw.length) throw new Error("truncated LEB128 in core.wasm");
      const byte = raw[pos++];
      size |= (byte & 0x7f) << shift;
      if ((byte & 0x80) === 0) break;
      shift += 7;
    }
    const end = pos + size;
    if (end > raw.length) throw new Error("truncated section payload in core.wasm");
    sections.push([start, end]);
    pos = end;
  }

  const parts: Buffer[] = [];
  let chunkStart = 0;
  let chunkEnd = 8;
  for (const [secStart, secEnd] of sections) {
    const secLen = secEnd - secStart;
    if (chunkEnd - chunkStart + secLen <= maxPartBytes) {
      chunkEnd = secEnd;
      continue;
    }
    if (chunkEnd > chunkStart) {
      parts.push(raw.subarray(chunkStart, chunkEnd));
    }
    if (secLen <= maxPartBytes) {
      chunkStart = secStart;
      chunkEnd = secEnd;
    } else {
      for (let off = secStart; off < secEnd; off += maxPartBytes) {
        parts.push(raw.subarray(off, Math.min(off + maxPartBytes, secEnd)));
      }
      chunkStart = secEnd;
      chunkEnd = secEnd;
    }
  }
  if (chunkEnd > chunkStart) {
    parts.push(raw.subarray(chunkStart, chunkEnd));
  }
  if (!Buffer.concat(parts).equals(raw)) {
    throw new Error("core.wasm split integrity check failed");
  }
  return parts;
}

function coreWasm(): Plugin {
  let isBuild = false;
  return {
    name: "core-wasm",
    configResolved(cfg) {
      isBuild = cfg.command === "build";
    },
    resolveId(id) {
      if (id === CORE_WASM_VIRTUAL_ID) return RESOLVED_CORE_WASM_VIRTUAL_ID;
      return undefined;
    },
    load(id) {
      if (id !== RESOLVED_CORE_WASM_VIRTUAL_ID) return undefined;
      if (!isBuild) {
        return `import url from ${JSON.stringify(CORE_WASM_PATH + "?url")};\nexport default [url];\n`;
      }
      const raw = readFileSync(CORE_WASM_PATH);
      const wholeHash = createHash("sha256").update(raw).digest("hex").slice(0, 8);
      const parts = splitWasmBytes(raw, WASM_PART_MAX_BYTES);
      const countTag = String(parts.length).padStart(2, "0");
      const refs = parts.map((part, idx) => {
        const idxTag = String(idx).padStart(2, "0");
        return this.emitFile({
          type: "asset",
          name: `core-${wholeHash}-${idxTag}-${countTag}.wasm`,
          source: part,
        });
      });
      return `export default [${refs.map((ref) => `import.meta.ROLLUP_FILE_URL_${ref}`).join(", ")}];\n`;
    },
  };
}

function csp(base: string): Plugin {
  return {
    name: "csp",
    apply: "build",
    transformIndexHtml: {
      order: "post",
      handler(html, ctx) {
        // The service worker keeps the files this page names, and only those:
        // the parts fetched on demand are listed here for it to keep too, so
        // that they are there offline and after a release replaces them on the
        // server. (It finds them by their path, wherever it stands in the page.)
        // app-entry is imported after the HTML can paint, but is required
        // for an offline launch just like a static script/style dependency.
        const bundle = ctx.bundle ?? {};
        const required = new Set<string>();
        const visit = (name: string) => {
          if (required.has(name)) return;
          required.add(name);
          const item = bundle[name];
          if (item?.type !== "chunk") return;
          for (const dependency of item.imports) visit(dependency);
          const meta = (item as typeof item & { viteMetadata?: { importedCss?: Set<string>; importedAssets?: Set<string> } }).viteMetadata;
          for (const css of meta?.importedCss ?? []) required.add(css);
          for (const asset of meta?.importedAssets ?? []) required.add(asset);
        };
        let appEntryChunk = "";
        for (const [name, item] of Object.entries(bundle)) {
          if (item.type === "chunk" && item.facadeModuleId?.endsWith("/src/app-entry.tsx")) {
            appEntryChunk = name;
            visit(name);
          }
        }
        const wasmAssets = Object.keys(bundle).filter((name) => /^assets\/core-.*\.wasm$/.test(name)).sort();
        for (const name of wasmAssets) required.add(name);
        const parts = Object.keys(bundle).filter((name) => /^assets\/.*\.(js|css|wasm)$/.test(name) && !required.has(name) && !html.includes(base + name)).sort();
        const preloads = [
          ...(appEntryChunk ? [`\n    <link rel="modulepreload" href="${base}${appEntryChunk}" crossorigin>`] : []),
          ...wasmAssets.map((name) => `\n    <link rel="preload" href="${base}${name}" as="fetch" crossorigin="anonymous">`),
        ].join("");
        const keep = (required.size ? `\n    <meta name="app-files" content="${[...required].sort().map((name) => base + name).join(" ")}">` : "") +
          (parts.length ? `\n    <meta name="on-demand-files" content="${parts.map((name) => base + name).join(" ")}">` : "");
        return html.replace("<head>", `<head>\n    <meta http-equiv="Content-Security-Policy" content="${policy.join("; ")}">${keep}${preloads}`);
      },
    },
    generateBundle(_, bundle) {
      for (const [name, item] of Object.entries(bundle)) {
        const size = item.type === "chunk" ? Buffer.byteLength(item.code) : Buffer.byteLength(item.source);
        if (size > MAX_PAGES_ASSET_BYTES) {
          this.error(`${name} is ${(size / (1024 * 1024)).toFixed(2)} MiB, exceeding Cloudflare Pages 25 MiB per-file limit`);
        }
      }
      if (base !== "/") {
        // Archived /p<N>/ compatibility builds are copied inside the root
        // deployment's dist/ directory; root owns _headers and 404.html.
        return;
      }
      // Only the files this build made are kept for good. A name it did
      // not make must not be: a host may answer it with something else
      // (Cloudflare Pages answers a missing path with the page itself while
      // a release is spreading), and a browser holding that for a year
      // never loads the page again.
      const hashed = Object.keys(bundle)
        .filter((name) => name.startsWith("assets/"))
        .sort()
        .flatMap((name) => [`/${name}`, "  Cache-Control: public, max-age=31536000, immutable"]);
      // Cloudflare Pages reads at most 100 rules and drops the rest.
      if (hashed.length / 2 + 1 > 90) this.error(`${hashed.length / 2} built assets: too many header rules for Cloudflare Pages`);
      const headers = [
        "/*",
        `  Content-Security-Policy: ${[...policy, "frame-ancestors 'none'"].join("; ")}`,
        "  X-Content-Type-Options: nosniff",
        "  Referrer-Policy: no-referrer",
        "  Permissions-Policy: camera=(), microphone=(), geolocation=()",
        "  Strict-Transport-Security: max-age=31536000",
        // Built assets carry a content hash in their name: never asked for
        // again. Fonts keep their names, so they are only kept for a while.
        ...hashed,
        "/p*/assets/*",
        "  Cache-Control: public, max-age=31536000, immutable",
        "/fonts/*",
        "  Cache-Control: public, max-age=2592000",
        "",
      ].join("\n");
      this.emitFile({ type: "asset", fileName: "_headers", source: headers });
      // Every route is in the fragment of "/", so any other path is simply
      // not there. With a 404.html, Cloudflare Pages says so instead of
      // answering every missing path with the page.
      this.emitFile({
        type: "asset",
        fileName: "404.html",
        source: '<!doctype html>\n<meta charset="utf-8">\n<title>Not found</title>\n<p>Not found. <a href="/">Open remote-agent</a></p>\n',
      });
    },
  };
}

// RA_PROXY=https://server makes the dev and preview servers forward the
// API and the stream to that server, for browsers whose content blockers
// stop cross-site WebSockets from localhost. Build with
// VITE_SAME_ORIGIN_API=1 so the page calls its own origin.
const target = process.env.RA_PROXY;
const proxy = target
  ? {
      "/remoteagent.v1.": { target, changeOrigin: true },
      "/healthz": { target, changeOrigin: true },
      "/v1/stream": { target, changeOrigin: true, ws: true },
      "/v1/term": { target, changeOrigin: true, ws: true },
    }
  : undefined;

const productVersion = readFileSync(new URL("../version.properties", import.meta.url), "utf8").match(/^version=(.+)$/m)![1];
const commit = execFileSync("git", ["rev-parse", "HEAD"], { encoding: "utf8" }).trim();
const version = process.env.RA_OFFICIAL_RELEASE === "true" ? productVersion : `${productVersion}-dev.${commit.slice(0, 7)}`;

function normalizeBase(raw?: string): string {
  const s = (raw ?? "/").trim();
  if (!s || s === "/") return "/";
  if (!/^\/[A-Za-z0-9._/-]+\/$/.test(s) || s.includes("//") || s.includes("..")) {
    throw new Error(`VITE_BASE must be "/" or a normalized subpath like "/p18/", got ${JSON.stringify(raw)}`);
  }
  return s;
}

const base = normalizeBase(process.env.VITE_BASE);
const compatPeer = (process.env.VITE_COMPAT_PEER ?? "").trim();
if (compatPeer && !/^[1-9]\d*$/.test(compatPeer)) {
  throw new Error(`VITE_COMPAT_PEER must be a positive integer, got ${JSON.stringify(compatPeer)}`);
}

export default defineConfig({
  base,
  define: {
    "import.meta.env.VITE_PRODUCT_VERSION": JSON.stringify(version),
    "import.meta.env.VITE_BUILD_COMMIT": JSON.stringify(commit),
    "import.meta.env.VITE_COMPAT_PEER": JSON.stringify(compatPeer),
  },
  plugins: [coreWasm(), react(), csp(base), ...(base === "/" ? [serviceWorker()] : [])],
  build: {
    rollupOptions: {
      output: {
        // Libraries change far less often than the app: in a chunk of their
        // own they keep their name, and browsers their copy, across releases.
        manualChunks: (id) => {
          if (id.endsWith("/build/core/web/wasm_exec.js")) return "wasm_exec";
          return /node_modules\/(react|react-dom|scheduler|@bufbuild)\//.test(id) ? "vendor" : undefined;
        },
      },
    },
  },
  server: {
    port: 5173,
    strictPort: true,
    proxy,
    fs: {
      allow: [
        fileURLToPath(new URL(".", import.meta.url)),
        fileURLToPath(new URL("../build/core/web", import.meta.url)),
      ],
    },
  },
  preview: { port: 4173, strictPort: true, proxy },
});
