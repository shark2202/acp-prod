import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { AppProviders } from "../../src/app/Providers";
import { HomeView } from "../../src/app/views/HomeView";
import { useApprovalsStore } from "../../src/state/approvals";
import { useEscalationsStore } from "../../src/state/escalations";
import { useSessionsStore } from "../../src/state/sessions";

vi.mock("../../src/state/connection", () => ({
  useConnectionStore: () => ({
    state: "open",
    statusText: () => "connection.open",
    lastEventAt: null,
    reconnects: 0,
  }),
}));

describe("HomeView", () => {
  it("shows attention counts and recent sessions", () => {
    useSessionsStore.setState({
      items: [
        { id: "s1", agent_id: "a1", name: "Session one", status: "waiting" },
      ],
      loading: false,
      loaded: true,
    });
    useApprovalsStore.setState({
      items: [{ id: "a1", session_id: "s1", kind: "tool", status: "pending" }],
    });
    useEscalationsStore.setState({
      items: [{ id: "e1", session_id: "s1", kind: "ask", status: "open" }],
    });
    render(
      <AppProviders>
        <MemoryRouter>
          <HomeView />
        </MemoryRouter>
      </AppProviders>,
    );
    expect(screen.getByText("等待中的会话")).toBeInTheDocument();
    expect(screen.getByText("Session one")).toBeInTheDocument();
  });
});
