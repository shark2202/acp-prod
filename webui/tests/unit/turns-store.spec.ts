import { createPinia, setActivePinia } from "pinia";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { EventEnvelope } from "../../src/types";
import { useAuthStore } from "../../src/stores/auth";
import { useTurnsStore } from "../../src/stores/turns";

function queuedEvent(): EventEnvelope {
  return {
    id: "evt_1",
    seq: 1,
    session_id: "sess_1",
    turn_id: "turn_1",
    type: "turn.queued",
    occurred_at: "2026-12-06T00:00:00Z",
    data: {},
  };
}

describe("turns store", () => {
  beforeEach(() => {
    setActivePinia(createPinia());
  });

  it("does not duplicate a sent turn when the queued SSE event wins the race", async () => {
    const auth = useAuthStore();
    auth.token = "test-token";
    auth.baseUrl = "http://example.test";
    auth.phase = "connected";
    const turns = useTurnsStore();

    vi.spyOn(auth, "client").mockReturnValue({
      createTurn: async () => {
        // The runtime emits turn.queued before the POST response reaches the
        // browser. The event reducer therefore already knows the real id.
        turns.applyEvent(queuedEvent());
        return { turn_id: "turn_1" };
      },
    } as never);

    await turns.send("sess_1", "几点了");

    const list = turns.turnsFor("sess_1");
    expect(list.filter((turn) => turn.id === "turn_1")).toHaveLength(1);
    expect(list[0]).toMatchObject({ id: "turn_1", inputText: "几点了" });
  });
});
