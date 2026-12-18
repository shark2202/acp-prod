import { expect, test } from "@playwright/test";
import { connect } from "./helpers";

test.beforeEach(async ({ request }) => {
  await request.post("/__test__/reset");
});

test("FR-UI-CONN1 FR-UI-CONN4 FR-UI-OBS4 connects and shows the workspace identity", async ({ page }) => {
  await connect(page);
  await expect(page.getByText("ws_demo/env_dev").first()).toBeVisible();
  await expect(page.getByText("实时已连接").first()).toBeVisible();
  const stored = await page.evaluate(() => ({
    local: localStorage.getItem("acpweb.token"),
    session: sessionStorage.getItem("acpweb.token"),
  }));
  expect(stored.local).toBeNull();
  expect(stored.session).toBeNull();
});

test("FR-UI-CONN3 shows a problem message for a bad token", async ({ page }) => {
  await page.goto("/");
  await page.getByLabel("Bearer token").fill("wrong-token");
  await page.getByRole("button", { name: "连接" }).click();
  await expect(page.getByText("凭据无效或已过期")).toBeVisible();
  await expect(page.getByRole("heading", { name: "总览", level: 1 })).toHaveCount(0);
});

test("FR-UI-CONN2 restores a remembered token from sessionStorage on reload", async ({ page }) => {
  await connect(page, { remember: true });
  const remembered = await page.evaluate(() => sessionStorage.getItem("acpweb.token"));
  expect(remembered).toBe("demo-token");
  await page.reload();
  await expect(page.getByRole("heading", { name: "总览", level: 1 })).toBeVisible();
  const local = await page.evaluate(() => localStorage.getItem("acpweb.token"));
  expect(local).toBeNull();
});
