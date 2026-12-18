# oh-my-pi `crates/shell` 深度调研

> 状态：**research only，未编译、未运行参考仓测试**
> 日期：2026-12-07
> 对象：<https://github.com/can1357/oh-my-pi/tree/main/crates/shell>（本地稀疏快照 `/tmp/omp-research/oh-my-pi`）
> 方法：源码阅读 + 仓库文档 + 公开 commit 元数据
> 证据标记：**[F]** 代码/文档事实（已直接读取确认）；**[D]** 分析、推断或建议；**[?]** 未验证（需要编译、运行、法务或独立基准才能定论）

---

## 0. 结论

1. **它不是“调用系统 bash 的封装”，而是一个从 parser 到 VM、builtins、job control、ZLE 全量重写的 bash 5.3 引擎，并带 zsh 5.9 方言。** [F] `crates/shell/src/bash/mod.rs:1-35`、`crates/shell/src/bash/vm/mod.rs:86-87` 明确写的是 `BASH_VERSION = "5.3.0(1)-release"`；`src/bash/vm/zle` 有 5.5 万行，`src/bash/vm/zsh` 有 2.5 万行。
2. **规模被严重低估：`crates/shell/src` 有 347,351 行 Rust / 477 个文件；整个 crate 534 个 `.rs` 文件。** [F] 而 README 的 crate 表仍写 `omp-shell ~38,000` 行、整仓 `~80,000` 行 Rust（`README.md:473-484`）。该数字要么是旧引擎时代留下的，要么只统计了某个子集，**不能用于评估维护成本**。
3. **真正的架构创新是“可暂停、可快照、可 fork 的 shell”。** [F] 引擎是 step-driven 的协作式 VM：每个 16-byte IR op 都是 safepoint，每个 vproc 每轮最多跑 1024 op，`step` 默认预算 20k op / 2 ms；所有副作用走 `Host` seam，所有持久状态走 `StateStore` seam，所有文件操作走可 poll 的 `Fs` seam；会话在 `SuspendReady` 后可 `externalize` 完整快照、在另一个进程 `restore`，也可以从上一个命令边界的 O(1) COW 镜像 fork 出并行 shell。
4. **它为 agent 场景补了一整套“执行控制面”**：持久会话、逐 op 事件/trace、AST 级审批、输出最小化、进程树取消、`local://`/`skill://` 等 VFS URL、跨平台（含 Windows）进程/终端模拟。 [F] 见 `docs/bash-tool-runtime.md` 与 `docs/natives-shell-pty-process.md`。
5. **代价是极高的复杂度与很新的代码基线。** [F] 2026-11-03 的一次提交用自研引擎替换了 `brush-core`/`brush-parser`，单次新增 164,265 行；当前工作区版本 `19.4.8`，要求 edition 2024、Rust 1.101、nightly-2026-11-08。 [F] `Cargo.toml`、`rust-toolchain.toml`、commit `44711a7`。
6. **最大风险不是性能，而是许可证/来源。** [F] 代码里有大量明确措辞：`a port of bash's ...`、`ported from bash 5.3 ...`、`port of bash 5.3's print_cmd.c`（共 200+ 处 port/上游引用）。GNU bash 是 GPLv3+，而 `crates/shell/LICENSE` 与仓库根 `LICENSE` 都是 MIT；`crates/shell/NOTICE` 只覆盖 RTK 的 pytest minimizer 算法；zsh（MIT 风格）在文件头有署名，bash 没有；公开 git 历史从一次 16.4 万行的大提交开始，无法审计引擎的开发来源。**如果要把代码用于分发或闭源产品，必须先做法务评估。** [?]
7. **安全边界必须说清：审批不是沙箱。** [F] `docs/bash-tool-runtime.md:52-54` 明确写 “Pattern approval is not containment”，并指出 `eval` 工具可以绕过 `bash.patterns`。内置 coreutils 运行在 agent 进程内、以宿主权限执行；外部程序仍然 fork/exec。 [F]
8. **它不需要系统 bash，但也不是任意环境可跑。** [F] 引擎自身是解释器，`bash`/`sh`/`zsh` 命令和 `#!` 脚本可走 in-engine `SelfShell`；内置工具也不需要 fork/exec。但外部命令仍需要 OS 进程模型。**iOS/Android 当前不是受支持目标**：README 只列桌面平台，`sys/proc` 缺少 iOS/Android 实现，iOS 上 spawn 还会走 `fork`。详见 §11。
9. **对 acp_prod 的建议：借架构与协议，不借代码。** [D] 最值得借鉴的是三条 seam、step VM、命令边界快照/fork、AST 审批、可回退的输出最小化、benchmark 目标即契约；最不值得照搬的是 30 万行级全量重写、把 shell 放进 agent 进程却没有 OS 隔离、以及在许可证未澄清前 vendoring。

---

## 1. 它是什么：产品定位与时间线

### 1.1 omp 的产品叙事

oh-my-pi（命令名 `omp`）是一个 “coding agent with the IDE wired in”，由 Stencil Labs 维护，fork 自 Pi（`badlogic/pi-mono`）。 [F] `README.md:6,26`。

它的 bash 工具不是“起一个 `/bin/bash -c`”，而是把 shell 编进 N-API 原生插件，由 agent 进程直接驱动。README 的卖点写得很直接：

> “The bash is our own bash 5.3 engine — with sessions that survive across calls, and 58 command-line utilities (ls, sed, sort, xargs, even jq) ported into the builtins crate and run in-process, zero fork/exec.” [F] `README.md:219`

这句话包含三个关键承诺：

| 承诺 | 代码事实 | 评价 |
| --- | --- | --- |
| 持久会话 | `Session` 由 tokio task 驱动，状态跨命令保留 | [F] 属实，见 §3.6 |
| 58 个命令行工具、零 fork/exec | `omp-builtins` extras 表实际有 99 个条目（92 utility + 7 process，含别名/平台限定），README 另处写 67 个 utility | [F] 数量口径不一致，但“内置工具不 fork”属实 |
| 同一二进制跨 macOS/Linux/Windows | `crates/shell` 有 `sys/windows`、ConPTY、cmd 方言路由 | [F] 代码存在；Windows 语义是模拟，不等于原生 POSIX |

### 1.2 时间线：从 brush 到自研引擎

公开 commit 元数据给出了一个重要背景：

- **2026-02-01**：`feat(shell): migrated shell execution to native brush-core bindings with streaming support` —— 当时用 vendored `brush-core`/`brush-parser`（Rust 的 bash 兼容实现）做 shell。
- **2026-11-03**：`feat(shell): replaced brush with pi's own bash engine in pi-shell` —— 单次提交新增 **164,265** 行、删除 81,782 行，涉及 300 个文件；提交说明写 “Merged a bash 5.3 engine, its OS host, the pi-vfs host, sessions and tools into pi-shell”。 [F] commit `44711a78c1bea7905bd6e4fe83f440c7849e1ae5`
- **2026-11-18**：crate 从 `pi-*` 重命名为 `omp-*`，引擎路径变为 `crates/shell/src/bash`。 [F] commit 历史
- **2026-12-07**：仓库约 40,655 stars；`main` 仍在按小时合入 shell 修复。 [F] GitHub API 快照

这意味着：**当前这套 34.7 万行引擎的公开历史只有约五周**，且以一次巨型提交出现。对一个以“行为兼容 GNU bash”为目标的实现，这是评估来源与维护风险时最重要的上下文之一。

为什么要换掉 brush？[D] 从替换后集中出现的模块看，自研引擎换来了 brush 这类通用 shell 难以提供的控制面：step/safepoint（可暂停/取消）、命令边界快照/fork、逐 op 事件与 trace、`omp-vfs` 文件系统 seam、zsh 5.9 方言、Windows 进程/终端模拟。brush 更接近“可嵌入的 bash 兼容 shell”，而 omp 要的是“agent 可完全掌控执行过程的 shell runtime”。这是推断，不是项目公开声明的动机。

---

## 2. 规模与代码地图

### 2.1 总量

| 指标 | 数值 | 来源 |
| --- | ---: | --- |
| `crates/shell/src` 原始行数 | 347,351 | `find src -name '*.rs' \| xargs wc -l` |
| `crates/shell/src` 非空且非 `//` 行 | 285,037 | `awk 'NF && $1 !~ /^\/\//'` |
| `crates/shell/src` Rust 文件 | 477 | `find src -name '*.rs'` |
| crate 全部 `.rs` 文件 | 534 | 含 tests/benches |
| `#[test]` 函数（src） | 2,464 | `grep -rn '#\[test\]' src` |
| `#[test]` 函数（tests/） | 486 | 同上 |
| `#[tokio::test]` 函数 | 440 | 同上 |
| testkit 语义套件 | 66 | `ls src/testkit/suites` |
| 引用 `bash 5.3.20` golden 的位置 | 107 | `grep -rn 'bash 5\.3\.20' src` |
| 引用 bash/zsh 上游 port 的位置 | 202 | `grep -rn -iE 'port of bash\|ported from bash\|port of zsh\|ported from zsh'` |

> **口径提醒**：README 的 `38,000` 与实测 `347,351` 相差约 9 倍。即便只看“代码行”（去空行、去行首注释）也有 285,037 行。**[F]** 因此本文后续所有成本判断都以实测为准。

### 2.2 子系统地图

| 子系统 | 路径 | 行数（约） | 职责 |
| --- | --- | ---: | --- |
| 语法 | `src/bash/syntax` | 25,417 | bash 5.3 词法/增量 parser/AST/打印/JSON；`no_std + alloc`，可编到 wasm |
| 中端 IR | `src/bash/ir` | 4,367 | AST → 扁平 16-byte op 数组 + side tables；unit 缓存、延迟 lowering |
| VM 核心 | `src/bash/vm` 顶层文件（不含 builtins/zle/zsh） | 38,131 | 执行、展开、重定向、状态、作业控制、算术、探测、xtrace |
| bash builtins | `src/bash/vm/builtins` | 56,503 | bash 内建命令、`help` 文档表、zsh 模块内建 |
| ZLE / 补全 | `src/bash/vm/zle` | 55,572 | zsh 行编辑器、keymap、compsys、menu selection、vared |
| zsh 方言 | `src/bash/vm/zsh` | 25,209 | zsh 参数/算术/glob/条件/文本/terminfo |
| 模式匹配 | `src/bash/pattern` | 9,100 | ERE、bash glob、zsh pattern、`(e:...)` glob qualifiers |
| 事件 / trace | `src/bash/trace` | 11,856 | 事件折叠、RunTrace、Raw/Pseudo 可视化、增量渲染 |
| 输出最小化 | `src/minimizer` | 30,337 | 23 个 Rust filter 模块 + 67 个 TOML pipeline；命令结构分析 |
| OS 层 | `src/sys` | 20,056 | spawn、进程表、信号、终端、socket、locale、seccomp、Windows |
| 会话 | `src/session.rs` + `src/shell.rs` + `src/host.rs` | 5,799 | 持久 session、PiHost、fork/adopt、广播/取消 |
| 工具 callout | `src/tools` | 3,623 | `timeout`、`nohup`、`time`、`git`、`urlmap`、spawn 日志 |
| VFS | `src/vfs.rs` + `src/mounts.rs` | ~2,000 | `omp-vfs` 之上的可 poll 文件系统；native/provider 路由 |
| 审批 | `src/approval.rs` | 1,500+ | 用同一 bash/zsh parser 做结构化审批分析 |
| 测试/基准 | `tests/`、`benches/`、`src/testkit` | 15,763 + 1,574 + … | 差分、PTY、故障注入、golden、benchmark |

### 2.3 依赖与构建

`crates/shell/Cargo.toml` 的关键依赖：`tokio`、`tokio-util`、`flume`、`parking_lot`、`bstr`、`bytes`、`hashbrown`、`pcre2-sys`、`omp-builtins`、`omp-vcs`、`omp-vfs`、`postcard`、`jiff`、`libm`、`xutf`、`xxhash-rust`。 [F]

- 工作区 `version = "19.4.8"`、`edition = "2024"`、`rust-version = "1.101"`。 [F] `Cargo.toml:30-32`
- 工具链是 `nightly-2026-11-08`。 [F] `rust-toolchain.toml`
- release 使用 `lto = "fat"`、`codegen-units = 1`、`strip = true`、`panic = "unwind"`。 [F] `Cargo.toml`
- 构建同时支持 Cargo 与 Bazel；Bazel 测试目标是 `rust_test`，依赖 `//crates/builtins`、`//crates/vfs`、`//crates/vcs`。 [F] `BUILD.bazel`

---

## 3. 架构：一个为“可观察、可取消、可快照”而设计的 shell

### 3.1 分层

`crates/shell/src/lib.rs:1-26` 自己给出了分层：

```text
bash      —— bash 5.3 引擎（syntax / pattern / IR / VM）+ zsh 方言
sys       —— OS 侧的 Host 零件：spawn、进程组、std::fs、readiness、parking
vfs       —— 引擎文件系统（VfsFs，over omp-vfs）
host      —— PiHost，pi 自己的 Host 实现
session   —— 持久 shell，由调用方 runtime 上的一个 task 驱动
commands  —— 一次 run 内的 host session commands
tools     —— timeout / nohup / git / time / urlmap 等 host callout
extras    —— omp-builtins 的 in-process utilities 作为引擎命令
git       —— git guard / in-process worktree 层
```

再往上，`Shell` / `execute_shell` / `execute_shell_streams` / `minimizer` / `taps` / `cancel` / `proctree` 是 `omp-natives` 使用的 API。 [F] `lib.rs:18-26`

### 3.2 编译流水线：syntax → IR → VM

#### syntax：无依赖的 `no_std` parser

- 模块文档明确：bash 5.3 的 lexer、增量 parser、语法树、printer、JSON export；`no_std + alloc`，可编到 `wasm32-unknown-unknown`；**不含 `unsafe`**。 [F] `src/bash/syntax/mod.rs:1-23`、`:45` `#![forbid(unsafe_code)]`
- Node id 规则是 **preorder**：一个 `CompleteCommand` 内，先 and-or list，再 pipeline，再 command/assignment/word；word 的 id 先于其内部嵌套。客户端用同一份字节、同一组 `Features`、同一组 alias 替换重新 parse，就能得到与引擎事件里一致的 `NodeId`。 [F] `syntax/mod.rs:14-21`
- `Features` 是解析期开关：`extglob`、`posix`、`zsh`、`ZSH_*` 方言位、`DOUBLE_BYTE`/`GB18030`/`SHIFT_JIS` 等编码位。 [F] `syntax/features.rs:1-100`
- 注意：这不是“从零写一个简化 shell”，而是把 bash 5.3 的 `parse.y` 语法用递归下降重写：`syntax/parser/grammar.rs:1` 直接写 “The bash 5.3 grammar (`parse.y`) as recursive descent over the lexer”；`lex.rs:1` 写 “a port of bash's `read_token` ...”。 [F]

#### IR：16-byte op + side table

`src/bash/ir/mod.rs` 的规格说明是理解性能与可恢复性的关键：

- 每个 top-level command（以及 function body、`eval` 字符串、source 的命令、运行期解析的文本）对应一个 `Unit`。
- Unit 是**扁平 op 数组 + side table**；控制流和 dispatch 是 op，word 仍保持结构化，由展开引擎求值。
- 每个 op 恰好 **16 bytes**：`code u8`、`flags u8`、`ev u16`、`a u32`、`b u32`、`node u32`。
  - `ev` 是该 op 可能发出的事件 `EventKind` 位图；dispatch 循环只需与 shell 的 mask 做一次 AND。
  - `node` 是 AST node id，是 trace/可视化的锚点。
- 每个 op 都是 safepoint；VM 在 dispatch 前读一次 control word。
- `IR_VERSION = 17`，每次新增 op 都要 bump；restore 时版本不匹配直接拒绝。 [F] `ir/mod.rs:4-69`、`:99`

这是一个很“编译器后端”的设计：**用 op 密度换解释开销，用 safepoint 换可取消性，用 AST node id 换可观测性**。

#### Engine：内容寻址的 unit 缓存

`Engine` 是进程级共享对象，`Send + Sync`，每个 `Shell` 持一个 `Arc`：

- unit 缓存 32 MiB（`unit_cache_bytes`），按内容地址（BLAKE3）索引；命中直接复用，不重复 lower。
- 运行期文本（here-doc、算术、compound array）另有缓存，超过 4096 条直接清空。
- 算术表达式、shell pattern、zsh pattern 各有独立缓存。
- `Engine::build_id()` = BLAKE3(package version + IR_VERSION + FRAMES_VERSION)，跨进程 restore 时校验。 [F] `engine.rs:29-67`、`:150-156`、`:207-227`、`:230-331`

#### 延迟 lowering

bash 的函数体在定义时不必全部 lower；`Unit` 可以保留已验证源码或序列化的 alias-expanded 语法，首次调用时才 lower。`obash --ir` 才会强制全部 eager lower。 [F] `ir/mod.rs:8-20`

这直接服务于 agent 场景：一个 session 可能定义很多函数，但一次命令只调用其中少数；延迟 lowering 把编译成本摊到实际执行。

### 3.3 VM：协作式虚拟进程与 safepoint

`src/bash/vm/mod.rs:1-6` 的一句话概括：

> `Shell::step` 以 round-robin 运行 ready 的 virtual processes，每个每轮最多 1024 op；当脚本完成、需要 host callout、所有 vproc 阻塞、control word 要求 pause/suspend、或 `Budget` 用尽时返回。每次 op dispatch 都是 safepoint。

关键机制：

- **vproc（virtual process）是 green thread**：subshell、pipeline stage、background job、command/process substitution、coprocess、引擎内嵌套 `bash`/`sh` 都是 vproc。 [F] `docs/natives-shell-pty-process.md:68-70`
- **Scheduler**：每轮 `SLICE = 1024` op（`vm/mod.rs:84`）；`Shell::step` 返回 `Step`：
  - `Done { run, status }`
  - `Call { id, call }` —— host callout，主机用 `Shell::complete` 回答
  - `Blocked` —— 所有 vproc 都在等（pipe/callout/task/external/pending fs）
  - `Paused` / `SuspendReady` / `Yield` / `Idle`
  [F] `vm/mod.rs:303-349`
- **Budget**：默认 20,000 op 或 2 ms（`vm/mod.rs:303-314`），给宿主一个“每次 step 不许占用太久”的契约。
- **control word**：`ControlHandle` 的 pause/cancel/signal/suspend 请求写在 control word；dispatch 循环每个 op 读一次（relaxed load），这是可取消性的核心。`no-safepoint-check` feature 可以编译掉这次检查，专门用于测量开销。 [F] `vm/exec.rs` 的 dispatch 注释、`Cargo.toml:20-22`
- **绝不阻塞线程**：Host 的 `spawn` 返回 `SpawnFuture`；`Task::poll`、`ExtProc::poll_wait` 都不许阻塞；`Fs` 返回 `FsPoll::Ready|Pending`，Pending 时 vproc 以 `WaitKey::Fs` park。 [F] `bash/host.rs:1-12`、`bash/fs.rs:1-12`

这解释了为什么它能在 agent 的 async runtime 里跑：**shell 本身是一个可被 poll 的状态机，而不是一个阻塞的 `waitpid` 循环**。

### 3.4 三条 seam：Host / StateStore / Fs

这是整个 crate 最值得复用的设计。

#### (1) Host：所有副作用的唯一出口

`Host` trait 有 **37 个方法**（`bash/host.rs`），覆盖：

| 类别 | 方法（示例） |
| --- | --- |
| 命令解析/启动 | `resolve`、`start`、`fallback`、`restore_task`、`spawn` |
| 进程/信号 | `signal_process`、`ignored_signals`、`set_signal_trap`、`forget_ignored` |
| 文件/标准流 | `fs`、`stdio`、`inherited_fds` |
| 时间/随机/身份 | `now_ns`、`timer`、`wall`、`random`、`shell_pid`、`ppid`、`user`、`hostname` |
| 终端 | `tty`、`terminal` |
| 系统信息 | `umask`、`uname`、`tz_offset`、`cpu_times`、`rlimit`、`logins` |
| 网络 | `sockets` |
| 事件/镜像 | `pipe_tap`、`event` |

线程规则写得很硬：`resolve`、`start`、`restore_task` 必须同步且只能做 registry lookup；`spawn` 返回 future；任何可能触达远程路径的操作都必须走 `Fs`/`File`/future。 [F] `bash/host.rs:1-12`

这带来的直接好处：`obash`、`FakeHost`（测试）、`PiHost`（agent）可以共享同一个引擎，只是换 Host 实现。测试不需要起真实进程，也不需要真实文件系统。

#### (2) StateStore：store 就是状态本身

`bash/store.rs` 的第一句话是设计原则：

> **The store is the state, not a copy of it.** 每张表在 store 里始终是权威的；引擎不保留 store 数据的副本，每次修改都通过 `StateStore::apply` 写穿。

记录包括：全局变量（含 attributes/export）、root shell 的 function-local scopes、函数、alias、options、traps、jobs、child processes、directory stack、`hash` 条目、cwd/umask/`$?`/`$!`/`PIPESTATUS`/位置参数/计数器等。 [F] `store.rs:1-24`

两个关键约束：

- **一个 store 只能放一个 shell**；key 不带 shell id。
- 引擎只在 `create`、`restore`、`step`、`complete`、`api`、`externalize` 里调用 store；store 调用期间不跑用户 JS。
- store 可以缓存读取结果，但**任何不是引擎做的写入都必须 bump `epoch`**；引擎在每个入口比较 epoch，变了就丢掉派生状态（option bits、locale、cwd）。 [F] `store.rs:14-28`

`MemStore` 是参考实现：`O(1)` clone（COW `Image`），lookup 借 key 不分配，`Change::SetScalar` 复用缓冲区；`to_bytes` 用于故障注入时“模拟进程崩溃后从字节恢复”。 [F] `mem_store.rs:1-15`

还有一个 `store_conformance` 套件：定义任何 `StateStore` 必须满足的行为，并用 `MemStore` 跑一遍；shell case 用 `ONE_OP` budget 逐步驱动，验证“每次 op 之后 store 立即可见”“host 在两步之间写 store，下一次 op 能看到”“任意两个 top-level command 之间拷贝 store，能恢复出行为一致的新 shell”。 [F] `src/testkit/conformance.rs:1-60`

这是很强的契约设计：**状态层的正确性可以被独立验证**，而不是埋在 VM 里。

#### (3) Fs：可 poll 的文件系统

`bash/fs.rs:1-12`：

> 每个文件操作返回 `FsPoll`：`Ready`（内存/缓存/本地 syscall）或 `Pending` + `FsPending` future。引擎从不期望同步答案；Pending 时 vproc 以 `WaitKey::Fs` park，继续跑其他 vproc。`Fs`/`FsPending`/`DirIter`/`File` 的任何方法都不得阻塞调用线程。

`VfsFs` 在 `omp-vfs` 之上做路由：

- **native-local 路径** → `StdFs`：本地文件、FIFO、设备、终端，行为与 `obash` 一致；`Ready` 来自本地 syscall，FIFO open/pipe readiness/OS handle 继承都按原生方式。
- **provider 路径**（URL、descriptor overlay）→ `omp_vfs::Fs` 作为 tokio task 跑，返回 `Pending`；drop pending 会 abort task。
- stat 映射有明确规则：`uid/gid` 取进程 effective id，`dev = u64::MAX`、`ino = hash(path)` 合成身份，`nlink = 1`，缺失时间按规则补齐。
- 写 provider 文件每次最多 1 MiB；drop 会 abort in-flight read，write/flush 在后台完成。
- 命名的临时节点/`mkfifo_or_temp` 总是落在 host（`StdFs`）。
- native-local 路径的写/删/改名/link 会通过 `omp_vfs::ChangeSink` 上报；重定向文件在最后一个 duplicate 关闭时比较前后内容。 [F] `vfs.rs:1-75`

这使 `local://`、`skill://`、`attachment://` 等 URL 能作为 shell 路径参与重定向、glob、`cd`，而外部程序只看到它们 alias 的宿主文件。 [F] `docs/bash-tool-runtime.md:36`

### 3.5 进程、信号与作业控制

- **虚拟 PID**：`Vpid::BASE = 2^30`，避免看起来像 OS pid；`$BASHPID` 是 vpid；纯外部程序的 background job 用 OS pid 作为 `$!`/`jobs -l`。 [F] `ids.rs`、`vm/proc.rs`
- **虚拟信号总线**：`kill`、cancel、job control 在引擎内投递信号，不经过 OS；外部程序通过 `ExtProc::signal` 收真实信号；任意宿主进程只能通过 `Host::signal_process`。 [F] `signal.rs:1-12`
- **外部程序**：在 `PiHost`（agent 宿主）里，Unix 上每个 external 默认 `Detach`（自己的 session + process group），这样 cancel 能打到整棵树，且碰不到 agent 的终端/进程组；`posix_spawn` 优先，无法表达时走 fork + `pre_exec`（umask、额外 fd、signal disposition、setsid）；需要子进程自己打开 FIFO 重定向时走 bare fork。 [F] `host.rs:1-10`、`sys/spawn/unix.rs:1-20`
- **Job control**：zsh 5.9 `jobs.c`/`exec.c`/`init.c` 的移植；process group、terminal handoff、stop/continue、job notice；bash 的 `jobs.c` 在方言不同处作为参照。 [F] `vm/jobctl.rs:1-10`
- **Windows**：没有 POSIX process group/terminal foreground，用 console process group 模拟；`fg` 把下一次 Ctrl-C 作为 `CTRL_BREAK_EVENT` 转发；Ctrl-Z 不挂起前台程序。 [F] `docs/natives-shell-pty-process.md:109`

### 3.6 持久会话：Session

`session.rs:1-62` 是理解 agent 体验的关键：

- **线程模型**：引擎是 step-driven 同步的；`Session` 把 shell、`MemStore`、`PiHost` 交给调用方 runtime 上的一个 driver task。driver 反复 `step`；当所有 vproc 等待时，driver 挂在引擎 waker、wake bell（请求/取消/tool 完成）和下一个 tool deadline 上。**不阻塞任何线程**；current-thread runtime 也能同时驱动 provider future、spawn、output pump。
- **状态**：变量、函数、alias、options、traps、cwd 都在 store 和 root vproc；每条命令都在 root（`VprocSel::Root`）上跑，因此跨命令持久。
- **每条命令的 stdio**：每条命令有自己的标准流，即使上一条用 `exec` 重定向过；更高编号的 fd 会保留；标准流的 duplicate 跟随当前命令。
- **`exit` / `set -e`**：root run 等价于 `bash -c`；`exit N` 或 `set -e` 结束本次 run、在 run 边界跑 `EXIT` trap，但**shell 仍然可用，状态保留**（pi 的 `exit_and_errexit_keep_session_state`）。
- **取消**：先 `TERM`（跑 signal trap、外部程序收 TERM、状态 143），1 秒后 `KILL`（无 trap、状态 137）；spawner 在后台对进程组补 TERM/KILL；`nohup` 启动的树是 detached，cancel 不碰它；关闭 session 会结束 background jobs。
- **Subshell jobs**：与 bash 不同，subshell 里跑引擎内工作的 background job 会随 subshell 退出而结束（`EngineConfig::end_orphan_jobs`）；纯外部程序仍按 bash 作为 orphan 继续跑。 [F] `session.rs:52-56`
- **Tools**：`timeout`、`nohup`、`git`（在 `PI_SMART_GIT`/`PI_GIT_GUARD` 下）是 host callout；driver 把它们交给 `ToolCalls`，在每一轮 poll，并按最近 deadline park。 [F] `session.rs:58-62`

常量：`TERM_GRACE = 1s`、`KILL_WAIT = 5s`、`MAX_PARK = 1s`、`SETTLE_STEPS = 4`（约 8 ms）。 [F] `session.rs:95-103`、`host.rs:48-49`

### 3.7 fork / snapshot / restore：shell 的“进程快照”

这是整个 crate 最有野心的部分。

#### O(1) fork

- `Image` 是一个 vproc fork 时复制的那份状态：全局变量、函数、alias、options、traps、directory stack、`hash` 等。 [F] `image.rs:1-10`
- `CowMap` 是持久化 hash map：`2^bits` 个 shard，每个 shard 和 entry 都在 `Arc` 后面；写时只复制“与另一个 clone 共享的路径”（shard list、shard、entry）；clone 是 O(1)，lookup 比普通 hashbrown 多两次指针跳转。 [F] `cow_map.rs:1-12`
- 因此 `( : )`、`x=$(:)`、pipeline stage、background job 的 fork 不复制父状态；benchmark 目标是大 state 相对小 state 的 fork 成本 **≤ 1.5×**。 [F] `benches/fork.rs:1-22, 50-54`

#### 会话快照与恢复

- `StateStore::snapshot` 是 O(1)；`MemStore` 的 clone 共享记录直到写入。 [F] `mem_store.rs:1-8`
- `Session::latest_image` 在每条命令边界发布一份 root 状态副本；`Session::restore` 从这份副本启动第二个 session，而第一个 session 继续跑当前命令。 [F] `session.rs:28-32`
- `Shell::externalize` 额外保存**只有引擎才有的执行位置**：frames、部分 word、staged op、fd 表（含内存 pipe 内容）、forked vproc 的 image/scope、pending call、signal、scheduler，以及 live frame 需要的 unit blob。 [F] `snapshot.rs:1-20`
- **快照完整性的条件**（`snapshot.rs:20-45`）：
  1. 每个 vproc 在 op 边界或 staged op 的 stage 边界；
  2. 没有 mutating FS op 在飞（create/truncate/append/exclusive open、`mkfifo_or_temp`）；
  3. pending 的幂等 FS op 已被 drop 并记录，恢复后重发。
- **丢失语义**：`ExternalizeReport::lost` 列出在飞的外部进程、checkpoint 返回 `None` 的 task、无法重新获取的 host fd；恢复后 waiter 看到 137 和 `Lost` 事件，lost fd 读 EOF、写 “Bad file descriptor”。 [F] `snapshot.rs:47-55`
- `SuspendReady` 只返回一次；`FRAMES_VERSION = 32`、`build_id` 不匹配则拒绝 restore。 [F] `vm/mod.rs:341-344`、`frames.rs:61`、`engine.rs:150-156`

#### `Shell::fork` / `adopt`

- `Shell::fork()`：新 shell 从当前 session 的**上一个命令边界**状态启动（如果命令正在跑，就是该命令启动时的状态）；不等正在跑的命令；fork 里的修改留在 fork，直到 `adopt` 带回。 [F] `shell.rs:376-400`
- `Shell::adopt(fork)`：把 fork 结束时的变量/函数/alias/options/traps 带回原 session；两边都改的 key，**最后结束的命令赢**。 [F] `shell.rs:402-421`
- 这正是 agent 并发调用 bash 的实现基础：同一 session 一次只跑一条命令；并发调用改用 fork；结束后 adopt 合并状态。 [F] `docs/bash-tool-runtime.md:164-184`

### 3.8 事件、trace 与可视化

- 事件在每个 safepoint 同步发出，经 `Host::event`；mask 关闭的 kind 只花一个 AND、不分配。每个事件带 `RunId`；node 事件带 `NodeRef` 和 `SpanRef`，指向之前 `UnitCompiled` 事件宣布的 unit；`UnitCompiled` 携带 node table，observer 不必重新 parse。 [F] `event.rs:1-12`
- `EventKind` 有 30+ 种：`CmdStart`、`CmdExpanded`、`CmdEnd`、`Assign`、`Branch`、`IterStart`、`LoopEnd`、`FuncEnter/Exit`、`SourceEnter`、`EvalEnter`、`Subshell`、`Pipeline`、`Background`、`Redirect`、`Trap`、`RunStart/End`、`UnitCompiled`、`Exit`、`Spawn`、`Call`、`TaskStart`、`Signal`、`Stopped`、`Continued`、`Blocked`、`Unblocked`、`ErrExit`、`Diag`… [F] `event.rs:459-490`
- `EventMask::DEFAULT` 排除了 `Assign`/`Branch`/`IterStart`/`LoopEnd`（这些按变量写或迭代触发，太密）。 [F] `event.rs:501-512`
- `RunTrace` 把事件折叠成“真实命令状态 + 有界回放历史”；`presentation_json` 借出 native model，不序列化/重载 AST。Raw/Pseudo 两种视图、source map、last-setter 注解都在 Rust 侧完成；TypeScript 只负责偏好、输入分发和播放时钟。 [F] `trace.rs:1-8`、`docs/bash-tool-runtime.md:186-199`
- 这是它区别于“普通 shell + 日志”的地方：**每个 op 都有可定位的语法节点和输出归属**。

### 3.9 工具 callout、session commands 与 VFS

- `timeout`：在带 label 的 subshell 里跑命令，deadline 到达时对整棵树发信号，`-k` 后升级 KILL；命令结束后清理它留下的进程。 [F] `tools/mod.rs:1-20`
- `time`（带 `-l`/`-v`/`-p`）：subshell + 资源使用统计。 [F]
- `nohup`：detached tree；cancel 不碰，shell teardown 时 spawner 也不杀。 [F]
- `git`：`PI_SMART_GIT` 下走 `omp-vcs` 的 in-process `worktree add`；`PI_GIT_GUARD` 下按 checkout 判断“丢弃/移动工作”的命令，在主 checkout 直接拒绝（stash、`reset --hard`、切分支、`clean` 等），在 linked worktree 里允许但先把被丢弃的改动记录到 `refs/omp/discarded`。 [F] `docs/natives-shell-pty-process.md:51-53`
- `urlmap`：session 的 URL mounts，与文件系统一起存在。 [F] `tools/mod.rs`
- **Session commands**：host 可以在一次 `Shell::run` 里安装任意命令名，解析优先级在 shell builtins、pi tools/extras 之后，shell functions/aliases/`PATH` 之前；一次调用一个 `SessionCommandHandler::call`，可在 pipeline/`&`/subshell/`timeout`/`xargs` 里被调用；stdin 只在参数是裸 `-` 时读到 EOF（上限 16 MiB）；命令随 run 结束而失效。 [F] `commands.rs:1-30`、`:61`
- **VFS URL**：`scheme://` 路径在引擎里是绝对路径；内置工具/coreutils/重定向/glob/`cd` 都能用；外部程序只看到它们 alias 的宿主文件，read-only scheme 不能作为 external 的 cwd。 [F] `docs/bash-tool-runtime.md:36`、`vfs.rs`

### 3.10 审批：用同一个 parser 做结构化分析

`approval.rs:1-69` 的目标不是“正则匹配危险命令”，而是：

> Structural AST analysis of Bash 5.3 and Zsh 5.9 commands for `bash` tool approval.

`analyze_approval(command, dialect)` 返回 `BashApprovalAnalysis`，其中对审批最有用的字段：

| 字段 | 含义 |
| --- | --- |
| `valid` | parser 是否接受（语法错误直接不适用 allow） |
| `single` | 单条 simple command 的结构化视图 |
| `and_chain` | 由 `&&` 连接的 clause 列表 |
| `restriction_segments` | 供 deny/prompt 匹配的候选命令串 |
| `restriction_incomplete` | 嵌套 substitution 扫描触顶/有未解析 body，调用方必须合并 fallback |
| `single.strictly_literal` | 无 expansion、无 glob、无 tilde、无 ANSI-C 控制字符、无 `typeset` |
| `single.expansion_free` | 无 expansion/brace/NUL/argv[0] glob（非 argv[0] 的未引号 glob 仍可为 true） |
| `single.glob_word_indices` | 哪些 argv 词含未引号 glob 元字符 |
| `single.assign_names` | 前导 `NAME=value` 的名字 |

TS 侧 `bash-approval-policy.ts` 再用这些字段做策略：

- `SHELL_STATEFUL_COMMANDS`（`cd`、`export`、`eval`、`source`、`trap`、`set`、`shopt`、`typeset`、`exec` 等）不能作为 allow 的“纯字面命令”。
- `SHELL_INTERPRETER_COMMANDS`（`sh`、`bash`、`zsh`、`dash`、`env`、`sudo` 等）和 reinterpret flag（`sh -c`、`python -c`、`pwsh -Command`、`cmd /c`、`go test -exec`）会被识别，避免“批准 `make` 实际执行任意 shell”。
- 默认 allow 规则要求**整条命令**匹配且不含 shell control syntax；opt-in `bash.allowCompoundCommands` 只允许扁平的 `&&` 链，且每段都必须显式 `allow`。
- deny 优先于 prompt；整条链的 deny 优先于早期 prompt；`Settings.grantAuthority()` 的 operator deny 又优先于项目层 `bash.patterns`。 [F] `docs/bash-tool-runtime.md:40-50`

审批分析覆盖了不少已知绕过面：`git -c alias.x='!id' x`、`$'\0'` NUL、heredoc 里的 `$(...)`、zsh `*(e:'rm -rf /':)` glob qualifier、`{a,b}` brace expansion、`$((...))` 里的 substitution、process substitution 等。测试用例直接以这些攻击串命名。 [F] `approval.rs:1230-1570`

但必须强调：**审批只决定“是否允许启动”，不限制启动后的文件/网络/子进程权限**；`eval` 工具可以绕过 bash patterns；interception 是 best-effort 路由，不是安全策略。 [F] `docs/bash-tool-runtime.md:52-54`

### 3.11 输出最小化：parse-aware、可回退

`minimizer` 是 opt-in 的：

- 只有显式配置 `MinimizerConfig` 才启用；默认 inert。 [F] `minimizer.rs:1-10`
- 它用引擎自己的 bash parser 做结构分析（`plan.rs`）：
  - **pipeline 一律 opaque**：`foo | bar` 的 `bar` 很可能在解析输出，重写就是 correctness bug；
  - 只有顶层 simple command，或由 `&&`/`;` 连接的扁平链，才可能分 segment；
  - subshell、function、here-doc、command/process substitution、arithmetic expansion 都保持 opaque；
  - parse 失败直接 passthrough。 [F] `minimizer/plan.rs:1-30`
- 过滤器有两层：23 个 Rust filter 模块（git、cargo、python、docker、go、jvm、lint、listing…）+ 67 个 TOML pipeline（ansible、brew、gcloud、helm、make、nix…），pipeline 阶段是声明式的：`strip_ansi` → `replace` → `match_output` → `strip/keep_lines` → `replace_after` → `truncate_lines_at` → `head/tail` → `max_lines` → `preserve_if_empty` → `on_empty`。 [F] `minimizer/pipeline.rs:1-40`
- 重写后保留原文：`MinimizerOutput.original_text` 由调用方保存为 spill，再把 `[raw output: local://<id>.log]` 拼进文本；如果 spill 保存失败，就保留无损输出、不标记 minimized。 [F] `minimizer.rs:20-45`、`docs/bash-tool-runtime.md:301-303`

这套设计对 agent 的 token 经济很实用，但同样有“压缩即失真”的风险；它的防线是 parse-aware + pipeline opaque + 可回退原文。

### 3.12 Windows：cmd 方言路由

`cmd_dialect.rs:1-30` 解决一个很具体的问题：在 Windows 上，pi 的内置 `find`/`sort`/`timeout`/`whoami` 会 shadow `C:\Windows\System32` 的同名程序，而后者使用 `/X` 开关。`/X` 在 GNU 工具眼里是 MSYS drive path（`find /c` 会遍历整个 `C:`），所以不能简单地把所有命令都交给内置工具。

它的判定：

- **cmd marker**：程序的 `/X` 开关，出现在行任意位置；
- **GNU marker**：`-x`、`--x`、`(`、`)`、`!`；
- 任何 GNU marker → GNU；否则 cmd marker → cmd；都没有 → GNU（默认 bash 语义）；
- 不检查 GNU 读法是否“有效”：`find /c` 即使 GNU 也合法，仍然走 cmd；
- 操作数超过程序上限时保持 GNU（如 `timeout 5 sort /t x`）。 [F]

这是“跨平台兼容”里很容易被忽略、但实际很容易踩坑的一层。

---

## 4. 兼容性策略与验证

### 4.1 目标版本

- bash：`5.3.0(1)-release`。 [F] `vm/mod.rs:86-87`
- zsh：`5.9`，包括 `zshopt`（`Src/options.c`）、ZLE、compsys、`zmodload` 模块（`zftp`、`zpty`、`curses`、`datetime`、`mathfunc`、`pcre`、`rlimits`、`sched`、`socket`、`stat`、`system`、`termcap`、`terminfo`、`watch`、`zprof`、`zutil`…）。 [F] `src/bash/vm/zsh`、`src/bash/vm/builtins/zsh_mod_*`、`testkit/suites/zsh_mod_*`
- 有 `Profile::Tool` 与 `Profile::User` 的区分：agent 驱动的 shell 不读/写 history，不做行编辑/补全，不 source 交互启动文件；`omp zsh` 作为用户 shell 才启用 ZLE/compsys/history。 [F] `vm/mod.rs` 的 `Profile` 文档

### 4.2 测试与验证手段

| 手段 | 证据 | 评价 |
| --- | --- | --- |
| 单元/集成测试 | 2,464 + 486 + 440 ≈ 3,390 个测试函数 | [F] 量很大，但不等同于 GNU bash 全量套件 |
| testkit 语义套件 | 66 个 suite（trap、kill、wait、jobs、procsub、coproc、zsh 模块…） | [F] 覆盖 agent 场景重点 |
| golden | 107 处引用 `bash 5.3.20`；zsh corpus 155 KB；shfmt 15 个 case；zsh globtests | [F] 抽样级，不是认证级 |
| 差分二进制 | `obash`：可直接跑脚本，`--no-extras` 让所有非 builtin 走 `PATH`，与真 bash 对比；`--supported` 输出 conformance 词汇；`--ir`/`--print`/`--json` 检查 parser | [F] `bin/obash/main.rs:1-45, 184-199` |
| 故障注入 | `--fault=SEED:K`、`--fault-mode=` 的 `step` / `pause` / `exec`；`MemStore::to_bytes` 模拟跨进程恢复 | [F] `bin/obash/main.rs:26-30`、`mem_store.rs` |
| PTY 测试 | `zle_*_pty`、`zsh_comp_pty`、`zsh_jobs_pty`、`vt.rs` 终端模拟、fixtures | [F] `tests/`、`testkit/fixtures` |
| CI | `bazelisk test //crates/...`、clippy strict、rustfmt（main 事件；PR 不跑 Rust 验证） | [F] `.github/workflows/ci.yml` `rust_validate` |

### 4.3 已知差异与不支持

代码里能直接找到的 unsupported/差异包括：

- `vared -t`（在另一终端编辑）、`zle -T tc` transformations；
- `autoload -w`（word code files）；
- `histsubstpattern` 在 history substitution 中；
- `setopt -m` 在 zsh patterns 接好之前；
- 模块 exit hook 里的 command substitution；
- `for` 变量赋值里的 substitution；
- `=cmd` expansion；
- host 无 CPU time 时的 `times`；
- 无 socket 时的 `zftp open`。 [F] `grep Diag::Unsupported`

此外还有刻意的行为差异：

- subshell 的 in-engine background jobs 随 subshell 退出结束（`end_orphan_jobs`），而 bash 让它们 orphan 继续； [F] `session.rs:52-56`
- 持久 session 的 `exit`/`set -e` 只结束当前 run，不结束 shell； [F]
- 每条命令重置标准流，即使之前 `exec` 重定向过； [F]
- `Profile::Tool` 禁用 history/ZLE/补全/交互启动文件。 [F]

这些不是 bug，而是 agent 场景的取舍；但如果把它当“完全等价的 bash”来用，会踩到。

---

## 5. 性能工程：目标即契约

### 5.1 Benchmark 目标

`benches/` 的每个文件头部都写明了目标，并且输出 `PASS|MISS`：

| Benchmark | 指标 | 目标 |
| --- | --- | --- |
| `create` | `Shell::create` + 跑 `:` 的 median/p99 | **≤ 100 µs** |
| `fork` | 大 state（5,000 变量）相对小 state（10 变量）的每次迭代成本 | **≤ 1.5×** |
| `frames` | 暂停在 `for` 循环/函数深度 3 的 `Frames` blob | **≤ 1 KiB** |
| `frames` | `externalize` median/p99 | **≤ 30 µs** |
| `frames` | `restore`（新 Engine、从 blob 解码） median/p99 | **≤ 60 µs** |
| `memory` | `Shell::create` + `:` 后 Shell 占用 | **≤ 64 KiB** |
| `memory` | 每个 idle vproc | **≤ 2 KiB** |
| `overhead` | 默认事件 mask 相对 NONE | **≤ 5%** |
| `overhead` | ALL 事件相对 NONE | **≤ 25%** |
| `overhead` | safepoint 检查开销（`no-safepoint-check` 对比） | **≤ 3%** |
| `sys_spawn` | 外部 `/usr/bin/true` spawn-to-exit | **≤ 1.05× bash** |

[F] `benches/create.rs`、`fork.rs`、`frames.rs`、`memory.rs`、`overhead.rs`、`sys_spawn.rs`

> **重要限定**：这些是**目标**，不是公开的实测结果。我没有编译或运行参考仓，因此不能声称它达到了这些目标。 [?]

### 5.2 性能机制

- **16-byte op + 紧凑 side table**：降低 I-cache/分支压力；`ev` 位图让事件关闭时只花一个 AND。
- **内容寻址 unit 缓存**：重复命令/循环体/`eval`/re-source 不重复 lower；32 MiB LRU。
- **延迟 lowering**：函数体首次调用才 lower，适合 session 里定义很多但只用少数的场景。
- **O(1) fork**：COW sharded map，clone 不复制状态；这对 agent 的“每个并发 tool call 一个 fork”至关重要。
- **零 fork/exec 的内置工具**：`cat`、`ls`、`sed`、`sort`、`xargs`、`jq` 等直接在 agent 进程内跑；外部程序仍 fork/exec。
- **不阻塞线程的 I/O**：pollable FS、SpawnFuture、ExtProc，让 current-thread runtime 也能驱动整个 shell。
- **预算与切片**：默认 20k op / 2 ms，1024 op/turn，保证 step 不会长时间占住 runtime。
- **O(1) 会话快照**：`latest_image` 是 COW 镜像，fork/adopt 不需要深拷贝。

### 5.3 代价

- 30 万行级的解释器 + builtins + ZLE + zsh，编译时间、二进制体积、维护成本都很高。
- 内置工具运行在 agent 进程内：少了 fork/exec，但也少了进程隔离；一个 panic/内存 bug 可能影响 agent（代码用 `#![forbid(unsafe_code)]` 限制引擎核心，panic 在边界被捕获，但这不等于零风险）。 [F] `bash/mod.rs:37`、`Cargo.toml` 的 `panic = "unwind"` 注释
- 外部程序仍然 fork/exec；所以“零 fork/exec”只对内置工具成立。

---

## 6. 安全模型

### 6.1 它防什么

- **审批绕过**：用同一 parser 做 AST 分析，识别 expansion/glob/brace/heredoc/substitution/zsh qualifier 等，避免“allow 了 `git status`，实际执行 `git status; rm -rf /`”。 [F] `approval.rs`
- **信号打到 agent 自身**：`PiHost` 拒绝 `kill` 自己、自己的进程组、祖先进程；`exec` 不替换 agent 进程；`suspend` 直接拒绝。 [F] `host.rs:938-963`、`docs/natives-shell-pty-process.md:49-50`
- **cancel 泄漏到别的命令**：cancel 只从 driver 发给仍在飞的 run；`nohup` 树 detached；background jobs 不属于被 cancel 的 run。 [F] `session.rs:38-50`
- **进程树泄漏**：`PiHost` 下外部程序默认独立 session/process group；spawner 在 cancel 后补 TERM/KILL；`timeout` 结束后 sweep 残留；Linux 上还有 seccomp unotify 跟踪文件变更。 [F] `sys/mod.rs`、`tools/timeout.rs`、`lib.rs:46-50`
- **git 破坏性操作**：`PI_GIT_GUARD` 在主 checkout 拒绝 `reset --hard`、切分支、`clean` 等；linked worktree 里先把丢弃的改动记录到 `refs/omp/discarded`。 [F] `docs/natives-shell-pty-process.md:53`
- **环境硬化**：非交互 env 默认关闭 pager/editor/credential prompt，固定 locale，设置 CI 等；session 启动不继承 `PS1`/`PWD`/`SHLVL`/`BASH_FUNC_*` 等敏感变量。 [F] `docs/bash-tool-runtime.md:229-236`、`docs/natives-shell-pty-process.md:47-55`

### 6.2 它不防什么

- **不是沙箱**：审批通过后，进程保留 shell 的 ambient filesystem/network/subprocess 权限；`docs/bash-tool-runtime.md:52` 明确写 “Pattern approval is not containment”。 [F]
- **`eval` 绕过**：`bash.patterns` 只约束 bash 工具；`eval` 工具可以起 `bash -c`，需要单独配 `tools.approval.eval`。 [F] `docs/bash-tool-runtime.md:54`
- **interception 不是安全策略**：它只是把误用路由到专用工具；规则无效会被跳过；heredoc/parameter expansion/backticks 不产生额外 fragment。 [F] `docs/bash-tool-runtime.md:56-69`
- **in-process 工具以宿主权限运行**：内置 `rm`/`mv`/`cp`/`dd`/`rsync`/`tar` 等可以覆盖/删除文件；有 `PI_DISABLE_UUTILS_DESTRUCTIVE` 等开关，但默认是开的。 [F] `docs/natives-shell-pty-process.md:97-103`
- **持久会话的状态污染**：变量、函数、alias、options、traps 跨命令保留；一条命令可以定义 `git()` 或改 `IFS`/`PATH`，影响后续命令。 [F] `session.rs:14-26`；[D] 这是 agent 场景需要额外治理的跨调用攻击面。
- **资源耗尽**：有 256 MiB 单次读上限、32 MiB unit 缓存、10k 调用深度、artifact 上限等，但没有默认的每命令内存/CPU cgroup；`ulimit` 是 shell 内建，依赖宿主配置。 [F] `engine.rs:29-66`、`docs/bash-tool-runtime.md:268-303`

### 6.3 结论

这是一个**“可审计、可取消、可审批”的 shell**，不是一个**“可隔离不可信代码”的 sandbox**。如果 acp_prod 要跑不可信命令，审批之外仍然需要 OS 级隔离（容器/VM/seccomp/landlock/网络策略），不能把 `bash.patterns` 当安全边界。

---

## 7. 许可证与供应链：本次调研的最大风险

### 7.1 事实

| 事实 | 证据 |
| --- | --- |
| 仓库与 `crates/shell` 都声明 MIT | `LICENSE`、`crates/shell/LICENSE`、`Cargo.toml:7` |
| `crates/shell/NOTICE` 只覆盖 RTK 的 pytest minimizer 算法 | `crates/shell/NOTICE:1-10` |
| zsh 代码在文件头署名 “Ported from zsh 5.9 (MIT-style licence...)” | `bash/zshopt.rs:7-9`、`bash/vm/mode.rs:11`、`bash/vm/redir.rs:12` |
| 内置 coreutils 的第三方声明在 `crates/builtins/LICENSE`（uutils MIT 等） | `crates/builtins/LICENSE`、`README.md:718-726` |
| 没有任何 GNU bash 的 GPL 许可声明/NOTICE | `crates/shell/NOTICE` 只写 RTK；`packages/natives/THIRD-PARTY-NOTICES.txt` 可见 uutils/jaq/tree-sitter-bash 等，未见 GNU bash；源码里的 GPLv3+ 文本只出现在 `--version` 兼容输出中 |
| 代码自述是 bash C 源码的 port | 200+ 处；例如 `syntax/parser/lex.rs:1` “a port of bash's `read_token`”、`syntax/print.rs:3` “a port of bash 5.3's `print_cmd.c`”、`vm/glob.rs:1` “a port of bash's `glob_filename` and `glob_vector`”、`vm/builtins/printf.rs:1` “ported from bash 5.3 `builtins/printf.def`”、`pattern/mod.rs:7` “port of bash's own matcher (`lib/glob/sm_loop.c`)” |
| `--version` 直接复刻 GNU bash 的版权与 GPLv3+ 文本 | `bash/invocation.rs:1101-1111` |
| 引擎在公开历史中以单次 164,265 行提交出现 | commit `44711a7`，2026-11-03 |

### 7.2 分析

GNU bash 的许可证是 **GPLv3+**。如果这套 Rust 代码是对 bash C 源码的翻译/移植（代码注释反复使用 “port of bash ...” 的措辞，并逐一对应 `read_token`、`print_cmd.c`、`sm_loop.c`、`printf.def` 等文件/函数），那么它很可能构成 GPL 衍生作品；以 MIT 分发会与 GPLv3 的 copyleft 义务冲突。 [D]

反方可能性：

- 代码可能是“行为兼容的 clean-room 重写”，注释里的 “port” 只是指“按上游行为实现”，并非逐行翻译；
- 作者可能持有另行授权，或认为 bash 的行为/接口不受版权保护；
- 公开历史缺失不代表代码来源有问题，可能只是 squash 合并。 [?]

值得注意的是，项目对 uutils/jaq 有完整 notice（`crates/builtins/LICENSE`）、对 zsh 在文件头署名、对 RTK 有 `crates/shell/NOTICE`，说明它并非不关心第三方许可；bash 的缺失更像是遗漏而非策略。 [D] 但这恰恰是需要在复用时先澄清的地方。

但在**没有法务意见**的情况下，上述事实足以让任何下游使用者停下来：

1. **不能把 `crates/shell` 当作 MIT 代码直接 vendoring 进闭源产品。** [D]
2. **不能只复制其中的 parser/VM/builtins 片段。** [D]
3. 如果只是**阅读**其架构、在自己的实现中借鉴设计（seam、step VM、快照协议），风险显著低得多；但要注意“结构/顺序/注释”也可能构成表达层面的相似。 [D]
4. 如果要在产品中使用该 crate，至少需要：法务评估、明确许可证、保留 GPL 通知与源码义务（若确认衍生）、或取得作者书面授权。 [D]

> 本报告不是法律意见；“是否构成衍生作品”最终需要知识产权律师判断。 [?]

### 7.3 其他供应链问题

- **nightly 工具链**：`nightly-2026-11-08`，不是稳定版；下游集成需要固定 toolchain 并承担 nightly 回归风险。 [F]
- **巨大的依赖面**：`pcre2-sys`（C 库）、`tokio`、`windows-sys`、vendored `jaq`/`grep-searcher`/`napi` 等；任何一个依赖的漏洞都运行在 agent 进程内。 [F]
- **快速迭代**：`19.x` 版本、每日提交、IR/FRAMES 版本随时 bump；跨版本 restore 会拒绝（这是安全设计，但也意味着升级需要重新验证）。 [F] `IR_VERSION=17`、`FRAMES_VERSION=32`
- **文档漂移**：README 的 LoC 与实测差 9 倍；数量口径（58/67/99 条目）不一致。 [F] 说明对外数字不能直接用于容量/成本规划。

---

## 8. 风险与限制清单

| 严重度 | 风险 | 证据 | 建议 |
| --- | --- | --- | --- |
| **高** | GPL 来源/许可证不匹配 | §7；200+ “port of bash” 注释；无 bash NOTICE | 复用前法务评估；不要把代码当 MIT 用 |
| **高** | 审批不是隔离 | `docs/bash-tool-runtime.md:52-54`；`eval` 绕过 | 审批 + OS sandbox/网络策略；不要只靠 patterns |
| **高** | 30 万行、五周历史、nightly | §1.2、§2.1、`Cargo.toml` | 视为高风险依赖；固定 commit/toolchain；建立自己的差分测试 |
| **中高** | 持久会话状态污染 | `session.rs:14-26`；函数/alias/变量跨命令 | 对不可信命令用 fresh session/fork；限制 stateful builtins；审计函数/alias 定义 |
| **中** | 兼容性是“抽样验证”，不是认证 | 3.4k 测试 + golden，但无 GNU bash 全量套件结果 | 用 `obash --no-extras` 跑自己的命令语料；对关键脚本做差分 |
| **中** | Windows 语义模拟 | `docs/natives-shell-pty-process.md:109-111`；cmd 方言 | 不要在 Windows 上假设 POSIX job control/终端语义 |
| **中** | 内置工具 shadow 系统程序 | 99 个 extras 条目；`PI_DISABLE_*` 开关 | 明确 PATH/alias 策略；对破坏性工具按需关闭 |
| **中** | in-process 故障影响 agent | `#![forbid(unsafe_code)]` 仅覆盖引擎核心；panic 边界 | 把 shell 放进独立进程/worker；监控/重启 |
| **中** | 资源耗尽 | 256 MiB 读上限、无默认 cgroup | 配 `ulimit`/cgroup/timeout；限制输出/artifact |
| **低** | 文档数字过时 | README 38k vs 实测 347k | 以源码为准；不要引用 README LoC |
| **低** | 数量口径混乱 | 58/67/99 entries | 以 `extras()` 表为准 |

---

## 9. 对 acp_prod / agent runtime 的启示

### 9.1 最值得借鉴的 6 个设计

1. **三条 seam**：`Host`（副作用）、`StateStore`（持久状态）、`Fs`（可 poll 文件系统）。这使同一个引擎可以在 `obash`、单元测试、agent 宿主、VFS 环境里跑，且测试不需要真实 OS。
2. **step-driven VM + safepoint**：每个 op 可暂停/取消/发信号；`Shell::step` 有预算；不阻塞线程。对 agent 来说，这意味着“工具调用可以被随时取消，且不会卡住 runtime”。
3. **命令边界快照 + O(1) fork/adopt**：并发 tool call 不需要共享一个可变 shell；fork 从上一个命令边界开始，结束后 adopt 合并。这比“每个调用起一个进程”更接近用户对“同一个终端”的预期。
4. **AST 级审批**：用执行引擎自己的 parser 做审批，而不是正则；区分单命令/`&&` 链/stateful builtins/interpreter wrapper；对 zsh 方言也覆盖。这是可以独立复用的模块（前提是许可证允许）。
5. **parse-aware、可回退的输出最小化**：pipeline opaque、compound opaque、parse 失败 passthrough、原文 spill 可回退。对 token 成本敏感的产品很有价值。
6. **benchmark 目标即契约**：create ≤100µs、fork ≤1.5×、frames ≤1KiB、safepoint ≤3%、spawn ≤1.05× bash。把性能写成可执行的 PASS/MISS，而不是 README 里的形容词。

### 9.2 不建议照搬的 4 个点

1. **30 万行全量重写**：除非你有长期维护 shell 兼容性的团队和测试基础设施，否则成本远高于收益。
2. **把 shell 放进 agent 进程却没有 OS 隔离**：内存安全 + panic 边界能降低风险，但不能替代 sandbox；对不可信命令，subprocess/容器仍是更稳的边界。
3. **无许可证澄清的 vendoring**：见 §7。
4. **把 README 的 LoC/utility 数量当规划依据**：实测与文档差异太大。

### 9.3 三条路线对比

| 路线 | 优点 | 缺点 | 适用 |
| --- | --- | --- | --- |
| **A. subprocess bash + 策略层** | 兼容性最好、许可证干净、隔离容易 | 每次 fork/exec；持久状态需要自己维护；跨平台（Windows）差 | acp_prod 当前的大多数场景 |
| **B. 嵌入式 Rust shell（自研薄层/许可干净的实现）** | 无 fork/exec、可观测、可快照 | 兼容性/维护成本高；需要长期投入 | 有强控制面需求、愿意投入的团队 |
| **C. vendoring 本 crate** | 功能最全、最快落地 | GPL/来源风险、nightly、30 万行、快速迭代 | 仅在有法务授权且能锁定版本时考虑 |

[D]

### 9.4 如果要在 acp_prod 里做类似能力

建议的最小路线：

1. **先做策略层**：用 `mvdan/sh` 或 tree-sitter-bash 之类的 parser 做 AST 审批，包在现有 subprocess 执行外面；先拿到“不可绕过的 allow/deny”收益。
2. **再做会话层**：用持久 `bash` 进程 + 命令边界快照（例如在每条命令前记录环境/函数/cwd 的可序列化快照），实现跨调用的状态与 fork。
3. **最后才考虑 in-process**：只有在 fork/exec 成本、可观测性或 Windows 兼容性成为硬约束时，才评估自研/嵌入；届时把 Host/Store/Fs seam 和 step VM 作为架构模板，而不是直接搬代码。
4. **无论哪条路线**：把“审批 ≠ 隔离”写进设计文档；对不可信命令默认 sandbox；对输出最小化保留原文；对 benchmark 设 PASS/MISS 目标。

[D]

---

## 10. 附录

### 10.1 关键文件索引

| 主题 | 文件 |
| --- | --- |
| crate 分层 | `crates/shell/src/lib.rs:1-26` |
| bash 引擎总览 | `crates/shell/src/bash/mod.rs:1-35` |
| VM/调度 | `crates/shell/src/bash/vm/mod.rs:1-6`、`:303-349` |
| IR 规格 | `crates/shell/src/bash/ir/mod.rs:4-69` |
| 状态 seam | `crates/shell/src/bash/store.rs:1-30` |
| 快照契约 | `crates/shell/src/bash/snapshot.rs:1-55` |
| 会话 | `crates/shell/src/session.rs:1-62` |
| fork/adopt | `crates/shell/src/shell.rs:376-421` |
| COW | `crates/shell/src/bash/cow_map.rs:1-12`、`image.rs:1-10` |
| FS seam | `crates/shell/src/bash/fs.rs:1-12`、`vfs.rs:1-75` |
| Host seam | `crates/shell/src/bash/host.rs:1-12` |
| PiHost | `crates/shell/src/host.rs:1-10` |
| 信号 | `crates/shell/src/bash/signal.rs:1-12` |
| 进程/作业 | `crates/shell/src/bash/vm/jobctl.rs:1-10`、`src/sys/mod.rs:1-25` |
| 审批 | `crates/shell/src/approval.rs:1-69`、`:1168` |
| 最小化 | `crates/shell/src/minimizer.rs:1-10`、`minimizer/plan.rs:1-30` |
| 工具 callout | `crates/shell/src/tools/mod.rs:1-25` |
| obash | `crates/shell/src/bin/obash/main.rs:1-45`、`:184-199` |
| bash 工具集成文档 | `docs/bash-tool-runtime.md` |
| natives/PTY 文档 | `docs/natives-shell-pty-process.md` |
| 许可证 | `LICENSE`、`crates/shell/LICENSE`、`crates/shell/NOTICE`、`crates/builtins/LICENSE` |

### 10.2 关键 API

```rust
// 引擎 + shell
let engine = Engine::new(EngineConfig::default());
let mut cx = Cx { host: &mut host, store: &mut store };
let mut shell = Shell::create(&engine, &mut cx, ShellInit::default())?;
let run = shell.submit(Script::command(b"echo hi"));
loop {
    match shell.step(&mut cx, Budget::default()) {
        Step::Done { run: r, status } if r == run => break status,
        Step::Call { id, call } => shell.complete(id, run_callout(call)),
        Step::Blocked | Step::Paused => { /* wait for waker */ }
        _ => {}
    }
}
```

（摘自 `crates/shell/src/bash/mod.rs:20-35`）

```rust
// 持久会话 / 并发
let shell = Shell::new(Some(ShellOptions { /* env, fs, minimizer */ ..Default::default() }));
let fork = shell.fork();              // 从上一个命令边界开始
let out = fork.run(opts, None, token).await?;
shell.adopt(&fork);                   // 把 fork 的状态带回
```

（摘自 `crates/shell/src/shell.rs:376-436`）

### 10.3 复现本次调研的命令

```bash
# 稀疏克隆（只取 shell 及相邻 crate）
mkdir -p /tmp/omp-research && cd /tmp/omp-research
git clone --depth 1 --filter=blob:none --sparse https://github.com/can1357/oh-my-pi.git
cd oh-my-pi
git sparse-checkout set crates/shell crates/builtins crates/vfs crates/ast crates/natives \
  packages/natives packages/coding-agent/src/tools docs .github

# 规模
find crates/shell/src -name '*.rs' | xargs wc -l | tail -1
find crates/shell -name '*.rs' | wc -l

# 测试与 port 证据
grep -rn '#\[test\]' crates/shell/src --include='*.rs' | wc -l
grep -rn '#\[tokio::test' crates/shell/src --include='*.rs' | wc -l
grep -rn -iE 'port of bash|ported from bash|port of zsh|ported from zsh' crates/shell/src | wc -l
grep -rn 'bash 5\.3\.20' crates/shell/src | wc -l

# 许可证证据
cat crates/shell/LICENSE | head -5
cat crates/shell/NOTICE
grep -rn -i 'GPL' crates/shell/src | head
```

### 10.4 术语

| 术语 | 含义 |
| --- | --- |
| **vproc** | virtual process；引擎内的 green thread，代表 subshell/pipeline stage/background job 等 |
| **safepoint** | 每个 IR op dispatch 前检查 control word 的位置；pause/cancel/signal/suspend 在这里生效 |
| **unit** | 一个 top-level command（或函数体/eval/source/运行期文本）编译出的扁平 IR 单元 |
| **Image** | vproc fork 时复制的状态（变量、函数、alias、options、traps…），用 COW map 实现 O(1) clone |
| **Seam** | 引擎与宿主之间的接口层：`Host`、`StateStore`、`Fs` |
| **externalize / restore** | 把运行中的 shell 执行位置序列化/反序列化，用于跨进程快照 |
| **adopt** | 把 fork 结束时的状态合并回原 session |
| **Profile::Tool** | agent 驱动的 shell 配置：禁用 history/ZLE/补全/交互启动文件 |

---

## 11. 补充：没有 bash 的环境与 iOS/Android

### 11.1 没有系统 bash：可以

**引擎自身是解释器，不需要 `/bin/bash` 存在。** [F] 最直接的例子是 Windows：默认没有 bash，omp 仍然提供 bash 工具；它靠的就是这套嵌入引擎 + 内置工具 + cmd 方言路由。 [F] `README.md:478`

- `obash` 是独立 shell 二进制；`omp zsh|bash|sh` 也可以直接跑引擎。 [F] `src/process/mod.rs:1-12`
- bash 内建命令（`echo`、`cd`、`set`、`trap`、`read`、`printf`、`test` 等）由 VM 直接执行；`omp-builtins` 的 `cat`/`sed`/`grep`/`sort`/`jq` 等也在进程内运行，不 fork/exec。 [F] `src/bash/vm/builtins`、`crates/builtins`
- **嵌套 shell 不需要系统 bash**：bare `bash`/`sh`/`zsh` 会被 host 解析为 `Resolved::SelfShell`，作为 child vproc 在引擎内跑；`#!/bin/bash`、`#!/bin/sh`、`#!/usr/bin/env bash` 的脚本也走 in-engine `SelfShell`。 [F] `src/host.rs:621-622`、`src/sys/shebang.rs:1-23`、`src/bash/vm/nested.rs:1-14`
- 甚至 `bash` 这个名字本身也不需要 `PATH` 上有 bash：`PiHost::resolve` 在 PATH/alias 解析之前就把 `bash`/`sh`/`zsh` 识别为 `SelfShell`。 [F] `src/host.rs:617-622`、`src/testkit/suites/nested_shell.rs:1`
- 产品的 `snapshot` 逻辑也是 best-effort：如果配置的 shell 包含 bash，会尝试用系统 bash 抓取 alias/function/options；失败就回退到无 snapshot，不影响嵌入引擎。 [F] `docs/bash-tool-runtime.md:221-225`
- 因此在一个没有 bash 的最小 Linux 环境（distroless、scratch + 你的二进制、只有 busybox/ash）里，**纯 shell 语言 + 内建 + 内置工具**可以工作；`bash script.sh` 也能被引擎自己接住。 [F]/[D]
- 但**外部命令**（`git`、`python`、`cargo`、系统 `ls` 之外的任意程序）仍然要 `PATH` 上有可执行文件，并通过 `fork/exec`/`posix_spawn` 启动；没有就是 127。 [F] `src/sys/spawn/unix.rs`
- **不是 wasm**：`syntax` 可以 `no_std` 编译到 wasm，但 VM 和 `sys` 需要真实 OS 的文件系统、线程、进程/信号；浏览器/WASM 只能复用 parser。 [F] `src/bash/syntax/mod.rs:23`

一句话：**“没有 bash”不等于“没有 OS”**。只要宿主能提供文件系统、线程和（可选的）进程创建，引擎就能跑；bash 只是它兼容的语言，不是它依赖的二进制。

### 11.2 iOS / Android：当前不支持

先看官方口径：README 明确列出的平台是 `linux-x64`、`linux-arm64`、`darwin-x64`、`darwin-arm64`、`win32-x64`、`win32-arm64`，**没有 iOS/Android**。 [F] `README.md:478`

代码层面的证据：

| 检查点 | iOS | Android | 证据 |
| --- | --- | --- | --- |
| Rust target 支持 | 未列 | 未列 | `rust-toolchain.toml` 只装 Linux/Windows target；CI 无移动目标 |
| 进程表 `sys/proc` | **缺实现** | **缺实现** | `src/sys/proc.rs:252` 只有 `#[cfg(target_os="linux")] mod sys`，`:359` 只有 `#[cfg(target_os="macos")] mod sys`；`target_os="ios"`/`"android"` 都不会命中 |
| spawn 路径 | 走 `fork_exec` | 走 `fork_exec` | `posix_spawn` 分支门控为 `macos` 或 `linux+gnu`，iOS/Android 都不满足；`fork_redirs` 直接调用 `libc::fork()`（`unix.rs:1159`） |
| `Platform` 语义 | 落到 `Linux` | 落到 `Linux` | `Platform::current()` 只有 macOS/Windows/else-Linux（`ids.rs:276-295`） |
| 移动专用 cfg | 仅 3 个文件 | 仅 5 个文件 | iOS：`vfs.rs`、`fs_ops.rs`、`socket.rs`；Android：`tools/extra.rs`、`zsh_mod_system.rs`、`pump/os.rs`、`fs.rs`、`fs_ops.rs` |
| 产品宿主 | Bun/N-API 不可用 | Bun/N-API 不可用 | omp 是 Bun + N-API addon；README 只发桌面 |
| 沙箱/商店规则 | 禁止任意 fork/exec、JIT 受限 | W^X / SELinux 限制 | [D] 平台规则；不是代码能绕过的 |

结论：

- **iOS**：即使绕过编译问题，iOS App 也不能 fork/exec 任意二进制；`fork` 在 iOS 上不可用，`posix_spawn` 受沙箱限制；App Store 对下载/执行代码也有额外限制。**能跑的可能只有“纯 in-process 的 shell 语言 + 内建 + VFS”**，但这需要先把 `sys/proc`、spawn、tty、Platform 等移植过去，且要关掉 PTY/job control/外部命令。 [D]/[?]
- **Android**：内核是 Linux，`fork/exec` 本身可用，但 Android 10+ 的 W^X 限制“从 app 可写目录执行二进制”，SELinux/app sandbox 也会限制 `/proc`、信号、进程组等；`/system/bin` 的 toybox 可能可用。理论上可以通过 JNI 把 `omp-shell` 嵌进 Android app 跑 in-process 内建，但**不是当前支持的构建目标**，需要自己补 `sys/proc` 的 Android 实现、spawn 适配和交叉编译（`pcre2-sys` 等 C 依赖）。 [D]/[?]
- **Bun/N-API 路线**：omp 的 bash 工具是 N-API addon，跑在桌面 Bun 里；Bun 没有 iOS/Android 目标（README 平台列表也印证），所以“把 omp 原样搬到手机”不成立。 [D]

### 11.3 如果真要在移动端用

按代价从低到高：

1. **远程执行（推荐）**：手机只做客户端，shell 跑在桌面/服务器；协议层复用 §3 的 session/step/事件模型。 [D]
2. **Android JNI 嵌入（中等）**：把 `omp-shell` 编成 `cdylib`，只启用 in-process 内建 + `StdFs`/VFS，禁用外部命令/PTY/job control；补 Android 的 `proc`/spawn/平台语义。 [D]
3. **iOS 嵌入式（高）**：只保留 parser + VM + 内建 + 只读/沙箱 VFS；所有 spawn/PTY/signal 功能编译期裁掉；还要过 App Store 审核。 [D]
4. **直接移植整个 omp**：不现实，除非重做宿主（Bun → 原生 UI/JNI）并逐项解决移动沙箱限制。 [D]

> 本节是代码结构 + 平台规则的推断；没有在 iOS/Android 上实际编译或运行过。 [?]

---

## 12. 一句话总结

**这是一个把“shell”从“子进程 + 文本管道”改造成“可 step、可暂停、可快照、可审批、可观测的 in-process 执行引擎”的激进工程样本；它的架构值得认真研究，它的代码在许可证澄清前不值得直接复用。**
