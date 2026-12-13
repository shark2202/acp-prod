import { expect, test } from "@playwright/test";
import { connect, openSession } from "./helpers";

test.beforeEach(async ({ request }) => {
  await request.post("/__test__/reset");
});

test("FR-UI-TURN1 FR-UI-TURN2 FR-UI-TURN6 sends a turn and renders streamed output", async ({ page }) => {
  await connect(page, { remember: true });
  await openSession(page, "sess_run");
  await page.getByRole("textbox", { name: "发送" }).fill("hello e2e");
  await page.getByRole("button", { name: "发送" }).click();
  await expect(page.getByText("这是模拟的流式回复。")).toBeVisible({ timeout: 10_000 });
  await expect(page.getByText("end_turn").first()).toBeVisible();
  await expect(page.getByText("已结束").first()).toBeVisible();
});

test("FR-UI-TURN3 cancels an in-flight turn", async ({ page }) => {
  await connect(page, { remember: true });
  await openSession(page, "sess_run");
  await page.getByRole("textbox", { name: "发送" }).fill("SLOW turn");
  await page.getByRole("button", { name: "发送" }).click();
  await expect(page.getByRole("button", { name: "取消回合" })).toBeVisible();
  await page.getByRole("button", { name: "取消回合" }).click();
  await expect(page.getByText("已取消").first()).toBeVisible({ timeout: 10_000 });
});

test("FR-UI-TURN8 does not execute HTML from agent output", async ({ page }) => {
  await connect(page, { remember: true });
  await openSession(page, "sess_run");
  await page.getByRole("textbox", { name: "发送" }).fill("XSS payload");
  await page.getByRole("button", { name: "发送" }).click();
  await expect(page.getByText("已结束").first()).toBeVisible({ timeout: 10_000 });
  expect(await page.evaluate(() => (window as unknown as { __acpXss?: number }).__acpXss)).toBeUndefined();
  await expect(page.locator("img[onerror]")).toHaveCount(0);
  await expect(page.locator("img")).toHaveCount(0);
});

test("FR-UI-TURN9 shows the honest degraded note for the seeded legacy turn", async ({ page }) => {
  await connect(page, { remember: true });
  await openSession(page, "sess_run");
  await expect(page.getByText("运行时未返回输出（G-02）", { exact: false }).first()).toBeVisible();
});
