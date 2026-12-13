import { beforeEach, describe, expect, it, vi } from "vitest";
import { useAuthStore } from "../../src/state/auth";
import { useSessionsStore } from "../../src/state/sessions";

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json" },
  });
}

describe("sessions store", () => {
  beforeEach(() => {
    useSessionsStore.setState({
      items: [],
      current: null,
      nextCursor: "",
      hasMore: false,
      loading: false,
      loaded: false,
      error: null,
      filter: { status: "", agent_id: "" },
    });
    useAuthStore.setState({
      connected: true,
      token: "tok",
      baseUrl: "http://127.0.0.1:8080",
    });
  });

  it("loads and merges sessions", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        jsonResponse({
          data: [{ id: "s1", agent_id: "a1", status: "idle" }],
          next_cursor: "",
          has_more: false,
        }),
      ),
    );
    await useSessionsStore.getState().load(true);
    expect(useSessionsStore.getState().items).toHaveLength(1);
    expect(useSessionsStore.getState().loaded).toBe(true);
  });

  it("applies a session event to the list", () => {
    useSessionsStore.setState({
      items: [{ id: "s1", agent_id: "a1", status: "idle" }],
    });
    useSessionsStore.getState().applyEvent({
      id: "evt_1",
      seq: 1,
      session_id: "s1",
      type: "session.parked",
      occurred_at: "2026-12-13T00:00:00Z",
      data: { wait_reason: "supervision" },
    });
    expect(useSessionsStore.getState().items[0]?.status).toBe("waiting");
    expect(useSessionsStore.getState().items[0]?.wait_reason).toBe("supervision");
  });

  it("updates current alongside items for the open session", () => {
    useSessionsStore.setState({
      items: [{ id: "s1", agent_id: "a1", status: "idle" }],
      current: { id: "s1", agent_id: "a1", status: "idle", name: "Open" },
    });
    useSessionsStore.getState().applyEvent({
      id: "evt_2",
      seq: 2,
      session_id: "s1",
      type: "session.parked",
      occurred_at: "2026-12-13T00:00:00Z",
      data: { wait_reason: "supervision" },
    });
    expect(useSessionsStore.getState().items[0]?.status).toBe("waiting");
    expect(useSessionsStore.getState().current?.status).toBe("waiting");
    expect(useSessionsStore.getState().current?.wait_reason).toBe("supervision");
    expect(useSessionsStore.getState().current?.name).toBe("Open");
  });

  it("creates a session and applies name via PATCH", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse({ session_id: "s2", status: "idle" }, 201))
      .mockResolvedValueOnce(jsonResponse({ id: "s2", agent_id: "a1", status: "idle", name: "Session 2" }))
      .mockResolvedValueOnce(jsonResponse({ id: "s2", agent_id: "a1", status: "idle", name: "Renamed" }));
    vi.stubGlobal("fetch", fetchMock);
    const session = await useSessionsStore.getState().create({ agent: "fake", name: "Renamed" });
    expect(session.name).toBe("Renamed");
    expect(fetchMock).toHaveBeenCalledTimes(3);
  });
});
