import { mount, flushPromises } from "@vue/test-utils";
import { describe, expect, it, vi } from "vitest";
import Composer from "../../src/components/Composer.vue";
import { ApiError } from "../../src/lib/api";

describe("Composer", () => {
  it("FR-UI-TURN7 sends on Enter and clears a successful draft", async () => {
    const onSend = vi.fn().mockResolvedValue(undefined);
    const wrapper = mount(Composer, { props: { onSend } });
    const textarea = wrapper.find("textarea");
    await textarea.setValue("hello");
    await textarea.trigger("keydown", { key: "Enter" });
    await flushPromises();
    expect(onSend).toHaveBeenCalledWith("hello");
    expect((textarea.element as HTMLTextAreaElement).value).toBe("");
  });

  it("FR-UI-TURN7 does not send on Shift+Enter", async () => {
    const onSend = vi.fn().mockResolvedValue(undefined);
    const wrapper = mount(Composer, { props: { onSend } });
    const textarea = wrapper.find("textarea");
    await textarea.setValue("hello");
    await textarea.trigger("keydown", { key: "Enter", shiftKey: true });
    await flushPromises();
    expect(onSend).not.toHaveBeenCalled();
  });

  it("FR-UI-TURN7 ignores Enter during IME composition", async () => {
    const onSend = vi.fn().mockResolvedValue(undefined);
    const wrapper = mount(Composer, { props: { onSend } });
    const textarea = wrapper.find("textarea");
    await textarea.setValue("你好");
    await textarea.trigger("compositionstart");
    await textarea.trigger("keydown", { key: "Enter", isComposing: true });
    await flushPromises();
    expect(onSend).not.toHaveBeenCalled();
  });

  it("FR-UI-TURN4 keeps the draft when send fails", async () => {
    const onSend = vi.fn().mockRejectedValue(
      new ApiError({ status: 429, code: "queue_full", title: "Queue full", retry_after: 15 }),
    );
    const wrapper = mount(Composer, { props: { onSend } });
    const textarea = wrapper.find("textarea");
    await textarea.setValue("hello");
    await textarea.trigger("keydown", { key: "Enter" });
    await flushPromises();
    expect((textarea.element as HTMLTextAreaElement).value).toBe("hello");
    expect(wrapper.text()).toContain("会话队列已满");
    expect(wrapper.text()).toContain("queue_full");
  });

  it("FR-UI-TURN3 exposes a cancel action only when cancelable", () => {
    const wrapper = mount(Composer, { props: { cancelable: true, onCancel: vi.fn() } });
    expect(wrapper.text()).toContain("取消当前回合");
    expect(wrapper.text()).toContain("发送");
  });
});
