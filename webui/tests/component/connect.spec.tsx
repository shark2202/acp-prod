import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { AppProviders } from "../../src/app/Providers";
import { ConnectView } from "../../src/app/views/ConnectView";
import { useAuthStore } from "../../src/state/auth";

const principal = {
  workspace_id: "ws",
  environment_id: "env",
  scopes: ["sessions:read"],
  kind: "api_key",
};

describe("ConnectView", () => {
  beforeEach(() => {
    useAuthStore.getState().logout();
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify(principal), {
          status: 200,
          headers: { "content-type": "application/json" },
        }),
      ),
    );
  });

  it("connects with a token and shows identity", async () => {
    render(
      <AppProviders>
        <MemoryRouter initialEntries={["/connect"]}>
          <ConnectView />
        </MemoryRouter>
      </AppProviders>,
    );
    await userEvent.type(screen.getByLabelText("Bearer token"), "tok");
    await userEvent.click(screen.getByRole("button", { name: "连接" }));
    await waitFor(() => expect(useAuthStore.getState().connected).toBe(true));
    expect(useAuthStore.getState().workspace).toBe("ws");
  });

  it("shows a 401 error without connecting", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify({ title: "unauthorized", status: 401, code: "unauthorized" }), {
          status: 401,
          headers: { "content-type": "application/json" },
        }),
      ),
    );
    render(
      <AppProviders>
        <MemoryRouter initialEntries={["/connect"]}>
          <ConnectView />
        </MemoryRouter>
      </AppProviders>,
    );
    await userEvent.type(screen.getByLabelText("Bearer token"), "bad");
    await userEvent.click(screen.getByRole("button", { name: "连接" }));
    await waitFor(() => expect(useAuthStore.getState().phase).toBe("reauth"));
    expect(screen.getByRole("alert")).toBeInTheDocument();
  });

  it("shows the local error when connect rejects before setting store error", async () => {
    render(
      <AppProviders>
        <MemoryRouter initialEntries={["/connect"]}>
          <ConnectView />
        </MemoryRouter>
      </AppProviders>,
    );
    await userEvent.click(screen.getByRole("button", { name: "连接" }));
    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("Token must not be empty"));
    expect(screen.getByRole("alert")).not.toHaveTextContent("无法连接服务");
  });
});
