import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import { TestProviders } from "../helpers/providers";
import { TurnBlock } from "../../src/app/features/chat/TurnBlock";

const base = {
  id: "t1",
  sessionId: "s1",
  inputText: "hello",
  output: "",
  thinking: "",
  tools: [],
  plan: [],
};

describe("TurnBlock", () => {
  it("renders a running state", () => {
    render(
      <TestProviders>
        <TurnBlock turn={{ ...base, status: "running" }} />
      </TestProviders>,
    );
    expect(screen.getByText("回合运行中…")).toBeInTheDocument();
  });

  it("renders markdown output", () => {
    render(
      <TestProviders>
        <TurnBlock turn={{ ...base, status: "succeeded", output: "**done**" }} />
      </TestProviders>,
    );
    expect(screen.getByText("done")).toBeInTheDocument();
  });

  it("shows the degraded notice for a terminal empty output", () => {
    render(
      <TestProviders>
        <TurnBlock turn={{ ...base, status: "succeeded" }} />
      </TestProviders>,
    );
    expect(screen.getByText("运行时未返回输出（G-02）")).toBeInTheDocument();
  });
});
