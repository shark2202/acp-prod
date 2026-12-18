import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { AppProviders } from "../../src/app/Providers";
import { AppShell } from "../../src/app/AppShell";
import { useAuthStore } from "../../src/state/auth";
import { useConnectionStore } from "../../src/state/connection";

vi.mock("../../src/state/connection", () => ({
  useConnectionStore: () => ({
    state: "open",
    detail: "",
    lastEventAt: null,
    reconnects: 0,
    start: vi.fn(),
    stop: vi.fn(),
    restart: vi.fn(),
    statusText: () => "connection.open",
  }),
}));

describe("AppShell", () => {
  it("renders navigation and connection status", () => {
    useAuthStore.setState({
      connected: true,
      principal: { workspace_id: "ws", environment_id: "env", scopes: ["admin:*"], kind: "api_key" },
      workspace: "ws",
      environment: "env",
      scopes: ["admin:*"],
    });
    render(
      <AppProviders>
        <MemoryRouter initialEntries={["/"]}>
          <AppShell />
        </MemoryRouter>
      </AppProviders>,
    );
    expect(screen.getByRole("navigation")).toBeInTheDocument();
    expect(screen.getByText("总览")).toBeInTheDocument();
    expect(screen.getByText("实时已连接")).toBeInTheDocument();
  });
});
