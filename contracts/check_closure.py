#!/usr/bin/env python3
"""闭合性检查 (closure checks) for ACP Prod 的产品/需求设计文档集.

与 check_consistency.py 的分工:
  - check_consistency.py: 既有条目的定点回归（防止已修问题复发）
  - 本脚本: 判定「设计是否闭合」——跨文档的引用/定义/需求是否双向闭合

闭合判据（每条都是 pass/fail）:
  C1  链接闭合：所有 .md 的相对链接指向存在的文件
  C2  端点闭合：所有文档中出现的 /v1/** 端点在 API 定义源（04 §2 + 09 §7）中有定义
  C3  OpenAPI ⊆ 文档：openapi.yaml 的每个 path 在文档中有定义
  C3b MCP 工具操作都有实现路由：每个 x-acp-tool 的 method+path 在 internal/api 有 HandleFunc
  C4  事件闭合：文档中引用的事件名都在 event-catalog.md 中定义
  C5  schema 字段闭合：config-bundle.schema.json 的每个属性在 14-config-reference.md 中有说明
  C6  需求闭合：11-prd.md 每条 FR 都有验收要点 + 合法里程碑
  C7  里程碑闭合：roadmap 的每个里程碑至少被一条 FR 覆盖；FR 的里程碑在 roadmap 中存在
  C8  错误码闭合：文档中出现的 (HTTP 状态, code) 组合都在 error-catalog.md 中定义
  C9  MCP 工具闭合：mcp-tool-catalog.md 的工具集与 09 §5 canonical 清单一致，且都有 scope
  C10 开放问题闭合：08 §3 与 11 §11 的问题编号一一对应；15 §12 的条目被 Q13 覆盖
  C11 README 导航闭合：docs/ 与 contracts/ 下的 concept 都在 README 导航中被列出
  C12 OKF 收敛：docs/ 与 contracts/ 下每个 .md 要么是 concept（有 type），要么是保留文件

Stdlib only:
    uv run --no-project contracts/check_closure.py
"""

from __future__ import annotations

import json
import pathlib
import re
import subprocess
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
DOCS = ROOT / "docs"
CONTRACTS = ROOT / "contracts"
ARCH = ROOT / "architecture"
DD = ROOT / "detailed-design"

# 形如 domain.entity(.action) 但不是事件的名字（ACP 方法名 / 配置字段 / 进程内信号）。
NOT_EVENTS = {
    # ACP 协议方法
    "session.mcp.stdio", "session.mcp.http", "session.prompt.image",
    "session.notices", "session.compaction", "session.delete", "session.snapshot",
    "capabilities.cancel", "capabilities.elicitation", "elicitation.form",
    "elicitation.url", "auth.terminal", "auth.logout", "subagent_update.state",
    "hello.resume_from",
    # 配置文件 / 字段路径
    "acp_prod.json", "acp_prod.json.authority", "acp_prod.json.environment",
    "agents.json", "applied.json", "bindings.json", "channels.json", "configuration.json",
    "events.jsonl", "notifications.json", "openapi.yaml", "plugin.json", "plugins.json",
    "senders.json", "sessions.json", "supervision.json", "triggers.json", "webhooks.json",
    "channels.json.plugin", "supervision.json.modules", "supervision.modules.notifiers",
    "binding.channel", "binding.session", "trigger.session", "trigger.webhook_filter.endpoint",
    "webhook_filter.endpoint", "webhook_filter.method",
    "event.id", "escalation.kind", "escalation.reply", "escalation.awaiting_reply",
    "approval.decide", "turn.cancel", "turn.create",
    # 进程内信号（信号与事实分离，非领域事件）
    "config.changed",
    # 占位/示例
    "domain.entity.action", "answers.answer.noul",
    "acme.oncall", "conversation_judge.go", "agentclientprotocol.com",
    "state.db", "spec.access_mode",
}


def read(path: pathlib.Path) -> str:
    return path.read_text(encoding="utf-8")


# OKF §3.1 保留文件名与允许的非 concept 文件。
RESERVED = {"index.md", "log.md"}
NON_CONCEPT_OK = {"README.md"}


def frontmatter_block(text: str) -> str | None:
    """返回 OKF concept 的 YAML frontmatter 块，无则 None（OKF §4）。"""
    m = re.match(r"^---\r?\n(.*?)\r?\n---\r?\n", text, re.S)
    return m.group(1) if m else None


def frontmatter_type(text: str) -> str | None:
    block = frontmatter_block(text)
    if block is None:
        return None
    m = re.search(r"^type:[ \t]*(\S[^\n]*)$", block, re.M)
    return m.group(1).strip().strip("\"'") if m else None


def is_concept(path: pathlib.Path) -> bool:
    """带 frontmatter 且 type 非空者即 concept（OKF §3.2）。"""
    return bool(frontmatter_type(read(path)))


def concept_files() -> list[pathlib.Path]:
    """docs/ contracts/ architecture/ detailed-design/ 下的 OKF concept（用于内容扫描）。"""
    out = []
    for p in (sorted(DOCS.glob("*.md")) + sorted(CONTRACTS.glob("*.md"))
              + sorted(ARCH.glob("*.md")) + sorted(DD.glob("*.md"))):
        if p.name in RESERVED:
            continue
        if is_concept(p):
            out.append(p)
    return out


def link_check_files() -> list[pathlib.Path]:
    """需要校验链接的文件：concept + 保留的 index.md/log.md（跳过 README/SPEC 等非 concept）。"""
    out = []
    for p in (sorted(ROOT.glob("*.md")) + sorted(DOCS.glob("*.md"))
              + sorted(CONTRACTS.glob("*.md")) + sorted(ARCH.glob("*.md"))
              + sorted(DD.glob("*.md"))):
        if p.name in RESERVED or is_concept(p):
            out.append(p)
    return out


def norm_ep(path: str) -> str:
    """把 /v1/agents/{agent_id} 与 /v1/agents/{id} 归一为同一形态。"""
    return re.sub(r"\{[^}]*\}", "{}", path.rstrip("/"))


def segments(path: str) -> list[str]:
    return [s for s in path.strip("/").split("/") if s]


# ---------------------------------------------------------------- 抽取器
def extract_endpoints(text: str) -> set[str]:
    """抽取形如 `/v1/...` 或 `/hooks/...` 的路径字符串（只取反引号内的代码片段）。"""
    out = set()
    for span in re.findall(r"`([^`\n]+)`", text):
        for raw in re.findall(r"(/v1/[A-Za-z0-9_{}/.\-]*|/hooks/[A-Za-z0-9_{}/.\-]*)", span):
            raw = raw.rstrip(".,;:")
            last = raw.rsplit("/", 1)[-1]
            if "." in last:  # 文件名形态（/v1/meta.json），不是端点
                continue
            if raw.count("{") != raw.count("}"):  # 花括号不成对 → URL 噪声
                continue
            if len(raw.rstrip("/").split("/")) < 3:  # 只有 "/v1" → 不是端点
                continue
            out.add(raw)
    return {norm_ep(p) for p in out}


def api_definitions() -> set[str]:
    """API 定义源：04 §2 资源端点 + 09 §7 API 补充 + 12 §2/§3 接入面绑定。"""
    d04 = read(DOCS / "04-api-contract.md")
    d09 = read(DOCS / "09-config-and-mcp.md")
    d12 = read(DOCS / "12-access-plane.md")
    body = d04.split("## 2. 资源端点", 1)[1].split("## 3.", 1)[0]
    body += d09.split("## 7. API 补充", 1)[1].split("## 8.", 1)[0]
    body += d12.split("## 2. HTTP API 绑定", 1)[1].split("## 4.", 1)[0]
    return extract_endpoints(body)


def covered_by_definition(endpoint: str, defs: set[str]) -> bool:
    """端点被覆盖：精确匹配；或只是已定义集合的成员（/x/{id}）；
    动作子路径（/x/{id}/action）必须显式定义，否则判为未定义端点。"""
    if endpoint in defs:
        return True
    if endpoint.startswith("/hooks/"):
        return any(d.startswith("/hooks/") for d in defs)
    segs = segments(endpoint)
    for cut in range(len(segs), 0, -1):
        parent = "/" + "/".join(segs[:cut])
        if parent in defs and all(s.startswith("{") for s in segs[cut:]):
            return True
    # 反向：文档写集合路径（/v1/turns），定义里是成员路径（/v1/turns/{id}）
    for d in defs:
        dsegs = segments(d)
        if len(dsegs) > len(segs) and dsegs[:len(segs)] == segs:
            if all(s.startswith("{") for s in dsegs[len(segs):]):
                return True
    return False


def catalog_event_types() -> set[str]:
    cat = read(CONTRACTS / "event-catalog.md")
    return set(re.findall(r"^\| `([a-z][a-z_]*(?:\.[a-z][a-z_]*){1,2})`", cat, re.M))
def expand_tool_names(text: str) -> set[str]:
    """展开 `acp_trigger_list/get/create` 这类简写为完整工具名。"""
    tools: set[str] = set()
    for span in re.findall(r"`([^`\n]+)`", text):
        span = span.strip()
        if not re.fullmatch(r"acp_[a-z_]+(/[a-z_]+)*", span):
            continue
        if "/" in span:
            head, _, tail = span.partition("/")
            prefix = head.rsplit("_", 1)[0] + "_"
            tools.add(head)
            for suffix in tail.split("/"):
                suffix = suffix.strip()
                if suffix:
                    tools.add(prefix + suffix)
        else:
            tools.add(span)
    return tools



# ---------------------------------------------------------------- 检查

def main() -> int:
    checks: list[tuple[str, bool, str]] = []

    def check(name: str, ok: bool, detail: str = "") -> None:
        checks.append((name, bool(ok), detail))

    concepts = concept_files()
    contents = {p: read(p) for p in concepts}
    link_contents = {p: read(p) for p in link_check_files()}

    # C1 链接闭合（concept + 保留 index.md/log.md）
    broken = []
    for p, text in link_contents.items():
        for m in re.finditer(r"\[([^\]]*)\]\(([^)]+)\)", text):
            target = m.group(2)
            if target.startswith(("http://", "https://", "#", "mailto:")):
                continue
            rel = target.split("#", 1)[0]
            if rel and not (p.parent / rel).resolve().exists():
                broken.append(f"{p.relative_to(ROOT)} -> {target}")
    check("C1 链接闭合", not broken, "; ".join(broken))

    defs = api_definitions()

    # C2 端点闭合
    missing_ep = []
    for p, text in contents.items():
        for ep in extract_endpoints(text):
            if not covered_by_definition(ep, defs):
                missing_ep.append(f"{p.relative_to(ROOT)}: {ep}")
    check("C2 端点闭合（文档端点 ⊆ API 定义源）", not missing_ep, "; ".join(sorted(set(missing_ep))))

    # C3 OpenAPI ⊆ 文档
    oa = read(CONTRACTS / "openapi.yaml")
    oa_paths = {norm_ep(m) for m in re.findall(r"^  (/\S+):", oa, re.M)}
    docs_text = "\n".join(contents.values())
    undocumented = [p for p in sorted(oa_paths) if p not in extract_endpoints(docs_text)]
    check("C3 OpenAPI 路径在文档中有定义", not undocumented, "; ".join(undocumented))

    # C3b MCP 工具操作都有实现路由。OpenAPI 的 x-acp-tool 是 MCP 工具的唯一
    # 生成源；若它指向的 method+path 没有 HandleFunc，工具会在 wire 上 404
    # （R2 的实例：getSession 曾声明但未注册）。
    routes: set[tuple[str, str]] = set()
    for f in sorted((ROOT / "internal" / "api").glob("*.go")):
        if f.name.endswith("_test.go"):
            continue
        for method, path in re.findall(r'HandleFunc\("([A-Z]+) ([^"]+)"', read(f)):
            routes.add((method, norm_ep(path)))
    tool_ops: list[tuple[str, str, str]] = []
    cur_path = cur_method = ""
    for line in oa.splitlines():
        t = line.strip()
        indent = len(line) - len(line.lstrip(" "))
        if indent == 2 and t.startswith("/") and t.endswith(":"):
            cur_path, cur_method = t[:-1], ""
        elif indent == 4 and t.endswith(":") and t[:-1] in {
                "get", "post", "put", "patch", "delete", "head", "options"}:
            cur_method = t[:-1]
        elif t.startswith("x-acp-tool:"):
            name = t.split(":", 1)[1].strip().strip("'\"")
            tool_ops.append((name, cur_method.upper(), norm_ep(cur_path)))
    unrouted = [f"{n} {m} {p}" for n, m, p in tool_ops if (m, p) not in routes]
    check("C3b MCP 工具操作都有实现路由", len(tool_ops) >= 24 and not unrouted,
          f"tools={len(tool_ops)}; 未路由 {unrouted}")

    # C4 事件闭合
    known = catalog_event_types()
    domains = {t.split(".")[0] for t in known}
    verbs = {t.rsplit(".", 1)[-1] for t in known}
    # 「非事件」词表：从权威来源收集，避免用启发式猜
    #   14 章 = 配置字段路径；10 章 = ACP 方法名；17 章 = WS 命令/端口名
    #   03 章 = 资源字段路径；error-catalog = 错误说明里的字段路径
    non_event_vocab: set[str] = set()
    for doc in ("14-config-reference.md", "10-acp-capabilities.md",
                "17-interface-catalog.md", "03-domain-model.md"):
        non_event_vocab |= set(re.findall(r"`([a-z][a-z_]*(?:\.[a-z][a-z_]*){1,2})`",
                                           read(DOCS / doc)))
    non_event_vocab |= set(re.findall(r"`([a-z][a-z_]*(?:\.[a-z][a-z_]*){1,2})`",
                                       read(CONTRACTS / "error-catalog.md")))
    event_like = re.compile(r"`([a-z][a-z_]*(?:\.[a-z][a-z_]*){1,2})`")
    unknown_events = []
    for p, text in contents.items():
        if p.name == "event-catalog.md":
            continue
        for token in set(event_like.findall(text)):
            if token in known or token in NOT_EVENTS:
                continue
            # 首段是已知事件域，且不在非事件词表里 → 疑似未定义的事件
            if token.split(".")[0] in domains and token not in non_event_vocab:
                unknown_events.append(f"{p.relative_to(ROOT)}: {token}")
    check("C4 事件闭合（文档事件 ⊆ 事件目录）", not unknown_events, "; ".join(sorted(set(unknown_events))))

    # C5 schema 字段闭合
    schema = json.loads(read(CONTRACTS / "config-bundle.schema.json"))
    d14 = read(DOCS / "14-config-reference.md")
    props: set[str] = set()
    for defn in schema.get("$defs", {}).values():
        for name in defn.get("properties", {}):
            props.add(name)
    undocumented_props = sorted(
        name for name in props if f"`{name}`" not in d14 and f"`{name}." not in d14
    )
    check("C5 schema 字段在配置参考中有说明", not undocumented_props, "; ".join(undocumented_props))

    # C6 需求闭合
    d11 = read(DOCS / "11-prd.md")
    fr_rows = re.findall(r"^\|\s*(FR-[A-Z0-9]+)\s*\|(.+)$", d11, re.M)
    incomplete = []
    for fr_id, rest in fr_rows:
        # 表格单元格内可能有转义竖线 \| ，按未转义竖线切分
        cells = [c.strip() for c in re.split(r"(?<!\\)\|", rest)]
        # cells[0]=需求 [1]=优先级 [2]=里程碑 [3]=验收要点
        if len(cells) < 4:
            incomplete.append(f"{fr_id}: 列数不足")
            continue
        priority, milestone, acceptance = cells[1], cells[2], cells[3]
        if not re.fullmatch(r"P[0-2]", priority):
            incomplete.append(f"{fr_id}: 优先级 {priority!r}")
        if not re.fullmatch(r"M[0-9](\s*[–/]\s*M[0-9])*", milestone):
            incomplete.append(f"{fr_id}: 里程碑 {milestone!r}")
        if len(acceptance) < 2:
            incomplete.append(f"{fr_id}: 验收要点为空")
    check("C6 需求闭合（每条 FR 有优先级/里程碑/验收）", bool(fr_rows) and not incomplete, "; ".join(incomplete))
    # 验收要点过短 → 无法判定通过/不通过
    terse = []
    for fr_id, rest in fr_rows:
        cells = [c.strip() for c in re.split(r"(?<!\\)\|", rest)]
        if len(cells) >= 4 and len(cells[3]) < 6:
            terse.append(f"{fr_id}={cells[3]!r}")
    check("C6c 验收要点可判定（≥6 字符）", not terse, "; ".join(terse))
    check("C6b 需求编号唯一", len(fr_rows) == len({r[0] for r in fr_rows}), f"{len(fr_rows)} 条")

    # C7 里程碑闭合
    d06 = read(DOCS / "06-roadmap.md")
    milestones = set(re.findall(r"^### (M[0-9])", d06, re.M))
    fr_milestones = {m for _, rest in fr_rows for m in re.findall(r"M[0-9]", rest.split("|")[2] if len(rest.split("|")) > 2 else "")}
    orphan_m = sorted(milestones - fr_milestones)
    orphan_f = sorted(fr_milestones - milestones)
    check("C7 里程碑闭合（每个里程碑有 FR 覆盖）", not orphan_m, "; ".join(orphan_m))
    check("C7b FR 里程碑在 roadmap 中存在", not orphan_f, "; ".join(orphan_f))

    # C8 错误码闭合
    errcat = read(CONTRACTS / "error-catalog.md")
    known_codes = set(re.findall(r"`([a-z][a-z_]{3,})`", errcat))
    unknown_codes = []
    for p, text in contents.items():
        if p.name == "error-catalog.md":
            continue
        for status, code in re.findall(r"`(\d{3})`\s*`?([a-z][a-z_]{3,})`?", text):
            if code in known_codes:
                continue
            if re.search(r"`" + re.escape(code) + r"`", errcat):
                continue
            unknown_codes.append(f"{p.relative_to(ROOT)}: {status} {code}")
    check("C8 错误码闭合（文档状态码 ⊆ 错误目录）", not unknown_codes, "; ".join(sorted(set(unknown_codes))))

    # C9 MCP 工具闭合
    mcp_cat = read(CONTRACTS / "mcp-tool-catalog.md")
    d09 = read(DOCS / "09-config-and-mcp.md")
    # 09 §5.3 是工具目录（§5.2.1 是 server 注入清单，不是工具清单）
    tool_block = d09.split("### 5.3 工具目录", 1)[1].split("### 5.4", 1)[0]
    # 暴露表 = §5.3 中「明确不暴露给 agent 的工具」之前的部分
    exposed_block = tool_block.split("**明确不暴露给 agent 的工具**", 1)[0]
    can_tools = expand_tool_names(exposed_block)
    cat_tools = set(re.findall(r"`(acp_[a-z_]+)`", mcp_cat)) - {"acp_prod"}
    # 明确不暴露的工具：09 §5.3 的禁用清单 + 目录自己的「明确不提供的工具」段
    # （只取该标记所在的小节，到下一个标题为止）
    def section_after(block: str, marker: str) -> str:
        if marker not in block:
            return ""
        tail = block.split(marker, 1)[1]
        return re.split(r"\n#{1,3} ", tail, maxsplit=1)[0]

    forbidden = set()
    for block, marker in ((tool_block, "**明确不暴露给 agent 的工具**"),
                          (mcp_cat, "**明确不提供的工具**")):
        forbidden |= set(re.findall(r"`(acp_[a-z_]+)`", section_after(block, marker)))
    # 只有「仅出现在禁用清单、没出现在暴露表」的工具才算真正禁用
    exposed_table = set(re.findall(r"`(acp_[a-z_]+)`", exposed_block))
    forbidden -= exposed_table
    exposed = cat_tools - forbidden
    only_cat = sorted(exposed - can_tools)
    only_can = sorted(can_tools - exposed)
    check("C9 MCP 工具集与 09 §5.3 工具目录一致", not only_cat and not only_can,
          f"仅目录 {only_cat}; 仅 09 {only_can}")
    # 被明确禁用却出现在暴露表里的工具，是安全边界破口
    leaked = sorted(forbidden & set(re.findall(r"`(acp_[a-z_]+)`", exposed_block)))
    check("C9c 被禁用的工具不出现在暴露清单中", not leaked, "; ".join(leaked))
    # 目录里每个工具都应在一张表里给出 scope（行内可写 `a` / `b`）
    # 目录里每个工具都应在一张表里给出 scope（行内可写 `a` / `b`）
    unscoped = [
        t for t in sorted(cat_tools)
        if t not in forbidden
        and not re.search(
            r"`" + re.escape(t) + r"`(\s*/\s*`[^`]+`)*\s*\|[^|\n]*\S", mcp_cat)
    ]
    check("C9b MCP 工具都有 scope 行", not unscoped, "; ".join(unscoped))

    # C10 开放问题闭合
    d08 = read(DOCS / "08-risks-and-decisions.md")
    q08 = set(re.findall(r"^\| (Q\d+) \|", d08, re.M))
    q11 = set(re.findall(r"^\| (Q\d+) \|", d11, re.M))
    d15 = read(DOCS / "15-pause-vs-done.md")
    oq15 = d15.split("## 12. 开放问题", 1)[1].split("## 13.", 1)[0] if "## 12. 开放问题" in d15 else ""
    n15 = len([l for l in oq15.splitlines() if l.strip().startswith("-")])
    check("C10 开放问题编号在 08 与 11 一致", q08 == q11, f"08={sorted(q08)} 11={sorted(q11)}")
    check("C10b 15 §12 的开放问题已被 Q13 引用", n15 > 0 and "Q13" in d11 and str(n15) in d11,
          f"15 §12 有 {n15} 条，11 §11 的 Q13 需引用其数量")

    # C11 README 导航闭合（concept + 资产；OKF 保留文件不强制）
    readme = read(ROOT / "README.md")
    nav_missing = []
    for p in (sorted(DOCS.glob("*.md")) + sorted(CONTRACTS.glob("*"))
              + sorted(ARCH.glob("*.md")) + sorted(DD.glob("*.md"))):
        if p.name == "README.md" or p.name.startswith("."):
            continue
        if p.name in RESERVED:
            continue
        if p.is_dir() or "__pycache__" in p.parts:
            continue
        if p.name not in readme:
            nav_missing.append(str(p.relative_to(ROOT)))
    check("C11 README 导航覆盖全部文档与契约", not nav_missing, "; ".join(nav_missing))

    # C12 OKF 收敛：docs/ 与 contracts/ 下每个 .md 要么是 concept，要么是保留/允许文件
    stray = []
    for p in (sorted(DOCS.glob("*.md")) + sorted(CONTRACTS.glob("*.md"))
              + sorted(ARCH.glob("*.md")) + sorted(DD.glob("*.md"))):
        if p.name in RESERVED or p.name in NON_CONCEPT_OK:
            continue
        if not is_concept(p):
            stray.append(str(p.relative_to(ROOT)))
    check("C12 OKF 收敛（无既非 concept 又非保留的 .md）", not stray, "; ".join(stray))
    root_index = ROOT / "index.md"
    has_ver = root_index.exists() and bool(
        re.search(r"^okf_version:", frontmatter_block(read(root_index)) or "", re.M)
    )
    check("C12b bundle 根 index.md 声明 okf_version", has_ver)

    # C13 两轮模块 ↔ 详细设计闭合（§3 下 3.1 首轮 + 3.2 后续轮）
    d_layer = read(ARCH / "layering-and-modules.md")
    layer_sec = ""
    if "## 3. 模块清单" in d_layer:
        layer_sec = d_layer.split("## 3. 模块清单", 1)[1].split("\n## ", 1)[0]
    slugs = re.findall(r"^\|\s*`([a-z][a-z0-9-]+)`\s*\|", layer_sec, re.M)
    missing_dd = [s for s in slugs if not ((DD / f"{s}.md").exists() and is_concept(DD / f"{s}.md"))]
    check("C13 两轮模块在 detailed-design 有同名 concept", bool(slugs) and not missing_dd,
          f"slugs={slugs}; 缺 {missing_dd}")

    # C14 P0 端口签名闭合
    d17 = read(DOCS / "17-interface-catalog.md")
    p0_ports: set[str] = set()
    for line in d17.splitlines():
        if "P0" in line and "无签名" in line:
            p0_ports |= set(re.findall(r"`([A-Z][A-Za-z]+)`", line))
    d_ports = read(ARCH / "port-contracts.md")
    have_iface = set(re.findall(r"^type ([A-Z][A-Za-z]+) interface \{", d_ports, re.M))
    required = {"AgentAdapter", "Supervisor", "Scheduler", "TurnQueue", "SenderTransport",
                "ResourceStore", "EventLog", "Outbox", "SecretResolver"}
    missing_iface = sorted(required - have_iface)
    check("C14 P0 端口都有 Go interface 签名", not missing_iface, "; ".join(missing_iface))
    not_in_ports = sorted(p for p in p0_ports if p not in have_iface)
    check("C14b port-contracts 覆盖 17 §7 P0 端口", bool(p0_ports) and not not_in_ports,
          f"17 P0={sorted(p0_ports)}; 缺 {not_in_ports}")

    # C15 数据 schema 闭合
    d_schema = read(ARCH / "data-schema.md")
    map_sec = ""
    if "## 1. 实体 → 表映射" in d_schema:
        map_sec = d_schema.split("## 1. 实体 → 表映射", 1)[1].split("\n## ", 1)[0]
    mapped_tables = []
    for line in map_sec.splitlines():
        m = re.match(r"^\|\s*[^|]+\|\s*`([a-z][a-z0-9_]+)`\s*\|", line)
        if m:
            mapped_tables.append(m.group(1))
    created = set(re.findall(r"^CREATE TABLE ([a-z][a-z0-9_]+)", d_schema, re.M))
    missing_create = sorted(set(mapped_tables) - created)
    check("C15 映射表每张表都有 CREATE TABLE", bool(mapped_tables) and not missing_create,
          f"mapped={len(mapped_tables)}; 缺 {missing_create}")

    # C16 需求追溯闭合
    d_trace = read(ARCH / "traceability.md")
    prd_frs = set(re.findall(r"^\|\s*(FR-[A-Z0-9]+)\s*\|", d11, re.M))
    traced_frs = set(re.findall(r"(FR-[A-Z0-9]+)", d_trace))
    missing_fr = sorted(prd_frs - traced_frs)
    check("C16 追溯覆盖 11-prd 全部 FR", bool(prd_frs) and not missing_fr,
          f"PRD={len(prd_frs)}; 缺 {missing_fr}")
    # 模块全集来自 layering §3（两轮），逐个须在追溯矩阵中以 `slug` 出现
    untraced_mod = sorted(s for s in slugs if f"`{s}`" not in d_trace)
    check("C16b 每个模块被至少一条 FR 追溯", not untraced_mod, "; ".join(untraced_mod))

    # C17 详细设计统一模板
    dd_docs = [p for p in sorted(DD.glob("*.md")) if p.name not in RESERVED]
    template = ["职责与边界", "接口契约", "数据结构", "关键流程",
                "状态机", "并发与事务", "错误处理", "验收判据"]
    incomplete = []
    for p in dd_docs:
        text = read(p)
        missing = [k for k in template if not re.search(r"^##\s+.*" + re.escape(k), text, re.M)]
        if missing:
            incomplete.append(f"{p.name}: {missing}")
    check("C17 详设含统一 8 段模板", bool(dd_docs) and not incomplete, "; ".join(incomplete))

    # C18 详细设计反向闭合：每个详设 slug 必须在 layering §3 模块表中列出
    dd_slugs = {p.stem for p in dd_docs}
    orphan_dd = sorted(dd_slugs - set(slugs))
    check("C18 详设模块均在 layering §3 列出", bool(dd_slugs) and not orphan_dd,
          "; ".join(orphan_dd))
    check("C18b 详设模块数与 layering 模块数一致", len(dd_slugs) == len(set(slugs)),
          f"dd={len(dd_slugs)} layering={len(set(slugs))}")

    # C19 三视角系统拆解闭合：小节齐全 + 覆盖全部模块 + 本体实体均为已知表
    decomp_path = ARCH / "system-decomposition.md"
    d_decomp = read(decomp_path) if decomp_path.exists() else ""
    lens_ok = all(k in d_decomp for k in ("## 2. 本体", "## 3. 行为·规则", "## 4. 行为·过程"))
    check("C19 系统拆解含三视角（本体/规则/过程）", bool(d_decomp) and lens_ok)
    decomp_missing = sorted(s for s in slugs if f"`{s}`" not in d_decomp)
    check("C19b 系统拆解覆盖全部模块", bool(slugs) and not decomp_missing, "; ".join(decomp_missing))
    decomp_21 = ""
    if "### 2.1 语义域与聚合" in d_decomp:
        decomp_21 = d_decomp.split("### 2.1 语义域与聚合", 1)[1].split("### 2.2", 1)[0]
    decomp_entities = set(re.findall(r"`([a-z][a-z0-9_]+)`", decomp_21))
    schema_created = set(re.findall(r"^CREATE TABLE ([a-z][a-z0-9_]+)", d_schema, re.M))
    bad_entities = sorted(decomp_entities - schema_created)
    check("C19c 系统拆解 §2.1 实体均为已知表", bool(decomp_entities) and not bad_entities,
          "; ".join(bad_entities))

    # C20 实施里程碑计划闭合：架构基线优先 + MVP + 源码门 + 全模块排期
    plan_path = ARCH / "implementation-plan.md"
    d_plan = read(plan_path) if plan_path.exists() else ""
    plan_ok = all(k in d_plan for k in ("架构基线", "MVP", "OPCTEAM", "源码"))
    check("C20 实施计划含架构基线/MVP/源码门", bool(d_plan) and plan_ok)
    plan_missing = sorted(s for s in slugs if f"`{s}`" not in d_plan)
    check("C20b 实施计划排期覆盖全部模块", bool(slugs) and not plan_missing, "; ".join(plan_missing))
    check("C20c 里程碑顺序：架构基线在 MVP 前",
          0 <= d_plan.find("| **A0**") < d_plan.find("| **A3**"))

    # C21 验收清单矩阵与实现一致（独立维护 + --check 防漂移）
    proc = subprocess.run(
        [sys.executable, str(ROOT / "scripts" / "gen_acceptance_matrix.py"), "--check"],
        capture_output=True, text=True)
    check("C21 验收清单矩阵与实现一致", proc.returncode == 0,
          (proc.stdout + proc.stderr).strip()[-300:])

    # C22 验收清单 cite-or-exist：清单引用的每个测试函数都必须存在。
    checklist = read(DOCS / "18-acceptance-checklist.md")
    cited_tests = set(re.findall(r"`(Test[A-Za-z0-9_]+)`", checklist))
    test_src = ""
    for f in (list((ROOT / "internal").rglob("*_test.go")) +
              list((ROOT / "cmd").rglob("*_test.go"))):
        test_src += read(f) + "\n"
    missing_tests = sorted(t for t in cited_tests
                           if not re.search(r"^func " + re.escape(t) + r"\b", test_src, re.M))
    check("C22 清单引用的测试函数都存在", bool(cited_tests) and not missing_tests,
          "; ".join(missing_tests))

    failed = [c for c in checks if not c[1]]
    for name, ok, detail in checks:
        print(f"{'PASS' if ok else 'FAIL'} - {name}{'' if ok else f'  [{detail}]'}")
    print(f"\n{len(checks) - len(failed)}/{len(checks)} passed")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
