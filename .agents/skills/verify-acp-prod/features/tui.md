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

## Gotchas
- 看板是**只读**的：它不提供审批/回复按键，动作必须走 `acp approvals decide` / `acp escalations reply`（页脚给出命令）。
- 审批与升级的状态过滤在客户端做（CLI 的 list 命令不接受 `--status`），所以列表大时要靠 `--interval` 而不是翻页。
- `--once` 在非 TTY 下也安全（不清屏）；交互模式会输出 ANSI 清屏序列。
- 依赖 `sessions list` / `turns list` 这两个 CLI 命令（本功能一并补上）；它们此前缺失。
