#!/usr/bin/env python3
"""Generate the acp_prod project/workspace/workflow mapping HTML.

Usage:
  python3 docs/reports/gen-project-workspace-workflow.py
  python3 docs/reports/gen-project-workspace-workflow.py --check

The DATA dict is the source. Output is deterministic and self-contained.
"""

from __future__ import annotations

import html
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
OUT = ROOT / "docs" / "reports" / "acp-prod-project-workspace-workflow.html"
TITLE = "acp_prod：项目、Workspace、Workflow 的边界"
DATE = "2026-12-07"

CONCLUSION = [
    ("容器", "Project ≈ Workspace", "Workspace 是租户/资源/配额/审计边界；项目边界最接近它。"),
    ("过程", "Workflow ≠ 一等资源", "acp_prod 没有 Workflow/DAG 对象；流程是外部编排或设计中的 Playbook。"),
    ("执行", "AgentSession + Turn", "每个 Session 是独立执行线程；每个 Turn 是一次工作项。"),
]

MAPPING = [
    ("项目 / 租户边界", "Workspace", "资源、配额、审计、权限按 workspace 隔离；适合“一项目一 workspace”。"),
    ("项目运行环境", "Environment", "dev/test/uat/prod；一个项目可对应多个环境，生产通常独立部署。"),
    ("项目依赖的 Agent 类型", "Agent", "注册的 adapter 定义，如 claudecode、pi-agent；一个 Agent 可实例化多个 Session。"),
    ("一次任务执行线程", "AgentSession", "独立进程、独立 acp_session_id、独立上下文、独立 FIFO；会话状态归 agent。"),
    ("一个工作项", "Turn", "投给某个 Session 的一次执行；所有机制最终汇入同一条 Turn 管线。"),
    ("外部触发", "Trigger / Webhook / Channel", "入口，不是流程引擎；它们把事件注入某个 Session。"),
    ("监督与升级", "Sentinel / Escalation", "等待、催办、人工接管；不负责跨 Session 编排。"),
    ("项目级编排流程", "没有一等对象", "Playbook 仅为设计切片；当前没有 Workflow/DAG 资源。"),
]

WHY = [
    ("没有 Workflow 资源", "模型里有 Workspace、Agent、AgentSession、Turn、Trigger，但没有 Workflow 类或 workflow 表。"),
    ("没有 DAG / 依赖边 / 条件分支", "acp_prod 明确不做 workflow/DAG 编排；Trigger/Webhook/Channel 只做入口。"),
    ("没有跨 Session 的顺序保证", "多个 AgentSession 默认独立；没有自动的先后关系、共享上下文或结果路由。"),
    ("完成语义不是流程完成", "Turn 终态只表示一次回合结束；项目/业务完成需要外部验收。"),
]

TOPOLOGY = """项目
  └─ Workspace（项目/租户边界）
       ├─ Environment dev / uat / prod（部署模式）
       ├─ Agent claudecode（注册定义）
       ├─ Agent pi-agent（注册定义）
       ├─ AgentSession A / B / C（独立执行线程）
       │    └─ Turn（工作项）
       ├─ Trigger / Webhook / Channel（入口）
       └─ Sentinel / Escalation（监督控制面）

没有 Workflow 对象
没有 Session A → Session B 的自动依赖边
"""

EVIDENCE = [
    "Workspace / Environment 的隔离语义：docs/02-architecture.md §11.3、docs/03-domain-model.md §2。",
    "一个 Agent 可实例化多个 AgentSession：modeling/ontology/static/relations.yaml R-AGENT-SESSION（1:N）。",
    "一个 AgentSession 对应一个常驻 agent 子进程、独立 FIFO：docs/02-architecture.md §3.1。",
    "Session 状态归 agent，acp_prod 只持有托管句柄：docs/03-domain-model.md AgentSession。",
    "没有 colony/worker/tracker/多 agent 对等协作：docs/11-prd.md §2。",
    "ACP 只有父子子会话，且 acp_prod 当前未实现 v2 subagent 语义：docs/10 §14、docs/18。",
    "Playbook 是 modeling 设计切片，requirements 为空，未进入实现：modeling/README.md。",
]


def esc(value: object) -> str:
    return html.escape(str(value), quote=True)


def render() -> str:
    cards = "".join(
        f'<article class="card"><div class="kicker">{esc(k)}</div><h3>{esc(title)}</h3><p>{esc(body)}</p></article>'
        for k, title, body in CONCLUSION
    )
    mapping_rows = "".join(
        f"<tr><th>{esc(a)}</th><td><code>{esc(b)}</code></td><td>{esc(c)}</td></tr>"
        for a, b, c in MAPPING
    )
    why_rows = "".join(
        f"<tr><th>{esc(a)}</th><td>{esc(b)}</td></tr>" for a, b in WHY
    )
    evidence = "".join(f"<li>{esc(x)}</li>" for x in EVIDENCE)
    nav = "".join(
        f'<a href="#{a}">{esc(b)}</a>'
        for a, b in [
            ("summary", "00 结论"),
            ("mapping", "01 映射"),
            ("not-workflow", "02 为什么不是 Workflow"),
            ("topology", "03 项目拓扑"),
            ("agents", "04 多 Agent 边界"),
            ("decision", "05 建议"),
            ("evidence", "06 证据"),
        ]
    )

    template = """<!DOCTYPE html>
<!--
  Report: acp_prod project / Workspace / Workflow boundary
  Date: 2026-12-07
  Scope: conceptual mapping; no new runtime implementation.
  Generate: python3 docs/reports/gen-project-workspace-workflow.py --check
-->
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{TITLE}}</title>
<style>
:root{--bg:#0b1117;--panel:#121b24;--panel2:#0f1720;--line:#26384b;--ink:#e7eef6;
--muted:#94a8bb;--accent:#5cc8ff;--ok:#63d69b;--warn:#ffbd66;--code:#091017}
*{box-sizing:border-box}
html,body{width:100%;max-width:100%;overflow-x:hidden}
html{scroll-behavior:smooth}
body{margin:0;background:radial-gradient(1100px 500px at 15% -5%,rgba(92,200,255,.14),transparent 60%),
radial-gradient(900px 450px at 95% 0%,rgba(192,168,255,.1),transparent 60%),var(--bg);
color:var(--ink);font:15px/1.75 -apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Hiragino Sans GB","Microsoft YaHei",sans-serif}
a{color:var(--accent);text-decoration:none}a:hover{text-decoration:underline}
.wrap{max-width:1120px;margin:0 auto;padding:0 26px 70px}
header.hero{padding:50px 0 30px;border-bottom:1px solid var(--line)}
.eyebrow{letter-spacing:.16em;text-transform:uppercase;color:var(--accent);font-size:12px;font-weight:700}
h1{font-size:31px;line-height:1.25;letter-spacing:-.02em;margin:9px 0 10px}
.lede{font-size:16px;color:#cfdeed;max-width:960px;margin:0}
.meta{display:flex;flex-wrap:wrap;gap:8px;margin-top:17px;color:var(--muted);font-size:12.5px}
.pill{border:1px solid var(--line);background:var(--panel);border-radius:999px;padding:3px 10px}
nav.toc{position:sticky;top:0;z-index:5;background:rgba(11,17,23,.94);backdrop-filter:blur(8px);
border-bottom:1px solid var(--line);padding:9px 0;display:flex;flex-wrap:wrap;gap:4px 15px}
nav.toc a{color:var(--muted);font-size:12.5px}nav.toc a:hover{color:var(--accent)}
section{margin:34px 0;scroll-margin-top:110px}
h2{font-size:21px;margin:0 0 8px;display:flex;align-items:center;gap:9px}
h2 .num{font-size:13px;color:var(--accent);border:1px solid var(--line);background:var(--panel);
border-radius:7px;padding:1px 7px;font-variant-numeric:tabular-nums}
h3{font-size:16px;margin:0 0 6px;color:#d7e6f4}p{margin:7px 0;color:#c8d7e5}
.grid{display:grid;gap:14px}.g3{grid-template-columns:repeat(3,minmax(0,1fr))}
@media(max-width:860px){.g3{grid-template-columns:1fr}}
.card{background:linear-gradient(180deg,rgba(18,27,36,.96),rgba(15,23,32,.96));
border:1px solid var(--line);border-radius:14px;padding:16px 18px;min-width:0}
.card p{color:var(--muted);margin:6px 0}.kicker{font-size:11px;text-transform:uppercase;letter-spacing:.12em;color:var(--accent);font-weight:700}
.callout{border:1px solid rgba(92,200,255,.35);background:rgba(92,200,255,.065);border-radius:13px;padding:14px 17px;margin:15px 0;color:#d7eaff}
.callout.warn{border-color:rgba(255,189,102,.4);background:rgba(255,189,102,.06);color:#f5dfbb}
.callout.ok{border-color:rgba(99,214,155,.38);background:rgba(99,214,155,.06);color:#c9f1dc}
.callout .label{font-size:11px;letter-spacing:.12em;text-transform:uppercase;color:var(--accent);font-weight:700;margin-bottom:4px}
.callout.warn .label{color:var(--warn)}.callout.ok .label{color:var(--ok)}
.tablewrap{width:100%;max-width:100%;overflow-x:auto;-webkit-overflow-scrolling:touch;border:1px solid var(--line);border-radius:12px;margin:13px 0;background:var(--panel2)}
table{width:max-content;min-width:100%;border-collapse:collapse;font-size:13px}
th,td{border-bottom:1px solid var(--line);padding:10px 11px;text-align:left;vertical-align:top;overflow-wrap:break-word}
th{background:#0d1620;color:#cfe1f1;font-weight:650}td{color:#c3d3e1}
tr:last-child td{border-bottom:0}tbody tr:hover td{background:rgba(92,200,255,.035)}
.swipe{display:none;color:var(--muted);font-size:12px;margin:5px 0 0}
pre{background:var(--code);border:1px solid var(--line);border-radius:10px;padding:13px;overflow-x:auto;
white-space:pre-wrap;overflow-wrap:anywhere;color:#cfe2f2;font:12px/1.6 ui-monospace,SFMono-Regular,Menlo,Consolas,monospace}
@media(max-width:760px){.wrap{padding:0 15px 55px}header.hero{padding:34px 0 24px}h1{font-size:25px}
nav.toc{padding:8px 0;gap:3px 11px}nav.toc a{font-size:12px}.swipe{display:block}th,td{padding:8px 9px}
.tablewrap table{min-width:720px}}
code{background:var(--code);border:1px solid #1d2b3b;border-radius:5px;padding:1px 4px;
font:12px ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;color:#d8e7f5;overflow-wrap:break-word}
footer{border-top:1px solid var(--line);margin-top:42px;padding-top:16px;color:var(--muted);font-size:12.5px}
@media(prefers-reduced-motion:reduce){html{scroll-behavior:auto}}
</style>
</head>
<body>
<div class="wrap">
<header class="hero">
  <div class="eyebrow">Concept map · 2026-12-07</div>
  <h1>acp_prod：项目、Workspace、Workflow 的边界</h1>
  <p class="lede">一个项目最接近 Workspace，不是 Workflow。acp_prod 管的是容器、Agent 注册、AgentSession 和 Turn，不是一个项目级 workflow 引擎。</p>
  <div class="meta"><span class="pill">acp_prod @ 3c1832b</span><span class="pill">范围：概念/资源映射</span><span class="pill">不是实现公告</span></div>
</header>
<nav class="toc">{{NAV}}</nav>

<section id="summary">
  <h2><span class="num">00</span>结论：先分离三个概念</h2>
  <div class="grid g3">{{CARDS}}</div>
  <div class="callout">
    <div class="label">一句话</div>
    <b>Project ≈ Workspace；Workflow ≠ acp_prod 一等资源；实际执行是 AgentSession + Turn。</b>
    把项目当成 Workspace 是工程上最自然的边界；把项目当成 Workflow 会把“容器”和“过程”混为一谈。
  </div>
</section>

<section id="mapping">
  <h2><span class="num">01</span>项目概念如何落到 acp_prod</h2>
  <p class="swipe">← 左右滑动查看完整映射 →</p>
  <div class="tablewrap"><table>
    <thead><tr><th>项目概念</th><th>acp_prod 对应物</th><th>说明</th></tr></thead>
    <tbody>{{MAPPING}}</tbody>
  </table></div>
  <div class="callout warn">
    <div class="label">一个关键 caveat</div>
    Workspace 是租户/资源/配额/审计边界，不是项目管理系统。它没有完整的项目成员、里程碑、代码仓库集合或项目预算对象；这些仍在外部系统。
  </div>
</section>

<section id="not-workflow">
  <h2><span class="num">02</span>为什么不是 Workflow</h2>
  <p class="swipe">← 左右滑动查看完整对照 →</p>
  <div class="tablewrap"><table>
    <thead><tr><th>缺口</th><th>事实</th></tr></thead>
    <tbody>{{WHY}}</tbody>
  </table></div>
  <div class="callout">
    <div class="label">领域专家视角</div>
    Workspace 回答“东西归谁”，Workflow 回答“先后怎么走”，AgentSession 回答“谁在跑”，Turn 回答“这一步做了什么”。acp_prod 明确拥有后两者和容器，不拥有第二个问题的产品对象。
  </div>
</section>

<section id="topology">
  <h2><span class="num">03</span>推荐的项目拓扑</h2>
<pre>{{TOPOLOGY}}</pre>
  <p>如果必须把项目完整表达出来，建议把项目流程留在外部编排层；acp_prod 只作为 ACP 会话/回合运行时，接受外部注入和目标 Session。</p>
</section>

<section id="agents">
  <h2><span class="num">04</span>多个 Agent 时的边界</h2>
  <div class="grid g3">
    <article class="card"><h3>Agent 定义共享</h3><p>一个项目可注册多个 Agent；它们共享的是 adapter/argv 配置，不是运行上下文。</p></article>
    <article class="card"><h3>Session 运行独立</h3><p>一个 Agent 可实例化多个 AgentSession；每个 Session 独立进程、独立上下文、独立 FIFO。</p></article>
    <article class="card"><h3>没有自动协作</h3><p>默认没有 Session A → B 的消息、依赖或共享记忆；跨 Session 结果要由外部编排显式传递。</p></article>
  </div>
  <div class="callout warn">
    <div class="label">不要把这些当成已实现</div>
    Playbook 仍是设计切片；ACP 的父子子会话协议存在，但 acp_prod 当前未实现 v2 subagent 语义。多 Agent 协作目前靠外部注入、共享文件或上层编排，不是 runtime 自带 workflow。
  </div>
</section>

<section id="decision">
  <h2><span class="num">05</span>建议</h2>
  <ol>
    <li><b>项目边界用 Workspace 表达</b>；需要强隔离时，一项目一 Workspace。</li>
    <li><b>项目环境用 Environment 表达</b>；生产通常独立部署，避免 dev/test 混用。</li>
    <li><b>项目依赖的 Agent 用 Agent 注册项表达</b>；不要让一个 Session 动态切换 Agent。</li>
    <li><b>任务执行用 AgentSession + Turn 表达</b>；不要为每个任务伪造一个 Workflow 对象。</li>
    <li><b>项目流程放外部编排或设计中的 Playbook</b>；不要把 Trigger 当 Workflow 引擎。</li>
  </ol>
  <div class="callout ok">
    <div class="label">一句话选择</div>
    如果只能选一个：<b>项目 → Workspace</b>。Workflow 不是 acp_prod 的容器，也不是它的默认执行模型。
  </div>
</section>

<section id="evidence">
  <h2><span class="num">06</span>证据与边界</h2>
  <ul>{{EVIDENCE}}</ul>
  <p class="muted">本页是概念/资源映射，不新增 API、配置、数据库表或运行时行为。</p>
</section>

<footer>
  <p>生成器：<code>docs/reports/gen-project-workspace-workflow.py</code> · 防漂移：<code>python3 docs/reports/gen-project-workspace-workflow.py --check</code></p>
  <p>相关：<a href="acp-prod-herdr-orca-comparison.html">三家产品对比</a> · <a href="playbook-python-mcp-research-20261206.md">Playbook 调研</a> · <a href="../../modeling/README.md">需求本体论</a></p>
</footer>
</div>
</body>
</html>
"""
    return (
        template.replace("{{TITLE}}", esc(TITLE))
        .replace("{{NAV}}", nav)
        .replace("{{CARDS}}", cards)
        .replace("{{MAPPING}}", mapping_rows)
        .replace("{{WHY}}", why_rows)
        .replace("{{TOPOLOGY}}", esc(TOPOLOGY))
        .replace("{{EVIDENCE}}", evidence)
    )


def main() -> int:
    content = render()
    if "--check" in sys.argv:
        if not OUT.exists():
            print(f"missing: {OUT}")
            return 1
        if OUT.read_text(encoding="utf-8") != content:
            print(f"stale: {OUT}")
            return 1
        print(f"project mapping HTML OK: {OUT}")
        return 0
    OUT.write_text(content, encoding="utf-8")
    print(f"wrote {OUT}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
