# 终端 GenUI 真机验收（TU01–TU08）

[终端需求](terminal.md) · [跨端证明](terminal-proof.md) · 验收脚本 [acceptance/run_tu.py](acceptance/run_tu.py)

本文件记录 TU01–TU08 的实际验收结果。脚本从当前检出构建真实二进制（`acp-prod`、`acp`、`acp-tui`、`fake-agent`），在干净数据目录启动独立服务，经真实 HTTP `/v1`、真实 CLI 与真实 TUI（含 PTY 交互路径）取证，不依赖静态检查。

## 复跑

```bash
python3 features/genui/acceptance/run_tu.py --repo .
```

- 通过条件：全部检查 PASS，退出码 0。最近一次：**54/54 PASS**。
- 证据目录：`.verify/acp-prod/<UTC-ts>/`（`cmd.txt`、各 TU 帧与响应、`summary.json`、`server.log`）。
- 提交前三件套：`make a0`、`make genui-proof`、`make docs-check`。

## 实现落点

| 范围 | 代码 |
| --- | --- |
| 共享契约（定义/注册表/编译/版本库/快照/意图/确认/审批 CAS/交接票据/结果） | `internal/genui`、`internal/platform/migrate/sql/0010_genui.up.sql`、`0011_mcp_apps.up.sql` |
| Headless 入口 | `internal/api/genui.go`（`/v1/genui/*`）、`internal/cli/cli.go`（`acp genui ...`） |
| 审批版本化裁决 | `internal/approval-service/service.go`（`version`、`decision_key`、`expected_version`） |
| 终端动态渲染与安全退化 | `internal/tui`（定义驱动工作台、Caps、转义、宽度、稳定 ID 选择） |
| MCP Apps 桥接（L1/L3 与 L2 显式交接提示） | `internal/mcpapps`、`internal/tui`（`--result`） |

## 结果

| 编号 | 判据 | 实测 |
| --- | --- | --- |
| TU01 | 同一二进制加载“会话与审批”“异常排查”；首屏/导航/分区/主题/动作随定义改变；恢复旧版不重做任务 | PASS：两模板帧不同；发布 rev1→rev2→回滚生成 rev3，渲染旧首页，回合数不变 |
| TU02 | 两端读同一份定义与数据快照；操作名/资源 ID/规范化参数/版本一致；受限终端只减少动作 | PASS：TUI 编译摘要 == 服务端发布摘要；`--project` 与快照逐项一致；非交互投影为空 |
| TU03 | 宽/窄/无色/非交互切换；表格转列表；图表保留数值与单位；重排/重连零写入 | PASS：窄屏 40 列内列表化；无 ANSI/Unicode 泄漏；图表 `1 个`；重排前后 turns/approvals 不变 |
| TU04 | 半截语法、未知组件、控制字符、伪造快捷键；无未授权动作/原始转义/隐式浏览器；键盘返回可信工作台 | PASS：非法定义 422 拒绝；ESC/OSC/bidi 可见转义；PTY `3` 切页 `q` 正常退出 |
| TU05 | 有结构化结果本地展示，否则安全摘要；仅应用资源明确不可显示；无适配器/浏览器不阻塞其他任务 | PASS：L1 structured / text / 明确不可显示；随后工作台正常渲染 |
| TU06 | 网页批准 + 终端 CLI 拒绝（两种顺序）、不同幂等键、超时重试、权限撤销；只有一个决定生效 | PASS：CAS 版本化裁决仅一次生效；未确认风险动作 412；同意图重放返回原回执；缺 scope 403、撤销后 401 |
| TU07 | 显式浏览器交接；不同账户/过期/换会话/重复兑换/取消均拒绝；合法打开只挂载原结果 | PASS：票据绑定 scope/call/version/host；五种拒绝均为 412/403；兑换返回原结果且 `implicit_approval=false`、`tool_reinvoked=false` |
| TU08 | 已登记应用按版本映射终端原生组件；版本未知/签名不符退 L1；适配器不执行应用脚本 | PASS：`acme.incident@2` 正确签名映射 `errors: 7 次`；错签名/未知版本退 L1；`<script>` 不出现 |

## 边界与未解决风险

- **WebUI 动态渲染不在本分支。** 设计方 codex 裁决采用 B：WebUI 以 `lane/webui-openui`（React/OpenUI 重写）为基线由另一条线集成。本分支提供共享协议（`/v1/genui/*`：注册表、模板、工作台版本、快照、意图、结果、交接）与终端侧实现；TU02 的“另一端”当前以服务端发布摘要 + 共享投影公式对齐，React 端联调与浏览器 G01–G08 属跨端集成验收待办。
- **L2 浏览器侧兑换 UI** 未在本分支；服务端原子校验/消费与各类拒绝已真机验证。
- **L3 适配器**仅内置 `acme.incident@2` 示例；注册表按 `(app_id, version, signature)` 匹配。
- 未测量真实模型调用计数；已验证的只读路径（模板、查询、渲染、重排、重连、投影）不产生任何写入，服务端亦无模型依赖。
