import { expect, test } from "@playwright/test";
import { connect } from "./helpers";

test.beforeEach(async ({ request }) => {
  await request.post("/__test__/reset");
});

test("FR-UI-SESS1 FR-UI-SESS8 filters and opens a session, including a deep-link reload", async ({ page }) => {
  await connect(page, { remember: true });
  await page.getByRole("link", { name: "会话" }).first().click();
  await expect(page.getByRole("heading", { name: "会话", level: 1 })).toBeVisible();
  await expect(page.getByText("修复 CI").first()).toBeVisible();
  await page.getByRole("complementary").getByLabel("按状态过滤").selectOption("waiting");
  await expect(page.getByText("周报").first()).toBeVisible();
  await expect(page.getByText("修复 CI")).toHaveCount(0);
  await page.getByRole("link", { name: /周报/ }).first().click();
  await expect(page.getByRole("heading", { name: "周报", level: 1 })).toBeVisible();
  await expect(page.getByTestId("session-status")).toContainText("waiting");
  await page.reload();
  await expect(page.getByRole("heading", { name: "周报", level: 1 })).toBeVisible();
  await expect(page.getByTestId("session-status")).toContainText("waiting");
});

test("FR-UI-SESS2 creates a session from the browser", async ({ page }) => {
  await connect(page);
  await page.getByTestId("create-session").first().click();
  await expect(page.getByTestId("agent-select").locator('option[value="codex"]')).toHaveCount(1);
  await page.getByTestId("agent-select").selectOption("codex");
  await page.getByTestId("session-name").fill("E2E Session");
  await page.getByTestId("create-submit").click();
  await expect(page.getByRole("link", { name: /E2E Session/ }).first()).toBeVisible();
});

test("FR-UI-AGT1 lists agents and shows capability details", async ({ page }) => {
  await connect(page);
  await page.getByRole("link", { name: "Agents" }).click();
  await expect(page.getByRole("heading", { name: "Agents", level: 1 })).toBeVisible();
  await expect(page.locator("#acp-main").getByText("Codex CLI").first()).toBeVisible();
  await expect(page.locator("#acp-main").getByText("capabilities").first()).toBeVisible();
  await expect(page.locator("#acp-main").getByText("configOptions").first()).toBeVisible();
});
