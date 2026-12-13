import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { TestProviders } from "../helpers/providers";
import { AcpUiProvider } from "../../src/openui/acpContext";
import { AssistantMessage } from "../../src/app/features/chat/AssistantMessage";

function setup(output: string, decideApproval = vi.fn()) {
  render(
    <TestProviders>
      <AcpUiProvider
        actions={{
          decideApproval,
          replyEscalation: vi.fn(),
          openSession: vi.fn(),
          openInspector: vi.fn(),
          sendMessage: vi.fn(),
          toast: vi.fn(),
        }}
      >
        <AssistantMessage output={output} onAction={vi.fn()} toolProvider={{}} />
      </AcpUiProvider>
    </TestProviders>,
  );
  return { decideApproval };
}

describe("AssistantMessage", () => {
  it("FR-UI-GEN1 renders valid OpenUI Lang", () => {
    setup('root = Card([MarkDownRenderer("Generated text")])');
    expect(screen.getByText("Generated text")).toBeInTheDocument();
  });

  it("FR-UI-GEN1 falls back to Markdown", () => {
    setup("plain **markdown** text");
    expect(screen.getByText("markdown")).toBeInTheDocument();
  });

  it("FR-UI-GEN2 renders an approval card and approves through the context", async () => {
    const { decideApproval } = setup(
      'root = Card([ApprovalCard("ap_1", "tool", "write_file", "demo", "medium")])',
    );
    await userEvent.click(screen.getByRole("button", { name: "批准" }));
    expect(decideApproval).toHaveBeenCalledWith("ap_1", "approve");
  });
});
