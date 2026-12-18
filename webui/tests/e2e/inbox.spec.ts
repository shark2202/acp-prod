import { expect, test } from "@playwright/test";
import { connect } from "./helpers";

test.beforeEach(async ({ request }) => {
  await request.post("/__test__/reset");
});

test("FR-UI-APP1 FR-UI-APP2 FR-UI-APP3 approves a pending approval", async ({ page }) => {
  await connect(page);
  const nav = page.getByTestId("nav-approvals");
  await expect(nav).toContainText("2");
  await nav.click();
  await expect(page.getByRole("heading", { name: "待审批", level: 1 })).toBeVisible();
  await expect(page.getByText("run_tests").first()).toBeVisible();
  const card = page.getByTestId("approval-card").filter({ hasText: "run_tests" });
  await card.getByTestId("approve").click();
  await expect(card).toHaveCount(0);
  await expect(nav).toContainText("1");
});

test("FR-UI-ESC1 FR-UI-ESC2 FR-UI-ESC3 replies to an open escalation", async ({ page }) => {
  await connect(page);
  await expect(page.getByTestId("nav-escalations")).toContainText("1");
  await page.getByTestId("nav-escalations").click();
  await expect(page.getByRole("heading", { name: "升级", level: 1 })).toBeVisible();
  await expect(page.getByText("是否允许删除旧构建缓存？")).toBeVisible();
  const card = page.getByTestId("escalation-card");
  await card.getByRole("textbox").fill("允许删除");
  await page.getByTestId("escalation-reply").click();
  await expect(card).toContainText("awaiting_reply", { timeout: 10_000 });
});

test("FR-UI-OBS1 overview shows attention counts and links into the inboxes", async ({ page }) => {
  await connect(page);
  const approvalsCard = page.getByRole("link", { name: /待处理审批/ });
  await expect(approvalsCard).toContainText("2");
  const escalationsCard = page.getByRole("link", { name: /开放升级/ });
  await expect(escalationsCard).toContainText("1");
  await approvalsCard.click();
  await expect(page.getByRole("heading", { name: "待审批", level: 1 })).toBeVisible();
});
