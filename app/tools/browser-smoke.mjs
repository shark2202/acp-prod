#!/usr/bin/env node
/**
 * Browser smoke for the integrated app binary.
 *
 * Drives Chrome against the same-origin `app serve` surface:
 *   connect -> session -> real runtime turn -> SSE lifecycle -> persisted output.
 *
 * Requires APP_BASE_URL and APP_TOKEN (the running app's ACP_PROD_TOKEN).
 * Writes app/acceptance/browser-smoke.json.
 */
import { createRequire } from "node:module";
import { mkdir, writeFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const repo = path.resolve(here, "..", "..");
const require = createRequire(path.join(repo, "webui", "package.json"));
const { chromium } = require("@playwright/test");

const baseUrl = (process.env.APP_BASE_URL || "").replace(/\/+$/, "");
const token = process.env.APP_TOKEN || "";
const agentKey = process.env.APP_AGENT_KEY || "fake";
if (!baseUrl || !token) {
  console.error("APP_BASE_URL and APP_TOKEN are required");
  process.exit(2);
}

const steps = [];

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
    headers: { "Idempotency-Key": `app-browser-${Date.now()}` },
    body: JSON.stringify({ agent: agentKey, name: "Integrated Browser Smoke", supervision_enabled: false }),
  });
  if (!response.ok) throw new Error(`create session: HTTP ${response.status} ${await response.text()}`);
  const body = await response.json();
  await api(`/v1/sessions/${body.session_id}`, {
    method: "PATCH",
    body: JSON.stringify({ name: "Integrated Browser Smoke" }),
  });
  return body.session_id;
}

async function createTurn(sessionId, text) {
  const response = await api(`/v1/sessions/${sessionId}/turns`, {
    method: "POST",
    headers: { "Idempotency-Key": `app-browser-turn-${Date.now()}` },
    body: JSON.stringify({ text }),
  });
  if (!response.ok) throw new Error(`create turn: HTTP ${response.status} ${await response.text()}`);
  return (await response.json()).turn_id;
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
  const turnId = await createTurn(sessionId, "browser smoke turn");

  const browser = await chromium.launch({ channel: "chrome", headless: true });
  const page = await browser.newPage();
  page.setDefaultTimeout(15_000);
  try {
    await step("connect through the embedded UI", async () => {
      const response = await page.goto(`${baseUrl}/`);
      if (!response) throw new Error("no index response");
      const headers = response.headers();
      if (!headers["content-security-policy"]?.includes("default-src 'self'")) {
        throw new Error("missing CSP on index");
      }
      if (headers["cache-control"] !== "no-cache") {
        throw new Error(`index cache-control=${headers["cache-control"]}`);
      }
      await page.locator('[data-testid="token"]').fill(token);
      await page.getByRole("checkbox").check();
      await page.locator('[data-testid="connect-submit"]').click();
      await page.getByRole("heading", { name: "总览", level: 1 }).waitFor();
      const local = await page.evaluate(() => localStorage.getItem("acpweb.token"));
      if (local !== null) throw new Error("token leaked to localStorage");
    });

    await step("open the real-runtime session with persisted output", async () => {
      await page.goto(`${baseUrl}/sessions/${sessionId}`);
      await page.getByRole("heading", { name: "Integrated Browser Smoke", level: 2 }).waitFor();
      await page.getByText("fake reply", { exact: false }).first().waitFor();
    });

    await step("send a turn and observe the SSE lifecycle with persisted output", async () => {
      await page.getByTestId("composer").fill("integrated browser turn");
      await page.getByTestId("send").click();
      const turnBlock = page.locator(".turn", { hasText: "integrated browser turn" });
      await turnBlock.getByText("已结束").waitFor({ timeout: 20_000 });
      // The fake agent's script is consumed by the API-created turn above, so
      // this second turn legitimately has no assistant text. The lifecycle and
      // unique turn ids are the assertions here; never synthesize output.
      const ids = await page.locator(".turn code").allTextContents();
      if (new Set(ids).size !== ids.length) {
        throw new Error(`duplicate turn blocks rendered: ${JSON.stringify(ids)}`);
      }
    });

    const result = {
      ok: true,
      base_url: baseUrl,
      session_id: sessionId,
      turn_id: turnId,
      steps,
      finished_at: new Date().toISOString(),
    };
    await mkdir(path.join(repo, "app", "acceptance"), { recursive: true });
    await writeFile(
      path.join(repo, "app", "acceptance", "browser-smoke.json"),
      `${JSON.stringify(result, null, 2)}\n`,
    );
    console.log(JSON.stringify(result, null, 2));
  } finally {
    await page.close();
    await browser.close();
    await api(`/v1/sessions/${sessionId}`, { method: "DELETE" }).catch(() => undefined);
  }
}

main().catch(async (error) => {
  const result = {
    ok: false,
    base_url: baseUrl,
    error: error instanceof Error ? error.message : String(error),
    steps,
    finished_at: new Date().toISOString(),
  };
  await mkdir(path.join(repo, "app", "acceptance"), { recursive: true });
  await writeFile(
    path.join(repo, "app", "acceptance", "browser-smoke.json"),
    `${JSON.stringify(result, null, 2)}\n`,
  );
  console.error(result);
  process.exit(1);
});
