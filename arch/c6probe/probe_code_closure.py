#!/usr/bin/env python3
"""规则 6 应有的实现：代码吐出的 error code 必须都在目录首列内。
只读。不改被扫仓库的任何文件。
"""
import re, sys, pathlib, json, collections

root = pathlib.Path(sys.argv[1] if len(sys.argv) > 1 else '.')
cat  = (root / 'contracts/error-catalog.md').read_text(encoding='utf-8')

# 目录首列真实码（唯一化前后各记一次）
rows = re.findall(r"^\|\s*`([a-z][a-z_0-9]+)`\s*\|", cat, re.M)
col  = set(rows)
dups = sorted([k for k, v in collections.Counter(rows).items() if v > 1])

# 代码侧：internal/api/**/*.go 非测试文件里的 code 字面量
emitted = collections.Counter()
where   = collections.defaultdict(list)
pat = re.compile(r'Code:\s*"([a-z][a-z_0-9]+)"')
for f in sorted((root / 'internal').rglob('*.go')):
    if f.name.endswith('_test.go'):
        continue
    for i, line in enumerate(f.read_text(encoding='utf-8').splitlines(), 1):
        for m in pat.finditer(line):
            c = m.group(1)
            emitted[c] += 1
            where[c].append(f"{f.relative_to(root)}:{i}")

outside = sorted(set(emitted) - col)

print(f"目录：行 {len(rows)}，唯一码 {len(col)}，重复 {dups or '无'}")
print(f"代码侧（internal/**, 非 _test.go）：不同 code {len(emitted)}，总出现 {sum(emitted.values())}")
print(f"在目录外：{len(outside)}")
for c in outside:
    print(f"  {c:26s} x{emitted[c]:<3d} {', '.join(where[c][:3])}")
never = sorted(col - set(emitted))
print(f"目录有、代码从不吐：{len(never)}")
print()
ok = (not outside) and (not dups)
print("RESULT:", "PASS" if ok else "FAIL")
sys.exit(0 if ok else 1)
