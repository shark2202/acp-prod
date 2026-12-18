import type {
  Agent,
  Approval,
  Escalation,
  HttpLogEntry,
  Page,
  Principal,
  Problem,
  Session,
  Turn,
} from "./types";
import { newId, requestId as makeRequestId } from "./id";

export class ApiError extends Error {
  readonly problem: Problem;
  readonly status: number;
  readonly code: string;
  readonly requestId?: string;

  constructor(problem: Problem) {
    super(problem.detail || problem.title || problem.code);
    this.name = "ApiError";
    this.problem = problem;
    this.status = problem.status;
    this.code = problem.code;
    this.requestId = problem.request_id;
  }
}

export function isApiError(error: unknown): error is ApiError {
  return error instanceof ApiError;
}

export function normalizeBaseUrl(input: string): string {
  const raw = (input || "").trim();
  if (!raw) {
    if (typeof globalThis.location !== "undefined") return globalThis.location.origin;
    return "http://127.0.0.1:8080";
  }
  try {
    const url = new URL(raw);
    let path = url.pathname.replace(/\/+$/, "");
    if (path === "/v1") path = "";
    return `${url.origin}${path}`;
  } catch {
    return raw.replace(/\/+$/, "").replace(/\/v1$/, "");
  }
}

export type LogSink = (entry: HttpLogEntry) => void;
let logSink: LogSink | null = null;
let unauthorizedHandler: (() => void) | null = null;

export function setApiLogSink(sink: LogSink | null): void {
  logSink = sink;
}

export function setUnauthorizedHandler(handler: (() => void) | null): void {
  unauthorizedHandler = handler;
}

interface RequestOptions {
  method?: "GET" | "POST" | "PATCH" | "PUT" | "DELETE";
  query?: Record<string, string | number | boolean | undefined | null>;
  body?: unknown;
  idempotencyKey?: string;
  signal?: AbortSignal;
  timeoutMs?: number;
}

function withQuery(path: string, query: RequestOptions["query"]): string {
  if (!query) return path;
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(query)) {
    if (value === undefined || value === null || value === "") continue;
    params.set(key, String(value));
  }
  const qs = params.toString();
  return qs ? `${path}?${qs}` : path;
}

function timeoutSignal(external: AbortSignal | undefined, timeoutMs: number): AbortSignal {
  const timeout = AbortSignal.timeout(timeoutMs);
  if (!external) return timeout;
  if (typeof AbortSignal.any === "function") return AbortSignal.any([external, timeout]);
  return timeout;
}

async function readProblem(response: Response): Promise<Problem> {
  let body: Record<string, unknown> | null = null;
  try {
    const text = await response.text();
    if (text) body = JSON.parse(text) as Record<string, unknown>;
  } catch {
    body = null;
  }
  const b = (body ?? {}) as Partial<Problem> & Record<string, unknown>;
  return {
    ...(b as object),
    type: b.type,
    title: b.title || response.statusText || "请求失败",
    status: typeof b.status === "number" ? b.status : response.status,
    code: b.code || `http_${response.status}`,
    detail: b.detail,
    request_id: b.request_id || response.headers.get("x-request-id") || undefined,
    retry_after: b.retry_after,
    errors: b.errors,
    base: b.base,
    current_revision: b.current_revision,
    current_digest: b.current_digest,
    diff: b.diff,
  };
}

export class ApiClient {
  readonly baseUrl: string;
  private readonly token: string;

  constructor(baseUrl: string, token: string) {
    this.baseUrl = normalizeBaseUrl(baseUrl);
    this.token = token;
  }

  private async request<T>(path: string, options: RequestOptions = {}): Promise<T> {
    const method = options.method ?? "GET";
    const url = `${this.baseUrl}${withQuery(path, options.query)}`;
    const id = makeRequestId();
    const started = performance.now();
    const headers: Record<string, string> = {
      Authorization: `Bearer ${this.token}`,
      Accept: "application/json",
      "X-Request-ID": id,
    };
    if (options.body !== undefined) headers["Content-Type"] = "application/json";
    if (options.idempotencyKey) headers["Idempotency-Key"] = options.idempotencyKey;

    let response: Response;
    try {
      response = await fetch(url, {
        method,
        headers,
        body: options.body === undefined ? undefined : JSON.stringify(options.body),
        signal: timeoutSignal(options.signal, options.timeoutMs ?? 30_000),
      });
    } catch (error) {
      logSink?.({
        id: newId("http"),
        at: new Date().toISOString(),
        method,
        path: path.split("?")[0] ?? path,
        status: 0,
        durationMs: Math.round(performance.now() - started),
        code: "network_error",
      });
      throw error;
    }

    const durationMs = Math.round(performance.now() - started);
    let problem: Problem | null = null;

    if (!response.ok) {
      problem = await readProblem(response);
      logSink?.({
        id: newId("http"),
        at: new Date().toISOString(),
        method,
        path: path.split("?")[0] ?? path,
        status: response.status,
        durationMs,
        requestId: problem.request_id,
        code: problem.code,
      });
      if (response.status === 401) unauthorizedHandler?.();
      throw new ApiError(problem);
    }

    logSink?.({
      id: newId("http"),
      at: new Date().toISOString(),
      method,
      path: path.split("?")[0] ?? path,
      status: response.status,
      durationMs,
      requestId: response.headers.get("x-request-id") || undefined,
    });

    if (response.status === 204) return undefined as T;
    const contentType = response.headers.get("content-type") || "";
    if (contentType.includes("application/json")) return (await response.json()) as T;
    return (await response.text()) as T;
  }

  whoami(): Promise<Principal> {
    return this.request<Principal>("/v1/whoami");
  }

  listSessions(params: { status?: string; agent_id?: string; after?: string; limit?: number } = {}) {
    return this.request<Page<Session>>("/v1/sessions", { query: params });
  }

  getSession(id: string): Promise<Session> {
    return this.request<Session>(`/v1/sessions/${encodeURIComponent(id)}`);
  }

  createSession(
    body: {
      agent: string;
      name?: string;
      workdir?: string;
      permission_policy?: string;
      supervision_enabled?: boolean;
    },
    idempotencyKey?: string,
  ) {
    return this.request<{ session_id: string; status?: string }>("/v1/sessions", {
      method: "POST",
      body,
      idempotencyKey,
    });
  }

  patchSession(id: string, body: unknown) {
    return this.request<Session>(`/v1/sessions/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body,
    });
  }

  deleteSession(id: string) {
    return this.request<void>(`/v1/sessions/${encodeURIComponent(id)}`, { method: "DELETE" });
  }

  suspendSession(id: string) {
    return this.request<unknown>(`/v1/sessions/${encodeURIComponent(id)}/suspend`, { method: "POST" });
  }

  resumeSession(id: string) {
    return this.request<unknown>(`/v1/sessions/${encodeURIComponent(id)}/resume`, { method: "POST" });
  }

  parkSession(id: string) {
    return this.request<unknown>(`/v1/sessions/${encodeURIComponent(id)}/park`, { method: "POST" });
  }

  completeSession(id: string, body: { summary?: string; idempotency_key?: string } = {}) {
    return this.request<unknown>(`/v1/sessions/${encodeURIComponent(id)}/complete`, {
      method: "POST",
      body,
      idempotencyKey: body.idempotency_key,
    });
  }

  getSnapshot(id: string) {
    return this.request<Record<string, unknown>>(`/v1/sessions/${encodeURIComponent(id)}/snapshot`);
  }

  listTurns(sessionId: string, params: { after?: string; limit?: number } = {}) {
    return this.request<Page<Turn>>(`/v1/sessions/${encodeURIComponent(sessionId)}/turns`, {
      query: params,
    });
  }

  getTurn(id: string): Promise<Turn> {
    return this.request<Turn>(`/v1/turns/${encodeURIComponent(id)}`);
  }

  createTurn(
    sessionId: string,
    text: string,
    idempotencyKey: string,
    resources?: unknown[],
  ) {
    return this.request<{ turn_id: string }>(`/v1/sessions/${encodeURIComponent(sessionId)}/turns`, {
      method: "POST",
      body: { text, ...(resources && resources.length ? { resources } : {}) },
      idempotencyKey,
    });
  }

  cancelTurn(id: string) {
    return this.request<unknown>(`/v1/turns/${encodeURIComponent(id)}/cancel`, { method: "POST" });
  }

  listApprovals(params: { status?: string; session_id?: string; limit?: number } = {}) {
    return this.request<Page<Approval>>("/v1/approvals", { query: params });
  }

  decideApproval(id: string, decision: "approve" | "deny", remember?: unknown) {
    return this.request<Approval>(`/v1/approvals/${encodeURIComponent(id)}/decide`, {
      method: "POST",
      body: { decision, ...(remember ? { remember } : {}) },
      idempotencyKey: newId("idem"),
    });
  }

  listEscalations(params: { status?: string; session_id?: string; limit?: number } = {}) {
    return this.request<Page<Escalation>>("/v1/escalations", { query: params });
  }

  replyEscalation(id: string, text: string) {
    return this.request<unknown>(`/v1/escalations/${encodeURIComponent(id)}/reply`, {
      method: "POST",
      body: { text },
      idempotencyKey: newId("idem"),
    });
  }

  listAgents(params: { after?: string; limit?: number } = {}) {
    return this.request<Page<Agent>>("/v1/agents", { query: params });
  }

  getAgent(id: string): Promise<Agent> {
    return this.request<Agent>(`/v1/agents/${encodeURIComponent(id)}`);
  }

  // --- shared GenUI semantic contract ---------------------------------------
  genuiTemplates() {
    return this.request<{ templates: import("../genui/types").GenUITemplate[] }>("/v1/genui/templates");
  }

  genuiWorkbench(workbench: string) {
    return this.request<{ revision: number; plan: import("../genui/types").GenUIPlan; digest: string }>(
      "/v1/genui/workbench",
      { query: { workbench } },
    );
  }

  genuiPublish(workbench: string, body: { base: number; template?: string; definition?: unknown }) {
    return this.request<{ workbench: string; revision: number; digest: string }>(
      `/v1/genui/workbench/${encodeURIComponent(workbench)}`,
      { method: "PUT", body },
    );
  }

  genuiExport(workbench: string) {
    return this.request<{ format: string; schema: number; digest: string; definition: unknown }>(
      `/v1/genui/workbench/${encodeURIComponent(workbench)}/export`,
    );
  }

  genuiImport(workbench: string, body: { base: number; template?: unknown; definition?: unknown }) {
    return this.request<{
      workbench: string;
      revision: number;
      digest: string;
      rebound?: { dropped_actions: string[]; dropped_queries: string[]; downgraded_nodes: string[] };
    }>(`/v1/genui/workbench/${encodeURIComponent(workbench)}/import`, { method: "POST", body });
  }

  genuiRollback(workbench: string, toRevision: number) {
    return this.request<{ workbench: string; revision: number; digest: string }>(
      `/v1/genui/workbench/${encodeURIComponent(workbench)}/rollback`,
      { method: "POST", body: { to_revision: toRevision } },
    );
  }

  genuiQuery(body: { query: string; args?: Record<string, unknown>; generation?: number }) {
    return this.request<import("../genui/types").GenUISnapshot>("/v1/genui/query", { method: "POST", body });
  }

  genuiConfirm(body: { operation: string; resource_id: string; expected_version: number; args: Record<string, unknown> }) {
    return this.request<import("../genui/types").GenUIConfirmation>("/v1/genui/intents/confirm", {
      method: "POST",
      body,
    });
  }

  genuiAct(body: {
    operation: string;
    resource_id: string;
    expected_version: number;
    args: Record<string, unknown>;
    confirmation_id?: string;
  }) {
    return this.request<import("../genui/types").GenUIReceipt>("/v1/genui/intents", { method: "POST", body });
  }

  genuiPutResult(callId: string, body: Record<string, unknown>) {
    return this.request<Record<string, unknown>>(`/v1/genui/results/${encodeURIComponent(callId)}`, {
      method: "PUT",
      body,
    });
  }

  genuiGetResult(callId: string) {
    return this.request<Record<string, unknown>>(`/v1/genui/results/${encodeURIComponent(callId)}`);
  }

  genuiIssueAppTicket(callId: string) {
    return this.request<{
      ticket: string;
      path: string;
      call_id: string;
      result_version: number;
      expires_at: string;
      one_time: boolean;
    }>(`/v1/genui/results/${encodeURIComponent(callId)}/app-ticket`, { method: "POST", body: {} });
  }

  genuiHandoffIssue(body: { session_id: string; call_id: string; result_version?: number; host: string; ttl_seconds?: number }) {
    return this.request<Record<string, unknown>>("/v1/genui/handoff/tickets", { method: "POST", body });
  }

  genuiHandoffRedeem(id: string, body: Record<string, unknown> = {}) {
    return this.request<import("../genui/types").GenUIRedeemResult>(
      `/v1/genui/handoff/tickets/${encodeURIComponent(id)}/redeem`,
      { method: "POST", body },
    );
  }

  genuiHandoffRevoke(id: string) {
    return this.request<Record<string, unknown>>(`/v1/genui/handoff/tickets/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  }

  genuiEpochSwitch(sessionId: string) {
    return this.request<Record<string, unknown>>("/v1/genui/epoch/switch", { method: "POST", body: { session_id: sessionId } });
  }
}
