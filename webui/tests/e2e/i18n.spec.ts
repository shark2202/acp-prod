import { expect, test } from "@playwright/test";
import { connect } from "./helpers";

test.beforeEach(async ({ request }) => {
  await request.post("/__test__/reset");
});

test("NFR-UI-I18N1 switches to English and persists the choice", async ({ page }) => {
  await connect(page, { remember: true });
  await page.getByRole("link", { name: "设置" }).click();
  await page.getByRole("combobox", { name: "语言" }).selectOption("en-US");
  await expect(page.getByRole("heading", { name: "Settings" })).toBeVisible();
  await page.reload();
  await expect(page.getByRole("heading", { name: "Settings" })).toBeVisible();
});
