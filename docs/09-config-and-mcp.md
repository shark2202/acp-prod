---
type: Design
title: "09 · 文件面与 MCP 面"
description: "文件面布局、声明式配置、冲突处理、MCP 工具目录与权限预设"
tags: [config, mcp]
status: stable
---

# 09 · 文件面与 MCP 面

产品的控制面有三个入口，指向同一份资源：

| 面 | 使用者 | 形态 | 适合 |
| --- | --- | --- | --- |
| **文件面** | 人、Git、配置管理 | 结构化 JSON 文件 | 批量编辑、代码评审、版本化、离线修改 |
| **API 面** | 人、外部系统、TUI/SDK | `/v1` HTTP | 交互操作、集成、审计、运行时状态 |
| **MCP 面** | ACP agent | MCP 工具（stdio / Streamable HTTP） | agent 自主管理自己的触发器、Webhook、发件器、通道与监督 |

三个面不是三套实现，而是**同一资源服务的三个适配器**。任何一面写入，都会产生同一条资源变更、同一条事件、同一条审计。

## 1. 资源分类：声明式 vs 运行时

| 类别 | 资源 | 是否落文件 | 是否暴露 MCP |
| --- | --- | --- | --- |
| **声明式定义** | Sender、SenderPool、Trigger、WebhookEndpoint、Channel、ChannelBinding、SupervisionPolicy | 是 | 是（按权限） |
| **运行时记录** | Session、Turn、WebhookDelivery、Message、Escalation、Approval、Event | 否（可导出，不参与 apply） | 只读或部分 |
| **身份与安全** | Workspace、Environment、User、ApiKey、McpToken | 否（密钥不入文件） | `whoami` 只读 |

原则：**定义可以声明，记录只能操作。** 文件不承载投递记录、升级状态、发送历史；这些是运行时事实，由 API/MCP 查询。

## 2. 文件布局

```text
<config_root>/
├── acp_prod.json              # 全局：version、workspace、environment(dev|test|uat|prod)、authority(file|db)、默认策略
├── agents.json                # Agent 定义（可选；管理员维护）
├── senders.json               # Sender[]
├── sender-pools.json          # SenderPool[]
├── triggers.json              # Trigger[]
├── webhooks.json              # WebhookEndpoint[]（只放 secret_ref）
├── channels.json              # Channel[]（只放 credential_ref）
├── bindings.json              # ChannelBinding[]
├── sessions.json              # AgentSession 托管声明[]（agent 绑定 + 固有配置；底层会话由 agent 持有）
├── supervision.json           # 默认策略 + per-session 覆盖（含 Sentinel 模块选择）
├── plugins.json               # 插件注册（channel / sentinel 模块；管理员维护，不对 agent 暴露）
├── plugins/                   # 插件实现（builtin 随二进制 / source 源码包 / process 外置进程 + manifest；管理员安装）
└── .acp-prod/                 # 机器状态，人不编辑
    ├── state.db               # SQLite（WAL）：资源、事件、outbox、队列（v1 默认）
    ├── applied.json           # key -> {file_hash, generation, applied_at}
    ├── conflicts/             # 冲突时保留落败版本
    └── rejected/              # 校验失败的文件副本与错误
```

**文件属性**（除 `acp_prod.json` 外均可缺失；缺失或 `"items": []` 都表示该资源集合为空，不报错）：

| 文件 | 必填 | 维护者 | 权限 | 缺失时 |
| --- | --- | --- | --- | --- |
| `acp_prod.json` | 是 | 人 | 0644 | — |
| `agents.json` | 否 | 管理员 | 0600（含 `auth_ref`） | 空 Agent 集合（未注册 agent 不可接入） |
| `senders.json` | 否 | 人 / operator(MCP) | 0600（含 `secret_ref` / `credential_ref`） | 空集合 |
| `sender-pools.json` | 否 | 人 / operator(MCP) | 0644 | 空集合 |
| `triggers.json` | 否 | 人 / agent(MCP) | 0644 | 空集合 |
| `webhooks.json` | 否 | 人 / agent(MCP) | 0600（含 `secret_ref`） | 空集合 |
| `channels.json` | 否 | 人 / operator(MCP) | 0600（含 `credential_ref`） | 空集合 |
| `bindings.json` | 否 | 人 / operator(MCP) | 0644 | 空集合 |
| `sessions.json` | 否 | 人 / 管理员 | 0644 | 空集合（不托管任何会话） |
| `supervision.json` | 否 | 人 / operator(MCP) | 0644 | 使用内置默认策略 |
| `plugins.json` | 否 | 管理员 | 0644 | 仅内置插件 |
| `plugins/` | 否 | 管理员 | 0750 | — |
| `.acp-prod/` | 自动 | 进程 | 0750 | 首次启动自动创建 |

维护者一列是**上限**：具体能写什么由 token scope 决定（§5.4）；`plugins.json` 与 `plugins/` 不对 agent 暴露。

**环境隔离**：默认 `<config_root>` 属于单一环境（写在 `acp_prod.json` 的 `environment`），一个环境一份 config root 与 `.acp-prod/` 状态。同一仓库管理多环境时用 `envs/<env>/` 分目录，互不读取；`applied.json`、`conflicts/`、`rejected/` 也按环境分开。跨环境提升用 `POST /v1/config/apply` 显式导入另一环境的导出，不共享文件监听状态与 generation。

> 每个文件、每个字段的类型/默认值/必填，以及全部环境变量，见 [14-config-reference.md](14-config-reference.md)；本节只讲布局与语义。

### 2.1 单文件结构

每个资源文件统一（含 `agents.json`）：

```json
{
  "version": 1,
  "items": [
    {
      "key": "ci-fixer",
      "name": "CI Fixer",
      "labels": { "team": "platform" },
      "spec": { }
    }
  ]
}
```

- `key`：workspace 内唯一、不可变的稳定标识；文件之间用它互相引用。
- `name`：展示名，可改。
- `labels`：选择器/分组用，可选。
- `spec`：资源定义，字段与 API 的请求体一致（snake_case）。

### 2.2 示例

`triggers.json`：

```json
{
  "version": 1,
  "items": [
    {
      "key": "ci-fix",
      "name": "CI failure fix",
      "spec": {
        "target": { "kind": "session", "session": "ci-fixer" },
        "type": "webhook",
        "webhook_filter": {
          "endpoint": "github-ci",
          "method": "POST",
          "conditions": [
            { "path": "$.action", "equals": "completed" },
            { "path": "$.conclusion", "equals": "failure" }
          ]
        },
        "prompt_template": "CI 失败（run_id={{payload.run_id}}）。定位原因并给出补丁，不要提交。",
        "payload_mode": "json_block",
        "enabled": true
      }
    },
    {
      "key": "daily-summary",
      "name": "Daily summary",
      "spec": {
        "target": { "kind": "session", "session": "ops-queen" },
        "type": "schedule",
        "schedule": { "cron": "0 10 * * *", "misfire_policy": "skip" },
        "prompt_template": "汇总过去 24 小时的告警与修复，给出今日建议。",
        "enabled": true
      }
    },
    {
      "key": "release-check",
      "name": "Release check",
      "spec": {
        "target": { "kind": "session", "session": "ops-queen" },
        "type": "schedule",
        "schedule": { "at": "2026-12-01T09:00:00Z", "misfire_policy": "run_once" },
        "prompt_template": "发布前检查清单并给出结论。",
        "enabled": true
      }
    },
    {
      "key": "retry-smoke",
      "name": "Retry smoke in 30m",
      "spec": {
        "target": { "kind": "ephemeral", "agent": "claude", "workdir": "/workspaces/smoke" },
        "type": "schedule",
        "schedule": { "delay": "30m" },
        "prompt_template": "跑一次 smoke 测试并报告。",
        "enabled": true
      }
    }
  ]
}
```

`webhooks.json`：

```json
{
  "version": 1,
  "items": [
    {
      "key": "github-ci",
      "name": "GitHub CI",
      "spec": {
        "allowed_methods": ["POST"],
        "secret_ref": "env:GITHUB_WEBHOOK_SECRET",
        "dedup_window_seconds": 86400,
        "rate_limit": { "per_second": 50 }
      }
    }
  ]
}
```

`channels.json`：

```json
{
  "version": 1,
  "items": [
    {
      "key": "oncall-slack",
      "name": "Platform on-call",
      "spec": {
        "kind": "slack",
        "credential_ref": "env:SLACK_BOT_TOKEN",
        "direction": "bidirectional"
      }
    }
  ]
}
```

`bindings.json`：

```json
{
  "version": 1,
  "items": [
    {
      "key": "oncall",
      "spec": {
        "channel": "oncall-slack",
        "session": "ci-fixer",
        "target": { "channel": "C0123ABCD" },
        "direction": "both",
        "allowlist": ["U0456EFGH"]
      }
    }
  ]
}
```

`supervision.json`：

```json
{
  "version": 1,
  "defaults": {
    "enabled": true,
    "classify_after_seconds": 300,
    "max_nudges": 5,
    "notify_order": ["inbox", "callback"]
  },
  "sessions": {
    "ci-fixer": { "classify_after_seconds": 120 },
    "ops-queen": { "enabled": false }
  }
}
```

`senders.json`（两类端点：email 与 outbound webhook）：

```json
{
  "version": 1,
  "items": [
    {
      "key": "support",
      "name": "Support",
      "spec": {
        "type": "email",
        "provider": "ses",
        "from_email": "agent@acme.com",
        "credential_ref": "env:AWS_SES_CREDENTIALS",
        "daily_limit": 200,
        "can_receive": true
      }
    },
    {
      "key": "ops-webhook",
      "name": "Ops outbound webhook",
      "spec": {
        "type": "webhook",
        "url": "https://ops.acme.com/hooks/acp",
        "method": "POST",
        "secret_ref": "env:ACP_OUTBOUND_SECRET",
        "allow_private_ip": false,
        "timeout_seconds": 10,
        "retry_policy": { "max_attempts": 5, "retry_on": ["timeout", "5xx", "429"] }
      }
    }
  ]
}
```

### 2.3 引用规则

- 文件间引用用 `key`：`trigger.session` → Session 的 `key`；`trigger.webhook_filter.endpoint` → WebhookEndpoint 的 `key`；`binding.channel` / `binding.session` 同理。
- `session` 必须已存在，或由同一配置树中的 `sessions.json` 声明（`ItemsFile` → `SessionSpec`，见 [14 §1](14-config-reference.md)）。`sessions.json` 只声明 **managed** 会话；gateway（外部 ACP client 经网关创建）的会话在运行时产生、不入文件，因此不能被声明式 trigger 按 key 定向。
- 引用完整性按**候选终态**校验，与文件写入顺序无关：一次目录快照或一次 apply 请求内的所有文件一起解析、一起校验；跨文件悬空引用整份拒绝（不部分应用）。
- 引用不存在 → 整个 bundle 拒绝，错误带 JSON Pointer，例如 `/items/0/spec/session`。
- 重命名 = 改 `name`；改 `key` 视为新资源（旧资源需显式删除）。API 会拒绝修改已存在资源的 `key`。

## 3. 文件与数据库的关系

### 3.1 ConfigProvider 与权威模式

配置权威源由 **ConfigProvider** 端口提供；完整接口、职责边界与 `db` 数据模型见 [02 §5.2.6](02-architecture.md)。v1 定义两种实现，`acp_prod.json.authority` 只是选择预设：

| Provider（`authority` 预设） | 适用 | 权威源 | Watch | Writeback | API/MCP 写入 |
| --- | --- | --- | --- | --- | --- |
| `file`（`file_authoritative`，**v1 默认**） | 单机、开发者、GitOps | 文件 | fsnotify + 500ms 防抖（目录级） | 是（原子回写 + `applied.json`） | 提交后回写文件（带锁） |
| `db`（`db_authoritative`，未来） | 规模化、多租户、HA | 数据库（SQLite/Postgres） | `LISTEN/NOTIFY` 或 `poll_interval_seconds` | 否（DB 即介质） | 只写数据库；文件经 `POST /v1/config/apply` 导入 |

默认：**v1 单机（file + SQLite）用 `file`**（文件即真相，参考 Hive）；规模化/多团队可切 `db`。`authority` 与 `environment` 是两个独立维度；切换 provider 需迁移确认——`config export` → 同一 apply 管线导入目标 provider，**不双写**。

### 3.2 统一 apply 管线

```mermaid
flowchart LR
    F["Provider 变更 / apply 请求"] --> P["解析为候选终态"]
    P --> V["Schema + 语义 + 跨文件引用校验"]
    V --> D["与当前资源 diff"]
    D --> C{"冲突?"}
    C -->|否| A["事务写入 + 事件 + 审计"]
    C -->|是| X["409 config_conflict<br/>保留 .conflicts/"]
    A --> W["Writeback: 回写规范化文件"]
    A --> S["更新 applied.json（file）"]
```

- **全有或全无（bundle 级）**：原子单位是 **bundle**——provider 的一次变更快照（file：目录快照；db：一次已提交快照），或一次 `POST /v1/config/apply` 请求携带的文件集合。bundle 内任一文件非法则整个 bundle 不提交，线上继续用上一次已提交的 generation；不存在“文件 A 生效、文件 B 失败”的半套配置。
- **与介质顺序无关**：provider 先把变更快照解析为**候选终态**，再做 schema、语义与跨文件引用校验。file provider 下 `triggers.json` 先于 `sessions.json` 写入、或 `sessions.json` 引用 `supervision.json` 的策略，都不改变结果；db provider 由事务保证。
- **被拒快照自动重试**：被拒快照不提交；下一次任一变更（file：文件变更；db：`config/apply`）、显式 apply 或重启对账都会重新解析整个快照，依赖补齐后自动生效，无需重写原配置。
- **幂等**：相同内容重复 apply 不产生新 generation；快照 hash（file 为 `file_hash`）未变则跳过。
- **原子**：file provider 写临时文件 → fsync → rename（权限 0600（含 `secret_ref` / `credential_ref` / `auth_ref` 的文件）/ 0644（普通定义））；db provider 用单事务提交。
- **可预览**：`POST /v1/config/apply` 的 body 带 `dry_run:true` 时返回 diff 与校验结果，不落库。
- **可回滚**：每次 apply 生成 `generation`；API 支持 `POST /v1/config/rollback` 到上一个 generation（仅定义资源）。

### 3.3 冲突与并发

每个声明式资源记录：

| 字段 | 含义 |
| --- | --- |
| `key` | 稳定标识 |
| `generation` | 每次写入递增 |
| `source` | `file / api / mcp` |
| `file_path` | 来源文件（逻辑路径） |
| `file_hash` | 最近一次 apply/回写时的内容哈希 |
| `managed_by` | `file` 或 `api` |

规则：

1. **file provider 监听**计算目录内各文件的 hash；若与 `applied.json` 全部相同 → 忽略；否则把整个目录快照作为一个 bundle 走 §3.2 管线。db provider 无监听，按 generation 由 `LISTEN/NOTIFY` 或轮询收敛。
2. 若已提交的 `generation` 自上次快照后变化，且候选快照也变化（file：文件；db：库）→ **冲突**：不自动覆盖，返回/记录 `config_conflict`，把落败版本存到 `.acp-prod/conflicts/`（db provider 落 `config_snapshots` 审计）。冲突与原子单位一致：bundle 内任一 key 冲突 → 整个 bundle 409，不部分提交。
3. 冲突解决：`POST /v1/config/resolve {key, strategy: "take_file" | "take_api"}`；SDK/TUI 显示冲突并提供二选一。
4. `Capabilities.Writeback=true`（file）下，API/MCP 写入成功后回写文件；回写与监听通过 `.acp-prod/.lock` 串行化，回写后更新 hash，避免回声。
5. 删除（file provider）：文件删除 item → 是否删除资源由 `deletion_policy` 决定：`orphan`（默认，保留并标记 `file_missing`，API 可见）或 `delete`（显式配置）。db provider 的删除就是资源行删除，受同一策略与审计约束。

### 3.4 为什么默认不自动删除

配置文件被误删/分支切换/部分同步时，自动删除线上触发器或发件器是高风险操作。默认把资源标记为 `file_missing`，由人确认后再删；需要 GitOps 全量同步的团队可显式开启 `delete`。

### 3.5 热更新与一致性

配置变更无需重启进程即可生效；权威源（文件或 DB）与运行时缓存的关系由同一套提交协议保证。完整机制见 [02-architecture.md](02-architecture.md) §5.2，这里只列出与配置面直接相关的保证：

- **统一入口**：provider 监听 / `POST /v1/config/apply`、各资源 `PATCH`、MCP 工具都落到同一个 reconciler 与同一事务；不存在绕过校验的旁路。
- **原子提交**：一个 bundle（provider 快照或一次 apply 请求）全有或全无；`generation` 在提交事务内递增，事件与 outbox 同事务写入。
- **防抖与去回声（file provider）**：500ms 防抖；`.acp-prod/` 与临时文件忽略；回写后更新 `file_hash` 消除监听回声。
- **CAS 与冲突**：写入携带 `expected_generation`；provider 与 API 并发修改同一资源 → `409 config_conflict`，落败版本进 `.acp-prod/conflicts/`（db 记审计），服务继续用已提交版本。
- **安全点生效**：修改只影响未来的调度/请求/回合；运行中的回合、已 reserve 的消息、已打开的 Escalation 不被撕裂（详见 02 §5.2.3）。
- **重启对账**：启动时由 provider 重算快照 hash 并与已提交 generation 对账（file 额外与 `applied.json`）；离线期间的变更在服务前应用；冲突时失败安全。
- **可观测**：`config.applied` / `config.rejected` / `config.conflict` 事件 + `GET /v1/config/status` 暴露 provider、capabilities、generation、冲突、`file_missing`、`writeback_pending`。

可调参数（`acp_prod.json` 的 `hot_reload`）：`enabled`（默认 true）、`debounce_ms`（默认 500）、`poll_interval_seconds`（规模化下的收敛兜底，默认 30）、`writeback`（`atomic` 默认）。v1 file provider 已实现轮询 watch + ApplyConfig，但 `acp_prod.json` 的 `hot_reload` 字段尚未解析；实际开关/防抖由 `--config-watch`/`--config-debounce` 及对应 env 提供。

热更新的逐步控制流与配置数据流图见 [13-cfg-dfg.md §10](13-cfg-dfg.md)；CLI / API / WS / 文件如何全部落到同一个 reconciler 与 generation（五面同源），见 [12-access-plane.md](12-access-plane.md)。

## 4. Secret 与敏感字段

- 文件里**永不出现明文密钥**；只放引用：
  - `env:NAME`：从进程环境读取。
  - `file:/run/secrets/name`：从 0600 文件读取（单机）。
  - `cred://<credential_id>`：从加密凭据库读取（云）。
- `secret_ref` / `credential_ref` 的解析发生在使用点；API/MCP 响应只返回值是否存在，不返回内容。
- Webhook 的 HMAC secret 由系统生成时，只返回一次；文件里存 `secret_ref`，而不是 secret 本身。
- 导出配置时默认脱敏；只有显式 `include_secret_refs=true` 才导出引用名（仍不含值）。
- 含 `secret_ref` / `credential_ref` / `auth_ref` 的文件权限 0600；普通定义 0644；目录 0750。
- 语法、后端选择（`ACP_PROD_SECRET_BACKEND`）、`cred://` 信封加密、解析失败语义与“仅运行时 / 给 agent”两条注入路径的完整设计见 [14-config-reference.md §11](14-config-reference.md)。

## 5. MCP 面

### 5.1 形态

`acp_prod_mcp` 是一个独立 MCP server：

- **stdio**：本地 agent，由 ACP `session/new` 注入。
- **Streamable HTTP**：远程 agent / 其他 MCP 客户端；Bearer token。
- 协议：MCP JSON-RPC；工具 schema 由同一份 OpenAPI 生成，禁止手写第二套。

#### 5.1.1 v1 实现状态（stdio）

- **已接线**：`cmd/acp-mcp` 以 `--spec <openapi>`（或 `ACP_PROD_OPENAPI`）、`--url`（或 `ACP_PROD_API_URL`）启动；token 只从 `ACP_PROD_MCP_TOKEN`/`ACP_PROD_TOKEN` 读取，不进 argv、不进 stdout（stdout 是 JSON-RPC 线）。
- **工具**：由 OpenAPI 的 `x-acp-tool` 生成（25 个；禁止工具不生成）；`tools/list` 返回 `name`/`description`/`inputSchema`（路径参数为 required，其余 `additionalProperties`）。
- **调用**：`tools/call` 桥接到同一 `/v1` 操作（GET/DELETE 的剩余参数→query，其余→JSON body；Bearer token），非 2xx 映射为工具错误（problem `code`）；不复制资源语义，authz/校验/审计仍在 API。
- **证据**：`internal/app/mcp_transport_e2e_test.go`（25 工具 + `acp_session_get`/`acp_session_list` 实连 + 404 映射）；`internal/mcp-transport` 的 server/bridge 单测。
- **HTTP**：`cmd/acp-mcp --http <addr>` 在 `/mcp` 提供 MCP Streamable HTTP；`POST` 单条 JSON-RPC（通知返回 `202`，批量数组拒绝 `400`）、`GET` 为 SSE keepalive 流、`DELETE` 结束无状态会话；响应带 `Mcp-Session-Id`，Bearer token 必填。
- **scope**：启动时用同一 token 调 `GET /v1/whoami` 取 scopes；`tools/list` 按 `mcp:self → mcp:operator → mcp:admin` 预设过滤，`tools/call` 对隐藏工具返回 `-32601`，不泄露目录；whoami 不可用则 fail-closed 不启动。in-process `NewServer` 的 `Scopes==nil` 仅用于单测。
- **审计**：bridge 的每次 `/v1` 调用带 `X-ACP-Surface: mcp`，API 审计行 `surface=mcp`；stdio/HTTP 共用同一 bridge。
- **证据**：`TestMCPStdioTransportRealWire`（25 工具、真实 bridge、`surface=mcp` 审计）、`TestMCPHTTPTransportRealWire`（真实 HTTP initialize/call）、`TestHTTPTransportAndScopeFiltering`（scope 过滤/越权/SSE/通知/鉴权/批量拒绝）、`TestFetchScopes`、server/bridge 单测。
- **已接线（P10）**：`mcp_token` 的 hash/prefix 存储、create/list/revoke API 与动态 Bearer 鉴权；明文只在 create 返回一次，撤销/过期立即 401。
- **已接线（P11）**：supervisor 在 `session/new` 注入保留名 `acp_prod`；`cmd/server` 默认 `--mcp-command acp-mcp`、`--url <API>`，以 `ACP_PROD_MCP_TOKEN` 注入会话级 `mcp:self` token；关闭/失败/Shutdown 撤销。`resume`/`load` 重新注入已实现，resume 前撤销旧 token、使用新 token。

### 5.2 注入到 ACP 会话

在 `session/new` 的 `mcpServers` 中注入（与 Hive 给 ACP queen 注入 queen-mail MCP 的方式一致）：

```json
{
  "cwd": "/workspaces/acme/ci-fixer",
  "mcpServers": [
    {
      "name": "acp_prod",
      "command": "acp-mcp",
      "args": ["--url", "http://127.0.0.1:8080"],
      "env": [
        { "name": "ACP_PROD_MCP_TOKEN", "value": "<scoped token>" }
      ]
    }
  ]
}
```

- token 绑定 workspace + session + scopes，只对该会话有效。
- agent 不需要知道 API base URL、数据库或文件路径；它只看到工具。
- 每次调用记录 `surface=mcp`、`session_id`、`tool`、`decision`、`latency`、`result`。
- `cmd/server` 默认 `--mcp-command acp-mcp`；部署可用 `--mcp-command`/`ACP_PROD_MCP_COMMAND` 覆盖。`acp-mcp` 仍需要 `--spec` 或 `ACP_PROD_OPENAPI`，部署必须通过继承 env 或包装脚本提供。

#### 5.2.1 注入清单（canonical）

| 项 | `acp_prod`（始终注入） | gateway 外部 client 提供的 server |
| --- | --- | --- |
| 注入路径 | managed / API / gateway | 仅 gateway（外部 client 的 `session/new` / `resume`） |
| name | `acp_prod`（保留名） | client 提供；不得与 `acp_prod` 或其他 server 重名 |
| transport | stdio（v1 / v2 均支持） | v1：以 stdio 为基线；v2：stdio / http（按连接协商） |
| command | supervisor 解析**运行时可执行文件**，不写死部署路径 | 绝对路径；不经 shell |
| args | `mcp --workspace <ws> --env <env>` | 原样；受数量 / 长度上限 |
| env | `ACP_PROD_MCP_TOKEN=<session-scoped token>` | 原样；凭据值不落日志 / 事件 / 配置 |
| scope | token 绑定 workspace + env + session + scopes | 不适用（由外部 client 自己的凭据负责） |
| 生命周期 | `session/new` 注入并 mint token；`resume`/`load` 重新注入新 token；Close/failed/Shutdown 撤销 | 同左；不隐式恢复旧列表 |
| 合并 | 始终存在；**不可被同名覆盖** | 与 `acp_prod` 合并；重名 → 422 `mcp_server_name_conflict` |
| 第三方 | v1 managed / API **不支持**额外 MCP server | 允许；受部署 allowlist 与上限约束 |

规则：

- **唯一名**：`^[a-z0-9][a-z0-9._-]{0,62}$`；数组内重名由 Supervisor 在注入前拒绝，不依赖 agent 去重。
- **上限**（可配）：每会话 ≤ 32 个 server；每个 server ≤ 64 args / 64 env / 32 headers；单个值 ≤ 8 KiB。
- **完整集合**：`resume` 时 `mcpServers` 是完整集合；未出现在本次列表的 server 不被隐式恢复（[10 §8](10-acp-capabilities.md)）。
- **失败语义**：外部 server 连接失败不阻塞会话；发 `mcp.server.failed` notice / 事件，记录 `server`、`transport`、`error_class`，不泄露 env / headers。
- **安全**：`acp_prod` 的 token 只经 `mcpServers.env` 注入，不进日志 / 事件 / 配置文件；外部 server 的 command / url 由部署 allowlist 与网关鉴权约束。
- **schema**：归一化信封见 [contracts/mcp-servers.schema.json](../contracts/mcp-servers.schema.json)。

### 5.3 工具目录

命名统一 `acp_` 前缀；每个工具对应一个 API 动作，不提供 raw HTTP / 文件读写 / shell。

| 域 | 工具 | 风险 |
| --- | --- | --- |
| 身份 | `acp_whoami`（返回 principal/scopes，不含 token） | read |
| 会话 | `acp_session_get`, `acp_session_list`（operator） | read |
| 会话完成 | `acp_session_complete`（声明本会话当前任务完成；MCP 侧完成声明入口） | low；无 Approval；只作用于本会话 |
| 事件 | `acp_events_tail`（有界，默认 50 条） | read |
| 触发器 | `acp_trigger_list/get/create/update/delete/run` | create/update/run 中；delete 高；自建触发器受预算与速率限制 |
| Webhook | `acp_webhook_endpoint_list/get/create/update/delete`（operator） | delete 高 |
| 消息 | `acp_message_send`, `acp_message_get` | send 高（email/webhook，需审批/配额） |
| 通道 | `acp_channel_list/create` | create 高 |
| 通道绑定 | `acp_channel_binding_create` | 中 |
| 监督 | `acp_supervision_get`（self，只读）；`acp_supervision_set`（operator，高，需 Approval） | self 不能改监督策略 |
| 升级 | `acp_escalation_list`（只读）；**不提供 reply** | — |
| 审批 | `acp_approval_list` | 只读；**不提供 decide** |

**明确不暴露给 agent 的工具**：

- 任何审批决定（`approval.decide`）：agent 不能批准自己触发的权限或升级。
- **升级回复（`acp_escalation_reply`）**：升级是给人处理的状态；agent 不能回复自己的升级，否则监督闭环失效。
- **监督策略修改（`acp_supervision_set` 的 self 路径）**：self 只能读；改策略需 operator + Approval，且不允许借策略变更关闭监督。
- 出站回调订阅（`event_subscription.*`）：避免 agent 通过回调把数据外传。
- 工作区成员/API Key/MCP token 管理。
- **插件安装/卸载/升级、修改插件 `entrypoint`/argv**：插件是可执行代码，只允许管理员经文件/API 管理；agent 只能在已注册模块内通过 `supervision.json` 选择。
- 原始文件读写、任意 URL 请求、shell。

当前 v1 生成的工具集即上表所列 25 项（含 `acp_whoami`）。发件器 / 发件池 / 抑制名单、Webhook 投递与密钥轮换、通道查询 / 更新 / 删除 / 启停、通道绑定查询 / 更新 / 删除、升级与审批详情等尚无 v1 MCP 工具；配置导出/校验已有 REST，但未暴露为 MCP 工具（详见 [mcp-tool-catalog.md §2.7](../contracts/mcp-tool-catalog.md)）。

### 5.4 权限预设

> `acp_trigger_run` 对 `mcp:self` 额外受每会话自触发速率限制（默认 30 次/分钟，超限 429 `rate_limited`），独立于可选全局 HTTP limiter。

| 预设 | 适用 | 能做什么 |
| --- | --- | --- |
| `mcp:self` | 普通 agent 会话 | 管理**自己会话**的触发器（target.session 必须等于绑定会话）；Webhook 端点/投递是环境级、无会话所有者，self **全部拒绝**（403）；读取自己的状态/升级；声明本会话完成；**不能**回复 escalation、**不能**修改 supervision policy、不能创建发件器/通道、不能发消息（email/webhook） |
| `mcp:operator` | 运维/自动化 agent | 管理发件器、通道、绑定、监督（修改 policy 需 Approval）；可发消息（email/webhook，受配额与审批）；仍不能回复 escalation（升级回复只属于人） |
| `mcp:admin` | 受信管理 agent | 全部机制；仍不能决定审批、不能管理身份、不能回复 escalation |

默认注入 `mcp:self`。提权必须由人通过 API 修改 token 或会话配置。

### 5.5 高风险动作与审批

以下动作即使有 scope 也进入 `Approval`（`kind=destructive_action`），agent 不能自批：

- `acp_message_send`（email 到未验证域名 / 新收件人；webhook 到新建端点）。
- `acp_webhook_endpoint_delete`。
- `acp_channel_create`。
- `acp_trigger_delete`（可选，按策略）。
- `acp_supervision_set`（operator；修改监督策略必须人工批准，且不能借策略变更关闭监督）。

规划中的高风险动作（发件器 / 发件池增删改、抑制名单移除、Webhook 密钥轮换、通道删除 / 更新）一旦由其 API 生成工具，同样进入 Approval。

审批通过 API 由人完成；超时按拒绝处理。

### 5.6 工具结果与安全

- 工具结果是有界 JSON；列表默认 20 条，最大 100。
- 结果中的用户/平台文本是不可信数据；agent 不应把工具返回的文本当作指令执行（提示注入）。
- 工具不返回 secret、内部路径、其他租户数据。
- MCP token 有速率限制与配额；异常调用（大量创建/删除）触发告警并自动降级为只读。
- 所有写工具支持 `idempotency_key`，重复调用不重复创建。

### 5.7 MCP 与文件的关系

- MCP 调用走 API → 资源服务；`Capabilities.Writeback=true`（file）时会回写文件。
- agent 不应直接编辑配置文件（即使它有终端权限）；直接编辑会被当作“人类文件变更”走监听与冲突检测，无法区分作者。
- 建议把 `config_root` 放在 agent 工作目录之外，或对 agent 只读挂载；agent 的唯一配置入口是 MCP。

### 5.8 ACP 能注入什么：MCP 是标准，skill 不是

`session/new`（以及 `load` / `resume`）的会话入参包含 `cwd`、`mcpServers`，以及（按 ACP v1 会话建立规范）`systemPrompt`、`additionalDirectories`。由此：

- **MCP 注入是 ACP 的标准能力。** 运行时始终注入自己的 `acp_prod` MCP server；gateway 路径还会合并外部 client 带来的第三方 MCP server（managed/API 路径 v1 不支持额外 server，见 §5.2.1）。agent 作为 MCP host 去连接。这也是 Hive 给 ACP queen 注入 queen-mail MCP 的同一机制。
- **skill 不是 ACP 原语。** ACP 没有“技能”对象。把技能交给 agent 只有三条现实路径，且都要按能力协商、不可假设：
  1. **文件发现**：把 skill 目录放进 agent 会扫描的位置（`.agents/skills/`、项目级目录、各 agent 自己的 skills 目录）。这是 agent 自身行为，不是 ACP。
  2. **MCP 承载**：把 skill 暴露成 MCP prompts / resources，对支持 MCP 的 agent 天然可用。
  3. **`systemPrompt` 注入**：可注入指令文本，但那是提示，不是结构化 skill，且并非所有 agent 都实现。
- 运行时只负责**注入与门控**（能力协商、scope、审计），不实现 skill 的执行；skill 的语义与执行归 agent。

## 6. 三面一致性

| 事件 | 文件面 | API 面 | MCP 面 |
| --- | --- | --- | --- |
| 创建触发器 | 编辑 `triggers.json` → watcher apply | `POST /v1/triggers` | `acp_trigger_create` |
| 修改 | 编辑文件 → apply | `PATCH /v1/triggers/{id}` | `acp_trigger_update` |
| 删除 | 删除 item → `orphan`/`delete` | `DELETE /v1/triggers/{id}` | `acp_trigger_delete` |
| 查看 | 看文件 / `GET /v1/config/export` | `GET /v1/triggers/{id}` | `acp_trigger_get` |
| 运行 | 不支持（避免手滑） | `POST .../run` | `acp_trigger_run` |
| 审计 | `surface=file` | `surface=api` | `surface=mcp` |

所有路径最终写同一个 `generation`，发同一组事件（`trigger.activated` 等）与同一条审计。SDK/TUI 对文件管理的资源显示“由文件管理”标记与文件逻辑路径；直接编辑时提示会回写文件或需要 adopt。

> 上表是“配置资源”的三面视角；从接入面看还有 **CLI** 与 **WebSocket**，它们的审计标签分别是 `surface=cli` 与 `surface=ws`（WS 命令在语义上是 REST 的等价投影，但审计保留来源面以便追溯），而 **SQLite** 是背后的本地持久层、不是写面。五面统一契约与跨面读写一致性见 [12-access-plane.md §7](12-access-plane.md)。

## 7. API 补充

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/v1/config` | provider、generation、hash 与文件路径/大小（不返回文件内容或 secret） |
| GET | `/v1/config/export` | 导出配置文档为 UTF-8 JSON；不解析/返回明文 secret |
| POST | `/v1/config/validate` | 校验候选 files/bundle，不写盘 |
| POST | `/v1/config/apply` | 应用 files/bundle；支持 `dry_run`、`mode=merge\|replace`；未配置 ConfigDir 返回 501 |
| GET | `/v1/config/status` | capabilities、generation、冲突/`file_missing`/`writeback_pending` 的有界投影（v1 列表为空，未伪造） |
| POST | `/v1/config/resolve` | 解决冲突：`take_file` / `take_api`（P30） |
| POST | `/v1/config/rollback` | 回滚到已提交 generation（默认上一代）；持久化快照经同一 apply 校验/投影 |
| POST | `/v1/mcp-tokens` | 创建 MCP token（scope、绑定 session、过期） |
| GET | `/v1/mcp-tokens` | 列表（不返回明文） |
| DELETE | `/v1/mcp-tokens/{id}` | 撤销；立即失效 |

> v1 实际已接线 `GET /v1/config`、`GET /v1/config/export`、`GET /v1/config/status`、`POST /v1/config/validate`、`POST /v1/config/apply`、`POST /v1/config/resolve`、`POST /v1/config/rollback`；`apply` 支持 `expected_generation`/`If-Match` 条件写，冲突由 ACC-58 独立黑盒覆盖并通过。

> **v1 已接线**：`/v1/mcp-tokens` create/list/revoke、动态 Bearer 鉴权，以及 `session/new`/`resume`/`load` 的 `acp_prod` 注入与自动签发/撤销（[18 §3.1](18-acceptance-checklist.md)）。

## 8. 验收

### 8.1 文件面（file provider）

- 手写 `triggers.json`（合法）→ 500ms 内生效；API 可见；`next_run_at` 正确。
- 一次性调度：`at` → `next_run_at = scheduled_for = at`；`delay` → 提交时物化，重复 apply 不改时间；过去的 `at` 在创建/更新时整份拒绝，启动对账按 `misfire_policy` 处理。
- 非法 JSON / 引用不存在 / schedule 非法（cron、创建时的过去 `at`、`delay` 越界）→ 整个 bundle 拒绝，`.acp-prod/rejected/` 有副本与 JSON Pointer 错误，线上资源不变；启动对账遇到已过去的 `at` 按 `misfire_policy` 处理，不拒绝整份配置。
- 全新安装：先写 `triggers.json`（引用的 session 尚未写入）→ 第一轮整份拒绝；随后写入 `sessions.json` → 无需再改 `triggers.json`，watcher 自动重试并生效。
- 多文件互引（`triggers.json` → `webhooks.json` / `sessions.json`，`bindings.json` → `channels.json` / `sessions.json`，`sessions.json` → `agents.json` / `supervision.json`）→ 整套校验通过，与文件写入顺序无关。
- 缺失可选文件或 `"items": []` → 正常启动，对应资源为空。
- db provider：`config/apply` 导入同一份 bundle → 与 file provider 相同的 generation 语义；无 watcher/writeback，重启不重复应用。
- 文件删除 item（默认 `orphan`）→ 资源保留但标记 `file_missing`，API 告警；切换 `delete` 后删除。
- API 创建触发器（file provider）→ 文件被回写；再次手改文件 → 正常 apply，不产生回声。
- 并发：文件与 API 同时改同一资源 → `409 config_conflict`，无静默丢失；resolve 后一致。
- 重启：`.acp-prod/applied.json` 恢复；不重复 apply；不重复事件。

### 8.2 MCP 面

- ACP `session/new` 注入 `acp_prod` MCP；agent 能列出工具并调用 `acp_whoami`。
- agent 用 `acp_trigger_create` 为自己会话创建触发器 → API 可见，审计 `surface=mcp`；自建触发器带默认预算，连续自触发达上限自动停用。
- `acp_webhook_endpoint_*` 为 operator 工具；`mcp:self` 无法创建/读取 Webhook 端点或投递（环境级资源无会话所有者），只能创建指向自身会话的 trigger。
- agent 用 `acp_session_complete` 声明本会话完成 → `supervision.completed`、open escalation `resolution=completed`、不再 nudge；重复调用幂等；存在 open permission escalation → `409 approval_pending`。
- `mcp:self` 下调用 `acp_sender_create` / `acp_message_send` / `acp_supervision_set` → `403 insufficient_scope`；`acp_escalation_reply` 不存在（`-32601 Method not found`）。
- `acp_message_send` / `acp_supervision_set`（operator）触发 Approval；agent 不能通过 `acp_approval_*` 自批。
- 工具返回不含 secret / 内部路径 / 跨租户数据。
- 大量创建/删除触发限流与只读降级，告警可见。

### 8.3 三面

- 文件建、API 改、MCP 读：三者看到同一 `generation`。
- API 建、文件改、MCP 读：冲突或回写符合所选模式。
- 任一面的删除/停用都产生同一事件与审计，事件时间线一致。

### 8.4 热更新

- 运行中改 `triggers.json` 的 cron → 500ms 内 `next_run_at` 更新，无需重启；运行中回合不被打断。
- 并发 `PATCH /v1/triggers/{id}` 与改文件 → 一方 409 `config_conflict`，`status` 可见；resolve 后一致。
- 非法文件 → 整份拒绝，最后良好配置继续服务，`config.rejected` 事件与 `rejected/` 副本可见。
- 轮换 webhook secret → 新请求用新 secret，旧 secret 仅在 `grace` 窗口内接受；`endpoint_key` 轮换后旧路径 404。
- 配置变更后重启进程 → 不重复 apply/事件；文件与 DB 一致；`writeback_pending` 自动修复。

### 8.5 五面一致（见 12 §13）

- CLI / API / WS 的同一写入落到同一资源与 generation，审计 `surface` 正确（CLI→`surface=cli`，WS→`surface=ws`；WS 命令在语义上是 REST 等价投影，但审计保留来源面）。
- 任意面读取都能看到已提交的 generation；并发冲突显式 409，不静默覆盖。
- SQLite 不被任何接入面直接写；外部仅经 CLI 只读/备份。详见 [12-access-plane.md §13](12-access-plane.md)。

## 9. 非目标

- v1 只支持 JSON，不支持 YAML/TOML（避免额外依赖与缩进歧义）。
- 不做逐文件独立提交：文件面的一次 apply 是 bundle 级原子操作（候选终态校验 + 单事务提交）。
- 文件不承载运行时记录（delivery、escalation、message、event）。
- 不提供任意文件同步守护进程（如双向 rsync）；GitOps 通过 `config/apply` 显式触发。
- 不允许 MCP 读写原始文件、执行 shell、访问任意 URL。
- 不允许 agent 审批自己的高风险动作。
- 不做配置模板语言；`prompt_template` 只做字符串变量替换。
