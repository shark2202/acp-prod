import { describe, expect, it, vi } from "vitest";
import { RealtimeConnection, SseParser, type SseFrame } from "../../src/core/sse";

describe("SseParser", () => {
  it("FR-UI-RT1 NFR-UI-RT1 parses frames across chunk boundaries and comments", () => {
    const parser = new SseParser();
    const first = parser.push(": connected\n\nid: 7\nevent: turn.queu");
    expect(first).toHaveLength(0);
    const second = parser.push("ed\ndata: {\"id\":\"evt_7\"}\n\n");
    expect(second).toEqual([{ id: "7", event: "turn.queued", data: "{\"id\":\"evt_7\"}" }]);
  });

  it("FR-UI-RT1 joins multi-line data and ignores comments", () => {
    const parser = new SseParser();
    const frames = parser.push(": ping\nid: 8\nevent: resync\ndata: {\"reason\":\ndata: \"gap_too_old\"}\n\n");
    expect(frames[0]).toMatchObject({ id: "8", event: "resync" });
    expect(frames[0]?.data).toBe("{\"reason\":\n\"gap_too_old\"}");
  });
});

function streamResponse(text: string): Response {
  const encoder = new TextEncoder();
  return new Response(
    new ReadableStream({
      start(controller) {
        controller.enqueue(encoder.encode(text));
        controller.close();
      },
    }),
    { status: 200, headers: { "content-type": "text/event-stream" } },
  );
}

describe("RealtimeConnection", () => {
  it("FR-UI-RT1 streams frames and tracks the cursor", async () => {
    const frames: SseFrame[] = [];
    const states: string[] = [];
    const fetcher = vi.fn().mockResolvedValue(
      streamResponse("id: 12\nevent: turn.queued\ndata: {\"id\":\"evt_12\"}\n\n"),
    );
    const connection = new RealtimeConnection({
      url: "http://example.test/v1/events",
      token: "token",
      fetcher: fetcher as unknown as typeof fetch,
      onFrame: (frame) => frames.push(frame),
      onResync: () => undefined,
      onState: (state) => states.push(state),
    });
    connection.start();
    await vi.waitFor(() => expect(frames).toHaveLength(1));
    expect(frames[0]).toMatchObject({ id: "12", event: "turn.queued" });
    expect(connection.lastSeq).toBe(12);
    expect(states).toContain("open");
    connection.stop();
  });

  it("FR-UI-RT4 stops on 401 and reports auth_error", async () => {
    const states: string[] = [];
    const fetcher = vi.fn().mockResolvedValue(new Response("", { status: 401 }));
    const connection = new RealtimeConnection({
      url: "http://example.test/v1/events",
      token: "bad",
      fetcher: fetcher as unknown as typeof fetch,
      onFrame: () => undefined,
      onResync: () => undefined,
      onState: (state) => states.push(state),
    });
    connection.start();
    await vi.waitFor(() => expect(states).toContain("auth_error"));
    expect(states).not.toContain("open");
  });

  it("FR-UI-RT4 sends Last-Event-ID on resume", async () => {
    const fetcher = vi.fn().mockResolvedValue(streamResponse(": connected\n\n"));
    const connection = new RealtimeConnection({
      url: "http://example.test/v1/events",
      token: "token",
      cursor: 42,
      fetcher: fetcher as unknown as typeof fetch,
      onFrame: () => undefined,
      onResync: () => undefined,
      onState: () => undefined,
    });
    connection.start();
    await vi.waitFor(() => expect(fetcher).toHaveBeenCalled());
    const [, init] = fetcher.mock.calls[0] as [string, RequestInit];
    expect((init.headers as Record<string, string>)["Last-Event-ID"]).toBe("42");
    connection.stop();
  });
});
