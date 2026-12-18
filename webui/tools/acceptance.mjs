#!/usr/bin/env node
/**
 * WebUI acceptance runner.
 *
 * Runs the reproducible gates, maps test titles to requirement IDs, and writes
 * acceptance/reports/latest.json + latest.html (plus a timestamped pair).
 * Exit code is non-zero when any gate fails or a P0 FR is failed/blocked.
 *
 * Optional real-runtime smoke:
 *   ACP_PROD_BASE_URL=http://127.0.0.1:19090 ACP_PROD_TOKEN=... npm run acceptance
 */
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { readFile, writeFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { gzipSync } from "node:zlib";

const BUNDLE = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const REPO = path.resolve(BUNDLE, "..");
const REPORTS = path.join(BUNDLE, "acceptance", "reports");
const LOGS = path.join(BUNDLE, "acceptance", "logs");
const FR_RE = /\b(FR-UI-[A-Z0-9]+[0-9]+)\b/g;
const NFR_RE = /\b(NFR-UI-[A-Z0-9]+[0-9]+)\b/g;

const commands = [];

function run(name, command, options = {}) {
  const started = Date.now();
  const result = spawnSync(command, {
    shell: true,
    cwd: options.cwd ?? BUNDLE,
    encoding: "utf8",
    env: process.env,
    maxBuffer: 32 * 1024 * 1024,
  });
  const duration = Date.now() - started;
  const log = `$ ${command}\n\n${result.stdout ?? ""}${result.stderr ?? ""}`;
  const entry = {
    name,
    command,
    cwd: options.cwd ?? BUNDLE,
    exit_code: result.status ?? 1,
    duration_ms: duration,
    ok: result.status === 0,
    log: path.join("acceptance", "logs", `${name}.log`),
  };
  commands.push(entry);
  ensureDir(LOGS);
  writeFileSync(path.join(LOGS, `${name}.log`), log);
  console.log(`${entry.ok ? "PASS" : "FAIL"} ${name} (${duration}ms)`);
  return entry;
}

function ensureDir(dir) {
  mkdirSync(dir, { recursive: true });
}

async function main() {
  ensureDir(REPORTS);
  ensureDir(LOGS);

  const hasUv = spawnSync("uv", ["--version"], { encoding: "utf8" }).status === 0;
  const design = run(
    "design",
    hasUv
      ? "uv run --no-project webui/tools/check_design.py"
      : "python3 webui/tools/check_design.py",
    { cwd: REPO },
  );
  const typecheck = run("typecheck", "npm run typecheck");
  ensureDir(path.join(BUNDLE, "acceptance"));
  const unit = run("unit", "npx vitest run --reporter=json --outputFile=acceptance/vitest.json");
  const build = run("build", "npm run build");
  const bundle = run("bundle", "node tools/check_bundle.mjs");
  const e2e = run("e2e", "npx playwright test");

  let runtime = null;
  if (process.env.ACP_PROD_BASE_URL && process.env.ACP_PROD_TOKEN) {
    runtime = run("runtime-smoke", "node tools/runtime-smoke.mjs");
  }

  const version = await readJson(path.join(BUNDLE, "package.json")).then((pkg) => pkg.version).catch(() => "unknown");
  const commit = spawnSync("git", ["rev-parse", "--short", "HEAD"], { cwd: REPO, encoding: "utf8" }).stdout?.trim() ?? "";
  const dirty = (spawnSync("git", ["status", "--porcelain"], { cwd: REPO, encoding: "utf8" }).stdout ?? "").trim().length > 0;

  const tests = [];
  const vitest = await readJson(path.join(BUNDLE, "acceptance", "vitest.json")).catch(() => null);
  for (const file of vitest?.testResults ?? []) {
    for (const assertion of file.assertionResults ?? []) {
      tests.push({
        source: "vitest",
        title: assertion.fullName ?? assertion.title ?? "",
        status: assertion.status === "passed" ? "passed" : assertion.status === "failed" ? "failed" : "skipped",
        duration_ms: assertion.duration ?? 0,
      });
    }
  }
  const playwright = await readJson(path.join(BUNDLE, "acceptance", "playwright.json")).catch(() => null);
  collectPlaywright(playwright?.suites ?? [], tests);
  const smoke = await readJson(path.join(BUNDLE, "acceptance", "runtime-smoke.json")).catch(() => null);
  if (smoke) {
    for (const step of smoke.steps ?? []) {
      tests.push({ source: "runtime", title: step.name, status: step.result === "pass" ? "passed" : "failed", duration_ms: step.duration_ms ?? 0 });
    }
    if (!smoke.ok) {
      tests.push({ source: "runtime", title: "FR-UI-CONN1 FR-UI-SESS6 FR-UI-TURN1 runtime smoke", status: "failed", duration_ms: 0 });
    }
  }

  const outcomes = new Map();
  for (const test of tests) {
    for (const id of test.title.match(FR_RE) ?? []) pushOutcome(outcomes, id, test);
    for (const id of test.title.match(NFR_RE) ?? []) pushOutcome(outcomes, id, test);
  }

  const requirements = await readFile(path.join(BUNDLE, "docs", "02-requirements.md"), "utf8");
  const frs = parseFrRows(requirements).map((row) => {
    const outcome = outcomes.get(row.id);
    let status = outcome?.failed ? "fail" : outcome?.passed ? "pass" : row.priority === "P1" ? "deferred" : "blocked";
    return {
      ...row,
      status,
      tests: outcome?.titles ?? [],
      note:
        status === "deferred"
          ? "v1.1（P1）不在本次 v1.0 交付范围"
          : status === "blocked"
            ? "P0 未找到自动化证据"
            : undefined,
    };
  });

  const nfrs = parseNfrRows(requirements).map((row) => {
    const outcome = outcomes.get(row.id);
    let status = outcome?.failed ? "fail" : outcome?.passed ? "pass" : "blocked";
    let note = status === "blocked" ? "未找到自动化证据" : undefined;
    if (row.id === "NFR-UI-PERF1") {
      const size = gzipAssetSize(BUNDLE);
      status = size > 0 && size <= 350 * 1024 ? "pass" : "fail";
      note = `首屏/全部 JS gzip ${(size / 1024).toFixed(1)} KiB（上限 350 KiB）`;
    }
    if (row.id === "NFR-UI-TEST1") {
      status = unit.ok && e2e.ok ? "pass" : "fail";
      note = `unit exit=${unit.exit_code}, e2e exit=${e2e.exit_code}`;
    }
    if (row.id === "NFR-UI-MAINT1") {
      status = typecheck.ok && build.ok ? "pass" : "fail";
      note = `typecheck exit=${typecheck.exit_code}, build exit=${build.exit_code}`;
    }
    if (row.id === "NFR-UI-A11Y1") note = "未运行 axe/WCAG 独立检查（依赖不可用）；键盘/焦点/aria 已实现但未独立验收";
    if (row.id === "NFR-UI-PERF2") note = "未测量 1k 消息/10k 事件下的长任务与内存";
    if (row.id === "NFR-UI-COMPAT1") note = "仅在 Chrome 上执行 E2E；Firefox/Safari/Edge 未验证";
    if (row.id === "NFR-UI-I18N1") note = outcome?.passed ? "zh-CN 默认，en-US 可切换并持久化（E2E 覆盖）" : undefined;
    return { ...row, status, tests: outcome?.titles ?? [], note };
  });

  const summary = {
    p0: count(frs.filter((row) => row.priority === "P0")),
    p1: count(frs.filter((row) => row.priority === "P1")),
    nfr: count(nfrs),
    tests: {
      total: tests.length,
      passed: tests.filter((test) => test.status === "passed").length,
      failed: tests.filter((test) => test.status === "failed").length,
    },
    commands: commands.map(({ name, exit_code, duration_ms }) => ({ name, exit_code, duration_ms })),
    runtime_smoke: runtime ? runtime.ok : null,
  };

  const failures = [];
  for (const entry of commands) if (!entry.ok) failures.push(`command ${entry.name} exited ${entry.exit_code}`);
  for (const row of frs) if (row.priority === "P0" && (row.status === "fail" || row.status === "blocked")) failures.push(`${row.id} ${row.status}`);
  for (const row of nfrs) if (row.status === "fail") failures.push(`${row.id} fail`);

  const report = {
    generated_at: new Date().toISOString(),
    version,
    commit,
    worktree_dirty: dirty,
    runtime: process.env.ACP_PROD_BASE_URL || null,
    summary,
    commands,
    frs,
    nfrs,
    exceptions: nfrs.filter((row) => row.status === "blocked"),
    failures,
    tests,
  };

  const stamp = new Date().toISOString().replace(/[:.]/g, "-");
  await writeFile(path.join(REPORTS, `acceptance-${stamp}.json`), `${JSON.stringify(report, null, 2)}\n`);
  await writeFile(path.join(REPORTS, "latest.json"), `${JSON.stringify(report, null, 2)}\n`);
  const html = renderHtml(report);
  await writeFile(path.join(REPORTS, `acceptance-${stamp}.html`), html);
  await writeFile(path.join(REPORTS, "latest.html"), html);

  console.log(`\nFR P0: ${summary.p0.pass} pass / ${summary.p0.fail} fail / ${summary.p0.blocked} blocked`);
  console.log(`FR P1: ${summary.p1.pass} pass / ${summary.p1.fail} fail / ${summary.p1.deferred} deferred`);
  console.log(`NFR:   ${summary.nfr.pass} pass / ${summary.nfr.fail} fail / ${summary.nfr.blocked} blocked`);
  console.log(`Tests: ${summary.tests.passed}/${summary.tests.total} passed`);
  console.log(`Report: ${path.join(REPORTS, "latest.html")}`);
  if (failures.length) {
    console.error(`\nFAILURES:\n- ${failures.join("\n- ")}`);
    process.exit(1);
  }
  console.log("\nACCEPTANCE: PASS (P0)");
}

function pushOutcome(map, id, test) {
  const current = map.get(id) ?? { passed: false, failed: false, titles: [] };
  if (test.status === "passed") current.passed = true;
  if (test.status === "failed") current.failed = true;
  current.titles.push(test.title);
  map.set(id, current);
}

function count(rows) {
  return {
    pass: rows.filter((row) => row.status === "pass").length,
    fail: rows.filter((row) => row.status === "fail").length,
    blocked: rows.filter((row) => row.status === "blocked").length,
    deferred: rows.filter((row) => row.status === "deferred").length,
  };
}

function collectPlaywright(suites, out) {
  for (const suite of suites) {
    for (const spec of suite.specs ?? []) {
      const results = spec.tests?.flatMap((test) => test.results ?? []) ?? [];
      const failed = results.some((result) => result.status === "failed" || result.status === "timedOut");
      const passed = results.length > 0 && !failed;
      out.push({
        source: "playwright",
        title: spec.title,
        status: failed ? "failed" : passed ? "passed" : "skipped",
        duration_ms: results.reduce((sum, result) => sum + (result.duration ?? 0), 0),
      });
    }
    collectPlaywright(suite.suites ?? [], out);
  }
}

function parseFrRows(text) {
  const rows = [];
  for (const line of text.split(/\r?\n/)) {
    if (!line.startsWith("| FR-UI-")) continue;
    const cols = line.trim().replace(/^\|/, "").replace(/\|$/, "").split("|").map((col) => col.trim());
    if (cols.length < 5) continue;
    rows.push({ id: cols[0], text: cols[1], priority: cols[2], milestone: cols[3], criteria: cols[4] });
  }
  return rows;
}

function parseNfrRows(text) {
  const rows = [];
  for (const line of text.split(/\r?\n/)) {
    if (!line.startsWith("| NFR-UI-")) continue;
    const cols = line.trim().replace(/^\|/, "").replace(/\|$/, "").split("|").map((col) => col.trim());
    if (cols.length < 3) continue;
    rows.push({ id: cols[0], text: cols[1], criteria: cols[2] });
  }
  return rows;
}

async function readJson(file) {
  return JSON.parse(await readFile(file, "utf8"));
}

function gzipAssetSize(bundle) {
  const html = safeRead(path.join(bundle, "dist", "index.html"))?.toString("utf8");
  if (!html) return 0;
  const refs = [...html.matchAll(/(?:src|href)="([^"]+\.js)"/g)].map((match) => match[1]);
  let total = 0;
  for (const ref of new Set(refs)) {
    const buffer = safeRead(path.join(bundle, "dist", ref.replace(/^\//, "")));
    if (buffer) total += gzipSync(buffer).length;
  }
  return total;
}

function safeReaddir(dir) {
  try {
    return readdirSync(dir);
  } catch {
    return [];
  }
}

function safeRead(file) {
  try {
    return readFileSync(file);
  } catch {
    return null;
  }
}

function escapeHtml(value) {
  return String(value ?? "")
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");
}

function statusBadge(status) {
  return `<span class="badge ${status}">${status}</span>`;
}

function renderHtml(report) {
  const s = report.summary;
  const frRows = report.frs
    .map(
      (row) => `<tr>
        <td><code>${escapeHtml(row.id)}</code></td>
        <td>${escapeHtml(row.text)}</td>
        <td>${escapeHtml(row.priority)}</td>
        <td>${escapeHtml(row.milestone)}</td>
        <td>${statusBadge(row.status)}</td>
        <td>${row.tests.length ? `<span class="meta">${escapeHtml(row.tests.slice(0, 2).join(" · "))}</span>` : `<span class="meta">${escapeHtml(row.note ?? "—")}</span>`}</td>
      </tr>`,
    )
    .join("");
  const nfrRows = report.nfrs
    .map(
      (row) => `<tr>
        <td><code>${escapeHtml(row.id)}</code></td>
        <td>${escapeHtml(row.text)}</td>
        <td>${statusBadge(row.status)}</td>
        <td>${escapeHtml(row.note ?? (row.tests[0] ?? "—"))}</td>
      </tr>`,
    )
    .join("");
  const commandRows = report.commands
    .map(
      (cmd) => `<tr>
        <td>${escapeHtml(cmd.name)}</td>
        <td><code>${escapeHtml(cmd.command)}</code></td>
        <td class="${cmd.ok ? "ok" : "bad"}">${cmd.exit_code}</td>
        <td>${cmd.duration_ms}ms</td>
        <td><a href="../${escapeHtml(cmd.log)}">log</a></td>
      </tr>`,
    )
    .join("");
  const exceptionRows = report.exceptions.length
    ? report.exceptions
        .map((row) => `<li><code>${escapeHtml(row.id)}</code> — ${escapeHtml(row.note)}</li>`)
        .join("")
    : "<li>无</li>";

  return `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<title>ACP Prod WebUI Acceptance</title>
<style>
  :root { --bg:#f7f8fa; --surface:#fff; --text:#1c1f24; --muted:#5b6472; --border:#d9dee6;
    --pass:#15803d; --fail:#b91c1c; --blocked:#b45309; --deferred:#5b6472; --accent:#2563eb; }
  * { box-sizing:border-box; }
  body { margin:0; background:var(--bg); color:var(--text);
    font:14px/1.55 -apple-system,BlinkMacSystemFont,"Segoe UI","Noto Sans SC",sans-serif; }
  main { max-width:1200px; margin:0 auto; padding:32px 20px 60px; }
  h1 { margin:0 0 4px; font-size:26px; }
  h2 { margin:28px 0 10px; font-size:18px; }
  .meta { color:var(--muted); font-size:12px; }
  .cards { display:grid; grid-template-columns:repeat(auto-fit,minmax(160px,1fr)); gap:12px; margin:20px 0; }
  .card { background:var(--surface); border:1px solid var(--border); border-radius:10px; padding:14px; }
  .card strong { display:block; font-size:24px; }
  table { width:100%; border-collapse:collapse; background:var(--surface); border:1px solid var(--border); border-radius:10px; overflow:hidden; }
  th,td { text-align:left; padding:8px 10px; border-bottom:1px solid var(--border); vertical-align:top; font-size:13px; }
  th { background:#f0f2f5; color:var(--muted); font-size:12px; }
  tr:last-child td { border-bottom:0; }
  code { font-family:ui-monospace,SFMono-Regular,Menlo,monospace; font-size:12px; }
  .badge { display:inline-block; padding:1px 8px; border-radius:999px; font-size:11px; font-weight:700; color:#fff; }
  .badge.pass { background:var(--pass); } .badge.fail { background:var(--fail); }
  .badge.blocked { background:var(--blocked); } .badge.deferred { background:var(--deferred); }
  .ok { color:var(--pass); font-weight:700; } .bad { color:var(--fail); font-weight:700; }
  .banner { padding:12px 14px; border-radius:10px; border:1px solid var(--border); background:var(--surface); }
  .banner.pass { border-color:color-mix(in srgb,var(--pass) 40%,var(--border)); background:color-mix(in srgb,var(--pass) 7%,var(--surface)); }
  .banner.fail { border-color:color-mix(in srgb,var(--fail) 40%,var(--border)); background:color-mix(in srgb,var(--fail) 7%,var(--surface)); }
  ul { margin:6px 0; padding-left:20px; }
</style>
</head>
<body>
<main>
  <h1>ACP Prod WebUI · 验收报告</h1>
  <p class="meta">版本 v${escapeHtml(report.version)} · commit ${escapeHtml(report.commit)}${report.worktree_dirty ? "（工作区未提交）" : ""} · ${escapeHtml(report.generated_at)}
    ${report.runtime ? `· 真实运行时 ${escapeHtml(report.runtime)}` : "· 未运行真实运行时冒烟"}</p>

  <div class="banner ${report.failures.length ? "fail" : "pass"}">
    <strong>${report.failures.length ? "验收未通过" : "P0 验收通过（NFR 例外见下）"}</strong>
    <div class="meta">失败项：${report.failures.length ? escapeHtml(report.failures.join("；")) : "无"}</div>
  </div>

  <div class="cards">
    <div class="card"><span class="meta">FR P0</span><strong>${s.p0.pass}/${s.p0.pass + s.p0.fail + s.p0.blocked}</strong><span class="meta">fail ${s.p0.fail} · blocked ${s.p0.blocked}</span></div>
    <div class="card"><span class="meta">FR P1</span><strong>${s.p1.deferred}</strong><span class="meta">deferred（v1.1）</span></div>
    <div class="card"><span class="meta">NFR</span><strong>${s.nfr.pass}/${s.nfr.pass + s.nfr.fail + s.nfr.blocked}</strong><span class="meta">blocked ${s.nfr.blocked}</span></div>
    <div class="card"><span class="meta">Tests</span><strong>${s.tests.passed}/${s.tests.total}</strong><span class="meta">failed ${s.tests.failed}</span></div>
  </div>

  <h2>命令与证据</h2>
  <table><thead><tr><th>门</th><th>命令</th><th>退出码</th><th>耗时</th><th>日志</th></tr></thead><tbody>${commandRows}</tbody></table>

  <h2>NFR 例外</h2>
  <div class="banner"><ul>${exceptionRows}</ul></div>

  <h2>功能需求（FR）</h2>
  <table><thead><tr><th>ID</th><th>需求</th><th>优先级</th><th>里程碑</th><th>结果</th><th>证据</th></tr></thead><tbody>${frRows}</tbody></table>

  <h2>非功能需求（NFR）</h2>
  <table><thead><tr><th>ID</th><th>需求</th><th>结果</th><th>说明</th></tr></thead><tbody>${nfrRows}</tbody></table>

  <h2>已知运行时缺口</h2>
  <p class="meta">G-01 流式事件未发布、G-02 transcript/输出持久化缺失、G-03 浏览器 WS 鉴权不可用、
    G-13 无 CORS、G-16 事件信封大写、G-17 events 无 JSON 历史、G-18 创建忽略 name。
    详见 webui/contracts/capability-gaps.md。</p>
</main>
</body>
</html>`;
}

main().catch((error) => {
  console.error(error);
  process.exit(1);
});
