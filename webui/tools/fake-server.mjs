#!/usr/bin/env node
/**
 * Fake ACP Prod server for contract tests and browser E2E.
 *
 * It implements the subset of /v1 used by the WebUI, including SSE with the
 * runtime's current uppercase Go event envelope. It optionally serves the
 * built SPA from --static so tests run same-origin, matching the required
 * deployment topology. It is NOT a runtime substitute.
 */
import http from "node:http";
import { createReadStream, existsSync, statSync } from "node:fs";
import { readFile } from "node:fs/promises";
import path from "node:path";

const DEFAULT_TOKEN = "demo-token";

export async function startFakeServer(options = {}) {
  const token = options.token ?? DEFAULT_TOKEN;
  const staticDir = options.staticDir ? path.resolve(options.staticDir) : null;
  let state = createState();
  const clients = new Set();
  let seq = 0;
  const history = [];

  function reset() {
    state = createState();
    seq = 0;
    history.length = 0;
  }

  function problem(res, status, code, detail) {
    const body = JSON.stringify({
      type: `https://acp.prod/errors/${code}`,
      title: code.replaceAll("_", " "),
      status,
      code,
      detail,
      request_id: `req_fake_${Date.now()}`,
    });
    res.writeHead(status, { "content-type": "application/problem+json" });
    res.end(body);
  }

  function json(res, status, body) {
    res.writeHead(status, { "content-type": "application/json" });
    res.end(JSON.stringify(body));
  }

  function eventEnvelope(type, data, sessionId, turnId) {
    seq += 1;
    const envelope = {
      ID: `evt_${seq}`,
      Seq: seq,
      WorkspaceID: state.workspace,
      EnvironmentID: state.environment,
      SessionID: sessionId ?? "",
      TurnID: turnId ?? "",
      Type: type,
      OccurredAt: new Date().toISOString(),
      Data: data ?? {},
    };
    history.push(envelope);
    for (const client of clients) {
      if (!client.types.length || matchesTypes(type, client.types)) {
        client.res.write(`id: ${seq}\nevent: ${type}\ndata: ${JSON.stringify(envelope)}\n\n`);
      }
    }
    return seq;
  }

  function matchesTypes(type, types) {
    return types.some((prefix) => (prefix.endsWith("*") ? type.startsWith(prefix.slice(0, -1)) : type === prefix));
  }

  function auth(req) {
    const header = req.headers.authorization ?? "";
    return header === `Bearer ${token}`;
  }

  async function readBody(req) {
    const chunks = [];
    let size = 0;
    for await (const chunk of req) {
      size += chunk.length;
      if (size > 1 << 20) throw new Error("body too large");
      chunks.push(chunk);
    }
    if (!chunks.length) return {};
    return JSON.parse(Buffer.concat(chunks).toString("utf8"));
  }

  function serveStatic(req, res, pathname) {
    if (!staticDir) return false;
    if (pathname === "/healthz") return false;
    let filePath = path.join(staticDir, pathname === "/" ? "index.html" : pathname);
    if (!filePath.startsWith(staticDir)) return false;
    if (!existsSync(filePath) || statSync(filePath).isDirectory()) {
      filePath = path.join(staticDir, "index.html");
    }
    if (!existsSync(filePath)) return false;
    const ext = path.extname(filePath);
    const types = {
      ".html": "text/html; charset=utf-8",
      ".js": "text/javascript; charset=utf-8",
      ".css": "text/css; charset=utf-8",
      ".map": "application/json",
      ".svg": "image/svg+xml",
      ".png": "image/png",
      ".ico": "image/x-icon",
      ".json": "application/json",
    };
    res.writeHead(200, {
      "content-type": types[ext] ?? "application/octet-stream",
      "cache-control": ext === ".html" ? "no-cache" : "public, max-age=31536000, immutable",
    });
    createReadStream(filePath).pipe(res);
    return true;
  }

  const server = http.createServer(async (req, res) => {
    try {
      const url = new URL(req.url ?? "/", `http://${req.headers.host ?? "127.0.0.1"}`);
      const pathname = url.pathname;

      if (pathname === "/healthz") {
        json(res, 200, { status: "ok" });
        return;
      }

      if (pathname === "/__test__/resync" && req.method === "POST") {
        const payload = { reason: "gap_too_old", last_seq: seq };
        for (const client of clients) {
          client.res.write(`event: resync\ndata: ${JSON.stringify(payload)}\n\n`);
        }
        json(res, 200, { ok: true });
        return;
      }

      if (pathname === "/__test__/reset" && req.method === "POST") {
        reset();
        json(res, 200, { ok: true });
        return;
      }

      if (!pathname.startsWith("/v1/")) {
        if (serveStatic(req, res, pathname)) return;
        problem(res, 404, "not_found", "not found");
        return;
      }

      if (!auth(req)) {
        problem(res, 401, "unauthorized", "missing or invalid bearer token");
        return;
      }

      if (pathname === "/v1/whoami" && req.method === "GET") {
        json(res, 200, {
          workspace_id: state.workspace,
          environment_id: state.environment,
          scopes: ["admin:*"],
          kind: "api_key",
          session_id: "",
        });
        return;
      }

      if (pathname === "/v1/agents" && req.method === "GET") {
        json(res, 200, { data: state.agents, has_more: false, next_cursor: "" });
        return;
      }

      if (pathname === "/v1/sessions" && req.method === "GET") {
        let items = state.sessions.slice().sort((a, b) => (a.created_at < b.created_at ? 1 : -1));
        const status = url.searchParams.get("status");
        const agentId = url.searchParams.get("agent_id");
        if (status) items = items.filter((item) => item.status === status);
        if (agentId) items = items.filter((item) => item.agent_id === agentId);
        json(res, 200, { data: items, has_more: false, next_cursor: "" });
        return;
      }

      if (pathname === "/v1/sessions" && req.method === "POST") {
        const body = await readBody(req);
        if (!body.agent) {
          problem(res, 422, "validation_failed", "agent is required");
          return;
        }
        const id = `sess_${state.nextSession++}`;
        const now = new Date().toISOString();
        const session = {
          id,
          key: body.name ? body.name.toLowerCase().replaceAll(/\s+/g, "-") : id,
          agent_id: state.agents.find((agent) => agent.key === body.agent)?.id ?? state.agents[0].id,
          name: body.name || `Session ${state.nextSession}`,
          mode: "managed",
          status: "idle",
          workdir: body.workdir || "/srv/demo",
          permission_policy: body.permission_policy || "approve-reads",
          supervision_enabled: !!body.supervision_enabled,
          created_at: now,
          updated_at: now,
          last_active_at: now,
          usage: { input_tokens: 0, output_tokens: 0 },
        };
        state.sessions.push(session);
        eventEnvelope("session.created", { agent: body.agent }, id);
        json(res, 201, { session_id: id, status: "idle" });
        return;
      }

      const sessionMatch = pathname.match(/^\/v1\/sessions\/([^/]+)(?:\/([^/]+))?$/);
      if (sessionMatch) {
        const [, id, action] = sessionMatch;
        const session = state.sessions.find((item) => item.id === id);
        if (!session) {
          problem(res, 404, "session_not_found", "session not found");
          return;
        }
        if (!action && req.method === "GET") {
          json(res, 200, session);
          return;
        }
        if (!action && req.method === "PATCH") {
          const body = await readBody(req);
          Object.assign(session, { name: body.name ?? session.name, updated_at: new Date().toISOString() });
          json(res, 200, session);
          return;
        }
        if (!action && req.method === "DELETE") {
          session.status = "closed";
          session.updated_at = new Date().toISOString();
          state.sessions = state.sessions.filter((item) => item.id !== id);
          eventEnvelope("session.closed", { reason: "deleted" }, id);
          res.writeHead(204);
          res.end();
          return;
        }
        if (action === "snapshot" && req.method === "GET") {
          json(res, 200, {
            session_id: id,
            status: session.status,
            wait_reason: session.wait_reason ?? "",
            depth: state.turns.filter((turn) => turn.session_id === id && turn.status === "queued").length,
          });
          return;
        }
        if (action === "turns" && req.method === "GET") {
          const items = state.turns.filter((turn) => turn.session_id === id);
          json(res, 200, { data: items, has_more: false, next_cursor: "" });
          return;
        }
        if (action === "turns" && req.method === "POST") {
          const body = await readBody(req);
          const idem = req.headers["idempotency-key"] || body.idempotency_key || "";
          if (idem && state.idempotency.has(idem)) {
            json(res, 202, { turn_id: state.idempotency.get(idem) });
            return;
          }
          if (!body.text) {
            problem(res, 422, "validation_failed", "text is required");
            return;
          }
          if (state.turns.filter((turn) => turn.session_id === id && turn.status === "queued").length >= 32) {
            problem(res, 429, "queue_full", "session queue is full");
            return;
          }
          const turnId = `turn_${state.nextTurn++}`;
          if (idem) state.idempotency.set(idem, turnId);
          const now = new Date().toISOString();
          const turnRecord = {
            id: turnId,
            session_id: id,
            status: "queued",
            source: "api",
            input: { Text: body.text, Source: "api" },
            output: "",
            queued_at: now,
          };
          state.turns.push(turnRecord);
          eventEnvelope("turn.queued", { source: "api", text_len: body.text.length }, id, turnId);
          simulateTurn(id, turnId, body.text);
          json(res, 202, { turn_id: turnId });
          return;
        }
        const lifecycle = {
          suspend: ["suspended", "session.suspended"],
          resume: ["idle", "session.resumed"],
          park: ["waiting", "session.parked"],
          complete: ["waiting", "supervision.completed"],
        };
        if (action && action in lifecycle && req.method === "POST") {
          if (action === "park" && session.status === "running") {
            problem(res, 409, "session_busy", "session has a running turn");
            return;
          }
          const [status, eventType] = lifecycle[action];
          session.status = status;
          session.updated_at = new Date().toISOString();
          if (action === "park") session.wait_reason = "supervision";
          if (action === "complete") session.completed_at = new Date().toISOString();
          eventEnvelope(eventType, action === "park" ? { wait_reason: "supervision" } : {}, id);
          json(res, 200, { session_id: id, status });
          return;
        }
      }

      const turnMatch = pathname.match(/^\/v1\/turns\/([^/]+)(?:\/([^/]+))?$/);
      if (turnMatch) {
        const [, id, action] = turnMatch;
        const turn = state.turns.find((item) => item.id === id);
        if (!turn) {
          problem(res, 404, "turn_not_found", "turn not found");
          return;
        }
        if (!action && req.method === "GET") {
          json(res, 200, turn);
          return;
        }
        if (action === "cancel" && req.method === "POST") {
          if (turn.status === "succeeded" || turn.status === "cancelled" || turn.status === "failed") {
            problem(res, 409, "turn_not_cancellable", "turn is terminal");
            return;
          }
          turn.status = "cancelled";
          turn.ended_at = new Date().toISOString();
          eventEnvelope("turn.cancelled", {}, turn.session_id, id);
          json(res, 200, { turn_id: id, status: "cancelled" });
          return;
        }
      }

      if (pathname === "/v1/approvals" && req.method === "GET") {
        let items = state.approvals;
        const status = url.searchParams.get("status");
        const sessionId = url.searchParams.get("session_id");
        if (status) items = items.filter((item) => item.status === status);
        if (sessionId) items = items.filter((item) => item.session_id === sessionId);
        json(res, 200, { data: items });
        return;
      }

      const approvalMatch = pathname.match(/^\/v1\/approvals\/([^/]+)\/decide$/);
      if (approvalMatch && req.method === "POST") {
        const approval = state.approvals.find((item) => item.id === approvalMatch[1]);
        if (!approval) {
          problem(res, 404, "approval_not_found", "approval not found");
          return;
        }
        if (approval.status !== "pending") {
          problem(res, 409, "approval_not_pending", "approval is not pending");
          return;
        }
        if (Date.parse(approval.expires_at) <= Date.now()) {
          approval.status = "expired";
          eventEnvelope("approval.expired", { approval_id: approval.id }, approval.session_id);
          problem(res, 410, "approval_expired", "approval expired");
          return;
        }
        const body = await readBody(req);
        approval.status = body.decision === "deny" ? "denied" : "approved";
        approval.decided_by = "human";
        approval.decided_at = new Date().toISOString();
        eventEnvelope(
          "approval.decided",
          { approval_id: approval.id, decision: body.decision },
          approval.session_id,
          approval.turn_id,
        );
        json(res, 200, approval);
        return;
      }

      if (pathname === "/v1/escalations" && req.method === "GET") {
        let items = state.escalations;
        const status = url.searchParams.get("status");
        const sessionId = url.searchParams.get("session_id");
        if (status) items = items.filter((item) => item.status === status);
        if (sessionId) items = items.filter((item) => item.session_id === sessionId);
        json(res, 200, { data: items });
        return;
      }

      const escalationMatch = pathname.match(/^\/v1\/escalations\/([^/]+)\/reply$/);
      if (escalationMatch && req.method === "POST") {
        const escalation = state.escalations.find((item) => item.id === escalationMatch[1]);
        if (!escalation) {
          problem(res, 404, "escalation_not_found", "escalation not found");
          return;
        }
        if (["resolved", "expired", "cancelled"].includes(escalation.status)) {
          problem(res, 409, "escalation_closed", "escalation is closed");
          return;
        }
        const body = await readBody(req);
        escalation.status = "awaiting_reply";
        escalation.reply = body.text ?? "";
        escalation.updated_at = new Date().toISOString();
        eventEnvelope(
          "escalation.replied",
          { escalation_id: escalation.id, session_id: escalation.session_id, source: "human" },
          escalation.session_id,
        );
        json(res, 200, escalation);
        return;
      }

      if (pathname === "/v1/events" && req.method === "GET") {
        const types = (url.searchParams.get("types") ?? "")
          .split(",")
          .map((item) => item.trim())
          .filter(Boolean);
        res.writeHead(200, {
          "content-type": "text/event-stream",
          "cache-control": "no-cache",
          connection: "keep-alive",
        });
        res.write(": connected\n\n");
        const lastEventId = Number(req.headers["last-event-id"] ?? url.searchParams.get("last_event_id") ?? 0);
        if (Number.isFinite(lastEventId) && lastEventId > 0) {
          for (const envelope of history.filter((item) => item.Seq > lastEventId)) {
            if (!types.length || matchesTypes(envelope.Type, types)) {
              res.write(`id: ${envelope.Seq}\nevent: ${envelope.Type}\ndata: ${JSON.stringify(envelope)}\n\n`);
            }
          }
        }
        const client = { res, types };
        clients.add(client);
        const heartbeat = setInterval(() => res.write(": keepalive\n\n"), 15_000);
        req.on("close", () => {
          clearInterval(heartbeat);
          clients.delete(client);
        });
        return;
      }

      problem(res, 404, "not_found", `no fake route for ${req.method} ${pathname}`);
    } catch (error) {
      problem(res, 500, "internal_error", error instanceof Error ? error.message : String(error));
    }
  });

  function simulateTurn(sessionId, turnId, text) {
    const record = state.turns.find((item) => item.id === turnId);
    const session = state.sessions.find((item) => item.id === sessionId);
    if (!record || !session) return;
    session.status = "running";
    session.updated_at = new Date().toISOString();
    setTimeout(() => {
      record.status = "running";
      record.started_at = new Date().toISOString();
      eventEnvelope("turn.started", { source: "api" }, sessionId, turnId);
    }, 120);
    if (text.includes("OPENUI_DEMO")) {
      record.output =
        'root = Card([MarkDownRenderer("Generative UI"), ApprovalCard("ap_1", "permission", "run_tests", "Demo approval", "high")])';
    } else if (text.includes("OPENUI_BROKEN")) {
      record.output = "not a program";
    } else {
      const chunks = text.includes("XSS")
        ? ['<img src=x onerror="window.__acpXss=1">']
        : ["这是", "模拟的", "流式回复。"];
      chunks.forEach((chunk, index) => {
        setTimeout(() => {
          if (record.status === "cancelled") return;
          record.output += chunk;
          eventEnvelope("turn.output.delta", { index, text: chunk }, sessionId, turnId);
        }, 260 + index * 120);
      });
    }
    const finishDelay = text.includes("SLOW") ? 3000 : 800;
    setTimeout(() => {
      if (record.status === "cancelled") return;
      if (text.includes("FAIL")) {
        record.status = "failed";
        record.ended_at = new Date().toISOString();
        eventEnvelope("turn.failed", { code: "agent_crashed", retryable: true }, sessionId, turnId);
      } else {
        record.status = "succeeded";
        record.ended_at = new Date().toISOString();
        eventEnvelope(
          "turn.completed",
          { stop_reason: "end_turn", input_tokens: 12, output_tokens: 34 },
          sessionId,
          turnId,
        );
      }
      session.status = session.supervision_enabled ? "waiting" : "idle";
      if (session.status === "waiting") session.wait_reason = "supervision";
      session.updated_at = new Date().toISOString();
      if (session.status === "waiting") {
        eventEnvelope("session.parked", { wait_reason: "supervision" }, sessionId);
      }
    }, finishDelay);
  }

  await new Promise((resolve) => server.listen(options.port ?? 0, "127.0.0.1", resolve));
  const address = server.address();
  const port = typeof address === "object" && address ? address.port : 0;

  return {
    server,
    port,
    url: `http://127.0.0.1:${port}`,
    token,
    state,
    emit: eventEnvelope,
    reset,
    async close() {
      for (const client of clients) {
        try {
          client.res.end();
        } catch {
          // ignore
        }
      }
      clients.clear();
      await new Promise((resolve) => server.close(resolve));
    },
  };
}

function createState() {
  const now = Date.now();
  const iso = (offsetMs = 0) => new Date(now + offsetMs).toISOString();
  return {
    workspace: "ws_demo",
    environment: "env_dev",
    nextSession: 10,
    nextTurn: 100,
    idempotency: new Map(),
    agents: [
      {
        id: "agent_codex",
        key: "codex",
        name: "Codex CLI",
        adapter: "codex-acp",
        access_mode: "managed",
        status: "available",
        capabilities: { configOptions: false, mcp: true },
        created_at: iso(-86400000),
        updated_at: iso(-3600000),
      },
      {
        id: "agent_claude",
        key: "claude",
        name: "Claude Code",
        adapter: "claude-agent-acp",
        access_mode: "managed",
        status: "available",
        capabilities: { configOptions: true, mcp: true },
        created_at: iso(-86400000),
        updated_at: iso(-3600000),
      },
    ],
    sessions: [
      {
        id: "sess_run",
        key: "fix-ci",
        agent_id: "agent_codex",
        name: "修复 CI",
        mode: "managed",
        status: "running",
        workdir: "/srv/demo",
        permission_policy: "approve-reads",
        supervision_enabled: true,
        created_at: iso(-7200000),
        updated_at: iso(-60000),
        last_active_at: iso(-60000),
        usage: { input_tokens: 1200, output_tokens: 3400, cost_usd: 0.02 },
      },
      {
        id: "sess_wait",
        key: "weekly-report",
        agent_id: "agent_claude",
        name: "周报",
        mode: "managed",
        status: "waiting",
        wait_reason: "permission",
        workdir: "/srv/demo",
        permission_policy: "approve-reads",
        supervision_enabled: true,
        created_at: iso(-86400000),
        updated_at: iso(-600000),
        last_active_at: iso(-600000),
        usage: { input_tokens: 900, output_tokens: 2100, cost_usd: 0.01 },
      },
      {
        id: "sess_fail",
        key: "broken",
        agent_id: "agent_codex",
        name: "失败会话",
        mode: "managed",
        status: "failed",
        last_error: "agent_crashed",
        workdir: "/srv/demo",
        permission_policy: "approve-reads",
        supervision_enabled: false,
        created_at: iso(-1800000),
        updated_at: iso(-300000),
        last_active_at: iso(-300000),
        usage: { input_tokens: 100, output_tokens: 50 },
      },
    ],
    turns: [
      {
        id: "turn_seed_1",
        session_id: "sess_run",
        status: "succeeded",
        source: "api",
        input: { Text: "修复 flaky test", Source: "api" },
        output: "",
        queued_at: iso(-120000),
        started_at: iso(-119000),
        ended_at: iso(-60000),
      },
    ],
    approvals: [
      {
        id: "ap_1",
        session_id: "sess_wait",
        turn_id: "turn_seed_2",
        kind: "permission",
        status: "pending",
        request: { tool: "run_tests", risk: "high", summary: "执行 npm test" },
        expires_at: iso(180000),
        created_at: iso(-60000),
      },
      {
        id: "ap_2",
        session_id: "sess_run",
        turn_id: "turn_seed_1",
        kind: "permission",
        status: "pending",
        request: { tool: "write_file", risk: "medium", summary: "写入 tests/fix.spec.ts" },
        expires_at: iso(240000),
        created_at: iso(-30000),
      },
    ],
    escalations: [
      {
        id: "esc_1",
        session_id: "sess_wait",
        kind: "question",
        status: "open",
        question: "是否允许删除旧构建缓存？",
        reason: "需要人工确认",
        notifications: [{ channel: "inbox", status: "sent", at: iso(-300000) }],
        created_at: iso(-300000),
        updated_at: iso(-300000),
      },
    ],
  };
}

const isMain = import.meta.url === `file://${process.argv[1]}`;
if (isMain) {
  const args = process.argv.slice(2);
  const getArg = (name, fallback) => {
    const index = args.indexOf(name);
    return index === -1 ? fallback : args[index + 1];
  };
  const port = Number(getArg("--port", "4173"));
  const staticDir = getArg("--static", "");
  const quiet = args.includes("--quiet");
  const { url, close } = await startFakeServer({ port, staticDir: staticDir || undefined });
  if (!quiet) {
    console.log(`fake ACP Prod listening on ${url} (token: demo-token)`);
    if (staticDir) console.log(`serving static SPA from ${path.resolve(staticDir)}`);
  }
  const shutdown = () => {
    void close().then(() => process.exit(0));
  };
  process.on("SIGINT", shutdown);
  process.on("SIGTERM", shutdown);
}
