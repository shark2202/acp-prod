# 目录更新日志

## 2026-12-01（第二轮：机制与基础设施详设）
* **Creation**: `detailed-design/` 新增第二轮 11 篇：webhook-matcher / sender-transport / channel-host / sentinel-evaluator / notifier / mcp-adapter / approval-service / plugin-host / cli / observer / object-store，统一 8 段模板。
* **Update**: `architecture/port-contracts.md` 新增 §3.16–§3.23（ChannelModule/ChannelHost、SentinelEvaluator、Notifier、MCPToolAdapter、PluginHost、CLI、Observer/Health、ObjectStore），§1 表与验收判据同步。
* **Update**: `architecture/layering-and-modules.md` §3 拆为 3.1 首轮 9 + 3.2 后续 11；`traceability.md` 去掉「后续轮」占位、补第二轮模块追溯与反查表；`detailed-design/index.md`、根 `README.md`、`architecture/index.md` 导航同步。
* **Update**: `check_closure.py` 的 C13 覆盖两轮模块、C16b 改为按 layering 模块全集追溯、新增 C18（详设模块必须在 layering §3 列出）；`check_consistency.py` 增加反向闭合回归。

## 2026-12-01
* **Update**: 将 `docs/` 与 `contracts/` 收敛为 OKF v0.3：为 21 篇 concept 补 YAML frontmatter（type/title/description/tags/status）。
* **Creation**: 新增 bundle 根 [index.md](index.md)（`okf_version: "0.3"`）、[docs/index.md](docs/index.md)、[contracts/index.md](contracts/index.md) 与本日志。
* **Update**: 检查脚本改为 OKF 感知：`check_closure.py` 按 OKF §3.2 跳过非 concept、新增 C12 收敛断言；修好 `SPEC.md` 造成的 C1 误报。
* **Creation**: 在 [OPCTEAM.md](OPCTEAM.md) 记录「项目知识与资料按 OKF 维护」准则，规范见 [SPEC.md](SPEC.md)。

## 2026-12-01（下推架构与详设）
* **Creation**: 新增 [architecture/](architecture/index.md)：layering-and-modules / port-contracts / data-schema / traceability，把 docs/02、03、17 下推为可实现层（Go 端口签名、SQLite DDL、FR 追溯）。
* **Creation**: 新增 [detailed-design/](detailed-design/index.md)：首轮 P0 核心 9 模块（agent-adapter / supervisor / turn-queue / scheduler / event-bus-outbox / resource-store / config-reconciler / secret-resolver / authn-authz），统一 8 段模板。
* **Update**: `check_closure.py` 扩到新目录并新增 C13–C17（模块↔详设、端口签名、DDL、FR 追溯、详设模板）；根 index、README、本 log 导航同步。
