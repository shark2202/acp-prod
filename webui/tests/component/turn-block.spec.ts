import { mount } from "@vue/test-utils";
import { describe, expect, it } from "vitest";
import TurnBlock from "../../src/components/TurnBlock.vue";
import StatusChip from "../../src/components/StatusChip.vue";
import type { TurnView } from "../../src/types";

function turn(partial: Partial<TurnView>): TurnView {
  return {
    id: "turn_1",
    sessionId: "sess_1",
    status: "succeeded",
    inputText: "hello",
    output: "",
    thinking: "",
    tools: [],
    plan: [],
    ...partial,
  };
}

describe("TurnBlock", () => {
  it("FR-UI-TURN8 sanitizes agent output before rendering", () => {
    const wrapper = mount(TurnBlock, {
      props: {
        turn: turn({ output: '<img src=x onerror="alert(1)">\n\n**safe**' }),
      },
    });
    expect(wrapper.find("img").exists()).toBe(false);
    expect(wrapper.find("[onerror]").exists()).toBe(false);
    expect(wrapper.text()).toContain("safe");
  });

  it("FR-UI-TURN9 shows an honest degraded note without fake text", () => {
    const wrapper = mount(TurnBlock, {
      props: { turn: turn({ status: "succeeded", output: "", degraded: true }) },
    });
    expect(wrapper.text()).toContain("未提供流式内容");
    expect(wrapper.text()).toContain("不生成占位文本");
  });

  it("FR-UI-TURN2 renders output, tools, plan, stop reason and usage", () => {
    const wrapper = mount(TurnBlock, {
      props: {
        turn: turn({
          output: "done",
          tools: [{ id: "tool_1", title: "read", kind: "read", status: "completed" }],
          plan: [{ text: "step 1", status: "done" }],
          stopReason: "end_turn",
          usage: { input_tokens: 1, output_tokens: 2 },
        }),
      },
    });
    expect(wrapper.text()).toContain("done");
    expect(wrapper.text()).toContain("read");
    expect(wrapper.text()).toContain("step 1");
    expect(wrapper.text()).toContain("end_turn");
    expect(wrapper.text()).toContain("1 / 2");
  });
});

describe("StatusChip", () => {
  it("FR-UI-SESS3 shows Chinese labels and raw unknown values", () => {
    expect(mount(StatusChip, { props: { status: "waiting" } }).text()).toContain("等待");
    expect(mount(StatusChip, { props: { status: "weird_state" } }).text()).toContain("weird_state");
  });
});
