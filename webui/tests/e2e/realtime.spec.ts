import { expect, test } from "@playwright/test";
import { connect, openSession } from "./helpers";

test.beforeEach(async ({ request }) => {
  await request.post("/__test__/reset");
});

test("FR-UI-RT3 handles a server resync without silently continuing", async ({ page }) => {
  await connect(page, { remember: true });
  await page.getByTestId("nav-events").click();
  await expect(page.getByRole("heading", { name: "事件", level: 2 })).toBeVisible();
  await page.request.post("/__test__/resync");
  await expect(page.getByText("事件缺口", { exact: false })).toBeVisible();
});

test("FR-UI-RT6 FR-UI-RT7 shows live events and a stream status", async ({ page }) => {
  await connect(page, { remember: true });
  await openSession(page, "sess_run");
  await page.getByTestId("composer").fill("event inspector check");
  await page.getByTestId("send").click();
  await expect(page.getByText("这是模拟的流式回复。")).toBeVisible({ timeout: 10_000 });
  await page.getByTestId("nav-events").click();
  await expect(page.getByText("turn.output.delta").first()).toBeVisible();
  await expect(page.getByText("实时已连接").first()).toBeVisible();
  await page.getByTestId("pause-events").click();
  await expect(page.getByText("已暂停快照")).toBeVisible();
});
