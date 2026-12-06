#!/usr/bin/env node
/**
 * Real-runtime browser smoke for the delivered WebUI.
 *
 * Requires a running ACP Prod server and the built SPA:
 *
 *   ACP_PROD_BASE_URL=http://127.0.0.1:19090 \
 *   ACP_PROD_TOKEN=smoke-token \
 *   ACP_PROD_AGENT_KEY=fake \
 *   node tools/runtime-smoke.mjs
 *
 * It serves dist/ and proxies /v1 to the runtime on the same origin (the
 * required deployment topology), then drives Chrome to prove:
 *   connect → session → existing turn → send turn → SSE lifecycle.
 * Persisted assistant output is a required assertion; no synthetic text is used.
 */
import http from "node:http";
import { createReadStream, existsSync, statSync } from "node:fs";
import { mkdir, writeFile } from "node:fs/promises";
import path from "node:path";
import { chromium } from "@playwright/test";

const baseUrl = process.env.ACP_PROD_BASE_URL;
const token = process.env.ACP_PROD_TOKEN;
const agentKey = process.env.ACP_PROD_AGENT_KEY || "fake";
const staticDir = path.resolve(process.env.WEBUI_STATIC_DIR || "dist");
const port = Number(process.env.SMOKE_PORT || 4174);

if (!baseUrl || !token) {
  console.error("ACP_PROD_BASE_URL and ACP_PROD_TOKEN are required");
  process.exit(2);
}
if (!existsSync(path.join(staticDir, "index.html"))) {
  console.error(`missing built SPA at ${staticDir}; run npm run build first`);
  process.exit(2);
}

const steps = [];
const target = new URL(baseUrl);

function api(pathname, init = {}) {
  return fetch(`${baseUrl}${pathname}`, {
    ...init,
    headers: {
      Authorization: `Bearer ${token}`,
      "Content-Type": "application/json",
      ...(init.headers ?? {}),
    },
  });
}

async function createSession() {
  const response = await api("/v1/sessions", {
    method: "POST",
    headers: { "Idempotency-Key": `smoke-session-${Date.now()}` },
    body: JSON.stringify({ agent: agentKey, name: "Browser Smoke", supervision_enabled: false }),
  });
  if (!response.ok) throw new Error(`create session: HTTP ${response.status} ${await response.text()}`);
  const body = await response.json();
  // The live runtime ignores name on create (G-18); set it explicitly.
  await api(`/v1/sessions/${body.session_id}`, {
    method: "PATCH",
    body: JSON.stringify({ name: "Browser Smoke" }),
  });
  return body.session_id;
}

async function createTurn(sessionId, text) {
  const response = await api(`/v1/sessions/${sessionId}/turns`, {
    method: "POST",
    headers: { "Idempotency-Key": `smoke-turn-${Date.now()}` },
    body: JSON.stringify({ text }),
  });
  if (!response.ok) throw new Error(`create turn: HTTP ${response.status} ${await response.text()}`);
  return (await response.json()).turn_id;
}

async function waitTurn(sessionId, turnId) {
  for (let i = 0; i < 60; i += 1) {
    const response = await api(`/v1/turns/${turnId}`);
    if (response.ok) {
      const turn = await response.json();
      if (["succeeded", "failed", "cancelled"].includes(turn.status)) return turn;
    }
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
  throw new Error(`turn ${turnId} did not reach a terminal state`);
}

function proxyServer() {
  return http.createServer((req, res) => {
    const url = new URL(req.url ?? "/", `http://${req.headers.host}`);
    if (url.pathname.startsWith("/v1/")) {
      const proxy = http.request(
        {
          hostname: target.hostname,
          port: target.port,
          path: `${url.pathname}${url.search}`,
          method: req.method,
          headers: req.headers,
        },
        (upstream) => {
          res.writeHead(upstream.statusCode ?? 502, upstream.headers);
          upstream.pipe(res);
        },
      );
      proxy.on("error", (error) => {
        res.writeHead(502, { "content-type": "text/plain" });
        res.end(String(error));
      });
      res.on("close", () => proxy.destroy());
      req.pipe(proxy);
      return;
    }
    let filePath = path.join(staticDir, url.pathname === "/" ? "index.html" : url.pathname);
    if (!filePath.startsWith(staticDir)) {
      res.writeHead(403);
      res.end();
      return;
    }
    if (!existsSync(filePath) || statSync(filePath).isDirectory()) {
      filePath = path.join(staticDir, "index.html");
    }
    const ext = path.extname(filePath);
    const types = {
      ".html": "text/html; charset=utf-8",
      ".js": "text/javascript; charset=utf-8",
      ".css": "text/css; charset=utf-8",
      ".map": "application/json",
      ".svg": "image/svg+xml",
      ".png": "image/png",
      ".ico": "image/x-icon",
    };
    res.writeHead(200, { "content-type": types[ext] ?? "application/octet-stream" });
    createReadStream(filePath).pipe(res);
  });
}

async function step(name, fn) {
  const started = Date.now();
  console.log(`RUN  ${name}`);
  await fn();
  steps.push({ name, result: "pass", duration_ms: Date.now() - started });
  console.log(`PASS ${name}`);
}

async function main() {
  const sessionId = await createSession();
  const turnId = await createTurn(sessionId, "smoke hello");
  const turn = await waitTurn(sessionId, turnId);
  if (turn.status !== "succeeded") throw new Error(`existing turn status ${turn.status}`);

  const server = proxyServer();
  await new Promise((resolve) => server.listen(port, "127.0.0.1", resolve));
  const browser = await chromium.launch({ channel: "chrome", headless: true });
  const page = await browser.newPage();
  page.setDefaultTimeout(15_000);
  try {
    await step("FR-UI-CONN1 FR-UI-CONN2 connect with Bearer token", async () => {
      await page.goto(`http://127.0.0.1:${port}/`);
      await page.locator('[data-testid="token"]').fill(token);
      await page.getByRole("checkbox").check();
      await page.locator('[data-testid="connect-submit"]').click();
      await page.getByRole("heading", { name: "总览", level: 1 }).waitFor({ timeout: 15_000 });
      const stored = await page.evaluate(() => localStorage.getItem("acpweb.token"));
      if (stored !== null) throw new Error("token leaked to localStorage");
    });

    await step("FR-UI-SESS6 FR-UI-TURN9 open session and show existing turn with persisted output", async () => {
      await page.goto(`http://127.0.0.1:${port}/sessions/${sessionId}`);
      await page.getByRole("heading", { name: "Browser Smoke", level: 2 }).waitFor({ timeout: 15_000 });
      await page.getByText("fake reply", { exact: false }).first().waitFor({ timeout: 15_000 });
    });

    await step("FR-UI-TURN1 FR-UI-TURN2 FR-UI-RT1 send a turn and observe SSE lifecycle against the real runtime", async () => {
      await page.getByTestId("composer").fill("browser smoke turn");
      await page.getByTestId("send").click();
      const turnBlock = page.locator(".turn", { hasText: "browser smoke turn" });
      await turnBlock.getByText("已结束").waitFor({ timeout: 20_000 });
      // The fake agent's script is consumed by the existing turn above, so the
      // second turn legitimately has no assistant text. Assert lifecycle and
      // unique ids only; do not require or synthesize output.
      const ids = await page.locator(".turn code").allTextContents();
      if (new Set(ids).size !== ids.length) {
        throw new Error(`duplicate turn blocks rendered: ${JSON.stringify(ids)}`);
      }
    });

    const result = {
      ok: true,
      runtime: baseUrl,
      session_id: sessionId,
      existing_turn: { id: turnId, status: turn.status, stop_reason: turn.stop_reason ?? null },
      steps,
      finished_at: new Date().toISOString(),
    };
    await mkdir("acceptance", { recursive: true });
    await writeFile("acceptance/runtime-smoke.json", `${JSON.stringify(result, null, 2)}\n`);
    console.log(JSON.stringify(result, null, 2));
  } finally {
    await page.close();
    await browser.close();
    server.closeAllConnections?.();
    await new Promise((resolve) => server.close(resolve));
    await api(`/v1/sessions/${sessionId}`, { method: "DELETE" }).catch(() => undefined);
  }
}

main().catch(async (error) => {
  const result = {
    ok: false,
    runtime: baseUrl,
    error: error instanceof Error ? error.message : String(error),
    steps,
    finished_at: new Date().toISOString(),
  };
  await mkdir("acceptance", { recursive: true });
  await writeFile("acceptance/runtime-smoke.json", `${JSON.stringify(result, null, 2)}\n`);
  console.error(result);
  process.exit(1);
});
