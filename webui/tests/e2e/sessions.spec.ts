import { expect, test } from "@playwright/test";
import { connect, openSession } from "./helpers";

test.beforeEach(async ({ request }) => {
  await request.post("/__test__/reset");
});

test("FR-UI-SESS1 FR-UI-SESS8 filters and opens a session, including a deep-link reload", async ({ page }) => {
  await connect(page, { remember: true });
  await page.getByTestId("nav-sessions").click();
  await expect(page.getByRole("heading", { name: "会话", level: 2 })).toBeVisible();
  await expect(page.getByText("修复 CI")).toBeVisible();
  await page.getByLabel("按状态过滤").selectOption("waiting");
  await expect(page.getByText("周报")).toBeVisible();
  await expect(page.getByText("修复 CI")).toHaveCount(0);
  await page.getByRole("link", { name: "周报" }).first().click();
  await expect(page.getByTestId("session-status")).toContainText("等待");
  await expect(page.getByText("等待审批").first()).toBeVisible();
  await page.reload();
  await expect(page.getByRole("heading", { level: 2, name: "周报" })).toBeVisible();
  await expect(page.getByTestId("session-status")).toContainText("等待");
});

test("FR-UI-SESS2 creates a session from the browser", async ({ page }) => {
  await connect(page);
  await page.getByTestId("nav-sessions").click();
  await page.getByTestId("create-session").first().click();
  await expect(page.getByTestId("agent-select").locator('option[value="codex"]')).toHaveCount(1);
  await page.getByTestId("agent-select").selectOption("codex");
  await page.getByTestId("session-name").fill("E2E Session");
  await page.getByTestId("create-submit").click();
  await expect(page.getByRole("heading", { level: 2, name: "E2E Session" })).toBeVisible();
});

test("FR-UI-AGT1 lists agents and shows capability details", async ({ page }) => {
  await connect(page);
  await page.getByTestId("nav-agents").click();
  await expect(page.getByRole("heading", { name: "Agents", level: 2 })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Codex CLI" })).toBeVisible();
  await page.getByRole("button", { name: /Codex CLI/ }).first().click();
  await expect(page.getByText("capabilities")).toBeVisible();
  await expect(page.getByText("configOptions")).toBeVisible();
});
