import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { AppProviders } from "../../src/app/Providers";
import { SessionList } from "../../src/app/features/sessions/SessionList";
import { SessionsView } from "../../src/app/views/SessionsView";
import { useAgentsStore } from "../../src/state/agents";
import { useSessionsStore } from "../../src/state/sessions";

vi.mock("../../src/state/auth", () => ({
  useAuthStore: () => ({
    connected: true,
    can: () => true,
    client: () => ({
      listSessions: vi.fn().mockResolvedValue({ data: [], has_more: false }),
      listAgents: vi.fn().mockResolvedValue({ data: [] }),
    }),
  }),
}));

describe("SessionList", () => {
  it("renders sessions and opens the create dialog", async () => {
    useSessionsStore.setState({
      items: [{ id: "s1", agent_id: "a1", name: "Alpha", status: "waiting", wait_reason: "permission" }],
      loaded: true,
      loading: false,
    });
    useAgentsStore.setState({ items: [], loaded: true, loading: false });
    render(
      <AppProviders>
        <MemoryRouter>
          <SessionList />
        </MemoryRouter>
      </AppProviders>,
    );
    expect(screen.getByText("Alpha")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "新建会话" }));
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });

  it("does not render a second session list on the sessions page", () => {
    render(
      <AppProviders>
        <MemoryRouter>
          <SessionsView />
        </MemoryRouter>
      </AppProviders>,
    );
    expect(screen.getByText("选择一个会话开始")).toBeInTheDocument();
    expect(screen.queryByLabelText("按状态过滤")).toBeNull();
  });
});
