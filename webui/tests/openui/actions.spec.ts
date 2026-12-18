import { describe, expect, it, vi } from "vitest";
import { createToolProvider, handleGeneratedAction } from "../../src/openui/actions";

const client = {
  decideApproval: vi.fn().mockResolvedValue({}),
  replyEscalation: vi.fn().mockResolvedValue({}),
  suspendSession: vi.fn().mockResolvedValue({}),
  resumeSession: vi.fn().mockResolvedValue({}),
};

describe("openui actions", () => {
  it("FR-UI-GEN2 rejects invalid approval arguments", async () => {
    const provider = createToolProvider(() => client as never, () => true);
    await expect(provider.approval_decide!({ approvalId: "", decision: "maybe" })).rejects.toThrow(
      "Invalid approval_decide arguments",
    );
  });

  it("FR-UI-GEN2 checks scopes before calling the API", async () => {
    const provider = createToolProvider(() => client as never, () => false);
    await expect(
      provider.approval_decide!({ approvalId: "a1", decision: "approve" }),
    ).rejects.toThrow("Missing approvals:write scope");
    expect(client.decideApproval).not.toHaveBeenCalled();
  });

  it("FR-UI-GEN2 routes navigation actions through the context", async () => {
    const acp = {
      decideApproval: vi.fn(),
      replyEscalation: vi.fn(),
      openSession: vi.fn(),
      openInspector: vi.fn(),
      sendMessage: vi.fn(),
      toast: vi.fn(),
    };
    await handleGeneratedAction(
      { type: "OpenSession", params: { sessionId: "s1" }, humanFriendlyMessage: "", formState: {} } as never,
      acp,
    );
    expect(acp.openSession).toHaveBeenCalledWith("s1");
  });
});
