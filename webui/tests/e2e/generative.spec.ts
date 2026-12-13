import { expect, test } from "@playwright/test";
import { connect, openSession } from "./helpers";

test.beforeEach(async ({ request }) => {
  await request.post("/__test__/reset");
});

test("FR-UI-GEN1 FR-UI-GEN2 FR-UI-GEN3 renders OpenUI, approves from the native strip, and falls back for invalid output", async ({ page }) => {
  await connect(page, { remember: true });
  await openSession(page, "sess_wait");

  await page.getByRole("textbox", { name: "发送" }).fill("OPENUI_DEMO");
  await page.getByRole("button", { name: "发送" }).click();

  await expect(page.getByText("Generative UI")).toBeVisible({ timeout: 10_000 });
  await expect(page.getByTestId("native-actions").getByRole("button", { name: "批准" })).toBeVisible();

  await page.getByTestId("native-actions").getByRole("button", { name: "批准" }).click();
  await expect(page.getByText("ap_1")).toBeHidden({ timeout: 10_000 });

  await page.getByRole("textbox", { name: "发送" }).fill("OPENUI_BROKEN");
  await page.getByRole("button", { name: "发送" }).click();
  await expect(page.getByText("not a program")).toBeVisible({ timeout: 10_000 });
});
