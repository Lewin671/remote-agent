import "../../build/core/web/wasm_exec.js";
import { concatWasmResponses, RemoteAgentCore, type WireNotifyDisplay, type WireText } from "./core/projection";
import { readV4RecordForNotify } from "./core/security-notify-idb";
import { currentLocale } from "./i18n/locale-state";
import { localeData, swNotifyMessages } from "./i18n/sw-notify.generated";

const MAX_PAYLOAD = 3993;
const SHELL_CACHE = "shell-v1";
const ANY_VARY = { ignoreVary: true, ignoreSearch: true };
type PushData = { title?: string; body?: string; tag?: string; session?: string; machine?: string; content?: string };

// Wire enum numbers from proto/remoteagent/v1/relay.proto (NotifyKind).
const NOTIFY_KIND_UNSPECIFIED = 0;
const NOTIFY_KIND_TURN_ENDED = 2;
const NOTIFY_KIND_SCHEDULED = 4;
const NOTIFY_KIND_MACHINE_DISK = 5;

type SwMsgVal = string | { readonly plural?: string; readonly select?: string; readonly forms: Readonly<Record<string, string>> };

const pluralCache = new Map<string, Intl.PluralRules>();
function t(key: string, args?: Record<string, string | number>): string {
  const loc = currentLocale();
  const table = (swNotifyMessages[loc] ?? swNotifyMessages[localeData.default]) as Readonly<Record<string, SwMsgVal>>;
  const fallbackTable = swNotifyMessages[localeData.default] as Readonly<Record<string, SwMsgVal>>;
  let val: SwMsgVal | undefined = table[key] ?? fallbackTable[key];
  if (!val) return key;
  const values = args ?? {};
  if (typeof val !== "string") {
    const selected = val.plural ? values[val.plural] : values[val.select!];
    let form: string;
    if (val.plural) {
      let rules = pluralCache.get(loc);
      if (!rules) {
        rules = new Intl.PluralRules(loc);
        pluralCache.set(loc, rules);
      }
      form = rules.select(Number(selected));
    } else {
      form = String(selected);
    }
    val = val.forms[form] ?? val.forms.other ?? "";
  }
  return val.replace(/\{([a-z][a-zA-Z0-9]*)\}/g, (_, name: string) => (name in values ? String(values[name]) : ""));
}

function renderWireText(wt?: WireText): string {
  if (!wt) return "";
  if (wt.join?.length) {
    const sep = wt.separatorKey ? t(wt.separatorKey) : (wt.separatorLiteral ?? "");
    return wt.join.map((p) => renderWireText(p)).filter(Boolean).join(sep);
  }
  if (wt.key) {
    const args: Record<string, string | number> = {};
    for (const a of wt.args ?? []) {
      if (a.str !== undefined) args[a.name] = a.str;
      else if (a.int !== undefined) args[a.name] = a.int;
      else if (a.float !== undefined) args[a.name] = a.float;
      else if (a.text !== undefined) args[a.name] = renderWireText(a.text);
    }
    return t(wt.key, args);
  }
  return wt.literal ?? "";
}

let swCore: RemoteAgentCore | undefined;
let swCoreLoading: Promise<RemoteAgentCore> | undefined;

const MULTI_PART_CORE_WASM_RE = /^\/assets\/core-([0-9a-f]{8})-(\d{2})-(\d{2})-[\w-]+\.wasm$/;
const ANY_CORE_WASM_RE = /^\/assets\/core-[\w.-]+\.wasm$/;

type WasmCacheLike = Pick<Cache, "match" | "keys">;

function completeOrderedWasmPaths(paths: readonly string[]): string[] | undefined {
  if (paths.length === 0) return undefined;
  const groups = new Map<string, { count: number; byIdx: Map<number, string> }>();
  const singles: string[] = [];
  for (const path of paths) {
    const m = MULTI_PART_CORE_WASM_RE.exec(path);
    if (!m) {
      if (ANY_CORE_WASM_RE.test(path)) singles.push(path);
      continue;
    }
    const [, wholeHash, idxStr, countStr] = m;
    const idx = Number(idxStr);
    const count = Number(countStr);
    if (!Number.isInteger(idx) || !Number.isInteger(count) || count <= 0 || idx < 0 || idx >= count) continue;
    let group = groups.get(wholeHash);
    if (!group) {
      group = { count, byIdx: new Map() };
      groups.set(wholeHash, group);
    }
    if (group.count === count && !group.byIdx.has(idx)) {
      group.byIdx.set(idx, path);
    }
  }
  for (const group of groups.values()) {
    if (group.byIdx.size === group.count) {
      const ordered: string[] = [];
      for (let i = 0; i < group.count; i++) {
        ordered.push(group.byIdx.get(i)!);
      }
      return ordered;
    }
  }
  return singles.length > 0 ? [singles[0]] : undefined;
}

export async function resolveCachedCoreWasm(cache: WasmCacheLike): Promise<Response> {
  const tryLoad = async (paths: string[]): Promise<Response | undefined> => {
    const ordered = completeOrderedWasmPaths(paths);
    if (!ordered) return undefined;
    const matched = await Promise.all(ordered.map((p) => cache.match(p, ANY_VARY)));
    return matched.every((r): r is Response => Boolean(r))
      ? concatWasmResponses(matched.map((r) => Promise.resolve(r)))
      : undefined;
  };
  const home = await cache.match("/", ANY_VARY);
  if (home) {
    const html = await home.text();
    const res = await tryLoad([...new Set(html.match(/\/assets\/core-[\w.-]+\.wasm/g) ?? [])].sort());
    if (res) return res;
  }
  const keys = await cache.keys();
  const res = await tryLoad(keys.map((r) => new URL(r.url).pathname));
  if (res) return res;
  throw new Error("core wasm unavailable");
}

async function ensureSwCore(): Promise<RemoteAgentCore> {
  if (globalThis.__remoteAgentCore) {
    return RemoteAgentCore.fromGlobal();
  }
  if (swCore) return swCore;
  if (!swCoreLoading) {
    swCoreLoading = (async () => {
      const cache = await caches.open(SHELL_CACHE);
      const res = await resolveCachedCoreWasm(cache);
      const core = await RemoteAgentCore.load(Promise.resolve(res));
      swCore = core;
      return core;
    })().catch((err) => {
      swCoreLoading = undefined;
      throw err;
    });
  }
  return swCoreLoading;
}

async function openNotifyViaCore(
  core: RemoteAgentCore,
  recordBlob: Uint8Array,
  xPrivate: CryptoKey,
  xPublic: Uint8Array | undefined,
  unlockMLKemSeed: () => Promise<Uint8Array | undefined>,
  rawEnvelope: Uint8Array,
  expectedKind: number,
  sessionId: string,
  machineId: string,
  tag: string,
  eventKey: string,
  fallbackBody: string,
): Promise<{ error: string; verifyRecordUnchanged: boolean; display?: WireNotifyDisplay }> {
  const appCore = core.newAppCore();
  try {
    let step = appCore.openNotifyStart(
      Date.now(),
      recordBlob,
      rawEnvelope,
      expectedKind,
      sessionId,
      machineId,
      tag,
      eventKey,
      fallbackBody,
    );
    for (let rounds = 0; rounds < 8 && step.step === "agree"; rounds++) {
      const { opId, peerPublic, mlkemKeyKind, info, exportLabel } = step;
      try {
        if (mlkemKeyKind || peerPublic.byteLength === 1120) {
          // The seed is unsealed only now that the core needs a hybrid agreement.
          const mlkemSeed = await unlockMLKemSeed();
          try {
            if (peerPublic.byteLength !== 1120 || !mlkemSeed || mlkemSeed.byteLength !== 64 || !xPublic || xPublic.byteLength !== 32) {
              throw new Error("missing pq notify key");
            }
            const epkX = peerPublic.subarray(1088, 1120);
            const peerKey = await crypto.subtle.importKey("raw", new Uint8Array(epkX), "X25519", false, []);
            const dh = new Uint8Array(await crypto.subtle.deriveBits({ name: "X25519", public: peerKey }, xPrivate, 256));
            try {
              const exported = core.hpkeHybridExportOpenWithDH(
                mlkemSeed,
                xPublic,
                epkX,
                dh,
                peerPublic,
                info ?? new Uint8Array(),
                exportLabel ?? new Uint8Array(),
              );
              step = appCore.openNotifyKeyAgreed(Date.now(), opId, exported, "");
            } finally {
              dh.fill(0);
            }
          } finally {
            mlkemSeed?.fill(0);
          }
        } else {
          if (peerPublic.byteLength !== 32) throw new Error("invalid peer public");
          const peerKey = await crypto.subtle.importKey("raw", new Uint8Array(peerPublic), "X25519", false, []);
          const shared = new Uint8Array(await crypto.subtle.deriveBits({ name: "X25519", public: peerKey }, xPrivate, 256));
          step = appCore.openNotifyKeyAgreed(Date.now(), opId, shared, "");
        }
      } catch (e) {
        const msg = e instanceof Error ? e.message : String(e);
        step = appCore.openNotifyKeyAgreed(Date.now(), opId, undefined, msg);
      }
    }
    if (step.step !== "opened") throw new Error("missing notify result");
    return step;
  } finally {
    appCore.close();
  }
}

/** No network, management operations, signing keys or writes. Unknown local
 * state fails closed; the foreground page is responsible for security sync. */
export async function pushContent(d: PushData): Promise<{ title: string; body: string; machineId?: string; tag?: string }> {
  const generic = { title: "remote-agent", body: typeof d.body === "string" ? d.body : "" };
  if (typeof d.tag !== "string") return generic;
  const expectedKind = d.tag.endsWith("/NOTIFY_KIND_SCHEDULED")
    ? NOTIFY_KIND_SCHEDULED
    : d.tag.endsWith("/NOTIFY_KIND_TURN_ENDED")
      ? NOTIFY_KIND_TURN_ENDED
      : d.tag.endsWith("/NOTIFY_KIND_MACHINE_DISK")
        ? NOTIFY_KIND_MACHINE_DISK
        : NOTIFY_KIND_UNSPECIFIED;
  if (expectedKind === NOTIFY_KIND_UNSPECIFIED) return generic;
  if (expectedKind === NOTIFY_KIND_MACHINE_DISK) generic.body = t("machine_status.home_warning");
  if (expectedKind === NOTIFY_KIND_SCHEDULED) generic.body = t("notifications.scheduled_tasks_have_new_results");
  try {
    if (typeof d.content !== "string" || !d.content.length ||
        new TextEncoder().encode(JSON.stringify(d)).length > MAX_PAYLOAD) return generic;
    const core = await ensureSwCore();
    const rawEnv = Uint8Array.from(atob(d.content), (c) => c.charCodeAt(0));
    const v4 = await readV4RecordForNotify();
    if (!v4) throw new Error("missing v4 record");

    const sessionId = d.session ?? "";
    let eventKey = "";
    if (expectedKind === NOTIFY_KIND_SCHEDULED) {
      const prefix = `${sessionId}/`;
      const suffix = "/NOTIFY_KIND_SCHEDULED";
      if (d.tag.startsWith(prefix) && d.tag.endsWith(suffix) && d.tag.length > prefix.length + suffix.length) {
        eventKey = d.tag.slice(prefix.length, d.tag.length - suffix.length);
      }
    }

    const opened = await openNotifyViaCore(
      core,
      v4.recordBlob,
      v4.xPrivate,
      v4.xPublic,
      v4.unlockMLKemSeed,
      rawEnv,
      expectedKind,
      sessionId,
      d.machine ?? "",
      d.tag,
      eventKey,
      generic.body,
    );
    const display = opened.display;
    if (opened.error || !display?.valid) {
      if (expectedKind !== NOTIFY_KIND_TURN_ENDED && display?.fullGenericBody) {
        return { ...generic, body: renderWireText(display.fullGenericBody) };
      }
      return generic;
    }
    if (opened.verifyRecordUnchanged) {
      const check = await readV4RecordForNotify();
      if (!check || check.revision !== v4.revision) throw new Error("stale");
    }

    if (display.kind === NOTIFY_KIND_MACHINE_DISK) {
      return {
        title: renderWireText(display.title),
        body: renderWireText(display.body),
        machineId: display.machineId,
        tag: display.tag,
      };
    }
    if (display.kind === NOTIFY_KIND_TURN_ENDED) {
      return { ...generic, body: renderWireText(display.fullGenericBody) };
    }
    if (display.kind === NOTIFY_KIND_SCHEDULED) {
      return { title: renderWireText(display.title), body: renderWireText(display.body) };
    }
    return generic;
  } catch {
    return generic;
  }
}
