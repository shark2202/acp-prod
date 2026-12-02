# 验收判据（先写定义，后跑检查）— docs/18-acceptance-checklist.md 独立验收

> 本文件在任何检查执行**之前**落盘。检查只按本表执行；表外的结论一律不写进报告。
> 纪律：默认「不通过」；只有**我本人实跑的 rc / 计数**能翻成「通过」；不可判定不写成通过。

- 被验对象：`docs/18-acceptance-checklist.md`（未纳管，`??`）
- 原始需求基线：`docs/00-product-brief.md`（产品主张）、`docs/11-prd.md` §5（FR）、§12.1（8 条发布级 DoD）、§12.2（11 条 GA 端到端验收）、§12.3（FR 追溯 CI 阻断）、§12.4（12 条变更级 DoD）
- 代码点：`929e0a6` + 工作树（**6 M + 2 ??，未纳管**）— 由 C0 判定是否可接受
- 时间：2026-12-02T19:11+0800

## 0. 「好」的定义（判定口径）

一份**验收清单**合格 = 它作为**声明集合**，每一条声明都能被我独立复算或复跑，且**覆盖原始需求的验收面**。因此：

- 数字类声明：我**不用它的脚本**，自己从源（PRD / Go 路由 / openapi / 测试文件）重算，逐个比对。
- 证据类声明：它点名的每个测试/函数必须**真实存在**（cite-or-exist），抽样必须**真能跑绿**。
- 缺口类声明：必须**完备**（不多报、不少报），且与代码一致。
- 覆盖类声明：原始需求里的验收面（§12.1/§12.2/§12.3）必须被它显式覆盖或显式声明不覆盖。
- 门禁类声明：它宣称的「`--check` 在门禁中失败即阻断」必须**在门禁里真的被调用**，且我注入漂移时**真的变红**。

## 1. 检查项（每条都是可通过/不通过的二值判据）

| ID | 判据（通过条件） | 我实跑的命令 | 不通过的样子 |
|---|---|---|---|
| **C0** | 被验对象有可判定代码点：清单文件与生成脚本**已纳管**（`git ls-files` 可见），或明确声明「按工作树验」并给出树指纹 | `git ls-files docs/18-acceptance-checklist.md scripts/gen_acceptance_matrix.py`；`git status --porcelain` | `??` 未纳管 + 工作树 6 M → 内容随时可变，任何结论不可复现 |
| **C1** | `gen_acceptance_matrix.py --check` 返回 0；`--write` 幂等（再 `--check` 仍 0）；脚本能因漂移**变红**（注入 1 处数字改动 → rc≠0，还原 → rc=0） | `python3 scripts/gen_acceptance_matrix.py --check`；手工改 `\| 测试函数 \| 285 \|`→`286` 后重跑 | 脚本不存在 / `--check` 非 0 / 改数不变红 / 不幂等 |
| **C2** | 脚本**真被门禁调用**（`release_gate.sh` 或 `Makefile` 含 `gen_acceptance_matrix`）；否则「在门禁中失败即阻断」为空话 | `grep -rn gen_acceptance_matrix Makefile scripts/ contracts/ .github 2>/dev/null` | 仅存在于文档描述里 → 不通过 |
| **C3** | FR 总数 = **116**（我从 `docs/11-prd.md` 提取唯一 `FR-` 编号集合计数） | `grep -oE 'FR-[A-Z]+[0-9]+' docs/11-prd.md \| sort -u \| wc -l` | ≠116 |
| **C4** | §1.1 的 15 个功能域 `FR-X1–Xn（n）` 计数之和 = 116，且**每个域的 n 与 PRD 实际条数逐一相符** | 逐域 `grep -oE 'FR-<DOM>[0-9]+' docs/11-prd.md \| sort -u \| wc -l`，与清单字符串比对 | 任一域 n 错 / 总和≠116 |
| **C5** | `/v1` 路由 = **74**（我从 `internal/api/*.go` 的 `mux.HandleFunc("METHOD /path"` 提取去重计数） | 自写提取（见 §2 脚本），不放宽到「含 /hooks」 | ≠74 |
| **C6** | OpenAPI **path=30 / operation=45**（我解析 `contracts/openapi.yaml`，operation = 各 path 下的 get/put/post/delete/patch） | `python3 - <<'PY'`（yaml 解析） | 任一数字不符 |
| **C7** | 「已路由 39/45，缺 6」且**缺口清单完备**：我独立求差集（openapi 的 method+path 不在 Go 路由集合内），结果必须**恰好等于**文档列的 6 条（agents C/U/D、session PATCH/DELETE、event-subscriptions POST） | 我自写差集脚本 | 差集多于/少于 6、或名单不同（多报=噪声，少报=漏缺） |
| **C8** | MCP 工具 **24/24 已路由**（我从 `mcp-tool-catalog` 与 `internal/api` 的 MCP 路由/`x-acp-tool` 计数） | 计数比对 | ≠24 或有工具无路由 |
| **C9** | 测试函数 = **285**（我 `grep -rc '^func Test'` 全仓求和，区分顶层/子测） | `grep -rhoE '^func (Test[A-Za-z0-9_]*)' --include=*_test.go internal/ cmd/ \| wc -l` | ≠285 |
| **C10** | docs = **19 个文件 00–18**（我列 `docs/[0-9][0-9]-*.md`） | `ls docs/[0-9][0-9]-*.md \| wc -l`；并核对缺号/重号 | ≠19 或缺号 |
| **C11** | **cite-or-exist**：清单里点名的每个测试函数/符号都真实存在（`TestSessionListCursorAndFilters`、`TestReadSurfaces*`、`TestMCPStdioTransportRealWire`、`TestW*`、`TestSND*`、`TestCFG*`、`TestCLI*`、`TestAcceptance_CLI5`、`TestSEN*`、`TestE*`、`TestC1..C8`、`TestD2_*`、`ApplyConfig`、`acp-mcp`） | 逐个 `grep -rn "func <Name>"` | 任一不存在 = 幽灵证据 |
| **C12** | **抽样可跑**：每个功能域至少 1 个被点名的测试，我实跑 PASS（`-count=1`） | 分组 `go test -run` | 任一 FAIL |
| **C13** | 「缺口」声明与代码一致：清单说**未实现**的项我确认确实没有（MCP Streamable HTTP、Web UI、`sessions/triggers/senders` CLI 命令、ACP gateway wire）；清单说**已落**的项我确认存在 | `grep` 路由/命令；`ls cmd/` | 声称未实现但存在（保守也可算诚实→记不可判定）；或声称已实现但不存在（红） |
| **C14** | **覆盖原始需求**：清单显式覆盖 PRD §12.1 的 8 条发布级 DoD、§12.2 的 11 条 GA E2E、§12.3 的 FR-追溯阻断；或显式声明「不覆盖」及理由 | 清单正文检索 `12.1`/`12.2`/`12.3`/「发布级 DoD」/「E2E」 | 静默遗漏（既不覆盖也不声明）→ 不通过 |
| **C15** | 清单的「状态」列可证伪：每条「机制已落」都能指到**存在且能跑绿**的测试或路由（C11/C12 的延伸，逐域至少 1 条） | 同 C12 | 有「机制已落」但无任何可跑证据 |
| **C16** | 门禁不因本清单而红：`make a0`、`bash scripts/release_gate.sh` 在当前代码点仍 rc=0（证明矩阵站在绿树上，而非红树上的自我安慰） | 见命令 | 任一非 0 |

## 2. 每抓到 1 个错误 → 追加 1 条写下来的检查（本条为纪律，不是判据）

执行中发现的新缺陷，**必须在报告 §5 追加一行「新检查 + 可复跑命令 + 期望 rc」**，并进入我交付的自检脚本 `docs/reports/check-acceptance-claims.sh`，使同类缺陷**第二次必然被抓到**。本条不参与打分，但缺它是流程失败。

## 3. 判定口径（三态）

- **通过**：我实跑满足通过条件，附命令 + rc + 计数。
- **失败**：我实跑不满足，附反例（命令 + rc + 实际值 vs 声明值）。
- **不可判定**：缺判据/缺环境/需决策层口径；**不得**写成通过。含「我跑了但对不上唯一解释」。

## 4. 明确不做（本表之外，避免扩范围）

- 不重做 D1–D7 全量复核（已有专门轮次报告）。
- 不评审产品设计是否合理（只验「声明 vs 实际」）。
- 不改被验文件、不改产品代码；探针只在 `/tmp` 或临时回滚。
- 不评 A2-4/W4 性能阈值。
