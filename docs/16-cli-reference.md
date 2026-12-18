---
type: Reference
title: "16 · CLI 参考（acp-prod）"
description: "CLI 全量参考：命令、参数、映射端点、scope、退出码"
tags: [cli, reference]
status: stable
---

# 16 · CLI 参考（`acp-prod`）

> 本文是 `acp-prod` 命令行的**唯一全量参考**：全部命令、子命令、参数、映射端点、scope、退出码与脚本约定。实现、测试与 `--help` 文案以本文为准；[12 §6](12-access-plane.md) 只是摘要并链接本文，两处冲突时以本文为准。

## 0. 定位与约定

CLI 是**薄客户端**（[12 §6.1](12-access-plane.md)、[08 ADR-003](08-risks-and-decisions.md)）：

- 默认经 `/v1` 或 WebSocket 操作；只有 `serve`、`gateway`、`db` 在本地执行（MCP 由独立 `acp-mcp` 提供）。
- 不含业务逻辑，不直连 SQLite（`db` 子命令除外），不缓存真相（只读快照需 TTL + 失效）。
- **不实现服务端没有的能力**：新增命令必须先有 API 端点与契约测试。
- 破坏性操作（`delete` / `rollback` / `resolve` / `revoke`）需显式确认或 `--yes`，并记录审计。

本文的书写约定：

| 记号 | 含义 |
| --- | --- |
| `<x>` | 必填位置参数或必填 flag 值 |
| `[--flag]` | 可选 |
| `a \| b` | 二选一（互斥） |
| `--flag ...` | 可重复 |
| `†` | 映射已有 API 端点、但 [12 §6.2](12-access-plane.md) 汇总树未逐条列出的命令（**不新增服务端能力**） |
| `-` | 作为文件参数时表示 stdin，作为输出参数时表示 stdout |

`create` / `update` / `apply` 三类写命令统一支持三种输入，**三者互斥**（同时出现报用法错误，exit 2）：

1. 便捷 flag（如 `--name`、`--cron`）；
2. `--file <path>`：严格 JSON 文件（不接受 YAML/TOML；输入面就是 JSON，见 [README](../README.md) 非目标）；
3. `--json '<json>'`：内联 JSON。

`--file` / `--json` 是逃生舱：字段与请求体一致，便于脚本与未来字段；便捷 flag 只覆盖常用字段。

## 1. 调用链与优先级

**优先级：CLI flag > 环境变量 > profile > `acp_prod.json` 的 `defaults` > 内置默认**（[14 §13.0](14-config-reference.md)）。

| 来源 | 位置 / 变量 | 用途 |
| --- | --- | --- |
| flag | 命令行 | 本次调用的最高优先 |
| env | `ACP_PROD_*`（[14 §13.12](14-config-reference.md)） | CI / 无交互覆盖 |
| profile | `~/.config/acp-prod/config.json`（0600） | 人机常用组合 |
| 服务端默认 | `acp_prod.json` 的 `defaults` | 服务端行为默认 |
| 内置 | 编译期常量 | 兜底 |

CLI 的环境（`--env`）必须与 token 绑定环境一致，否则服务端返回 404（不是 403，避免泄露环境存在性，见 [12 §6.4](12-access-plane.md)）。

## 2. 全局参数

所有命令共享；`--help` 也显示当前命令映射的端点与 scope。

| 参数 | 环境变量 | 默认 | 说明 |
| --- | --- | --- | --- |
| `--api <url>` | `ACP_PROD_API_URL` | profile `api_url` | API 基址（覆盖 profile） |
| `--env <dev\|test\|uat\|prod>` | `ACP_PROD_ENV`（§13.1 同名） | profile `env` | 环境硬边界；与 token 绑定一致，否则 404 |
| `--workspace <id>` | `ACP_PROD_WORKSPACE`（§13.1 同名） | profile `workspace` | 工作区 |
| `--profile <name>` | `ACP_PROD_PROFILE` | `default` | 选择 profile |
| `--config <path>` | `ACP_PROD_CONFIG` | `~/.config/acp-prod/config.json` | profile 文件路径；目录形式可用 `ACP_PROD_CONFIG_DIR/config.json` |
| `--output <json\|table\|yaml>` | `ACP_PROD_OUTPUT` | 非 tty `json` | 输出格式；`yaml` 仅输出，输入仍只收 JSON |
| `--no-color` | `NO_COLOR` | false | 关闭颜色 |
| `--timeout <dur>` | `ACP_PROD_TIMEOUT` | `30s` | 单请求超时 |
| `--idempotency-key <k>` | — | 自动 UUIDv7 | 覆盖写命令自动幂等键（§17） |
| `--dry-run` | — | false | 只对 `config apply` 与破坏性操作有意义 |
| `--yes` | — | false | 跳过破坏性操作确认（审计仍记录） |
| `--token-stdin` | — | false | 从 stdin 读 token（避免 argv / history 泄露） |
| `--help`, `-h` | — | — | 命令帮助（含端点与 scope） |
| `--version` | — | — | 打印版本与构建信息 |

## 3. 通用参数（列表 / 条件写 / 异步）

**分页与过滤**（[04 §1.4](04-api-contract.md)）。所有 `ls` / `list` / `history` / `deliveries` / `runs` 等列表命令共享：

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `--limit <n>` | 20（最大 100） | 每页条数 |
| `--after <cursor>` | 无 | 上一页 `next_cursor` |
| `--all` | false | 自动翻页取全量（脚本慎用；受 `--limit` 单页约束） |
| `--status <s>` | 无 | 按状态过滤（资源各自枚举） |
| `--session <id>` | 无 | 按会话过滤（`session_id`） |
| `--type <t>` | 无 | 按类型过滤（事件、消息、发件器） |
| `--created-after <rfc3339>` | 无 | 创建时间下界 |
| `--created-before <rfc3339>` | 无 | 创建时间上界 |

未知过滤参数由服务端返回 `400 invalid_filter`（CLI exit 2）。

**条件写**：可变资源响应带 `ETag`；更新 / 删除可带 `--if-match <etag>`，不匹配返回 `412 precondition_failed`（exit 5）。`table` 输出默认显示一列 `ETAG`。

**异步等待**：默认遵循服务端语义立即返回并发 ID（长操作 `202`）。`--wait` 让 CLI 轮询资源直到终态（纯客户端行为，不新增服务端能力）：

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `--wait` | false | 等待资源到达终态后返回 |
| `--wait-timeout <dur>` | `--timeout` | 等待总预算；超时 exit 7 |

## 4. 命令总览

```text
acp-prod
├── serve                                    启动运行时（本地）
├── login / logout / whoami                  身份与登录
├── keys        ls | create | revoke          API Key（身份面）†
├── config
│   ├── get | export | status | validate
│   └── apply | resolve | rollback
├── sessions    ls | get | create | delete | resume | snapshot | complete
│   └── supervision get | set                † 会话监督策略
├── turns       create | ls | get | cancel
├── events      tail | history
│   └── subscriptions ls|get|create|update|delete|test|deliveries  †
├── approvals   ls | get | decide
├── triggers    ls | get | create | update | delete | run | activate | deactivate
│   └── runs                                 † 触发器运行记录
├── webhooks
│   ├── endpoints  ls | get | create | update | delete | rotate-secret
│   └── deliveries ls | get
│   └── replay                               重放单次投递
├── senders     ls | get | create | update | delete | verify
│   ├── pools         ls | create | update | delete
│   └── suppressions  ls | add | remove      † 抑制名单
├── messages    send | get | replay
├── channels    ls | get | create | update | delete | start | stop | health
│   └── bindings     ls | get | create | update | delete
├── escalations ls | get | reply | resolve | reopen
├── mcp         tokens ls | create | revoke   † 独立 `acp-mcp`；`mcp serve` 规划中
├── gateway                                  ACP 网关 stdio 前端（本地）
├── agents      ls | get | catalog | register | update | delete | probe   † 管理面
├── usage       show
├── audit       export
├── db          backup | vacuum | check | migrate | shell      （本地）
└── version | completion <shell>
```

## 5. 运行时命令（本地）

以下命令不在 `/v1` 之后，直接操作本机：`serve`、`gateway`、`db`（MCP 为独立 `acp-mcp`）。

### 5.1 `serve`

启动单机运行时（API / WS / Ingress / Scheduler / Supervisor / Evaluator 同进程，[02 §4](02-architecture.md)）。

```text
acp-prod serve [flags]
```

| 参数 | 默认 | 环境变量 | 说明 |
| --- | --- | --- | --- |
| `--config-root <dir>` | 空（未配置） | `ACP_PROD_CONFIG_ROOT` | 配置目录（`*.json` 与 `.acp-prod/`）；空时配置读取 `configured=false`，validate/apply 返回 501 |
| `--config-watch <bool>` | `true` | `ACP_PROD_CONFIG_WATCH` | 文件面热更新；CLI/env 优先于 `acp_prod.json` `hot_reload.enabled` |
| `--config-debounce <dur>` | `500ms` | `ACP_PROD_CONFIG_DEBOUNCE` | 变更稳定防抖；CLI/env 优先于 `hot_reload.debounce_ms` |
| `--config-poll <dur>` | `500ms` | `ACP_PROD_CONFIG_POLL` | watcher 扫描周期；CLI/env 优先于 `hot_reload.poll_interval_seconds` |
| `--listen <addr>` | `127.0.0.1:8080` | `ACP_PROD_LISTEN` | API / WS 监听（单机默认只回环） |
| `--environment <env>` | 取配置 | `ACP_PROD_ENV` | `dev`/`test`/`uat`/`prod` |
| `--workspace <id>` | 取配置 | `ACP_PROD_WORKSPACE` | 工作区 |
| `--authority <mode>` | 取配置 | `ACP_PROD_AUTHORITY` | `file_authoritative` / `db_authoritative` |
| `--data-dir <dir>` | `.acp-prod/data` | `ACP_PROD_DATA_DIR` | 转录 / 附件根 |
| `--state-dir <dir>` | `.acp-prod` | `ACP_PROD_STATE_DIR` | `applied.json`、`file_hash`、`conflicts/`、`rejected/` |
| `--db <path>` | `.acp-prod/acp.db` | `ACP_PROD_DB` | SQLite 文件 |
| `--gateway-addr <addr>` | 无 | `ACP_PROD_GATEWAY_ADDR` | 设则开 ACP 网关 HTTP 监听（`/acp/agents/{key}`，[02 §3.7](02-architecture.md)） |
| `--log-level <level>` | `info` | `ACP_PROD_LOG_LEVEL` | `debug`/`info`/`warn`/`error` |
| `--log-format <json\|text>` | `json` | `ACP_PROD_LOG_FORMAT` | 日志格式 |
| `--pid-file <path>` | 无 | `ACP_PROD_PID_FILE` | 守护 PID 文件 |
| `--graceful-shutdown <dur>` | `30s` | `ACP_PROD_GRACEFUL_SHUTDOWN_SECONDS` | 排空等待 |
| `--supervision-callback-url <url>` | 空 | `ACP_PROD_SUPERVISION_CALLBACK_URL` | escalation callback 的 HTTPS 目标；空时 callback `skipped`（FR-SEN6） |
| `--sender-email-addr <host:port>` | 空 | `ACP_PROD_SENDER_EMAIL_ADDR` | email sender 的 SMTP 地址；空禁用 email transport（FR-SND4） |
| `--turn-timeout <dur>` | `30m` | `ACP_PROD_TURN_TIMEOUT` | 单次 session/prompt 上限；到点 cancel 并标记 `turn_timeout`（FR-T4） |
| `--acp-protocol-version <1\|2>` | `1` | `ACP_PROD_ACP_PROTOCOL_VERSION` | ACP `initialize.protocolVersion`；1 稳定，2 预览，其他值启动拒绝（FR-S7） |
| `--no-watch` | false | — | 关闭文件面热更新（[09 §3](09-config-and-mcp.md)） |
| `--check` | false | — | 只做配置校验后退出，不常驻 |
| `--boot-token-stdin` | false | — | 从 stdin 读引导 token（`ACP_PROD_BOOTSTRAP_ADMIN_TOKEN`），避免 argv 泄露 |

行为：启动打印**脱敏**摘要（generation、authority、environment、监听地址），绝不打印 secret（[14 §14](14-config-reference.md)）。`--check` 失败 exit 2 并输出 `config.rejected` 原因。

### 5.2 `gateway`

ACP 网关 **stdio 前端**：由 TUI / IDE 作为 agent 条目拉起，把 ACP JSON-RPC 薄桥接到 runtime（[02 §3.7](02-architecture.md)、[12 §6.2](12-access-plane.md)）。

```text
acp-prod gateway --agent <key> [--api <url>] [--env <env>] [--workspace <id>] [--profile <name>]
```

| 参数 | 必填 | 说明 |
| --- | --- | --- |
| `--agent <key>` | 是 | 必须是 `access_mode` 含 `gateway` 的 agent；否则 404（exit 3） |
| 其余全局参数 | 否 | 同 §2；用于定位 runtime |

约束：stdout **只**承载 ACP 帧，日志与错误走 stderr；不监听端口；不做 fs/terminal/ACP 认证方法（全部 `-32601`，[10 §7](10-acp-capabilities.md)）。

### 5.3 `acp-mcp`（独立 MCP server）

MCP server 是独立二进制 `acp-mcp`（不在 `acp-prod` 子命令内）；stdio 供本地 agent，`--http` 供远程客户端。runtime 会在新会话的 `session/new.mcpServers` 注入保留名 `acp_prod` 和会话级 scoped token；`resume`/`load` 重新注入已接线（见 [09 §5.2.1](09-config-and-mcp.md)）。

```text
acp-mcp --spec <openapi> --url <control-plane> [--http <host:port>]
```

| 参数 | 默认 | 环境变量 | 说明 |
| --- | --- | --- | --- |
| `--spec <path>` | 无 | `ACP_PROD_OPENAPI` | 生成工具的 OpenAPI 文档（必填） |
| `--url <base>` | `http://127.0.0.1:8080` | `ACP_PROD_API_URL` | 控制面 base URL |
| `--http <host:port>` | 无（stdio） | — | 在 `/mcp` 提供 Streamable HTTP |
| token | — | `ACP_PROD_MCP_TOKEN` 或 `ACP_PROD_TOKEN` | Bearer；只经 env，不进 argv/stdout |
| scope | — | — | 启动时从 `GET /v1/whoami` 读取，按 `self → operator → admin` 过滤；不提供 `--scope` 覆盖 |

`acp-prod mcp serve` 仍为规划；`mcp tokens` 的 ls/create/revoke 已接线（薄客户端），HTTP 的限流由 `/v1` API 统一执行。

### 5.4 `db`

本地数据库管理；**唯一**允许直连 SQLite 的命令（[12 §6.1](12-access-plane.md)）。

```text
acp-prod db backup --to <path>
acp-prod db vacuum
acp-prod db check
acp-prod db migrate
acp-prod db shell --read-only   # SQL on stdin: exactly one SELECT/PRAGMA/EXPLAIN
```

| 子命令 | 参数 | 说明 |
| --- | --- | --- |
| `backup` | `--to <path>` | 在线 WAL 一致快照；可运行时执行 |
| `vacuum` | — | 需停运行时（写库、独占）；未做运行实例探测，活跃写库可能受 SQLite busy timeout 影响 |
| `check` | — | `PRAGMA integrity_check`；可运行时执行 |
| `migrate` | — | 需停运行时；幂等应用迁移 |
| `shell` | `--read-only`（必填） | 一次性 stdin 只读查询（SELECT/PRAGMA/EXPLAIN），非交互 REPL；拒绝写/多语句 |

DB 路径由 `ACP_PROD_DB` 提供（默认 `.acp-prod/acp.db`）；`acp db` 不解析 `--db`。

## 6. 身份与凭据

### 6.1 `login`

OIDC 设备码或 loopback PKCE 换取短期 Bearer token（[07 §2.2](07-security-ops.md)）。

```text
acp-prod login [--profile <name>] [--api <url>] [--env <env>] [--workspace <id>]
               [--flow device|loopback] [--no-browser] [--token-stdin]
```

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `--flow <device\|loopback>` | `device` | 设备码或本机回环 PKCE |
| `--no-browser` | false | 不自动开浏览器，打印 URL/码 |
| `--token-stdin` | false | 直接粘贴 token（CI）；写 keychain / 0600 文件 |

token 不写 argv、不写日志、不写 shell history。**当前构建未实现 OIDC login/logout**；可用 `--token-stdin` 或 0600 文件提供 token，并在 `profiles.<name>.token_file` 引用。

### 6.2 `logout`

```text
acp-prod logout [--profile <name>] [--all]
```

规划中的 logout；当前构建只支持 0600 token_file，未实现 keychain/OIDC token 删除。

### 6.3 `whoami`

```text
acp-prod whoami [--output <fmt>]
```

显示当前 `api_url` / `workspace` / `env` / scopes / token 过期时间 / profile 名。映射身份面（token introspection）；目标端点 `/v1/whoami`†（[04 §2.11](04-api-contract.md)；openapi 骨架为部分子集）。

### 6.4 `keys` †

API Key 管理（身份 / 管理面；目标端点 `/v1/keys`†，见 [04 §2.11](04-api-contract.md)）。

```text
acp-prod keys ls [--all]
acp-prod keys create --name <n> --scopes <csv> [--expires-at <rfc3339>] [--workspace <id>]
acp-prod keys revoke <key_id> [--yes]
```

| 子命令 | 关键参数 | 说明 |
| --- | --- | --- |
| `ls` | `--all` | 列出（默认只列未撤销；不含明文） |
| `create` | `--name`、`--scopes`（逗号分隔，如 `sessions:read,triggers:*`）、`--expires-at` | 明文只返回一次；默认不含 `admin:*` |
| `revoke` | `<key_id>`、`--yes` | 撤销；服务端存哈希 |

scope 最小化；key 绑定单个 `(workspace, environment)`，不接受跨 workspace key（[07 §2.1](07-security-ops.md)）。

## 7. 配置（`config`）

文件 / API / MCP 三面**同源**，CLI 是其中的 API 面客户端（[09 §7](09-config-and-mcp.md)）。

```text
acp-prod config get      [--key <k>]
acp-prod config export   [--include-secret-refs] [--out <path>|-]
acp-prod config status
acp-prod config validate [--file <path>] [--mode merge|replace] [--via-api]
acp-prod config apply    <file|-> [--dry-run] [--mode merge|replace] [--yes]
acp-prod config resolve  --key <k> --take file|api [--yes]
acp-prod config rollback [--to <generation>] [--yes]
```

| 子命令 | 参数 | 映射端点 | 说明 |
| --- | --- | --- | --- |
| `get` | `--key <k>` | `GET /v1/config` | 当前清单（资源 key、source、generation、file_path） |
| `export` | `--include-secret-refs`、`--out` | `GET /v1/config/export` | 导出为文件格式；默认脱敏 |
| `status` | — | `GET /v1/config/status` | 校验状态、冲突、`file_missing`、最近 apply |
| `validate` | `--file`、`--mode`、`--via-api` | `POST /v1/config/validate` | 薄客户端始终走服务端整份校验；`--via-api` 为兼容保留 |
| `apply` | `<file>`、`--dry-run`、`--mode` | `POST /v1/config/apply` | `merge`/`replace`；失败整份拒绝；stdin `-` 未支持 |
| `resolve` | `--key`、`--take` | `POST /v1/config/resolve` | 冲突裁决：`take_file` / `take_api` |
| `rollback` | `--to` | `POST /v1/config/rollback` | 回滚到上一代（或指定 generation）；生成新 generation |

约束：`validate` 的本地模式只校验语法与 Schema；引用存在性、cron 合法性等需 `--via-api` 或 `apply --dry-run` 才能完整验证。`apply` 在 `file` provider 下成功后回写文件（[09 §3.1](09-config-and-mcp.md)）。

> **v1 状态**：CLI 已接线 `config get/export/status/validate/apply/rollback`（CLI 共 87 个 case 标签，含嵌套）；`resolve` 已接线；stdin `-` 仍未实现。

## 8. 会话与回合

### 8.1 `sessions`

```text
acp-prod sessions ls       [--status <s>] [--agent <key>] [分页]
acp-prod sessions get      <session_id>
acp-prod sessions create   --agent <key> [--name <n>] [--permission-policy <p>]
                           [--workdir <dir>] [--metadata k=v ...] [--file|--json] [--wait]
acp-prod sessions delete   <session_id> [--yes]
acp-prod sessions resume   <session_id> [--wait]
acp-prod sessions snapshot <session_id>
acp-prod sessions complete <session_id> [--summary <s>] [--idempotency-key <k>]
acp-prod sessions supervision get <session_id>
acp-prod sessions supervision set <session_id> [--file|--json] [<策略 flag>]
```

| 子命令 | 关键参数 | 映射端点 | Scope |
| --- | --- | --- | --- |
| `ls` | `--status`、`--agent`、分页 | `GET /v1/sessions` | `sessions:read` |
| `get` | — | `GET /v1/sessions/{id}` | `sessions:read` |
| `create` | `--agent`、`--name`、`--permission-policy`、`--workdir`、`--metadata` | `POST /v1/sessions` | `sessions:write` |
| `delete` | `--yes` | `DELETE /v1/sessions/{id}` | `sessions:write` |
| `resume` | `--wait` | `POST /v1/sessions/{id}/resume` | `sessions:write` |
| `snapshot` | — | `GET /v1/sessions/{id}/snapshot` | `sessions:read` |
| `complete` | `--summary`、`--idempotency-key` | `POST /v1/sessions/{id}/complete` | `supervision:*` |
| `supervision get`† | — | `GET /v1/sessions/{id}/supervision` | `supervision:*` |
| `supervision set`† | 策略 flag / `--file` / `--json` | `PUT /v1/sessions/{id}/supervision` | `supervision:*` |

`--permission-policy`：`approve-all` / `approve-reads`（默认）/ `deny-all`（[03 §5](03-domain-model.md)）。`--metadata` 可重复。

`supervision set` 的便捷 flag（映射 [14 §9](14-config-reference.md) 的 `SupervisionPolicy`）：

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `--enabled` / `--disabled` | 关闭 | 总开关（默认关，须显式开启） |
| `--classify-after <s>` | 300 | 空闲多久开始判定 |
| `--max-nudges <n>` | 5 | 提醒上限 |
| `--escalate-on-hard-blocker` | true | 硬阻塞升级 |
| `--classifier-enabled` / `--no-classifier` | true | 分类器开关 |
| `--classifier-model <m>` | 复用会话模型 | 独立小模型 |
| `--notify-order <csv>` | `inbox,callback` | 通知路由顺序 |
| `--allow-resume-from-reply` | true | 回复可唤醒 |
| `--actions <csv>` | 含 `nudge` | 动作集；不含 `nudge` 即不注入提醒 |

### 8.2 `turns`

```text
acp-prod turns create <session_id> (--text <t> | --file <path> | --json <json>)
                       [--source api|cli] [--wait] [--wait-timeout <dur>]
acp-prod turns ls     <session_id> [--status <s>] [分页]
acp-prod turns get    <turn_id>
acp-prod turns cancel <turn_id> [--reason <r>] [--wait]
```

| 子命令 | 映射端点 | 说明 | Scope |
| --- | --- | --- | --- |
| `create` | `POST /v1/sessions/{id}/turns` | 入队，`202`；`--wait` 等到终态 | `turns:write` |
| `ls` | `GET /v1/sessions/{id}/turns` | 回合列表 | `sessions:read` |
| `get` | `GET /v1/turns/{turn_id}` | 含 `stop_reason` / `usage` / `error` | `sessions:read` |
| `cancel` | `POST /v1/turns/{turn_id}/cancel` | 排队中或进行中 | `turns:write` |

## 9. 实时与审批

### 9.1 `events`

```text
acp-prod events tail    [--session <id>] [--types <csv>] [--from-seq <n>]
                        [--resume-from <cursor>] [--follow] [--transport ws|sse]
acp-prod events history [--session <id>] [--types <csv>] [分页]
```

| 子命令 | 参数 | 映射端点 | 说明 |
| --- | --- | --- | --- |
| `tail` | `--session`、`--types`（精确或前缀如 `turn.*`）、`--from-seq`、`--resume-from`、`--follow`、`--transport` | `WS /v1/ws`（降级 `SSE /v1/sessions/{id}/events`） | 默认输出最近窗口后退出；`--follow` 持续，NDJSON 每行一个事件 |
| `history` | `--session`、`--types`、分页 | `GET /v1/sessions/{id}/events/history` 或 `GET /v1/events` | 历史事件；默认 `seq asc` |

`--follow` 断线自动重连并按 `resume_from` 续传（[12 §6.6](12-access-plane.md)）；`id:` 即事件 `seq`。未知事件类型/字段消费者必须忽略（[event-catalog](../contracts/event-catalog.md)）。

```text
acp-prod events subscriptions ls        [分页]
acp-prod events subscriptions get       <subscription_id>
acp-prod events subscriptions create    --url <https> --types <csv> [--secret-ref <r>]
                                        [--file|--json]
acp-prod events subscriptions update    <subscription_id> [--if-match]
acp-prod events subscriptions delete    <subscription_id> [--yes]
acp-prod events subscriptions test      <subscription_id>
acp-prod events subscriptions deliveries <subscription_id> [--status <s>] [分页]
```

† 映射 `/v1/event-subscriptions`（[04 §2.10](04-api-contract.md)）；读 `events:read`，写需 `admin:*`。`deliveries` 含死信。

### 9.2 `approvals`

```text
acp-prod approvals ls     [--status pending|approved|denied|expired|all] [--session <id>] [分页]
acp-prod approvals get    <approval_id>
acp-prod approvals decide <approval_id> --decision approve|deny [--remember <rule>] [--reason <r>]
```

| 子命令 | 映射端点 | 说明 |
| --- | --- | --- |
| `ls` | `GET /v1/approvals?status=&session_id=` | 默认 `pending` |
| `get` | `GET /v1/approvals/{id}` | 含工具、参数摘要、风险 |
| `decide` | `POST /v1/approvals/{id}/decide` | `--remember` 写入审批记忆规则 |

审批面 scope：归入监督 / 权限域（`supervision:*`，视部署；[04 §1.2](04-api-contract.md) 未单列 `approvals:*`）。agent 不能批准自己的高风险动作（[README](../README.md) 非目标）。

## 10. 触发器（`triggers`）

```text
acp-prod triggers ls         [--session <key>] [--agent <key>] [--status active|inactive|all] [分页]
acp-prod triggers get        <trigger_id>
acp-prod triggers create     --name <n> --type <schedule|webhook|manual> <target/schedule flags>
                             --prompt <text>|--prompt-file <path> [--file|--json]
acp-prod triggers update     <trigger_id> [<字段 flag>] [--if-match <etag>]
acp-prod triggers delete     <trigger_id> [--yes]
acp-prod triggers run        <trigger_id> [--payload <json>|--payload-file <path>] [--wait]
acp-prod triggers activate   <trigger_id> [--wait]
acp-prod triggers deactivate <trigger_id> [--reason <r>]
acp-prod triggers runs       <trigger_id> [--status <s>] [分页]
```

| 子命令 | 映射端点 |
| --- | --- |
| `ls` | `GET /v1/triggers` |
| `get` | `GET /v1/triggers/{id}` |
| `create` | `POST /v1/triggers` |
| `update` | `PATCH /v1/triggers/{id}` |
| `delete` | `DELETE /v1/triggers/{id}` |
| `run` | `POST /v1/triggers/{id}/run` |
| `activate` / `deactivate` | `POST /v1/triggers/{id}/activate` / `deactivate` |
| `runs`† | `GET /v1/triggers/{id}/runs` |

**target**（`kind` 二选一）：

| 参数 | 说明 |
| --- | --- |
| `--session <key>` | `kind=session`：复用既有会话 |
| `--ephemeral --agent <key>` | `kind=ephemeral`：每次触发 `session/new` 起一次性会话 |
| `--workdir <dir>` | ephemeral 工作目录（缺省取 agent cwd） |
| `--permission-policy <p>` | ephemeral 权限（默认 `deny-all`，fail closed） |
| `--session-ttl <s>` | ephemeral 存活上限（默认 1800） |
| `--close-on-complete` / `--no-close-on-complete` | 跑完即关闭（默认是） |
| `--retention <s>` | 关闭后保留时长（默认 0） |

**schedule**（`type=schedule`，`--cron` / `--interval` / `--at` / `--delay` 四选一）：

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `--cron "<expr>"` | — | UTC cron |
| `--interval <dur\|seconds>` | — | 间隔（如 `5m`） |
| `--at <rfc3339>` | — | 一次性 UTC 时间点到秒（如 `2026-12-01T09:00:00Z`） |
| `--delay <dur>` | — | 一次性延迟（`90s` / `30m` / `2h` / `7d`，`d`=24h）；提交时物化为 UTC `next_run_at` |
| `--one-shot` | false | 一次性；`--at` / `--delay` 隐含 true |
| `--concurrency queue\|skip\|replace` | `queue` | 并发策略 |
| `--misfire-policy skip\|run_once\|run_all` | `skip` | 错过策略（`--at` / `--delay` 仅 `skip` / `run_once`） |
| `--max-runs <n>` | 无 | 运行次数上限 |
| `--expires-at <rfc3339>` | 无 | 触发器过期 |

**webhook_filter**（`type=webhook`）：

| 参数 | 说明 |
| --- | --- |
| `--endpoint <endpoint_id>` | 绑定的 webhook 入口（必填） |
| `--method <m>` | 允许的方法 |
| `--condition '<jsonpath>=<value>' ...` | 匹配条件，可重复（如 `--condition '$.action=completed'`） |
| `--payload-mode json_block\|template_only\|raw` | 注入格式 |

共同：`--prompt` / `--prompt-file` 渲染模板只做字符串替换，不执行表达式（[04 §3.3](04-api-contract.md)）；`--enabled` / `--disabled`。scope：`triggers:*`。

## 11. Webhook（`webhooks`）

```text
acp-prod webhooks endpoints ls            [分页]
acp-prod webhooks endpoints get           <endpoint_id>
acp-prod webhooks endpoints create        --name <n> [--allowed-methods POST,...]
                                          [--rate-limit <n>] [--dedup-window <dur>]
                                          [--max-body <bytes>] [--file|--json]
acp-prod webhooks endpoints update        <endpoint_id> [<字段>] [--if-match <etag>]
acp-prod webhooks endpoints delete        <endpoint_id> [--yes]
acp-prod webhooks endpoints rotate-secret <endpoint_id> [--grace <dur>]
acp-prod webhooks deliveries ls           --endpoint <endpoint_id> [--status <s>] [分页]
acp-prod webhooks deliveries get          <delivery_id>
acp-prod webhooks replay                  <delivery_id> [--yes]
```

| 子命令 | 映射端点 | 说明 |
| --- | --- | --- |
| `endpoints ls/get` | `GET /v1/webhook-endpoints`、`/{id}` | 详情不返回 secret |
| `endpoints create` | `POST /v1/webhook-endpoints` | 返回 `url`、`key`、一次性 `secret` |
| `endpoints update/delete` | `PATCH` / `DELETE` | — |
| `endpoints rotate-secret` | `POST /v1/webhook-endpoints/{id}/rotate-secret` | 返回新 secret 与旧 secret 失效时间 |
| `deliveries ls` | `GET /v1/webhook-endpoints/{id}/deliveries` | 投递列表 |
| `deliveries get` | `GET /v1/webhook-deliveries/{id}` | 请求摘要与匹配结果 |
| `replay` | `POST /v1/webhook-deliveries/{id}/replay` | 重新匹配触发器，不重新验签 |

`create` 的 `secret` 只显示一次；`endpoint key` 是对外 URL 的一部分（`/hooks/{endpoint_key}`），可公开；`secret` 进 keychain/归档，不落日志。scope：`webhooks:*`。

## 12. 发件与消息（`senders` / `messages`）

### 12.1 `senders`

```text
acp-prod senders ls     [--type email|webhook] [分页]
acp-prod senders get    <sender_id>
acp-prod senders create --type <email|webhook> --name <n> <type 专属 flag> [--file|--json]
acp-prod senders update <sender_id> [<字段>] [--if-match <etag>]
acp-prod senders delete <sender_id> [--yes]
acp-prod senders verify <sender_id> [--wait]
```

**email** 专属：

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `--provider smtp\|ses\|sendgrid\|mailgun\|postmark\|resend` | `smtp` | 投递后端 |
| `--smtp-host` / `--smtp-port` / `--smtp-secure` | — | `provider=smtp` |
| `--from <addr>` | — | 发件地址 |
| `--from-name <n>` | — | 显示名 |
| `--reply-to <addr>` | — | 回复地址 |
| `--credential-ref <ref>` | — | 凭据引用（`env:` / `file:` / `cred://`） |
| `--daily-limit <n>` | 无 | 日配额 |
| `--can-receive` | false | 可接收回复（入站路由） |

**webhook** 专属：

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `--url <https>` | — | 目标地址（创建后不可变；改 URL 需新建） |
| `--method POST\|PUT\|PATCH` | `POST` | 方法 |
| `--content-type <ct>` | `application/json` | — |
| `--header k=v ...` | 无 | 附加头 |
| `--secret-ref <ref>` | — | 签名密钥引用（必填） |
| `--timeout <s>` | — | 单次超时 |
| `--retry-policy <json>` | 默认退避 | 重试策略 |
| `--allow-private-ip` | false | 允许私网（受限部署） |
| `--expected-status <csv>` | 2xx | 期望状态码 |

`verify`：email 校验域名（SPF/DKIM/DMARC 提示）；webhook 做连通性与签名自检。

**发件池**：

```text
acp-prod senders pools ls     [--type email|webhook] [分页]
acp-prod senders pools create --name <n> --type <type> --policy <policy> --senders <csv>
                              [--weight <key=n> ...] [--fallback <key>] [--file|--json]
acp-prod senders pools update <pool_id> [<字段>] [--if-match <etag>]
acp-prod senders pools delete <pool_id> [--yes]
```

`--policy`：`round_robin` / `weighted` / `least_used`；池内 `type` 一致。

**抑制名单** †：

```text
acp-prod senders suppressions ls     [分页]
acp-prod senders suppressions add    --address <email> [--reason <r>]
acp-prod senders suppressions remove <address> [--yes]
```

映射 `GET/POST/DELETE /v1/suppressions`；只有 `manual`/`source` 来源允许删除（[04 §2.7](04-api-contract.md)）。scope：`senders:*`。

### 12.2 `messages`

```text
acp-prod messages send --kind <email|webhook> (--sender <id>|--pool <id>) <target flags>
                       [--wait] [--idempotency-key <k>]
acp-prod messages get  --id <message_id>
acp-prod messages replay --id <message_id>
```

| 子命令 | 映射端点 | 说明 |
| --- | --- | --- |
| `send` | `POST /v1/messages` | `202`；`kind` 必须与 Sender 的 `type` 一致 |
| `get` | `GET /v1/messages/{id}` | 状态、尝试记录、投递事件；用 `--id` |
| `replay`† | `POST /v1/messages/{id}/replay`（[04 §2.7](04-api-contract.md)） | 以原 `message_id` 派生幂等键重发；用 `--id`，重复调用返回同一新消息的 duplicate，**不伪造成功** |

**email target**：`--to <csv>`、`--subject <s>`、`--text <t>` / `--text-file`、`--html <h>` / `--html-file`、`--reply-to <addr>`。

**webhook target**：`--payload <json>` / `--payload-file <path>`、`--header k=v ...`。

## 13. 通道（`channels`）

```text
acp-prod channels ls      [--kind <k>] [--status <s>] [分页]
acp-prod channels get     <channel_id>
acp-prod channels create  --kind <k> --name <n> [--plugin <name> [--plugin-version <v>]]
                          [--credential-ref <ref>] [--direction bidirectional|outbound_only]
                          [--config k=v ...] [--file|--json]
acp-prod channels update  <channel_id> [<字段>] [--if-match <etag>]
acp-prod channels delete  <channel_id> [--yes]
acp-prod channels start   <channel_id> [--wait]
acp-prod channels stop    <channel_id> [--reason <r>]
acp-prod channels health  <channel_id>

acp-prod channels bindings ls     [--channel <id>] [--session <id>] [分页]
acp-prod channels bindings get    <binding_id>
acp-prod channels bindings create --channel <id> --session <id> --target <platform-id>
                                  [--target-thread <ts>] [--direction inbound|outbound|both]
                                  [--allowlist <csv>] [--file|--json]
acp-prod channels bindings update <binding_id> [<字段>] [--if-match <etag>]
acp-prod channels bindings delete <binding_id> [--yes]
```

| 子命令 | 映射端点 |
| --- | --- |
| `ls/get/create/update/delete` | `/v1/channels`、`/v1/channels/{id}` |
| `start` / `stop` / `health` | `POST .../start`、`POST .../stop`、`GET .../health` |
| `bindings ...` | `/v1/channel-bindings`、`/v1/channel-bindings/{id}` |

`--plugin` 对应 `builtin` / `source` / `process` 插件模型；`--direction`：通道级 `bidirectional` / `outbound_only`，绑定级 `inbound` / `outbound` / `both`（[04 §3.5](04-api-contract.md)）。scope：`channels:*`。

## 14. 监督与升级

### 14.1 `escalations`

```text
acp-prod escalations ls      [--status open|resolved|expired|all] [--session <id>] [分页]
acp-prod escalations get     <escalation_id>
acp-prod escalations reply   <escalation_id> (--text <t> | --file <path>) [--source api|cli]
                             [--wait]
acp-prod escalations resolve <escalation_id> [--resolution <r>] [--yes]
acp-prod escalations reopen  <escalation_id> [--yes]
```

| 子命令 | 映射端点 | 说明 |
| --- | --- | --- |
| `ls` | `GET /v1/escalations?status=` | 默认 `open`（收件箱） |
| `get` | `GET /v1/escalations/{id}` | 通知记录、thread anchor |
| `reply` | `POST /v1/escalations/{id}/reply` | 以人的身份回复并唤醒会话；`--wait` 等到续跑结果 |
| `resolve` | `POST /v1/escalations/{id}/resolve` | 人工标记解决 |
| `reopen`† | `POST /v1/escalations/{id}/reopen` | 重新打开（可选） |

`reply` 能否唤醒取决于 `allow_resume_from_reply` 与会话是否可 resume；失败明确返回（不静默）。同会话最多一个 open escalation，旧的以 `superseded` 关闭（[15 §8](15-pause-vs-done.md)）。scope：`supervision:*`。

## 15. 平台命令

### 15.1 `agents` †

管理面（[04 §2.1](04-api-contract.md)）；注册 `argv` 仅管理员。

```text
acp-prod agents ls      [分页]
acp-prod agents get     --id <agent_id>
acp-prod agents catalog
acp-prod agents register --name <n> --command <cmd> [--args <a> ...] [--cwd <dir>]
                         [--access-mode <csv>] [--file|--json]
acp-prod agents update  <agent_id> [<字段>] [--if-match <etag>]
acp-prod agents delete  <agent_id> [--yes]
acp-prod agents probe   <agent_id>
```

| 子命令 | 映射端点 | Scope |
| --- | --- | --- |
| `ls` / `get` / `catalog` | `GET /v1/agents`、`/{id}`、`GET /v1/agent-catalog` | `sessions:read` |
| `register` / `update` / `delete` / `probe` | `POST` / `PATCH` / `DELETE` / `POST .../probe` | `admin:*` 或 `agents:write` |

`agents catalog` 读取 `GET /v1/agent-catalog`（内置适配器模板与命令可用性），供 `agents register` 参考。`agents probe` 检查已注册 agent 的可执行文件是否存在（不启动进程，不做 ACP 握手）；scope 见 [04 §2.1](04-api-contract.md)。

### 15.2 `mcp tokens`（CLI 与 API 已接线）

```text
acp-prod mcp tokens ls     [分页]
acp-prod mcp tokens create --scope <self|operator|admin> [--session <id>] [--ttl <dur>]
acp-prod mcp tokens revoke <token_id> [--yes]
```

映射 `/v1/mcp-tokens`（[09 §7](09-config-and-mcp.md)）；列表不返回明文；`create` 只返回一次。`--session` 绑定会话级 token。`mcp tokens ls/create/revoke` 已接线；`--ttl` 在 CLI 侧换算为 RFC3339 `expires_at`。

### 15.3 `usage`

```text
acp-prod usage show [--session <id>] [--agent <agent_id>] [--from <date>] [--to <date>]
                    [--group-by session|agent|day] [--limit <n>]
```

映射 `GET /v1/usage`；scope `usage:read`。返回行新增用量来源与成本可计算性字段：`tokens_reported`（false = agent 未上报 token，**不等于 0 消耗**）、`cached_input_tokens`、`context_reported`/`context_used`/`context_size`（ACP `usage_update` 上下文占用：已用/上限，单独列出；未上报为 `null`）、`model`/`provider`、`cost_usd`（仅在已上报且能查到单价时给出，否则 `null`）与 `cost_status`（`ok` / `unreported_tokens` / `no_pricing` / `invalid_pricing`）、`currency`/`pricing_source`/`pricing_fetched_at`。价目表见 `docs/14-config-reference.md §10.1`。`--session`/`--agent` 是服务端过滤（`session_id`/`agent_id`），`--agent` 取 `agent.id`；`--from`/`--to` 按 UTC 日期聚合。

### 15.4 `audit`

```text
acp-prod audit export [--from <rfc3339>] [--to <rfc3339>] [--type <t>]
                      [--actor <a>] [--resource <r>]
                      [--format json|ndjson] [--out <path>|-] [--limit <n>] [--all]
```

映射 `GET /v1/audit`；`--type` 是对 `action` 的大小写敏感子串过滤（审计行没有独立 type 列）；`--all` 沿 `next_cursor` 取完所有页，缺省只取一页；`--format ndjson` 每行一个对象，便于流式归档；`--out` 以 0600 写入。scope `admin:*`。导出默认脱敏，不含明文凭据（[14 §14](14-config-reference.md)）。

### 15.5 `events subscriptions`

```text
acp-prod events subscriptions <list|get|create|update|delete|test|deliveries>
                               [--id <id>] [--data <json>]
```

映射 `/v1/event-subscriptions`；写操作 `admin:*`，读 `events:read`。`create/update` 的 `secret` 是 `env:`/`file:` 引用。

### 15.6 `version` / `completion`

```text
acp-prod version [--short] [--json]
acp-prod completion <bash|zsh|fish|powershell>
```

`version --json` 输出 `{version, commit, build_date, go_version, api_protocol}`；`completion` 生成对应 shell 的补全脚本。

## 16. 退出码与错误

退出码以详设 [cli.md §3/§7](../detailed-design/cli.md) 为准（本文此前一版曾与之冲突，已按详设校正）。

| 码 | 含义 | 对应 HTTP |
| --- | --- | --- |
| 0 | 成功 | 2xx |
| 1 | 通用错误（未分类；5xx 有限重试后仍失败） | 5xx |
| 2 | 用法 / 参数错误、`400 invalid_filter`、`422` 校验失败 | 400 / 422 |
| 3 | 认证 / 授权失败 | 401 / 403 |
| 4 | 未找到 | 404（含跨环境隐藏） |
| 5 | 冲突 / 前置条件失败（`config_conflict` / `idempotency_conflict` / `If-Match` 412） | 409 / 412 |
| 6 | 限流 / 配额 | 429 |
| 7 | 网络 / 超时（含 `--wait-timeout`、连接失败） | — |

错误输出到 **stderr**，格式为 RFC 9457 `problem+json`，含 `code`、`detail`、`request_id`（[04 §1.6](04-api-contract.md)）。成功输出到 **stdout**。`--output json` 时成功与错误都保留 `request_id`，便于对账。

## 17. 幂等与重试

- 所有产生副作用的写命令自动生成 `Idempotency-Key`（UUIDv7），可用 `--idempotency-key` 覆盖（[04 §1.3](04-api-contract.md)）。
- 服务端作用域 `(workspace_id, method, path, key)`，保留 24 小时；同 key 同 body 返回首次响应（同资源 ID），同 key 异 body → `409 idempotency_conflict`（exit 5）。
- CLI 仅对 **5xx / 超时**以**同一 key** 有限重试（指数退避，默认 3 次）；4xx 不重试。`429` 按 `Retry-After` 有限重试后仍失败则 exit 6。
- Webhook delivery、出站消息、触发器运行有天然唯一键，不依赖该头（[04 §1.3](04-api-contract.md)）。
- `--wait` 的轮询只读，不消耗幂等键。

## 18. Profile 与凭据

- 文件：`~/.config/acp-prod/config.json`（建议 0600；`ACP_PROD_CONFIG`/`ACP_PROD_CONFIG_DIR` 可覆盖）；配置本身不含 token。
- 结构：

```json
{
  "profiles": {
    "default": {
      "api_url": "https://acp.example.com",
      "workspace": "ws_01J...",
      "env": "prod",
      "token_file": "~/.config/acp-prod/token"
    }
  }
}
```

- 当前构建仅支持 **0600 token_file**（强制）；keychain/OIDC login 未实现。token **不写 argv、不写日志、不写 shell history**；CI 用 `--token-stdin` 或 `ACP_PROD_TOKEN`（不推荐）。
- `--env` 必须与 token 绑定环境一致，否则 404；不存在“一把 key 跨环境”（[12 §6.4](12-access-plane.md)）。
- 优先级（flag > env > profile）见 §1；当前构建未实现 `login`/`logout`，profile 直接由上述配置文件提供。

## 19. 输出与脚本

- `--output json|table|yaml`；非 tty 默认 `json`，tty 默认 `table`。
- **稳定字段契约**：`json` 输出字段名与响应体一致（`id`、`status`、`created_at` 等），并附 `request_id`；不随版本改名，只做加法。
- 流式命令（`events tail --follow`、`audit export --format ndjson`）以 **NDJSON** 每行一个对象。
- 颜色仅在 tty 且未设 `--no-color` / `NO_COLOR` 时启用；解析用 `json`，不要解析 `table`。
- CI 友好：无交互、稳定输出、可 `--yes`、退出码区分类别；破坏性操作默认二次确认，`--yes` 跳过但审计仍记录。

## 20. 命令 ↔ API ↔ scope 映射矩阵

> scope 名以 [04 §1.2](04-api-contract.md) 为准；标识 `†` 的命令映射已有端点但不在 [12 §6.2](12-access-plane.md) 汇总树。审批与配置面在 [04 §1.2](04-api-contract.md) 未单列独立 scope，按部署归入 `supervision:*` / `admin:*`。

| 命令 | 方法 / 路径 | Scope |
| --- | --- | --- |
| `agents ls/get` | `GET /v1/agents`、`/v1/agents/{id}` | `sessions:read` |
| `agents register/update/delete/probe` | `POST/PATCH/DELETE /v1/agents`、`POST /probe` | `admin:*` / `agents:write` |
| `agents catalog` | `GET /v1/agent-catalog` | `sessions:read` |
| `keys ls/create/revoke`† | `/v1/keys`†（身份面） | `admin:*` |
| `whoami`† | `/v1/whoami`†（身份面） | token 自省 |
| `config get/export/status` | `GET /v1/config`、`/export`、`/status` | `admin:*` |
| `config validate/apply` | `POST /v1/config/validate`、`POST /v1/config/apply` | `admin:*` |
| `config resolve` | `POST /v1/config/resolve` | `admin:*` |
| `config rollback` | `POST /v1/config/rollback` | `admin:*` |
| `sessions ls/get/snapshot` | `GET /v1/sessions`、`/{id}`、`/snapshot` | `sessions:read` |
| `sessions create/delete/resume` | `POST/DELETE /v1/sessions`、`POST /resume` | `sessions:write` |
| `sessions complete`† | `POST /v1/sessions/{id}/complete` | `supervision:*` |
| `sessions supervision get/set`† | `GET/PUT /v1/sessions/{id}/supervision` | `supervision:*` |
| `turns create/cancel` | `POST .../turns`、`POST /v1/turns/{id}/cancel` | `turns:write` |
| `turns ls/get` | `GET .../turns`、`GET /v1/turns/{id}` | `sessions:read` |
| `events tail/history` | `WS /v1/ws`、`SSE`、`GET /v1/events` | `events:read` |
| `events subscriptions ...`† | `/v1/event-subscriptions` | `events:read`（读）/ `admin:*`（写） |
| `approvals ls/get/decide` | `/v1/approvals`、`/{id}/decide` | 审批面（`supervision:*` 视部署） |
| `triggers ls/get/create/update/delete` | `/v1/triggers`、`/{id}` | `triggers:*` |
| `triggers run/activate/deactivate/runs`† | `POST .../run`、`/activate`、`/deactivate`、`GET .../runs` | `triggers:*` |
| `webhooks endpoints ...` | `/v1/webhook-endpoints`、`/{id}`、`/rotate-secret` | `webhooks:*` |
| `webhooks deliveries .../replay` | `/v1/webhook-deliveries/{id}`、`/replay` | `webhooks:*` |
| `senders ...` / `pools ...` | `/v1/senders`、`/v1/sender-pools` | `senders:*` |
| `senders suppressions ...`† | `/v1/suppressions` | `senders:*` |
| `messages send/get/replay`† | `POST /v1/messages`、`GET /v1/messages/{id}`、`POST /v1/messages/{id}/replay` | `messages:write` |
| `channels ...` / `bindings ...` | `/v1/channels`、`/v1/channel-bindings` | `channels:*` |
| `escalations ls/get/reply/resolve/reopen` | `/v1/escalations`、`/{id}/reply`、`/resolve`、`/reopen` | `supervision:*` |
| `mcp tokens ...` | `/v1/mcp-tokens`（API + CLI 已接） | `admin:*` |
| `usage show` | `GET /v1/usage` | `usage:read` |
| `audit export` | `GET /v1/audit` | `admin:*` |
| `serve` / `gateway` / `db` / 独立 `acp-mcp` | 本地进程 | 本机权限 |

## 21. 验收

| 场景 | 期望 |
| --- | --- |
| 每个命令 `--help` | 显示语法、映射端点、scope、退出码 |
| 写命令重复执行同 `--idempotency-key` 同 body | 返回同一资源 ID，无重复创建 |
| 同 key 异 body | `409 idempotency_conflict`，exit 5 |
| 分页 `--limit/--after/--all` | 游标一致、无重复/遗漏 |
| 更新带错误 `--if-match` | `412 precondition_failed`，exit 5 |
| 未认证 / 缺 scope | 401 / 403，exit 3 |
| 跨环境 token | 404，exit 4 |
| 限流 | `429` + `Retry-After`，exit 6 |
| 5xx 重试后仍失败 | exit 1；连接失败 exit 7 |
| 超时 / `--wait-timeout` | exit 7 |
| 非 tty 默认输出 | 稳定 JSON + `request_id` |
| `events tail --follow` 断线 | 自动重连续传（`resume_from`），不丢不重 |
| `config apply --dry-run` | 不改变 generation |
| `delete/resolve/revoke` 无 `--yes` | 二次确认；`--yes` 跳过但审计有记录 |
| token / secret 出现位置 | 不出现于 argv、日志、`table` 输出；只在创建时返回一次 |

## 22. 交叉引用

- CLI 摘要与跨面一致性：[12 §6](12-access-plane.md)、[12 §7](12-access-plane.md)。
- 端点为唯一契约：[04 §1](04-api-contract.md)、[04 §2](04-api-contract.md)。
- 文件面与配置 / MCP 端点：[09 §3](09-config-and-mcp.md)、[09 §7](09-config-and-mcp.md)。
- 环境变量与优先级：[14 §13](14-config-reference.md)。
- 监督策略与暂停判定：[15](15-pause-vs-done.md)、[03 §7](03-domain-model.md)。
- “CLI 不新增服务端能力”：[08 ADR-003](08-risks-and-decisions.md)。
- 网关与实时通道：[02 §3.7](02-architecture.md)。
