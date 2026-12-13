# 终端看板（acp-tui）

## Sub-features
- 会话列表（id / status / agent）
- 选中会话的最近 5 条回合
- 待决审批（`status=pending`）
- 开放升级（`status=open`）
- 帧渲染 `--once`（可脚本化、可 CI 断言）；交互模式按 `--interval` 刷新

## How to get to it (user POV)
在 SSH/终端里不想开 WebUI 时，用终端看板扫一眼：谁卡住了、谁在等审批、谁升级了。
动作仍然在 CLI 里做——看板页脚会打印可复制的命令，避免"按一个键就把审批过了"。

## Driving it with acp-tui
```bash
CGO_ENABLED=0 go build -o /tmp/acp-tui ./cmd/acp-tui
ACP_PROD_API_URL="$BASE_URL" ACP_PROD_TOKEN="$TOKEN" /tmp/acp-tui --once   # 单帧，适合断言
ACP_PROD_API_URL="$BASE_URL" ACP_PROD_TOKEN="$TOKEN" /tmp/acp-tui          # 交互：1/2/3 切屏，j/k 移动，q 退出
```

## 对话（真实会话）

```bash
acp-tui --session <id> --send "hello"     # 发一条，打印 agent 回复，退出
acp-tui --session <id>                    # 交互：一行一条消息，空行退出
```

实现是「`turns create` 发一句话 → 轮询 `turns get` 直到终态 → 打印 `output`」；同一会话连续发就是多轮对话（会话常驻，回合是单执行原语）。

## Gotchas
- 看板是**只读**的：它不提供审批/回复按键，动作必须走 `acp approvals decide` / `acp escalations reply`（页脚给出命令）。
- 审批与升级的状态过滤在客户端做（CLI 的 list 命令不接受 `--status`），所以列表大时要靠 `--interval` 而不是翻页。
- `--once` 在非 TTY 下也安全（不清屏）；交互模式会输出 ANSI 清屏序列。
- 依赖 `sessions list` / `turns list` 这两个 CLI 命令（本功能一并补上）；它们此前缺失。
- **`fake-agent` 只脚本了 1 条回复**（`Script` 里只有一个 `PromptResult`），所以用它做多轮验证时只有第一轮有文本，第二轮起 `(succeeded)` 且无正文——这是测试替身的限制，不是对话功能坏了；要验多轮请用真实 agent。
- 终态可见可能早于 `output` 落库，`Chat` 会重读最多 10 次（50ms 间隔）再放弃。
