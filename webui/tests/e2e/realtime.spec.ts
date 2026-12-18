import { expect, test } from "@playwright/test";
import { connect, openSession } from "./helpers";

test.beforeEach(async ({ request }) => {
  await request.post("/__test__/reset");
});

test("FR-UI-RT3 handles a server resync without silently continuing", async ({ page }) => {
  await connect(page, { remember: true });
  await page.getByRole("link", { name: "事件" }).click();
  await expect(page.getByRole("heading", { name: "事件检查器", level: 1 })).toBeVisible();
  await page.request.post("/__test__/resync");
  await expect(page.getByText("已重新同步事件")).toBeVisible();
});

test("FR-UI-RT6 FR-UI-RT7 shows live events and a stream status", async ({ page }) => {
  await connect(page, { remember: true });
  await openSession(page, "sess_run");
  await page.getByRole("textbox", { name: "发送" }).fill("event inspector check");
  await page.getByRole("button", { name: "发送" }).click();
  await expect(page.getByText("这是模拟的流式回复。")).toBeVisible({ timeout: 10_000 });
  await page.getByRole("link", { name: "事件" }).click();
  await expect(page.getByText("turn.output.delta").first()).toBeVisible();
  await expect(page.getByText("实时已连接").first()).toBeVisible();
  await page.getByRole("button", { name: "暂停" }).click();
  await expect(page.getByRole("button", { name: "继续" })).toBeVisible();
});
