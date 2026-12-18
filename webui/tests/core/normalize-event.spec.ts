import { describe, expect, it } from "vitest";
import { normalizeEvent, outputText } from "../../src/core/reducer";

describe("normalizeEvent", () => {
  it("normalizes the Go uppercase envelope", () => {
    const event = normalizeEvent({
      ID: "evt_1",
      Seq: 7,
      SessionID: "sess_1",
      TurnID: "turn_1",
      Type: "turn.completed",
      OccurredAt: "2026-12-13T00:00:00Z",
      Data: { stop_reason: "end_turn" },
    });
    expect(event).toMatchObject({
      id: "evt_1",
      seq: 7,
      session_id: "sess_1",
      turn_id: "turn_1",
      type: "turn.completed",
    });
  });

  it("returns null for a frame without an id", () => {
    expect(normalizeEvent({ Type: "turn.completed", Seq: 1 })).toBeNull();
  });
});

it("preserves structured openui output", () => {
  expect(outputText({ openui: "root = Card([])" })).toBe("root = Card([])");
});
