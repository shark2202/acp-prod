#!/usr/bin/env python3
"""C13 消费方闭合：error-catalog.md 里每个 code 都必须有前端可读文案。

现有 C8 只查「文档/OpenAPI 里的 code 都在目录内」(生产者闭包)，
不查「目录里的 code 都有用户文案」(消费方闭包)。
结果：目录 86 个 code，前端只覆盖 30 个，56 个把原始蛇形英文显示给用户，
其中 7 个是「可重试」的——恰好是用户最需要知道"能再试一次"的场景。

判据(每条 pass/fail):
  C13a 目录里每个 code 在 webui 文案表中存在
  C13b 可重试=是 的 code 全部覆盖(放宽优先级的底线)
  C13c 文案表里没有目录之外的孤儿 code(防止删了 code 留下死文案)

用法: python3 scripts/check_c13.py
退出码: 0 全过 / 1 有缺口
"""
import pathlib, re, sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
CATALOG = ROOT / "contracts" / "error-catalog.md"
ERRORS = ROOT / "webui" / "src" / "lib" / "errors.ts"


def catalog_codes():
    text = CATALOG.read_text(encoding="utf-8")
    rows = re.findall(r"^\| `([a-z_]+)` \| (\d{3}) \| ([^|]+) \|", text, re.M)
    return {code: (http, retry.strip()) for code, http, retry in rows}


# 前端自行合成的 code（后端不会返回，如浏览器网络异常），允许不在目录内。
FRONTEND_SYNTHETIC = {"network_error"}


def frontend_titles():
    text = ERRORS.read_text(encoding="utf-8")
    return set(re.findall(r"^\s+([a-z_]+):\s*[\"']", text, re.M))


def main() -> int:
    if not CATALOG.exists() or not ERRORS.exists():
        print(f"SKIP: 找不到 {CATALOG} 或 {ERRORS}")
        return 0
    cat = catalog_codes()
    titles = frontend_titles()
    missing = sorted(set(cat) - titles)
    orphan = sorted(titles - set(cat) - FRONTEND_SYNTHETIC)
    retry_missing = [c for c in missing if cat[c][1] == "是"]
    fails = 0

    print(f"目录 code 数 {len(cat)}，前端文案数 {len(titles)}")
    if missing:
        fails += 1
        print(f"\nC13a FAIL  缺文案 {len(missing)} 个（会显示原始英文码）:")
        for c in missing:
            flag = "  ← 可重试" if cat[c][1] == "是" else ""
            print(f"    {c:34s} HTTP {cat[c][0]}{flag}")
    else:
        print("C13a PASS")

    if retry_missing:
        fails += 1
        print(f"\nC13b FAIL  可重试错误缺文案 {len(retry_missing)} 个: {', '.join(retry_missing)}")
    else:
        print("C13b PASS")

    if orphan:
        fails += 1
        print(f"\nC13c FAIL  孤儿文案 {len(orphan)} 个: {', '.join(orphan)}")
    else:
        print("C13c PASS")

    print(f"\n结论: {'FAIL' if fails else 'PASS'} ({fails} 项不过)")
    return 1 if fails else 0


if __name__ == "__main__":
    sys.exit(main())
