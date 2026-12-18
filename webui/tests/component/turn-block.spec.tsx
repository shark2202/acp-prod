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
        <TurnBlock turn={{ ...base, status: "running" }} onAction={() => undefined} toolProvider={{}} />
      </TestProviders>,
    );
    expect(screen.getByText("回合运行中…")).toBeInTheDocument();
  });

  it("renders markdown output", () => {
    render(
      <TestProviders>
        <TurnBlock turn={{ ...base, status: "succeeded", output: "**done**" }} onAction={() => undefined} toolProvider={{}} />
      </TestProviders>,
    );
    expect(screen.getByText("done")).toBeInTheDocument();
  });

  it("shows the degraded notice for a terminal empty output", () => {
    render(
      <TestProviders>
        <TurnBlock turn={{ ...base, status: "succeeded" }} onAction={() => undefined} toolProvider={{}} />
      </TestProviders>,
    );
    expect(screen.getByText("运行时未返回输出（G-02）")).toBeInTheDocument();
  });
});

describe("TurnBlock usage provenance", () => {
  const baseTurn = { id: "t1", status: "succeeded" as const, inputText: "hi", output: "ok", createdAt: new Date(0).toISOString() };
  it("renders reported token usage and computed cost", () => {
    render(
      <TestProviders>
        <TurnBlock turn={{ ...base, ...baseTurn, usage: { input_tokens: 1200, output_tokens: 30, tokens_reported: true, cost_usd: 0.5, cost_status: "ok", currency: "USD" } }} onAction={() => undefined} toolProvider={{}} />
      </TestProviders>,
    );
    expect(screen.getByTestId("turn-usage").textContent).not.toContain("0 / 0");
    expect(screen.getByTestId("turn-usage").textContent).toMatch(/1[,.]?200/);
    expect(screen.getByTestId("turn-cost").textContent).toBe("$0.50");
  });
  it("shows 未上报 for unreported usage instead of 0/0", () => {
    render(
      <TestProviders>
        <TurnBlock turn={{ ...base, ...baseTurn, usage: { input_tokens: 0, output_tokens: 0, tokens_reported: false, cost_status: "unreported_tokens", cost_usd: null } }} onAction={() => undefined} toolProvider={{}} />
      </TestProviders>,
    );
    expect(screen.getByTestId("turn-usage").textContent).toBe("未上报");
    expect(screen.getByTestId("turn-cost").textContent).toBe("不可计算");
  });
  it("shows explicit text when pricing is missing or invalid", () => {
    const { unmount } = render(
      <TestProviders>
        <TurnBlock turn={{ ...base, ...baseTurn, usage: { input_tokens: 10, output_tokens: 5, tokens_reported: true, cost_status: "no_pricing", cost_usd: null } }} onAction={() => undefined} toolProvider={{}} />
      </TestProviders>,
    );
    expect(screen.getByTestId("turn-cost").textContent).toBe("无价目表");
    unmount();
    render(
      <TestProviders>
        <TurnBlock turn={{ ...base, ...baseTurn, usage: { input_tokens: 10, output_tokens: 5, tokens_reported: true, cost_status: "invalid_pricing", cost_usd: null } }} onAction={() => undefined} toolProvider={{}} />
      </TestProviders>,
    );
    expect(screen.getByTestId("turn-cost").textContent).toBe("价目表非法");
  });
});
