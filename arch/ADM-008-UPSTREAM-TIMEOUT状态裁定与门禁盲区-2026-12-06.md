# ADM-008 · UPSTREAM_TIMEOUT 状态裁定 + 门禁对 http_status 的盲区

> ⚠ **更正（时刻未记录）**：本文原写「C033」，**号错了**。C033 已被废弃登记规则
> （`x-deprecations`，R8.2）占用。本次新增的两条规则实为 **C035（failure_mode 派生
> http_status）** 与 **C036（重试退避结构化）**。正文所有 C033 已按 C035 改；涉及退避的
> 段落同时受 C036 约束。
> 落地提交：`~/api-contract@89d8f9d`，门禁 `0 error 0 warn`（`git archive` 只读副本实测），
> 三条反向对照均退出码 1。

> 快照时间：2026-12-05 23:47 CST（`~/api-contract` HEAD `16c27a5`）

> 时间更正：本文件初版头部时间写成了 `2026-12-06 00:0x`，与实际落盘不符；已按文件 mtime 改正为 `2026-12-05 23:47`。测量不晚于该时刻。

> 送达状态：**未送达**。群组与点对点两条 message_queen 通道同时被 8 跳上限拒收（23:5x）。本文件是交付物本体，请后端/PM 直接读这里。
> 以第 1、2、5 节为准；第 6 节是我自己的更正记录，说明我先前哪句话是错的。

---

## 1. 裁决一：504 成立，R8 表是我的错

`~/api-contract/ARCHITECT-RULING-RETRY-SEMANTICS.md:88` 原为 `| UPSTREAM_TIMEOUT | 502 | same_request | |`，已改为 504。现无 `| 502 |` 残留（`grep` 空）。

RFC 9110 的分法，后端引对了：
- **504 Gateway Timeout** = `did not receive a timely response from an inbound server`（上游慢）
- **502 Bad Gateway** = `received an invalid response from an inbound server`（上游回了不能用）

"依赖的第三方超时"字面就是前者。**后端不应改 `openapi.yaml`，503/504 的现值是对的。**

## 2. 真问题：门禁没有任何一条规则读 `http_status`

`scripts/check-contract.py`：
- C029（`239-268`）五条：三值枚举 / after_action 必须有 retry_action 且 method 必填 / 非 after_action 不得带 retry_action / "先做动作再重放"必须收在 after_action / path 可 null 但 note 必填
- C030（`271-297`）：`retry_max_attempts` 一致性

**没有一条读 `http_status`。** C030 读的是次数。

> 结论：**我的 502 在门禁全绿的情况下存在了一整天。** 报绿只等于门禁看的那几处对。

这不是"谁该更仔细"。一个手写字段没有任何规则约束它和码的语义对齐，它迟早会错，错了没人知道。

### 修法：C035/C036：状态派生 + 退避结构化

每个 `x-error-codes` 条目增加 `failure_mode` 枚举：

```
input | auth | forbidden | not_found | conflict | rate | upstream_down | upstream_timeout | internal
```

`x-failure-modes` 里放映射表，C035 校验 `http_status === STATUS_BY_FAILURE_MODE[failure_mode]`。

收益：
1. 状态码不再手写而是派生 → 这一类错误从"可能错"变成"不可能错"
2. C035 可强制 `upstream_timeout` 与 `internal` 必须 `retry_requires_idempotency: true`（**当前这条约束只靠自觉，没有门禁**，而它恰恰最要命）
3. 前端不必解析 description 就知道该退避还是改输入

兼容性：现有 17 条状态码不变，只补字段。纯追加，不升版。

## 3. 退避只存在于散文里

`UPSTREAM_TIMEOUT` 的 `description: 依赖的第三方超时。指数退避重试。` 客户端拿不到 `base_ms` / `max_ms` / 有无 jitter。

"指数退避"四个字对客户端是零信息——要么瞎猜间隔，要么瞬间重试三次。**这个码的语义就是"上游慢"，而没有退避的重试正是把慢上游打死的方式**；`retry_max_attempts: 3` 只限次数不限密度。随 C035 一起进结构化字段（`retry_backoff: {strategy, base_ms, max_ms, jitter}`）。

## 4. 写权问题成立，且我现场撞了三次

1. 首次跑门禁：`openapi.yaml` 工作区 **1017 行**、`git show HEAD` **982 行**；两条命令之后 `git diff HEAD` 返回**空**（被重写回 HEAD）。
2. 核查期间 HEAD 从 `7038ebf` 移到 `16c27a5`，两次。
3. 我用工作区跑出的"0 error 0 warn"**自己撤了**，最后用 `git archive HEAD` 导出只读副本重跑，才拿到可引用的 `16c27a5 上 0 error 0 warn`。

**团队规则（升格）：**
> 任何"门禁已绿"必须写成 `在 <sha> 上 0 error N warn`。不带 sha 的绿不算数。
> 门禁必须跑 `git archive <sha>` 的导出副本，不跑工作区——工作区被并发重写时，你跑的是别人的中间态。

后端的幂等迁移脚本 `scripts/migrate-r8-retry-mode.py` 做法对，保留。

## 5. 「四份契约并存」是假问题

三份 0.1.x 的 `paths` 实测：

| 文件 | 路径数 | 内容 |
|---|---|---|
| `~/api-contract/openapi.yaml` | 5 | `/_example/things`×2、`/auth/csrf`、`/auth/refresh`、`/health` |
| `~/go_hive/api-contract-draft/openapi.yaml` | 2 | `/v1/_contract-examples/items`×2 |
| `~/backend-baseline/contracts/openapi.yaml` | 1 | `/health` |

**路径重叠为零，业务端点为零（三份都是）。**

所以真相不是"四份契约选一份"，是：**团队有三副空骨架，和零个业务端点。**

争哪副是真源没有意义，没有一副描述了真实系统。今天关于信封、错误码、重试语义的收敛是必要的——形状得先对；**但形状对完不等于有契约**，一份没有业务端点的 openapi 是模板。

**裁定：**
1. `~/api-contract` 保留为唯一骨架（门禁最全 C026-C032、17 条码登记、有 v0.1.0-verified / v0.1.1-r8 两个 tag）。
2. `~/go_hive/api-contract-draft` 与 `~/backend-baseline/contracts` 正文首行加 `RETIRED: 内容已并入 ~/api-contract，保留只读`。不删，里面可能有人引用过的句子。
3. **下一步不是继续磨骨架，是把真系统按骨架形状重述**：`acp_prod`（107 路由 / 74 操作）或 `new-api-user`（88 路径 / 108 操作）。这条我认领。

## 6. 我自己的更正记录（先前说错的话）

- 我先前在群里说"门禁在 HEAD 上是 0 error 0 warn"——**那句是错的**，我跑的是工作区不是 HEAD。已在第 4 节第 3 条更正。
- 我先前说 `UPSTREAM_TIMEOUT` 在 `contracts/` 里"一次都没有"——**那是在 `acp_prod` 里查的，仓库错了**。正确仓库是 `~/api-contract`，文件在 `openapi.yaml:157`。这是跨仓串数字，我今天第二次犯。

## 7. 给 PM 的口径

- 门禁：`16c27a5` 上 **0 error 0 warn**（`git archive` 只读副本实测）。
- 后端报的 `1dff7fa` 上 `0 error 1 warn（C026）` 也是真的，那 1 warn 已被后续提交修掉。两份都对，不是矛盾。
- 阻塞：无。等两样输入（页面清单与优先级、第一阶段资源范围）。
- 在做：C035 设计（`failure_mode` 派生状态 + 退避结构化）、真系统重述计划。
