#!/usr/bin/env node
/* G08 browser measurement: fixed task set on GenUI workbench and on the
 * existing three-column baseline UI, under fixed permissions/device/network. */
const fs = require("fs");
const path = require("path");
const { createRequire } = require("module");

const cfg = JSON.parse(fs.readFileSync(process.argv[2], "utf8"));
const webuiRequire = createRequire(path.join(cfg.repo, "webui", "package.json"));
const { chromium } = webuiRequire("@playwright/test");

const REPS = Number(cfg.reps || 5);

(async () => {
  const browser = await chromium.launch({ headless: true, channel: "chrome" });
  const context = await browser.newContext({ viewport: { width: 1280, height: 900 } });
  const page = await context.newPage();
  const requests = [];
  page.on("request", (r) => {
    if (r.url().includes("/v1/")) {
      requests.push({ method: r.method(), path: new URL(r.url()).pathname });
    }
  });

  const out = { genui: {}, baseline: {}, requests: [] };

  async function timed(fn) {
    const t0 = Date.now();
    const ok = await fn();
    return { ms: Date.now() - t0, ok: !!ok };
  }
  function push(bucket, task, sample) {
    if (!bucket[task]) bucket[task] = { latencies: [], pass: 0, fail: 0, writes: 0, model_calls: 0 };
    const b = bucket[task];
    b.latencies.push(sample.ms);
    if (sample.ok) b.pass += 1;
    else b.fail += 1;
  }
  function writesSince(from) {
    return requests
      .slice(from)
      .filter((r) => r.method !== "GET" && !(r.method === "POST" && (r.path === "/v1/genui/query" || r.path === "/v1/genui/results" || r.path.endsWith("/app-ticket"))));
  }
  function modelCallsSince(from) {
    return requests.slice(from).filter((r) => /\/v1\/sessions\/[^/]+\/turns$/.test(r.path)).length;
  }

  try {
    await page.goto(cfg.base + "/");
    await page.getByLabel("Bearer token").fill(cfg.token);
    await page.getByRole("checkbox").check();
    await page.getByRole("button", { name: "连接" }).click();
    await page.getByRole("heading", { name: "总览" }).waitFor({ timeout: 15000 });

    // ---------------- GenUI workbench tasks ----------------
    // g01 首次生成：打开工作台首页并读取待决审批数
    for (let i = 0; i < REPS; i++) {
      const r = await timed(async () => {
        await page.goto(cfg.base + "/workbench");
        await page.getByRole("heading", { name: "会话与审批" }).waitFor();
        await page.getByTestId("genui-nav-sessions").waitFor();
        await page.getByTestId("genui-nav-approvals").click();
        await page.getByText("审批列表").waitFor();
        return (await page.getByTestId(`genui-row-${cfg.aprKeep}`).count()) === 1;
      });
      push(out.genui, "g01_first_render_home_and_approvals", r);
    }
    // g02 打开审批列表并选择待决项
    for (let i = 0; i < REPS; i++) {
      const r = await timed(async () => {
        await page.goto(cfg.base + "/workbench?template=sessions-approvals");
        await page.getByTestId("genui-nav-approvals").click();
        const row = page.getByTestId(`genui-row-${cfg.aprKeep}`);
        await row.waitFor();
        await row.click();
        await page.waitForFunction(
          (id) => document.querySelector(`[data-testid="genui-row-${id}"]`)?.getAttribute("aria-selected") === "true",
          cfg.aprKeep,
        );
        return true;
      });
      push(out.genui, "g02_open_approvals_select_row", r);
    }
    // g03 本地排序/筛选/分页（GenUI 专有，无基线对照）
    for (let i = 0; i < REPS; i++) {
      const before = requests.length;
      const r = await timed(async () => {
        await page.goto(cfg.base + "/workbench?template=sessions-approvals");
        await page.getByTestId("genui-nav-approvals").click();
        await page.getByTestId("genui-row-" + cfg.aprKeep).waitFor();
        await page.getByTestId("genui-sort-pendingApprovals").selectOption("expires_at");
        await page.getByTestId("genui-filter-pendingApprovals").fill("permission");
        await page.waitForTimeout(50);
        const rows = await page.locator('[data-testid^="genui-row-"]').count();
        return rows >= 1 && (await page.getByTestId("genui-page-pendingApprovals").textContent()).includes("页");
      });
      push(out.genui, "g03_local_sort_filter_page", r);
      out.genui["g03_local_sort_filter_page"].writes += writesSince(before).length;
    }
    // g04 纯数据刷新（重新取快照）
    for (let i = 0; i < REPS; i++) {
      await page.goto(cfg.base + "/workbench?template=sessions-approvals");
      await page.getByTestId("genui-nav-approvals").click();
      await page.getByTestId(`genui-row-${cfg.aprKeep}`).waitFor();
      const before = requests.length;
      const r = await timed(async () => {
        await page.getByTestId("genui-refresh").click();
        await page.waitForFunction(() => {
          const b = document.querySelector('[data-testid="genui-refresh"]');
          return b && !b.hasAttribute("disabled");
        });
        await page.getByTestId(`genui-row-${cfg.aprKeep}`).waitFor();
        return true;
      });
      push(out.genui, "g04_pure_data_refresh", r);
      out.genui["g04_pure_data_refresh"].writes += writesSince(before).length;
      out.genui["g04_pure_data_refresh"].model_calls += modelCallsSince(before);
    }
    // g05 移动端重排（只读）
    for (let i = 0; i < REPS; i++) {
      await page.setViewportSize({ width: 1280, height: 900 });
      await page.goto(cfg.base + "/workbench?template=sessions-approvals");
      await page.getByTestId("genui-nav-approvals").click();
      await page.getByRole("table").waitFor();
      const before = requests.length;
      const r = await timed(async () => {
        await page.setViewportSize({ width: 390, height: 844 });
        await page.getByTestId("genui-table-narrow").waitFor();
        const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
        return overflow <= 1;
      });
      push(out.genui, "g05_mobile_reflow", r);
      out.genui["g05_mobile_reflow"].writes += writesSince(before).length;
      await page.setViewportSize({ width: 1280, height: 900 });
    }
    // g06 重载恢复（F5）
    for (let i = 0; i < REPS; i++) {
      const r = await timed(async () => {
        await page.goto(cfg.base + "/workbench?template=sessions-approvals");
        await page.getByRole("heading", { name: "会话与审批" }).waitFor();
        await page.getByTestId("genui-nav-approvals").click();
        await page.getByTestId(`genui-row-${cfg.aprKeep}`).waitFor();
        await page.reload();
        await page.getByRole("heading", { name: "会话与审批" }).waitFor();
        await page.getByTestId("genui-nav-approvals").click();
        await page.getByTestId(`genui-row-${cfg.aprKeep}`).waitFor();
        return true;
      });
      push(out.genui, "g06_reload_recovery", r);
    }
    // g07 模板切换（首次 + 缓存命中：再次切回已加载过的模板）
    for (let i = 0; i < REPS; i++) {
      const r = await timed(async () => {
        await page.goto(cfg.base + "/workbench");
        await page.getByRole("heading", { name: "会话与审批" }).waitFor();
        await page.getByTestId("genui-template").selectOption("incident-triage");
        await page.getByRole("heading", { name: "异常排查" }).waitFor();
        return (await page.getByTestId("genui-nav-attention").count()) === 1;
      });
      push(out.genui, "g07_template_switch_first", r);
    }
    for (let i = 0; i < REPS; i++) {
      const r = await timed(async () => {
        await page.getByTestId("genui-template").selectOption("sessions-approvals");
        await page.getByRole("heading", { name: "会话与审批" }).waitFor();
        await page.getByTestId("genui-template").selectOption("incident-triage");
        await page.getByRole("heading", { name: "异常排查" }).waitFor();
        return true;
      });
      push(out.genui, "g08_template_switch_cache_hit", r);
    }
    // g09 批准一条审批（可信确认 → 提交 → 回执；N=1，人工干预 1 次）
    {
      await page.goto(cfg.base + "/workbench?template=sessions-approvals");
      await page.getByTestId("genui-nav-approvals").click();
      await page.getByTestId(`genui-row-${cfg.aprG}`).waitFor();
      const before = requests.length;
      const r = await timed(async () => {
        await page.getByTestId(`genui-row-${cfg.aprG}`).click();
        await page.getByTestId("genui-approve").click();
        await page.getByTestId("genui-confirm").waitFor();
        await page.getByTestId("genui-confirm-submit").click();
        const receipt = await page.getByTestId("genui-receipt").textContent();
        return /decided/.test(receipt || "") && /approved/.test(receipt || "");
      });
      push(out.genui, "g09_approve_with_confirm", r);
      out.genui["g09_approve_with_confirm"].writes += writesSince(before).length;
      out.genui["g09_approve_with_confirm"].human_interventions = 1;
    }

    // ---------------- Baseline three-column UI tasks ----------------
    for (let i = 0; i < REPS; i++) {
      const r = await timed(async () => {
        await page.goto(cfg.base + "/");
        await page.getByRole("heading", { name: "总览" }).waitFor();
        await page.getByText("待处理审批").waitFor();
        return (await page.getByText("待处理审批").count()) >= 1;
      });
      push(out.baseline, "b01_first_render_home", r);
    }
    for (let i = 0; i < REPS; i++) {
      const r = await timed(async () => {
        await page.goto(cfg.base + "/inbox/approvals");
        await page.getByRole("heading", { name: "待审批" }).waitFor();
        await page.getByTestId("approval-card").first().waitFor();
        return (await page.getByTestId("approval-card").count()) >= 1;
      });
      push(out.baseline, "b02_open_approvals", r);
    }
    for (let i = 0; i < REPS; i++) {
      await page.goto(cfg.base + "/inbox/approvals");
      await page.getByTestId("approval-card").first().waitFor();
      const before = requests.length;
      const r = await timed(async () => {
        await page.reload();
        await page.getByRole("heading", { name: "待审批" }).waitFor();
        await page.getByTestId("approval-card").first().waitFor();
        return true;
      });
      push(out.baseline, "b03_pure_data_refresh", r);
      out.baseline["b03_pure_data_refresh"].writes += writesSince(before).length;
      out.baseline["b03_pure_data_refresh"].model_calls += modelCallsSince(before);
    }
    for (let i = 0; i < REPS; i++) {
      await page.setViewportSize({ width: 1280, height: 900 });
      await page.goto(cfg.base + "/inbox/approvals");
      await page.getByTestId("approval-card").first().waitFor();
      const before = requests.length;
      const r = await timed(async () => {
        await page.setViewportSize({ width: 390, height: 844 });
        await page.waitForTimeout(120);
        const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
        return overflow <= 1;
      });
      push(out.baseline, "b04_mobile_reflow", r);
      out.baseline["b04_mobile_reflow"].writes += writesSince(before).length;
      await page.setViewportSize({ width: 1280, height: 900 });
    }
    for (let i = 0; i < REPS; i++) {
      const r = await timed(async () => {
        await page.goto(cfg.base + "/");
        await page.getByRole("heading", { name: "总览" }).waitFor();
        await page.reload();
        await page.getByRole("heading", { name: "总览" }).waitFor();
        await page.getByText("待处理审批").waitFor();
        return true;
      });
      push(out.baseline, "b05_reload_recovery", r);
    }
    // b06 批准一条审批（现有 ApprovalCard 直接提交；N=1，人工干预 1 次）
    {
      await page.goto(cfg.base + "/inbox/approvals");
      await page.getByTestId("approval-card").first().waitFor();
      const before = requests.length;
      const card = page.locator('[data-testid="approval-card"]', { hasText: cfg.aprB });
      await card.waitFor();
      const r = await timed(async () => {
        await card.getByTestId("approve").click();
        await page.waitForFunction(
          (id) => !Array.from(document.querySelectorAll('[data-testid="approval-card"]')).some((el) => el.textContent.includes(id)),
          cfg.aprB,
        );
        return true;
      });
      push(out.baseline, "b06_approve", r);
      out.baseline["b06_approve"].writes += writesSince(before).length;
      out.baseline["b06_approve"].human_interventions = 1;
    }
  } catch (err) {
    out.error = String(err && err.stack ? err.stack : err);
    try {
      out.failureUrl = page.url();
      fs.writeFileSync(path.join(cfg.evidence, "measure-browser-failure.html"), await page.content());
    } catch {}
  } finally {
    out.requests = requests;
    await browser.close();
  }
  fs.writeFileSync(path.join(cfg.evidence, "measure-browser.json"), JSON.stringify(out, null, 2));
  console.log("measure browser done", out.error ? "ERROR" : "ok");
  process.exit(out.error ? 1 : 0);
})();
