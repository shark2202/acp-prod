import re,pathlib,collections,json
ROOT=pathlib.Path("/Users/mac/hive/acp_prod")
t=(ROOT/"contracts/error-catalog.md").read_text(encoding="utf-8")
cat={}
for line in t.splitlines():
    m=re.match(r'^\|\s*`([a-z][a-z0-9_]*)`\s*\|\s*(\d{3})\s*\|\s*([^|]*?)\s*\|',line)
    if m: cat.setdefault(m.group(1),m.group(3).strip())
P=[re.compile(r'ports\.New(?:f)?\(\s*"([a-z][a-z0-9_]*)"'),
   re.compile(r'&ports\.(?:Error|TypedError)\{\s*Code:\s*"([a-z][a-z0-9_]*)"'),
   re.compile(r'(?:webhookErr|typedErr|errCode|errCodeWrap|deliverErr)\(\s*"([a-z][a-z0-9_]*)"'),
   re.compile(r'"code":\s*"([a-z][a-z0-9_]*)"'),
   re.compile(r'Code:\s*"([a-z][a-z0-9_]*)"')]
lit=collections.defaultdict(set)
for p in ROOT.rglob("*.go"):
    s=str(p)
    if "/.git/" in s or "/.opcteam/" in s or s.endswith("_test.go"): continue
    for ln,line in enumerate(p.read_text(encoding="utf-8",errors="replace").splitlines(),1):
        if line.lstrip().startswith("//"): continue
        for pat in P:
            for m in pat.finditer(line): lit[m.group(1)].add(f"{p.name}:{ln}")
sent_src=(ROOT/"internal/ports/errors.go").read_text(encoding="utf-8")
sent=set()
for name,code in re.findall(r'(Err[A-Za-z]+)\s*=\s*&Error\{Code:\s*"([a-z0-9_]+)"',sent_src):
    n=sum(p.read_text(encoding="utf-8",errors="replace").count(f"ports.{name}") for p in ROOT.rglob("*.go") if not str(p).endswith("_test.go"))
    if n: sent.add(code)
emitted=set(lit)|sent
titles=set();inblk=False
for line in (ROOT/"webui/src/lib/errors.ts").read_text(encoding="utf-8").splitlines():
    if re.match(r'\s*const TITLES',line): inblk=True;continue
    if inblk:
        if line.strip().startswith("}"): break
        m=re.match(r'\s+([a-z][a-z0-9_]*)\s*:',line)
        if m: titles.add(m.group(1))
pm=set()
for line in pathlib.Path("/Users/mac/go_hive/queen_pm_out/error-copy-table.md").read_text(encoding="utf-8").splitlines():
    m=re.match(r'^\|\s*`([a-z][a-z0-9_]*)`',line)
    if m: pm.add(m.group(1))
never=set(cat)-emitted; nocopy=emitted-titles
retry={k for k,v in cat.items() if v=="是"}
nonbin={k:v for k,v in cat.items() if v not in("是","否")}
out=dict(
 目录唯一码=len(cat), 实现可发出=len(emitted), 目录发不出=len(never),
 实现未登记=len(emitted-set(cat)), TITLES=len(titles), 能发出无文案=len(nocopy),
 可重试=len(retry),
 产品表=len(pm), 产品命中真实缺口=len(pm&nocopy), 产品打空靶=len(pm&never),
 产品漏真实缺口=len(nocopy-pm), 产品表不在目录=len(pm-set(cat)),
)
for k,v in out.items(): print(f"{k}: {v}")
print("\n可重试但发不出:",sorted(retry&never))
print("可重试且能发出且无文案:",sorted(retry&nocopy))
print("可重试列非二值:",nonbin)
print("\n实现能发但目录未登记:",sorted(emitted-set(cat)))
print("\n真实缺口产品表已覆盖:",sorted(pm&nocopy))
print("真实缺口产品表未覆盖:",sorted(nocopy-pm))
json.dump({k:v for k,v in out.items()},open("/tmp/def.json","w"),ensure_ascii=False)
