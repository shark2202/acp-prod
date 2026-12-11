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

## 映射规则（`modeling/onto_export.py`）

| YAML | onto |
| --- | --- |
| `classes[].attributes[]`（string/int/decimal/bool/object/array<...>） | `string/int/decimal/bool/json/list<...>` |
| `attributes[].type: enum` + `enum: [...]` | `enum <Class><Attr> { ... }` |
| `attributes[].required` | `!` / `?` |
| `attributes[].name: id` | `@key` |
| `relations[].cardinality` `1:N` / `1:0..1` / `1:1` / `N:1` / `N:M` | `src`（源端实例数）/ `dst`（目标端实例数） |
| `processes[].steps[]` + `next` | `PProcess → PStep → PEvent`，`follows`、`emits` |
| `state-machines[].states/transitions` | `PStateMachine → PState`，`PTransition → PState` |
| `invariants[]` | `PInvariant` 实体（`statement`/`scope`/`requirements` 可查询） |

保留字（`type`、`state` 等）作字段名时加 `_` 后缀；`Event` 与产品类 `Event` 冲突，过程侧类型统一加 `P` 前缀。

## 命令

```bash
make ontology         # 重新生成 .onto + 全部 SVG（需要 onto 二进制，缺失时 SKIP）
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
