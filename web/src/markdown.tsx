import { create, fromBinary } from "@bufbuild/protobuf";
import { Fragment, memo, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { getCore } from "./core/runtime";
import {
  type MarkdownBlock,
  type MarkdownDocument,
  MarkdownDocumentSchema,
  type MarkdownLine,
  type MarkdownSpan,
  type MarkdownTable,
  MarkdownTableAlign,
  MarkdownTaskState,
} from "./gen/remoteagent/core/v1/markdown_pb";
import { t } from "./i18n";
import { Box, BoxChecked, Check, ChevronDown, ChevronUp, Copy, X } from "./icons";
import { useRowExpanded } from "./views/RowState";

// Pure React renderer for Core's pre-parsed MarkdownDocument (docs/design-system.md §7).
// All block, inline, link-destination, and LaTeX parsing lives in clientcore/domain/markdown.

/** Code longer than this is cut to FOLD_SHOWN lines until it is opened. */
export const FOLD_OVER = 16;
export const FOLD_SHOWN = 12;

const EMPTY_DOC: MarkdownDocument = create(MarkdownDocumentSchema);

/** Parses standalone Markdown via Core WASM when no pre-parsed ViewModel document is present. */
export function parseMarkdown(text: string): MarkdownDocument {
  if (!text) return EMPTY_DOC;
  return fromBinary(MarkdownDocumentSchema, getCore().parseMarkdown(text));
}

function isWebHref(href: string): boolean {
  return /^https?:\/\/[^\s]+$/i.test(href);
}

function Spans({ spans }: { spans: MarkdownSpan[] }) {
  return (
    <>
      {spans.map((s, i) => {
        switch (s.kind.case) {
          case "text":
            return s.kind.value;
          case "math":
            return <span key={i} className="mdmath">{s.kind.value.displayText}</span>;
          case "code":
            return <code key={i}>{s.kind.value}</code>;
          case "bold": {
            return <b key={i}><Spans spans={s.kind.value.spans} /></b>;
          }
          case "italic": {
            return <em key={i}><Spans spans={s.kind.value.spans} /></em>;
          }
          case "strike": {
            return <s key={i}><Spans spans={s.kind.value.spans} /></s>;
          }
          case "link": {
            const { text, href } = s.kind.value;
            if (!isWebHref(href)) return text;
            return (
              <a key={i} href={href} target="_blank" rel="noopener noreferrer nofollow">
                {text}
              </a>
            );
          }
          case "ref":
            return (
              <span key={i} className="ref" title={s.kind.value.target}>
                {s.kind.value.text}
              </span>
            );
          default:
            return null;
        }
      })}
    </>
  );
}

function Lines({ lines }: { lines: MarkdownLine[] }) {
  return (
    <>
      {lines.map((l, i) => (
        <span key={i}>
          {i > 0 && <br />}
          <Spans spans={l.spans} />
        </span>
      ))}
    </>
  );
}

function CellLines({ lines }: { lines: MarkdownLine[] }) {
  return (
    <>
      {lines.map((l, i) => (
        <Fragment key={i}>
          {i > 0 && <br />}
          <Spans spans={l.spans} />
        </Fragment>
      ))}
    </>
  );
}

/** Copies a code block; the icon says for a moment how it went. */
export function CopyButton({ text }: { text: string }) {
  const [state, setState] = useState<"" | "ok" | "fail">("");
  useEffect(() => {
    if (!state) return;
    const timer = setTimeout(() => setState(""), 1500);
    return () => clearTimeout(timer);
  }, [state]);
  const copy = () => {
    navigator.clipboard.writeText(text).then(
      () => setState("ok"),
      () => setState("fail"),
    );
  };
  return (
    <button
      className="cp"
      onClick={copy}
      aria-label={state === "ok" ? t("common.copied") : state === "fail" ? t("markdown.copy_failed") : t("markdown.copy_code")}
    >
      {state === "ok" ? <Check /> : state === "fail" ? <X /> : <Copy />}
    </button>
  );
}

function diffLine(l: string): string | undefined {
  if (/^(\+\+\+|---)(\s|$)/.test(l)) return undefined;
  return l.startsWith("+") ? "add" : l.startsWith("-") ? "del" : undefined;
}

const MONO_TOKEN_RE =
  /(\/\*[\s\S]*?\*\/)|(\x22(?:\\.|[^\x22\\\n])*\x22|\x27(?:\\.|[^\x27\\\n])*\x27|\x60(?:\\.|[^\x60\\])*\x60)|(\/\/[^\n]*)|([ \t]*#(?!!|\[|include\b|define\b|ifdef\b|ifndef\b|endif\b|pragma\b)[^\n]*)|\b(func|function|return|if|else|for|while|switch|case|default|break|continue|const|let|var|type|interface|struct|class|extends|implements|import|export|from|as|package|async|await|try|catch|finally|throw|defer|go|select|chan|map|range|pub|fn|mut|impl|use|mod|match|enum|trait|where|def|lambda|yield|with|val|fun|when|object|companion|override|private|public|protected|static|void|nil|null|true|false)\b/gm;

function highlightMonochromeCode(code: string): ReactNode {
  const out: ReactNode[] = [];
  let last = 0;
  let k = 0;
  MONO_TOKEN_RE.lastIndex = 0;
  let m: RegExpExecArray | null;
  while ((m = MONO_TOKEN_RE.exec(code)) !== null) {
    if (last !== m.index) {
      out.push(code.slice(last, m.index));
    }
    const tok = m[0];
    if (m[4] !== undefined && m.index !== 0 && code[m.index - 1] !== "\n") {
      out.push(tok);
    } else if (m[1] !== undefined || m[3] !== undefined || m[4] !== undefined) {
      out.push(<i key={k++} className="cm">{tok}</i>);
    } else if (m[5] !== undefined) {
      out.push(<u key={k++} className="kw">{tok}</u>);
    } else {
      out.push(tok);
    }
    last = m.index + tok.length;
  }
  if (last === 0) {
    return code;
  }
  if (last !== code.length) {
    out.push(code.slice(last));
  }
  return out;
}

function Code({ lang, text, name }: { lang: string; text: string; name: string }) {
  const lines = useMemo(() => { return text.split("\n"); }, [text]);
  const long = FOLD_OVER < lines.length;
  const [open, setOpen] = useRowExpanded(name);
  const shown = long && !open ? lines.slice(0, FOLD_SHOWN) : lines;
  const diff = lang === "diff" || lang === "patch";
  const plainText = useMemo(() => { return diff ? "" : shown.join("\n"); }, [diff, shown]);
  const highlighted = useMemo(() => { return diff ? null : highlightMonochromeCode(plainText); }, [diff, plainText]);
  return (
    <div className="cb" data-lang={lang || undefined}>
      <pre>
        <span className="cbt">
          {diff
            ? shown.map((l, i) => {
                return (
                  <span key={i} className={diffLine(l)}>
                    {i > 0 && "\n"}
                    {l}
                  </span>
                );
              })
            : highlighted}
        </span>
      </pre>
      <CopyButton text={text} />
      {long && (
        <button className="cbmore" onClick={() => setOpen(!open)} aria-expanded={open}>
          <span>
            {open ? t("markdown.collapse") : t("markdown.expand")}
            {open ? <ChevronUp /> : <ChevronDown />}
          </span>
          <i>{t("markdown.line_count", { count: lines.length })}</i>
        </button>
      )}
    </div>
  );
}

function tableAlign(a: MarkdownTableAlign | undefined): "left" | "center" | "right" | undefined {
  switch (a) {
    case MarkdownTableAlign.LEFT:
      return "left";
    case MarkdownTableAlign.CENTER:
      return "center";
    case MarkdownTableAlign.RIGHT:
      return "right";
    default:
      return undefined;
  }
}

interface TableMeasureEntry {
  el: HTMLDivElement;
  table: Element | null;
  viewportWidth: number;
  tableWidth: number;
  more: boolean;
  setMore: (v: boolean) => void;
}

let sharedTableRO: ResizeObserver | undefined;
let sharedTableROCtor: typeof ResizeObserver | undefined;
const tableMeasureMap = new WeakMap<Element, TableMeasureEntry>();
let tableFlushRaf = 0;

function makePendingTableSet() {
  return new Set<TableMeasureEntry>();
}
const pendingTableFlush = makePendingTableSet();

function flushTableEntries() {
  tableFlushRaf = 0;
  for (const state of pendingTableFlush) {
    if (!state.el.isConnected) continue;
    let next: boolean;
    if (state.viewportWidth > 0 || state.tableWidth > 0) {
      next = state.el.scrollLeft + state.viewportWidth < state.tableWidth - 1;
    } else {
      next = state.el.scrollLeft + state.el.clientWidth < state.el.scrollWidth - 1;
    }
    if (next !== state.more) {
      state.more = next;
      state.setMore(next);
    }
  }
  pendingTableFlush.clear();
}

function scheduleTableFlush(state: TableMeasureEntry) {
  pendingTableFlush.add(state);
  if (!tableFlushRaf) {
    tableFlushRaf = requestAnimationFrame(flushTableEntries);
  }
}

function getSharedTableRO(): ResizeObserver | undefined {
  if (typeof ResizeObserver === "undefined") return undefined;
  if (!sharedTableRO || sharedTableROCtor !== ResizeObserver) {
    sharedTableRO?.disconnect();
    sharedTableROCtor = ResizeObserver;
    sharedTableRO = new ResizeObserver((entries) => {
      for (const entry of entries) {
        const state = tableMeasureMap.get(entry.target);
        if (!state) continue;
        if (entry.target === state.el) {
          state.viewportWidth = entry.contentRect.width;
        } else if (entry.target === state.table) {
          state.tableWidth = entry.borderBoxSize?.[0]?.inlineSize ?? entry.contentRect.width;
        }
        scheduleTableFlush(state);
      }
    });
  }
  return sharedTableRO;
}

function Table({ b }: { b: MarkdownTable }) {
  const ref = useRef<HTMLDivElement>(null);
  const [more, setMore] = useState(false);
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const table = el.firstElementChild;
    const state: TableMeasureEntry = { el, table, viewportWidth: 0, tableWidth: 0, more: false, setMore };
    const onScroll = () => scheduleTableFlush(state);
    el.addEventListener("scroll", onScroll, { passive: true });
    const ro = getSharedTableRO();
    if (ro) {
      tableMeasureMap.set(el, state);
      ro.observe(el);
      if (table) {
        tableMeasureMap.set(table, state);
        ro.observe(table);
      }
    } else {
      scheduleTableFlush(state);
    }
    return () => {
      el.removeEventListener("scroll", onScroll);
      pendingTableFlush.delete(state);
      if (ro) {
        ro.unobserve?.(el);
        tableMeasureMap.delete(el);
        if (table) {
          ro.unobserve?.(table);
          tableMeasureMap.delete(table);
        }
      }
    };
  }, []);
  const cell = (k: number) => {
    const align = tableAlign(b.align[k]);
    return {
      className: b.numeric[k] ? "num" : undefined,
      style: align ? { textAlign: align } : undefined,
    };
  };
  return (
    <div ref={ref} className={more ? "mdtable more" : "mdtable"}>
      <table className={b.head.length <= 3 ? "compact" : undefined}>
        <thead>
          <tr>
            {b.head.map((c, k) => (
              <th key={k} {...cell(k)}>
                <div className={c.nowrap ? "mdcell nowrap" : "mdcell"}>
                  <CellLines lines={c.lines} />
                </div>
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {b.rows.map((r, n) => (
            <tr key={n}>
              {b.head.map((_, k) => {
                const c = r.cells[k];
                return (
                  <td key={k} {...cell(k)}>
                    <div className={c?.nowrap ? "mdcell nowrap" : "mdcell"}>
                      <CellLines lines={c?.lines ?? []} />
                    </div>
                  </td>
                );
              })}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function Blocks({ blocks, path = "" }: { blocks: MarkdownBlock[]; path?: string }) {
  let first = 0;
  while (blocks[first]?.kind.case === "rule") first++;
  return (
    <>
      {blocks.map((b, i) => {
        if (i < first) return null;
        switch (b.kind.case) {
          case "code":
            return <Code key={i} name={"code:" + path + i} lang={b.kind.value.lang} text={b.kind.value.text} />;
          case "heading":
            return (
              <p key={i} className={"mdh h" + Math.min(b.kind.value.level, 4)}>
                <Spans spans={b.kind.value.spans} />
              </p>
            );
          case "rule":
            return <hr key={i} />;
          case "quote":
            return (
              <blockquote key={i}>
                <Blocks blocks={b.kind.value.blocks} path={path + i + "/"} />
              </blockquote>
            );
          case "list": {
            const list = b.kind.value;
            const items = list.items.map((it, n) => {
              const done = it.task === MarkdownTaskState.DONE;
              const todo = it.task === MarkdownTaskState.TODO;
              return (
                <li key={n} className={done ? "task done" : todo ? "task" : undefined}>
                  {(done || todo) && (done ? <BoxChecked /> : <Box />)}
                  <Lines lines={it.lines} />
                  {it.children.length > 0 && <Blocks blocks={it.children} path={path + i + "/" + n + "/"} />}
                </li>
              );
            });
            const wide = list.ordered && 10 <= list.start + list.items.length - 1;
            const cls = [wide && "wide", list.loose && "loose"].filter(Boolean).join(" ") || undefined;
            return list.ordered ? (
              <ol key={i} start={list.start} className={cls}>
                {items}
              </ol>
            ) : (
              <ul key={i} className={cls}>
                {items}
              </ul>
            );
          }
          case "table":
            return <Table key={i} b={b.kind.value} />;
          case "paragraph": {
            return (
              <p key={i} className={b.kind.value.boldHeading ? "bh" : undefined}>
                <Lines lines={b.kind.value.lines} />
              </p>
            );
          }
          default:
            return null;
        }
      })}
    </>
  );
}

/** Renders a pre-parsed MarkdownDocument (zero cross-WASM calls), falling back to parseMarkdown(text) when doc is absent. */
export const Markdown = memo(function Markdown({ doc, text }: { doc?: MarkdownDocument; text?: string }) {
  const resolved = useMemo(() => {
    return doc ?? (text ? parseMarkdown(text) : EMPTY_DOC);
  }, [doc, text]);
  return <Blocks blocks={resolved.blocks} />;
});
