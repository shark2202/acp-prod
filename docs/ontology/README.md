# 产品本体（onto 结构化存储 + SVG）

YAML 是唯一事实源，`.onto` 与 SVG 都是生成物。

```
modeling/ontology/static/{classes,relations,invariants,surfaces}.yaml
modeling/ontology/process/{processes,state-machines}.yaml
        │
        ├─ python3 modeling/build.py      → modeling/dist/{ontology.json,index.html}   （既有）
        └─ python3 modeling/onto_export.py → docs/ontology/*.onto + SVG                 （本目录）
```

## 产物

| 文件 | 视图 | 规模 |
| --- | --- | --- |
| `acp.onto` | 全量模型：44 类型 / 324 实体 / 375 关系（查询与校验的事实源） | 73 KB |
| `acp.svg` | 全量 **schema** 视图（类型+字段+关系） | 411 节点 / 372 边，82,707×532 |
| `acp.instances.svg` | 全量 **instance** 视图（324 个实体及其边） | 324 节点 / 375 边，30,466×2,454 |
| `layers/<layer>.onto` + `.svg` | 按 YAML 的 `layer` 分层的静态本体（跨层关系带外部引用桩） | 10 层，2–6 类/层 |
| `process.onto` + `process.svg` | 过程本体：17 个过程 → 步骤 → 事件 | 204 实体 / 293 关系 |
| `states.onto` + `states.svg` | 状态机：16 个机器 → 状态 → 迁移 | 98 实体 / 82 关系 |
| `index.html` | 一页嵌入全部 SVG（可滚动/缩放），生成物 | 14 张图 |

## 命名规则：实体全中文

| 模型元素 | 语言 | 例子 |
| --- | --- | --- |
| 类型（实体） | 中文，取自 YAML 的 `classes[].name` | `工作区`、`常驻会话`、`监督策略` |
| 关系 | 中文动词（46 个英文 label 的词典） | `relation 拥有: 工作区 -> 环境` |
| 枚举类型 | 中文类名 + 中文属性名词 | `enum 工作区计费计划 { FREE, PRO, ENTERPRISE }` |
| 实体 id | 中文前缀 + 稳定编号 | `不变量K1`、`过程PSESSION`、`步骤PSESSIONS1`、`状态SMSESSIONidle` |
| 过程 / 状态机 | 中文类型名 | `过程`、`步骤`、`事件定义`、`状态机`、`状态`、`迁移` |
| 类属性名 | **保留 API 契约字段名** | `workspace_id`、`created_at`、`status` |

两条硬规则：

1. 属性名不翻译：它们是契约字段，翻译后无法和 `docs/04-api-contract.md` 对账；枚举值同理
   （`FREE/PRO/ENTERPRISE` 对应 API 的 `free/pro/enterprise`）。
2. 与产品类撞名时过程侧类型加「定义」后缀：YAML 里已有 `事件` 类，过程本体的事件类型因此叫
   `事件定义`（否则两个 `type 事件` 会互相覆盖，`onto validate` 会报字段缺失）。

## 映射规则（`modeling/onto_export.py`）

| YAML | onto |
| --- | --- |
| `classes[].id` + `classes[].name` | `type <中文名> {`（英文 id 写在类型上方的注释里便于对账） |
| `classes[].attributes[]`（string/int/decimal/bool/object/array<...>） | `string/int/decimal/bool/json/list<...>` |
| `attributes[].type: enum` + `enum: [...]` | `enum <中文类名><中文属性名> { ... }` |
| `attributes[].required` | `!` / `?` |
| `attributes[].name: id` | `@key` |
| `relations[].label` | 中文关系名（`REL_ZH` 词典） |
| `relations[].cardinality` `1:N` / `1:0..1` / `1:1` / `N:1` / `N:M` | `src`（源端实例数）/ `dst`（目标端实例数） |
| `processes[].steps[]` + `next` | `过程 → 步骤 → 事件定义`，关系 `包含步骤` / `后续` / `发出事件` |
| `state-machines[].states/transitions` | `状态机 → 状态`，`迁移` 的 `目标` 指向状态 |
| `invariants[]` | `不变量` 实体（`陈述` / `适用范围` / `关联需求` 可查询） |

保留字（`type`、`state` 等）作字段名时加 `_` 后缀；`Event` 与产品类 `Event` 冲突，过程侧类型统一加 `P` 前缀。

## ER 图与 BPMN 流程图

由 `modeling/diagram_export.py` 从同一份 YAML 生成，不引入新的绘图依赖（纯 SVG，无 graphviz/mermaid-cli）：

| 产物 | 内容 |
| --- | --- |
| `er/er.svg` | ER 图：37 个实体（含全部属性，`PK` 高亮）、60 条关系的基数与动词，2,340×2,420 |
| `er/er.mmd` | Mermaid `erDiagram`，GitHub/GitLab 可直接渲染 |
| `bpmn/<id>.bpmn` | BPMN 2.0 XML（池 + 泳道 `laneSet` + task + `exclusiveGateway` 失败分支 + `sequenceFlow`），可导入 bpmn.io / Camunda |
| `bpmn/<id>.svg` | 同一流程的泳道视图：Start 圆点、任务框、失败菱形与文字、按 `next` 连的箭头（含跨泳道折线） |
| `bpmn/index.md` | 17 个流程的 Mermaid flowchart 索引 |
| `diagrams.html` | 一页放 ER 图 + 全部 BPMN 链接 |

生成时自检：每份 BPMN 必须是良构 XML，且每条 `sequenceFlow` 的 `sourceRef`/`targetRef` 都能找到对应 id
（改坏了会直接断言失败，实测把 `targetRef="Task_` 改成 `targetRef="Nope_` 会报 `Flow_P-SESSION_start.targetRef` 悬空）。

限度：BPMN 的 `on_failure` 用「排他网关 + 结束事件」表达，没有画补偿事件/消息流；`trigger` 只写在
`<startEvent>` 名称与流程标题里，没有建模成消息流（消息流属于跨池协作，本模型里没有第二个池）。

## 命令

```bash
make ontology         # 重新生成 .onto + 全部 SVG（需要 onto 二进制，缺失时 SKIP）
make diagrams         # 重新生成 ER 图 + BPMN（不依赖 onto 二进制）
make ontology-check   # 生成物是否落后于 YAML + 模型是否合法（缺 onto 时只做前半段）
onto query 'Workspace -> Environment' docs/ontology/acp.onto
onto query 'PProcess -> PStep -> PEvent' docs/ontology/process.onto
```

## 已知限制（实测，不是猜测）

- **布局不换行**：`onto render` 每层排成一行，节点一多就成横向长条——`session.svg` 17,049px、
  `states.svg` 21,470px、`process.svg` 11,254px。浏览器里可缩放阅读，但**不能"一眼看完"**。
  全量模型出图宽达 82,707px（`acp.svg`）；已有图，但请用 `index.html` 滚动查看，不要指望一屏看完。
- **不变量是散文**：22 条 `invariants.yaml` 的 `statement` 无法转成 onto 约束
  （`require/unique/range/acyclic/...` 都表达不了"跨租户查询一律 404"），因此保留为实体，
  机器可查到、但不会在提交时被自动检查。
- **步骤图允许环**：`processes.yaml` 的 `next` 里有重试分支（`S6→S7→S8→S6`、`T5→T6→T5`），
  所以不声明 `acyclic follows`——第一版加了这条约束，`onto validate` 立刻报 `ONTO-CYCLE-001`，
  这是设计而不是缺陷。
- **surfaces.yaml** 未映射：12 个对外面（API 面）不属于类型/过程，留在 `modeling/dist` 里。
