import { createPinia, setActivePinia } from "pinia";
import { beforeEach, describe, expect, it } from "vitest";
import { useEventsStore } from "../../src/stores/events";
import { useTurnsStore } from "../../src/stores/turns";

function frame(id: string, seq: number, type: string, payload: Record<string, unknown> = {}): {
  id: string;
  event: string;
  data: string;
} {
  return {
    id: String(seq),
    event: type,
    data: JSON.stringify({
      ID: id,
      Seq: seq,
      Type: type,
      OccurredAt: "2026-12-05T00:00:00Z",
      SessionID: "sess_1",
      TurnID: "turn_1",
      Data: payload,
    }),
  };
}

describe("events store", () => {
  beforeEach(() => {
    setActivePinia(createPinia());
  });

  it("FR-UI-RT1 ingests uppercase envelopes and dispatches turn state", () => {
    const events = useEventsStore();
    const turns = useTurnsStore();
    events.ingest(frame("evt_1", 1, "turn.queued", { source: "api" }));
    expect(events.buffer[0]).toMatchObject({ id: "evt_1", type: "turn.queued" });
    expect(events.cursor).toBe(1);
    expect(turns.turnsFor("sess_1")[0]).toMatchObject({ id: "turn_1", status: "queued" });
  });

  it("FR-UI-TURN5 deduplicates by event.id", () => {
    const events = useEventsStore();
    events.ingest(frame("evt_1", 1, "turn.queued"));
    events.ingest(frame("evt_1", 1, "turn.queued"));
    expect(events.buffer).toHaveLength(1);
    expect(events.dedupDropped).toBe(1);
  });

  it("FR-UI-RT2 bounds the event buffer and counts drops", () => {
    const events = useEventsStore();
    for (let i = 1; i <= 5_005; i += 1) {
      events.ingest({
        id: String(i),
        event: "mystery.event",
        data: JSON.stringify({
          ID: `evt_${i}`,
          Seq: i,
          Type: "mystery.event",
          OccurredAt: "2026-12-05T00:00:00Z",
        }),
      });
    }
    expect(events.buffer).toHaveLength(5_000);
    expect(events.bufferDropped).toBeGreaterThan(0);
  });

  it("FR-UI-RT6 NFR-UI-OBS1 counts unknown event types but keeps them in the inspector", () => {
    const events = useEventsStore();
    events.ingest(frame("evt_2", 2, "mystery.event", { x: 1 }));
    expect(events.unknownCount).toBe(1);
    expect(events.buffer[0]?.type).toBe("mystery.event");
  });

  it("FR-UI-RT6 records malformed frames as dead letters", () => {
    const events = useEventsStore();
    events.ingest({ id: "x", event: "turn.queued", data: "not json" });
    expect(events.deadLetters).toHaveLength(1);
  });
});
