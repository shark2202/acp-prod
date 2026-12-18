# 目录与文档维护规范

先查 [文档索引](index.md)。判断某项能力能否使用时，先看对应版本的契约、实现和验收结果。目标、设计检查和历史报告不能证明已交付。

## 按问题选目录

| 要回答的问题 | 维护位置 | 变更规则 |
| --- | --- | --- |
| 为什么做、怎样验收 | [产品简报](00-product-brief.md)、[PRD](11-prd.md) | 区分 v1 FR 与拟议的 AU、FL、API。质量、时限达标后比较单位成果成本 |
| 怎么用 / 怎么接 GenUI | [features/genui/user-guide.md](../features/genui/user-guide.md) | 安装、启动 TUI 与 WebUI、第三方适配器接入 |
| 正在评审什么 | [features](../features/README.md) | 每个专题一个目录。标明状态、边界、权威需求与验收方法。草案不得作为可调用接口 |
| 现行接口如何使用 | [API 规范](04-api-contract.md)、[MCP](09-config-and-mcp.md)、[契约](../contracts/index.md) | 发布前同步操作、权限、错误、事件、实现与测试。不能只把草案加入现行契约来消除报错 |
| 谁负责实现 | [架构](../architecture/index.md)、[详细设计](../detailed-design/index.md)、[Go 端口](../internal/ports/ports.go) | architecture 记录模块边界与需求追踪，detailed-design 记录模块内部行为。代码签名以对应版本源码为准 |
| 哪些决定仍生效 | [ADR](adr/)、[风险与决定](08-risks-and-decisions.md) | 决定变更注明替代关系。保留历史依据 |
| 对外契约变更有哪些 | [CHANGELOG](CHANGELOG.md) | 破坏性变更标注变更内容、影响、兼容策略（不双写）与迁移方式 |
| 哪些只是当时的证据 | [arch](../arch/)、[报告](reports/)、[状态](../STATUS.md)、[交接](../handoff.md) | arch 存放历史评审及往来。报告保留基线、时间、授权与结论。不得用旧报告代替本次发布验证 |
| 哪些文件由工具生成 | [模型](../modeling/README.md)、[图表](ontology/README.md)、[验收](../acceptance/README.md) | 改源或生成器后重建。检查差异，禁止手改生成段、覆盖历史证据 |

## 提交前检查

1. 新专题先更新 features 索引和相关 PRD 引用。现行主文档使用 docs 下唯一的两位编号。同步根 README、知识库索引和 docs 索引。不要重复占用编号。
2. 提案转正时，逐项核对契约、实现和验收，再更新状态与追踪矩阵。保留原提案到正式条目的链接。统一使用相对链接。
3. 移动前查入链、生成器和检查脚本。归档材料保留原文及基线。不要把未跟踪的设计文件当作构建垃圾。
4. 在仓库根运行 `make docs-check`。需要 Python 3 和项目建模依赖。缺少 onto 时另行记录跳过的验证。发布仍需走原有发布门和独立验收。
