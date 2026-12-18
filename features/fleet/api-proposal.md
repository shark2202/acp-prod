# Fleet API 提案

状态为草案。以下路径尚未发布。现行接口见 [OpenAPI](../../contracts/openapi.yaml)。需求与验收见 [PRD](../../docs/11-prd.md)。

以下均为 P0 拟议接口。现有 Agent 注册定义继续描述可用的程序配置，新增实例引用注册定义。路径在契约评审后冻结。

| 编号 | 操作 | 最低契约 |
| --- | --- | --- |
| API01 | `POST /v1/fleet-imports`、`GET /v1/agent-instances` | 异步导入，按环境、集合、标签和状态过滤。游标分页，默认 50 条，最多 200 条 |
| API02 | `POST /v1/batch-previews`、`POST /v1/batches` | 预览返回限时快照 ID、目标数和估价。提交携带快照 ID 和幂等键。快照过期拒绝。持久接收后返回 202 和查询地址 |
| API03 | `GET /v1/batches/{id}`、`GET /v1/tasks/{id}` | 返回进度、结果或失败原因、Run 引用、导出链接和下一步允许的动作 |
| API04 | `POST /v1/batches/{id}/actions` | 暂停、继续、取消或重试失败项。返回操作 ID 和状态地址，版本冲突返回 409 |
| API05 | `GET /v1/incidents`、`POST /v1/incidents/{id}/actions` | 查询、认领、试恢复和关闭。审批引用原审批资源，事件合并不合并授权 |
| API06 | `GET /v1/fleet-summary`、`GET /v1/capabilities` | 聚合数量、时间戳、队列和资源使用。公布 API 版本和可用动作，旧客户端禁用未知操作 |
| API07 | `POST /v1/goals`、`GET /v1/goals/{id}` | 幂等提交后返回目标 ID、规则版本和状态地址。查询返回进展证据、剩余缺口、下一步、唤醒条件、任务引用和消耗 |
| API08 | `POST /v1/goals/{id}/actions`、`GET /v1/goals/{id}/evaluations` | 按权限暂停、恢复、取消、答复或人工验收。返回操作记录和逐项验收依据。暂停期间保留唤醒信号，恢复前复查期限与额度 |

发布前将请求、响应、错误、权限、限流、幂等和事件样例纳入 OpenAPI 与契约测试。列表、导出和事件流沿用相同权限过滤。所有异步操作必须可轮询。SSE 与 WS 断开后可按游标补齐，游标失效时重取快照。没有客户端在线时调度、告警和审计继续运行。
