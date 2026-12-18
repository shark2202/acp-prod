# ACP Prod WebUI · v1.1 交付说明（React 19 + OpenUI）

- **版本**：1.1.0
- **交付日期**：2026-12-13
- **技术栈**：React 19 + Vite 6 + React Router 7 + Zustand 4.5 + zod 4 + OpenUI 1.3.0/0.20.3
- **范围**：v1.0（P0，39 条 FR）；v1.1（P1，19 条 FR）明确延后
- **形态**：独立静态 SPA，只消费 ACP Prod 公开 `/v1`；同源反代部署
- **参考**：`formulahendry/acp-ui`（main @ `cd9c3cb`，MIT）；见 [`NOTICE`](NOTICE)

## 1. 交付结果

| 项 | 结果 |
| --- | --- |
| P0 功能需求 | **42/42 PASS**（含新增 FR-UI-GEN1..3） |
| P1 功能需求 | 19 deferred（v1.1，不在本次范围） |
| NFR | 10/13 PASS；A11Y1（未跑 axe）、COMPAT1、PERF2 书面例外（见 §6） |
| 自动化测试 | 139/139 通过（单元/组件/契约 121 + E2E 18） |
| 设计链检查 | 12/12 PASS（`tools/check_design.py`） |
| 构建 | PASS（首屏 JS 122.6 KiB gzip，CSS 40.1 KiB gzip；`tools/check_bundle.mjs` 门禁通过） |
| 生成式 UI | OpenUI Lang 渲染 + Markdown 回退 + 白名单动作 + 原生动作条（E2E-13） |
| 真实运行时冒烟 | **PASS**（Go `cmd/server` + `cmd/fake-agent`，Chrome，同源反代） |

完整报告：`acceptance/reports/latest.html` 与 `latest.json`；真实运行时证据：
`acceptance/runtime-smoke.json`；命令日志：`acceptance/logs/*.log`。

## 2. 交付物

```text
webui/
  dist/                       # 生产构建（静态 SPA）
  delivery/
    acp-prod-webui-v1.0.0.tar.gz   # 约 712 KiB；136 个文件（源码/测试/构建/报告/部署）
    SHA256SUMS
  deploy/nginx.conf           # 同源反代参考配置（含 SSE/安全头）
  tools/
    acceptance.mjs            # 验收运行器
    fake-server.mjs           # 契约/E2E fake ACP Prod
    runtime-smoke.mjs         # 真实运行时浏览器冒烟
    check_design.py           # 设计链闭合检查
  tests/                      # 单元/组件/契约/E2E
  src/                        # 应用源码
  acceptance/reports/latest.{html,json}
```

校验和见同目录 `SHA256SUMS`（`shasum -a 256 -c SHA256SUMS`）。

> 交付包由当前**未提交工作区**构建（基线 `HEAD=8575b02`）。若要求可追溯的
> 发布 commit，请在提交后重新执行 `npm run acceptance` 与 §2 的打包命令。

`dist/` 与 `delivery/` 为生成物；源码与测试可独立复跑。

## 3. 复跑验收

```sh
cd webui
npm ci
npm run acceptance
```

真实运行时冒烟（可选，需先启动 ACP Prod）：

```sh
# 终端 1：真实运行时（示例；端口/DB/agent 按环境调整）
ACP_PROD_TOKEN=smoke-token \
ACP_PROD_LISTEN=127.0.0.1:19090 \
ACP_PROD_DB=/tmp/acp-webui-smoke/acp.db \
ACP_PROD_AGENT_KEY=fake \
ACP_PROD_AGENT_CMD=/tmp/acp-webui-smoke/fake-agent \
go run ./cmd/server --mcp-command=

# 终端 2：验收 + 真实运行时冒烟
ACP_PROD_BASE_URL=http://127.0.0.1:19090 \
ACP_PROD_TOKEN=smoke-token \
ACP_PROD_AGENT_KEY=fake \
npm run acceptance
```

单独的浏览器 E2E（fake server 同源托管 `dist/`）：

```sh
npm run build
npx playwright test
```

## 4. 部署（强制同源）

运行时当前**没有 CORS**（G-13），浏览器 WebSocket 也无法设置
`Authorization`（G-03）。因此 v1.0 的部署方式是：

```text
https://webui.example.com/        → dist/ 静态资源
https://webui.example.com/v1/*    → ACP Prod /v1（反代）
```

1. `npm run build`；
2. 将 `dist/` 放到反代静态根；
3. 按 [`deploy/nginx.conf`](deploy/nginx.conf) 配置：透传 `Authorization`、
   `Idempotency-Key`、`Last-Event-ID`、`X-Request-ID`；
4. `/v1/` 关闭 buffering/cache，读超时 ≥ 1h（SSE）；
5. 浏览器打开页面，输入 Base URL（默认当前 origin）与 Bearer token。
6. 反代**不代持** token；浏览器逐请求带 Bearer。

安全建议：生产启用 TLS；不要用 `localStorage` 存 token；共享机器不勾选
「记住到本标签页」；CSP 使用 `deploy/nginx.conf` 中的版本。

## 5. 已交付能力（P0）

- 连接/身份：whoami 验证、workspace/environment/scopes 展示、401/403/网络错误；
- 会话：列表/过滤/创建、详情、suspend/resume、park、complete、删除、深链；
- 回合：发送（幂等）、事件投影、取消、队列满、终态、降级提示；
- 实时：fetch-SSE、游标续传、去重、resync、退避/可见性、流健康；
- 审批：待办列表/详情/倒计时/批准/拒绝/过期处理；
- 升级：开放列表/详情/通知记录/人类回复；
- Agents：只读列表/能力/状态/错误；
- 事件检查器：原始事件、类型/会话过滤、暂停、HTTP 诊断、脱敏提示；
- 设置：主题、连接状态、token 存储策略、退出。

## 6. NFR 例外（书面）

| NFR | 状态 | 说明 |
| --- | --- | --- |
| NFR-UI-PERF2 | blocked | 未测量 1k 消息/10k 事件下的长任务与内存；v1.0 有界缓冲/虚拟化未做极端压测 |
| NFR-UI-A11Y1 | blocked | 未运行 axe/WCAG 独立检查（依赖安装网络失败）；键盘/焦点/aria 已实现但未独立验收 |
| NFR-UI-COMPAT1 | blocked | 仅 Chrome E2E；Firefox/Safari/Edge 未验证 |
| NFR-UI-I18N1 | blocked | v1.0 仅 zh-CN；en-US 未交付 |

这些例外不阻塞 P0 功能验收，但**不宣称完整 NFR 通过**。v1.1 应补齐或明确豁免。

## 7. 运行时缺口与适配

| 缺口 | 现象 | UI 处理 |
| --- | --- | --- |
| G-01 | 无 `turn.output.delta` / 工具事件 | 显示生命周期 + 回合结束后可读取的真实 `turn.output`；提示「未提供流式增量」 |
| G-02 | 无 transcript/历史端点；`turn.output` 已持久化并可读 | 刷新后显示已查询到的回合/输出；不声称完整历史 |
| G-03 | 浏览器 WS 无法带 Authorization；无 ticket | v1 用 fetch-SSE；WS 未启用 |
| G-04 | snapshot 字段不全 | 客户端组合 session/turns/approvals |
| G-05 | 会话 config catalog 未暴露 | 隐藏配置项 UI |
| G-06 | 审批详情端点缺失 | 用列表字段 |
| G-07 | 升级 resolve/reopen 缺失 | 只提供回复 |
| G-08 | SSE 无 15s 心跳 | 45s stale 重连 |
| G-09 | 创建会话/回合形状漂移 | 适配层（`agent` / `text`） |
| G-10 | OpenAPI 覆盖不足 | 手写类型 + 契约测试 |
| G-11 | 富内容不可表示 | v1 文本/代码/工具摘要 |
| G-12 | UI 写入审计记为 `api` | 用 `request_id` 关联 |
| G-13 | 无 CORS | 同源反代 |
| G-14 | debug 事件需 admin | 检查器不依赖 |
| G-15 | `session.suspended` 未登记 | 忽略未知事件 + 资源校验 |
| G-16 | SSE 信封大写 | 双形状归一 |
| G-17 | `/v1/events` 仅 SSE | 有界缓冲，不声称完整历史 |
| G-18 | 创建会话忽略 `name` | 创建后 PATCH |

详见 [`contracts/capability-gaps.md`](contracts/capability-gaps.md)。

## 8. 回滚

客户端无服务端状态：

1. 将 `dist/` 换回上一版本（或反代指向旧目录）；
2. 不需要数据迁移；
3. 浏览器刷新即可；
4. 若新版本引入不可兼容的 API 用法，保留 `base` 路径与旧包即可回滚。

## 9. 已知限制

- P1 管理页未交付：Trigger、Webhook、EventSubscription、Sender/Message、
  Channel/Binding、Config apply、Audit/Usage、MCP token、审批 remember、
  升级 resolve/reopen、会话 config option。
- 流式对话能力受 G-01/G-02 限制；v1.0 的「聊天」是回合生命周期 + 可用摘要，
  不是完整 token 流。
- 事件检查器只保留最近 5,000 条（可配常量）；HTTP 诊断 200 条。
- 无 Service Worker/PWA；无桌面/移动打包。
- 无默认遥测；诊断仅在本地内存，可手动复制/导出（当前 UI 提供复制 JSON）。

## 10. 验收命令摘要

| 门 | 命令 | 结果 |
| --- | --- | --- |
| 设计链 | `uv run --no-project webui/tools/check_design.py` | 12/12 PASS |
| 类型 | `npm run typecheck` | PASS |
| 单元/组件/契约 | `npx vitest run` | 75/75 PASS |
| 构建 | `npm run build` | PASS |
| 浏览器 E2E | `npx playwright test` | 16/16 PASS |
| 真实运行时冒烟 | `node tools/runtime-smoke.mjs` | 3/3 PASS |

（验收运行器分别记录这些命令及日志，见报告。）

## 11. 下一步（v1.1）

1. 运行时补 G-01/G-02（流式事件 + transcript/输出持久化）后开启完整聊天；
2. 交付 P1 资源管理页与配置 apply/rollback；
3. 补 NFR：axe/WCAG、Firefox/Safari、en-US、10k 事件压测；
4. 运行时补 CORS 或继续强制同源；
5. 将 UI 写入标识为 `surface=web`（G-12），完善审计归因。
