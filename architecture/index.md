# 架构设计（architecture/）

本目录把产品/需求层（`docs/`、`contracts/`）**下推为可实现的架构设计**：规范化运行时端口、持久化 DDL、模块分解、依赖规则与 FR 追溯。产品层回答「做什么、怎么验收」；本目录回答「用什么接口、存成什么表、模块怎么切」。

每个文档都是 OKF concept（带 YAML frontmatter）。阅读顺序建议：先 [layering-and-modules.md](layering-and-modules.md)（模块与依赖），再 [port-contracts.md](port-contracts.md)（端口签名），再 [data-schema.md](data-schema.md)（DDL），最后 [traceability.md](traceability.md)（FR 追溯）。逐模块内部算法见 [../detailed-design/](../detailed-design/)。

## 内容

- [layering-and-modules.md](layering-and-modules.md) — 分层、模块分解、依赖规则、所有权与运行拓扑；列出两轮 20 个模块（首轮 9 + 后续 11）。
- [port-contracts.md](port-contracts.md) — 规范化 Go 端口签名（收敛 [17 §4](../docs/17-interface-catalog.md) 建议签名，含全部 P0、横切与机制/基础设施端口）。
- [data-schema.md](data-schema.md) — SQLite（WAL）DDL：表、列、索引、租约列、迁移；映射 [03 §1](../docs/03-domain-model.md) 资源实体。
- [traceability.md](traceability.md) — `FR → 模块 → 端口 → 表/契约` 追溯矩阵，覆盖 [11-prd](../docs/11-prd.md) 全部 FR。
- [system-decomposition.md](system-decomposition.md) — 三视角拆解：本体（概念/关系/类型）、行为·规则（不变量/守卫/决策/权限）、行为·过程（事件/状态/流程/参与者）。
- [implementation-plan.md](implementation-plan.md) — 实施里程碑：先过架构基线（A0），再交付 MVP（A1–A3），后做机制补全与 GA；含模块排期与源码门。

## 相关

- 产品/需求：[../docs/11-prd.md](../docs/11-prd.md)、[../docs/03-domain-model.md](../docs/03-domain-model.md)
- 行为模型：[../docs/02-architecture.md](../docs/02-architecture.md)、[../docs/13-cfg-dfg.md](../docs/13-cfg-dfg.md)
- 接口目录：[../docs/17-interface-catalog.md](../docs/17-interface-catalog.md)
- 详细设计：[../detailed-design/index.md](../detailed-design/index.md)
