import { describe, expect, it } from "vitest";
import { createLibrary, defineComponent } from "@openuidev/react-lang";
import { z } from "zod/v4";
import { detectOpenUI } from "../../src/openui/detect";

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

describe("detectOpenUI", () => {
  it("detects a bare OpenUI program", () => {
    expect(detectOpenUI('root = Stack([Text("hello")])', library)).toEqual({
      kind: "openui",
      lang: 'root = Stack([Text("hello")])',
    });
  });

  it("extracts a fenced openui block", () => {
    expect(detectOpenUI('before\n```openui\nroot = Stack([Text("hi")])\n```\nafter', library)).toEqual({
      kind: "openui",
      lang: 'root = Stack([Text("hi")])',
    });
  });

  it("reads an object output field", () => {
    expect(detectOpenUI({ openui: 'root = Stack([Text("hi")])' }, library)).toEqual({
      kind: "openui",
      lang: 'root = Stack([Text("hi")])',
    });
  });

  it("falls back to markdown for prose", () => {
    expect(detectOpenUI("Hello **world**", library)).toEqual({
      kind: "markdown",
      text: "Hello **world**",
    });
  });

  it("falls back when the program has no root", () => {
    expect(detectOpenUI('x = Text("hi")', library).kind).toBe("markdown");
  });
});
