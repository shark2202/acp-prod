---
type: "Interface Inventory"
title: "外部集成面（12）"
description: "12 个对外接口：传输、方向、鉴权方式与追溯 FR。"
tags:
  - interfaces
  - contract
sources:
  - {id: "surfaces", resource: "repo:modeling/ontology/static/surfaces.yaml", title: "对外面定义（12 条，含 FR 追溯）"}
  - {id: "access", resource: "repo:docs/12-access-plane.md", title: "接入面规范（WS 帧/关闭码）"}
generated: {by: "pi/deepseek-flash-1017", at: "2026-12-13T08:42:56Z"}
---

12 个接口按方向分入站、出站与本地三类，每条都带 FR 追溯。[^surfaces]

| 面 | 端点/协议 | 方向 | 鉴权 |
|---|---|---|---|
| S-REST | `/v1` | 双向 | Bearer / OIDC |
| S-WS | `/v1/ws`（`acp.realtime.v1`） | 双向 | Bearer / 短期 token |
| S-SSE | `/v1/sessions/{id}/events` | 出 | Bearer |
| S-CLI | `acp-prod` | 双向 | 本地 profile token |
| S-FILE | `<config_root>/*.json` | 双向 | 文件权限 0600/0644 |
| S-MCP | `session/new.mcpServers` | 双向 | 限定 scope 的 MCP token |
| S-WEBHOOK-INGRESS | `/hooks/{endpoint_key}` | 入 | HMAC-SHA256 + 时间戳 ±5min |
| S-ACP-GATEWAY | `/acp/agents/{key}` | 双向 | Bearer + agent 级授权 |
| S-ACP-WIRE | stdio NDJSON JSON-RPC | 双向 | 进程边界 + env/secret_ref |
| S-CHANNEL-PROTOCOL | `acp-channel/1` | 双向 | 本地进程通道 |
| S-NOTIFIER-PROTOCOL | `acp-sentinel-notifier/1` | 双向 | 本地进程通道 |
| S-SQLITE | `<data_dir>/acp.db` | 本地 | 文件权限，仅 runtime 写 |

WS 的帧信封、订阅过滤与关闭码没有机器可校验的 schema，规范只在接入面文档里。[^access]
