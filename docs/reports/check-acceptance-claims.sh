#!/usr/bin/env bash
# 把「验收清单矩阵」里每一条可机检的声明变成门禁。
# 每条检查都对应我手工抓到过的一个错，所以同类错误第二次必然被这条脚本抓到。
# 用法：bash docs/reports/check-acceptance-claims.sh   全绿 rc=0 / 任一声明与实现不符 rc=1
# 原则：清单自带的生成器只用来验「自洽」，所有数字另由本脚本从源（PRD/Go/openapi/测试文件）独立重算。
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 2
exec python3 - "$@" <<'PY'
import glob, json, os, re, subprocess, sys

DOC = "docs/18-acceptance-checklist.md"
GEN = "scripts/gen_acceptance_matrix.py"
fails = []

def ok(msg):   print(f"OK   {msg}")
def bad(msg):  print(f"FAIL {msg}"); fails.append(msg)
def eq(label, doc, actual):
    if str(doc) == str(actual): ok(f"{label} = {actual}")
    else: bad(f"{label}: doc={doc} actual={actual}")

text = open(DOC, encoding="utf-8").read()
block = text.split("<!-- BEGIN:auto -->")[-1].split("<!-- END:auto -->")[0]

def num(pattern, src=block, group=1):
    m = re.search(pattern, src)
    return m.group(group) if m else ""

def sh(cmd):
    return subprocess.run(cmd, shell=True, capture_output=True, text=True).stdout

# 0) 声明文件必须纳管（否则我验完就变，结论不可复现）
for f in (DOC, GEN):
    r = subprocess.run(["git", "ls-files", "--error-unmatch", f], capture_output=True, text=True)
    (ok if r.returncode == 0 else bad)(f"{'tracked' if r.returncode==0 else 'untracked'}: {f}")

# 1) 生成器自洽（≠ 数字正确，数字下面自己算）
r = subprocess.run([sys.executable, GEN, "--check"], capture_output=True, text=True)
(ok if r.returncode == 0 else bad)(f"generator --check rc={r.returncode}")

# 2) 数字独立复算
prd = open("docs/11-prd.md", encoding="utf-8").read()
fr = len({m for m in re.findall(r"^\|\s*(FR-[A-Z0-9]+)\s*\|", prd, re.M)})
eq("FR 总数", num(r"FR 总数 \| (\d+)"), fr)

routes = set()
for f in glob.glob("internal/**/*.go", recursive=True) + glob.glob("cmd/**/*.go", recursive=True):
    if f.endswith("_test.go"): continue
    for m, p in re.findall(r'HandleFunc\(\s*"([A-Z]+) ([^"]+)"', open(f, encoding="utf-8").read()):
        routes.add((m, re.sub(r"\{[^}]+\}", "{x}", p)))
v1 = len({r for r in routes if r[1].startswith("/v1")})
eq("/v1 路由", num(r"路由 \| (\d+)"), v1)

import yaml
doc = yaml.safe_load(open("contracts/openapi.yaml", encoding="utf-8"))
M = {"get", "put", "post", "delete", "patch"}
paths = doc.get("paths", {})
ops = [(m.upper(), p) for p, it in paths.items() for m in (it or {}) if m.lower() in M]
miss = [o for o in ops if (o[0], re.sub(r"\{[^}]+\}", "{x}", o[1])) not in routes]
eq("OpenAPI path", num(r"OpenAPI path / op \| (\d+)"), len(paths))
eq("OpenAPI op", num(r"OpenAPI path / op \| \d+ / (\d+)"), len(ops))
eq("OpenAPI 缺口数", num(r"缺 (\d+)"), len(miss))
listed = re.findall(r"^- `([A-Z]+) (\S+)`", block, re.M)
if len(listed) == len(miss):
    ok(f"缺口清单 {len(listed)} 条 = 独立求差")
else:
    bad(f"缺口清单 doc={len(listed)} actual={len(miss)}")

tools = [(m.upper(), p) for p, it in paths.items() for m, o in (it or {}).items()
         if m.lower() in M and isinstance(o, dict) and o.get("x-acp-tool")]
routed_tools = [t for t in tools if (t[0], re.sub(r"\{[^}]+\}", "{x}", t[1])) in routes]
eq("MCP 工具已路由", num(r"MCP 工具已路由 \| (\d+)"), len(routed_tools))

tf = len(re.findall(r"^func Test", "\n".join(
    open(f, encoding="utf-8").read() for f in glob.glob("internal/**/*_test.go", recursive=True)), re.M))
eq("测试函数(internal/)", num(r"测试函数 \| (\d+)"), tf)
eq("docs 数字文件", num(r"docs（00–\d+） \| (\d+)"), len(glob.glob("docs/[0-9][0-9]-*.md")))

# 3) 生成器必须真的挂在门禁里，否则「--check 失败即阻断」是空话
closure_src = open("contracts/check_closure.py", encoding="utf-8").read()
(ok if "gen_acceptance_matrix.py" in closure_src else bad)("closure 调用生成器（C21）")

# 4) cite-or-exist：清单里点名的每个测试函数都必须真实存在。
# 清单已改用真实函数名（不再用 TestCFG*/TestSEN* 前缀）；这里按引用逐个校验。
test_src = "\n".join(open(f, encoding="utf-8").read() for f in
                     glob.glob("internal/**/*_test.go", recursive=True) +
                     glob.glob("cmd/**/*_test.go", recursive=True))
cited = sorted(set(re.findall(r"`(Test[A-Za-z0-9_]+)`", text)))
missing = [t for t in cited if not re.search(r"^func " + re.escape(t) + r"\b", test_src, re.M)]
if missing:
    bad("引用不存在的测试: " + ", ".join(missing))
else:
    ok(f"cite-or-exist: {len(cited)} 个引用全部存在")

# 5) 缺口声明必须与实现一致：清单说「CLI 仅 db 接线」，线上就不得有 sessions/senders 命令
claim = re.search(r"仅 `db` 与 MCP stdio 接线|`sessions/triggers/senders` 等命令未接线|CLI 仅 `db` 接线", text)
if claim:
    out = sh("go run ./cmd/acp senders list 2>&1 | head -1")
    if "unknown command" in out: ok("CLI 命令确未接线（与清单一致）")
    else: bad(f"清单称 CLI 仅 db 接线，但 'acp senders list' 已可达（实际首行: {out.strip()[:60]}）")
else:
    ok("清单未再声称「CLI 仅 db 接线」")

# 6) 原始需求文档自身不得与门禁实测漂移（PRD §12.4 的 closure 计数）
actual = re.search(r"(\d+/\d+) passed", sh(f"{sys.executable} contracts/check_closure.py"))
declared = re.search(r"closure (\d+/\d+)", prd)
if actual and declared and actual.group(1) == declared.group(1):
    ok(f"PRD §12.4 closure 计数 = {actual.group(1)}")
else:
    bad(f"PRD §12.4 写 closure {declared.group(1) if declared else '?'}，门禁实测 {actual.group(1) if actual else '?'}（需求文档漂移）")


# 7) N2/C13：清单里的「N 个子命令」必须等于可复现的口径（case 标签数 或 顶层命令数）
src = open("internal/cli/cli.go", encoding="utf-8").read()
cases = set(re.findall(r'case "([^"]+)"', src))
nested = {"create", "delete", "get", "list", "test", "update", "deliveries"}
top = {c for c in cases if c not in nested}
claimed = {int(n) for n in re.findall(r"acp <(\d+) 子命令>|(\d+) 个子命令接线|(\d+) 命令全接线|(\d+) 子命令接线", text)[0] if n} if re.search(r"子命令|命令接线", text) else set()
claimed = {int(x) for tup in re.findall(r"(?:acp <(\d+) 子命令>|(\d+) 个子命令接线|(\d+) 命令全接线|(\d+) 子命令接线)", text) for x in tup if x}
auto_cli = re.search(r"CLI case 标签（含嵌套） \| (\d+)", block)
case_occurrences = len(re.findall(r'case "', src))  # 标签出现次数（含嵌套 dispatch 中的重复标签）
if claimed:
    if claimed <= {len(cases), len(top)}:
        ok(f"CLI 子命令计数可复现 {sorted(claimed)} ∈ {{{len(cases)} cases, {len(top)} 顶层}}")
    else:
        bad(f"CLI 子命令计数不可复现：清单 {sorted(claimed)}，实测 {len(cases)} cases / {len(top)} 顶层")
if auto_cli:
    eq("CLI case 标签（含嵌套，按出现次数）", auto_cli.group(1), case_occurrences)
elif not claimed:
    bad("清单既未声明 CLI 子命令总数，也不在 auto 块里 —— 该数字无人守")

# 8) §7 的验收工程基线必须与 latest.json 一致（指针产物不能说谎）
m = re.search(r"当前基线：\*\*(\d+) PASS / (\d+) FAIL\*\*；FR 已映射 (\d+)/(\d+)", text)
if m and os.path.exists("acceptance/reports/latest.json"):
    d = json.load(open("acceptance/reports/latest.json", encoding="utf-8"))
    cov = d.get("coverage") or {}
    want = (int(m.group(1)), int(m.group(2)), int(m.group(3)), int(m.group(4)))
    got = (d.get("passed"), d.get("failed"), cov.get("covered"), cov.get("requirements"))
    if want == got: ok(f"§7 基线与 latest.json 一致 {got}")
    else: bad(f"§7 基线 {want} != latest.json {got}（指针产物与宣称不符）")
else:
    ok("清单未声明 §7 基线或没有 latest.json")

# 9) 被验清单不得在验证期间变更（同一 SHA 下内容必须与 git 一致）
r = subprocess.run(["git", "diff", "--quiet", "HEAD", "--", DOC], capture_output=True)
(ok if r.returncode == 0 else bad)(f"{DOC} 与 HEAD {'一致' if r.returncode==0 else '不一致（验证期间被改动）'}")


# 10) latest.* 只能被全量运行更新（否则指针产物被冒烟运行污染）
run_src = open("acceptance/run.py", encoding="utf-8").read() if os.path.exists("acceptance/run.py") else ""
if run_src:
    (ok if "update_latest=not bool(args.case)" in run_src else bad)("run.py: 仅全量运行更新 latest.*")
else:
    ok("无 acceptance/run.py，跳过")

# 11) 历史数字声明（「当时 N 个 case」）必须能在 git 历史中复现
hist = re.findall(r"当时为 (\d+) 个 case", text)
if hist:
    okc = False
    for h in subprocess.run(["git", "log", "--format=%h", "-25"], capture_output=True, text=True).stdout.split():
        src = subprocess.run(["git", "show", f"{h}:internal/cli/cli.go"], capture_output=True, text=True).stdout
        if src and len(re.findall(r'case "', src)) == int(hist[0]):
            okc = True; break
    (ok if okc else bad)(f"历史声明「当时 {hist[0]} 个 case」在近 25 个提交中{'可复现' if okc else '不可复现'}")
else:
    ok("清单未声明历史 case 计数")

# 12) 安全声明「token 只存 hash+prefix、明文只返回一次」必须有代码证据
if "SHA-256 hash" in text or "只存 SHA-256" in text:
    store = open("internal/mcp-token/store.go", encoding="utf-8").read()
    authn = open("internal/authn-authz/authn.go", encoding="utf-8").read()
    api_src = open("internal/api/mcp_tokens.go", encoding="utf-8").read()
    good = ("token_hash" in store and "sha256.Sum256" in authn
            and "plaintext" in api_src)
    (ok if good else bad)("MCP token 只存 hash（store.token_hash + authn sha256 + api 明文一次性）")
else:
    ok("清单未声明 token 哈希存储")


# 14) 正文里若重复抄写 auto 块的数字，必须与 auto 块自身一致（v4 红：§4.1 行 2 写 348/351，auto 块写 363/366）
prose = text.split("<!-- END:auto -->", 1)[-1]
auto_tests = re.search(r"测试函数 \| (\d+)（internal）/ (\d+)（internal\+cmd）", block)
dupes = re.findall(r"(\d+)\s*internal\s*/\s*(\d+)\s*internal\+cmd", prose)
if not dupes:
    ok("正文未重复抄写测试函数数")
elif auto_tests and all((a, b) == auto_tests.groups() for a, b in dupes):
    ok(f"正文重复的测试函数数 {dupes[0][0]}/{dupes[0][1]} 与 auto 块一致")
else:
    bad(f"正文手抄的测试函数数 {dupes} 与 auto 块 {auto_tests.groups() if auto_tests else '?'} 不一致（同一文档两个数）")

print()
print("ACCEPTANCE-CLAIMS: PASS" if not fails else f"ACCEPTANCE-CLAIMS: FAIL ({len(fails)} 条)")
sys.exit(0 if not fails else 1)
PY
