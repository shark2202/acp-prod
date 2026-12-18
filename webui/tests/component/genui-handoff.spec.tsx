import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { AppProviders } from "../../src/app/Providers";
import { HandoffRedeemView } from "../../src/genui/HandoffRedeemView";
import { useAuthStore } from "../../src/state/auth";

type Handler = () => { status?: number; body: unknown };

function installFetch(routes: Record<string, Handler>) {
  const calls: { method: string; path: string }[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: any, init?: RequestInit) => {
      const url = new URL(String(input));
      const method = (init?.method ?? "GET").toUpperCase();
      calls.push({ method, path: url.pathname });
      const handler = routes[`${method} ${url.pathname}`];
      if (!handler) {
        return new Response(JSON.stringify({ code: "not_found", detail: `${method} ${url.pathname}` }), {
          status: 404,
          headers: { "content-type": "application/json" },
        });
      }
      const out = handler();
      return new Response(JSON.stringify(out.body), {
        status: out.status ?? 200,
        headers: { "content-type": "application/json" },
      });
    }),
  );
  return calls;
}

function renderRedeem(ticket: string) {
  return render(
    <AppProviders>
      <MemoryRouter initialEntries={[`/handoff/redeem?ticket=${ticket}`]}>
        <Routes>
          <Route path="/handoff/redeem" element={<HandoffRedeemView />} />
        </Routes>
      </MemoryRouter>
    </AppProviders>,
  );
}

beforeEach(() => {
  useAuthStore.setState({
    baseUrl: "http://example.test",
    token: "tok",
    connected: true,
    principal: { workspace_id: "ws", environment_id: "dev", scopes: ["admin:*"], kind: "api_key" },
    scopes: ["admin:*"],
    workspace: "ws",
    environment: "dev",
    can: () => true,
  });
});

describe("L2 browser handoff redemption (TU07)", () => {
  it("never redeems on load; an explicit choice mounts the original result read-only", async () => {
    const calls = installFetch({
      "POST /v1/genui/handoff/tickets/ht_1/redeem": () => ({
        body: {
          ticket_id: "ht_1",
          session_id: "sess_1",
          call_id: "call_1",
          result_version: 2,
          host: "webui",
          redeemed_at: "2026-12-18T00:00:00Z",
          read_only: true,
          implicit_approval: false,
          tool_reinvoked: false,
          result: { call_id: "call_1", result_version: 2, structured: { value: 5, unit: "条" } },
        },
      }),
    });
    renderRedeem("ht_1");
    expect(screen.getByTestId("genui-handoff-ticket").textContent).toContain("ht_1");
    expect(calls).toEqual([]);
    await userEvent.click(screen.getByTestId("genui-handoff-redeem"));
    const mounted = await screen.findByTestId("genui-handoff-mounted");
    expect(mounted.textContent).toContain("调用 call_1");
    expect(mounted.textContent).toContain("只读 true");
    expect(mounted.textContent).toContain("隐式审批 false");
    expect(mounted.textContent).toContain("重调工具 false");
    expect(screen.getByTestId("genui-handoff-structured").textContent).toContain("5");
    expect(calls).toEqual([{ method: "POST", path: "/v1/genui/handoff/tickets/ht_1/redeem" }]);
  });

  it("presents refusal paths: expired, already redeemed, cancelled, wrong account", async () => {
    for (const [status, code, detail] of [
      [412, "precondition_failed", "ticket expired"],
      [412, "precondition_failed", "ticket was already redeemed"],
      [412, "precondition_failed", "ticket was cancelled"],
      [403, "forbidden", "ticket belongs to a different account scope"],
    ] as const) {
      installFetch({
        "POST /v1/genui/handoff/tickets/ht_x/redeem": () => ({ status, body: { code, detail } }),
      });
      const { unmount } = renderRedeem("ht_x");
      await userEvent.click(screen.getByTestId("genui-handoff-redeem"));
      const refusal = await screen.findByTestId("genui-handoff-refusal");
      expect(refusal.textContent).toContain(code);
      expect(refusal.textContent).toContain(detail);
      expect(screen.queryByTestId("genui-handoff-mounted")).toBeNull();
      unmount();
    }
  });

  it("shows an explicit message when the mounted result has only an app resource", async () => {
    installFetch({
      "POST /v1/genui/handoff/tickets/ht_2/redeem": () => ({
        body: {
          ticket_id: "ht_2",
          session_id: "sess_1",
          call_id: "call_2",
          result_version: 1,
          host: "webui",
          redeemed_at: "2026-12-18T00:00:00Z",
          read_only: true,
          implicit_approval: false,
          tool_reinvoked: false,
          result: { call_id: "call_2", result_version: 1, app_ref: { app_id: "acme.unknown", version: "1" } },
        },
      }),
    });
    renderRedeem("ht_2");
    await userEvent.click(screen.getByTestId("genui-handoff-redeem"));
    const only = await screen.findByTestId("genui-handoff-app-only");
    expect(only.textContent).toContain("acme.unknown");
    expect(only.textContent).toContain("没有可显示的替代结果");
  });
});
