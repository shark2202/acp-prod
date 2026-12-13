# ADR-0001：skill / filesystem / bash 由 agent 引擎保障，平台不代持

状态：accepted（2026-12-13）· 影响面：`internal/agent-adapter`、BRD 非目标、能力矩阵

## 背景

ACP 允许 client 代持 `fs/*` 与 `terminal/*`（T3 Code 这类控制面就是这么做的，换来工作树与审批一体化）。
本产品定位是 **headless 无人托管治理面**：管的是何时唤醒、能否继续、出了事谁负责，不重造 agent 引擎。

## 决定

1. `initialize` 的 `clientCapabilities` **恒为空对象**（现状，FR-S9 已有测试钉死）。
2. 平台**不实现** `fs/read_text_file`、`fs/write_text_file`、`terminal/*` 的 handler；未识别请求一律 `-32601`。
3. **skill 不进入平台**：不建 registry、不注入、不版本化；skill 由 agent 引擎自行加载。
4. 遇到依赖 client 提供 fs/terminal 的 agent：在 `initialize` 探测后**提前拒绝**（错误码 `agent_requires_client_fs`），不等回合失败。
5. 治理只做**观测与处置**：从 `session/update` 的 `tool_call` 生成 `turn.tool.started` / `turn.tool.completed` 事件，必要时 cancel 回合 / close 会话 / 升级。

## 后果

- **接受的残余风险**：agent 用自带 bash 执行危险操作，平台来不及阻止，只能事后发现与处置。销售话术不得承诺"可禁止"，只能说"可观测、可中止、可追溯"。
- 好处：边界单一（平台只有一套安全模型），不需要自建 sandbox，也不需要维护"代持/不代持"两条代码路径。
- 若未来要支持"受限会话"，必须作为**新模式**重新走 ADR，不能在现有适配器里加开关。
