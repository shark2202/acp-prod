import { describe, expect, it, vi, beforeEach } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Link, MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { AppProviders } from "../../src/app/Providers";
import { WorkbenchView } from "../../src/genui/WorkbenchView";
import { useAuthStore } from "../../src/state/auth";
import { useUiStore } from "../../src/state/ui";

type Handler = (body: any, url: URL) => { status?: number; body: unknown };

function installFetch(routes: Record<string, Handler>) {
  const calls: { method: string; path: string; body?: any }[] = [];
  const fetchMock = vi.fn(async (input: any, init?: RequestInit) => {
    const url = new URL(String(input));
    const method = (init?.method ?? "GET").toUpperCase();
    const body = init?.body ? JSON.parse(String(init.body)) : undefined;
    calls.push({ method, path: url.pathname, body });
    const handler = routes[`${method} ${url.pathname}`];
    if (!handler) {
      return new Response(JSON.stringify({ code: "not_found", detail: `${method} ${url.pathname}` }), {
        status: 404,
        headers: { "content-type": "application/json" },
      });
    }
    const out = handler(body, url);
    return new Response(JSON.stringify(out.body), {
      status: out.status ?? 200,
      headers: { "content-type": "application/json" },
    });
  });
  vi.stubGlobal("fetch", fetchMock);
  return calls;
}

const templates = [
  {
    id: "sessions-approvals",
    title: "会话与审批",
    definition: {
      schema: 1,
      theme: "default",
      home: "sessions",
      navigation: { placement: "top", items: ["sessions", "approvals", "escalations"] },
      pages: {
        sessions: { root: "sessions-page" },
        approvals: { root: "approvals-page" },
        escalations: { root: "escalations-page" },
      },
      nodes: {
        "sessions-page": { kind: "Section", title: "会话", children: ["sessions-list"] },
        "sessions-list": { kind: "List", title: "会话列表", query: "sessions", primary: "id", secondary: "status" },
        "approvals-page": { kind: "Section", title: "待决审批", children: ["pending-metric", "approvals-table"] },
        "pending-metric": { kind: "Metric", label: "待决审批", query: "pendingCount", unit: "条" },
        "approvals-table": {
          kind: "Table",
          title: "审批列表",
          query: "pendingApprovals",
          columns: [
            { key: "id", label: "ID" },
            { key: "kind", label: "类型" },
            { key: "expires_at", label: "到期" },
          ],
        },
        "escalations-page": { kind: "Section", title: "开放升级", children: ["escalations-list"] },
        "escalations-list": { kind: "List", query: "openEscalations", primary: "id", secondary: "reason" },
      },
      queries: {
        sessions: "sessions.page",
        pendingCount: "approvals.pendingCount",
        pendingApprovals: "approvals.pending",
        openEscalations: "escalations.open",
      },
      actions: {
        showApprovals: { kind: "navigate", page: "approvals" },
        approve: { kind: "approval.decide", params: { decision: "approve" } },
        deny: { kind: "approval.decide", params: { decision: "deny" } },
      },
    },
  },
  {
    id: "incident-triage",
    title: "异常排查",
    definition: {
      schema: 1,
      theme: "compact",
      home: "attention",
      navigation: { placement: "top", items: ["attention", "failed"] },
      pages: { attention: { root: "attention-section" }, failed: { root: "failed-section" } },
      nodes: {
        "attention-section": { kind: "Section", title: "需要关注", children: ["attention-grid", "hint"] },
        "attention-grid": {
          kind: "Grid",
          columns: { wide: 3, narrow: 1 },
          children: ["m-pending", "m-failed"],
        },
        "m-pending": { kind: "Metric", label: "待决审批", query: "pendingCount", unit: "条" },
        "m-failed": { kind: "Metric", label: "失败回合", query: "failedCount", unit: "条" },
        hint: { kind: "Text", text: "数字键切换分区。" },
        "failed-section": { kind: "Section", title: "失败回合", children: ["failed-openui"] },
        "failed-openui": { kind: "OpenUI", content: 'Card(title: "排障建议") { Text(text: "先看 error 字段") }' },
      },
      queries: { pendingCount: "approvals.pendingCount", failedCount: "turns.failedCount" },
      actions: {
        approve: { kind: "approval.decide", params: { decision: "approve" } },
        deny: { kind: "approval.decide", params: { decision: "deny" } },
      },
    },
  },
];

function defaultSnapshotsForTest(): Record<string, { structured: Record<string, unknown> }> {
  return {
    "approvals.pending": { structured: { items: [] } },
    "sessions.page": { structured: { items: [] } },
    "escalations.open": { structured: { items: [] } },
  };
}

function snapshotsFor(query: string): { status?: number; body: unknown } {
  switch (query) {
    case "approvals.pendingCount":
      return { body: { query, result_version: 1, cursor: 1, structured: { value: 1, unit: "条" } } };
    case "approvals.pending":
      return {
        body: {
          query,
          result_version: 2,
          cursor: 2,
          structured: {
            items: [
              { id: "apr_1", session_id: "sess_1", kind: "permission", status: "pending", version: 0, expires_at: "2099-01-01T00:00:00Z" },
            ],
          },
        },
      };
    case "turns.failedCount":
      return { body: { query, result_version: 3, cursor: 3, structured: { value: 2, unit: "条" } } };
    case "escalations.open":
      return { body: { query, result_version: 4, cursor: 4, structured: { items: [] } } };
    default:
      return { body: { query, result_version: 5, cursor: 5, structured: { items: [] } } };
  }
}

function baseRoutes(overrides: Record<string, Handler> = {}): Record<string, Handler> {
  return {
    "GET /v1/genui/templates": () => ({ body: { templates } }),
    "POST /v1/genui/query": (body) => snapshotsFor(body.query),
    "POST /v1/genui/intents/confirm": (body) => ({
      status: 201,
      body: {
        confirmation_id: "cnf_1",
        intent_id: "int_1",
        expires_at: "2099-01-01T00:00:00Z",
        summary: {
          operation: body.operation,
          resource_id: body.resource_id,
          resource_kind: "approval",
          expected_version: body.expected_version,
          canonical_args: JSON.stringify(body.args),
          risky: true,
          consequence: "Approve or deny a pending approval",
          expires_at: "2099-01-01T00:00:00Z",
        },
      },
    }),
    "POST /v1/genui/intents": (body) => ({
      body: {
        intent_id: "int_1",
        operation: body.operation,
        resource_id: body.resource_id,
        outcome: "decided",
        decision: body.args?.decision === "approve" ? "approved" : "denied",
        resource: { id: body.resource_id, status: "approved", version: 1 },
      },
    }),
    ...overrides,
  };
}

function LocationProbe() {
  const loc = useLocation();
  return <span data-testid="location-search">{loc.search}</span>;
}

function renderWorkbench(entry = "/workbench") {
  return render(
    <AppProviders>
      <MemoryRouter initialEntries={[entry]}>
        <nav>
          <Link to="/workbench" data-testid="nav-workbench-link">
            工作台
          </Link>
        </nav>
        <LocationProbe />
        <Routes>
          <Route path="/workbench" element={<WorkbenchView />} />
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
  useUiStore.setState({ toasts: [] });
});

describe("GenUI workbench (G01/T01, TU02, G03/G04)", () => {
  it("loads two templates into the same app and changes home/nav/sections/theme/actions", async () => {
    installFetch(baseRoutes());
    renderWorkbench();
    await screen.findByRole("heading", { name: "会话与审批" });
    const root = screen.getByTestId("genui-workbench");
    expect(root).toHaveAttribute("data-theme", "default");
    expect(screen.getByTestId("genui-nav-sessions")).toBeInTheDocument();

    await userEvent.selectOptions(screen.getByTestId("genui-template"), "incident-triage");
    await screen.findByRole("heading", { name: "异常排查" });
    const next = screen.getByTestId("genui-workbench");
    expect(next).toHaveAttribute("data-theme", "compact");
    expect(next).toHaveAttribute("data-active", "attention");
    expect(screen.getByTestId("genui-nav-attention")).toBeInTheDocument();
    expect(screen.getByText("需要关注")).toBeInTheDocument();
    expect(screen.getByText("失败回合")).toBeInTheDocument();
    expect(screen.queryByTestId("genui-nav-sessions")).toBeNull();
  });

  it("exposes the same shared intent projection the TUI derives (TU02)", async () => {
    installFetch(baseRoutes());
    renderWorkbench();
    await screen.findByRole("heading", { name: "会话与审批" });
    await userEvent.click(screen.getByTestId("genui-nav-approvals"));
    await screen.findByTestId("genui-row-apr_1");
    await waitFor(() => {
      const proj = JSON.parse(screen.getByTestId("genui-workbench").getAttribute("data-projection") || "[]");
      expect(proj).toHaveLength(2);
    });
    const proj = JSON.parse(screen.getByTestId("genui-workbench").getAttribute("data-projection") || "[]");
    const approve = proj.find((i: any) => i.canonical_args.includes("approve"));
    expect(approve).toMatchObject({
      operation: "approval.decide",
      resource_id: "apr_1",
      expected_version: 0,
      canonical_args: '{"approval_id":"apr_1","decision":"approve"}',
      intent_id: expect.stringMatching(/^int_[0-9a-f]{32}$/),
      risky: true,
    });
  });

  it("runs the trusted action strip: confirm binds the intent, submit returns a receipt", async () => {
    const calls = installFetch(baseRoutes());
    renderWorkbench();
    await screen.findByRole("heading", { name: "会话与审批" });
    await userEvent.click(screen.getByTestId("genui-nav-approvals"));
    await screen.findByTestId("genui-row-apr_1");
    await userEvent.click(screen.getByTestId("genui-approve"));
    const dialog = await screen.findByTestId("genui-confirm");
    expect(dialog.textContent).toContain('{"approval_id":"apr_1","decision":"approve"}');
    expect(dialog.textContent).toContain("期望版本：0");
    await userEvent.click(screen.getByTestId("genui-confirm-submit"));
    const receipt = await screen.findByTestId("genui-receipt");
    expect(receipt.textContent).toContain("decided");
    const submit = calls.find((c) => c.method === "POST" && c.path === "/v1/genui/intents");
    expect(submit?.body).toMatchObject({
      operation: "approval.decide",
      resource_id: "apr_1",
      expected_version: 0,
      confirmation_id: "cnf_1",
      args: { approval_id: "apr_1", decision: "approve" },
    });
  });

  it("presents a server refusal and refreshes the authoritative snapshot", async () => {
    const calls = installFetch(
      baseRoutes({
        "POST /v1/genui/intents": () => ({
          status: 412,
          body: { code: "precondition_failed", detail: "approval apr_1 is already approved (version 1)" },
        }),
      }),
    );
    renderWorkbench();
    await screen.findByRole("heading", { name: "会话与审批" });
    await userEvent.click(screen.getByTestId("genui-nav-approvals"));
    await userEvent.click(await screen.findByTestId("genui-deny"));
    await screen.findByTestId("genui-confirm");
    await userEvent.click(screen.getByTestId("genui-confirm-submit"));
    await waitFor(() => {
      expect(useUiStore.getState().toasts.some((t) => t.message === "提交被拒绝" && t.detail?.includes("precondition_failed"))).toBe(true);
    });
    expect(calls.filter((c) => c.method === "POST" && c.path === "/v1/genui/query").length).toBeGreaterThan(2);
  });

  it("presents a 409 revision conflict with field-level diff and lets the user reload/publish (G02)", async () => {
    const definition = templates[0]!.definition;
    const calls = installFetch(
      baseRoutes({
        "GET /v1/genui/workbench": (_body, url) => {
          const wb = url.searchParams.get("workbench");
          if (wb !== "ops") {
            return { status: 404, body: { code: "not_found", detail: "workbench " + wb } };
          }
          return { body: { revision: 2, digest: "d2", plan: { ...definition, theme: "compact", generation: 2, digest: "d2" } } };
        },
        "PUT /v1/genui/workbench/ops": (body) => {
          if (body.base !== 2) {
            return {
              status: 409,
              body: {
                code: "revision_conflict",
                detail: "base 0 does not match current revision 2",
                base: 0,
                current_revision: 2,
                current_digest: "d2",
                diff: [
                  { pointer: "/theme", kind: "changed", before: "default", after: "compact" },
                  { pointer: "/home", kind: "changed", before: "sessions", after: "attention" },
                ],
              },
            };
          }
          return { body: { workbench: "ops", revision: 3, digest: "d3" } };
        },
      }),
    );
    renderWorkbench("/workbench?workbench=ops");
    await screen.findByRole("heading", { name: "ops" });
    await userEvent.click(screen.getByTestId("genui-editor-open"));
    const baseInput = screen.getByTestId("genui-editor-base") as HTMLInputElement;
    expect(baseInput.value).toBe("2");
    await userEvent.clear(baseInput);
    await userEvent.type(baseInput, "0");
    await userEvent.click(screen.getByTestId("genui-publish"));
    const conflict = await screen.findByTestId("genui-conflict");
    expect(conflict.textContent).toContain("base 0");
    expect(conflict.textContent).toContain("当前修订 2");
    const rows = screen.getAllByTestId("genui-conflict-row");
    expect(rows.map((r) => r.textContent)).toEqual([
      expect.stringContaining("/theme"),
      expect.stringContaining("/home"),
    ]);
    expect(rows[0]!.textContent).toContain("changed");
    expect(rows[0]!.textContent).toContain('"default"');
    expect(rows[0]!.textContent).toContain('"compact"');
    await userEvent.click(screen.getByTestId("genui-reload-current"));
    await waitFor(() => expect((screen.getByTestId("genui-editor-base") as HTMLInputElement).value).toBe("2"));
    expect((screen.getByTestId("genui-editor-text") as HTMLTextAreaElement).value).toContain('"compact"');
    expect(screen.queryByTestId("genui-conflict")).toBeNull();
    await userEvent.click(screen.getByTestId("genui-publish"));
    const msg = await screen.findByTestId("genui-publish-msg");
    expect(msg.textContent).toContain("已发布修订 3");
    const publishes = calls.filter((c) => c.method === "PUT" && c.path === "/v1/genui/workbench/ops");
    expect(publishes[publishes.length - 1]?.body).toMatchObject({ base: 2 });
  });

  it("publishes from the editor into the URL and keeps the workbench across navigation and reload (G05)", async () => {
    const definition = templates[0]!.definition;
    const opsPlan = { ...definition, theme: "compact", generation: 1, digest: "d1" };
    const routes = baseRoutes({
      "GET /v1/genui/workbench": (_body, url) => {
        if (url.searchParams.get("workbench") !== "ops") {
          return { status: 404, body: { code: "not_found", detail: "no workbench" } };
        }
        return { body: { revision: 1, digest: "d1", plan: opsPlan } };
      },
      "PUT /v1/genui/workbench/ops": () => ({ body: { workbench: "ops", revision: 1, digest: "d1" } }),
    });
    installFetch(routes);
    const view = renderWorkbench("/workbench");
    await screen.findByRole("heading", { name: "会话与审批" });
    await userEvent.click(screen.getByTestId("genui-editor-open"));
    await userEvent.click(screen.getByTestId("genui-publish"));
    await screen.findByTestId("genui-publish-msg");
    await waitFor(() => expect(screen.getByTestId("location-search").textContent).toContain("workbench=ops"));
    await screen.findByRole("heading", { name: "ops" });
    expect(screen.queryByTestId("genui-template")).toBeNull();
    // Sidebar 工作台 (/workbench) returns to the default template.
    await userEvent.click(screen.getByTestId("nav-workbench-link"));
    await screen.findByRole("heading", { name: "会话与审批" });
    expect(screen.getByTestId("location-search").textContent).toBe("");
    // Reload (F5) on the published URL renders the published workbench, not the default template.
    view.unmount();
    installFetch(routes);
    renderWorkbench("/workbench?workbench=ops");
    await screen.findByRole("heading", { name: "ops" });
    expect(screen.getByTestId("genui-workbench")).toHaveAttribute("data-theme", "compact");
    expect(screen.queryByTestId("genui-template")).toBeNull();
  });

  it("exports a structure-only team template, imports with scope rebind and shows conflicts (G09)", async () => {
    const definition = templates[0]!.definition;
    const exported = { format: "acp-genui-template", schema: 1, digest: "d1", definition: { ...definition, theme: "mono" } };
    let importAttempts = 0;
    const calls = installFetch(
      baseRoutes({
        "GET /v1/genui/workbench": () => ({
          body: { revision: 2, digest: "d2", plan: { ...definition, generation: 2, digest: "d2" } },
        }),
        "GET /v1/genui/workbench/ops/export": () => ({ body: exported }),
        "POST /v1/genui/workbench/ops/import": (body) => {
          importAttempts += 1;
          if (importAttempts === 1) {
            return {
              status: 409,
              body: {
                code: "revision_conflict",
                detail: "base 1 does not match current revision 2",
                base: 1,
                current_revision: 2,
                current_digest: "d2",
                diff: [{ pointer: "/theme", kind: "changed", before: "default", after: "mono" }],
              },
            };
          }
          return {
            body: {
              workbench: "ops",
              revision: 3,
              digest: "d3",
              rebound: { dropped_actions: ["approve"], dropped_queries: ["pendingApprovals"], downgraded_nodes: ["n1"] },
            },
          };
        },
      }),
    );
    renderWorkbench("/workbench?workbench=ops");
    await screen.findByRole("heading", { name: "ops" });
    await userEvent.click(screen.getByTestId("genui-editor-open"));
    // Export fills the editor with the shareable template (no business data).
    await userEvent.click(screen.getByTestId("genui-export"));
    await waitFor(() =>
      expect((screen.getByTestId("genui-editor-text") as HTMLTextAreaElement).value).toContain("acp-genui-template"),
    );
    expect(screen.getByTestId("genui-publish-msg").textContent).toContain("已导出模板");
    // Import from a stale base shows the conflict diff and does not overwrite.
    await userEvent.click(screen.getByTestId("genui-import"));
    const conflict = await screen.findByTestId("genui-conflict");
    expect(conflict.textContent).toContain("当前修订 2");
    expect(screen.getAllByTestId("genui-conflict-row")[0]!.textContent).toContain("/theme");
    // Reload current revision, retry import -> succeeds and reports scope rebind.
    await userEvent.click(screen.getByTestId("genui-reload-current"));
    await waitFor(() => expect((screen.getByTestId("genui-editor-base") as HTMLInputElement).value).toBe("2"));
    // Re-export to get the template back into the editor, then import at base 2.
    await userEvent.click(screen.getByTestId("genui-export"));
    await waitFor(() =>
      expect((screen.getByTestId("genui-editor-text") as HTMLTextAreaElement).value).toContain("acp-genui-template"),
    );
    await userEvent.click(screen.getByTestId("genui-import"));
    const msg = await screen.findByTestId("genui-publish-msg");
    expect(msg.textContent).toContain("已导入修订 3");
    expect(msg.textContent).toContain("降级");
    const importCalls = calls.filter((c) => c.method === "POST" && c.path === "/v1/genui/workbench/ops/import");
    expect(importCalls.length).toBe(2);
    expect(importCalls[1]!.body).toMatchObject({ base: 2 });
  });

  it("returns to the safe default template when the route search changes (G05)", async () => {
    installFetch(
      baseRoutes({
        "GET /v1/genui/workbench": (_body, url) => {
          if (url.searchParams.get("workbench") === "does-not-exist") {
            return { status: 404, body: { code: "not_found", detail: "workbench does-not-exist has no published revision" } };
          }
          return { body: { revision: 1, plan: { ...templates[0]!.definition, generation: 1, digest: "d" } } };
        },
      }),
    );
    renderWorkbench("/workbench?workbench=does-not-exist");
    const err = await screen.findByTestId("genui-load-error");
    expect(err.textContent).toContain("not_found");
    // Same-route navigation (sidebar 工作台 -> /workbench) must recover without a full reload.
    await userEvent.click(screen.getByTestId("nav-workbench-link"));
    await screen.findByRole("heading", { name: "会话与审批" });
    expect(screen.queryByTestId("genui-load-error")).toBeNull();
    expect(screen.getByTestId("genui-nav-sessions")).toBeInTheDocument();
  });

  it("makes rows keyboard focusable and selectable (G07)", async () => {
    const snaps = defaultSnapshotsForTest();
    snaps["approvals.pending"] = {
      structured: {
        items: [
          { id: "apr_1", session_id: "sess_1", kind: "permission", status: "pending", version: 0, expires_at: "2099-01-01T00:00:00Z" },
          { id: "apr_2", session_id: "sess_1", kind: "permission", status: "pending", version: 0, expires_at: "2099-01-01T00:00:00Z" },
        ],
      },
    };
    installFetch(
      baseRoutes({
        "POST /v1/genui/query": (body) => ({ body: snaps[body.query] ?? snapshotsFor(body.query) }),
      }),
    );
    renderWorkbench();
    await screen.findByRole("heading", { name: "会话与审批" });
    await userEvent.click(screen.getByTestId("genui-nav-approvals"));
    const row1 = await screen.findByTestId("genui-row-apr_1");
    const row2 = await screen.findByTestId("genui-row-apr_2");
    expect(row1).toHaveAttribute("tabindex", "0");
    expect(row2).toHaveAttribute("tabindex", "0");
    row1.focus();
    fireEvent.keyDown(row1, { key: "ArrowDown" });
    await waitFor(() => expect(row2).toHaveAttribute("aria-selected", "true"));
    expect(row1).toHaveAttribute("aria-selected", "false");
    expect(document.activeElement).toBe(row2);
    fireEvent.keyDown(row2, { key: "ArrowUp" });
    await waitFor(() => expect(row1).toHaveAttribute("aria-selected", "true"));
    fireEvent.keyDown(row1, { key: "Enter" });
    expect(row1).toHaveAttribute("aria-selected", "true");
  });

  it("sorts, filters and paginates rows locally without any fetch or write (G03)", async () => {
    const snaps = defaultSnapshotsForTest();
    snaps["approvals.pending"] = {
      structured: {
        items: Array.from({ length: 7 }, (_, i) => ({
          id: `apr_${i + 1}`,
          session_id: "sess_1",
          kind: i % 2 === 0 ? "permission" : "tool",
          status: "pending",
          version: 0,
          expires_at: `2099-01-0${i + 1}T00:00:00Z`,
        })),
      },
    };
    const calls = installFetch(
      baseRoutes({
        "POST /v1/genui/query": (body) => ({ body: snaps[body.query] ?? snapshotsFor(body.query) }),
      }),
    );
    renderWorkbench();
    await screen.findByRole("heading", { name: "会话与审批" });
    await userEvent.click(screen.getByTestId("genui-nav-approvals"));
    await screen.findByTestId("genui-row-apr_1");
    const callsAfterLoad = calls.length;
    // page 1 shows 5 of 7 rows
    expect(screen.getAllByTestId(/^genui-row-/).length).toBe(5);
    expect(screen.getByTestId("genui-page-pendingApprovals").textContent).toContain("第 1/2 页");
    await userEvent.click(screen.getByTestId("genui-next-pendingApprovals"));
    expect(screen.getAllByTestId(/^genui-row-/).length).toBe(2);
    expect(screen.getByTestId("genui-page-pendingApprovals").textContent).toContain("第 2/2 页");
    await userEvent.click(screen.getByTestId("genui-prev-pendingApprovals"));
    expect(screen.getAllByTestId(/^genui-row-/).length).toBe(5);
    // sort by expires_at descending flips the first row
    await userEvent.selectOptions(screen.getByTestId("genui-sort-pendingApprovals"), "expires_at");
    expect(screen.getAllByTestId(/^genui-row-/)[0]).toHaveAttribute("data-testid", "genui-row-apr_1");
    await userEvent.click(screen.getByTestId("genui-sortdir-pendingApprovals"));
    expect(screen.getAllByTestId(/^genui-row-/)[0]).toHaveAttribute("data-testid", "genui-row-apr_7");
    // filter narrows the rows and resets to page 1
    await userEvent.type(screen.getByTestId("genui-filter-pendingApprovals"), "tool");
    const filtered = screen.getAllByTestId(/^genui-row-/);
    expect(filtered.length).toBe(3);
    for (const row of filtered) expect(row.textContent).toContain("tool");
    // purely local: no new requests and no writes at all
    expect(calls.length).toBe(callsAfterLoad);
    expect(calls.filter((c) => c.method !== "GET" && !(c.method === "POST" && c.path === "/v1/genui/query"))).toEqual([]);
  });

  it("reflows to a narrow list without any business write (G03)", async () => {
    const calls = installFetch(baseRoutes());
    renderWorkbench();
    await screen.findByRole("heading", { name: "会话与审批" });
    await userEvent.click(screen.getByTestId("genui-nav-approvals"));
    await screen.findByRole("table");
    const before = calls.length;
    Object.defineProperty(window, "innerWidth", { value: 420, configurable: true });
    fireEvent(window, new Event("resize"));
    await screen.findByTestId("genui-table-narrow");
    const writes = calls.slice(before).filter((c) => c.method !== "GET" && !(c.method === "POST" && c.path === "/v1/genui/query"));
    expect(writes).toEqual([]);
    expect(calls.filter((c) => c.path === "/v1/genui/intents")).toEqual([]);
  });
});
