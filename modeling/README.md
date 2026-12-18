# ACP Prod 需求本体论（Requirements Ontology）

把当前产品需求整理成**两层可计算模型**：

- **静态结构（本体论）**：产品里有哪些资源、资源之间如何关联、哪些约束永远成立、从哪些接入面读写。
- **动态行为（过程本体论）**：一条业务链如何开始、经过哪些参与者与步骤、产生哪些事件、在哪些点上失败、资源状态如何合法迁移。

同一份 YAML 源生成两个确定性消费产物，另附两份结构契约：

| 产物 | 面向 | 用途 |
| --- | --- | --- |
| [`dist/ontology.json`](dist/ontology.json) | **agent / 程序** | 规范化、稳定 ID、可被检索与引用的全量模型 |
| [`dist/ontology.export.schema.json`](dist/ontology.export.schema.json) | **agent / 校验器** | 导出 JSON 的结构契约（JSON Schema 2020-12） |
| [`dist/index.html`](dist/index.html) | **人类** | 单文件可视化：关系图、过程时间线、状态机图、事件表、FR 覆盖 |
| [`dist/ontology.schema.json`](dist/ontology.schema.json) | **agent / 编辑器** | 源 YAML 的结构契约（JSON Schema 2020-12） |

> 这是对 `docs/` 与 `contracts/` 的**概念层抽取**，不是第二套契约，也不替代 OpenAPI / config schema / 事件目录。字段级事实仍以原文为准；本模型负责让 agent 一眼拿到结构与流程，让人一眼看到全貌。
>
> **设计切片**：`Playbook*` 相关类/过程/状态机是 2026-12-06 的设计提案，`requirements: []`，未实现、未计入 FR；详见 [§7](#7-当前数字2026-12-06) 与 [Playbook 调研](../docs/reports/playbook-python-mcp-research-20261206.md)。

## 1. 目录

```text
modeling/
├── ontology/
│   ├── meta.schema.json            # 源 YAML 的 JSON Schema
│   ├── static/
│   │   ├── classes.yaml            # 37 个资源类（字段、约束、FR）
│   │   ├── relations.yaml          # 60 条关系（from/to/基数/语义）
│   │   ├── invariants.yaml         # 22 条跨类不变量（K* / M*）
│   │   └── surfaces.yaml           # 12 个接入面与协议边界
│   └── process/
│       ├── processes.yaml          # 17 条运行时过程 / 120 个步骤 / 调用关系
│       └── state-machines.yaml     # 16 台状态机 / 82 状态 / 123 转换
├── build.py                        # 校验 + 生成 + --check
├── dist/                           # 生成物（不要手改）
│   ├── ontology.json
│   ├── ontology.export.schema.json
│   ├── ontology.schema.json
│   └── index.html
└── README.md
```

## 2. 给 agent：怎么读

### 2.1 顶层结构

`dist/ontology.json`（`schema: acp-prod-ontology/v1`）：

| 键 | 内容 |
| --- | --- |
| `product` | 产品主张与北极星 |
| `source` | 源文件列表、`model_sha256`、meta schema 路径 |
| `stats` | 计数（类/关系/过程/状态机/事件/FR 覆盖） |
| `layers` | 10 个分层的 id / 中文名 / 颜色 |
| `classes[]` | 资源类：`id`、`name`、`layer`、`kind`、`doc`、`summary`、`attributes[]`、`constraints[]`、`requirements[]` |
| `relations[]` | `id`、`from`、`to`、`cardinality`、`kind`、`label`、`description`、`requirements[]` |
| `invariants[]` | `id`（K1–K11 / M1–M7）、`statement`、`scope[]`、`doc`、`requirements[]` |
| `surfaces[]` | 接入面：`path`、`direction`、`auth[]`、`description`、`requirements[]` |
| `processes[]` | 过程：`goal`、`actors[]`、`calls[]`（调用的子过程）、`trigger`、`preconditions[]`、`steps[]`、`outcomes`、`state_machines[]`、`requirements[]` |
| `state_machines[]` | 状态机：`subject`、`field`、`initial`、`states[]`、`transitions[]`、`requirements[]` |
| `events[]` | 76 个事件类型（从 `contracts/event-catalog.md` 解析） |
| `requirements[]` | 116 条 FR 的原文摘要 + `model_refs[]`（哪些本体元素追溯它） |
| `elements[]` | 所有可引用元素的 id/kind/name 索引 |
| `coverage` | `total` / `mapped` / `unmapped` |

### 2.2 查询示例

```bash
# 某类有哪些字段、被哪些 FR 追溯
python3 - <<'PY'
import json
d = json.load(open("modeling/dist/ontology.json"))
c = next(x for x in d["classes"] if x["id"] == "AgentSession")
print(c["summary"])
for a in c["attributes"]:
    print(a["name"], a["type"], "required" if a["required"] else "")
print(c["requirements"])
PY

# 某条 FR 在模型里的全部落点
python3 - <<'PY'
import json
d = json.load(open("modeling/dist/ontology.json"))
r = next(x for x in d["requirements"] if x["id"] == "FR-SEN18")
print(r["statement"])
print(r["model_refs"])
PY

# 某过程每一步谁做、发什么事件、失败走哪
python3 - <<'PY'
import json
d = json.load(open("modeling/dist/ontology.json"))
p = next(x for x in d["processes"] if x["id"] == "P-WEBHOOK")
for s in p["steps"]:
    print(s["id"], s["actor"], "->", s.get("emits", []))
PY
```

### 2.3 ID 约定

- 类：`PascalCase`（`AgentSession`）
- 关系：`R-<语义>`（`R-SESSION-TURN`）
- 过程：`P-<语义>`（`P-WEBHOOK`）
- 状态机：`SM-<资源>`（`SM-MESSAGE`）
- 接入面：`S-<协议>`（`S-MCP`）
- 不变量：`K<n>`（领域）/ `M<n>`（机制）
- 需求：`FR-<域><n>`，与 `docs/11-prd.md`、`acceptance/requirements.py` 同源

`source.model_sha256` 可用来判断模型是否被重生成；`build.py --check` 会同时校验源模型与 `dist/` 是否漂移。

## 3. 给人类：怎么看

直接打开：

```text
/Users/mac/hive/acp_prod/modeling/dist/index.html
```

六个视图：

1. **概览**：产品主张、统计、分层图例、前 6 条不变量、机器入口。
2. **静态结构**：5×2 分层关系图。滚轮缩放、拖拽平移、`1:1` 可读比例、`适应` 全图；点击节点在右侧看字段/约束/关系/FR；搜索支持类名、字段名、FR；`收起详情` 可把画布让给图。
3. **过程本体**：左侧按核心/机制/控制面/运维分组，右侧是参与者、触发、前置条件、编号步骤时间线、事件标签、红色失败分支、状态机跳转与 FR。
4. **状态机**：16 台状态机的 SVG 图 + 转换表；终态虚线，事件标签悬停显示。
5. **事件**：76 个事件类型，按事件名/语义/字段过滤。
6. **需求覆盖**：116 条 FR 全部有本体追溯（0 悬空），按域统计，逐条展示映射元素。

## 4. 建模口径

### 4.1 静态本体

- 资源类只收**有独立生命周期或独立标识**的概念；字段留在 `attributes`，不把字段升格为类。
- 关系只画**直接关系**；基数写作 `from:to`（`1:N` 表示一个 from 对应多个 to）。
- 不变量分两层：`K*` 来自领域模型 §10，`M*` 来自机制共同不变量 05 §0；两者都是跨流程硬约束。
- `surfaces` 把「接入面」也当作一等公民：同一资源可经文件/API/MCP/CLI/WS 写，但必须收敛到同一 generation 与审计。

### 4.2 过程本体

每个过程回答 6 件事：

1. **目标**：这段行为解决什么。
2. **参与者**：哪些组件/角色在同一过程里交接。
3. **触发**：API、事件、定时、入站、人工或系统。
4. **步骤**：编号、动作、输入、发出的事件、下一步。
5. **失败分支**：条件 → 动作 → 事件；失败不是备注，是模型的一等部分。
6. **关联状态机**：步骤落到哪台状态机的哪条合法边上。
7. **调用关系**：`calls[]` 声明本过程调用的子过程（如 `P-WEBHOOK → P-TURN`），构建器校验目标存在且不能自调用；HTML 里可直接跳转。

状态机只列**合法边**；未列出的转换即非法。`[*]` 表示创建入口；`terminal: true` 的终态不得有出边（构建器会拒绝）。

### 4.3 需求追溯

`requirements[]` 来自独立验收工程的 `acceptance/requirements.py`（116 条 FR，PRD + traceability 双源校验）。构建器做双向检查：

- 本体里引用的 FR 必须存在于注册表；
- 注册表里的每条 FR 必须至少被一个本体元素引用；否则构建失败并列出悬空 FR。

因此本模型可以直接回答：「这条 FR 落在哪些类/关系/过程/状态机上」以及「这个类为什么存在」。

## 5. 生成与校验

```bash
# 生成 / 更新 dist
make model
# 或
python3 modeling/build.py --write

# 防漂移：源模型非法、事件/FR 悬空、dist 过期都会非零退出
make model-check
# 或
python3 modeling/build.py --check
```

构建门禁（全部在 `build.py` 内，失败即 fail closed）：

1. **JSON Schema**：六个 YAML 文档符合 `meta.schema.json`。
2. **ID 与引用**：类/关系/过程/状态机/接入面 id 唯一；关系端点存在；状态机 `subject` 存在；步骤 `next` 存在。
3. **结构完整性**：每个类至少参与一条关系；每个声明状态从入口可达；终态无出边。
4. **事件**：过程步骤/失败分支/状态转换引用的每个事件都出现在 `contracts/event-catalog.md`。
5. **文档引用**：每个 `docs/*.md` 引用都真实存在。
6. **FR 覆盖**：116/116，无悬空、无未知 FR。
7. **确定性**：无时间戳；同一源生成字节级相同的 JSON/HTML；`--check` 比对四个产物。

## 6. 编辑规则

1. **只改 YAML 源**，不改 `dist/`；改完跑 `make model`。
2. 新增资源类时，必须同时：加关系（否则「类未参与任何关系」失败）、加 FR（否则覆盖检查失败）、必要时加状态机与过程步骤。
3. 新增事件名时，先在 `contracts/event-catalog.md` 登记；否则构建失败。
4. 状态机终态不要有出边；需要「事后处理」就用非终态（如 `expired → resolved`）。
5. 过程步骤保持单一动作、单一参与者；跨参与者交接用 `next`，不要在一个步骤里写两个角色。
6. `id` 一旦被引用就视为稳定；重命名要同步所有 `from/to/subject/state_machines/model_refs` 引用。
7. **设计切片例外**：`Playbook*` 是 2026-12-06 的过程本体设计提案，暂未进入 PRD/FR 注册表，故其 `requirements: []`。它不计入已交付 FR，也不得被当作已实现能力；进入实现前必须先补 `docs/11-prd.md`、`architecture/traceability.md`、验收用例与 FR 追溯。

## 7. 当前数字（2026-12-06）

```text
37 classes / 60 relations / 22 invariants / 12 surfaces
17 processes / 120 steps / 23 process calls
16 state machines / 82 states / 123 transitions
76 events
FR 116/116 mapped, 0 unmapped
```

> **Playbook design slice（2026-12-06）**：新增 4 个类、8 条关系、4 条不变量、2 条过程、2 台状态机，作为“用已配置 Agent 编排 AgentSession”的过程本体设计提案。它们暂未进入 `docs/11-prd.md` / `acceptance/requirements.py`，因此 `requirements: []`，**不计入已交付 FR，也不代表当前产品已实现**。进入实现前必须先补 FR 与验收；`P-PLAYBOOK*` 在 HTML 中会显示为无 FR 的设计切片。

## 8. 边界与后续

- **不是**新的 API/配置契约：OpenAPI、config schema、event catalog 仍是字段级真相；本模型只做概念层与追溯。
- **不是**可执行 BPMN：过程步骤是需求级行为描述，不生成代码、不调度任务。
- **不是**数据库设计：关系基数表达业务约束，不替代 DDL/ERD。
- **不是** OWL/RDF 推理系统：当前是可校验的属性图 + 状态机；若需要 SPARQL/OWL 推理，可从 `ontology.json` 机械转换为 RDF 三元组（后续可选）。
- 可选的后续：把 `requirements[].model_refs` 与 `acceptance/reports/latest.json` 的通过状态做只读叠加（当前刻意不耦合，避免验收状态漂移污染本体）；或把 `make model-check` 接入 `scripts/release_gate.sh` 作为第 11 步。

## 9. 源文档

- 产品主张：`docs/00-product-brief.md`
- 领域模型：`docs/03-domain-model.md`
- 机制与状态：`docs/05-mechanisms.md`、`docs/15-pause-vs-done.md`
- 架构与热更新：`docs/02-architecture.md`
- PRD / FR：`docs/11-prd.md`
- 事件目录：`contracts/event-catalog.md`
- 验收 FR 注册表：`acceptance/requirements.py`
