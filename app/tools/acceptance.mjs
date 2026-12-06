#!/usr/bin/env node
/**
 * Integrated app acceptance: Go tests, build, embedded UI, same-origin API,
 * CLI passthrough, SSE, and a real Chrome smoke against the app binary.
 *
 *   node app/tools/acceptance.mjs
 *
 * Writes app/acceptance/reports/latest.json + latest.html.
 */
import { spawn, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync } from "node:fs";
import { mkdir, readFile, rm, writeFile } from "node:fs/promises";
import net from "node:net";
import path from "node:path";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const repo = path.resolve(here, "..", "..");
const appDir = path.join(repo, "app");
const binary = path.join(appDir, "dist", "app");
const tmp = path.join(appDir, "acceptance", "tmp");
const reports = path.join(appDir, "acceptance", "reports");
const checks = [];

function record(name, ok, detail = "") {
  checks.push({ name, ok, detail });
  console.log(`${ok ? "PASS" : "FAIL"} ${name}${detail ? ` — ${detail}` : ""}`);
  if (!ok) process.exitCode = 1;
}

function run(name, cmd, args, opts = {}) {
  const started = Date.now();
  const result = spawnSync(cmd, args, {
    cwd: opts.cwd ?? repo,
    encoding: "utf8",
    env: { ...process.env, ...(opts.env ?? {}) },
    maxBuffer: 32 * 1024 * 1024,
  });
  const duration = Date.now() - started;
  const ok = result.status === 0;
  record(name, ok, `${duration}ms${ok ? "" : `\n${(result.stdout ?? "") + (result.stderr ?? "")}`}`);
  return ok;
}

async function freePort() {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.once("error", reject);
    srv.listen(0, "127.0.0.1", () => {
      const address = srv.address();
      const port = typeof address === "object" && address ? address.port : 0;
      srv.close(() => resolve(port));
    });
  });
}

async function waitHealth(url, timeoutMs) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    try {
      const response = await fetch(url);
      if (response.ok) return true;
    } catch {
      // not ready
    }
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
  return false;
}

async function sseCheck(base, token, sessionId) {
  const controller = new AbortController();
  const response = await fetch(`${base}/v1/events?session_id=${sessionId}`, {
    headers: { Authorization: `Bearer ${token}`, Accept: "text/event-stream" },
    signal: controller.signal,
  });
  if (!response.ok || !response.body) throw new Error(`SSE HTTP ${response.status}`);
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let text = "";
  const turnResponse = await fetch(`${base}/v1/sessions/${sessionId}/turns`, {
    method: "POST",
    headers: {
      Authorization: `Bearer ${token}`,
      "Content-Type": "application/json",
      "Idempotency-Key": `app-accept-sse-${Date.now()}`,
    },
    body: JSON.stringify({ text: "sse acceptance" }),
  });
  if (!turnResponse.ok) throw new Error(`turn HTTP ${turnResponse.status}`);
  for (let i = 0; i < 50 && !text.includes("event: turn.completed"); i += 1) {
    const { value, done } = await reader.read();
    if (done) break;
    text += decoder.decode(value, { stream: true });
  }
  controller.abort();
  if (!text.includes("event: turn.queued")) throw new Error("missing turn.queued");
  if (!text.includes("event: turn.completed")) throw new Error("missing turn.completed");
  if (!text.includes('"Type":"turn.queued"')) throw new Error("SSE envelope is not the runtime's uppercase shape");
}

function renderHtml(report) {
  const rows = report.checks
    .map(
      (check) => `<tr><td>${check.ok ? "PASS" : "FAIL"}</td><td>${escapeHtml(check.name)}</td><td><code>${escapeHtml(check.detail)}</code></td></tr>`,
    )
    .join("");
  return `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>ACP Prod App Acceptance</title>
<style>
body{font:14px/1.55 -apple-system,BlinkMacSystemFont,"Segoe UI","Noto Sans SC",sans-serif;background:#f7f8fa;color:#1c1f24;margin:0}
main{max-width:1000px;margin:0 auto;padding:32px 20px}
h1{margin:0 0 6px}.meta{color:#5b6472;font-size:12px}
table{width:100%;border-collapse:collapse;background:#fff;border:1px solid #d9dee6;border-radius:10px;overflow:hidden;margin-top:16px}
th,td{text-align:left;padding:8px 10px;border-bottom:1px solid #d9dee6;vertical-align:top}
th{background:#f0f2f5;color:#5b6472;font-size:12px}tr:last-child td{border-bottom:0}
code{font-family:ui-monospace,Menlo,monospace;font-size:12px;white-space:pre-wrap;word-break:break-word}
.badge{display:inline-block;padding:8px 12px;border-radius:10px;font-weight:700;margin-top:12px}
.pass{background:#e8f5ec;color:#15803d}.fail{background:#fdeaea;color:#b91c1c}
</style></head><body><main>
<h1>ACP Prod 集成 App · 验收报告</h1>
<p class="meta">版本 ${escapeHtml(report.version)} · commit ${escapeHtml(report.commit)} · ${escapeHtml(report.generated_at)}</p>
<div class="badge ${report.ok ? "pass" : "fail"}">${report.ok ? "PASS" : "FAIL"} · ${report.checks.filter((c) => c.ok).length}/${report.checks.length} checks</div>
<table><thead><tr><th>结果</th><th>检查</th><th>证据</th></tr></thead><tbody>${rows}</tbody></table>
<p class="meta" style="margin-top:16px">Binary SHA-256: <code>${escapeHtml(report.sha256)}</code></p>
</main></body></html>`;
}

function escapeHtml(value) {
  return String(value ?? "")
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");
}

async function main() {
  await mkdir(reports, { recursive: true });
  await mkdir(tmp, { recursive: true });

  run("go test app/appserver/server", "go", [
    "test",
    "./app/...",
    "./internal/appserver/...",
    "./cmd/server/...",
  ]);
  run("build integrated app", "bash", ["scripts/build-app.sh"]);
  run("build fake agent", "go", ["build", "-o", path.join(tmp, "fake-agent"), "./cmd/fake-agent"]);

  const port = await freePort();
  const base = `http://127.0.0.1:${port}`;
  const token = "app-acceptance-token";
  const env = {
    ...process.env,
    ACP_PROD_TOKEN: token,
    ACP_PROD_LISTEN: `127.0.0.1:${port}`,
    ACP_PROD_DB: path.join(tmp, "app.db"),
    ACP_PROD_OBJECT_ROOT: path.join(tmp, "objects"),
    ACP_PROD_AGENT_KEY: "fake",
    ACP_PROD_AGENT_CMD: path.join(tmp, "fake-agent"),
    ACP_PROD_MCP_COMMAND: "",
    ACP_PROD_WORKSPACE: "ws_app",
    ACP_PROD_ENV: "env_app",
  };
  const logPath = path.join(tmp, "app.log");
  await rm(logPath, { force: true });
  // Every run must start from a clean SQLite file: a stale agent row would
  // shadow the boot agent and surface as a false 503.
  await rm(path.join(tmp, "app.db"), { force: true });
  await rm(path.join(tmp, "app.db-wal"), { force: true });
  await rm(path.join(tmp, "app.db-shm"), { force: true });
  await rm(path.join(tmp, "objects"), { recursive: true, force: true });
  const server = spawn(binary, ["serve"], { env, cwd: repo, stdio: ["ignore", "pipe", "pipe"] });
  let log = "";
  server.stdout.on("data", (chunk) => (log += chunk.toString()));
  server.stderr.on("data", (chunk) => (log += chunk.toString()));

  try {
    const ready = await waitHealth(`${base}/healthz`, 15_000);
    record("app serve healthz", ready, ready ? base : "timeout");
    if (!ready) throw new Error("app did not become ready");

    const index = await fetch(`${base}/`);
    const html = await index.text();
    record("embedded index", index.ok && html.includes("ACP Prod WebUI"), `HTTP ${index.status}`);
    record(
      "index security headers",
      (index.headers.get("content-security-policy") ?? "").includes("default-src 'self'") &&
        index.headers.get("cache-control") === "no-cache",
      "CSP + no-cache",
    );
    const asset = html.match(/\/assets\/index-[^"]+\.js/)?.[0];
    const assetResponse = asset ? await fetch(`${base}${asset}`) : null;
    record(
      "embedded asset",
      !!assetResponse?.ok && (assetResponse.headers.get("cache-control") ?? "").includes("immutable"),
      asset ?? "missing",
    );

    const who = await fetch(`${base}/v1/whoami`, { headers: { Authorization: `Bearer ${token}` } });
    const whoBody = await who.json();
    record("same-origin API auth", who.ok && whoBody.workspace_id === "ws_app", JSON.stringify(whoBody));
    const unauth = await fetch(`${base}/v1/whoami`);
    record("same-origin API rejects missing token", unauth.status === 401, `HTTP ${unauth.status}`);

    const cliEnv = { ACP_PROD_API_URL: base, ACP_PROD_TOKEN: token };
    const create = spawnSync(
      binary,
      ["sessions", "create", "--agent", "fake", "--name", "Integrated Acceptance"],
      { env: { ...process.env, ...cliEnv }, encoding: "utf8" },
    );
    let sessionId = "";
    try {
      sessionId = JSON.parse(create.stdout).session_id;
    } catch {
      sessionId = "";
    }
    record("CLI sessions create", create.status === 0 && !!sessionId, create.stdout.trim() || create.stderr.trim());
    if (sessionId) {
      await fetch(`${base}/v1/sessions/${sessionId}`, {
        method: "PATCH",
        headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/json" },
        body: JSON.stringify({ name: "Integrated Acceptance" }),
      });
      const snapshot = spawnSync(binary, ["sessions", "snapshot", "--id", sessionId], {
        env: { ...process.env, ...cliEnv },
        encoding: "utf8",
      });
      record("CLI sessions snapshot", snapshot.status === 0 && snapshot.stdout.includes(sessionId), snapshot.stdout.trim());
      try {
        await sseCheck(base, token, sessionId);
        record("SSE lifecycle", true, "turn.queued → turn.completed (uppercase envelope)");
      } catch (error) {
        record("SSE lifecycle", false, error instanceof Error ? error.message : String(error));
      }
    }

    const doctor = spawnSync(binary, ["doctor"], { encoding: "utf8" });
    record("app doctor", doctor.status === 0 && doctor.stdout.includes("ui embedded:   true"), doctor.stdout.trim());

    const browser = spawnSync(process.execPath, [path.join(appDir, "tools", "browser-smoke.mjs")], {
      cwd: repo,
      encoding: "utf8",
      env: { ...process.env, APP_BASE_URL: base, APP_TOKEN: token, APP_AGENT_KEY: "fake" },
      maxBuffer: 16 * 1024 * 1024,
    });
    record("browser smoke (Chrome)", browser.status === 0, (browser.stdout + browser.stderr).trim().slice(-2000));
  } finally {
    server.kill("SIGTERM");
    await new Promise((resolve) => {
      const timer = setTimeout(() => {
        server.kill("SIGKILL");
        resolve();
      }, 5000);
      server.once("exit", () => {
        clearTimeout(timer);
        resolve();
      });
    });
    await writeFile(logPath, log);
  }

  const version = JSON.parse(await readFile(path.join(repo, "webui", "package.json"), "utf8")).version ?? "1.0.0";
  const commit = spawnSync("git", ["rev-parse", "--short", "HEAD"], { cwd: repo, encoding: "utf8" }).stdout?.trim() ?? "";
  const sha256 = existsSync(binary)
    ? createHash("sha256").update(await readFile(binary)).digest("hex")
    : "";
  const report = {
    app: "acp-prod-app",
    version,
    commit,
    generated_at: new Date().toISOString(),
    ok: checks.every((check) => check.ok),
    sha256,
    checks,
  };
  const stamp = new Date().toISOString().replace(/[:.]/g, "-");
  const html = renderHtml(report);
  await writeFile(path.join(reports, `acceptance-${stamp}.json`), `${JSON.stringify(report, null, 2)}\n`);
  await writeFile(path.join(reports, "latest.json"), `${JSON.stringify(report, null, 2)}\n`);
  await writeFile(path.join(reports, `acceptance-${stamp}.html`), html);
  await writeFile(path.join(reports, "latest.html"), html);
  console.log(`\n${report.ok ? "APP ACCEPTANCE: PASS" : "APP ACCEPTANCE: FAIL"}`);
  console.log(`Report: ${path.join(reports, "latest.html")}`);
  if (!report.ok) process.exit(1);
}

main().catch((error) => {
  console.error(error);
  process.exit(1);
});
