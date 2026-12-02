---
type: Design
title: "详设 · MCP Tool Adapter"
description: "OpenAPI→MCP 工具生成、scope 过滤、有界脱敏输出、禁止工具与内部错误不外泄、目录对账"
tags: [design, control-plane, mcp]
status: stable
---

# 详设 · MCP Tool Adapter

> 接口见 [port-contracts.md §3.19](../architecture/port-contracts.md)。行为依据 [09 §5.3](../docs/09-config-and-mcp.md)、[FR-MCP2/MCP6](../docs/11-prd.md)。契约见 [mcp-tool-catalog.md](../contracts/mcp-tool-catalog.md)、[openapi.yaml](../contracts/openapi.yaml)。

## 1. 职责与边界

**负责**：由 OpenAPI/资源操作生成 MCP 工具描述（名称、参数、scope、风险）；按 `mcp_token` 的 `Principal` scope 过滤可见工具；校验入参 → 调资源服务 → 有界/脱敏返回；保证工具目录与 OpenAPI 对账进 CI。

**不负责**：鉴权决策（归 [authn-authz](authn-authz.md)）；资源写入语义（归 [resource-store](resource-store.md)）；MCP 传输层（`acp_prod` server，由接入面承载）。

## 2. 接口契约

[port-contracts.md §3.19](../architecture/port-contracts.md)：

```go
type MCPToolAdapter interface {
    Generate(ctx context.Context, spec ToolSpec) ([]ToolDescriptor, error) // OpenAPI → 工具
    Invoke(ctx context.Context, p Principal, tool string, args []byte) (ToolResult, error)
}
```

## 3. 数据结构

`ToolDescriptor`：`name`、`params`(JSON Schema)、`scope`、`risk`、`bounded`。`ToolSpec`：OpenAPI operation 引用 + 映射规则。`ToolResult`：`content`(有界)、`truncated`、`redacted`。工具清单的权威源是 [mcp-tool-catalog.md](../contracts/mcp-tool-catalog.md)。

## 4. 关键流程

```
Generate(spec):
  for op in openapi(spec):
    desc := map(op → name/params/scope/risk)
  return descriptors            // CI 与 mcp-tool-catalog 对账

Invoke(p, tool, args):
  desc := lookup(tool)          // 未知或无 scope → forbidden
  Authorizer.Authorize(p, action(tool), ref)
  parse+validate(args, desc.params) → 422 不执行
  result := resourceService(op, args)
  return bound+redact(result, desc.bounded)
```

**边界**：不暴露「明确不提供」的工具（如 `acp_session_complete` 不经 MCP 推断完成、审批 decide 等）；不返回内部错误细节、不返回跨 workspace 数据；大结果截断并置 `truncated`。

## 4.1 传输（stdio）

- `cmd/acp-mcp` 读 OpenAPI（`--spec`/`ACP_PROD_OPENAPI`），用 `ToolsFromSpec` 生成工具集；`--url`/`ACP_PROD_API_URL` 指向控制面；token 只从 env 读取。
- 线协议：newline-delimited JSON-RPC 2.0（MCP stdio）；支持 `initialize`、`notifications/initialized`、`ping`、`tools/list`、`tools/call`。
- 调用桥：工具携带 `Method`/`Path`（由 `x-acp-tool` 所在 operation 解析），Path 参数替换、GET/DELETE 剩余参数→query、其余→JSON body；Bearer token 转发；非 2xx 归工具错误（problem code），不复制资源语义。
- 有界：单行 ≤4 MiB、响应 ≤1 MiB；协议错误码 `-32700/-32601/-32602/-32603`；调用失败脱敏为 `{"error":"tool_call_failed"}`。
- 证据：`internal/mcp-transport/{server,bridge}_test.go`、`internal/app/mcp_transport_e2e_test.go`（真实 25 工具 + `acp_session_get`/`acp_session_list` + 404；`check_closure` C3b 校验每个 x-acp-tool 都有实现路由）。

## 5. 状态机

无持久状态机：`Generate`/`Invoke` 均为无状态纯函数式调用；工具可见性由每次请求的 `Principal` 计算，不做缓存跨越请求。

## 6. 并发与事务

- 无状态，可并发；同一 `mcp_token` 的 scope 固定，不因调用改变。
- `Invoke` 的写操作走与 API 相同的 `ResourceStore` 事务/事件/审计（单一资源服务，[17 §6](../docs/17-interface-catalog.md) 不变量 1）。
- 输出缓冲有界；超限截断，不流式放大。

## 7. 错误处理

| 场景 | code | HTTP/JSON-RPC | 依据 |
| --- | --- | --- | --- |
| 工具不存在或缺 scope | `forbidden` / `insufficient_scope` | 403 | [09 §5.4](../docs/09-config-and-mcp.md) |
| 入参非法 | `validation_failed` | 422 | [04](../docs/04-api-contract.md) |
| 结果超限 | 截断 + `truncated=true` | — | [FR-MCP6](../docs/11-prd.md) |
| 内部错误 | `internal_error`（脱敏） | 500 | [09 §5.3](../docs/09-config-and-mcp.md) |
| 禁止工具被调用 | `forbidden` | 403 | [FR-MCP5](../docs/11-prd.md) |

## 8. 验收判据

- **MCP2**（FR-MCP2）：由 OpenAPI 生成的工具集与 `mcp-tool-catalog.md` 逐项对账通过。
- **MCP5**（FR-MCP5）：不暴露「明确不提供」清单中的工具与内部字段。
- **MCP6**（FR-MCP6）：结果有界、错误脱敏；超限置 `truncated`。
- **MCP3**（FR-MCP3）：工具可见性严格随 `mcp:self`/`operator`/`admin` scope。
- **A4**（FR-A4）：无审批 `decide` 类工具；agent 不能自批。
