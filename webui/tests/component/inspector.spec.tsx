import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { AppProviders } from "../../src/app/Providers";
import { Inspector } from "../../src/app/features/inspector/Inspector";
import { useSessionsStore } from "../../src/state/sessions";

describe("Inspector", () => {
  it("switches tabs and shows session details", async () => {
    useSessionsStore.setState({
      current: {
        id: "s1",
        agent_id: "a1",
        name: "Alpha",
        status: "idle",
        workdir: "/srv/demo",
        permission_policy: "approve-reads",
        supervision_enabled: true,
      },
    });
    render(
      <AppProviders>
        <Inspector sessionId="s1" />
      </AppProviders>,
    );
    expect(screen.getByText("/srv/demo")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("tab", { name: "用量" }));
    expect(screen.getByText("input")).toBeInTheDocument();
  });
});
