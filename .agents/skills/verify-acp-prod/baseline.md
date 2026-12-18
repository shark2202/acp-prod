# 验收基准（acceptance baseline）

三层，**只有第 1 层有脚本基线**。第 2 层有阈值但没有测量手段——这是当前最大的验收缺口，写在这里是为了别再把"有指标"当成"有验收"。

## 第 1 层 · 门禁基线（可复跑，PASS/FAIL 明确）

| # | 门禁 | 阈值 | 实测（2026-12-13） | 复跑 | 判定 |
|---|---|---|---|---|---|
| G1 | `make a0`（build/vet/fmt/deps/单测） | 全绿且**可复现** | **PASS**（2026-12-13 修复两处非确定性后：`make a0` 连跑 2 次绿、目标测试 `-count=10` 绿） | `make a0`（约 1–4 min） | 任一测试挂 = FAIL；两次结果不同 = FAIL（非确定性） |
| G2 | 契约闭环 `contracts/check_closure.py` | 全 PASS | **36/37**（C21 验收清单 auto block 过期） | `python3 contracts/check_closure.py` | 任一 FAIL = FAIL |
| G3 | 契约一致性 `contracts/check_consistency.py` | 全 PASS | **35/35 PASS** | `python3 contracts/check_consistency.py` | 任一 FAIL = FAIL |
| G4 | 本体与 YAML 同步 `modeling/build.py --check` | `ONTOLOGY CHECK OK` | **OK**（37 类 / 60 关系 / 17 过程 / 120 步 / 16 状态机 / 82 状态 / 123 迁移 / 76 事件 / FR 116/116） | `python3 modeling/build.py --check` | 非零 = FAIL；dist 过期也算 FAIL |
| G5 | 闭环体检 `modeling/closure_check.py` | 硬缺口 = 0 | **PASS**：硬 0 / 需裁定 6（`P-PLAYBOOK*` 已按 schema 的 `status: proposed` 归类为"提案未追溯"；`P-TURN` 与 3 个控制型状态机无终态） | `python3 modeling/closure_check.py` | 硬缺口 > 0 = FAIL；"提案未追溯"必须在结论里点名 |
| G6 | 黑盒验收 `make acceptance` | 87/87 且 FR ≥ 114/116 | **87/87 PASS**，114/116（2 WAIVED） | `make acceptance`（约 6 min） | 任一用例 FAIL = FAIL；报告须绑定当前 `prod_tree_hash` |
| G8 | ATDD 判据矩阵新鲜度 `scripts/gen_acceptance_criteria.py --check` | 与 PRD/用例/报告一致 | 通过（87 例） | `python3 scripts/gen_acceptance_criteria.py --check`（过期则 `--write`） | 不一致 = FAIL |
| G7 | onto 模型校验 `make ontology-check` | 全部 `.onto` 可 validate | 通过（本机有 `onto`；无则打印 SKIP） | `make ontology-check` | validate 失败 = FAIL；`onto` 缺失 = SKIP（不算通过） |

基准值怎么定：**门槛就是"全绿 + 可复现"**，不设百分比。理由：这是布尔门禁，不是指标。

## 第 2 层 · 产品指标基线（**当前无测量脚本**）

阈值来自 `docs/00-product-brief.md §7`，北极星已改为**无人率 ≥ 80%、审批介入率 ≤ 5%**。

| 指标 | 阈值 | 现在怎么测 | 状态 |
|---|---|---|---|
| 无人率 | ≥ 80% | 无脚本；需从 `turn.*` 事件与会话 `wait_reason` 推导 | ❌ 未测 |
| 审批介入率 | ≤ 5% | 无脚本；需 `approval.requested` / `approval.rule_applied` 计数 | ❌ 未测 |
| 回合成功率 | ≥ 95% | 无脚本；`acp_turns_completed_total` / `acp_turns_total` 可算 | ⚠️ 指标在，无人算 |
| 事件到回合注入成功率 | ≥ 99.9% | 无脚本；outbox 死信 + 注入失败计数 | ❌ 未测 |
| 常驻首 token p50 | 比冷启动低 ≥ 60% | 无脚本；无冷启动对照组 | ❌ 未测 |
| Webhook 入口 p99 | ≤ 100 ms | 无脚本；需压测 | ❌ 未测 |
| 升级通知 p95 | ≤ 30 s | 无脚本 | ❌ 未测 |
| MTTR（卡死/崩溃） | ≤ 5 min | 无脚本 | ❌ 未测 |
| 一致性（三面收敛） | 100%，冲突显式 | ACC-58 类用例覆盖冲突路径 | ⚠️ 用例有，指标无 |

**怎么测**：`python3 scripts/acceptance_metrics.py --db <data>/acp.db --since 7d [--check]`。
它按 GLOSSARY 的口径从 SQLite 计算；回合数 < 50 时输出 `UNMEASURED`，绝不当成 0% 或 100%。
无人率的判定改为**按 `turn.source` 归因**：`api`/`channel`/`email`/`supervision_reply` 视为人工来源，其余（`trigger`/`webhook`/`supervision` 等）为机器来源；另外叠加"`decided_by=human` 的审批"。
残余风险写进脚本：用静态 API key 的自动化也会被算成人工（没有 actor 列），真修需要 person-bound 身份（迁移 0010）。

**判定规则**：第 2 层任何指标"未测"时，不得在验收结论里写成"达标"；只能写"未测"。

## 第 3 层 · 证据契约（每次验证运行必须满足）

| 要求 | 说明 |
|---|---|
| 绑定代码树 | 报告须记录 `prod_tree_hash`（工作树 Go 内容哈希）+ `git_head`；**任何 `.go` 改动都会使证据失效** |
| 证据目录 | `.verify/acp-prod/<UTC-ts>/`（cleanup 不删除） |
| 最小文件集 | `up.txt`、`doctor.txt`、`proof.md`、原始响应 JSON、`server.log` |
| 失败也要留证 | 失败运行的 `server.log` 与错误体同样落盘，否则无法复盘 |
| 不伪装通过 | WAIVED / SKIP / 未测 三种状态必须在结论里显式写出，不得并入 PASS |

## 一次基线跑（脚本）

```bash
bash .agents/skills/verify-acp-prod/scripts/baseline.sh            # 跑第 1 层快检（G2–G7），跳过 G1
BASELINE_A0=1 bash .agents/skills/verify-acp-prod/scripts/baseline.sh   # 连 G1(make a0) 一起跑（慢，且当前抖动）
```

结果写入 `.verify/acp-prod/<UTC-ts>/baseline.txt`，退出码：全部 PASS 或 SKIP 为 0，任一 FAIL 为 1。
