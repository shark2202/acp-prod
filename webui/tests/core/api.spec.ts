import { describe, expect, it, vi } from "vitest";
import {
  ApiClient,
  ApiError,
  normalizeBaseUrl,
  setUnauthorizedHandler,
} from "../../src/core/api";

function json(body: unknown, status = 200, headers: Record<string, string> = {}): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json", ...headers },
  });
}

describe("ApiClient", () => {
  it("FR-UI-CONN1 sends Bearer token and X-Request-ID to whoami", async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      json({ workspace_id: "ws", environment_id: "env", scopes: ["sessions:read"], kind: "api_key" }),
    );
    vi.stubGlobal("fetch", fetchMock);
    const client = new ApiClient("http://example.test", "secret-token");
    const who = await client.whoami();
    expect(who.workspace_id).toBe("ws");
    const [, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    const headers = init.headers as Record<string, string>;
    expect(headers.Authorization).toBe("Bearer secret-token");
    expect(headers["X-Request-ID"]).toMatch(/^req_/);
  });

  it("FR-UI-CONN3 maps problem+json and invokes the 401 handler", async () => {
    const onUnauthorized = vi.fn();
    setUnauthorizedHandler(onUnauthorized);
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        json(
          {
            type: "https://acp.prod/errors/unauthorized",
            title: "Unauthorized",
            status: 401,
            code: "unauthorized",
            request_id: "req_123",
          },
          401,
        ),
      ),
    );
    const client = new ApiClient("http://example.test", "bad");
    await expect(client.whoami()).rejects.toMatchObject({
      code: "unauthorized",
      status: 401,
      requestId: "req_123",
    });
    expect(onUnauthorized).toHaveBeenCalledTimes(1);
    setUnauthorizedHandler(null);
  });

  it("FR-UI-TURN1 sends Idempotency-Key and top-level text for a turn", async () => {
    const fetchMock = vi.fn().mockResolvedValue(json({ turn_id: "turn_1" }, 202));
    vi.stubGlobal("fetch", fetchMock);
    const client = new ApiClient("http://example.test", "token");
    await client.createTurn("sess_1", "hello", "idem-1");
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe("http://example.test/v1/sessions/sess_1/turns");
    expect((init.headers as Record<string, string>)["Idempotency-Key"]).toBe("idem-1");
    expect(JSON.parse(String(init.body))).toEqual({ text: "hello" });
  });

  it("FR-UI-TURN4 surfaces queue_full with retry_after", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        json(
          {
            title: "Session queue is full",
            status: 429,
            code: "queue_full",
            detail: "32 queued",
            retry_after: 15,
          },
          429,
        ),
      ),
    );
    const client = new ApiClient("http://example.test", "token");
    try {
      await client.createTurn("sess_1", "hello", "idem-1");
      throw new Error("expected failure");
    } catch (error) {
      expect(error).toBeInstanceOf(ApiError);
      const apiError = error as ApiError;
      expect(apiError.code).toBe("queue_full");
      expect(apiError.problem.retry_after).toBe(15);
    }
  });

  it("FR-UI-SESS1 builds pagination query and drops empty filters", async () => {
    const fetchMock = vi.fn().mockResolvedValue(json({ data: [], has_more: false }));
    vi.stubGlobal("fetch", fetchMock);
    const client = new ApiClient("http://example.test", "token");
    await client.listSessions({ status: "waiting", agent_id: "", limit: 20 });
    const [url] = fetchMock.mock.calls[0] as [string];
    expect(url).toContain("status=waiting");
    expect(url).toContain("limit=20");
    expect(url).not.toContain("agent_id=");
  });

  it("FR-UI-CONN6 normalizes base URLs including a trailing /v1", () => {
    expect(normalizeBaseUrl("https://acp.example.com/v1/")).toBe("https://acp.example.com");
    expect(normalizeBaseUrl("https://acp.example.com/prefix/")).toBe("https://acp.example.com/prefix");
  });
});
