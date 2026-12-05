import { mount, flushPromises } from "@vue/test-utils";
import { describe, expect, it, vi } from "vitest";
import EscalationCard from "../../src/components/EscalationCard.vue";

const routerStub = { RouterLink: { template: "<a><slot /></a>" } };

function escalation(status = "awaiting_reply") {
  return {
    id: "esc_1",
    session_id: "sess_1",
    kind: "question",
    status,
    question: "允许删除缓存吗？",
    reason: "需要人工确认",
    notifications: [{ channel: "email", status: "sent", at: "2026-12-05T00:00:00Z" }],
    created_at: "2026-12-05T00:00:00Z",
  };
}

describe("EscalationCard", () => {
  it("FR-UI-ESC2 renders question, reason, notifications and session", () => {
    const wrapper = mount(EscalationCard, {
      props: { escalation: escalation() },
      global: { stubs: routerStub },
    });
    expect(wrapper.text()).toContain("允许删除缓存吗？");
    expect(wrapper.text()).toContain("需要人工确认");
    expect(wrapper.text()).toContain("email");
    expect(wrapper.text()).toContain("sess_1");
  });

  it("FR-UI-ESC3 submits a human reply through onReply", async () => {
    const onReply = vi.fn().mockResolvedValue(undefined);
    const wrapper = mount(EscalationCard, {
      props: { escalation: escalation(), onReply },
      global: { stubs: routerStub },
    });
    await wrapper.find("textarea").setValue("可以，删除吧");
    await wrapper.find("button.btn-primary").trigger("click");
    await flushPromises();
    expect(onReply).toHaveBeenCalledWith("可以，删除吧");
    expect((wrapper.find("textarea").element as HTMLTextAreaElement).value).toBe("");
  });

  it("FR-UI-ESC2 renders terminal escalations as read-only", () => {
    const wrapper = mount(EscalationCard, {
      props: { escalation: escalation("resolved") },
      global: { stubs: routerStub },
    });
    expect(wrapper.text()).toContain("已结束，只读");
    expect(wrapper.find("textarea").exists()).toBe(false);
  });
});
