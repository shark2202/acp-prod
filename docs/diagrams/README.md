# 架构图索引

全部图为**文本源 + 渲染产物**：Mermaid 存 `.md`（GitHub/GitLab 直接渲染）、可栅格化的存 `.svg`。

| 图 | 文件 | 数据源 | 规模 |
|---|---|---|---|
| C4 L1 上下文 / L2 容器 / L3 组件 | `c4.md` | 17 模块 + 12 对外面 + `02-architecture.md` | 3 张 |
| ER 图 | `../ontology/er/er.svg` · `er.mmd` | `static/classes.yaml` + `relations.yaml` | 37 实体 / 60 关系 |
| 流程图（BPMN 2.0） | `../ontology/bpmn/<P-*>.bpmn` · `.svg` | `process/processes.yaml` | 17 个过程 |
| 序列图 | `sequences.md` | `processes.yaml` 的 `steps[].actor/next` | 5 条关键路径 |
| 状态图 | `states.md` | `process/state-machines.yaml` | 16 个状态机 |
| 本体 schema / 实例图 | `../ontology/schema.svg`（→ `acp.svg`/`layers/*.svg`）· `acp.instances.svg` | `docs/ontology/*.onto` | 见 `docs/ontology/README.md` |

## 重新生成

```bash
python3 modeling/arch_diagrams.py      # c4.md / sequences.md / states.md
python3 modeling/diagram_export.py     # er.svg / bpmn/*.svg / bpmn/index.md
make ontology                          # onto 模型 + onto SVG（需要 onto 二进制）
```
