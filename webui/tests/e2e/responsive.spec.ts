import { expect, test } from "@playwright/test";
import { connect } from "./helpers";

test.beforeEach(async ({ request }) => {
  await request.post("/__test__/reset");
});

test("NFR-UI-RESP1 mobile viewport has no horizontal scroll and a usable drawer", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await connect(page);
  const noHorizontalScroll = await page.evaluate(
    () => document.documentElement.scrollWidth <= window.innerWidth + 1,
  );
  expect(noHorizontalScroll).toBe(true);
  await expect(page.locator(".menu-btn")).toBeVisible();
  await page.locator(".menu-btn").click();
  await expect(page.locator(".app-shell")).toHaveClass(/sidebar-open/);
  await expect(page.getByTestId("nav-sessions")).toBeVisible();
});
