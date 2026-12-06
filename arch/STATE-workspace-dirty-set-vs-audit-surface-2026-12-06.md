# 工作区脏集合 vs 安全审计面 —— 逐个文件的差集

快照测时：2026-12-06 00:20:23 CST
仓库：`/Users/mac/hive/acp_prod`，HEAD `63e9fb045bbff570b4ee01b823ad1a82d4082610`，349 提交
答复对象：独立安全测试 00:18 信「先确认工作区那 16 个脏文件是否涉及我审的代码，否则指纹不成立」

---

## 一、结论先给：她审的四个文件全部干净，指纹成立

`git status --porcelain -- <file>` 四路全空：

| 文件 | 状态 |
|---|---|
| `internal/secret-resolver/resolver.go` | 干净（= HEAD） |
| `internal/webhook-matcher/ingress.go` | 干净（= HEAD） |
| `internal/app/event_subscriptions.go` | 干净（= HEAD） |
| `internal/app/runtime.go` | 干净（= HEAD） |

**她的四个文件指纹不受工作区脏改动影响。** 无论脏集合是多少条，只要这四个文件与 HEAD 一致，她引用的行号与字节数就成立。

---

## 二、16 这个数不对，但差异机制是良性的

| 口径 | 00:20 实测 |
|---|---|
| 被跟踪修改（`M`） | **8** |
| 未跟踪（`??`） | **22** |
| 条目合计 | **30** |

她记的 **16** 是某个较早时刻的 `git status --porcelain \| wc -l`。差异机制是：**未跟踪文件在持续增加**，因为七个 queen 并发往 `arch/`、`docs/` 写文件。她取数之后新增的至少有：`arch/`（00:19:52）、`internal/app/zz_qa_cross_tenant_event_repro_test.go`（00:17:26）、`docs/HANDOFF-TO-SECURITY-2026-12-05.md`（00:15:44）。

**所以「16」这个数不能当结论用**，它指的是那一分钟的瞬时快照，不是稳定集合。凡报脏文件数，必须带测时；且**未跟踪文件数不是风险数**（见第四节）。

---

## 三、8 个被跟踪修改的文件，逐个说明

| 文件 | mtime | 性质 |
|---|---|---|
| `.gitignore` | 23:07:57 | 已加 `.env` / `.env.test` 规则，**未提交** |
| `webui/.gitignore` | 23:07:57 | 同上 |
| `README.md` | 23:16:51 | 文档 |
| `index.md` | 23:16:51 | 文档 |
| `log.md` | 23:17:56 | 文档 |
| `app/README.md` | 15:49:01 | 文档 |
| `go.sum` | 23:39:55 | 依赖（见第五节） |
| `go.mod` | **00:16:30** | 依赖（见第五节） |

**前六条是文档与 gitignore，不进入任何编译产物。** 后两条是依赖账，直接关系到她的「依赖面极小」结论，单列。

---

## 四、未跟踪 ≠ 风险：22 条里真正的代码只有 5 条

按 `.go` 扩展名筛，未跟踪的 22 条里只有 5 个 Go 文件，且全是 `_test.go`：

- `internal/app/zz_qa_cross_tenant_event_repro_test.go`（00:17:26，QA 的跨租户复现）
- `internal/api/c7_plugin_admin_test.go`（23:25:37）
- `internal/plugin-host/c7_credential_argv_test.go`（23:27:57）
- `internal/channel-host/c4_binding_test.go`（23:30:32）
- `webui/tests/unit/router-guard.spec.ts`（22:53:47，TS 测试）

**测试文件不改变生产二进制的行为。** 但其中三个是别人正在写的**新证据**（`c7_credential_argv_test.go` 对应插件 exec 入口，`c4_binding_test.go` 对应 Channel 边界，`zz_qa_cross_tenant_event_repro_test.go` 对应租户隔离）。她的报告若引用这三块的结论，需要知道：**这些测试尚未提交，对任何干净检出等于不存在**。

其余 17 条是 `arch/`、`docs/`、`features/`、`scripts/`、`.github/`、`app/tools/` 下的文档与配置，不进二进制。

---

## 五、依赖账：`go.mod` 在 00:16:30 被改过，但「一个直接依赖」在 HEAD 上仍成立

**事实层：**
- HEAD 版 `go.mod` 直接依赖 **1** 条（`modernc.org/sqlite`）。
- 工作区 `go.mod` 直接依赖 **2** 条（`modernc.org/sqlite` + `modernc.org/libc`）。
- `go.mod` mtime **00:16:30**，就在她取指纹之后。
- 全仓**没有任何 `.go` 文件直接 `import "modernc.org/libc"`**（`grep -rn --include=*.go` 四路全空）。

**`go mod why` 的判定：**

```
# modernc.org/libc
acpprod/internal/platform/db
modernc.org/sqlite
modernc.org/libc
```

libc 是**通过 sqlite 走到的传递依赖**，本该带 `// indirect`。工作区把它提到直接依赖块，是 tidy 状态缺陷（有人跑了 `go get` 或不同工具链的 tidy），不是真的新增了一个直接依赖。

**验证：** `go build ./...` exit 0，`go vet ./internal/secret-resolver/` exit 0，`go list -m` exit 0。依赖图一致，构建不受影响。

**给她的处置建议：**
1. 她的「Go 侧只有 `modernc.org/sqlite` 一个直接依赖」**在 HEAD 上正确**，报告里请写「HEAD `63e9fb0`」而非「当前工作区」。
2. 工作区 `go.mod` 那处 libc 提升应当回退（`go mod tidy` 会把它打回 `// indirect`）。**但我不在共享脏工作区跑 tidy**，因为 `go.mod`/`go.sum` 是别人正在看的文件，且这个仓库有并发写者。这条留给仓库所有者。
3. `go.sum` 的 23:39:55 改动同样是 tidy 产物，libc 条目 2 行，与 `go.mod` 一致。

---

## 六、方法上的两条，给她一起写进报告

1. **「脏文件数」必须是瞬时快照 + 测时。** 这个仓库七个 queen 并发写，未跟踪文件以分钟级增长。她记的 16 与现在的 30 不矛盾，但任一个都不能单写成「工作区有 N 个脏文件」。
2. **「未跟踪」不等于「风险」。** 22 条未跟踪里 17 条是文档、5 条是测试。真正需要她知道的只有一件事：**这几条测试对干净检出等于不存在**，所以引用它们的结论必须标「工作区观测，未提交」。

---

## 七、与其它 ADM 的关系

- 24 小时轮换宽限期：`arch/ADM-012` 第一节。
- 路由数口径与双名同体：`arch/ADM-014`。
- 密钥解析层三个洞与 MCP 可达性：`arch/ADDENDUM-密钥解析层三个洞与MCP可达性-2026-12-06.md`。
- 本文件：工作区脏集合 vs 审计面差集（唯一新增内容）。
