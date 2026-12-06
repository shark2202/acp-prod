import re, pathlib, collections, json
ROOT = pathlib.Path("/Users/mac/hive/acp_prod")

# ---- 1. 目录 ----
t=(ROOT/"contracts/error-catalog.md").read_text(encoding="utf-8")
cat={}; rows=0
for i,line in enumerate(t.splitlines(),1):
    m=re.match(r'^\|\s*`([a-z][a-z0-9_]*)`\s*\|\s*(\d{3})\s*\|\s*([^|]*?)\s*\|\s*(.*?)\s*\|',line)
    if m:
        rows+=1
        code,http,retry,mean=m.group(1),int(m.group(2)),m.group(3).strip(),m.group(4)
        cat.setdefault(code,{"http":http,"retry":retry,"lines":[i]})["lines"].append(i)

# ---- 2. 哨兵路径：从 ports 包解析 var 块 ----
src=(ROOT/"internal/ports/errors.go").read_text(encoding="utf-8")
sentinel={}
for m in re.finditer(r'(Err[A-Za-z]+)\s*=\s*&Error\{Code:\s*"([a-z0-9_]+)"',src):
    sentinel[m.group(1)]=m.group(2)
sentinel_codes=set(sentinel.values())

# ---- 3. 字面量路径 ----
pats=[re.compile(r'ports\.New(?:f)?\(\s*"([a-z][a-z0-9_]*)"'),
      re.compile(r'&ports\.Error\{\s*Code:\s*"([a-z][a-z0-9_]*)"'),
      re.compile(r'webhookErr\(\s*"([a-z][a-z0-9_]*)"')]
lit=collections.defaultdict(list)
for p in ROOT.rglob("*.go"):
    s=str(p)
    if "/.git/" in s or "/.opcteam/" in s or s.endswith("_test.go"): continue
    for ln,line in enumerate(p.read_text(encoding="utf-8",errors="replace").splitlines(),1):
        if line.lstrip().startswith("//"): continue
        for pat in pats:
            for m in pat.finditer(line): lit[m.group(1)].append(f"{p.relative_to(ROOT)}:{ln}")

# ---- 4. 哨兵是否真被引用 ----
sent_used={}
for name,code in sentinel.items():
    n=0
    for p in ROOT.rglob("*.go"):
        s=str(p)
        if "/.git/" in s or s.endswith("_test.go"): continue
        n+=p.read_text(encoding="utf-8",errors="replace").count(f"ports.{name}")
    if n: sent_used[code]=(name,n)

emitted=set(lit)|set(sent_used)
print(f"[目录] 行数 {rows}  唯一码 {len(cat)}")
print(f"[实现] 字面量码 {len(lit)}  哨兵码 {len(sent_used)}  合并可发出 {len(emitted)}")
print(f"  哨兵: {dict((c,v) for c,v in sorted(sent_used.items()))}")

never=sorted(set(cat)-emitted)
print(f"\n[目录登记但实现发不出] {len(never)}")
print("  "+", ".join(never))

notcat=sorted(emitted-set(cat))
print(f"\n[实现能发但目录未登记] {len(notcat)}")
print("  "+", ".join(notcat))

# ---- 5. TITLES ----
titles=set(); inblk=False
for line in (ROOT/"webui/src/lib/errors.ts").read_text(encoding="utf-8").splitlines():
    if re.match(r'\s*const TITLES',line): inblk=True; continue
    if inblk:
        if line.strip().startswith("}"): break
        m=re.match(r'\s+([a-z][a-z0-9_]*)\s*:',line)
        if m: titles.add(m.group(1))
nocopy=sorted(emitted-titles)
print(f"\n[TITLES {len(titles)}] 能发出但无文案 {len(nocopy)}")
print("  "+", ".join(nocopy))

# 可重试
retry=[c for c,v in cat.items() if v["retry"]=="是"]
retry_3=[c for c,v in cat.items() if v["retry"] not in ("是","否")]
print(f"\n[可重试=是] {len(retry)}  其中发不出 {len([c for c in retry if c not in emitted])}: {[c for c in retry if c not in emitted]}")
print(f"[可重试列非二值] {retry_3}")

# ---- 6. 产品 56 条表的效力 ----
pmf=pathlib.Path("/Users/mac/go_hive/queen_pm_out/error-copy-table.md")
pmcols=set()
if pmf.exists():
    txt=pmf.read_text(encoding="utf-8")
    for line in txt.splitlines():
        m=re.match(r'^\|\s*`([a-z][a-z0-9_]*)`',line)
        if m: pmcols.add(m.group(1))
print(f"\n[产品表] 唯一码 {len(pmcols)}")
print(f"  ∩ 真实可见缺口(能发出且无文案): {len(pmcols & set(nocopy))} -> {sorted(pmcols & set(nocopy))}")
print(f"  ∩ 永不发出的码(空靶): {len(pmcols & set(never))} -> {sorted(pmcols & set(never))}")
print(f"  真实缺口里产品表没覆盖: {len(set(nocopy)-pmcols)} -> {sorted(set(nocopy)-pmcols)}")
print(f"  产品表里连目录都没有的: {len(pmcols-set(cat))} -> {sorted(pmcols-set(cat))}")
