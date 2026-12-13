import { beforeEach, describe, expect, it, vi } from "vitest";
import { useAuthStore } from "../../src/state/auth";
import { useTurnsStore } from "../../src/state/turns";

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json" },
  });
}

describe("turns store", () => {
  beforeEach(() => {
    useTurnsStore.getState().clear();
    useAuthStore.setState({ connected: true, token: "tok", baseUrl: "http://127.0.0.1:8080" });
  });

  it("creates an optimistic sending turn and merges the 202 response", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse({ turn_id: "t1" }, 202)));
    const promise = useTurnsStore.getState().send("s1", "hello");
    expect(useTurnsStore.getState().turnsFor("s1")[0]?.status).toBe("sending");
    const turn = await promise;
    expect(turn.id).toBe("t1");
    expect(turn.status).toBe("queued");
  });

  it("applies a completed event and keeps output", () => {
    useTurnsStore.setState({
      bySession: { s1: [{ id: "t1", sessionId: "s1", status: "running", inputText: "hi", output: "", thinking: "", tools: [], plan: [] }] },
    });
    useTurnsStore.getState().applyEvent({
      id: "e1",
      seq: 1,
      session_id: "s1",
      turn_id: "t1",
      type: "turn.completed",
      occurred_at: "2026-12-13T00:00:00Z",
      data: { stop_reason: "end_turn" },
    });
    expect(useTurnsStore.getState().turnsFor("s1")[0]?.status).toBe("succeeded");
  });
});
