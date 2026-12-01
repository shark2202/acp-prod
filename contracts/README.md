# 契约目录

本目录是 API 的唯一机器契约与配套目录。

| 文件 | 作用 | 状态 |
| --- | --- | --- |
| `openapi.yaml` | OpenAPI 3.1 骨架：M0/M1 核心资源（agents / sessions / turns / events / approvals / messages），其余资源在 M2–M4 按同一风格扩展 | 骨架 |
| `config-bundle.schema.json` | 声明式配置文件的 JSON Schema：Agent / Sender（email/webhook）/ SenderPool / Trigger / WebhookEndpoint / Channel / ChannelBinding / Session / Supervision / Plugin | 骨架 |
| `mcp-servers.schema.json` | `session/new` / `resume` 注入的 `mcpServers` 归一化信封（stdio / http、唯一名、保留名 `acp_prod`） | 骨架 |
| `mcp-tool-catalog.md` | MCP 工具目录：工具、参数、scope 与风险等级 | 骨架 |
| `event-catalog.md` | 事件类型、信封、投递与去重语义 | 可用 |
| `error-catalog.md` | 错误码、HTTP 状态、可重试性 | 可用 |

> **WebSocket 不在 OpenAPI 表达范围内。** `/v1/ws`（子协议 `acp.realtime.v1`）的连接、帧信封、订阅过滤、命令与关闭码以 [docs/12-access-plane.md §3](../docs/12-access-plane.md) 为规范；实现前需补一份帧 JSON Schema 并纳入与 REST 相同的契约测试。WS 命令是 REST 的等价投影，不另立语义。

## 工作方式

1. **先改契约，再写实现**。新增字段/端点/事件类型必须先改本目录。
2. **生成而非手写**：Go 类型与 OpenAPI 双向校验；SDK 从 OpenAPI 生成。
3. **CI 门**：
   - `oasdiff` 拦截破坏性变更；
   - 事件/错误目录与代码常量比对，缺失即失败；
   - 契约测试覆盖成功、错误、鉴权、幂等、分页。
4. **叙述文档**：[../docs/04-api-contract.md](../docs/04-api-contract.md) 解释设计意图；本目录只放可机器校验的事实。
5. **客户端复用**：TUI/SDK 的请求/响应类型从同一份 OpenAPI 生成，禁止手写第二套。

## 验证命令（规划）

```bash
# 文档/契约一致性（stdlib，默认对任何失败返回非零）
uv run --no-project contracts/check_consistency.py

# 闭合性检查：链接/端点/事件/schema 字段/需求/里程碑/错误码/MCP 工具/开放问题/README 导航
uv run --no-project contracts/check_closure.py

# 校验 OpenAPI 结构
npx @redocly/cli lint contracts/openapi.yaml

# 检查破坏性变更（对比 main）
npx oasdiff breaking contracts/openapi.base.yaml contracts/openapi.yaml

# 生成 TypeScript 客户端
npx openapi-typescript contracts/openapi.yaml -o sdk/src/schema.d.ts
```

这些命令在 M0 接入 CI；在此之前，`openapi.yaml` 是设计基线，不是已发布契约。
