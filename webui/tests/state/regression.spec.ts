import { beforeEach, describe, expect, it, vi } from "vitest";
import { useApprovalsStore } from "../../src/state/approvals";
import { useAuthStore } from "../../src/state/auth";
import { useEscalationsStore } from "../../src/state/escalations";
import { useEventsStore } from "../../src/state/events";
import { useTurnsStore } from "../../src/state/turns";
import "../../src/state/dispatch";

function frame(id: string, seq: number, type: string, payload: Record<string, unknown> = {}) {
  return {
    id: String(seq),
    event: type,
    data: JSON.stringify({
      ID: id,
      Seq: seq,
      Type: type,
      OccurredAt: "2026-12-13T00:00:00Z",
      SessionID: "sess_1",
      TurnID: "turn_1",
      Data: payload,
    }),
  };
}

function envelope(type: string, data: Record<string, unknown>) {
  return { id: `evt_${type}`, seq: 1, type, occurred_at: "2026-12-13T00:00:00Z", data };
}

describe("events store regressions", () => {
  beforeEach(() => {
    useEventsStore.getState().clearBuffer();
    useEventsStore.setState({ paused: false, cursor: 0, dedupDropped: 0, bufferDropped: 0, unknownCount: 0 });
  });

  it("FR-UI-RT1 ingests uppercase envelopes and dispatches turn state", () => {
    useTurnsStore.setState({
      bySession: {
        sess_1: [
          {
            id: "turn_1",
            sessionId: "sess_1",
            status: "queued",
            inputText: "hi",
            output: "",
            thinking: "",
            tools: [],
            plan: [],
          },
        ],
      },
      stateBySession: {},
      sending: {},
    });
    useEventsStore.getState().ingest(frame("evt_1", 1, "turn.started", { source: "api" }));
    expect(useEventsStore.getState().buffer[0]).toMatchObject({ id: "evt_1", type: "turn.started" });
    expect(useEventsStore.getState().cursor).toBe(1);
    expect(useTurnsStore.getState().turnsFor("sess_1")[0]).toMatchObject({ id: "turn_1", status: "running" });
  });

  it("FR-UI-TURN5 deduplicates by event.id", () => {
    useEventsStore.getState().ingest(frame("evt_1", 1, "turn.queued"));
    useEventsStore.getState().ingest(frame("evt_1", 1, "turn.queued"));
    expect(useEventsStore.getState().buffer).toHaveLength(1);
    expect(useEventsStore.getState().dedupDropped).toBe(1);
  });

  it("NFR-UI-OBS1 counts unknown event types but keeps them in the inspector", () => {
    useEventsStore.getState().ingest(frame("evt_2", 2, "mystery.event", { x: 1 }));
    expect(useEventsStore.getState().unknownCount).toBe(1);
    expect(useEventsStore.getState().buffer[0]?.type).toBe("mystery.event");
  });

  it("NFR-UI-OBS1 records malformed frames as dead letters", () => {
    useEventsStore.getState().ingest({ id: "x", event: "turn.queued", data: "not json" });
    expect(useEventsStore.getState().deadLetters).toHaveLength(1);
  });

  it("FR-UI-RT2 bounds the event buffer and counts drops", () => {
    for (let i = 1; i <= 5_005; i += 1) {
      useEventsStore.getState().ingest({
        id: String(i),
        event: "mystery.event",
        data: JSON.stringify({
          ID: `evt_${i}`,
          Seq: i,
          Type: "mystery.event",
          OccurredAt: "2026-12-13T00:00:00Z",
        }),
      });
    }
    expect(useEventsStore.getState().buffer).toHaveLength(5_000);
    expect(useEventsStore.getState().bufferDropped).toBeGreaterThan(0);
  });
});

describe("inbox store regressions", () => {
  beforeEach(() => {
    useApprovalsStore.setState({ items: [], filterStatus: "pending" });
    useEscalationsStore.setState({ items: [], filterStatus: "open" });
  });

  it("FR-UI-APP4 removes an expired approval from the pending list", () => {
    useApprovalsStore.setState({
      filterStatus: "pending",
      items: [{ id: "ap_1", session_id: "sess_1", kind: "permission", status: "pending" }],
    });
    useApprovalsStore.getState().applyEvent(envelope("approval.expired", { approval_id: "ap_1" }));
    expect(useApprovalsStore.getState().items).toHaveLength(0);
  });

  it("FR-UI-APP4 keeps decided approvals when viewing all", () => {
    useApprovalsStore.setState({
      filterStatus: "",
      items: [{ id: "ap_1", session_id: "sess_1", kind: "permission", status: "pending" }],
    });
    useApprovalsStore.getState().applyEvent(envelope("approval.decided", { approval_id: "ap_1", decision: "approve" }));
    expect(useApprovalsStore.getState().items[0]?.status).toBe("approved");
  });

  it("FR-UI-ESC4 removes resolved escalations from the open list", () => {
    useEscalationsStore.setState({
      filterStatus: "open",
      items: [{ id: "esc_1", session_id: "sess_1", kind: "question", status: "awaiting_reply" }],
    });
    useEscalationsStore.getState().applyEvent(envelope("escalation.resolved", { escalation_id: "esc_1", resolution: "completed" }));
    expect(useEscalationsStore.getState().items).toHaveLength(0);
  });

  it("FR-UI-ESC4 marks replied escalations as awaiting_reply", () => {
    useEscalationsStore.setState({
      filterStatus: "",
      items: [{ id: "esc_1", session_id: "sess_1", kind: "question", status: "open" }],
    });
    useEscalationsStore.getState().applyEvent(envelope("escalation.replied", { escalation_id: "esc_1" }));
    expect(useEscalationsStore.getState().items[0]?.status).toBe("awaiting_reply");
  });
});

describe("turns store regressions", () => {
  it("does not duplicate a sent turn when the queued SSE event wins the race", async () => {
    useTurnsStore.setState({ bySession: {}, stateBySession: {}, sending: {} });
    useAuthStore.setState({ token: "test-token", baseUrl: "http://example.test", phase: "connected" });
    vi.spyOn(useAuthStore.getState(), "client").mockReturnValue({
      createTurn: async () => {
        useTurnsStore.getState().applyEvent({
          id: "evt_1",
          seq: 1,
          session_id: "sess_1",
          turn_id: "turn_1",
          type: "turn.queued",
          occurred_at: "2026-12-13T00:00:00Z",
          data: {},
        });
        return { turn_id: "turn_1" };
      },
    } as never);

    await useTurnsStore.getState().send("sess_1", "几点了");

    const list = useTurnsStore.getState().turnsFor("sess_1");
    expect(list.filter((turn) => turn.id === "turn_1")).toHaveLength(1);
    expect(list[0]).toMatchObject({ id: "turn_1", inputText: "几点了" });
  });
});
