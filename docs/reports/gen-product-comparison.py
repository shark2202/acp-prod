#!/usr/bin/env python3
"""Generate the acp_prod / Herdr / Orca product comparison HTML.

Usage:
  python3 docs/reports/gen-product-comparison.py
  python3 docs/reports/gen-product-comparison.py --check

The DATA dict is the source. The HTML is deterministic (no timestamp) and
self-contained (inline CSS, no remote assets).
"""

from __future__ import annotations

import html
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
OUT = ROOT / "docs" / "reports" / "acp-prod-herdr-orca-comparison.html"

TITLE = "acp_prod × Herdr × Orca：产品定位、状态权威与编排边界"
DATE = "2026-12-07"

CONCLUSION = [
    {
        "name": "Herdr",
        "tag": "终端工作区底座",
        "body": "给 coding agent 住的终端复用器：workspace / tab / pane / agent，TUI + 常驻 server + socket CLI。",
    },
    {
        "name": "Orca",
        "tag": "Agent 工作台 + 编排",
        "body": "面向人的桌面工作台：worktree、agent、terminal、task/run/dispatch、浏览器与远程环境。",
    },
    {
        "name": "acp_prod",
        "tag": "ACP 运行时",
        "body": "headless 的 ACP 会话/回合运行时：AgentSession、Turn、Trigger、MCP、Sentinel 与审计。",
    },
]

LAYERS = [
    ("人机工作区层", "Herdr TUI", "Orca 桌面", "acp_prod 内嵌 WebUI / CLI"),
    ("编排与账本层", "pane / workspace 拓扑", "task / run / dispatch", "trigger / sentinel；Playbook 为设计"),
    ("Agent 执行层", "PTY pane 中的进程", "terminal / chat agent", "ACP agent 子进程 + Turn 队列"),
    ("协议/控制面", "socket API + CLI", "Orca CLI + runtime", "ACP JSON-RPC + HTTP /v1 + MCP"),
]

ROWS = [
    ("核心定位", "coding agent 的终端复用器 / 工作区底座", "人机协作的 Agent 工作台与编排器", "无 UI 的 ACP 会话/回合运行时"),
    ("主要用户", "在终端里同时开多个 agent 的开发者", "需要 worktree、worker、浏览器和远程环境的人与 agent", "API/MCP 调用方、无人值守服务、自动化系统"),
    ("核心对象", "workspace / tab / pane / agent", "worktree / workspace / agent / task / run / dispatch", "AgentSession / Turn / Trigger / Channel / Sender / Sentinel"),
    ("启动 agent", "在 pane 中启动交互式 agent，agent-agnostic", "launch chat 或 terminal agent，绑定 worktree/环境", "通过 ACP adapter 发 session/new，托管 agent 进程"),
    ("驱动方式", "pane send/read/wait；agent prompt/read/wait；socket CLI", "agent send/read/wait；orchestration send；task/dispatch；桌面 UI", "ACP session/prompt；HTTP /v1；MCP；trigger/webhook/channel"),
    ("会话所有权", "pane 与进程；Herdr 观察并汇总状态", "Orca 跟踪 workspace、agent session、terminal 与 transcript", "ACP 对话归 agent；acp_prod 持有托管句柄、队列与事件"),
    ("编排粒度", "终端拓扑：多 pane / tab / workspace；agent 可驱动兄弟 pane", "工作单元：task/DAG、worker、dispatch、ask/reply、恢复与回收", "事件/回合：所有机制注入同一条 Turn 管线；不做 workflow/DAG"),
    ("状态权威", "进程 + 屏幕底缓冲 + agent 上报；idle/working/blocked/done/unknown", "Dispatch ID 是生命周期权威；分层活性 live/unverifiable/exited", "session 状态 + turn stop_reason；显式完成，不靠观察推断"),
    ("权限与审批", "终端级控制；不是 ACP 审批/策略运行时", "工作区/agent 启动与远程 host 控制；任务编排权限", "Bearer/scopes、Approval、prod deny-all、MCP self 边界、审计"),
    ("控制面", "本地 socket / named pipe + CLI", "桌面 app + runtime + CLI（schema v1，429 commands）", "HTTP /v1 + MCP + WS/SSE + CLI；统一资源服务"),
    ("UI 形态", "TUI；支持 detach / attach 与多客户端", "桌面工作台，含终端、浏览器、模拟器、插件面板", "headless core + 内嵌 WebUI + CLI；同源 /v1"),
    ("远程 / 多机", "`--machine <profile>` 转发到已保存 SSH profile", "paired server / environment / 云端或 SSH 执行环境", "ACP gateway 预留但未实现；当前以单机运行时为主"),
    ("扩展机制", "CLI/socket、外部集成", "plugins、skills、MCP servers、automations", "channel/notifier 插件、MCP、webhook、配置文件"),
    ("持久化", "常驻 server 的 pane/workspace 会话状态", "workspace、agent session、task/run、worktree 元数据", "SQLite、config root、event log、audit、objects"),
    ("最适合", "人在终端中管理多个 agent，低层精确控制", "在桌面/远程环境组织 worktree、并行 workers 与浏览器", "把外部 ACP agent 做成可被事件/API 驱动的服务"),
]

STATE_CARDS = [
    {
        "name": "Herdr",
        "points": [
            "以 pane 为基本位置，agent 是 pane 的占用者。",
            "状态由进程、屏幕和 agent 上报综合判断，存在 unknown。",
            "blocked 表示识别到审批/问题 UI；unknown 不证明完成。",
        ],
    },
    {
        "name": "Orca",
        "points": [
            "公开 orchestration skill 口径：Run 是 durable namespace，不是中央调度器。",
            "Dispatch ID 是生命周期权威，不用标题、旧 DB 行或可见 pane 代替。",
            "process live ≠ agent live ≠ task progress；未知态需要 checkpoint。",
        ],
    },
    {
        "name": "acp_prod",
        "points": [
            "AgentSession 是托管句柄，对话状态属于 agent。",
            "Turn 有 queued/running/succeeded/failed/cancelled 与 stop_reason。",
            "完成由 agent/API/MCP 显式声明；Sentinel 不做完成推断。",
        ],
    },
]

COMMON = [
    "都管理多个 agent 进程，而不是单一聊天窗口。",
    "都有持久化的工作区/会话概念，支持重连、恢复或重新读取。",
    "都能被 agent 自己用 CLI/API 反向驱动。",
    "都区分“进程活着”和“任务完成”，只是权威来源不同。",
    "都适合并行 coding agent，但抽象层级不同。",
]

SELECT = [
    ("要的是终端里的多 pane / 多 workspace", "Herdr", "人机终端工作区；低层 pane 控制；不承担 ACP 服务语义。"),
    ("要的是桌面工作台 + worktree + worker/DAG", "Orca", "已有 task/run/dispatch、ask/reply、远程环境与插件生态。"),
    ("要的是 headless ACP 服务 + 事件/审批/审计", "acp_prod", "单一 Turn 管线、MCP/HTTP、Sentinel；不以终端 UI 为核心。"),
    ("要组合使用", "分层组合", "Herdr/Orca 做人机工作台，acp_prod 做后台 ACP 服务；同一 ACP 会话只能有一个运行时持有者。"),
]

EVIDENCE = [
    "acp_prod：当前仓库 HEAD `3c1832b`；docs/02、03、09、10、18 与 contracts/MCP 目录。",
    "Herdr：本机 `herdr 0.9.5` 的 CLI、`herdr --skill`、socket/agent/pane 帮助；本机 server 当前未运行，不影响文档能力判断。",
    "Orca：本机 Orca CLI（agent-context schema v1，429 commands）与 2026-10 skill-guide 研究；该研究明确不是源码审计。",
    "Orca 的“Run 是命名空间而非调度器”来自其公开 orchestration skill-guide，不是对 Orca 源码的反向工程结论。",
    "acp_prod 的 Playbook 仍是 modeling 设计切片（requirements 为空），不是已交付能力；本页不把它写成现有产品功能。",
]


def esc(value: object) -> str:
    return html.escape(str(value), quote=True)


def render() -> str:
    nav = "".join(
        f'<a href="#{anchor}">{label}</a>'
        for anchor, label in [
            ("summary", "00 结论"),
            ("layers", "01 层次"),
            ("matrix", "02 矩阵"),
            ("state", "03 状态"),
            ("orchestration", "04 编排"),
            ("form", "05 形态"),
            ("choose", "06 选型"),
            ("evidence", "07 证据"),
        ]
    )
    cards = "".join(
        f'<article class="card hero-card"><div class="kicker">{esc(c["tag"])}</div>'
        f'<h3>{esc(c["name"])}</h3><p>{esc(c["body"])}</p></article>'
        for c in CONCLUSION
    )
    layer_rows = "".join(
        f"<tr><th>{esc(a)}</th><td>{esc(b)}</td><td>{esc(c)}</td><td>{esc(d)}</td></tr>"
        for a, b, c, d in LAYERS
    )
    matrix_rows = "".join(
        f"<tr><th>{esc(label)}</th><td>{esc(herdr)}</td><td>{esc(orca)}</td><td>{esc(acp)}</td></tr>"
        for label, herdr, orca, acp in ROWS
    )
    state_cards = "".join(
        f'<article class="card"><h3>{esc(c["name"])}</h3><ul>'
        + "".join(f"<li>{esc(p)}</li>" for p in c["points"])
        + "</ul></article>"
        for c in STATE_CARDS
    )
    common = "".join(f"<li>{esc(x)}</li>" for x in COMMON)
    select_rows = "".join(
        f"<tr><td>{esc(want)}</td><td><b>{esc(pick)}</b></td><td>{esc(why)}</td></tr>"
        for want, pick, why in SELECT
    )
    evidence = "".join(f"<li>{esc(x)}</li>" for x in EVIDENCE)

    template = """<!DOCTYPE html>
<!--
  Report: acp_prod × Herdr × Orca product comparison
  Date: 2026-12-07
  Scope: product-level comparison; not a source audit of Herdr or Orca.
  Sources: acp_prod repo; local herdr 0.9.5 CLI/skill; local Orca CLI and
           skill-guide research. Generate with:
           python3 docs/reports/gen-product-comparison.py --check
-->
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{TITLE}}</title>
<style>
:root{
  --bg:#0b1117;--panel:#121b24;--panel2:#0f1720;--line:#26384b;--ink:#e7eef6;
  --muted:#94a8bb;--accent:#5cc8ff;--ok:#63d69b;--warn:#ffbd66;--danger:#ff7b7b;
  --violet:#c0a8ff;--code:#091017;
}
*{box-sizing:border-box}
html,body{width:100%;max-width:100%;overflow-x:hidden}
html{scroll-behavior:smooth}
body{margin:0;background:radial-gradient(1100px 500px at 15% -5%,rgba(92,200,255,.14),transparent 60%),
  radial-gradient(900px 450px at 95% 0%,rgba(192,168,255,.1),transparent 60%),var(--bg);
  color:var(--ink);font:15px/1.75 -apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Hiragino Sans GB","Microsoft YaHei",sans-serif}
a{color:var(--accent);text-decoration:none}
a:hover{text-decoration:underline}
.wrap{max-width:1180px;margin:0 auto;padding:0 26px 70px}
header.hero{padding:52px 0 30px;border-bottom:1px solid var(--line)}
.eyebrow{letter-spacing:.16em;text-transform:uppercase;color:var(--accent);font-size:12px;font-weight:700}
h1{font-size:32px;line-height:1.25;letter-spacing:-.02em;margin:9px 0 10px}
.lede{font-size:16px;color:#cfdeed;max-width:980px;margin:0}
.meta{display:flex;flex-wrap:wrap;gap:8px;margin-top:17px;color:var(--muted);font-size:12.5px}
.pill{border:1px solid var(--line);background:var(--panel);border-radius:999px;padding:3px 10px}
nav.toc{position:sticky;top:0;z-index:5;background:rgba(11,17,23,.94);backdrop-filter:blur(8px);
  border-bottom:1px solid var(--line);padding:9px 0;display:flex;flex-wrap:wrap;gap:4px 15px}
nav.toc a{color:var(--muted);font-size:12.5px}
nav.toc a:hover{color:var(--accent)}
section{margin:34px 0;scroll-margin-top:110px}
h2{font-size:21px;margin:0 0 8px;display:flex;align-items:center;gap:9px}
h2 .num{font-size:13px;color:var(--accent);border:1px solid var(--line);background:var(--panel);
  border-radius:7px;padding:1px 7px;font-variant-numeric:tabular-nums}
h3{font-size:16px;margin:0 0 6px;color:#d7e6f4}
p{margin:7px 0;color:#c8d7e5}
ul{margin:7px 0 7px 20px;padding:0}li{margin:5px 0;color:#c8d7e5}
.grid{display:grid;gap:14px}.g3{grid-template-columns:repeat(3,minmax(0,1fr))}
.g2{grid-template-columns:repeat(2,minmax(0,1fr))}
@media(max-width:860px){.g3,.g2{grid-template-columns:1fr}}
.card{background:linear-gradient(180deg,rgba(18,27,36,.96),rgba(15,23,32,.96));
  border:1px solid var(--line);border-radius:14px;padding:16px 18px;min-width:0}
.card p{color:var(--muted);margin:6px 0}
.hero-card h3{font-size:20px;margin:4px 0 5px}
.kicker{font-size:11px;text-transform:uppercase;letter-spacing:.12em;color:var(--accent);font-weight:700}
.callout{border:1px solid rgba(92,200,255,.35);background:rgba(92,200,255,.065);
  border-radius:13px;padding:14px 17px;margin:15px 0;color:#d7eaff}
.callout.warn{border-color:rgba(255,189,102,.4);background:rgba(255,189,102,.06);color:#f5dfbb}
.callout.ok{border-color:rgba(99,214,155,.38);background:rgba(99,214,155,.06);color:#c9f1dc}
.callout .label{font-size:11px;letter-spacing:.12em;text-transform:uppercase;color:var(--accent);font-weight:700;margin-bottom:4px}
.callout.warn .label{color:var(--warn)}.callout.ok .label{color:var(--ok)}
.tablewrap{width:100%;max-width:100%;overflow-x:auto;-webkit-overflow-scrolling:touch;
  border:1px solid var(--line);border-radius:12px;margin:13px 0;background:var(--panel2)}
table{width:max-content;min-width:100%;border-collapse:collapse;font-size:13px}
th,td{border-bottom:1px solid var(--line);padding:10px 11px;text-align:left;vertical-align:top;
  overflow-wrap:break-word}
th{background:#0d1620;color:#cfe1f1;font-weight:650;white-space:nowrap}
td{color:#c3d3e1}
tr:last-child td{border-bottom:0}
tbody tr:hover td{background:rgba(92,200,255,.035)}
.swipe{display:none;color:var(--muted);font-size:12px;margin:5px 0 0}
@media(max-width:760px){
  .wrap{padding:0 15px 55px} header.hero{padding:34px 0 24px} h1{font-size:25px}
  nav.toc{padding:8px 0;gap:3px 11px} nav.toc a{font-size:12px}
  .swipe{display:block} th,td{padding:8px 9px}
  .tablewrap table{min-width:760px}
}
code{background:var(--code);border:1px solid #1d2b3b;border-radius:5px;padding:1px 4px;
  font:12px ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;color:#d8e7f5;overflow-wrap:break-word}
pre{background:var(--code);border:1px solid var(--line);border-radius:10px;padding:13px;overflow-x:auto;
  white-space:pre-wrap;overflow-wrap:anywhere;color:#cfe2f2;font:12px/1.6 ui-monospace,SFMono-Regular,Menlo,Consolas,monospace}
footer{border-top:1px solid var(--line);margin-top:42px;padding-top:16px;color:var(--muted);font-size:12.5px}
@media(prefers-reduced-motion:reduce){html{scroll-behavior:auto}}
</style>
</head>
<body>
<div class="wrap">
<header class="hero">
  <div class="eyebrow">Product comparison · 2026-12-07</div>
  <h1>acp_prod × Herdr × Orca</h1>
  <p class="lede">终端工作区、Agent 工作台、ACP 运行时：三者都会管理多个 agent，但处在不同层，拥有不同的事实源、编排粒度和完成语义。</p>
  <div class="meta">
    <span class="pill">acp_prod @ 3c1832b</span>
    <span class="pill">Herdr 0.9.5</span>
    <span class="pill">Orca CLI · schema v1</span>
    <span class="pill">范围：产品级对比</span>
  </div>
</nav>
<nav class="toc">{{NAV}}</nav>

<section id="summary">
  <h2><span class="num">00</span>结论：不是同层竞品</h2>
  <div class="grid g3">{{CARDS}}</div>
  <div class="callout">
    <div class="label">一句话</div>
    <b>Herdr 管终端位置，Orca 管工作单元，acp_prod 管 ACP 会话/回合。</b>
    Herdr 是 agent 居住的终端底座；Orca 是人类与 agent 的桌面工作台和编排器；acp_prod 是把 ACP agent 变成可被事件/API 驱动的 headless runtime。
  </div>
</section>

<section id="layers">
  <h2><span class="num">01</span>职责分层：各管一段</h2>
  <p>这不是严格的调用栈，而是“谁拥有哪类事实”的分层。Herdr 和 Orca 都可以运行多个 coding agent；acp_prod 不提供终端布局，只提供 ACP 会话与回合语义。</p>
  <div class="tablewrap"><table>
    <thead><tr><th>层</th><th>Herdr</th><th>Orca</th><th>acp_prod</th></tr></thead>
    <tbody>{{LAYERS}}</tbody>
  </table></div>
  <p class="swipe">← 左右滑动查看完整对比 →</p>
</section>

<section id="matrix">
  <h2><span class="num">02</span>能力矩阵</h2>
  <p class="swipe">← 左右滑动查看完整对比 →</p>
  <div class="tablewrap"><table>
    <thead><tr><th>维度</th><th>Herdr</th><th>Orca</th><th>acp_prod</th></tr></thead>
    <tbody>{{MATRIX}}</tbody>
  </table></div>
</section>

<section id="state">
  <h2><span class="num">03</span>状态权威：谁说了算</h2>
  <div class="grid g3">{{STATE_CARDS}}</div>
  <div class="callout ok">
    <div class="label">共同底线</div>
    三者都不把“进程活着”直接等同于“任务完成”。区别是：Herdr 依赖终端观察与 agent 上报；Orca 依赖 Dispatch ID 和分层活性；acp_prod 依赖 Turn 终态与显式完成声明。
  </div>
</section>

<section id="orchestration">
  <h2><span class="num">04</span>编排：三个不同的抽象</h2>
  <div class="grid g3">
    <article class="card"><h3>Herdr：拓扑编排</h3>
      <p>编排的是 workspace / tab / pane。agent 可以创建兄弟 pane、启动其他 agent、读取输出并等待状态；但没有 task DAG、dispatch 账本或审批策略。</p>
    </article>
    <article class="card"><h3>Orca：工作单元编排</h3>
      <p>编排的是 worktree、agent、task、run、dispatch 与 ask/reply。公开 skill 口径强调 Run 是命名空间而非中央调度器，Dispatch ID 是生命周期权威。</p>
    </article>
    <article class="card"><h3>acp_prod：事件与回合编排</h3>
      <p>编排的是 trigger / webhook / channel / sender / Sentinel，所有执行收敛到同一条 Turn 管线。它刻意不做 workflow/DAG；Playbook 仍是设计，不是已交付能力。</p>
    </article>
  </div>
  <div class="callout warn">
    <div class="label">最容易混淆的一点</div>
    Orca 的 orchestration 与 acp_prod 的 Playbook 都在讨论“编排多个 agent”，但 Orca 已有 task/run/dispatch 与恢复语义；acp_prod 目前只有设计中的 Playbook，且其边界仍是“用已配置 Agent 编排 AgentSession”，不是通用 DAG 引擎。
  </div>
</section>

<section id="form">
  <h2><span class="num">05</span>产品形态与部署</h2>
  <div class="grid g3">
    <article class="card"><h3>Herdr</h3>
      <p>TUI + 常驻 server + socket CLI；可 detach/attach；<code>--machine</code> 转发到已保存 SSH profile。重点是本地/远程终端工作区。</p>
    </article>
    <article class="card"><h3>Orca</h3>
      <p>桌面 app + runtime + CLI；worktree、终端、浏览器、模拟器、plugins、MCP servers、paired server/environment。重点是人的工作台。</p>
    </article>
    <article class="card"><h3>acp_prod</h3>
      <p>单一 app：headless runtime + 内嵌 WebUI + CLI；HTTP /v1、MCP、WS/SSE、SQLite/config/audit。重点是无人值守 ACP 服务；ACP gateway 尚未实现。</p>
    </article>
  </div>
</section>

<section id="choose">
  <h2><span class="num">06</span>怎么选</h2>
  <p class="swipe">← 左右滑动查看完整对比 →</p>
  <div class="tablewrap"><table>
    <thead><tr><th>你的目标</th><th>优先选</th><th>理由</th></tr></thead>
    <tbody>{{SELECT}}</tbody>
  </table></div>
  <div class="callout warn">
    <div class="label">组合使用的硬约束</div>
    ACP 是 1 Client ↔ 1 Agent 的有状态连接。不要让 Orca、Herdr 和 acp_prod 同时持有同一个 ACP 会话；如果组合，必须明确唯一 owner，其他界面只做只读观察或代理。
  </div>
</section>

<section id="evidence">
  <h2><span class="num">07</span>证据与边界</h2>
  <ul>{{EVIDENCE}}</ul>
  <div class="callout">
    <div class="label">同一事实，不同抽象</div>
    如果你需要“终端里怎么放 agent”，看 Herdr；如果你需要“人如何组织 worktree 和 workers”，看 Orca；如果你需要“外部 ACP agent 如何被事件/API 驱动并审计”，看 acp_prod。
  </div>
</section>

<footer>
  <p>生成器：<code>docs/reports/gen-product-comparison.py</code> · 防漂移：<code>python3 docs/reports/gen-product-comparison.py --check</code></p>
  <p>相关：<a href="playbook-python-mcp-research-20261206.md">Playbook 调研</a> · <a href="../../modeling/dist/index.html">需求本体论</a> · <a href="../../modeling/README.md">建模说明</a></p>
</footer>
</div>
</body>
</html>
"""
    return (
        template.replace("{{TITLE}}", esc(TITLE))
        .replace("{{NAV}}", nav)
        .replace("{{CARDS}}", cards)
        .replace("{{LAYERS}}", layer_rows)
        .replace("{{MATRIX}}", matrix_rows)
        .replace("{{STATE_CARDS}}", state_cards)
        .replace("{{SELECT}}", select_rows)
        .replace("{{EVIDENCE}}", evidence)
    )


def main() -> int:
    content = render()
    if "--check" in sys.argv:
        if not OUT.exists():
            print(f"missing: {OUT}")
            return 1
        current = OUT.read_text(encoding="utf-8")
        if current != content:
            print(f"stale: {OUT}")
            return 1
        print(f"comparison HTML OK: {OUT}")
        return 0
    OUT.write_text(content, encoding="utf-8")
    print(f"wrote {OUT}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
