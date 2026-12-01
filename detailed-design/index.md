# 详细设计（detailed-design/）

本目录是**逐模块的可实现详细设计**（两轮共 20 个模块：首轮 P0 核心 9 + 第二轮机制/接入面/基础设施 11）。每篇遵循统一 8 段模板：**职责与边界 / 接口契约 / 数据结构 / 关键流程 / 状态机 / 并发与事务 / 错误处理 / 验收判据**。端口签名以 [../architecture/port-contracts.md](../architecture/port-contracts.md) 为准，DDL 以 [../architecture/data-schema.md](../architecture/data-schema.md) 为准，模块依赖以 [../architecture/layering-and-modules.md](../architecture/layering-and-modules.md) 为准。

## 首轮模块（P0 核心 9）

| 模块 | 主题 | 主要端口 | 主要 FR |
| --- | --- | --- | --- |
| [agent-adapter.md](agent-adapter.md) | argv/env、握手协商、resume/load 回退 | AgentAdapter | FR-S2/S7/S8/S9 |
| [supervisor.md](supervisor.md) | 常驻进程、会话状态机、回合管线、nudge/完成 | Supervisor | FR-S1/S3–S6、FR-T1、FR-A1–A3、FR-SEN8/9/15/17/18、FR-MCP1、FR-ENV3 |
| [turn-queue.md](turn-queue.md) | FIFO、单活跃、有界、租约、幂等、取消 | TurnQueue | FR-T2–T6 |
| [scheduler.md](scheduler.md) | next_run 计算、到期抢占、misfire、注入信封、预算 | Scheduler | FR-TR1–TR7、FR-MCP7 |
| [event-bus-outbox.md](event-bus-outbox.md) | 事件追加/seq、订阅投影、outbox 投递与死信 | EventLog/EventBus/Outbox | FR-E1–E5、FR-ACC3、FR-SND6、FR-CFG10 |
| [resource-store.md](resource-store.md) | 事务 CRUD、generation/CAS、幂等、审计/用量 | ResourceStore/IdempotencyStore | FR-ACC1/2/4/5、FR-A5、FR-OPS1/2/5、FR-CLI6 |
| [config-reconciler.md](config-reconciler.md) | file/db provider、解析校验、CAS、提交、回写 | ConfigProvider/SchemaRegistry | FR-CFG1–CFG12、FR-ENV4 |
| [secret-resolver.md](secret-resolver.md) | env:/file:/cred://、fail-closed、脱敏、轮换 | SecretResolver | FR-CLI3、FR-CFG11、FR-ENV2、FR-W8、FR-C8 |
| [authn-authz.md](authn-authz.md) | 认证、scope 矩阵、跨环境 404、分层限流 | Authenticator/Authorizer/RateLimiter | FR-ACC6、FR-MCP3/4/5、FR-ENV1/5、FR-OPS3、FR-A4 |

## 第二轮模块（机制 / 接入面 / 基础设施 11）

| 模块 | 主题 | 主要端口 | 主要 FR |
| --- | --- | --- | --- |
| [webhook-matcher.md](webhook-matcher.md) | 验签、去重、delivery、endpoint+method+JSONPath 匹配、扇出、replay | WebhookMatcher | FR-W1–W8 |
| [sender-transport.md](sender-transport.md) | email/webhook 出站、reserve、抑制/配额、退避、死信、回复回接 | SenderTransport | FR-SND1–SND9 |
| [channel-host.md](channel-host.md) | 三形态、入站去重注入、出站 5 类有序有界、失败域隔离 | ChannelModule · ChannelHost | FR-C1–C8 |
| [sentinel-evaluator.md](sentinel-evaluator.md) | 轮询 waiting、确定性判定、nudge/escalate/noop、episode 持久化 | SentinelEvaluator · ClassifyFn | FR-SEN1–14/16/18 |
| [notifier.md](notifier.md) | 多通道通知扇出、ReplySink、fail-safe、K1–K6 | Notifier · ReplySink | FR-SEN6/14 |
| [mcp-adapter.md](mcp-adapter.md) | OpenAPI→MCP 工具生成、scope 过滤、有界脱敏、目录对账 | MCPToolAdapter | FR-MCP2/3/5/6 |
| [approval-service.md](approval-service.md) | 审批请求-决定-过期、仅人/策略可决、超时 deny、撤销未决 | ApprovalService | FR-A1/3/4 |
| [plugin-host.md](plugin-host.md) | 三形态模块宿主、协商、生命周期、隔离、安全点热更新 | PluginHost | FR-C8、FR-SEN12 |
| [cli.md](cli.md) | 命令↔API 映射、全局参数、稳定退出码、`--follow` | CLI | FR-CLI1–6 |
| [observer.md](observer.md) | OTel 追踪、Prometheus 指标、日志、healthz/readyz/metrics | Observer · Health | FR-OPS4 |
| [object-store.md](object-store.md) | 内容寻址大对象、storage_ref、保留回收 | ObjectStore | FR-ACC1、FR-OPS5 |

端口签名见 [../architecture/port-contracts.md](../architecture/port-contracts.md) §3.13–§3.23；模块归属见 [../architecture/layering-and-modules.md](../architecture/layering-and-modules.md) §3.2。

## 相关

- 架构：[../architecture/index.md](../architecture/index.md)
- 需求：[../docs/11-prd.md](../docs/11-prd.md)
- 行为：[../docs/02-architecture.md](../docs/02-architecture.md)、[../docs/13-cfg-dfg.md](../docs/13-cfg-dfg.md)
- 追溯：[../architecture/traceability.md](../architecture/traceability.md)
