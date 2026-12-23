import { create } from "@bufbuild/protobuf";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import * as runtime from "./core/runtime";
import {
  MarkdownDocumentSchema,
  MarkdownLineSchema,
  MarkdownLinkSpanSchema,
  MarkdownParagraphSchema,
  MarkdownSpanSchema,
} from "./gen/remoteagent/core/v1/markdown_pb";
import { Markdown, parseMarkdown } from "./markdown";

const html = (md: string) => renderToStaticMarkup(<Markdown doc={parseMarkdown(md)} />);

describe("Markdown WASM binding smoke and React view rendering", () => {
  it("renders pre-parsed MarkdownDocument with zero cross-WASM calls", () => {
    const doc = parseMarkdown("## Title\n\nSee [docs](https://example.com) and `main.go`.");
    const spy = vi.spyOn(runtime, "getCore");
    try {
      const out = renderToStaticMarkup(<Markdown doc={doc} />);
      expect(spy).not.toHaveBeenCalled();
      expect(out).toBe(
        '<p class="mdh h2">Title</p><p><span>See <a href="https://example.com" target="_blank" rel="noopener noreferrer nofollow">docs</a> and <code>main.go</code>.</span></p>',
      );
    } finally {
      spy.mockRestore();
    }
  });

  it("never renders HTML from text and keeps non-web targets inert", () => {
    const out = html(
      '<img src=x onerror=alert(1)>\n\n<script>alert(1)</script>\n\n[docs](https://example.com) [x](javascript:alert(1)) [file](/Users/me/a.go:58)',
    );
    expect(out).not.toMatch(/<(img|script)/);
    expect(out).toContain("&lt;img");
    expect(out).toContain('<a href="https://example.com" target="_blank" rel="noopener noreferrer nofollow">docs</a>');
    expect(out).toContain('<span class="ref" title="javascript:alert(1)">x</span>');
    expect(out).toContain('<span class="ref" title="/Users/me/a.go:58">file</span>');
    expect(out).not.toMatch(/href="javascript/);

    // Defense in depth: even a synthetically crafted Link span with non-http(s) href is never rendered as <a>.
    const crafted = create(MarkdownDocumentSchema, {
      blocks: [
        {
          kind: {
            case: "paragraph",
            value: create(MarkdownParagraphSchema, {
              lines: [
                create(MarkdownLineSchema, {
                  spans: [
                    create(MarkdownSpanSchema, {
                      kind: { case: "link", value: create(MarkdownLinkSpanSchema, { text: "bad", href: "javascript:alert(1)" }) },
                    }),
                  ],
                }),
              ],
            }),
          },
        },
      ],
    });
    expect(renderToStaticMarkup(<Markdown doc={crafted} />)).toBe("<p><span>bad</span></p>");
  });

  it("renders headings, bold headings, task lists, wide/loose lists, code folding, diffs, tables, rules and math", () => {
    expect(html("---\n\n# a\n\n### b\n\n###### c\n\n**小标题**\n\n---\n完")).toContain('<p class="bh"><span><b>小标题</b></span></p><hr/><p><span>完</span></p>');

    const tasks = html("- [x] 做完\n- [ ] 没做\n- 普通");
    expect(tasks).toMatch(/<li class="task done"><svg[^>]*lucide-square-check/);
    expect(tasks).toMatch(/<li class="task"><svg[^>]*lucide-square\b/);
    expect(tasks).toContain("<li><span>普通</span></li>");

    expect(html("9. a\n10. " + "x".repeat(41))).toContain('<ol start="9" class="wide loose">');

    const longCode = html("```diff\n" + ["--- a/x", "+++ b/x", "-old", "+new", "---n;", "+++n;", ...Array.from({ length: 12 }, (_, i) => "line" + i)].join("\n") + "\n```");
    expect(longCode).toContain("展开全文");
    expect(longCode).toContain("共 18 行");
    expect(longCode).toContain('<span class="del">\n-old</span>');
    expect(longCode).toContain('<span class="add">\n+new</span>');
    expect(longCode).toContain('<span class="del">\n---n;</span>');
    expect(longCode).toContain('<span class="add">\n+++n;</span>');
    expect(longCode).toContain("<span>--- a/x</span>");

    const table = html("| 场景 | P99 | 官方说明 |\n| --- | --- | :---: |\n| 50 并发 | **42 ms** | `p` 第一行说明<br>`q` 第二行说明 |");
    expect(table).toContain('<th class="num"><div class="mdcell nowrap">P99</div></th>');
    expect(table).toContain('<td class="num"><div class="mdcell nowrap"><b>42 ms</b></div></td>');
    expect(table).toContain('<td style="text-align:center"><div class="mdcell"><code>p</code> 第一行说明<br/><code>q</code> 第二行说明</div></td>');

    const math = html("前文\n$$\n\\frac{a+b}{c}\n\n* x_1\n$$\n后文");
    expect(math).toContain('<span class="mdmath">(a+b)/c * x₁</span>');
    expect(math.match(/<p>/g)).toHaveLength(3);

    const goCode = html('```go\n// handler\nfunc Name() string {\n  return "func // literal"\n}\n```');
    expect(goCode).toContain('<i class="cm">// handler</i>');
    expect(goCode).toContain('<u class="kw">func</u> Name() string {');
    expect(goCode).toContain('<u class="kw">return</u> &quot;func // literal&quot;');
  });
});
