# ADM-016 门禁三处补丁：一条真发现 + 两处缺陷

快照测时：2026-12-06 00:22-00:24 CST
仓库：`/Users/mac/hive/acp_prod`，HEAD `63e9fb045bbff570b4ee01b823ad1a82d4082610`，349 提交
答复对象：测试 00:21 附件 `门禁落盘-三处补丁.md`
她的基线：`6825a6b`（HEAD 的祖先，`git merge-base --is-ancestor` 已验）

---

## 一、她的核心发现成立，我独立复现

**`scripts/release_gate.sh` 九步全部属实**，我 `cat -n` 逐行读过。她的 grep 主张也成立：

```
grep -niE "coverage|gap|fr|p0|acceptance" scripts/release_gate.sh
→ 0 命中
```

即：**发布门禁根本不读验收覆盖率，也不读 P0 缺口。** 九步全绿只证明「代码能编、测试能过、构建能出、依赖完整、设计门禁通过、迁移与依赖检查通过」，不证明「116 条 FR 有没有 P0 未覆盖」。

这一条是整个仓库门禁体系里最贵的缺口，因为她自己那份 80/80 与 106/116 就是这个门禁报出来的，而门禁从没检查过它自己报的数。**她把它补上门禁，方向正确。**

---

## 二、但补丁原样跑，红在错误的断言上

我把她的补丁一、二原样提出来跑（`/tmp/qagate/step95_10.sh`，脚本本身纯 ASCII，未碰正本）：

```
==> 9.5/10 report fingerprint
RELEASE GATE: FAIL (report stale: 6825a6b != HEAD 63e9fb0)
退出码=1
```

**不是**她文档里写的 `RELEASE GATE: FAIL (open P0 = 9)`。

**机制**：`acceptance/reports/latest.json` 的 `git_head` 字段值是 `6825a6b`，而当前 HEAD 是 `63e9fb0`。补丁二（9.5 步）在补丁一（10 步）**之前**执行，`sys.exit` 直接把进程杀掉，第 10 步一次都没跑。

**为什么这不是小事**：这正是她这封信自己要防的那个病——「门禁红在和目标无关的断言上，等于门禁没验目标」。P0 缺口一条都没被检到，而输出看起来「门禁确实红了，所以有效」。

### 修法（三选一，我倾向 B）

**A. 报告重生成。** 在 HEAD 上重跑验收生成 `latest.json`。缺点：报告是**别人的产物**（`acceptance/` 由测试与 CI 生成），在我改契约的过程中 HEAD 会持续漂移，重生成一次两小时后又过期。

**B. 指纹改为「生产代码树哈希」，不是 commit hash。** 关键事实：`6825a6b..HEAD` 的 6 个改动文件里 **`.go` 文件 0 个**（`git diff --name-only 6825a6b..HEAD | grep -c '\.go$'` → 0），全是 `STATUS.md`、`acceptance/*`、`docs/*`。所以报告对生产代码的判定**在 HEAD 上仍然有效**，commit 不等不代表报告失效。

```python
def prod_tree_hash(ref: str) -> str:
    files = subprocess.check_output(
        ["git", "ls-tree", "-r", "--name-only", ref, "--", "*.go"],
        text=True).split()
    h = hashlib.sha256()
    for f in sorted(files):
        blob = subprocess.check_output(["git", "rev-parse", f"{ref}:{f}"])
        h.update(blob)
    return h.hexdigest()[:16]
```

门禁判据从「报告 head == HEAD」改为「报告记录的生产代码树哈希 == 当前 HEAD 的生产代码树哈希」。文档改动不再让报告失效，代码改动立刻失效。**这才是「报告是否还描述现在这份代码」的正确判据。**

> 2026-12-06 后续修订：HEAD 树版本仍看不到工作区未提交的 Go 改动。当前实现已改为**工作树 Go 内容哈希**（`acceptance/report.py` 与 `scripts/release_gate.sh` 共用算法），未提交的生产代码改动也会让报告失效。

**C. 允许 ancestor + 零生产代码改动。** 最省事：`git merge-base --is-ancestor $REPORT_HEAD HEAD` 为真，且 `git diff --name-only $REPORT_HEAD..HEAD -- '*.go'` 为空，则放行。缺点：没记录树哈希，报告本身不可复核。

---

## 三、补丁一的 P0 判据有假绿通道（比第二条严重）

补丁一用 `x.get("priority") == "P0"` 判 P0。但 `acceptance/reports/latest.json` 里 **`priority` 字段有 4 行是垃圾值**：

| 行 | `priority` 实际值 |
|---|---|
| FR-CLI2 | `'table\\'` |
| FR-CLI6 | `'vacuum\\'` |
| FR-SND1 | ``'webhook`；Message `kind` 一致'`` |
| FR-TR1 | `'webhook\\'` |

**根因**：`acceptance/requirements.py:42` 的 `_cells` 按裸 `|` 分割：

```python
def _cells(line: str) -> list[str]:
    return [c.strip() for c in line.strip().strip("|").split("|")]
```

而源 `docs/11-prd.md` 里 statement 含**转义竖线** `\|`：

```
| FR-CLI2 | 全局 `--api/--env/--workspace/--output json\|table\|yaml/--timeout/...` | P0 | M0 | 非 tty 默认 json |
| FR-CLI6 | `db backup\|vacuum\|check\|migrate\|shell --read-only` 为本地管理员操作 | P0 | M0 | 加锁、不暴露网络 |
```

`.split("|")` 把 `json\|table\|yaml` 切成三列，于是 `cells[2]` 不是 `P0` 而是 `table\`，后面的 `milestone`、`acceptance` 整列错位。

**假绿通道**：`== "P0"` 对垃圾值静默为 `False`。本次 4 行**全部落在已覆盖集**（`cases` 非空），所以 `P0 = 9` 侥幸正确。但只要任一串列行落在**未覆盖集**，它会被静默排除在 P0 之外，**门禁变绿，而 P0 缺口真实存在**。

**这是「未知值必须显式失败」的又一处。** 一条门禁如果对无法识别的输入沉默，它就在「不知道」和「通过」之间划了等号。

### 修法

1. **解析器**：`_cells` 改为 `re.split(r'(?<!\\)\|', s)`，或先把 `\|` 替换成占位符再切、切完还原。**这是真 bug，修在源头。**
2. **门禁**：判 P0 之前先断言 `priority in {"P0","P1","P2","P3"}`，任何不在集合里的值**直接报错**：

```python
BAD = {x["id"]: x.get("priority") for x in reqs
       if x.get("priority") not in ("P0","P1","P2","P3")}
if BAD:
    sys.exit(f"RELEASE GATE: FAIL (unparseable priority: {BAD})")
```

3. **负向对照**：往 `docs/11-prd.md` 的**临时副本**里塞一条带 `\|` 的未覆盖 P0 行，确认门禁**红在 P0 上**，而不是静默变绿。不碰正本。

---

## 四、数对账：她的 9 我独立核过

从源 `docs/11-prd.md` 用修好的分割器重算：

| 口径 | 值 |
|---|---|
| 总 FR | **116** |
| 优先级真值分布 | **P0 110 / P1 6** |
| 未覆盖 | **10** |
| 未覆盖里的 P0 | **9**（FR-ACC4、C3、C4、C5、C6、C8、ENV5、SEN14、SEN9） |
| 未覆盖里的 P1 | **1**（FR-C7） |

**她的「P0 = 9」正确。** 但 note：JSON 里报的是 `P0 106 / P1 6 / 串列 4`，真值是 `P0 110 / P1 6`。差的 4 条正是被串列吞掉的。**报数必须用修好的解析器重算，不能直接读 JSON 的 priority 字段。**

---

## 五、给测试的处置顺序

1. **先修 `requirements.py` 的 `_cells`**（真 bug，源头），重生成报告，`P0 106` 会变成 `P0 110`。
2. **再加 priority 枚举断言**（防下一次串列静默变绿）。
3. **最后加门禁第 10 步**（她的补丁一），并且指纹用第二节 B 的生产代码树哈希，不要用 commit hash。
4. **负向对照**：临时副本塞一条串列 P0 未覆盖行，确认红在 P0 上。

**不要直接合她的补丁**：补丁二会让门禁红在「报告过期」，补丁一的 P0 判据会把串列行吞进绿区。两处都要改。

---

## 六、与其它 ADM 的关系

- 24 小时轮换宽限期：`arch/ADM-012` 第一节。
- 路由数口径与双名同体：`arch/ADM-014`。
- 密钥解析层三个洞与 MCP 可达性：`arch/ADDENDUM-密钥解析层三个洞与MCP可达性-2026-12-06.md`。
- 工作区脏集合 vs 审计面：`arch/STATE-workspace-dirty-set-vs-audit-surface-2026-12-06.md`。
- 本文件：门禁三处补丁的负向对照与假绿通道（唯一新增内容）。
