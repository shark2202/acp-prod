import { beforeEach, describe, expect, it, vi } from "vitest";
import { useUiStore } from "../../src/state/ui";

describe("ui store", () => {
  beforeEach(() => {
    localStorage.clear();
    useUiStore.setState({
      theme: "system",
      locale: "zh-CN",
      sidebarOpen: false,
      inspectorOpen: true,
      toasts: [],
    });
  });

  it("persists theme and resolves system", () => {
    vi.stubGlobal("matchMedia", vi.fn().mockReturnValue({ matches: true }));
    useUiStore.getState().setTheme("system");
    expect(useUiStore.getState().resolvedTheme()).toBe("dark");
    expect(localStorage.getItem("acpweb.theme")).toBe("system");
  });

  it("adds and dismisses a toast", () => {
    const id = useUiStore.getState().toast("Saved", "success");
    expect(useUiStore.getState().toasts).toHaveLength(1);
    useUiStore.getState().dismiss(id);
    expect(useUiStore.getState().toasts).toHaveLength(0);
  });

  it("toggles the sidebar and inspector", () => {
    useUiStore.getState().toggleSidebar();
    useUiStore.getState().toggleInspector();
    expect(useUiStore.getState().sidebarOpen).toBe(true);
    expect(useUiStore.getState().inspectorOpen).toBe(false);
  });
});
