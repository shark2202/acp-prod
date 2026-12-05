import { expect, test } from "@playwright/test";
import { connect } from "./helpers";

test.beforeEach(async ({ request }) => {
  await request.post("/__test__/reset");
});

test("FR-UI-APP1 FR-UI-APP2 FR-UI-APP3 approves a pending approval", async ({ page }) => {
  await connect(page);
  await expect(page.getByTestId("nav-approvals").getByText("2")).toBeVisible();
  await page.getByTestId("nav-approvals").click();
  await expect(page.getByRole("heading", { name: "审批", level: 2 })).toBeVisible();
  await expect(page.getByText("run_tests").first()).toBeVisible();
  await page.getByTestId("approve").click();
  await expect(page.locator(".toast").getByText("已批准")).toBeVisible();
  await expect(page.getByText("run_tests")).toHaveCount(0);
  await expect(page.getByTestId("nav-approvals").getByText("1")).toBeVisible();
});

test("FR-UI-ESC1 FR-UI-ESC2 FR-UI-ESC3 replies to an open escalation", async ({ page }) => {
  await connect(page);
  await expect(page.getByTestId("nav-escalations").getByText("1")).toBeVisible();
  await page.getByTestId("nav-escalations").click();
  await expect(page.getByRole("heading", { name: "升级", level: 2 })).toBeVisible();
  await expect(page.getByRole("heading", { name: "是否允许删除旧构建缓存？" })).toBeVisible();
  await page.getByTestId("escalation-reply").fill("允许删除");
  await page.getByTestId("escalation-send").click();
  await expect(page.locator(".toast").getByText("回复已提交")).toBeVisible();
});

test("FR-UI-OBS1 overview shows attention counts and links into the inboxes", async ({ page }) => {
  await connect(page);
  await expect(page.getByTestId("stat-approvals").getByText("2")).toBeVisible();
  await expect(page.getByTestId("stat-escalations").getByText("1")).toBeVisible();
  await page.getByTestId("stat-approvals").click();
  await expect(page.getByRole("heading", { name: "审批", level: 2 })).toBeVisible();
});
