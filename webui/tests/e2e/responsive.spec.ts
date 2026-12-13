import { expect, test } from "@playwright/test";
import { connect } from "./helpers";

test.beforeEach(async ({ request }) => {
  await request.post("/__test__/reset");
});

test("NFR-UI-RESP1 mobile viewport has no horizontal scroll and a usable drawer", async ({ page }) => {
  await page.setViewportSize({ width: 360, height: 844 });
  await connect(page);
  for (const width of [360, 768, 1440]) {
    await page.setViewportSize({ width, height: 844 });
    const noHorizontalScroll = await page.evaluate(
      () => document.documentElement.scrollWidth <= window.innerWidth + 1,
    );
    expect(noHorizontalScroll, `viewport ${width}px`).toBe(true);
  }
  await page.setViewportSize({ width: 360, height: 844 });
  const menu = page.getByRole("button", { name: "Open navigation" });
  await expect(menu).toBeVisible();
  await menu.click();
  await expect(page.locator(".acp-shell")).toHaveClass(/sidebar-open/);
  await expect(page.getByTestId("nav-sessions")).toBeVisible();
});
