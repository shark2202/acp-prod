import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { AppProviders } from "../../src/app/Providers";
import { ApprovalList } from "../../src/app/features/inbox/ApprovalList";
import { useApprovalsStore } from "../../src/state/approvals";

describe("ApprovalList", () => {
  it("approves an item and removes it", async () => {
    useApprovalsStore.setState({
      items: [{ id: "a1", session_id: "s1", kind: "tool", status: "pending", expires_at: new Date(Date.now() + 60000).toISOString() }],
      filterStatus: "pending",
      loaded: true,
      loading: false,
      deciding: [],
      error: null,
      load: vi.fn().mockResolvedValue(undefined),
      decide: vi.fn().mockImplementation(async () => {
        useApprovalsStore.setState({ items: [] });
      }),
    });
    render(
      <AppProviders>
        <ApprovalList />
      </AppProviders>,
    );
    await userEvent.click(screen.getByRole("button", { name: "批准" }));
    expect(useApprovalsStore.getState().items).toHaveLength(0);
  });
});
