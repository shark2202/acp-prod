import { createPinia, setActivePinia } from "pinia";
import { beforeEach, describe, expect, it } from "vitest";
import { useApprovalsStore } from "../../src/stores/approvals";
import { useEscalationsStore } from "../../src/stores/escalations";

function event(type: string, data: Record<string, unknown>): {
  id: string;
  seq: number;
  type: string;
  occurred_at: string;
  data: Record<string, unknown>;
} {
  return { id: `evt_${type}`, seq: 1, type, occurred_at: "2026-12-05T00:00:00Z", data };
}

describe("approvals store", () => {
  beforeEach(() => setActivePinia(createPinia()));

  it("FR-UI-APP4 removes an expired approval from the pending list", () => {
    const approvals = useApprovalsStore();
    approvals.filterStatus = "pending";
    approvals.items.push({
      id: "ap_1",
      session_id: "sess_1",
      kind: "permission",
      status: "pending",
    });
    approvals.applyEvent(event("approval.expired", { approval_id: "ap_1" }));
    expect(approvals.items).toHaveLength(0);
  });

  it("FR-UI-APP4 keeps decided approvals when viewing all", () => {
    const approvals = useApprovalsStore();
    approvals.filterStatus = "";
    approvals.items.push({
      id: "ap_1",
      session_id: "sess_1",
      kind: "permission",
      status: "pending",
    });
    approvals.applyEvent(event("approval.decided", { approval_id: "ap_1", decision: "approve" }));
    expect(approvals.items[0]?.status).toBe("approved");
  });
});

describe("escalations store", () => {
  beforeEach(() => setActivePinia(createPinia()));

  it("FR-UI-ESC4 removes resolved escalations from the open list", () => {
    const escalations = useEscalationsStore();
    escalations.filterStatus = "open";
    escalations.items.push({
      id: "esc_1",
      session_id: "sess_1",
      kind: "question",
      status: "awaiting_reply",
    });
    escalations.applyEvent(event("escalation.resolved", { escalation_id: "esc_1", resolution: "completed" }));
    expect(escalations.items).toHaveLength(0);
  });

  it("FR-UI-ESC4 marks replied escalations as awaiting_reply", () => {
    const escalations = useEscalationsStore();
    escalations.filterStatus = "";
    escalations.items.push({
      id: "esc_1",
      session_id: "sess_1",
      kind: "question",
      status: "open",
    });
    escalations.applyEvent(event("escalation.replied", { escalation_id: "esc_1" }));
    expect(escalations.items[0]?.status).toBe("awaiting_reply");
  });
});
