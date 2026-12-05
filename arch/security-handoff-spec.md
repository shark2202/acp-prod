# 安全移交单（八项）

版本 v1.1（v1.0 八项为空栏，不可派发；v1.1 填满）
生成时刻 `2026-12-05 23:50:13 CST`（由 shell `date` 注入，非手写）
所有者：架构。修订需架构改版本号。

性质：这是派活的唯一入口。口述、信件、聊天里的安全请求，一律以本表为准。
变异规则：本表按版本冻结。要加项，先改本文件并升版本号，再派活。

适用范围：`/Users/mac/hive/acp_prod`，commit `63e9fb0`。范围外零授权。

**测量基线（三条缺一不可）**：`63e9fb0` / 349 个提交 / 工作区有未提交改动。
最后一条最要紧：工作区脏，所以「HEAD 的文件」与「你现在看到的文件」可能不同。
要审代码请开干净检出（`git worktree add /tmp/acp-audit 63e9fb0`），不要审工作区。

---

## H-01 目标对象

- 仓库绝对路径：`/Users/mac/hive/acp_prod`
- 分支与 commit：`main` / `63e9fb0`（349 个提交）
- 是否只读：**只读**。任何写操作需另行授权，本条不授权。

## H-02 授权边界

- 允许的环境：仅本地。**不碰生产、不碰预发**，本仓也无远端可碰。
- 允许的测试手法：静态扫描、依赖审计（Go 侧直接依赖只有 `modernc.org/sqlite`）、`go test ./...`、`go vet`。
- 允许起服务的唯一场景：本地起 SQLite 副本打 `/v1`，用于验证鉴权是否真的拦住。
- 明确禁止：轮换任何密钥、改写 git 历史、`rm` 任何文件、向 `/hooks/{key}` 打真实入站（会消耗 HMAC 密钥并污染台账）、修改 `docs/` 与 `arch/`。

## H-03 信任边界清单

| 信任域 | 谁可以进入 | 进入后默认可信什么 | 越界点 |
|---|---|---|---|
| 公网 → `/hooks/{key}` | 任何人，只要 HMAC 对 | 认证在 `Ingest` 内，fail-closed，同步返回 | 该 mux 独立于主中间件，新挂路由不自动获得认证 |
| 公网 → `/v1/*` | 持 token 者 | `withMiddleware` 无条件认证（`p, err := s.authenticate(r)`，出错即返回） | 认证之后的判权链有 4 处空值放行（H-05） |
| plugin 执行入口 | 管理员 | `requireAdmin("plugins:write")` | exec 入参未校验（未核，不在本次范围） |
| 持有本机磁盘者 | 本机用户 | 无 | SQLite 单文件 + 密钥解析器读环境变量 |
| SQL 层租户过滤 | 服务进程 | 隔离在 SQL 谓词里，不在 `EnforceEnv` | 任何绕过仓储层的读取 |

- 该路径是否经过统一中间件：`/v1/*` 是，唯一例外是 `/hooks/*`（机制：`withHookGuard` 名字像安全边界，实际只加 request-id 与 panic 恢复）。

## H-04 敏感数据流向

| 数据类别 | 存储位置 | 传输路径 | 谁能读 | 保留期 |
|---|---|---|---|---|
| 入站 HMAC 密钥 | `secret-resolver`，来源可为 env 或裸串 | 进程内 | 服务进程 | 不落盘 |
| 用户 token | 前端内存或 sessionStorage，**不入 localStorage** | Authorization 头 | 服务端 + 持有者 | 会话 |
| 业务数据 | SQLite 单文件 | 进程内 | 服务进程 | 无自动删除 |
| `.env` 族 | 无被跟踪文件，历史 349 提交中从未提交 | 不适用 | 不适用 | 不适用 |

## H-05 已知取舍（不列此项，测试会把取舍当漏洞报）

| 位置 | 放弃了什么 | 换取了什么 | 失效条件 | 是否入台账 |
|---|---|---|---|---|
| `internal/authn-authz/authz.go:32` `action.Name == ""` 放行 | 未命名动作的判权 | 内部调用不必造 action 对象 | 有路由把用户输入当 action 传。**已排除**：全部调用点传字面量（`b.go:108` 是函数定义行不是调用点） | 是 |
| `internal/api/api.go:399` `Authorizer == nil` 放行 | 未注入判权器时的拒绝 | 测试可只注入认证 | `buildHandler` 未注入 Authorizer | 是 |
| `internal/api/b.go:95` `p, _ := principalFrom(r)` 丢 ok | 区分「无 principal」 | 少一层错误分支 | 中间件未认证即到 handler。当前不可达 | 是 |
| `internal/authn-authz/authz.go:48` `EnforceEnv` 任一侧为空即放行 | 空 workspace 资源的租户校验 | 允许非租户资源通过 | **authenticate 返回 WorkspaceID 为空的 principal**。这是本次最该验的一条 | 是 |
| `internal/secret-resolver/resolver.go:61` `default` 分支把裸串当密钥 | 配置校验 | 部署少一步 | 配置漏写 `env:` 前缀。**生产可达，真洞** | 是 |

## H-06 需评审的攻击面

- 优先打：
  1. 上表最后一行（`resolver.go:61`），验证「漏写前缀 → 用字面量当密钥 → 可伪造入站签名」这条完整链。
  2. 上表第四行（`EnforceEnv`）：`authenticate()` 是否存在返回空 `WorkspaceID` 的路径。
  3. `/hooks/*` mux 的可扩展性：新挂一条路由是否真的绕过了认证。
- 不必打（已查，附出处，请照抄不要重推）：
  - 鉴权链是否收敛在单一入口：`buildHandler` 除 `/hooks/*` 外全部过 `withMiddleware`。
  - `requireScope` 丢 ok 是否已构成绕过：中间件已兜住，不可达。
  - 前端 XSS：`webui` 唯一 `v-html` 已过 DOMPurify。
  - token 存储：不写 localStorage。
  - 依赖供应链：Go 直接依赖仅 1 个。
  - `.env` 泄露：0 个被跟踪，历史 0 次提交。
- 本次要的产出：**发布前门禁检查 + 威胁建模**，不要全量渗透。

## H-07 报告格式

- 只要可复现攻击路径，不要漏洞清单式评级。
- 每条须含：入口、落在哪条边界、复现步骤、影响、修复点（文件:行）。
- 「无法复现」的项单独成节，不得混入已复现项。
- 任何「存在/不存在」的主张必须附 `ls`/`git ls-files` 的实测输出与测量时刻。

## H-08 门禁接线

**先讲坏消息：这个仓库没有任何自动门禁。** 已核 `2026-12-05 23:50:13 CST`：`.github/` 下只有 `CODEOWNERS` 一个文件，无 `workflows/`；无 `.gitlab-ci.yml`、`Jenkinsfile`、`.circleci`；`.git/hooks/pre-commit` 不存在，`core.hooksPath` 未设置。`Makefile` 里有 `vet`/`fmt-check`/`test`/`migrate-check`/`acceptance` 五个目标，但**没有任何东西会自动跑它们**。

所以「阻断发布」目前没有执行者。CODEOWNERS 存在（20 行）却没有 CI 读它，等于注释。要说清责任：
- 阻断项：按可达性判。H-06 优先打的那三条里，凡复现出可利用路径即阻断。
- 只记录：不可达的 fail-open（`action.Name==""`、`Authorizer==nil`、`requireScope` 丢 ok）进债务台账，不阻断。
- 接受风险：架构书面批，记进 `arch/ADM-*` 编号文件，带失效条件与复查日期。

另一件必须说：`arch/` 目录**整个未被 git 跟踪**（`git status` 一行 `?? arch/`）。这些 ADM 文件只存在于本机工作区，换机、清仓即失，同事也拿不到。这是流程债，不是安全债，但会让上面的台账失效。

---

## 修订记录

- v1.0 → v1.1 `2026-12-05 23:50:13 CST`：八项由空栏填为实例。同时更正 v1.0 三处错：
  1. v1.0 说 `EnforceEnv` 是「恒真式、拿 principal 与自身比较」，**这是错的**。代码比的是请求里的 `ref.WorkspaceID` 与 principal 的 `WorkspaceID`，不是自比。真实缺陷是「任一侧为空即放行」。安全席位的描述准确，我的不准确。
  2. v1.0 说限流 `Limit <= 0` 静默关闭。在 `63e9fb0` 上全仓只有一个 `limit <= 0` 命中，位置是 `internal/event-bus-outbox/log.go:151`，语义是 outbox 日志上限，不是限流。原结论**在当前提交上不可复现**，撤出结论，保留为待重定位。
  3. v1.0 写「346 次历史提交」，实测 `git rev-list --count HEAD` = **349**。数字随提交增长，引用前必须重取。
