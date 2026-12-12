// Service worker: shows push notifications and opens their session.
import { pushContent } from "./sw-notify";
// Scheduled content is verified and decrypted locally; other pushes remain generic.

self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", (e) => e.waitUntil(self.clients.claim()));

// The app shell is kept here, so that opening the app does not wait for
// the network: the page as last fetched is answered at once and fetched
// again in the background for next time. Its scripts and styles carry a
// content hash in their names and never change. Nothing of the API goes
// through here: that is another origin.
const SHELL = "shell-v1";

// How many scripts and styles are kept: a few builds' worth (a build has
// some thirty, with the parts fetched on demand), so that a tab still
// running an earlier build finds its own.
const ASSETS = 120;

// Files are kept and found by path alone: the same file is asked for by
// a script tag, by an import and from here, with different request headers.
const any = { ignoreVary: true, ignoreSearch: true };

async function keep(cache, key, res) {
  const headers = new Headers(res.headers);
  headers.set("x-kept-at", String(Date.now()));
  const clone = res.clone();
  const body = clone.body ?? await clone.blob();
  await cache.put(key, new Response(body, { status: res.status, statusText: res.statusText, headers }));
}

// A file that is really there: the host answers a path it does not have
// with the page itself.
function found(res, path) {
  // "default" is a copy kept here; anything else came from elsewhere.
  return res.ok && (res.type === "basic" || res.type === "default") && (path === "/" || !/text\/html/.test(res.headers.get("content-type") || ""));
}

async function prune(cache, active) {
  const assetReqs = (await cache.keys()).filter((req) => new URL(req.url).pathname.startsWith("/assets/"));
  if (assetReqs.length <= ASSETS) return;
  if (!active) {
    const page = await cache.match("/", any);
    active = new Set(page ? (await page.text()).match(/\/assets\/[\w.-]+/g) || [] : []);
  }
  let protectedCount = 0;
  const evictable = [];
  for (const req of assetReqs) {
    const path = new URL(req.url).pathname;
    if (active.has(path)) {
      protectedCount++;
      continue;
    }
    const res = await cache.match(path, any);
    evictable.push({ req, at: Number(res && res.headers.get("x-kept-at")) || 0 });
  }
  evictable.sort((a, b) => b.at - a.at);
  const keepExtra = Math.max(0, ASSETS - protectedCount);
  for (const a of evictable.slice(keepExtra)) await cache.delete(a.req);
}

// How long one file may take and how many tries it gets: the way to the
// host is slow and now and then stalls, and a fetch that never ends would
// hold the new page back for good.
const WAIT = 30_000;
const TRIES = 3;

// A file read in full within the time allowed, or an error. A further try
// goes past the browser's own cache: a copy cut short there stalls every
// read of it, and fetching the file anew also replaces that copy.
async function get(path, init, tries = TRIES) {
  for (let i = 1; ; i++) {
    const ctl = new AbortController();
    const timer = setTimeout(() => ctl.abort(), WAIT);
    try {
      const res = await fetch(path, { ...init, ...(i > 1 && { cache: "reload" }), signal: ctl.signal });
      const body = await res.blob();
      return new Response(body, { status: res.status, statusText: res.statusText, headers: res.headers });
    } catch (err) {
      if (i >= tries) throw err;
    } finally {
      clearTimeout(timer);
    }
  }
}

// Keeps a newly fetched page, but only together with the scripts and
// styles it names: a release may replace them on the server before the
// page is next opened, and a kept page without its scripts is a blank one.
// They are fetched side by side, and the page is kept once all are in. The
// page also lists the files of the parts it fetches on demand (settings, the
// terminal): they are kept as well, so that they are there offline, but one
// that cannot be had is no reason to keep the old page.
async function adopt(cache, res) {
  if (!found(res, "/")) return { ok: false, changed: false };
  const html = await res.clone().text();
  const listed = /<meta name="on-demand-files" content="([^\x22]*)">/.exec(html);
  const names = (text) => [...new Set(text.match(/\/assets\/[\w.-]+/g) || [])];
  const required = names(listed ? html.replace(listed[0], "") : html);
  const onDemand = listed ? names(listed[1]).filter((path) => !required.includes(path)) : [];
  const fetchFile = async (path, tries) => {
    const cached = await cache.match(path, any);
    if (cached && found(cached, path)) return [path, null];
    const got = await get(path, undefined, tries);
    if (!found(got, path)) throw new Error("not found: " + path);
    return [path, got];
  };
  const [files, more] = await Promise.all([
    Promise.all(required.map((path) => fetchFile(path, TRIES))),
    Promise.allSettled(onDemand.map((path) => fetchFile(path, 1))),
  ]);
  for (const [path, got] of files) if (got) await keep(cache, path, got);
  for (const r of more) if (r.status === "fulfilled" && r.value[1]) await keep(cache, r.value[0], r.value[1]);
  const cachedPage = await cache.match("/", any);
  const cachedHtml = cachedPage && found(cachedPage, "/") ? await cachedPage.text() : null;
  const htmlChanged = cachedHtml !== html;
  if (htmlChanged) await keep(cache, "/", res);
  await prune(cache, new Set([...required, ...onDemand]));
  return { ok: true, changed: htmlChanged };
}

// Fetches the page again and keeps it for next time; one at a time.
// The open pages are told when it is in, so that they can move to it.
let refreshing = null;
function refresh() {
  refreshing ||= (async () => {
    try {
      const cache = await caches.open(SHELL);
      const { ok, changed } = await adopt(cache, await get("/", { cache: "no-cache" }));
      if (!ok) return false;
      if (changed) {
        for (const w of await self.clients.matchAll({ type: "window" })) w.postMessage({ type: "shell" });
      }
      return true;
    } finally {
      refreshing = null;
    }
  })();
  return refreshing;
}

async function shell(e) {
  const url = new URL(e.request.url);
  const cache = await caches.open(SHELL);
  if (e.request.mode === "navigate") {
    // Every route is the one page; the route is in the fragment. It is
    // answered from the copy kept, which is fetched again for next time.
    e.waitUntil(refresh().catch(() => undefined));
    return (await cache.match("/", any)) || fetch(new Request("/", { cache: "no-cache" }));
  }
  // A page asks past the caches after a load of its files has failed: the
  // copy kept is then not trusted either, and is replaced by the one fetched.
  const kept = e.request.cache === "reload" ? undefined : await cache.match(url.pathname, any);
  const hashed = url.pathname.startsWith("/assets/");
  if (kept && hashed) return kept;
  const fresh = fetch(e.request).then((res) => {
    // The page gets the answer as it arrives, not once it is all in: the
    // large files are read as they come, and a read that stalls is the
    // page's to give up. keep() takes its copy before the answer is returned.
    if (found(res, url.pathname)) {
      e.waitUntil(keep(cache, url.pathname, res).then(() => hashed && prune(cache)).catch(() => undefined));
    }
    return res;
  });
  if (!kept) return fresh;
  e.waitUntil(fresh.catch(() => undefined));
  return kept;
}

self.addEventListener("fetch", (e) => {
  const url = new URL(e.request.url);
  if (e.request.method !== "GET" || url.origin !== self.location.origin) return;
  const kept = (e.request.mode === "navigate" && url.pathname === "/") || /^\/(assets|fonts)\//.test(url.pathname) || /^\/[\w.-]+\.(png|webmanifest)$/.test(url.pathname);
  if (!kept) return;
  // Whatever goes wrong here, the network still answers.
  e.respondWith(shell(e).catch(() => fetch(e.request)));
});

// A page asks for the newest build now: the answer says whether it is kept.
self.addEventListener("message", (e) => {
  if (e.data?.type !== "refresh" || !e.ports[0]) return;
  const port = e.ports[0];
  e.waitUntil(refresh().then((ok) => port.postMessage({ ok }), () => port.postMessage({ ok: false })));
});

// Match the app's session route, including its decoded argument. A different
// page (or an invalid URL) is never evidence that this result is already visible.
function viewingSession(window, session) {
  if (!session) return false;
  try {
    const route = new URL(window.url).hash.replace(/^#\/?/, "");
    return route.startsWith("s/") && decodeURIComponent(route.slice(2)) === session;
  } catch {
    return false;
  }
}

self.addEventListener("push", (e) => {
  let d = {};
  try {
    d = e.data ? e.data.json() : {};
    if (!d || typeof d !== "object" || Array.isArray(d)) d = {};
  } catch {
    d = {};
  }
  e.waitUntil(
    (async () => {
      // Ordinary pushes are suppressed anywhere in the focused app. Scheduled
      // results are suppressed only while that exact session is being viewed.
      const windows = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
      const security = typeof d.tag === "string" && d.tag.endsWith("/NOTIFY_KIND_SECURITY");
      if (security) for (const w of windows) w.postMessage({ type: "security" });
      const scheduled = typeof d.tag === "string" && d.tag.endsWith("/NOTIFY_KIND_SCHEDULED");
      if (windows.some((w) => w.visibilityState === "visible" && w.focused && (!scheduled || viewingSession(w, d.session)))) return;
      const content = await pushContent(d);
      await self.registration.showNotification(content.title, {
        body: content.body,
        tag: content.tag || d.tag,
        renotify: true,
        icon: "/icon-192.png",
        badge: "/icon-192.png",
        data: content.machineId ? { machineStatus: content.machineId } : { session: d.session || "", security },
      });
    })(),
  );
});

self.addEventListener("notificationclick", (e) => {
  e.notification.close();
  const session = e.notification.data && e.notification.data.session;
  const security = e.notification.data?.security === true;
  const machine=e.notification.data?.machineStatus;
  const url = machine ? "/#/machine-status/"+encodeURIComponent(machine) : security ? "/#/settings/security" : "/" + (session ? "#/s/" + encodeURIComponent(session) : "");
  e.waitUntil(
    (async () => {
      const windows = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
      for (const w of windows) {
        if ("focus" in w) {
          await w.focus();
          if ((machine || security || session) && "navigate" in w) await w.navigate(url);
          return;
        }
      }
      await self.clients.openWindow(url);
    })(),
  );
});
