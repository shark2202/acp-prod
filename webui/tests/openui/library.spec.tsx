import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { AcpUiProvider } from "../../src/openui/acpContext";
import { I18nProvider } from "../../src/i18n/context";
import { ApprovalCardView, EscalationCardView } from "../../src/openui/acpLibrary";

function wrap(node: React.ReactNode, overrides = {}) {
  const actions = {
    decideApproval: vi.fn().mockResolvedValue(undefined),
    replyEscalation: vi.fn().mockResolvedValue(undefined),
    openSession: vi.fn(),
    openInspector: vi.fn(),
    sendMessage: vi.fn(),
    toast: vi.fn(),
    ...overrides,
  };
  render(
    <I18nProvider locale="zh-CN" setLocale={() => undefined}>
      <AcpUiProvider actions={actions}>{node}</AcpUiProvider>
    </I18nProvider>,
  );
  return actions;
}

describe("ACP OpenUI components", () => {
  it("approves an approval through the context", async () => {
    const actions = wrap(
      <ApprovalCardView
        props={{
          approvalId: "a1",
          kind: "tool",
          tool: "write_file",
          summary: "Write src/app.ts",
          risk: "medium",
        }}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: "批准" }));
    expect(actions.decideApproval).toHaveBeenCalledWith("a1", "approve");
  });

  it("replies to an escalation through the context", async () => {
    const actions = wrap(
      <EscalationCardView props={{ escalationId: "e1", kind: "ask", status: "open", question: "Continue?" }} />,
    );
    await userEvent.type(screen.getByPlaceholderText("输入回复…"), "yes");
    await userEvent.click(screen.getByRole("button", { name: "回复" }));
    expect(actions.replyEscalation).toHaveBeenCalledWith("e1", "yes");
  });
});
