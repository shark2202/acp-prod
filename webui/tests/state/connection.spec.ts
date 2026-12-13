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
});
