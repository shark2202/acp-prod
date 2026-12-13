// @vitest-environment node
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { ApiClient, ApiError } from "../../src/core/api";
import { normalizeEvent } from "../../src/core/reducer";
import type { Approval, Escalation } from "../../src/core/types";
import { startFakeServer, type FakeServer } from "../../tools/fake-server.mjs";

let server: FakeServer;
let client: ApiClient;

beforeAll(async () => {
  server = await startFakeServer({ port: 0 });
  client = new ApiClient(server.url, server.token);
});

afterAll(async () => {
  await server.close();
});

describe("fake ACP Prod contract", () => {
  it("FR-UI-CONN1 returns a principal from whoami", async () => {
    const who = await client.whoami();
    expect(who).toMatchObject({ workspace_id: "ws_demo", environment_id: "env_dev" });
    expect(who.scopes).toContain("admin:*");
  });

  it("FR-UI-CONN3 rejects a bad token with unauthorized", async () => {
    const bad = new ApiClient(server.url, "bad-token");
    await expect(bad.whoami()).rejects.toMatchObject({ code: "unauthorized", status: 401 });
  });

  it("FR-UI-SESS1 lists seeded sessions", async () => {
    const page = await client.listSessions({ limit: 20 });
    expect(page.data.length).toBeGreaterThanOrEqual(3);
    expect(page.data.some((session) => session.id === "sess_wait")).toBe(true);
  });

  it("FR-UI-SESS2 creates and reads a session using the live `agent` shape", async () => {
    const created = await client.createSession({ agent: "codex", name: "Contract Session", supervision_enabled: true });
    expect(created.session_id).toMatch(/^sess_/);
    const session = await client.getSession(created.session_id);
    expect(session).toMatchObject({ id: created.session_id, agent_id: "agent_codex", status: "idle" });
  });

  it("FR-UI-SESS4 suspends, resumes and deletes a session", async () => {
    const created = await client.createSession({ agent: "codex", name: "Lifecycle Session" });
    await client.suspendSession(created.session_id);
    expect((await client.getSession(created.session_id)).status).toBe("suspended");
    await client.resumeSession(created.session_id);
    expect((await client.getSession(created.session_id)).status).toBe("idle");
    await client.deleteSession(created.session_id);
    await expect(client.getSession(created.session_id)).rejects.toMatchObject({ code: "session_not_found" });
  });

  it("FR-UI-SESS5 parks and completes a supervised session", async () => {
    const created = await client.createSession({ agent: "codex", name: "Supervised Session", supervision_enabled: true });
    await client.parkSession(created.session_id);
    expect((await client.getSession(created.session_id)).status).toBe("waiting");
    await client.completeSession(created.session_id);
    expect((await client.getSession(created.session_id)).status).toBe("waiting");
  });

  it("FR-UI-SESS6 returns a snapshot projection for first paint", async () => {
    const snapshot = await client.getSnapshot("sess_run");
    expect(snapshot).toMatchObject({ session_id: "sess_run", status: "running" });
  });

  it("FR-UI-TURN1 FR-UI-TURN2 FR-UI-TURN6 sends a turn and observes terminal state", async () => {
    const created = await client.createTurn("sess_run", "hello contract", "contract-idem-1");
    expect(created.turn_id).toMatch(/^turn_/);
    let turn = await client.getTurn(created.turn_id);
    for (let attempt = 0; attempt < 40 && turn.status !== "succeeded"; attempt += 1) {
      await new Promise((resolve) => setTimeout(resolve, 100));
      turn = await client.getTurn(created.turn_id);
    }
    expect(turn.status).toBe("succeeded");
    expect(turn.output).toContain("模拟");
  });

  it("FR-UI-APP3 decides a pending approval and rejects a second decision", async () => {
    const page = await client.listApprovals({ status: "pending" });
    const pending = page.data.find((item) => item.id === "ap_1") as Approval;
    expect(pending).toBeTruthy();
    const decided = await client.decideApproval("ap_1", "approve");
    expect(decided.status).toBe("approved");
    await expect(client.decideApproval("ap_1", "deny")).rejects.toMatchObject({
      code: "approval_not_pending",
      status: 409,
    });
  });

  it("FR-UI-ESC3 replies to an escalation without claiming resolution", async () => {
    const page = await client.listEscalations({ status: "open" });
    const open = page.data.find((item) => item.id === "esc_1") as Escalation;
    expect(open).toBeTruthy();
    await client.replyEscalation("esc_1", "允许删除");
    const after = await client.listEscalations({ status: "awaiting_reply" });
    expect(after.data.some((item) => item.id === "esc_1")).toBe(true);
  });

  it("FR-UI-RT1 normalizes the fake runtime's uppercase SSE envelope", async () => {
    const controller = new AbortController();
    const response = await fetch(`${server.url}/v1/events`, {
      headers: { Authorization: `Bearer ${server.token}`, Accept: "text/event-stream" },
      signal: controller.signal,
    });
    expect(response.status).toBe(200);
    const reader = response.body!.getReader();
    const decoder = new TextDecoder();
    let text = "";
    server.emit("turn.queued", { source: "api" }, "sess_run", "turn_sse");
    for (let attempt = 0; attempt < 20 && !text.includes("event: turn.queued"); attempt += 1) {
      const { value, done } = await reader.read();
      if (done) break;
      text += decoder.decode(value, { stream: true });
    }
    controller.abort();
    expect(text).toContain("event: turn.queued");
    expect(text).toContain('"Type":"turn.queued"');
    const dataLine = text.split("\n").find((line) => line.startsWith("data: "));
    const normalized = normalizeEvent(dataLine!.slice(6));
    expect(normalized).toMatchObject({ type: "turn.queued", session_id: "sess_run", turn_id: "turn_sse" });
  });

  it("FR-UI-CONN6 surfaces a problem+json for unknown routes", async () => {
    const response = await fetch(`${server.url}/v1/does-not-exist`, {
      headers: { Authorization: `Bearer ${server.token}` },
    });
    expect(response.status).toBe(404);
    const body = (await response.json()) as { code: string };
    expect(body.code).toBe("not_found");
  });
});
