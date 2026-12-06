# ACP Prod App · v1.0 交付说明

- **交付形态**：单二进制 `app`（CLI + 运行时 + 内嵌 WebUI，同源单进程）
- **版本**：1.0.0
- **基线 commit**：`3180e0f`（app 代码/验收）；最终文档与发布资产以仓库 `main` 与 Release 资产为准
- **二进制**：`app/dist/app`（14 MiB；SHA-256 `502a6d2702cd68379a4e4b875ced143e1ff64993ff7b29a2bd645e8794429781`）
- **交付包**：`app/delivery/acp-prod-app-v1.0.0.tar.gz`（7.9 MiB；SHA-256 以 `app/delivery/SHA256SUMS` 与 Release 资产为准）
- **对外发布**：<https://github.com/shark2202/acp-prod/releases/tag/app-v1.0.0>（tag `app-v1.0.0`，资产含 tar.gz + SHA256SUMS）
- **WebUI**：继承 `webui` v1.0（P0）交付；P1 未交付

## 1. 交付结果

| 检查 | 结果 |
| --- | --- |
| Go 单元/集成（app / appserver / cmd/server） | **PASS** |
| 集成构建（WebUI → embed → Go 二进制） | **PASS** |
| 内嵌首页 / 静态资源 / CSP / 缓存头 | **PASS** |
| 同源 API 鉴权（Bearer 200 / 缺失 401） | **PASS** |
| CLI 透传（`sessions create` / `snapshot`） | **PASS** |
| 真实运行时 SSE 生命周期 | **PASS**（`turn.queued` → `turn.completed`，大写信封） |
| `app doctor` | **PASS**（`ui embedded: true`） |
| Chrome 浏览器冒烟（连接 → 会话 → 发回合 → 降级提示） | **PASS** |
| 汇总 | **14/14 PASS** |

报告：`app/acceptance/reports/latest.html` / `latest.json`；
浏览器证据：`app/acceptance/browser-smoke.json`。

## 2. 交付物

```text
app/
  dist/app                          # 单二进制（含内嵌 WebUI）
  delivery/
    acp-prod-app-v1.0.0.tar.gz      # 二进制 + 源码 + 测试 + 报告 + 部署
    SHA256SUMS
  Dockerfile                        # Node → Go → distroless 多阶段
  README.md
  DELIVERY.md
  main.go                           # serve / CLI 透传 / doctor / version
  webui/                            # 内嵌 SPA handler（appassets）
  tools/
    acceptance.mjs                  # Go + 构建 + HTTP/CLI/SSE + Chrome
    browser-smoke.mjs
  acceptance/reports/latest.{html,json}
```

同时保留独立 WebUI 交付：`webui/delivery/acp-prod-webui-v1.0.0.tar.gz`。

## 3. 运行

```sh
export ACP_PROD_TOKEN='<bearer-token>'
./app/dist/app serve --listen 127.0.0.1:8080 --open
```

- WebUI：`http://127.0.0.1:8080/`
- API：`http://127.0.0.1:8080/v1`
- 健康：`/healthz`、`/readyz`、`/metrics`
- CLI：`ACP_PROD_API_URL=http://127.0.0.1:8080 ACP_PROD_TOKEN=... ./app/dist/app sessions create ...`
- ACP 协议版本：`--acp-protocol-version 1|2` 或 `ACP_PROD_ACP_PROTOCOL_VERSION`（FR-S7）

`ACP_PROD_TOKEN` 只从环境读取；空 token 拒绝启动。同源部署，无需 CORS 或反向代理。

## 4. 构建

```sh
bash scripts/build-app.sh        # 或 make app-build
```

脚本：`npm ci` + WebUI build → 复制 `webui/dist` 到 `app/webui/dist` →
`go build -tags appassets -trimpath -ldflags "-s -w -X main.version=..."`。

未带 `appassets` 的 `go build ./...` 仍可编译，但 UI 返回 503 并提示构建脚本，
避免发布无 UI 的二进制。

## 5. Docker

```sh
docker build -f app/Dockerfile -t acp-prod-app .
docker run --rm -p 8080:8080 -e ACP_PROD_TOKEN='<token>' \
  -e ACP_PROD_AGENT_CMD='npx @agentclientprotocol/claude-agent-acp@latest' \
  -v "$PWD/data:/data" acp-prod-app
```

> Docker 构建未在本机执行（镜像拉取受限）；配置为多阶段参考，首次使用请本地验证。
> 生产镜像需自行包含 agent 可执行文件与凭据注入。

## 6. 验收复跑

```sh
make app-test        # Go 单元/集成
make app-acceptance  # 构建 + HTTP/CLI/SSE + Chrome 冒烟
```

`app/tools/acceptance.mjs` 会重新构建二进制（因此会改变 SHA-256），并生成
`app/acceptance/reports/latest.*`。

## 7. 已知限制

- WebUI v1.0 的运行时缺口继承 `webui/contracts/capability-gaps.md`：
  - G-01 流式事件未发布；G-02 transcript 端点缺失（`turn.output` 已持久化并在回合结束后读取显示）→ 聊天为生命周期 + 回合结束后的真实完整回复；
  - P1 管理页（Trigger/Webhook/Config 等）未交付；
  - 仅 Chrome 验证；en-US/axe/多浏览器为已知 NFR 例外。
- `app` 是整体交付形态；若 UI 需要独立 CDN/发版节奏，使用 `webui` 静态部署形态。
- 单二进制包含 agent 运行时仅限可执行文件；模型/供应商凭据仍由环境或 secret_ref 注入。
- 未提交、未打 tag；交付包基于当前工作区。需要可追溯发布时，请先提交后重建
  `make app-acceptance` 与打包。

## 8. 回滚

1. 将 `app/dist/app` 替换为上一版本二进制；
2. 无数据迁移（SQLite schema 未变；若运行时版本变更，按其迁移流程）；
3. 重启进程；浏览器刷新即可。

## 9. CLI / TUI 交付边界

### CLI：已交付

`app` 内编译了完整的 `internal/cli` 命令树（与独立 `cmd/acp` 同一实现）：

- 通过 `app <resource> <verb>` 使用；`cmd/acp` 仍可单独构建，但未在本次
  `app` 交付包中另附二进制。
- 文档记录 **87/91 个 CLI case 标签**；19 个 CLI 测试函数通过；
  `go test ./...` 全绿。
- 已对集成交付二进制实测：`agents ls`、`approvals list`、`triggers list`、
  `webhooks list`、`channels list`、`senders list`、`usage show`、`audit export`、
  `config get`、`sessions create/snapshot`。
- `app db backup/check/migrate/vacuum/shell --read-only` 通过
  `ACP_PROD_DB` 注入本地维护入口（与 `cmd/acp` 一致）。

注意：`docs/16-cli-reference.md` 是全量目标命令树，其中部分命令（如
`sessions ls/get/delete/resume`、`turns ls/get`、`events history`、
`approvals get`、`triggers activate/deactivate/runs`、`gateway`、`login/logout`、
`version/completion`）尚未在 `internal/cli` 接线；不要把目标树当成已交付清单。
已交付范围以 `docs/18-acceptance-checklist.md` 的 87 个 case 标签与
`internal/cli` 实测为准。

### TUI：不在本产品交付范围

核心 runtime 定位是 **headless**；TUI 指的是用户已有的
Claude Code / Codex / Pi-Agent 等终端 agent，通过 `/v1` + WS/SSE 或 ACP 网关
作为客户端使用运行时。仓库中没有内置 TUI 源码/二进制，`app` 含 WebUI 但不含 TUI。
文档中的 `gateway` stdio 前端仍是目标能力，未在本次交付中实现。

如果需要一个**自研 TUI**（例如基于 bubbletea/tview 的第一方控制台），它是
独立的新交付物（类似 `webui` 的独立客户端），不在当前 `app` 范围内。
