import { beforeEach, describe, expect, it, vi } from "vitest";
import { useApprovalsStore } from "../../src/state/approvals";
import { useEscalationsStore } from "../../src/state/escalations";
import { useAuthStore } from "../../src/state/auth";

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json" },
  });
}

describe("inbox stores", () => {
  beforeEach(() => {
    useApprovalsStore.getState().clear();
    useEscalationsStore.getState().clear();
    useAuthStore.setState({
      connected: true,
      token: "tok",
      baseUrl: "http://127.0.0.1:8080",
      scopes: ["admin:*"],
    });
  });

  it("loads pending approvals and removes a decided item", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn()
        .mockResolvedValueOnce(jsonResponse({ data: [{ id: "a1", session_id: "s1", kind: "tool", status: "pending" }] }))
        .mockResolvedValueOnce(jsonResponse({ id: "a1", status: "approved" })),
    );
    await useApprovalsStore.getState().load("pending");
    expect(useApprovalsStore.getState().items).toHaveLength(1);
    await useApprovalsStore.getState().decide("a1", "approve");
    expect(useApprovalsStore.getState().items).toHaveLength(0);
  });

  it("counts open escalations", () => {
    useEscalationsStore.setState({
      items: [
        { id: "e1", session_id: "s1", kind: "ask", status: "open" },
        { id: "e2", session_id: "s1", kind: "ask", status: "resolved" },
      ],
    });
    expect(useEscalationsStore.getState().openCount()).toBe(1);
  });
});
