# 终端看板（acp-tui）

定义驱动的工作台：模板/已发布工作台来自共享 GenUI 契约（`/v1/genui/*`），按终端能力渲染。

## Sub-features
- 内置模板：`sessions-approvals`（会话与审批）、`incident-triage`（异常排查）
- 已发布工作台：`--workbench <name>`（含版本回滚后的定义）
- 帧渲染 `--once`（可脚本化、可 CI 断言）；交互模式按 `--interval` 刷新
- `--plan` 输出编译后的计划（含摘要）；`--project` 输出共享意图投影
- `--result <call_id>` 渲染 MCP Apps 结果（L1/L3，`--trusted-bridge` 给出 L2 显式交接命令）
- 终端适配：`--width` / `--color auto|always|never` / `--unicode auto|always|never` / `NO_COLOR`

## How to get to it (user POV)
在 SSH/终端里不想开 WebUI 时，用终端看板扫一眼：谁卡住了、谁在等审批、谁升级了。
动作仍然在 CLI 里做——看板页脚会打印可复制的命令，避免"按一个键就把审批过了"。

## Driving it with acp-tui
```bash
CGO_ENABLED=0 go build -o /tmp/acp-tui ./cmd/acp-tui
ACP_PROD_API_URL="$BASE_URL" ACP_PROD_TOKEN="$TOKEN" /tmp/acp-tui --once --template sessions-approvals
ACP_PROD_API_URL="$BASE_URL" ACP_PROD_TOKEN="$TOKEN" /tmp/acp-tui --once --template incident-triage --width 40
ACP_PROD_API_URL="$BASE_URL" ACP_PROD_TOKEN="$TOKEN" /tmp/acp-tui --workbench ops --once
ACP_PROD_API_URL="$BASE_URL" ACP_PROD_TOKEN="$TOKEN" /tmp/acp-tui --project --template sessions-approvals
ACP_PROD_API_URL="$BASE_URL" ACP_PROD_TOKEN="$TOKEN" /tmp/acp-tui --result call_1 --trusted-bridge webui
ACP_PROD_API_URL="$BASE_URL" ACP_PROD_TOKEN="$TOKEN" /tmp/acp-tui          # 交互：1/2/3 切屏，j/k 移动，r 刷新，q 退出
```

真机验收脚本：`python3 features/genui/acceptance/run_tu.py --repo .`（TU01–TU08，证据在 `.verify/acp-prod/<ts>/`）。

## 对话（真实会话）

```bash
acp-tui --session <id> --send "hello"     # 发一条，打印 agent 回复，退出
acp-tui --session <id>                    # 交互：一行一条消息，空行退出
```

实现是「`turns create` 发一句话 → 轮询 `turns get` 直到终态 → 打印 `output`」；同一会话连续发就是多轮对话（会话常驻，回合是单执行原语）。

## Gotchas
- 看板是**只读**的：动作必须走可信 CLI（页脚给出 `acp approvals decide --id ... --data '{"decision":"approve","expected_version":N}'`）或共享意图网关（`acp genui confirm` + `acp genui act`）。
- 数据来自 `acp genui query --query <registered>`；重排/重连只做只读查询，不产生业务写入。
- 模型文本/工具返回中的 C0/C1/ESC/OSC/双向控制符会可见转义；非交互/无色模式不输出任何 ANSI。
- `--once` 在非 TTY 下也安全（不清屏）；交互模式会输出 ANSI 清屏序列。
- 依赖 `acp genui templates` / `acp genui query` / `acp genui workbench` / `acp genui result get`。
- **`fake-agent` 只脚本了 1 条回复**（`Script` 里只有一个 `PromptResult`），所以用它做多轮验证时只有第一轮有文本，第二轮起 `(succeeded)` 且无正文——这是测试替身的限制，不是对话功能坏了；要验多轮请用真实 agent。
- 终态可见可能早于 `output` 落库，`Chat` 会重读最多 10 次（50ms 间隔）再放弃。
