import { beforeEach, describe, expect, it, vi } from "vitest";
import { useAuthStore } from "../../src/state/auth";
import { useConnectionStore } from "../../src/state/connection";

describe("connection store", () => {
  beforeEach(() => {
    useConnectionStore.getState().stop();
    useAuthStore.setState({
      connected: true,
      token: "tok",
      baseUrl: "http://127.0.0.1:8080",
    });
  });

  it("reports a readable status", () => {
    useConnectionStore.setState({ state: "stale" });
    expect(useConnectionStore.getState().statusText()).toBe("connection.stale");
  });

  it("stops without throwing when never started", () => {
    expect(() => useConnectionStore.getState().stop()).not.toThrow();
  });

  it("does not start without a token", () => {
    useAuthStore.setState({ token: "" });
    useConnectionStore.getState().start();
    expect(useConnectionStore.getState().state).toBe("idle");
  });

  it("keeps auth_error when the connection closes after a 401", async () => {
    const fetchMock = vi.fn(async () => new Response(null, { status: 401 }));
    vi.stubGlobal("fetch", fetchMock);
    try {
      useConnectionStore.getState().start();
      await vi.waitFor(() => {
        expect(useConnectionStore.getState().state).toBe("auth_error");
      });
      expect(useConnectionStore.getState().state).toBe("auth_error");
      expect(useConnectionStore.getState().statusText()).toBe("connection.authError");
    } finally {
      useConnectionStore.getState().stop();
      vi.unstubAllGlobals();
    }
  });
});
