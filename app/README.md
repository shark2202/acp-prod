# ACP Prod App（集成交付）

一个**单二进制、单进程、同源**的 ACP Prod 交付形态：

```text
app serve
  ├── /v1/*            ACP Prod 运行时控制面（REST + SSE/WS）
  ├── /hooks/*         入站 Webhook
  ├── /healthz /readyz /metrics
  └── /                内嵌 WebUI（SPA + 静态资源）
```

CLI、WebUI、终端工作台（TUI）与 MCP 工具桥共用同一个二进制：

- `app serve` 启动运行时 + 内嵌 UI；
- `app tui [flags]` 终端工作台（与 `acp-tui` 同一套参数语义，复用 `internal/tui`）；
- `app mcp [flags]` MCP 工具桥（stdio 或 `--http ADDR`，与 `acp-mcp` 等价，复用 `internal/mcpbridge`；stdout 仅输出 JSON-RPC）；
- `app <resource> <verb>` 直接复用 `internal/cli` 的全部命令；
- 不需要反向代理、不需要 CORS、不需要把 `webui/dist` 单独部署；
- 浏览器用 Bearer 调 `/v1`，fetch-SSE 同源续传；
- `fake-agent` 仅用于本地演示/验收，不打包进产品二进制。

## 构建

```sh
# 首次/可复现构建（Node + Go）
bash scripts/build-app.sh

# 或
make app-build
```

产物：`app/dist/app`（WebUI 资产默认嵌入；`-tags appassets` 仍兼容）。

构建脚本会：

1. `npm ci` + `npm run build` 构建 `webui`；
2. 将 `webui/dist` 复制到 `app/webui/dist`；
3. `CGO_ENABLED=0 go build -tags appassets -trimpath` 生成单二进制。

> 干净检出里 `app/webui/dist` 只有 `.gitkeep`：`go build ./app` 仍可编译，但
> `app doctor` 会显示 `ui embedded: false`，`app serve` 会给出下一步（先跑
> `scripts/build-app.sh`，或把 `webui/dist` 拷入 `app/webui/dist` 后重新 `go build ./app`）。
> 一旦 `app/webui/dist/index.html` 存在，默认 `go build ./app` 即内嵌真实 UI，无需 build tag。

## 运行

```sh
export ACP_PROD_TOKEN='<bearer-token>'
./app/dist/app serve --listen 127.0.0.1:8080 --open
```

浏览器打开 `http://127.0.0.1:8080/`，输入同一个 token。

同一个二进制里的其它入口：

```sh
# 终端工作台（同 acp-tui 参数：--once --template --workbench --width --result --plan --project --session ...）
ACP_PROD_API_URL=http://127.0.0.1:8080 ACP_PROD_TOKEN=$ACP_PROD_TOKEN ./app/dist/app tui --once --template sessions-approvals
ACP_PROD_API_URL=http://127.0.0.1:8080 ACP_PROD_TOKEN=$ACP_PROD_TOKEN ./app/dist/app tui

# MCP 工具桥（stdio 或 --http；token 取 ACP_PROD_MCP_TOKEN，回退 ACP_PROD_TOKEN）
ACP_PROD_MCP_TOKEN=$ACP_PROD_TOKEN ACP_PROD_API_URL=http://127.0.0.1:8080 ./app/dist/app mcp --spec contracts/openapi.yaml
./app/dist/app mcp --spec contracts/openapi.yaml --http 127.0.0.1:8090

# 自检：ui embedded / tui / mcp bridge 状态
./app/dist/app doctor
```

常用参数（完整列表见 `docs/14-config-reference.md`）：

| 参数 | 环境变量 | 默认 |
| --- | --- | --- |
| `--listen` | `ACP_PROD_LISTEN` | `127.0.0.1:8080` |
| `--db` | `ACP_PROD_DB` | `.acp-prod/acp.db` |
| `--config-root` | `ACP_PROD_CONFIG_ROOT` | 空（禁用配置面） |
| `--agent-key` | `ACP_PROD_AGENT_KEY` | `claude-acp` |
| `--acp-protocol-version` | `ACP_PROD_ACP_PROTOCOL_VERSION` | `1`（稳定）；`2` 预览 |
| `--agent-cmd` | `ACP_PROD_AGENT_CMD` | 内置模板 |
| `--open` | — | 就绪后打开浏览器 |

`ACP_PROD_TOKEN` 只从环境读取，**不接受命令行参数**，避免进入 `ps`/shell history。

## CLI

`app` 的第一段子命令若不是 `serve` / `doctor` / `version` / `help`，会透传给
`internal/cli`：

```sh
export ACP_PROD_API_URL=http://127.0.0.1:8080
export ACP_PROD_TOKEN='<bearer-token>'

./app/dist/app sessions create --agent fake --name Integrated
./app/dist/app sessions snapshot --id sess_...
./app/dist/app turns create --session sess_... --text "hello"
./app/dist/app events tail --session sess_...
./app/dist/app db backup --to ./backup.db   # 需 ACP_PROD_DB
```

`app doctor` 打印版本、内嵌 UI 状态、DB/配置/Agent 路径与 token 是否存在（不回显值）。

> **TUI**：核心 runtime 是 headless，不包含内置 TUI；单二进制 `app` 已内嵌 WebUI。TUI 是外部的
> Claude Code / Codex / Pi-Agent，通过 `/v1` 或 ACP 网关使用运行时。
> 需要第一方 TUI 时，它是独立的新客户端工程，不在 `app` 交付内。

## 目录

```text
app/
  main.go                 # 子命令：serve / CLI 透传 / doctor / version
  webui/                  # 内嵌 SPA handler（build tag appassets）
  tools/
    acceptance.mjs        # Go 测试 + 构建 + HTTP/CLI/SSE + Chrome 冒烟
    browser-smoke.mjs     # 集成二进制浏览器冒烟
  Dockerfile              # 多阶段构建（Node → Go → distroless）
  README.md
  acceptance/reports/     # 生成物：latest.json/html
```

运行时装配在 `internal/appserver`，`cmd/server` 与 `app` 共用，避免两套
composition root 漂移。

## Docker

```sh
docker build -f app/Dockerfile -t acp-prod-app .
docker run --rm -p 8080:8080 \
  -e ACP_PROD_TOKEN='<token>' \
  -e ACP_PROD_AGENT_CMD='npx @agentclientprotocol/claude-agent-acp@latest' \
  -v "$PWD/data:/data" \
  acp-prod-app
```

镜像内 `ACP_PROD_LISTEN=0.0.0.0:8080`、`ACP_PROD_DB=/data/acp.db`、
`ACP_PROD_OBJECT_ROOT=/data/objects`。Agent 可执行文件必须存在于镜像内；
生产镜像建议自行加上 agent 运行时与凭据注入。

> Docker 构建未在本机执行（网络/镜像拉取受限）；配置按多阶段构建提供，
> 首次使用请在本机构建并验证。

## 验收

```sh
make app-test        # Go 单元/集成（app、appserver、cmd/server）
make app-acceptance  # 构建 + HTTP/CLI/SSE + Chrome 冒烟
```

**v1.0 交付验收：14/14 PASS**（Go 测试、集成构建、内嵌 UI、同源 API、
CLI 透传、真实运行时 SSE、`doctor`、Chrome 浏览器冒烟）。

报告：`app/acceptance/reports/latest.html`；完整交付说明见
[`DELIVERY.md`](DELIVERY.md)。

## 已知限制

- WebUI 的 v1.0（P0）功能与缺口继承 `webui/DELIVERY.md`：
  - 真实运行时暂无 `turn.output.delta`（G-01）与 transcript 持久化（G-02），
    聊天显示生命周期 + 明确降级，不伪造流式文本；
  - P1 管理页（Trigger/Webhook/Config 等）未交付；
  - 仅 Chrome 验证；en-US/axe/多浏览器为已知 NFR 例外。
- 单二进制内嵌 UI 不适合频繁独立发版的前端；若 UI 需要独立 CDN 发布，
  使用 `webui` 的静态部署形态，而不是 `app`。
- `app serve` 需要显式 `ACP_PROD_TOKEN`；空 token 会拒绝启动，避免无鉴权暴露。
