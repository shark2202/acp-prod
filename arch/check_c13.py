#!/usr/bin/env python3
"""C13 消费方闭合 + 可重试动作词（强化版）

原有三条判据：C13a 覆盖率 / C13b 可重试覆盖 / C13c 孤儿文案。
本版新增：
  C13d  可重试=是 且已有文案的 code，文案必须含可执行动作词，否则 FAIL

两处 fail-open 修掉：
  1) 目录或文案表缺失，原来是 "SKIP" + exit 0（删掉文件即变绿），改为 FAIL + exit 1。
  2) 文案表原来只取 key 的 set，本版保留 value，否则 C13d 无从判定。

C13d 只判「有文案」的可重试 code。缺文案的由 C13b 负责，
两条判据失败集不相交，不重复计数。

用法:
  python3 check_c13.py                # 主检
  python3 check_c13.py --selftest     # 变异自检，全部必须按预期变红
  python3 check_c13.py --errors P     # 指向副本，用于负向对照
退出码: 0 全过 / 1 有缺口 / 2 自检失败
"""
import argparse
import pathlib
import re
import shutil
import sys
import tempfile

ROOT = pathlib.Path(__file__).resolve().parent.parent
DEFAULT_CATALOG = ROOT / "contracts" / "error-catalog.md"
DEFAULT_ERRORS = ROOT / "webui" / "src" / "lib" / "errors.ts"

# 可执行动作词。判据是词法层面的最低要求：用户读完得知道下一步干什么。
ACTION_WORDS = ("重试", "稍后", "刷新", "重新")

# 前端自行合成的 code（后端不会返回），允许不在目录内。
FRONTEND_SYNTHETIC = {"network_error"}

ROW_RE = re.compile(r"^\| `([a-z_]+)` \| (\d{3}) \| ([^|]+) \|", re.M)
TITLE_RE = re.compile(r"^\s+([a-z_]+):\s*[\"']([^\"']*)[\"']", re.M)


def load_catalog(p):
    """code -> (http, 可重试)"""
    return {c: (h, r.strip()) for c, h, r in ROW_RE.findall(p.read_text(encoding="utf-8"))}


def load_titles(p):
    """code -> 文案"""
    return dict(TITLE_RE.findall(p.read_text(encoding="utf-8")))


def evaluate(cat, titles):
    missing = sorted(set(cat) - set(titles))
    orphan = sorted(set(titles) - set(cat) - FRONTEND_SYNTHETIC)
    retry_missing = [c for c in missing if cat[c][1] == "是"]
    retry_covered = [c for c in sorted(cat) if cat[c][1] == "是" and c in titles]
    wordless = [c for c in retry_covered if not any(w in titles[c] for w in ACTION_WORDS)]
    return {
        "missing": missing,
        "orphan": orphan,
        "retry_missing": retry_missing,
        "retry_covered": retry_covered,
        "wordless": wordless,
    }


def report(cat, titles, res):
    fails = 0
    print(f"目录 code 数 {len(cat)}，前端文案数 {len(titles)}")

    if res["missing"]:
        fails += 1
        print(f"\nC13a FAIL  缺文案 {len(res['missing'])} 个（会显示原始英文码）:")
        for c in res["missing"]:
            flag = "  ← 可重试" if cat[c][1] == "是" else ""
            print(f"    {c:34s} HTTP {cat[c][0]}{flag}")
    else:
        print("C13a PASS")

    if res["retry_missing"]:
        fails += 1
        print(f"\nC13b FAIL  可重试错误缺文案 {len(res['retry_missing'])} 个: "
              f"{', '.join(res['retry_missing'])}")
    else:
        print("C13b PASS")

    if res["orphan"]:
        fails += 1
        print(f"\nC13c FAIL  孤儿文案 {len(res['orphan'])} 个: {', '.join(res['orphan'])}")
    else:
        print("C13c PASS")

    if res["wordless"]:
        fails += 1
        print(f"\nC13d FAIL  可重试但文案不含动作词 {len(res['wordless'])} 个"
              f"（用户读到一句没有下一步的话）:")
        for c in res["wordless"]:
            print(f"    {c:34s} 「{titles[c]}」")
    else:
        print("C13d PASS")

    print(f"\n结论: {'FAIL' if fails else 'PASS'} ({fails} 项不过)")
    return fails


def selftest():
    """变异自检：每个用例都必须按预期变红或不变红。"""
    d = pathlib.Path(tempfile.mkdtemp(prefix="c13st-"))
    ok = True

    def fake_catalog(rows):
        body = "| code | HTTP | 可重试 | 含义 |\n| --- | --- | --- | --- |\n"
        for code, http, retry in rows:
            body += f"| `{code}` | {http} | {retry} | x |\n"
        return body

    def fake_errors(pairs):
        body = "const TITLES: Record<string, string> = {\n"
        for k, v in pairs:
            body += f'  {k}: "{v}",\n'
        body += "};\n"
        return body

    rows = [("r_ok", "429", "是"), ("r_bad", "503", "是"),
            ("r_miss", "504", "是"), ("n_bad", "409", "否")]
    (d / "cat.md").write_text(fake_catalog(rows), encoding="utf-8")
    (d / "err.ts").write_text(fake_errors([
        ("r_ok", "请稍后重试"),      # 动作词齐全 -> 必须过
        ("r_bad", "服务暂不可用"),    # 可重试但无动作词 -> C13d 必须抓
        ("n_bad", "服务暂不可用"),    # 不可重试 -> 必须不被 C13d 抓
    ]), encoding="utf-8")

    cat = load_catalog(d / "cat.md")
    titles = load_titles(d / "err.ts")
    res = evaluate(cat, titles)

    cases = [
        ("C13b 抓缺文案", res["retry_missing"] == ["r_miss"], f"实际 {res['retry_missing']}"),
        ("C13d 抓无动作词", res["wordless"] == ["r_bad"], f"实际 {res['wordless']}"),
        ("有动作词的不误报", "r_ok" not in res["wordless"], "r_ok 被误报"),
        ("不可重试的不误报", "n_bad" not in res["wordless"], "n_bad 被误报"),
    ]

    # 反向变异：给 r_bad 补上动作词后，C13d 必须变绿（证明判据灵敏度两端都在）
    (d / "err2.ts").write_text(fake_errors([
        ("r_ok", "请稍后重试"), ("r_bad", "服务暂不可用，请稍后重试"),
    ]), encoding="utf-8")
    res2 = evaluate(cat, load_titles(d / "err2.ts"))
    cases.append(("补动作词后转绿", res2["wordless"] == [], f"实际 {res2['wordless']}"))

    # fail-closed：文件不存在必须 exit 1，不能 SKIP 0
    missing_rc = main(["--catalog", str(d / "nope.md"), "--errors", str(d / "err.ts")], quiet=True)
    cases.append(("缺目录 fail-closed", missing_rc == 1, f"实际 exit {missing_rc}"))

    for name, cond, detail in cases:
        print(f"  {'PASS' if cond else 'FAIL'}  {name}" + ("" if cond else f"  ({detail})"))
        ok = ok and cond

    shutil.rmtree(d, ignore_errors=True)
    print(f"\n自检: {'PASS' if ok else 'FAIL'}")
    return 0 if ok else 2


def main(argv=None, quiet=False):
    ap = argparse.ArgumentParser()
    ap.add_argument("--catalog", default=str(DEFAULT_CATALOG))
    ap.add_argument("--errors", default=str(DEFAULT_ERRORS))
    ap.add_argument("--selftest", action="store_true")
    a = ap.parse_args(argv)

    if a.selftest:
        return selftest()

    cat_p, err_p = pathlib.Path(a.catalog), pathlib.Path(a.errors)
    # fail-closed：缺文件是缺口，不是跳过
    for p in (cat_p, err_p):
        if not p.exists():
            if not quiet:
                print(f"C13 FAIL(fail-closed): 找不到 {p}")
            return 1

    fails = report(load_catalog(cat_p), load_titles(err_p),
                   evaluate(load_catalog(cat_p), load_titles(err_p)))
    return 1 if fails else 0


if __name__ == "__main__":
    sys.exit(main())
