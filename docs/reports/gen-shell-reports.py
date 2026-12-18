#!/usr/bin/env python3
"""Generate standalone HTML for the omp-shell research and acp_prod design notes.

Usage:
  uv run --with markdown python docs/reports/gen-shell-reports.py
  uv run --with markdown python docs/reports/gen-shell-reports.py --check

The output is deterministic and self-contained (inline CSS, no remote assets).
"""

from __future__ import annotations

import html
import re
import sys
from pathlib import Path

import markdown

ROOT = Path(__file__).resolve().parents[2]
OUT = ROOT / "docs" / "reports"

REPORTS = [
    {
        "src": "oh-my-pi-shell-deep-research-2026-12-07.md",
        "out": "oh-my-pi-shell-deep-research-2026-12-07.html",
        "title": "oh-my-pi <code>crates/shell</code> 深度调研",
        "eyebrow": "oh-my-pi · crates/shell · deep research",
        "lede": "它不是 bash 的封装，而是一个可暂停、可快照、可审批的 in-process shell 引擎。本文拆架构、验证方式、性能目标与许可证风险。",
        "pills": ["2026-12-07", "research only", "未编译 / 未跑测试", "695 行 Markdown"],
        "source": "oh-my-pi-shell-deep-research-2026-12-07.md",
        "repo": "https://github.com/can1357/oh-my-pi/tree/main/crates/shell",
    },
    {
        "src": "acp-prod-shell-mcp-port-design-2026-12-07.md",
        "out": "acp-prod-shell-mcp-port-design-2026-12-07.html",
        "title": "acp_prod × omp-shell：移植与 MCP 暴露可行性设计",
        "eyebrow": "acp_prod · omp-shell · integration design",
        "lede": "把 omp-shell 接进 acp_prod 并经 MCP 暴露给 ACP agent 的可行形态、硬限制、安全边界与落地路径。",
        "pills": ["2026-12-07", "design only", "未实施", "296 行 Markdown"],
        "source": "acp-prod-shell-mcp-port-design-2026-12-07.md",
        "repo": "https://github.com/can1357/oh-my-pi/tree/main/crates/shell",
    },
]

CSS = """
:root{
  --bg:#0b1117;--panel:#121b24;--panel2:#0f1720;--line:#26384b;--ink:#e7eef6;
  --muted:#94a8bb;--accent:#5cc8ff;--ok:#63d69b;--warn:#ffbd66;--danger:#ff7b7b;
  --violet:#c0a8ff;--code:#091017;
}
*{box-sizing:border-box}
html,body{width:100%;max-width:100%;overflow-x:hidden}
html{scroll-behavior:smooth}
body{
  margin:0;background:
    radial-gradient(1100px 500px at 15% -5%,rgba(92,200,255,.14),transparent 60%),
    radial-gradient(900px 450px at 95% 0%,rgba(192,168,255,.10),transparent 60%),
    var(--bg);
  color:var(--ink);
  font:15px/1.78 -apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Hiragino Sans GB","Microsoft YaHei",sans-serif;
}
a{color:var(--accent);text-decoration:none}
a:hover{text-decoration:underline}
.wrap{max-width:1080px;margin:0 auto;padding:0 26px 80px}
header.hero{padding:54px 0 30px;border-bottom:1px solid var(--line)}
.eyebrow{letter-spacing:.16em;text-transform:uppercase;color:var(--accent);font-size:12px;font-weight:700}
h1{font-size:32px;line-height:1.25;letter-spacing:-.02em;margin:9px 0 10px}
h1 code{font-size:.78em}
.lede{font-size:16px;color:#cfdeed;max-width:940px;margin:0}
.meta{display:flex;flex-wrap:wrap;gap:8px;margin-top:17px;color:var(--muted);font-size:12.5px}
.pill{border:1px solid var(--line);background:var(--panel);border-radius:999px;padding:3px 10px}
.source{color:var(--muted);font-size:12.5px;margin-top:12px}
.source a{color:var(--muted)}
.source a:hover{color:var(--accent)}
nav.tocbar{
  position:sticky;top:0;z-index:5;background:rgba(11,17,23,.94);backdrop-filter:blur(8px);
  border-bottom:1px solid var(--line);padding:9px 0;display:flex;flex-wrap:wrap;gap:4px 15px;
}
nav.tocbar a{color:var(--muted);font-size:12.5px}
nav.tocbar a:hover{color:var(--accent)}
article.report{max-width:1000px;margin:0 auto;padding-top:8px}
article.report > h1{display:none}
h2{font-size:21px;margin:38px 0 10px;padding-top:6px;border-top:1px solid rgba(38,56,75,.55);scroll-margin-top:62px}
h2:first-of-type{border-top:0}
h3{font-size:16px;margin:24px 0 6px;color:#d7e6f4;scroll-margin-top:62px}
h4{font-size:14px;margin:18px 0 5px;color:#cfe2f2}
p{margin:7px 0;color:#c8d7e5}
ul,ol{margin:7px 0 7px 22px;padding:0}
li{margin:5px 0;color:#c8d7e5}
blockquote{
  margin:16px 0;padding:13px 17px;border-left:3px solid var(--accent);
  background:rgba(92,200,255,.06);border-radius:0 10px 10px 0;color:#d7eaff;
}
blockquote p{margin:4px 0;color:#d7eaff}
hr{border:0;border-top:1px solid var(--line);margin:34px 0}
code{
  background:var(--code);border:1px solid #1d2b3b;border-radius:5px;padding:1px 4px;
  font:12px ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;color:#d8e7f5;overflow-wrap:break-word;
}
pre{
  background:var(--code);border:1px solid var(--line);border-radius:10px;padding:13px;
  overflow-x:auto;white-space:pre-wrap;overflow-wrap:anywhere;color:#cfe2f2;
  font:12px/1.6 ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;
}
pre code{background:none;border:0;padding:0;font-size:inherit;color:inherit}
.tablewrap{
  width:100%;max-width:100%;overflow-x:auto;-webkit-overflow-scrolling:touch;
  border:1px solid var(--line);border-radius:12px;margin:14px 0;background:var(--panel2);
}
table{width:max-content;min-width:100%;border-collapse:collapse;font-size:13px}
th,td{border-bottom:1px solid var(--line);padding:9px 11px;text-align:left;vertical-align:top;overflow-wrap:break-word}
th{background:#0d1620;color:#cfe1f1;font-weight:650;white-space:nowrap}
td{color:#c3d3e1}
tr:last-child td{border-bottom:0}
tbody tr:hover td{background:rgba(92,200,255,.035)}
.swipe{display:none;color:var(--muted);font-size:12px;margin:5px 0 0}
.callout{
  border:1px solid rgba(92,200,255,.35);background:rgba(92,200,255,.065);
  border-radius:13px;padding:14px 17px;margin:15px 0;color:#d7eaff;
}
.callout .label{font-size:11px;letter-spacing:.12em;text-transform:uppercase;color:var(--accent);font-weight:700;margin-bottom:4px}
footer{margin-top:50px;padding-top:18px;border-top:1px solid var(--line);color:var(--muted);font-size:12.5px}
footer code{font-size:11.5px}
@media(max-width:760px){
  .wrap{padding:0 15px 55px}
  header.hero{padding:34px 0 24px}
  h1{font-size:25px}
  nav.tocbar{padding:8px 0;gap:3px 11px}
  nav.tocbar a{font-size:12px}
  th,td{padding:8px 9px}
  .tablewrap table{min-width:720px}
}
@media print{
  body{background:#fff;color:#111}
  nav.tocbar{display:none}
  header.hero{border-bottom-color:#ccc}
  h1,h2,h3,h4,p,li,td,th{color:#111}
  .lede,.meta,.source,footer{color:#444}
  .pill,.tablewrap,.callout{border-color:#ccc;background:#fff}
  a{color:#0645ad}
  pre,code{background:#f5f5f5;color:#111;border-color:#ddd}
}
"""

TEMPLATE = """<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{title_plain}</title>
<style>{css}</style>
</head>
<body>
<header class="hero">
  <div class="wrap">
    <div class="eyebrow">{eyebrow}</div>
    <h1>{title}</h1>
    <p class="lede">{lede}</p>
    <div class="meta">{pills}</div>
    <p class="source">源文件：<a href="{source}">{source}</a> · 上游：<a href="{repo}">{repo}</a></p>
  </div>
</header>
{toc}
<main class="wrap">
  <article class="report">
{body}
  </article>
  <footer>
    <p>生成器：<code>docs/reports/gen-shell-reports.py</code> · 防漂移：<code>uv run --with markdown python docs/reports/gen-shell-reports.py --check</code></p>
    <p>相关报告：<a href="acp-prod-shell-mcp-port-design-2026-12-07.html">acp_prod × omp-shell 设计</a> · <a href="oh-my-pi-shell-deep-research-2026-12-07.html">oh-my-pi crates/shell 调研</a></p>
  </footer>
</main>
</body>
</html>
"""


def toc_html(tokens: list[dict]) -> str:
    items = [t for t in tokens if t["level"] == 2]
    if not items:
        return ""
    links = "".join(
        f'<a href="#{html.escape(t["id"], quote=True)}">{html.escape(t["name"])}</a>'
        for t in items
    )
    return f'<nav class="tocbar"><div class="wrap">{links}</div></nav>'


def render(spec: dict) -> str:
    src = OUT / spec["src"]
    text = src.read_text(encoding="utf-8")
    md = markdown.Markdown(
        extensions=["tables", "fenced_code", "toc", "sane_lists"],
        extension_configs={"toc": {"toc_depth": "2-2", "permalink": False}},
    )
    body = md.convert(text)
    # The page header already carries the title. Python-Markdown emits
    # `<h1 id="...">`, so match the attribute too.
    body = re.sub(r"<h1[^>]*>.*?</h1>\s*", "", body, count=1, flags=re.S)
    # Keep the report's metadata block readable: its source lines are one
    # blockquote paragraph, so add explicit breaks only there.
    body = re.sub(
        r"(<blockquote>\s*<p>)(.*?)(</p>\s*</blockquote>)",
        lambda m: m.group(1) + m.group(2).replace("\n", "<br>\n") + m.group(3),
        body,
        count=1,
        flags=re.S,
    )
    # Make wide tables scroll on their own.
    body = re.sub(r"(<table>.*?</table>)", r'<div class="tablewrap">\1</div>', body, flags=re.S)
    pills = "".join(f'<span class="pill">{html.escape(p)}</span>' for p in spec["pills"])
    return TEMPLATE.format(
        title=spec["title"],
        title_plain=re.sub(r"<[^>]+>", "", spec["title"]),
        eyebrow=html.escape(spec["eyebrow"]),
        lede=html.escape(spec["lede"]),
        pills=pills,
        css=CSS,
        source=html.escape(spec["source"]),
        repo=html.escape(spec["repo"]),
        toc=toc_html(md.toc_tokens),
        body=body,
    )


def main() -> int:
    check = "--check" in sys.argv[1:]
    failed = False
    for spec in REPORTS:
        out = OUT / spec["out"]
        rendered = render(spec)
        if check:
            current = out.read_text(encoding="utf-8") if out.exists() else ""
            if current != rendered:
                print(f"stale: {out.relative_to(ROOT)}")
                failed = True
            else:
                print(f"ok: {out.relative_to(ROOT)}")
            continue
        out.write_text(rendered, encoding="utf-8")
        print(f"wrote {out.relative_to(ROOT)} ({len(rendered)} bytes)")
    return 1 if failed else 0


if __name__ == "__main__":
    raise SystemExit(main())
