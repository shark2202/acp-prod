#!/usr/bin/env python3
"""Emit the architecture diagram set for the product (Mermaid, reviewable in git).

  docs/diagrams/c4.md        C4 L1 上下文 / L2 容器 / L3 组件（手写边界，数据来自模块与对外面清单）
  docs/diagrams/sequences.md 关键流程序列图（由 processes.yaml 的 steps/actor/next 生成）
  docs/diagrams/states.md    16 个状态机图（由 state-machines.yaml 生成）
  docs/diagrams/README.md    索引：每类图 → 文件 → 数据源 → 数量

ER 图与 BPMN 流程图由 modeling/diagram_export.py 生成（docs/ontology/er、docs/ontology/bpmn）。

    python3 modeling/arch_diagrams.py [--check]
"""

from __future__ import annotations

import sys
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent.parent
SRC = ROOT / "modeling" / "ontology"
OUT = ROOT / "docs" / "diagrams"

C4 = """# C4 架构图

由 `modeling/arch_diagrams.py` 生成。L1/L2/L3 的边界来自模块清单（17 个）与对外面清单（12 个）；
数据流向取自 `detailed-design/*.md` 的职责描述与 `docs/02-architecture.md`。

## L1 · 系统上下文

```mermaid
C4Context
  title ACP Prod · 系统上下文
  Person(client, "客户应用 / 运维", "CLI、SDK、控制台；持 Bearer 或 OIDC token")
  Person(extAcp, "外部 ACP 客户端", "经 /acp/agents/{key} 网关接管会话")
  System(acp, "ACP Prod", "多租户 coding-agent 控制面")
  System_Ext(agent, "ACP Agent 进程", "Claude Code / Codex / 任意 ACP agent，stdio JSON-RPC")
  System_Ext(im, "IM 平台", "经 /hooks/{endpoint_key} 投递入站消息")
  System_Ext(callback, "客户回调端点", "接收签名后的 webhook 投递与事件订阅")
  System_Ext(mail, "邮件接收方", "Sender type=email")
  System_Ext(idp, "OIDC 提供方", "短期 Bearer token 签发")

  Rel(client, acp, "HTTPS /v1、/v1/ws、CLI", "Bearer / OIDC")
  Rel(extAcp, acp, "ACP 网关", "Bearer + agent 授权")
  Rel(im, acp, "入站 webhook", "HMAC-SHA256 ±5min")
  Rel(idp, acp, "令牌校验", "OIDC")
  Rel(acp, agent, "ACP 线协议", "stdio NDJSON JSON-RPC")
  Rel(acp, callback, "出站投递 / 事件", "X-ACP-Signature")
  Rel(acp, mail, "出站邮件", "Sender type=email")
```

## L2 · 容器

```mermaid
C4Container
  title ACP Prod · 容器
  Person(client, "客户应用 / 运维")
  System_Ext(agent, "ACP Agent 进程")
  System_Ext(plugin, "Channel / Notifier 插件进程")

  Container(cli, "acp-prod CLI", "Go 二进制", "薄客户端：serve/login/config/sessions/turns/... 一一映射 REST")
  Container(server, "acp-prod server", "Go", "HTTP/WS/SSE 控制面 + 编排 + 机制")
  ContainerDb(db, "SQLite", "<data_dir>/acp.db", "本地持久层，仅 runtime 写")
  Container(cfg, "配置目录", "<config_root>/*.json", "声明式定义，经 reconciler 应用到资源层")
  Container(objects, "object root", "<object_root>", "附件与对象，不进项目树")

  Rel(client, cli, "命令行")
  Rel(client, server, "HTTPS /v1、WS /v1/ws")
  Rel(cli, server, "HTTPS /v1")
  Rel(server, agent, "ACP stdio", "session/new|load|resume · prompt · update")
  Rel(server, plugin, "acp-channel/1、acp-sentinel-notifier/1")
  Rel(server, db, "单写者")
  Rel(server, cfg, "读取 + 回写")
  Rel(server, objects, "读写")
```

## L3 · server 组件

```mermaid
C4Component
  title ACP Prod · server 组件（17 个模块）
  Container_Boundary(srv, "acp-prod server") {
    Component(authz, "authn-authz", "认证 / 授权 / 限流")
    Component(obs, "observer", "健康与观测")
    Component(agentAdapt, "agent-adapter", "ACP 线协议")
    Component(mcpAdapt, "mcp-adapter", "MCP 工具目录")
    Component(sup, "supervisor", "会话持有 + 回合执行")
    Component(tq, "turn-queue", "单执行原语排队")
    Component(sched, "scheduler", "触发器调度")
    Component(wh, "webhook-matcher", "入站匹配")
    Component(snd, "sender-transport", "出站投递")
    Component(ch, "channel-host", "通道宿主")
    Component(sen, "sentinel-evaluator", "监督评估 / 异常 / 升级")
    Component(notif, "notifier", "哨兵回复通道")
    Component(cfgR, "config-reconciler", "三面配置热更新")
    Component(sec, "secret-resolver", "env/file/inline/literal")
    Component(rs, "resource-store", "资源 + 幂等")
    Component(eb, "event-bus-outbox", "事件日志 / 总线 / outbox")
  }
  ComponentDb(db, "SQLite")
  System_Ext(agent, "ACP Agent 进程")

  Rel(authz, rs, "scope / 租户校验")
  Rel(agentAdapt, agent, "JSON-RPC")
  Rel(sup, agentAdapt, "开/续会话、发 prompt")
  Rel(sup, tq, "入队 / 取回合")
  Rel(sched, tq, "注入回合")
  Rel(wh, tq, "注入回合")
  Rel(ch, tq, "入站注入")
  Rel(mcpAdapt, sup, "工具调用落到会话")
  Rel(sen, notif, "升级 / 回复")
  Rel(sen, eb, "anomaly / escalation 事件")
  Rel(snd, eb, "message.* 事件")
  Rel(cfgR, rs, "CAS 写")
  Rel(cfgR, sec, "解析 secret_ref")
  Rel(rs, db, "事务")
  Rel(eb, db, "事件 + outbox")
  Rel(eb, snd, "outbox 效果")
  Rel(eb, wh, "投递 / 重试")
  Rel(obs, db, "只读健康检查")
```
"""

SEQUENCES = ["P-SESSION", "P-TURN", "P-APPROVAL", "P-WEBHOOK", "P-SENTINEL"]


def load(name: str, key: str) -> list[dict]:
    return yaml.safe_load((SRC / name).read_text(encoding="utf-8"))[key]


def esc(text: str) -> str:
    return str(text).replace("#", "#35;").replace(";", "#59;").replace("\n", " ")


def sequences() -> str:
    procs = {p["id"]: p for p in load("process/processes.yaml", "processes")}
    out = ["# 关键流程序列图", "",
           "由 `modeling/arch_diagrams.py` 从 `processes.yaml` 的 `steps[].actor/action/next` 生成；",
           "参与者是步骤的 `actor`，箭头按 `next` 的线性顺序排列（分支/重试在 BPMN 图里保留完整形态）。", ""]
    for pid in SEQUENCES:
        proc = procs.get(pid)
        if not proc:
            continue
        steps = proc["steps"]
        actors = []
        for step in steps:
            actor = step.get("actor") or "系统"
            if actor not in actors:
                actors.append(actor)
        out += [f"## {proc['name']}（{pid}）", "", "```mermaid", "sequenceDiagram", "  autonumber"]
        out += [f"  participant {esc(a)}" for a in actors]
        for step in steps:
            actor = esc(step.get("actor") or "系统")
            nxt = (step.get("next") or [None])[0]
            target = nxt or "完成"
            target_actor = actor
            for other in steps:
                if other["id"] == nxt:
                    target_actor = esc(other.get("actor") or "系统")
            out.append(f"  {actor}->>{target_actor}: {esc(step.get('action',''))[:70]}  [{step['id']}→{target}]".replace("  [", " ["))
        out += ["```", ""]
    return "\n".join(out)


def states() -> str:
    machines = load("process/state-machines.yaml", "machines")
    out = ["# 状态机图（16）", "",
           "由 `modeling/arch_diagrams.py` 从 `state-machines.yaml` 生成；`[*]` 是初始/终态伪状态。", ""]
    for machine in machines:
        out += [f"## {machine['name']}（{machine['id']} · 主体 {machine.get('subject')} · 字段 `{machine.get('field','status')}`）", "",
                "```mermaid", "stateDiagram-v2"]
        edges = set()
        transitions = [t for t in machine.get("transitions", []) if t.get("from") and t.get("to")]
        # 显式写了 [*] 边就用它，避免和 initial 重复出一条
        if machine.get("initial") and not any(t["from"] == "[*]" for t in transitions):
            out.append(f"  [*] --> {machine['initial']}")
        for trans in transitions:
            src, dst = trans["from"], trans["to"]
            if (src, dst) in edges:
                continue
            edges.add((src, dst))
            label = trans.get("on") or ""
            emits = trans.get("emits") or []
            if emits:
                label = (label + " / " + ", ".join(emits)).strip(" /")
            out.append(f"  {src} --> {dst}: {esc(label)[:60]}" if label else f"  {src} --> {dst}")
        out += ["```", ""]
    return "\n".join(out)


def readme() -> str:
    machines = load("process/state-machines.yaml", "machines")
    procs = load("process/processes.yaml", "processes")
    return f"""# 架构图索引

全部图为**文本源 + 渲染产物**：Mermaid 存 `.md`（GitHub/GitLab 直接渲染）、可栅格化的存 `.svg`。

| 图 | 文件 | 数据源 | 规模 |
|---|---|---|---|
| C4 L1 上下文 / L2 容器 / L3 组件 | `c4.md` | 17 模块 + 12 对外面 + `02-architecture.md` | 3 张 |
| ER 图 | `../ontology/er/er.svg` · `er.mmd` | `static/classes.yaml` + `relations.yaml` | 37 实体 / 60 关系 |
| 流程图（BPMN 2.0） | `../ontology/bpmn/<P-*>.bpmn` · `.svg` | `process/processes.yaml` | {len(procs)} 个过程 |
| 序列图 | `sequences.md` | `processes.yaml` 的 `steps[].actor/next` | {len(SEQUENCES)} 条关键路径 |
| 状态图 | `states.md` | `process/state-machines.yaml` | {len(machines)} 个状态机 |
| 本体 schema / 实例图 | `../ontology/schema.svg`（→ `acp.svg`/`layers/*.svg`）· `acp.instances.svg` | `docs/ontology/*.onto` | 见 `docs/ontology/README.md` |

## 重新生成

```bash
python3 modeling/arch_diagrams.py      # c4.md / sequences.md / states.md
python3 modeling/diagram_export.py     # er.svg / bpmn/*.svg / bpmn/index.md
make ontology                          # onto 模型 + onto SVG（需要 onto 二进制）
```
"""


def main() -> int:
    check = "--check" in sys.argv
    OUT.mkdir(parents=True, exist_ok=True)
    files = {"c4.md": C4, "sequences.md": sequences(), "states.md": states(), "README.md": readme()}
    stale = []
    for name, content in files.items():
        path = OUT / name
        if check:
            if not path.exists() or path.read_text(encoding="utf-8") != content:
                stale.append(path)
        else:
            path.write_text(content, encoding="utf-8")
    if check:
        for path in stale:
            print(f"STALE: {path.relative_to(ROOT)}")
        return 1 if stale else 0
    for name in files:
        print(f"wrote docs/diagrams/{name}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
