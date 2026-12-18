import { beforeEach, describe, expect, it, vi } from "vitest";
import { useAuthStore } from "../../src/state/auth";

const principal = {
  workspace_id: "ws",
  environment_id: "env",
  scopes: ["sessions:read", "approvals:*"],
  kind: "api_key",
};

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json" },
  });
}

describe("auth store", () => {
  beforeEach(() => {
    useAuthStore.getState().logout();
    vi.restoreAllMocks();
    sessionStorage.clear();
  });

  it("connects after whoami succeeds", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(principal)));
    await useAuthStore.getState().connect({ baseUrl: "http://127.0.0.1:8080", token: "tok" });
    const state = useAuthStore.getState();
    expect(state.connected).toBe(true);
    expect(state.workspace).toBe("ws");
    expect(state.can("sessions:read")).toBe(true);
    expect(state.can("approvals:write")).toBe(true);
    expect(state.can("turns:write")).toBe(false);
  });

  it("clears credentials on 401", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        jsonResponse(
          { title: "unauthorized", status: 401, code: "unauthorized" },
          401,
        ),
      ),
    );
    await expect(
      useAuthStore.getState().connect({ baseUrl: "http://127.0.0.1:8080", token: "bad" }),
    ).rejects.toBeTruthy();
    expect(useAuthStore.getState().connected).toBe(false);
    expect(useAuthStore.getState().phase).toBe("reauth");
    expect(useAuthStore.getState().token).toBe("");
  });

  it("never writes the token to localStorage", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(principal)));
    await useAuthStore.getState().connect({ baseUrl: "http://127.0.0.1:8080", token: "tok" });
    expect(localStorage.getItem("acpweb.token")).toBeNull();
    expect(sessionStorage.getItem("acpweb.token")).toBeNull();
  });

  it("stores the token in sessionStorage when remember is true", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(principal)));
    await useAuthStore.getState().connect({
      baseUrl: "http://127.0.0.1:8080",
      token: "tok",
      remember: true,
    });
    expect(sessionStorage.getItem("acpweb.token")).toBe("tok");
  });
});
