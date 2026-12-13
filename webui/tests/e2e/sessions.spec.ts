import { expect, test } from "@playwright/test";
import { connect } from "./helpers";

test.beforeEach(async ({ request }) => {
  await request.post("/__test__/reset");
});

test("FR-UI-SESS1 FR-UI-SESS8 filters and opens a session, including a deep-link reload", async ({ page }) => {
  await connect(page, { remember: true });
  const sidebar = page.locator(".acp-sidebar");
  await expect(sidebar.getByRole("link", { name: /修复 CI/ })).toBeVisible();
  await page.getByLabel("按状态过滤").selectOption("waiting");
  await expect(sidebar.getByRole("link", { name: /周报/ })).toBeVisible();
  await expect(sidebar.getByText("修复 CI")).toHaveCount(0);
  await sidebar.getByRole("link", { name: /周报/ }).click();
  await expect(page.getByRole("heading", { level: 1, name: "周报" })).toBeVisible();
  await expect(page.getByTestId("session-status")).toContainText("waiting");
  await expect(page.getByTestId("native-actions")).toBeVisible();
  await page.reload();
  await expect(page.getByRole("heading", { level: 1, name: "周报" })).toBeVisible();
  await expect(page.getByTestId("session-status")).toContainText("waiting");
});

test("FR-UI-SESS2 creates a session from the browser", async ({ page }) => {
  await connect(page);
  await page.getByTestId("create-session").click();
  await expect(page.getByTestId("agent-select").locator('option[value="codex"]')).toHaveCount(1);
  await page.getByTestId("agent-select").selectOption("codex");
  await page.getByTestId("session-name").fill("E2E Session");
  await page.getByTestId("create-submit").click();
  await expect(page.locator(".acp-sidebar").getByRole("link", { name: /E2E Session/ })).toBeVisible();
});

test("FR-UI-AGT1 lists agents and shows capability details", async ({ page }) => {
  await connect(page);
  await page.getByTestId("nav-agents").click();
  await expect(page.getByRole("heading", { name: "Agents", level: 1 })).toBeVisible();
  await expect(page.locator("#acp-main").getByText("Codex CLI")).toBeVisible();
  await expect(page.getByText("capabilities").first()).toBeVisible();
  await expect(page.getByText("configOptions").first()).toBeVisible();
});
