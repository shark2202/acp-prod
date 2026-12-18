import { beforeEach, describe, expect, it } from "vitest";
import { useEventsStore } from "../../src/state/events";

function frame(seq: number, type = "turn.completed") {
  return {
    id: String(seq),
    event: type,
    data: JSON.stringify({
      ID: `evt_${seq}`,
      Seq: seq,
      SessionID: "sess_1",
      TurnID: "turn_1",
      Type: type,
      OccurredAt: "2026-12-13T00:00:00Z",
      Data: {},
    }),
  };
}

describe("events store", () => {
  beforeEach(() => {
    useEventsStore.getState().clearBuffer();
    useEventsStore.setState({ paused: false, cursor: 0, resyncToken: 0, lastResync: null });
  });

  it("deduplicates by event id and keeps the max cursor", () => {
    useEventsStore.getState().ingest(frame(1));
    useEventsStore.getState().ingest(frame(1));
    useEventsStore.getState().ingest(frame(2));
    expect(useEventsStore.getState().buffer).toHaveLength(2);
    expect(useEventsStore.getState().dedupDropped).toBe(1);
    expect(useEventsStore.getState().cursor).toBe(2);
  });

  it("records malformed frames as dead letters", () => {
    useEventsStore.getState().ingest({ data: "not-json" });
    expect(useEventsStore.getState().deadLetters).toHaveLength(1);
  });

  it("increments resyncToken on resync", () => {
    useEventsStore.getState().noteResync({ reason: "gap_too_old", last_seq: 9 });
    expect(useEventsStore.getState().resyncToken).toBe(1);
    expect(useEventsStore.getState().lastResync?.reason).toBe("gap_too_old");
  });

  it("clears the resync banner while keeping the token", () => {
    useEventsStore.getState().noteResync({ reason: "gap_too_old", last_seq: 9 });
    useEventsStore.getState().clearResync();
    expect(useEventsStore.getState().lastResync).toBeNull();
    expect(useEventsStore.getState().resyncToken).toBe(1);
  });
});
