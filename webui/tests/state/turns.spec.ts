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

  it("buffers usage from a terminal event that arrives before the turns reload and merges it", async () => {
    // Fast-agent race: turn.completed arrives while the turn list is still
    // loading, so applyEvent cannot find the turn. Usage must not be dropped.
    useTurnsStore.getState().clear();
    const fetchMock = vi.fn(async (input: unknown) => {
      const url = String(input);
      if (url.includes("/turns/") ) {
        return jsonResponse({ id: "t1", session_id: "s1", status: "succeeded", input: [{ type: "text", text: "hi" }], output: "ok" });
      }
      return jsonResponse({ data: [{ id: "t1", session_id: "s1", status: "succeeded", input: [{ type: "text", text: "hi" }], output: "ok" }], next_cursor: "" });
    });
    vi.stubGlobal("fetch", fetchMock);
    useTurnsStore.getState().applyEvent({
      id: "e1",
      seq: 1,
      session_id: "s1",
      turn_id: "t1",
      type: "turn.completed",
      occurred_at: "2026-12-18T00:00:00Z",
      data: { stop_reason: "end_turn", input_tokens: 1, output_tokens: 2, tokens_reported: true, cost_status: "ok", cost_usd: 5e-06, currency: "USD" },
    });
    await vi.waitFor(() => {
      const turn = useTurnsStore.getState().turnsFor("s1").find((t) => t.id === "t1");
      expect(turn).toBeTruthy();
      expect(turn?.usage).toMatchObject({ input_tokens: 1, output_tokens: 2, tokens_reported: true, cost_status: "ok", cost_usd: 5e-06 });
    });
    expect(fetchMock).toHaveBeenCalled();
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
