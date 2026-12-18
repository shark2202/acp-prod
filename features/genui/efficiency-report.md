# GenUI G08 / T08 效率、质量、成本实测报告

复跑命令：

```bash
python3 features/genui/acceptance/measure_g08.py --repo .
```

- 最近一次测量：`20261218T061621Z`（UTC），证据目录 `.verify/acp-prod/20261218T061621Z-g08/`（JSON：`g08-measurement.json`、浏览器日志、服务日志）。
- 本报告由脚本生成，是实施方测量记录，不是独立验收结论；验收由独立验收方判定。

## 1. 固定任务集与环境

- 固定条件：权限=single workspace token admin:*；设备=local macOS host；网络=127.0.0.1 loopback；浏览器=Chrome headless via Playwright；agent=fake-agent (no real model wired)；每任务重复 N=16（审批任务 N=1）；按期 SLA=5000ms。
- 三栏基线 = WebUI 现有界面（`/`、`/inbox/approvals`）；GenUI = `/workbench` 共享定义工作台；TUI = `app tui` 真实二进制。
- 任务集（可比 5 项，两侧同结构计时）：首次渲染、进入审批视图、F5 重载恢复、移动端 390px 重排、批准一条审批（N=1，人工确认 1 次）。信息项（结构不同，不计入 P95 对比）：GenUI 显式刷新按钮 vs 基线整页 reload（基线无刷新控件）。GenUI 专有（无基线对照）：本地排序/筛选/分页、模板切换首次/缓存命中、TUI 渲染与 L1 结果。

## 2. GenUI 侧结果（按首次生成 / 缓存命中 / 纯数据刷新分组）

| 任务 | 通过 | 通过率 | P50 | P95 | 按期率 | 模型调用 | 业务写入 | 人工干预 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| **首次生成** | | | | | | | | |
| g01_first_render | 16/16 | 100% | 137 ms | 155 ms | 100% | 0 | 0 | 0 |
| g02_open_approvals | 16/16 | 100% | 184 ms | 197 ms | 100% | 0 | 0 | 0 |
| g08_template_switch_first | 16/16 | 100% | 151 ms | 251 ms | 100% | 0 | 0 | 0 |
| tui_first_render | 16/16 | 100% | 9 ms | 514 ms | 100% | 0 | 0 | 0 |
| tui_approvals_page | 16/16 | 100% | 8 ms | 14 ms | 100% | 0 | 0 | 0 |
| **缓存命中** | | | | | | | | |
| g09_template_switch_cache_hit | 16/16 | 100% | 11 ms | 15 ms | 100% | 0 | 0 | 0 |
| tui_cache_hit_repeat | 16/16 | 100% | 8 ms | 10 ms | 100% | 0 | 0 | 0 |
| **纯数据刷新** | | | | | | | | |
| g03_reload_recovery | 16/16 | 100% | 145 ms | 171 ms | 100% | 0 | 0 | 0 |
| g04_mobile_reflow | 16/16 | 100% | 27 ms | 30 ms | 100% | 0 | 0 | 0 |
| g06_pure_data_refresh | 16/16 | 100% | 58 ms | 63 ms | 100% | 0 | 0 | 0 |
| tui_narrow_reflow | 16/16 | 100% | 8 ms | 8 ms | 100% | 0 | 0 | 0 |
| tui_result_l1 | 16/16 | 100% | 6 ms | 6 ms | 100% | 0 | 0 | 0 |
| **交互/审批与专有能力** | | | | | | | | |
| g07_local_sort_filter_page | 16/16 | 100% | 56 ms | 59 ms | 100% | 0 | 0 | 0 |
| g05_approve_with_confirm | 1/1 | 100% | 133 ms | 133 ms | 100% | 0 | 2 | 1 |

## 3. 三栏基线结果

| 任务 | 通过 | 通过率 | P50 | P95 | 按期率 | 模型调用 | 业务写入 | 人工干预 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| b01_first_render | 16/16 | 100% | 146 ms | 194 ms | 100% | 0 | 0 | 0 |
| b02_open_approvals | 16/16 | 100% | 202 ms | 229 ms | 100% | 0 | 0 | 0 |
| b03_reload_recovery | 16/16 | 100% | 145 ms | 176 ms | 100% | 0 | 0 | 0 |
| b04_mobile_reflow | 16/16 | 100% | 35 ms | 38 ms | 100% | 0 | 0 | 0 |
| b05_approve | 1/1 | 100% | 56 ms | 56 ms | 100% | 0 | 1 | 1 |
| b06_refresh_reload | 16/16 | 100% | 151 ms | 203 ms | 100% | 0 | 0 | 0 |

## 4. 跨端与基线对比（可比 6 项）

| 指标 | GenUI | 三栏基线 |
| --- | --- | --- |
| 样本数 | 65 | 65 |
| 关键任务通过率 | 100.0% | 100.0% |
| 按期率（≤5000ms） | 100.0% | 100.0% |
| 交互 P95（合并可比样本） | 187 ms | 207 ms |
| 模型调用总数（含 turn 表对账） | 0 | 0 |
| 令牌数 | 0（无模型调用） | 0（无模型调用） |
| 单位按期通过根目标成本（模型调用/令牌/人工干预） | 0.0 / 0.0 / 0.2 | 0.0 / 0.0 / 0.2 |
| 数据库存储增量 | 716800 bytes | （同一服务进程内测量） |

单位成本口径：counts only (model calls/tokens/human interventions); no monetary pricing data available, so no currency claim。

## 5. 结论（严格门槛）

**判定：达标**

判定规则：关键任务全部通过、按期率不低于基线、交互 P95 不高于基线、单位成本不增加，四项全满足才判「达标」；缺基线样本或零通过判「未触发」；任一不满足判「未达标」。

## 6. 诚实边界与未测量项

- **无真实模型接入**：本次环境 `fake-agent` 不调用任何 LLM，`turn` 表增量为 0，模型调用=0、令牌=0；因此“首次生成”指共享定义模板的编译与首次渲染（无生成器调用），“缓存命中”指已加载模板/快照的重复渲染，“纯数据刷新”指重新查询快照；不宣称模型提示缓存收益。
- **无货币定价数据**：不把调用/人工干预换算成货币金额，也不宣称“降本”；单位成本仅报告可核对的计数（模型调用、令牌、人工干预）。
- **样本量与环境**：单机回环网络、Chrome headless、N=16（审批任务 N=1）；P95 受本机负载影响，仅代表本次样本，不构成跨设备 SLA。
- **存储**：仅记录 DB 文件字节增量；不包含对象存储/日志轮转长期成本。
- **十万休眠 Agent**：模板按需在用户打开/切换时编译渲染，无后台预生成路径（代码中不存在预生成循环）；未做十万规模压测。
- **外部工具**：本次任务集不调用外部 MCP 工具（外部工具调用=0）；MCP Apps 隔离宿主与 L2/L3 见 terminal-acceptance.md。

## 7. 真实模型在环（真实 agent）与「读路径零模型调用」证明

复跑命令：

```bash
python3 features/genui/acceptance/measure_g08_real.py --repo .   # 1 轮真实对话 + GenUI 读路径复测
```

- 环境：真实 `acp-prod` + 本机已安装/已登录的 `pi-acp`（`--agent-key pi --agent-cmd /Users/mac/.npm-global/bin/pi-acp`）；provider/model 读取本机 pi 配置：**provider=`bytebroad`，model=`deepseek-v4.1-flash-1214`**（来源 `~/.pi/agent/settings.json` + `models.json`，抓取日期 2026-12-18；实际 agent 可能按 pi-acp 内部默认选择其他模型，本环境无法从 ACP 会话中回读 provider 元数据，此点已如实标注）。
- 真实模型生成（N=1，成本控制）：回合 `succeeded`，输出 `ping`，墙钟 **2512.8ms**（含 agent 进程启动/握手/一次生成）；**模型调用数=1**（`turn` 表 +1）。
- **令牌/费用：agent 未上报 usage**（服务端 `usage_record` 的 input/output tokens 均为 0，`/v1/usage?group_by=session` 返回 0/0），因此真实令牌数**未获取**；见 §8。
- GenUI 读路径（同一真实-agent 服务，真实 Chrome + 真实 `app tui`，每任务 N=1）：首次渲染、进入审批视图、重载恢复、移动端重排、批准审批、纯数据刷新、本地排序/筛选/分页、模板切换首次/缓存命中 —— 浏览器任务 **9/9 通过**；TUI 首次渲染/缓存命中/纯刷新/窄屏/L1 结果 **5/5 通过**；运行前后 `turn` 表不变（0 新增）、usage tokens 增量 **0/0**、`genui_workbench` 行数 **0**（没有为任何 agent 预生成工作台）。
- 结论：**模板编译/渲染与真实模型生成分开计量**；GenUI 读路径在真实-agent 服务上模型调用=0、令牌=0（读路径不烧模型），该子项**达标（样本内）**；真实模型生成本身只有 1 个成功样本，**不构成模型成本基线**（见 §8/§10）。
- 用量采集更新（lane/usage-real）：真实 `pi-acp` 回合 succeeded，但响应里没有 token usage，只有 `usage_update` 上下文占用；服务端现在如实返回 `tokens_reported=false`、`input_tokens/output_tokens=0`、`cost_usd=null`、`cost_status=unreported_tokens`，并把 `context_reported=true / context_tokens=1000000` 单独记录 → 证明「未上报 ≠ 0 消耗」是产品级固定语义，能力上限在 agent 侧（`pi-acp` 未在 `session/prompt` 响应里上报 token）。

## 8. 货币成本

- 公开单价来源：**未获取**。本次使用的 provider/model（`bytebroad` / `deepseek-v4.1-flash-1214`）是本地配置的聚合通道与内部模型标识，未找到可引用的公开 per-token 价目表；且 agent 未上报令牌数。
- 结论：**未获取单价 → 不给货币结论**（不编造单价、不换算美元、不宣称降本）。若需货币口径，需补：可引用的官方价目表 URL + 抓取日期 + agent usage 上报（当前为 0）。

## 9. 规模：1000 休眠 agent + 触发器

复跑命令：

```bash
python3 features/genui/acceptance/measure_g08_scale.py --repo . --agents 1000 --triggers 20
```

- 方法：干净数据目录启动真实 `acp-prod`，用公开 API 并发创建 1000 个休眠 agent（`adapter=fake`、指定 `argv`、无会话）与 20 个 manual 触发器（指向同一控制会话），记录冷启动、DB 大小与计数，然后**重启同一 DB** 复测。
- 结果（2026-12-18 样本）：1000/1000 agent 创建成功（16 并发，总耗时 **202.3ms**）；20/20 触发器创建成功；DB 大小 **1,183,744 bytes**；冷启动（带 1000 休眠 agent）**103.8ms**（首次启动含迁移/预热 418.2ms，单列参考）；重启前后 `turn`=0、`usage_record` tokens=0、`genui_workbench`=0。
- **禁止预生成工作台的证据**：`genui_workbench` 行数在创建 1000 agent 前后与重启后均为 **0**；`turn` 表为 0（无模型调用）。模板定义是内置静态注册表，按用户打开/切换时编译渲染，代码中无后台预生成路径。
- 规模上限说明：本次用公开 API 逐条创建（无批量端点），并发 16；1000 规模未触发限流（`ACP_PROD_RATE_LIMIT` 测试环境放宽），未测 10 万规模。

## 10. 诚实总结（哪些达标、哪些仍未触发/未测）

| 项 | 结论 |
| --- | --- |
| 固定任务集模板编译/渲染效率（§1–§4，N=16 同结构计时） | **达标（样本内）**：连续三次 GenUI P95 184–187ms < 基线 199–207ms；通过率/按期率 100% 对 100%；模型调用 0、业务写入 0 |
| GenUI 读路径在真实-agent 服务上零模型调用/零令牌 | **达标（样本内）**：9/9 浏览器 + 5/5 TUI 任务通过，turn 表与 usage 增量均为 0，`genui_workbench`=0 |
| 真实模型生成成本基线（模型调用/令牌/延迟） | **部分触发**：1 次成功回合（2512.8ms、模型调用=1），但 **令牌未上报（0）**，样本量 N=1 不足以作为基线 |
| 货币成本换算 | **未触发**：未获取公开单价（bytebroad/deepseek-v4.1-flash-1214）且无令牌数；不给货币结论 |
| 1000 休眠 agent 规模 | **达标（样本内）**：1000/1000 创建、20/20 触发器、DB 1.18MB、冷启动 103.8ms、零模型调用/零工作台预生成（重启前后一致）；未测 10 万规模，无批量创建端点 |
| 10 万 agent / 跨设备 SLA | **未测**：不在本次范围 |

边界：单机回环网络、Chrome headless、无真实模型接入的模板测量与真实模型测量分开；真实模型仅 1 轮（成本控制），provider/model 元数据来自本机 pi 配置而非 ACP 会话回读；本报告是实施方测量记录，不是独立验收结论。
