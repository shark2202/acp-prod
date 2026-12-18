#!/usr/bin/env python3
"""C050: scope 词表双向闭合门禁.

代码侧: 四个判权 helper (authorize / authorizeP / requireScope / requireAdmin)
        的 action 实参字面量集合 A.
文档侧: docs/04-api-contract.md 里反引号包裹的 `ns:action` 词集合 D.
判据  : 展开通配后 A == D. 任一方向不等即 FAIL.

三态退出码:
  0  通过
  1  不通过 (有缺口 / 有孤儿)
  3  未能校验 (文档缺失 / 代码侧零抽取 / 文档侧零词表 —— 判据不可证伪)
"""
import argparse, collections, re, subprocess, sys

ARG_POS = {"authorize": 1, "authorizeP": 2, "requireScope": 2, "requireAdmin": 2}
HELPER_RE = re.compile(r'\bs\.(authorize|authorizeP|requireScope|requireAdmin)\s*\(')
DOCWORD_RE = re.compile(r'`([a-z][a-z0-9_]*:(?:read|write|\*))`')


def _split_args(body):
    args, cur, d, ins, esc = [], [], 0, False, False
    for c in body:
        if ins:
            cur.append(c)
            if esc: esc = False
            elif c == '\\': esc = True
            elif c == '"': ins = False
            continue
        if c == '"': ins = True; cur.append(c); continue
        if c in '([{': d += 1
        if c in ')]}': d -= 1
        if c == ',' and d == 0:
            args.append(''.join(cur).strip()); cur = []
        else:
            cur.append(c)
    if cur: args.append(''.join(cur).strip())
    return args


def _calls(src):
    out = []
    for m in HELPER_RE.finditer(src):
        helper = m.group(1); i = m.end(); depth = 1; start = i
        ins = esc = False
        while i < len(src) and depth > 0:
            c = src[i]
            if ins:
                if esc: esc = False
                elif c == '\\': esc = True
                elif c == '"': ins = False
            else:
                if c == '"': ins = True
                elif c == '(': depth += 1
                elif c == ')': depth -= 1
            i += 1
        out.append((helper, _split_args(src[start:i-1]), src[:m.start()].count('\n') + 1))
    return out


def collect_code(root):
    files = subprocess.run(["git", "-C", root, "ls-files", "*.go"],
                           capture_output=True, text=True).stdout.split()
    files = [f for f in files if not f.endswith("_test.go")]
    code, dynamic = collections.defaultdict(list), []
    for f in files:
        try:
            src = open(f"{root}/{f}", encoding="utf-8", errors="replace").read()
        except OSError:
            continue
        for helper, args, line in _calls(src):
            idx = ARG_POS[helper]
            if idx >= len(args):
                continue
            m = re.fullmatch(r'"([^"]*)"', args[idx])
            if m:
                code[m.group(1)].append((f, line))
            else:
                dynamic.append((f, line, helper, args[idx][:60]))
    return code, dynamic, len(files)


def collect_doc(path):
    words = collections.defaultdict(list)
    with open(path, encoding="utf-8") as fh:
        for n, line in enumerate(fh, 1):
            for w in DOCWORD_RE.findall(line):
                words[w].append(n)
    return words


def expand(words):
    out = set()
    for w in words:
        ns, act = w.split(":", 1)
        if act == "*":
            out.add((ns, "read")); out.add((ns, "write"))
        else:
            out.add((ns, act))
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--root", default=".")
    ap.add_argument("--doc", default="docs/04-api-contract.md")
    a = ap.parse_args()

    try:
        doc_words = collect_doc(f"{a.root}/{a.doc}")
    except OSError as e:
        print(f"UNVERIFIED [C050] 文档不可读: {a.doc}: {e}")
        return 3
    code, dynamic, nfiles = collect_code(a.root)

    if not code:
        print(f"UNVERIFIED [C050] 代码侧零抽取 (扫了 {nfiles} 个非测试 .go) —— 判据不可证伪")
        return 3
    if not doc_words:
        print(f"UNVERIFIED [C050] 文档侧零词表: {a.doc} —— 判据不可证伪")
        return 3

    cp, dp = expand(code), expand(doc_words)
    gap = sorted(cp - dp)      # 代码消费、文档未声明
    orphan = sorted(dp - cp)   # 文档声明、代码未消费

    print(f"[C050] 代码字面量 {len(code)} 种 / 出现 {sum(len(v) for v in code.values())} 次"
          f" / 展开 {len(cp)} 对；文档词 {len(doc_words)} 种 / 展开 {len(dp)} 对")
    for ns, act in gap:
        sites = code.get(f"{ns}:{act}", [])
        print(f"  GAP    {ns}:{act}   {len(sites)} 处  例 {sites[0][0]}:{sites[0][1]}" if sites
              else f"  GAP    {ns}:{act}")
    for ns, act in orphan:
        print(f"  ORPHAN {ns}:{act}   首见 {a.doc}:{doc_words[f'{ns}:{act}'][0]}")
    if dynamic:
        print(f"  [人工] 非字面量实参 {len(dynamic)} 处（门禁不可判，需人工确认其取值域）")
        for t in dynamic:
            print("    ", t)

    if gap or orphan:
        print(f"FAIL [C050] 缺口 {len(gap)} / 孤儿 {len(orphan)}")
        return 1
    print("PASS [C050] 双向闭合")
    return 0


if __name__ == "__main__":
    sys.exit(main())
