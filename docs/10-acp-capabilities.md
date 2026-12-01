---
type: Reference
title: "10 · ACP 协议能力清单与协作边界"
description: "ACP 协议能力清单与协作边界"
tags: [reference, acp]
status: stable
---

# 10 · ACP 协议能力清单与协作边界

> 本文回答两个问题：**ACP 协议本身支持哪些能力**，以及**ACP 是否支持“协作”**。
> 结论先行：ACP 是 **Client ↔ Agent 的 JSON-RPC 协议**，不是 agent 引擎，也不是多 agent 编排器。它唯一的“协作”原语是 **Agent 拥有的子会话（subagents / child sessions）**——父子层级、由 Agent 自己委派，**没有对等 agent 协议、没有跨厂商 agent 互联、没有工作流/DAG**。运行时（ACP Prod）必须在这条边界之上自建编排。

## 0. 版本与来源

| 项 | 事实 |
| --- | --- |
| 稳定协议版本 | **ACP v1 是当前稳定版本**（`protocolVersion: 1`） |
| 预览版本 | **v2 处于 Preview**：`schema/v2` 发布到 `2.0.0-beta.4`（2026-11-23），官方称“ready to build on, not frozen” |
| 兼容策略 | 每个连接在 `initialize` 协商 `protocolVersion`；实现应**同时支持 v1 与 v2**，按连接选择，不因升 v2 而抛弃 v1 |
| 仓库 | github.com/agentclientprotocol/agent-client-protocol（`schema/v1`、`schema/v2`、`docs/protocol/{v1,v2}`） |
| 检索时间 | 2026-11-30；本环境无法直连 `agentclientprotocol.com`，内容读自**官方仓库 main 分支**的 `docs/` 与 `schema/`（与站点同源） |

> 说明：`schema/*/meta.json` 的 `version` 字段描述**协议线版本**，Rust crate / JSON Schema 工件的版本描述的是生成物结构，两者不要混用；判断兼容性以协商出的 `protocolVersion` + 能力为准。

## 1. 协议模型

- **JSON-RPC 2.0**：方法（request/response） + 通知（notification）。
- 与基础 JSON-RPC 的差异：请求 ID **MUST** 是 string 或 integer，**不能是 `null`**；**不使用 batch**；连接在 `initialize` 后固定说一个协商版本。
- 双向调用：Agent 与 Client 各自发请求，ID 各自独立；同一 ID 在两条方向可同时使用。
- **能力协商**：`initialize` 交换 `capabilities`；未声明的能力一律视为不支持；未知字段必须忽略（向前兼容）。
- **可扩展**：`_meta` 承载实现自定义数据；自定义方法/枚举值以 `_` 开头；未知枚举值按“保留给未来 ACP”处理。
- **传输**：stdio 是基线；也可用自定义传输。没有定义内置的 WebSocket/HTTP 远程传输。

## 2. 方法总表（v1 / v2）

方向中的“Client”是编辑器/TUI/我们的 supervisor，“Agent”是外部 ACP agent。

| 方向 | 方法 | v1 | v2 | 能力门控 | 作用 |
| --- | --- | --- | --- | --- | --- |
| Client→Agent | `initialize` | ✅ | ✅ | 首条 | 版本协商 + 能力交换 + 实现信息 |
| Client→Agent | `authenticate` | ✅ | ❌ | `authMethods` | v1 认证（**ACP Prod 禁用**） |
| Client→Agent | `auth/login` | ❌ | ✅ | `authMethods` 非空 | v2 认证（**ACP Prod 禁用**） |
| Client→Agent | `logout` | ✅ | ❌ | `auth.logout` | v1 登出（**ACP Prod 禁用**） |
| Client→Agent | `auth/logout` | ❌ | ✅ | `authMethods` 非空 | v2 登出（**ACP Prod 禁用**） |
| Client→Agent | `session/new` | ✅ | ✅ | `session` | 创建会话 |
| Client→Agent | `session/load` | ✅ | ❌ | `loadSession` | v1 加载既有会话（仅作 resume 不可用时的回退） |
| Client→Agent | `session/resume` | ✅ | ✅ | 基线 | 恢复会话（**首选恢复路径**，复用同一 `sessionId`；v2 支持 `replayFrom`） |
| Client→Agent | `session/prompt` | ✅ | ✅ | `session` | 发送用户消息（v2 支持 `idempotencyKey`） |
| Client→Agent | `session/cancel`（通知） | ✅ | ✅ | `session` | 取消前台工作 |
| Client→Agent | `session/set_mode` | ✅ | ❌ | 模式能力 | v1 切换会话模式 |
| Client→Agent | `session/set_config_option` | ✅ | ✅ | 有 `configOptions` 时 | 设置配置项 |
| Client→Agent | `session/list` | ✅ | ✅ | 基线 | 列出会话（游标分页） |
| Client→Agent | `session/close` | ✅ | ✅ | 基线 | 关闭活动会话（幂等） |
| Client→Agent | `session/delete` | ✅ | ✅ | `session.delete` | 删除会话 |
| Client→Agent | `tool_call/cancel` | ❌ | ✅ | 该工具调用的 `capabilities.cancel` | 取消单个工具调用 |
| Client→Agent | `terminal/cancel` | ❌ | ✅ | 该终端的 `capabilities.cancel` | 停止终端进程 |
| Agent→Client | `session/request_permission` | ✅ | ✅ | 基线 | 请求用户授权 |
| Agent→Client | `session/update`（通知） | ✅ | ✅ | 基线 | 会话更新（消息/工具/计划/状态…） |
| Agent→Client | `elicitation/create` | ✅ | ✅ | `elicitation` 模式 | 请求结构化信息 |
| Agent→Client | `elicitation/complete`（通知） | ✅ | ✅ | `elicitation.url` | URL 交互完成 |
| Agent→Client | `fs/read_text_file` | ✅ | ❌ | `fs.readTextFile` | v1 读客户端文件（**ACP Prod 禁用**） |
| Agent→Client | `fs/write_text_file` | ✅ | ❌ | `fs.writeTextFile` | v1 写客户端文件（**ACP Prod 禁用**） |
| Agent→Client | `terminal/create` | ✅ | ❌ | `terminal` | v1 在客户端起命令（**ACP Prod 禁用**） |
| Agent→Client | `terminal/output` | ✅ | ❌ | `terminal` | v1 读终端输出（**ACP Prod 禁用**） |
| Agent→Client | `terminal/wait_for_exit` | ✅ | ❌ | `terminal` | v1 等待退出（**ACP Prod 禁用**） |
| Agent→Client | `terminal/kill` | ✅ | ❌ | `terminal` | v1 杀进程（**ACP Prod 禁用**） |
| Agent→Client | `terminal/release` | ✅ | ❌ | `terminal` | v1 释放终端（**ACP Prod 禁用**） |
| 双向 | `$/cancel_request`（通知） | ✅ | ✅ | 无 | 取消任意在途请求 |

**v2 的关键删除**：`session/load`、`session/set_mode`、全部 `fs/*` 与 `terminal/*` 客户端方法。v2 用 `session/resume` + `replayFrom`、配置项、以及**Agent 拥有的展示型终端**替代。详见官方 `docs/protocol/v2/migration.mdx`。

**ACP Prod 的取舍**：作为 Client，我们**不声明、不实现**上表全部 `fs/*` 与 `terminal/*` 客户端方法；任何此类 Agent→Client 请求一律返回 `-32601 Method not found`。这些方法的运行职责交给 agent 自己的工具与自身权限，Runtime 不做执行面。理由与边界见 §7 与 [08 ADR-023](08-risks-and-decisions.md)。

## 3. 能力协商

### 3.1 v2 能力对象

**AgentCapabilities**

| 字段 | 含义 |
| --- | --- |
| `session` | 支持 `session/*` 基线方法（`new/list/resume/close/prompt/cancel/update`） |
| `session.prompt.image` / `audio` / `embeddedContext` | 提示可包含图片 / 音频 / 内嵌 `resource` 内容块（基线只有 `text` 与 `resource_link`） |
| `session.mcp.stdio` / `http` | 支持对应 MCP 传输 |
| `session.delete` | 支持 `session/delete` |
| `session.additionalDirectories` | 支持额外工作区根 |
| `session.systemPrompt`（`append`，可选 `override`） | 支持系统提示注入 |
| `auth` | 认证扩展能力（ACP Prod 不使用，见 §13） |
| `_meta` | 扩展能力 |

**ClientCapabilities**

| 字段 | 含义 |
| --- | --- |
| `auth.terminal` | Client 能在交互式终端复现 agent 调用（终端认证）；**ACP Prod 不声明** |
| `elicitation.form` / `url` | 支持的 elicitation 模式（显式声明，空对象不表示 form 支持） |
| `_meta` | 扩展能力 |

### 3.2 v1 能力

v1 用更扁平/布尔式的标记，常见的有：`clientCapabilities.fs.readTextFile`、`fs.writeTextFile`、`terminal`、`auth.logout`、`subagents`、`plan`、`session.notices`、`session.compaction`；`agentCapabilities.loadSession`、`auth.logout` 等。以 `schema/v1/schema.json` 为准。

**ACP Prod 不声明** `fs.readTextFile`、`fs.writeTextFile`、`terminal` 这三项 Client 能力（理由见 §7）。

## 4. 会话生命周期

| 能力 | v1 | v2 |
| --- | --- | --- |
| 创建 | `session/new`（`cwd`、`mcpServers`） | `session/new`（`cwd`、`additionalDirectories`、`mcpServers`、`systemPrompt`） |
| 加载/恢复 | **优先 `session/resume`**；不支持时回退 `session/load`（回放） | 只有 `session/resume`，用 `replayFrom` 控制回放 |
| 列出 | `session/list`（游标分页） | 同左，基线方法 |
| 关闭 | `session/close`（幂等） | 同左；关闭会像 `session/cancel` 一样取消前台工作，未插入的 prompt 返回 `-32800` |
| 删除 | `session/delete`（`session.delete`） | 同左；删除会取消进行中工作，之后的请求（含 resume）返回 `-32002` |
| 模式 | `session/set_mode` | 移除，改用配置项 |
| 配置 | `session/set_config_option` | 同左；agent 声明 config options 时**必须**支持 |
| 提示幂等 | 无 | `session/prompt.idempotencyKey`（重试返回原 `messageId`，不重复插入） |

**工作区根**：`cwd` 必填且为绝对路径；`additionalDirectories` 扩展有效根集。根集是**会话作用域**，只有在沙箱执行时才真正约束 shell；越界访问应走权限请求。路径按解析后的分量比较，失败关闭（fail closed）。

**会话状态（v2）**：`running` / `idle` / `requires_action` / `unknown`。`state_update` 是**前台聚合状态的快照**，不是单个 prompt/模型调用的事件；`idle` 时后台活动仍可继续。v1 没有 `state_update`，完成与停止原因在 `session/prompt` 响应里。

**恢复语义（可恢复性）**：`sessionId` 由 agent 在 `session/new` 时下发；`session/resume` 复用**同一个** `sessionId`（同一会话对象），进程回收或连接断开后据此接回。

| 情况 | `sessionId` | 能否恢复 |
| --- | --- | --- |
| 进程回收 / 连接断开（suspended） | 不变 | ✅ `session/resume(同一 id)` 接回（**首选路径**） |
| `session/close` | 不变 | ⚠️ 幂等关闭并取消前台工作；关闭后能否 `resume` **由实现决定，协议不保证** |
| `session/delete` | 失效 | ❌ 之后所有请求（含 `resume`）返回 `-32002` |

- **能力门控**：需 agent 声明 `sessionCapabilities.resume`；v1 不支持时回退 `session/load`（回放）；两者都不可用则**明确失败**，绝不静默新建（[02 §3.3](02-architecture.md)）。
- **运行时映射**：`acp_session_id` 在 acp_prod 中只是**指针**；稳定身份是 acp_prod 自己的 `AgentSession.id`/`key`。因此进程回收用 `resume` 接回同一 `sessionId`；常驻/sticky 会话**不应** `close`——`close`/`delete` 是终止语义，只用于停用与删除，否则会失去可恢复的前提。

## 5. 回合与流式

### 5.1 内容块

- 基线：`text`、`resource_link`。
- 可选：`image`、`audio`、`resource`（内嵌上下文），需对应 `PromptCapabilities`。

### 5.2 `session/update` 变体（v2）

消息与增量：`user_message` / `user_message_chunk`、`agent_message` / `agent_message_chunk`、`agent_thought` / `agent_thought_chunk`。
工具与终端：`tool_call_update`、`tool_call_content_chunk`、`terminal_update`、`terminal_output_chunk`。
计划：`plan_update`（按 `planId` 整体替换）、`plan_removed`。
协作：`subagent_update`、`session_message`、`session_message_chunk`。
其他：`available_commands_update`、`config_option_update`、`session_info_update`、`usage_update`、`notice`、`compaction_update`、`compaction_summary_chunk`、`state_update`。

**v2 统一为 upsert 语义**：按 ID 打补丁；省略字段 = 不变，`null` = 清空，值 = 替换；chunk 追加。v1 是 `tool_call` 创建 + `tool_call_update` 更新、`plan`/`plan_update`/`plan_removed` 分列。

### 5.3 停止原因

- **v1**（在 `session/prompt` 响应中）：`end_turn`、`max_tokens`、`max_turn_requests`、`refusal`、`cancelled`。
- **v2**（在 `idle` 的 `state_update.stopReason` 中）：上述五个 + **`error`**。`cancelled` 表示用户/Client 主动停止；`error` 表示失败（含内部超时）。

### 5.4 前台 / 后台

- 前台工作 = 当前响应或工作流（含模型处理、工具执行、等待用户动作）。
- 后台活动 = 独立于前台的会话自有工作，用 `background` 列表表示：**终端**、**工具调用**、**子会话**。
- `background` 是快照；`[]` 表示没有后台工作；省略表示未报告（不是没有）。工作开始时先发对应 update 再列入，结束时先发最终状态再移除。

### 5.5 其他

- `usage_update`：上下文用量与累计成本。
- `compaction_update` / `compaction_summary_chunk`：上下文压缩。
- `notice`：非会话历史的实时用户提示。
- `session_info_update`：会话元数据（标题、更新时间等）。

## 6. 权限与工具调用

### 6.1 权限请求

Agent 通过 `session/request_permission` 请求授权：

- `title`（必填）、`description`（可选）、`subject`（可选：`tool_call` 或 `command`）、`options`（至少一个）。
- 选项 kind：`allow_once`、`allow_always`、`reject_once`、`reject_always`。
- Client 返回 `selected`（选中某个选项，含拒绝）或 `cancelled`（无选项被选；用户关闭或按策略拒绝）。
- 权限是**客户端回调边界，不是安全沙箱**；Client 自己的路径/命令检查不能被权限请求替代。
- `session/cancel` 不覆盖已列出的后台工作；相关权限请求保持打开。

### 6.2 工具调用

- 状态：`pending` → `in_progress` ↔ `paused` → `completed` / `failed` / `cancelled`；`pending` 表示等待或已调度。
- 内容类型：普通内容块、**展示型终端**（`terminal_update` / `terminal_output_chunk`）、**diff**（结构化 `changes` + 可选 `patch`）、**会话引用**。
- 流式：`tool_call_content_chunk` 逐段追加。
- 取消：`tool_call/cancel`（v2），前提是该工具调用声明 `capabilities.cancel`；Agent 接受后以最终状态确认。
- 终端：v2 是 **Agent 拥有**的展示型终端，Client 只能显示与 `terminal/cancel`；输入/缩放等交互控制**不在协议内**。v1 则是 Client 真正执行 `terminal/*`。

## 7. 文件系统与终端

**ACP Prod 决策：全部 `fs/*` 与 `terminal/*` 客户端方法禁用。** 我们作为 Client **不声明、不实现**任何文件或终端的客户端方法；agent 的文件与命令操作由 agent 自己的工具在其自身权限下完成，Runtime 不充当执行面。

| 能力 | 协议（v1） | 协议（v2） | ACP Prod |
| --- | --- | --- | --- |
| 文件读写 | Client 方法 `fs/read_text_file` / `fs/write_text_file` | 已移除 | **禁用**：不声明 `fs.readTextFile` / `fs.writeTextFile`；请求返回 `-32601` |
| 终端执行 | Client 方法 `terminal/create\|output\|wait_for_exit\|kill\|release` | 已移除；改为 Agent 拥有的**展示型终端** | **禁用** v1 方法；v2 仅只读展示（`terminal_update` / `terminal_output_chunk`），可选 `terminal/cancel`（Client→Agent） |
| 客户端工具 | — | 用 **MCP server 注入**（`session.mcp.*`）替代 | 使用（MCP 是唯一受支持的注入面） |

**理由（兼容性）**：`fs/*` 与 `terminal/*` 客户端方法只存在于 v1，v2 已删除；若在 v1 提供它们，就产生“v1 执行面 / v2 展示面”的版本分化与额外攻击面。统一禁用后，v1 与 v2 在这条边界上行为一致：agent 永远自执行自己的工具，Client 永远不是执行面。

**错误语义**：因未声明对应能力，任何 Agent→Client 的 `fs/*`、`terminal/*` 请求按 §1 能力协商返回 `-32601 Method not found`（不是 `-32602` 参数错误）。`terminal/cancel`（Client→Agent）是控制 Agent 拥有的展示型终端，不是被禁的客户端方法，可按需实现。见 [08 ADR-023](08-risks-and-decisions.md)。

## 8. MCP

- Client 通过 `session/new` / `session/resume` 的 `mcpServers` 把 MCP server 交给 Agent；**Agent 作为 MCP host** 去连接。v1 以 stdio 为基线；v2 支持 stdio 与 http。
- v2 传输：`stdio`（绝对 `command`、`args`、`env`）与 `http`（`url`、`headers`）；**v2 不定义 `sse`**。能力由 `session.mcp.stdio` / `session.mcp.http` 声明。
- `name` 在 `mcpServers` 内唯一；`resume` 时 `mcpServers` 是**完整集合**，Agent 不应隐式恢复旧列表。acp_prod 的注入清单、保留名与合并规则见 [09 §5.2.1](09-config-and-mcp.md)。
- 安全：`command`/`args` 分开传、不经 shell；`env`/`headers` 是凭据；连接失败应继续并告知用户（notice）。
- ACP **没有 skill 原语**；skill 只能经文件发现、MCP prompts/resources 或 `systemPrompt` 投递（见 [09-config-and-mcp.md](09-config-and-mcp.md) §5.8）。

## 9. Elicitation（结构化用户输入）

- 基于锁定的 **MCP 2026-07-28 elicitation** 规范。
- 两种模式：**form**（受限 JSON Schema 的非敏感数据）与 **url**（带外交互，如 OAuth）。
- Client 在 `capabilities.elicitation` 显式声明支持的模式；`{}` **不**表示 form 支持。
- Agent 不得请求未声明的模式；无能力时返回 `-32601`，模式不匹配返回 `-32602`。
- Client 必须标识请求方、提供拒绝/取消、form 允许复核修改、url 显示目标主机并取得同意。

## 10. 配置选项与模式

- v2 用 `session/set_config_option` + `configOptions`；选项有 `configId`、`type`（`select` / `boolean` / 自定义 `_`）、`currentValue`。
- 类别（仅 UX 语义，不可用于正确性）：`mode`、`model`、`model_config`、`speed`、`thought_level`。
- `currentValue` 是 Agent 实际使用的值；只能经设置响应或 `config_option_update` 改变；Client 不支持某选项时 Agent 仍须能工作。
- v1 的 `session/set_mode` 在 v2 被配置项取代；v2 的 `session/new` 响应不再包含 `modes`。

## 11. Slash 命令

- Agent 在 `session/new` / `session/resume` 响应或 `available_commands_update` 中声明 `AvailableCommand`（名称、描述、输入规格）。
- 运行方式：`session/prompt` 的首个 text 块以 `/` + 命令名开头；名称后需空白或文本结束；其余为该命令输入。
- 每次 `available_commands_update` **整体替换**列表；`[]` 清空。未声明的命令按普通提示处理。

## 12. 计划（Plans）

- v1：`plan` / `plan_update` / `plan_removed`；v2：`plan_update`（按 `planId` 整体替换）/ `plan_removed`。
- 计划条目支持 item-based 与 Markdown 两种形态；计划是**展示与进度**，不是工作流引擎。

## 13. 认证

- `initialize` 返回 `authMethods`；非空时 Agent **必须**实现 `auth/login` 与 `auth/logout`（v2）或 `authenticate` / `logout`（v1）。
- 认证方式类型：Agent 处理（`auth/login`）与**终端认证**（Client 在交互式终端复现 agent 调用）。
- 认证与 session 绑定；`auth/logout` 结束当前认证状态；已建立的活动会话另行处理。

**ACP Prod 决策：禁用 ACP 认证方法。** 我们不实现、不调用 `authenticate` / `auth/login` / `logout` / `auth/logout`，也不声明 `auth.terminal` Client 能力；凭据一律经环境变量 / `secret_ref` 在进程启动时注入，不进入协议。见 [08 ADR-024](08-risks-and-decisions.md)。

**落地约束**：声明了非空 `authMethods` 但仍可匿名工作的 agent 不受影响；若 agent **不认证就无法工作**，握手后明确失败（`session.failed` + 明确错误，提示改用 env / `secret_ref`），不回退到 ACP 认证。需要 ACP 认证才可用的会话不在 v1 支持范围。

## 14. 协作能力边界（重点）

### 14.1 ACP 唯一支持的“协作”：子会话（subagents）

- Agent 可以把工作**委派**给子 agent，并以**子会话（child session）**暴露给 Client：子会话有独立 `sessionId`，由 **Agent 创建并拥有**。
- 父会话通过 `subagent_update` 宣告子会话（`sessionId`、`title`、`description`、`capabilities`、`state`、`cwd`、`additionalDirectories`）；之后子会话的消息、思考、计划、工具调用、状态都以子 `sessionId` 的普通 `session/update` 到达。
- 子会话可以**任意层级嵌套**；一个子会话只有一个父；不能移动父、不能成环。
- **会话间消息**：`session_message` / `session_message_chunk` 表达父↔子（及其他会话）之间的消息；父给子的第一条消息通常是子会话工作的起点。
- **受限方法**：Client 对子会话只能发 `session/cancel`、`tool_call/cancel`、`terminal/cancel`；其他命名子会话的请求应 `-32602`。Agent 不得借子会话绕过 Client 对父会话的限制。
- **状态与取消**：子会话的前台状态镜像到父的 `subagent_update.state`；父取消/关闭会级联；连接丢失后可 `resume` 并回放子历史；`usage/cost` 可汇总。
- **是否暴露可选**：Agent 可以在内部使用子 agent 而不暴露；一旦暴露，Client 必须理解 `subagent_update` 并登记子会话。v1 需 Client 的 `subagents` 能力，v2 **无需能力**（每个 Client 都必须理解）。

### 14.2 ACP 不提供什么

| 不是 | 说明 |
| --- | --- |
| 对等 agent 协议 | ACP 只有 Client↔Agent；没有 agent↔agent 的直接连接或发现 |
| 跨厂商多 agent 互联 | 子会话由**单个 Agent 自己**创建和拥有；不是多个独立 Agent 之间的协商 |
| 工作流 / DAG 编排 | 协议没有图、依赖、扇出、条件分支、重试策略等编排原语 |
| 共享记忆 / 黑板 | 没有跨会话共享内存；会话间只有显式消息 |
| colony / worker 扇出 | 没有“多 worker”模型；一个会话是一个 agent 会话 |
| 调度 / 触发 / 消息队列 | 没有 cron、webhook、队列、重试投递；这些在协议之外 |
| 沙箱 / 隔离 | 权限是客户端回调边界，不是 OS 级安全容器 |
| 持久化保证 | 只有 resume/replay；历史保留与存储由实现决定，无 exactly-once 投递 |
| 多租户 / 配额 / 计费 | 完全不在协议内 |

**一句话**：ACP 的“协作”是**层级委派（parent → child）**，不是**横向编排（peer ↔ peer）**。需要横向协作时，必须在 ACP 之上自建（这正是 ACP Prod 的 trigger/webhook/channel/sentinel 与资源模型存在的理由）。

## 15. 传输与安全

- 传输：stdio 基线；支持关闭语义、消息时序/顺序；**没有 batch**；自定义传输可用，但没有内置远程传输。
- 信任模型：Agent 输出是**不可信内容**，Client 必须安全渲染（不自动执行、限制链接/剪贴板、跨 chunk 保持 sanitizer 状态）。
- URI / 远程资源：需限制协议与来源；凭据不进入日志/事件；`env`/`headers` 视为机密。
- 提示注入：Agent 内容可能包含恶意指令；Client 不得把模型输出当作授权。
- 中间人：代理/转发必须保留未知字段与安全语义。
- 残余风险：ACP 明确不承诺沙箱；真正的隔离需要部署层（容器/VM/权限）承担。

## 16. 错误码

| Code | 含义 |
| --- | --- |
| `-32700` | Parse error |
| `-32600` | Invalid request（含 initialize 前/重复 initialize） |
| `-32601` | Method not found（含未声明的能力门控方法） |
| `-32602` | Invalid params（含不支持的值/模式） |
| `-32603` | Internal error |
| `-32800` | Request cancelled |
| `-32000` | Authentication required |
| `-32002` | Resource not found（会话不存在/不活跃） |
| `-32022` | Unsupported protocol version |

实现自定义错误码应避开 JSON-RPC 与 ACP 保留区间。

## 17. 对 ACP Prod 的落地含义

| 运行时职责 | 依赖的 ACP 能力 | 必须在 ACP 之上自建 |
| --- | --- | --- |
| 常驻 Supervisor | `session/new\|resume\|close`、进程管理、能力协商 | 进程池、LRU、`idle_ttl`、崩溃退避、resume 语义；`acp_session_id` 只作指针，稳定身份用 acp_prod 的 `AgentSession.id`/`key`；sticky 会话不 `close`、靠 `resume` 接回 |
| 回合队列 | `session/prompt`、`session/cancel`、停止原因 | FIFO、单活跃、`queue_full`、超时 |
| 事件归一 | `session/update` 全变体 | 统一事件目录、SSE、游标、outbox |
| 权限审批 | `session/request_permission` | `Approval` 资源、默认策略、超时拒绝、迟到拒绝 |
| fs / 终端 | **禁用全部 `fs/*` 与 `terminal/*` 客户端方法**（不声明 `fs.*` / `terminal`；请求 `-32601`）；v2 展示型终端仅只读展示 + 可选 `terminal/cancel` | 无（agent 用自己的工具与自身权限执行；Runtime 不做执行面） |
| 认证 | **禁用 ACP 认证方法**（`authenticate` / `auth/login` / `logout` / `auth/logout`）；凭据经 env / `secret_ref` 注入（08 ADR-024） | 凭据注入、密钥脱敏；不支持“需 ACP 认证才能工作”的 agent |
| MCP 注入 | `session/new.mcpServers`、`session.mcp.stdio\|http` | scoped token、工具目录、审批、审计 |
| 接入网关（gateway） | 完整的 Client↔Agent 连接：`initialize`、`session/new\|load\|resume`、`session/prompt`、`session/update`、`session/cancel` | **双角色代理**：对外 ACP server、对内 ACP client；外部认证→租户映射、client-of-record、与 API/trigger 共用单写点回合队列（[02 §3.7](02-architecture.md)）。因 ACP 无多客户端接管，网关必须在连接路径上 |
| 配置 / 模式 | `session/set_config_option`、config options | 三面同源、generation、热更新 |
| Slash 命令 / 计划 | `available_commands_update`、`plan_*` | 命令路由、展示、审计 |
| 协作 | `subagent_update`、`session_message*`、子会话受限方法 | 子会话资源图、可观测、usage 汇总；**不假装横向编排** |
| 触发 / Webhook / Sender / Channel / Sentinel | **无** | 全部自建（这正是产品价值） |

**版本策略建议**：v1 稳定、v2 Preview 并行支持；按连接协商版本；用能力位做特性开关；对 `subagent_update`、`state_update`、`idempotencyKey`、展示型终端分别做能力门控；不要假设所有 agent 都支持 v2 或子 agent 暴露。

## 18. 来源

- 仓库（官方）：`github.com/agentclientprotocol/agent-client-protocol`
  - `schema/v1/schema.json`、`schema/v1/meta.json`
  - `schema/v2/schema.json`、`schema/v2/meta.json`、`schema/v2/CHANGELOG.md`
  - `docs/protocol/v2/{overview,initialization,session-setup,prompt-lifecycle,tool-calls,subagents,elicitation,session-config-options,slash-commands,agent-plan,cancellation,transports,extensibility,authentication,error,security,migration}.mdx`
  - `docs/protocol/v1/{overview,initialization,session-setup,prompt-turn,file-system,terminals,session-modes,tool-calls,subagents,elicitation,session-config-options,slash-commands,agent-plan,cancellation,transports,extensibility,authentication,error,security}.mdx`
- 站点：`agentclientprotocol.com/protocol/v1/...`、`/protocol/v2/...`（与上述仓库文档同源）
- 检索时间：2026-11-30
