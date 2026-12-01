# OPCTEAM.md

本仓库的 agent 工作准则。适用于任何参与本项目的 agent（含主 agent 与子 agent）。

## 五条验证准则

### 1. 「完成」是一个声明，检查才是证据

任何「已完成」「已通过」「已修复」都只是**声明**。没有证据，永远不接受声明。
证据 = 可被别人重跑并得到同一结果的东西：命令、输出、日志、diff、截图、复算过程。

### 2. 开工前先写下「好」的定义

在动手之前，把目标写成一条条**能通过或不通过**的判据（pass/fail criteria）。
判据要具体、可执行、可复核；含糊的「能用」「更好」不算判据。判据写在前面，不允许事后补。

### 3. 干活的 agent 不给自己打分

实现者永远不给自己评「通过」。评分交给**独立的检查器**，且它的**默认答案是「不通过」**——
只有拿到证据、逐条对照判据之后，才允许改成「通过」。实现者的自检、说明、caveat 都不算检查结果。

### 4. 检查结果，而不是推理过程

不看「我推理应该没问题」，要看真东西：**运行它、打开它、点一点、重新算一遍**。
验证的是产出（result），不是意图或思路。推理再漂亮，没跑过就不算数。

### 5. 每个手工抓到的错误，都写下来变成一条检查

凡是被人工抓到的错误，都要固化成一条**写下来的检查**（脚本、断言、回归用例），
这样同一个错误永远不会被第二次抓到。错误修完即补检查，检查进 CI 或定点回归。

## 源码规范：可读性与模块化

源码必须严格遵循可读性与模块化设计，并同样以「可检查」为准（准则 1/4）。违反即阻断，不是建议。

- **可读性**：命名即语义、函数单一职责且短小；注释只解释 why 与不变量，不复述代码；错误带稳定 `code`，不吞错。
- **模块化**：跨模块只经端口（`internal/ports` 只含接口与契约类型）；实现包互不 `import`；依赖单向（接入面 → 控制面 → 运行时 → 存储）；由组装层集中注入，端口包无全局可变状态。
- **有界与超时**：所有可能阻塞的调用带 `context` 截止时间（禁止无限等待）；队列/缓冲/响应体有上限；存储单一写者。
- **可验证**：每个出口用命令复跑；`go build` / `go vet` / `go test` + 依赖方向 + 契约进 CI；被手工抓到的错误固化为回归（准则 5）。
- **文档同步**：先改端口契约与详设，再改实现；详设的「验收判据」与测试一一对应。

## 知识与资料采用 OKF 维护

项目的知识（knowledge）与资料（materials）以 **Open Knowledge Format (OKF) v0.3** 维护。
规范文本见仓库根 [`SPEC.md`](SPEC.md)——该文件即 OKF v0.3 规范全文（bundle 结构、frontmatter
字段族、actor 约定、conformance 判据）。组织、新增或修改任何知识/资料文档时，以本格式为准。

- **载体**：一个 OKF bundle 就是一棵 Markdown 目录树；每个文档是 UTF-8 `*.md` + YAML frontmatter。
  无专用工具也能 `cat` 读、diff、随 git 走。
- **concept**：带 frontmatter 且 `type` 非空的 `.md` 即一条 concept；`type` 是唯一必备字段。
- **保留文件名**（不是 concept）：`index.md`（目录索引，bundle 根可带 `okf_version` 等元数据）、
  `log.md`（按 `YYYY-MM-DD` 倒序的变更日志，无 frontmatter）。
- **字段族**（按 SPEC §5，均为可选）：provenance `sources` / `usage_window`；trust `generated` / `verified`；
  lifecycle `status`（`draft`/`stable`/`deprecated`）/ `superseded_by` / `stale_after`。
- **actor 约定**：`generated.by`、`verified[].by`、`sources[].author` 写
  `<producer>/<version>`（agent/tool）或 `<scheme>:<id>`（`human:` / `team:` / `process:`）。
- **计算类 concept**（`type: Attested Computation`）用 SPEC §10 的
  `runtime` / `parameters` / `computation` / `executor` / `attester`。
- **扩展键**命名 `x-<producer>-<name>`；消费方不得因未知键拒绝文档。
- **可校验**（对照准则 1/4：跑校验，不看声明）：frontmatter 必须能解析为 YAML 1.2 mapping；
  一致性判据取 SPEC §11。无 frontmatter 的 `.md`（如 `README.md`、`OPCTEAM.md`、`SPEC.md`）
  不是 concept，跳过即可，不影响一致性。
