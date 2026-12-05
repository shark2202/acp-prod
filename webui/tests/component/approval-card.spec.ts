import { mount, flushPromises } from "@vue/test-utils";
import { describe, expect, it, vi } from "vitest";
import ApprovalCard from "../../src/components/ApprovalCard.vue";

const routerStub = { RouterLink: { template: "<a><slot /></a>" } };

function approval(expires: string, status = "pending") {
  return {
    id: "ap_1",
    session_id: "sess_1",
    turn_id: "turn_1",
    kind: "permission",
    status,
    request: { tool: "run_tests", risk: "high" },
    expires_at: expires,
    created_at: "2026-12-05T00:00:00Z",
  };
}

describe("ApprovalCard", () => {
  it("FR-UI-APP2 renders tool, risk, context and countdown", () => {
    const wrapper = mount(ApprovalCard, {
      props: { approval: approval("2099-01-01T00:00:00Z") },
      global: { stubs: routerStub },
    });
    expect(wrapper.text()).toContain("run_tests");
    expect(wrapper.text()).toContain("风险 high");
    expect(wrapper.text()).toContain("sess_1");
    expect(wrapper.text()).toContain("剩余");
  });

  it("FR-UI-APP3 emits approve and deny when pending", async () => {
    const wrapper = mount(ApprovalCard, {
      props: { approval: approval("2099-01-01T00:00:00Z") },
      global: { stubs: routerStub },
    });
    const buttons = wrapper.findAll("button");
    await buttons.find((button) => button.text() === "批准")!.trigger("click");
    await buttons.find((button) => button.text() === "拒绝")!.trigger("click");
    expect(wrapper.emitted("decide")).toEqual([["approve"], ["deny"]]);
  });

  it("FR-UI-APP3 disables decisions after expiry", async () => {
    const wrapper = mount(ApprovalCard, {
      props: { approval: approval("2000-01-01T00:00:00Z") },
      global: { stubs: routerStub },
    });
    await flushPromises();
    const buttons = wrapper.findAll("button");
    expect(buttons.every((button) => button.attributes("disabled") !== undefined)).toBe(true);
    expect(wrapper.text()).toContain("已过期");
  });

  it("FR-UI-APP3 disables decisions for non-pending states", () => {
    const wrapper = mount(ApprovalCard, {
      props: { approval: approval("2099-01-01T00:00:00Z", "approved") },
      global: { stubs: routerStub },
    });
    const buttons = wrapper.findAll("button");
    expect(buttons.every((button) => button.attributes("disabled") !== undefined)).toBe(true);
  });
});
