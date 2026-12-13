import { describe, expect, it } from "vitest";
import {
  applySessionEvent,
  applyTurnEvent,
  emptyTurnView,
  inputText,
  normalizeEvent,
  turnFromApi,
} from "../../src/core/reducer";
import type { EventEnvelope, Session } from "../../src/core/types";

function event(type: string, data: Record<string, unknown> = {}, extra: Partial<EventEnvelope> = {}): EventEnvelope {
  return {
    id: `evt_${type}`,
    seq: 1,
    type,
    occurred_at: "2026-12-05T00:00:00Z",
    data,
    ...extra,
  };
}

describe("normalizeEvent", () => {
  it("FR-UI-RT1 accepts the documented lowercase envelope", () => {
    const normalized = normalizeEvent({
      id: "evt_1",
      seq: 10,
      type: "turn.queued",
      occurred_at: "2026-12-05T00:00:00Z",
      session_id: "sess_1",
      turn_id: "turn_1",
      data: { text: "hi" },
    });
    expect(normalized).toMatchObject({ id: "evt_1", seq: 10, type: "turn.queued", session_id: "sess_1" });
  });

  it("FR-UI-RT1 normalizes the runtime's uppercase Go envelope", () => {
    const normalized = normalizeEvent({
      ID: "evt_2",
      Seq: 11,
      Type: "turn.started",
      OccurredAt: "2026-12-05T00:00:01Z",
      SessionID: "sess_1",
      TurnID: "turn_1",
      Data: { text: "hi" },
    });
    expect(normalized).toMatchObject({
      id: "evt_2",
      seq: 11,
      type: "turn.started",
      session_id: "sess_1",
      turn_id: "turn_1",
    });
  });

  it("FR-UI-RT6 NFR-UI-REL1 drops frames without id/seq/type", () => {
    expect(normalizeEvent({ type: "turn.queued" })).toBeNull();
    expect(normalizeEvent("not json")).toBeNull();
  });
});

describe("applyTurnEvent", () => {
  it("FR-UI-TURN2 appends deltas and completes with usage and stop_reason", () => {
    let view = emptyTurnView("sess_1", "turn_1", "queued");
    view = applyTurnEvent(view, event("turn.started"))!;
    expect(view.status).toBe("running");
    view = applyTurnEvent(view, event("turn.output.delta", { text: "hello " }))!;
    view = applyTurnEvent(view, event("turn.output.delta", { text: "world" }))!;
    view = applyTurnEvent(
      view,
      event("turn.completed", { stop_reason: "end_turn", input_tokens: 3, output_tokens: 4 }),
    )!;
    expect(view.status).toBe("succeeded");
    expect(view.output).toBe("hello world");
    expect(view.stopReason).toBe("end_turn");
    expect(view.usage).toMatchObject({ input_tokens: 3, output_tokens: 4 });
    expect(view.degraded).toBe(false);
  });

  it("FR-UI-TURN2 upserts tool calls by id", () => {
    let view = emptyTurnView("sess_1", "turn_1", "running");
    view = applyTurnEvent(
      view,
      event("turn.tool.started", { tool_call_id: "tool_1", title: "read", kind: "read" }),
    )!;
    view = applyTurnEvent(
      view,
      event("turn.tool.completed", { tool_call_id: "tool_1", status: "completed", output_summary: "ok" }),
    )!;
    expect(view.tools).toHaveLength(1);
    expect(view.tools[0]).toMatchObject({ id: "tool_1", status: "completed", outputSummary: "ok" });
  });

  it("FR-UI-TURN9 marks a terminal turn with no body as degraded", () => {
    let view = emptyTurnView("sess_1", "turn_1", "running");
    view = applyTurnEvent(view, event("turn.completed", { stop_reason: "end_turn" }))!;
    expect(view.degraded).toBe(true);
  });

  it("FR-UI-TURN3 maps cancelled and failed terminal states", () => {
    const cancelled = applyTurnEvent(emptyTurnView("s", "t", "running"), event("turn.cancelled"))!;
    expect(cancelled.status).toBe("cancelled");
    const failed = applyTurnEvent(
      emptyTurnView("s", "t", "running"),
      event("turn.failed", { code: "turn_timeout" }),
    )!;
    expect(failed.status).toBe("failed");
    expect(failed.error).toMatchObject({ code: "turn_timeout" });
  });
});

describe("applySessionEvent", () => {
  const base: Session = {
    id: "sess_1",
    agent_id: "agent_1",
    status: "running",
    updated_at: "2026-12-05T00:00:00Z",
  };

  it("FR-UI-SESS3 applies parked wait_reason", () => {
    const next = applySessionEvent(base, event("session.parked", { wait_reason: "permission" }))!;
    expect(next.status).toBe("waiting");
    expect(next.wait_reason).toBe("permission");
  });

  it("FR-UI-SESS3 handles failed and suspended, including the unregistered suspended event", () => {
    expect(applySessionEvent(base, event("session.failed", { code: "agent_crashed" }))).toMatchObject({
      status: "failed",
      last_error: "agent_crashed",
    });
    expect(applySessionEvent(base, event("session.suspended"))).toMatchObject({ status: "suspended" });
  });

  it("FR-UI-SESS3 ignores unrelated events", () => {
    expect(applySessionEvent(base, event("turn.started"))).toBeNull();
  });
});

describe("turnFromApi", () => {
  it("FR-UI-TURN6 reads Go's uppercase TurnInput keys and terminal metadata", () => {
    const view = turnFromApi({
      id: "turn_1",
      session_id: "sess_1",
      status: "succeeded",
      source: "api",
      input: { Text: "hello", Source: "api" },
      output: "",
      queued_at: "2026-12-05T00:00:00Z",
      ended_at: "2026-12-05T00:00:01Z",
    });
    expect(inputText(view.rawTurn?.input)).toBe("hello");
    expect(view.inputText).toBe("hello");
    expect(view.degraded).toBe(true);
  });
});
