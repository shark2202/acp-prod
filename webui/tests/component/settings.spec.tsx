import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { AppProviders } from "../../src/app/Providers";
import { SettingsView } from "../../src/app/views/SettingsView";
import { useAuthStore } from "../../src/state/auth";
import { useUiStore } from "../../src/state/ui";

describe("SettingsView", () => {
  it("switches language and re-renders the heading", async () => {
    useAuthStore.setState({
      workspace: "ws",
      environment: "env",
      scopes: ["sessions:read"],
    });
    useUiStore.setState({ locale: "zh-CN" });
    render(
      <AppProviders>
        <SettingsView />
      </AppProviders>,
    );
    await userEvent.selectOptions(screen.getByRole("combobox", { name: "语言" }), "en-US");
    expect(useUiStore.getState().locale).toBe("en-US");
    expect(screen.getByRole("heading", { name: "Settings" })).toBeInTheDocument();
  });
});
