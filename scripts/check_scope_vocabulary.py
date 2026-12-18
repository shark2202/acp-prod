#!/usr/bin/env python3
"""C033 · scope 词表双向闭合门禁

判据（口径写死，本文件即定义）：
  代码侧 = authorize / authorizeP / requireScope / requireAdmin 调用里出现的
           `resource:action` 引号字面量（排除 _test.go），外加 insufficientScope("...")
           的实参（那是响应体里会吐出来的名字）。
  词表侧 = docs/04-api-contract.md 里第一处以「Scopes 采用」开头的段落里被反引号
           包住、形如 `resource:action` 或 `resource:*` 的 token。
  覆盖关系 = 模拟 internal/authn-authz/authn.go hasScope 的四种形态：
           s == "*" / s == "admin:*" / s == want / s 以 ":*" 结尾且 want 以该前缀开头。

方向：
  A 代码 -> 词表：代码要的 scope 必须能在词表里查到（否则集成方按文档签 token 会缺项）
  B 词表 -> 代码：词表承诺的 scope 必须至少有一条路由在检查（否则是僵尸词）

退出码（三态，不许二态）：
  0 = 通过
  1 = 不通过（逐条点名，按方向分组）
  3 = 未能校验（词表段落解析不到 / 代码扫描面为 0 / 目录不存在）
  2 = argparse 自用，本脚本不返回

为什么要有 3：分母为 0 时判据恒真。一个在空输入上打印 PASS 的门禁，那个 PASS 什么都不是。
"""
import argparse
import os
import re
import sys

WILDCARD_SPECIAL = ("*", "admin:*")
NON_GRANTABLE = {"supervision:policy"}   # 只出现在 403 详情里，不可授予；supervision:* 覆盖它
CODE_ROOTS = ("internal", "api", "app", "cmd")
HELPERS = ("authorize", "authorizeP", "requireScope", "requireAdmin")
LIT_RE = re.compile(r'"([a-z][a-z0-9_]*:(?:[a-z][a-z0-9_]*|\*))"')
TOKEN_RE = re.compile(r"`([a-z][a-z0-9_]*:(?:[a-z][a-z0-9_]*|\*))`")
VOCAB_ANCHOR = "Scopes 采用"


def covers(anchor_pool, want):
    """want 是否被 pool 里的任一 anchor 覆盖，语义同 hasScope。"""
    for s in anchor_pool:
        if s in WILDCARD_SPECIAL or s == want:
            return s
        if s.endswith(":*") and want.startswith(s[:-1]):
            return s
    return None


def scan_code(root):
    sites, ctor = [], []
    for top in CODE_ROOTS:
        for dp, dns, fns in os.walk(os.path.join(root, top)):
            dns[:] = [d for d in dns if d not in ("vendor", ".git", "testdata")]
            for fn in fns:
                if not fn.endswith(".go") or fn.endswith("_test.go"):
                    continue
                p = os.path.join(dp, fn)
                try:
                    lines = open(p, encoding="utf-8", errors="replace").read().split("\n")
                except OSError:
                    continue
                for i, line in enumerate(lines, 1):
                    if re.search(r"\b(" + "|".join(HELPERS) + r")\s*\(", line):
                        window = "\n".join(lines[i - 1:i + 3])
                        for q in LIT_RE.findall(window):
                            sites.append((q, f"{p}:{i}"))
                    for q in re.findall(r'insufficientScope\(\s*"([^"]+)"', line):
                        ctor.append((q, f"{p}:{i}"))
    return sites, ctor


def scan_vocab(path):
    try:
        lines = open(path, encoding="utf-8").read().split("\n")
    except OSError:
        return None, "词表文件读不到: " + path
    for i, line in enumerate(lines, 1):
        if line.startswith(VOCAB_ANCHOR):
            toks = TOKEN_RE.findall(line)
            if not toks:
                return None, f"第 {i} 行是词表段但反引号 token 解析为 0"
            return (set(toks), i, line), None
    return None, "找不到以「Scopes 采用」开头的词表段落"


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--root", default=".")
    ap.add_argument("--doc", default="docs/04-api-contract.md")
    a = ap.parse_args()

    vocab, why = scan_vocab(os.path.join(a.root, a.doc))
    if vocab is None:
        print(f"UNVERIFIED · {why}", file=sys.stderr)
        return 3
    tokens, line_no, raw = vocab

    sites, ctor = scan_code(a.root)
    if not sites:
        print("UNVERIFIED · 代码侧判权字面量扫描为 0，判据无法成立（先查扫描根）", file=sys.stderr)
        return 3

    code_names = sorted({s for s, _ in sites})
    emitted = sorted({c for c, _ in ctor} - set(code_names))
    grantable = set(code_names) - NON_GRANTABLE

    bad = 0
    print(f"词表：{a.doc}:{line_no}  {len(tokens)} 个 token")
    print(f"代码：{len(sites)} 个调用点 / {len(code_names)} 个字面量（另有 {len(emitted)} 个仅出现在 403 详情里）")

    print("\n方向 A · 代码要、词表没有")
    for want in code_names:
        hit = covers(tokens, want)
        if hit is None and want not in NON_GRANTABLE:
            callers = [loc for s, loc in sites if s == want]
            print(f"  GAP  {want:<20} 调用点 {len(callers)}  例 {callers[0]}")
            bad += 1
    for want in emitted:
        if covers(tokens, want) is None:
            print(f"  GAP  {want:<20} 仅出现在 403 详情里，词表零命中")
            bad += 1

    print("\n方向 B · 词表有、代码没人检查（僵尸词）")
    for tok in sorted(tokens):
        if tok in NON_GRANTABLE:
            print(f"  SKIP {tok:<20} 不可授予项，白名单内")
            continue
        if not any(covers({tok}, n) for n in grantable):
            print(f"  STALE {tok:<20} 词表承诺了这个 scope，但没有任何路由检查它")
            bad += 1

    print()
    if bad:
        print(f"FAIL · {bad} 条（按上表逐条修）")
        return 1
    print("PASS · 词表与代码双向闭合，0 缺口 0 僵尸")
    return 0


if __name__ == "__main__":
    sys.exit(main())
