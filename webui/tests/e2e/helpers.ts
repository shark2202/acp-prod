import { expect, test, type Page } from "@playwright/test";

export async function connect(page: Page, options: { remember?: boolean } = {}): Promise<void> {
  await page.goto("/");
  await expect(page.getByLabel("Bearer token")).toBeVisible();
  await page.getByLabel("Bearer token").fill("demo-token");
  if (options.remember) await page.getByRole("checkbox").check();
  await page.getByRole("button", { name: "连接" }).click();
  await expect(page.getByRole("heading", { name: "总览" })).toBeVisible();
}

export async function openSession(page: Page, id: string): Promise<void> {
  await page.goto(`/sessions/${id}`);
  await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
}
