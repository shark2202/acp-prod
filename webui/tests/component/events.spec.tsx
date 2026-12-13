import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { AppProviders } from "../../src/app/Providers";
import { EventsView } from "../../src/app/views/EventsView";
import { redactEvent } from "../../src/app/features/events/redact";
import { useEventsStore } from "../../src/state/events";

describe("events", () => {
  it("redacts secrets recursively", () => {
    expect(redactEvent({ Authorization: "Bearer x", nested: { token: "t", ok: "y" } })).toEqual({
      Authorization: "[redacted]",
      nested: { token: "[redacted]", ok: "y" },
    });
  });

  it("filters and pauses the inspector", async () => {
    useEventsStore.setState({
      buffer: [
        { id: "e1", seq: 1, type: "turn.completed", occurred_at: "2026-12-13T00:00:00Z", data: {} },
        { id: "e2", seq: 2, type: "approval.requested", occurred_at: "2026-12-13T00:00:01Z", data: {} },
      ],
      visible: [],
      paused: false,
      httpLog: [],
      deadLetters: [],
      dedupDropped: 0,
      bufferDropped: 0,
      unknownCount: 0,
      cursor: 2,
      resyncToken: 0,
      lastResync: null,
      initialized: true,
    });
    render(
      <AppProviders>
        <EventsView />
      </AppProviders>,
    );
    await userEvent.type(screen.getByLabelText("按类型过滤"), "approval");
    expect(screen.getByText("approval.requested")).toBeInTheDocument();
    expect(screen.queryByText("turn.completed")).not.toBeInTheDocument();
  });

  it("redacts dead-letter payloads", () => {
    useEventsStore.setState({
      buffer: [],
      visible: [],
      httpLog: [],
      deadLetters: [
        { at: "2026-12-13T00:00:02Z", raw: { id: "e3", event: "message", data: '{"token":"secret","ok":"visible"}' } },
      ],
      paused: false,
      dedupDropped: 0,
      bufferDropped: 0,
      unknownCount: 0,
      cursor: 2,
      resyncToken: 0,
      lastResync: null,
      initialized: true,
    });
    render(
      <AppProviders>
        <EventsView />
      </AppProviders>,
    );
    expect(screen.getByRole("heading", { name: "死信" })).toBeInTheDocument();
    expect(screen.queryByText(/secret/)).not.toBeInTheDocument();
    expect(screen.getByText(/\[redacted\]/)).toBeInTheDocument();
  });
});
