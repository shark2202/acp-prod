import { beforeEach, describe, expect, it } from "vitest";
import { createLibrary, defineComponent } from "@openuidev/react-lang";
import { z } from "zod/v4";
import {
  buildOpenUIInstructions,
  hasOpenUIPrompt,
  markFullPromptInjected,
  shouldInjectFullPrompt,
  stripOpenUIPrompt,
  wrapOpenUIPrompt,
} from "../../src/openui/prompt";

const Text = defineComponent({
  name: "Text",
  description: "A paragraph",
  props: z.object({ value: z.string() }),
  component: () => null,
});

const Stack = defineComponent({
  name: "Stack",
  description: "A vertical stack",
  props: z.object({ children: z.array(z.unknown()) }),
  component: () => null,
});

const library = createLibrary({ root: "Stack", components: [Stack, Text] });

describe("openui prompt", () => {
  beforeEach(() => {
    localStorage.clear();
  });

  it("builds instructions containing the library components", () => {
    const prompt = buildOpenUIInstructions(library, "zh-CN");
    expect(prompt).toContain("Stack");
    expect(prompt).toContain("Text");
    expect(prompt.length).toBeGreaterThan(100);
  });

  it("FR-UI-GEN3 wraps and strips the injected block", () => {
    const wrapped = wrapOpenUIPrompt("PROMPT", "用户原文");
    expect(hasOpenUIPrompt(wrapped)).toBe(true);
    expect(stripOpenUIPrompt(wrapped)).toBe("用户原文");
  });

  it("FR-UI-GEN3 tracks the first full injection per session", () => {
    expect(shouldInjectFullPrompt("s1")).toBe(true);
    markFullPromptInjected("s1");
    expect(shouldInjectFullPrompt("s1")).toBe(false);
    expect(shouldInjectFullPrompt("s2")).toBe(true);
  });
});
