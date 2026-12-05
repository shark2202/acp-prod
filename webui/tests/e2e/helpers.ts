import { expect, test, type Page } from "@playwright/test";

export async function connect(page: Page, options: { remember?: boolean } = {}): Promise<void> {
  await page.goto("/");
  await expect(page.getByTestId("token")).toBeVisible();
  await page.getByTestId("token").fill("demo-token");
  if (options.remember) {
    await page.getByRole("checkbox").check();
  }
  await page.getByTestId("connect-submit").click();
  await expect(page.getByRole("heading", { name: "总览", level: 1 })).toBeVisible();
}

export async function openSession(page: Page, id: string): Promise<void> {
  await page.goto(`/sessions/${id}`);
  await expect(page.getByTestId("session-status")).toBeVisible();
}
