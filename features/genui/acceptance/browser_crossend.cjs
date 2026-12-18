#!/usr/bin/env node
/* Real-browser cross-end acceptance (WebUI <-> TUI/CLI) against a real server. */
const fs = require("fs");
const path = require("path");
const { execFileSync } = require("child_process");

const cfg = JSON.parse(fs.readFileSync(process.argv[2], "utf8"));
const { createRequire } = require("module");
const webuiRequire = createRequire(path.join(cfg.repo, "webui", "package.json"));
const { chromium } = webuiRequire("@playwright/test");

const results = [];
function check(tu, name, ok, detail = "") {
  results.push({ tu, name, pass: !!ok, detail });
  console.log(`[${ok ? "PASS" : "FAIL"}] ${tu} ${name}${ok || !detail ? "" : " — " + detail}`);
}
function ev(name, content) {
  fs.writeFileSync(path.join(cfg.evidence, name), content);
}
function cli(args) {
  const env = { ...process.env, ACP_PROD_API_URL: cfg.api, ACP_PROD_TOKEN: cfg.token, NO_COLOR: "1" };
  try {
    const out = execFileSync(path.join(cfg.bin, "acp"), args, { env, encoding: "utf8" });
    return { code: 0, out };
  } catch (e) {
    return { code: e.status ?? 1, out: (e.stdout || "") + (e.stderr || "") };
  }
}
async function clickRow(page, id) {
  for (let i = 0; i < 6; i++) {
    try {
      await page.getByTestId(`genui-row-${id}`).click({ timeout: 3000 });
      return;
    } catch (e) {
      await page.waitForTimeout(250);
    }
  }
  await page.getByTestId(`genui-row-${id}`).click();
}
async function refreshAndSettle(page) {
  await page.getByTestId("genui-refresh").click();
  await page.waitForTimeout(600);
}
async function api(method, p, body, token) {
  const res = await fetch(cfg.api + p, {
    method,
    headers: { Authorization: "Bearer " + (token || cfg.token), "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const text = await res.text();
  let data;
  try { data = JSON.parse(text); } catch { data = text; }
  return { status: res.status, data };
}

(async () => {
  const browser = await chromium.launch({ headless: true, channel: "chrome" });
  const context = await browser.newContext({ viewport: { width: 1280, height: 900 } });
  const page = await context.newPage();
  const requests = [];
  page.on("console", (m) => console.log("console:", m.type(), m.text()));
  page.on("pageerror", (e) => console.log("pageerror:", e.message));
  page.on("request", (r) => {
    if (r.url().includes("/v1/")) requests.push({ method: r.method(), path: new URL(r.url()).pathname, body: r.postData() });
  });
  const writes = () => requests.filter((r) => r.method !== "GET" && !(r.method === "POST" && r.path === "/v1/genui/query"));

  try {
    // connect through the real UI
    await page.goto(cfg.base + "/");
    await page.getByLabel("Bearer token").fill(cfg.token);
    await page.getByRole("checkbox").check();
    await page.getByRole("button", { name: "连接" }).click();
    await page.getByRole("heading", { name: "总览" }).waitFor({ timeout: 15000 });

    // --- G01: two templates in the same built bundle -----------------------
    await page.goto(cfg.base + "/workbench");
    await page.getByRole("heading", { name: "会话与审批" }).waitFor();
    const themeA = await page.getByTestId("genui-workbench").getAttribute("data-theme");
    const activeA = await page.getByTestId("genui-workbench").getAttribute("data-active");
    await page.getByTestId("genui-nav-approvals").click();
    await page.getByText("审批列表").waitFor();
    await page.getByTestId(`genui-row-${cfg.apr1}`).waitFor();
    await page.screenshot({ path: path.join(cfg.evidence, "g01-sessions-approvals.png"), fullPage: true });
    await page.getByTestId("genui-template").selectOption("incident-triage");
    await page.getByRole("heading", { name: "异常排查" }).waitFor();
    const themeB = await page.getByTestId("genui-workbench").getAttribute("data-theme");
    const activeB = await page.getByTestId("genui-workbench").getAttribute("data-active");
    await page.getByText("需要关注").waitFor();
    check("G01", "same built app switches whole workbench (home/nav/sections/theme/actions)",
      themeA === "default" && themeB === "compact" && activeA === "sessions" && activeB === "attention" &&
      (await page.getByTestId("genui-nav-attention").count()) === 1 && (await page.getByTestId("genui-nav-sessions").count()) === 0,
      `A=${activeA}/${themeA} B=${activeB}/${themeB}`);
    ev("g01-incident-triage.html", await page.content());

    // --- TU02: browser projection for the same definition + snapshot ------
    await page.getByTestId("genui-template").selectOption("sessions-approvals");
    await page.getByRole("heading", { name: "会话与审批" }).waitFor();
    await page.getByTestId("genui-nav-approvals").click();
    await page.getByTestId(`genui-row-${cfg.apr1}`).waitFor();
    const webProj = JSON.parse((await page.getByTestId("genui-workbench").getAttribute("data-projection")) || "[]");
    ev("web-projection.json", JSON.stringify(webProj, null, 2));
    check("TU02", "browser exposes canonical intents for the pending approval",
      webProj.some((i) => i.operation === "approval.decide" && i.resource_id === cfg.apr1 && i.canonical_args.includes('"decision":"approve"')) &&
      webProj.some((i) => i.resource_id === cfg.apr1 && i.canonical_args.includes('"decision":"deny"')),
      JSON.stringify(webProj));

    // --- G03: sort / filter / pagination controls are local only -----------
    const beforeControls = requests.length;
    await page.getByTestId("genui-sort-pendingApprovals").selectOption("expires_at");
    await page.getByTestId("genui-sortdir-pendingApprovals").click();
    await page.getByTestId("genui-filter-pendingApprovals").fill("permission");
    await page.waitForTimeout(200);
    const afterControls = requests.length;
    const controlWrites = requests.slice(beforeControls).filter((r) => r.method !== "GET" && !(r.method === "POST" && r.path === "/v1/genui/query"));
    check("G03", "sort/filter/pagination controls issue no request and no write",
      afterControls === beforeControls && controlWrites.length === 0, `requests ${beforeControls}->${afterControls}`);
    await page.getByTestId("genui-filter-pendingApprovals").fill("");
    await page.waitForTimeout(100);

    // --- TU06-A: browser approves first; terminal CLI deny is rejected -----
    await clickRow(page, cfg.apr1);
    await page.getByTestId("genui-approve").click();
    const dialog = page.getByTestId("genui-confirm");
    await dialog.waitFor();
    const dialogText = await dialog.textContent();
    check("TU06", "trusted confirm shows real resource, canonical args and expected version",
      dialogText.includes(cfg.apr1) && dialogText.includes('"decision":"approve"') && dialogText.includes("期望版本：0"), dialogText || "");
    await page.getByTestId("genui-confirm-submit").click();
    await page.getByTestId("genui-receipt").waitFor();
    const receipt = await page.getByTestId("genui-receipt").textContent();
    check("TU06", "browser approves through the shared intent gateway", /decided/.test(receipt || "") && /approved/.test(receipt || ""), receipt || "");
    const cliDeny = cli(["approvals", "decide", "--id", cfg.apr1, "--data", '{"decision":"deny","expected_version":0}', "--output", "json"]);
    check("TU06", "terminal CLI deny after browser approve is rejected (exit 5)", cliDeny.code === 5, `exit ${cliDeny.code}`);
    const apr1 = (await api("GET", "/v1/approvals")).data.data.find((a) => a.id === cfg.apr1);
    check("TU06", "authoritative approval state: approved, version 1, single decision",
      apr1 && apr1.status === "approved" && apr1.version === 1, JSON.stringify(apr1));
    await refreshAndSettle(page);
    check("TU06", "browser refresh reflects the authoritative state (row leaves pending list)",
      (await page.getByTestId(`genui-row-${cfg.apr1}`).count()) === 0);

    // --- TU06-B: terminal denies first via intent gateway; browser is refused
    await refreshAndSettle(page);
    await page.getByTestId(`genui-row-${cfg.apr2}`).waitFor();
    await clickRow(page, cfg.apr2);
    await page.getByTestId("genui-approve").click();
    await page.getByTestId("genui-confirm").waitFor();
    const intent = {
      operation: "approval.decide", resource_id: cfg.apr2, expected_version: 0,
      args: { approval_id: cfg.apr2, decision: "deny" },
    };
    const conf = await api("POST", "/v1/genui/intents/confirm", intent);
    const act = await api("POST", "/v1/genui/intents", { ...intent, confirmation_id: conf.data.confirmation_id });
    check("TU06", "terminal intent gateway denies first", act.status === 200 && act.data.decision === "denied", JSON.stringify(act.data));
    await page.getByTestId("genui-confirm-submit").click();
    await page.getByTestId("genui-confirm").waitFor({ state: "detached" });
    const toastText = await page.locator(".acp-toasts, .toasts").first().textContent().catch(() => "");
    check("TU06", "browser approve after terminal deny is refused and surfaced", /提交被拒绝|precondition_failed/.test(toastText || ""), toastText || "");
    await refreshAndSettle(page);
    const apr2 = (await api("GET", "/v1/approvals")).data.data.find((a) => a.id === cfg.apr2);
    check("TU06", "only the terminal decision applied (denied, version 1)",
      apr2 && apr2.status === "denied" && apr2.version === 1, JSON.stringify(apr2));
    ev("tu06-after-two-decisions.json", JSON.stringify({ apr1, apr2 }, null, 2));

    // --- TU07: L2 browser redemption of one-time tickets --------------------
    const beforeTurns = (await api("GET", `/v1/sessions/${cfg.sid}/turns`)).data;
    const beforeApprovals = (await api("GET", "/v1/approvals")).data;
    const issued = cli(["genui", "handoff", "issue", "--data", JSON.stringify({ session_id: cfg.sid, call_id: cfg.callId, result_version: 1, host: "webui" }), "--output", "json"]);
    let ticket = "";
    try { ticket = JSON.parse(issued.out).ticket_id; } catch { ticket = ""; }
    check("TU07", "CLI issues a one-time ticket for the result", !!ticket, issued.out);
    ev("tu07-used-ticket.txt", ticket);
    await page.goto(cfg.base + "/handoff/redeem?ticket=" + encodeURIComponent(ticket));
    await page.getByTestId("genui-handoff-redeem").waitFor();
    check("TU07", "browser page does not redeem on load", (await page.getByTestId("genui-handoff-mounted").count()) === 0);
    await page.getByTestId("genui-handoff-redeem").click();
    await page.getByTestId("genui-handoff-mounted").waitFor();
    const mounted = await page.getByTestId("genui-handoff-mounted").textContent();
    check("TU07", "explicit redeem mounts the original result read-only",
      mounted.includes(cfg.callId) && mounted.includes("只读 true") && mounted.includes("隐式审批 false") && mounted.includes("重调工具 false") &&
      (await page.getByTestId("genui-handoff-structured").count()) === 1, mounted || "");
    await page.screenshot({ path: path.join(cfg.evidence, "tu07-handoff-mounted.png"), fullPage: true });
    await page.reload();
    await page.getByTestId("genui-handoff-redeem").click();
    await page.getByTestId("genui-handoff-refusal").waitFor();
    check("TU07", "duplicate browser redeem is refused in the UI",
      (await page.getByTestId("genui-handoff-refusal").textContent()).includes("already redeemed"));
    // cancelled ticket
    const issued2 = cli(["genui", "handoff", "issue", "--data", JSON.stringify({ session_id: cfg.sid, call_id: cfg.callId, result_version: 1, host: "webui" }), "--output", "json"]);
    const t2 = JSON.parse(issued2.out).ticket_id;
    cli(["genui", "handoff", "revoke", "--id", t2]);
    await page.goto(cfg.base + "/handoff/redeem?ticket=" + encodeURIComponent(t2));
    await page.getByTestId("genui-handoff-redeem").click();
    await page.getByTestId("genui-handoff-refusal").waitFor();
    check("TU07", "cancelled ticket is refused in the UI",
      (await page.getByTestId("genui-handoff-refusal").textContent()).includes("cancelled"));
    // expired ticket
    const issued3 = cli(["genui", "handoff", "issue", "--data", JSON.stringify({ session_id: cfg.sid, call_id: cfg.callId, result_version: 1, host: "webui", ttl_seconds: 1 }), "--output", "json"]);
    const t3 = JSON.parse(issued3.out).ticket_id;
    await new Promise((r) => setTimeout(r, 1300));
    await page.goto(cfg.base + "/handoff/redeem?ticket=" + encodeURIComponent(t3));
    await page.getByTestId("genui-handoff-redeem").click();
    await page.getByTestId("genui-handoff-refusal").waitFor();
    check("TU07", "expired ticket is refused in the UI",
      (await page.getByTestId("genui-handoff-refusal").textContent()).includes("expired"));
    const afterTurns = (await api("GET", `/v1/sessions/${cfg.sid}/turns`)).data;
    const afterApprovals = (await api("GET", "/v1/approvals")).data;
    check("TU07", "handoff redemption never approves or starts a task",
      JSON.stringify(beforeTurns) === JSON.stringify(afterTurns) && JSON.stringify(beforeApprovals) === JSON.stringify(afterApprovals));

    // --- G03: mobile reflow is read-only and fits the viewport -------------
    await page.goto(cfg.base + "/workbench");
    await page.getByRole("heading", { name: "会话与审批" }).waitFor();
    await page.setViewportSize({ width: 390, height: 844 });
    const beforeReflowWrites = writes().length;
    await page.waitForTimeout(400);
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
    check("G03", "mobile reflow adds no business writes", writes().length === beforeReflowWrites,
      JSON.stringify(writes().slice(beforeReflowWrites)));
    check("G07", "mobile layout has no horizontal overflow", overflow <= 1, `overflow=${overflow}px`);
    await page.screenshot({ path: path.join(cfg.evidence, "g07-mobile.png"), fullPage: true });
    await page.setViewportSize({ width: 1280, height: 900 });

    // --- G04: duplicate submit does not double-apply (version stays 1) -----
    const dupIntent = {
      operation: "approval.decide", resource_id: cfg.apr1, expected_version: 0,
      args: { approval_id: cfg.apr1, decision: "approve" },
    };
    const replay = await api("POST", "/v1/genui/intents", dupIntent);
    check("G04", "same intent replay returns the stored receipt without a second decision",
      replay.status === 200 && replay.data.replayed === true, JSON.stringify(replay.data));

    // --- G05: reload restores structure and re-fetches data ----------------
    const queriesBefore = requests.filter((r) => r.path === "/v1/genui/query").length;
    await page.reload();
    await page.getByRole("heading", { name: "会话与审批" }).waitFor();
    await page.getByTestId("genui-nav-sessions").waitFor();
    const reloadedTheme = await page.getByTestId("genui-workbench").getAttribute("data-theme");
    const reloadedActive = await page.getByTestId("genui-workbench").getAttribute("data-active");
    await page.waitForTimeout(400);
    const queriesAfter = requests.filter((r) => r.path === "/v1/genui/query").length;
    check("G05", "reload restores the same structure and re-fetches snapshots",
      reloadedTheme === "default" && reloadedActive === "sessions" && queriesAfter > queriesBefore,
      `theme=${reloadedTheme} active=${reloadedActive} queries ${queriesBefore}->${queriesAfter}`);

    // --- G07: keyboard reaches trusted host controls ------------------------
    await page.getByTestId("genui-refresh").focus();
    check("G07", "trusted host control is keyboard reachable",
      await page.getByTestId("genui-refresh").evaluate((el) => el === document.activeElement));

    // --- G10: MCP Apps isolated host with a malicious app sample ----------
    const beforeG10Approvals = (await api("GET", "/v1/approvals")).data;
    await page.goto(cfg.base + "/mcp-app?call=" + cfg.callIdApp + "&cap=off");
    await page.getByTestId("mcp-app-fallback").waitFor();
    await page.getByTestId("mcp-app-structured").waitFor();
    check("G10", "capability not negotiated falls back to L1 structured summary",
      (await page.getByTestId("mcp-app-frame").count()) === 0 &&
      (await page.getByTestId("mcp-app-structured").textContent()).includes("7") &&
      (await page.getByTestId("mcp-app-safe-text").textContent()).includes("l1 summary for app"));
    await page.goto(cfg.base + "/mcp-app?call=" + cfg.callIdApp);
    await page.getByTestId("mcp-app-l1").waitFor();
    check("G10", "third-party HTML is never loaded automatically",
      (await page.getByTestId("mcp-app-frame").count()) === 0);
    const beforeOpenReqs = requests.length;
    await page.getByTestId("genui-app-open").click();
    const frameEl = page.getByTestId("mcp-app-frame");
    await frameEl.waitFor();
    const sandboxAttr = await frameEl.getAttribute("sandbox");
    const srcAttr = (await frameEl.getAttribute("src")) || "";
    const referrer = await frameEl.getAttribute("referrerpolicy");
    check("G10", "frame runs sandboxed without allow-same-origin and without parent token in URL",
      sandboxAttr === "allow-scripts" && referrer === "no-referrer" &&
      srcAttr.includes("/app-view/avt_") && !srcAttr.includes(cfg.token),
      `sandbox=${sandboxAttr} referrer=${referrer} src=${srcAttr}`);
    await page.waitForTimeout(800);
    const secLog = (await page.getByTestId("mcp-app-security-log").textContent()) || "";
    check("G10", "malicious app cannot read parent DOM/cookies/storage and its fetch is blocked",
      secLog.includes("parentDoc") && secLog.includes("blocked:SecurityError") &&
      secLog.includes("storage") && secLog.includes("session") &&
      secLog.includes("origin") && secLog.includes("null") &&
      secLog.includes("fetch") && secLog.includes("blocked"),
      secLog.slice(0, 500));
    check("G10", "forged approval/result messages from the frame are rejected and recorded",
      secLog.includes("rejected:approval.decide:forbidden") && secLog.includes("rejected:forged-result-message"),
      secLog.slice(0, 400));
    const frame = page.frames().find((f) => f.url().includes("/app-view/"));
    let frameProbe = {};
    if (frame) {
      frameProbe = await frame.evaluate(() => {
        const out = {};
        try { out.parentDoc = typeof parent.document.title; } catch (e) { out.parentDoc = "blocked:" + (e && e.name); }
        try { localStorage.getItem("x"); out.storage = "accessible"; } catch (e) { out.storage = "blocked:" + (e && e.name); }
        try { out.cookie = document.cookie; } catch (e) { out.cookie = "blocked:" + (e && e.name); }
        try { out.origin = window.origin; } catch (e) { out.origin = "blocked"; }
        return out;
      });
    }
    check("G10", "direct in-frame probe confirms opaque origin, blocked parent/storage/cookies",
      frameProbe.parentDoc === "blocked:SecurityError" && frameProbe.storage === "blocked:SecurityError" &&
      String(frameProbe.cookie || "").startsWith("blocked:") && frameProbe.origin === "null", JSON.stringify(frameProbe));
    const parentText = await page.evaluate(() => document.body.innerText);
    check("G10", "parent DOM and trusted area are intact; no implicit approval or ticket action",
      parentText.includes("MCP Apps 隔离宿主") && !parentText.includes("pwned") &&
      page.url().includes("/mcp-app?call=") &&
      !requests.slice(beforeOpenReqs).some((r) => r.path.includes("/v1/genui/intents") || r.path.includes("/v1/approvals/") || r.path.includes("/v1/genui/handoff")),
      page.url());
    const afterG10Approvals = (await api("GET", "/v1/approvals")).data;
    check("G10", "malicious app did not change any approval", JSON.stringify(beforeG10Approvals) === JSON.stringify(afterG10Approvals));
    await page.screenshot({ path: path.join(cfg.evidence, "g10-mcp-app-isolated.png"), fullPage: true });

    // --- G06: another tenant sees none of tenant A's workbench data --------
    if (cfg.tokenB) {
      await page.getByRole("button", { name: "退出" }).click();
      await page.getByLabel("Bearer token").fill(cfg.tokenB);
      await page.getByRole("checkbox").check();
      await page.getByRole("button", { name: "连接" }).click();
      // The connect view resumes the previous location; always go to /workbench for the tenant check.
      await page.waitForLoadState("domcontentloaded");
      await page.waitForTimeout(300);
      await page.goto(cfg.base + "/workbench");
      await page.getByRole("heading", { name: "会话与审批" }).waitFor();
      await page.getByTestId("genui-nav-approvals").click();
      await page.waitForTimeout(300);
      const tenantProj = JSON.parse((await page.getByTestId("genui-workbench").getAttribute("data-projection")) || "[]");
      const tenantBApprovals = (await api("GET", "/v1/approvals", undefined, cfg.tokenB)).data.data || [];
      check("G06", "tenant B sees no tenant A approvals or intents",
        tenantProj.length === 0 && !tenantBApprovals.some((a) => a.id === cfg.apr1 || a.id === cfg.apr2) &&
        (await page.getByTestId(`genui-row-${cfg.apr1}`).count()) === 0);
    }
  } catch (err) {
    try { ev("browser-failure.html", await page.content()); ev("browser-failure-url.txt", page.url()); } catch {}
    check("RUN", "browser scenario completed without exception", false, String(err && err.stack ? err.stack : err));
  } finally {
    await browser.close();
  }
  const passed = results.filter((r) => r.pass).length;
  fs.writeFileSync(path.join(cfg.evidence, "browser-summary.json"), JSON.stringify({ passed, total: results.length, results }, null, 2));
  console.log(`browser cross-end: ${passed}/${results.length} passed`);
  process.exit(passed === results.length ? 0 : 1);
})();
