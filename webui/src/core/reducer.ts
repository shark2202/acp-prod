import type { EventEnvelope, Session, Turn, TurnTool, TurnView, Usage } from "./types";
import { asText, isTerminalTurn, isoOrUndefined } from "./format";

type Raw = Record<string, unknown>;

function pick<T>(raw: Raw, lower: string, upper: string): T | undefined {
  return (raw[lower] ?? raw[upper]) as T | undefined;
}

/** Normalize the runtime's current uppercase Go JSON and the documented lowercase shape. */
export function normalizeEvent(raw: unknown, fallback?: { id?: string; event?: string }): EventEnvelope | null {
  let value = raw;
  if (typeof raw === "string") {
    try {
      value = JSON.parse(raw);
    } catch {
      return null;
    }
  }
  if (!value || typeof value !== "object") return null;
  const obj = value as Raw;
  const id = pick<string>(obj, "id", "ID") ?? fallback?.id;
  const type = pick<string>(obj, "type", "Type") ?? fallback?.event;
  const seqRaw = pick<number | string>(obj, "seq", "Seq");
  const seq = typeof seqRaw === "number" ? seqRaw : Number(seqRaw);
  if (!id || !type || !Number.isFinite(seq)) return null;
  const occurred = pick<string>(obj, "occurred_at", "OccurredAt") ?? "";
  const data = pick<Record<string, unknown>>(obj, "data", "Data");
  return {
    id,
    seq,
    workspace_id: pick<string>(obj, "workspace_id", "WorkspaceID"),
    session_id: pick<string>(obj, "session_id", "SessionID"),
    turn_id: pick<string>(obj, "turn_id", "TurnID"),
    type,
    occurred_at: occurred,
    data: data && typeof data === "object" ? data : {},
    trace_id: pick<string>(obj, "trace_id", "TraceID"),
    storage_ref: pick<string>(obj, "storage_ref", "StorageRef"),
    raw: value,
  };
}

export function inputText(input: unknown): string {
  if (typeof input === "string") return input;
  if (input && typeof input === "object") {
    const obj = input as Raw;
    const text = obj["text"] ?? obj["Text"];
    if (typeof text === "string") return text;
  }
  return "";
}

export function outputText(output: unknown): string {
  if (typeof output === "string") return output;
  if (output && typeof output === "object") {
    const obj = output as Raw;
    const openui = obj["openui"] ?? obj["openui_lang"] ?? obj["openuiLang"];
    if (typeof openui === "string") return openui;
    const text = obj["text"] ?? obj["Text"] ?? obj["output_summary"] ?? obj["OutputSummary"];
    if (typeof text === "string") return text;
    if (Object.keys(obj).length === 0) return "";
  }
  return "";
}

export function turnFromApi(turn: Turn): TurnView {
  return {
    id: turn.id,
    sessionId: turn.session_id,
    status: turn.status,
    inputText: inputText(turn.input),
    output: outputText(turn.output),
    thinking: "",
    tools: [],
    plan: [],
    usage: turn.usage as Usage | undefined,
    error: normalizeTurnError(turn.error),
    queuedAt: turn.queued_at,
    startedAt: turn.started_at,
    endedAt: turn.ended_at,
    source: turn.source,
    degraded: isTerminalTurn(turn.status) && !outputText(turn.output),
    rawTurn: turn,
  };
}

function normalizeTurnError(error: unknown): TurnView["error"] {
  if (!error) return undefined;
  if (typeof error === "string") return { code: error };
  if (typeof error === "object") {
    const obj = error as Raw;
    return {
      code: typeof obj["code"] === "string" ? obj["code"] : undefined,
      message: typeof obj["message"] === "string" ? obj["message"] : undefined,
    };
  }
  return asText(error);
}

export function emptyTurnView(sessionId: string, id: string, status: TurnView["status"] = "queued"): TurnView {
  return {
    id,
    sessionId,
    status,
    inputText: "",
    output: "",
    thinking: "",
    tools: [],
    plan: [],
    usage: undefined,
  };
}

function appendText(current: string, delta: unknown): string {
  if (typeof delta !== "string" || delta.length === 0) return current;
  return current + delta;
}

function textDelta(data: Raw | undefined): string | undefined {
  if (!data) return undefined;
  const value = data["text"] ?? data["Text"] ?? data["text_delta"] ?? data["delta"];
  return typeof value === "string" ? value : undefined;
}

function toolFromData(data: Raw | undefined, status: string): TurnTool {
  const d = data ?? {};
  const id =
    (typeof d["tool_call_id"] === "string" && d["tool_call_id"]) ||
    (typeof d["toolCallId"] === "string" && d["toolCallId"]) ||
    (typeof d["id"] === "string" && d["id"]) ||
    `tool_${String(d["tool"] ?? "unknown")}`;
  return {
    id,
    title: typeof d["title"] === "string" ? d["title"] : String(d["tool"] ?? "工具"),
    kind: typeof d["kind"] === "string" ? d["kind"] : "other",
    status,
    inputSummary:
      typeof d["input_summary"] === "string"
        ? d["input_summary"]
        : typeof d["inputSummary"] === "string"
          ? d["inputSummary"]
          : undefined,
    outputSummary:
      typeof d["output_summary"] === "string"
        ? d["output_summary"]
        : typeof d["outputSummary"] === "string"
          ? d["outputSummary"]
          : undefined,
    locations: d["locations"],
    raw: d,
  };
}

function upsertTool(tools: TurnTool[], next: TurnTool): TurnTool[] {
  const index = tools.findIndex((tool) => tool.id === next.id);
  if (index === -1) return [...tools, next];
  const copy = tools.slice();
  copy[index] = { ...tools[index], ...next, raw: next.raw };
  return copy;
}

function planFromData(data: Raw | undefined): TurnView["plan"] {
  const steps = data?.["steps"] ?? data?.["plan"];
  if (!Array.isArray(steps)) return [];
  return steps.map((step) => {
    if (typeof step === "string") return { text: step };
    if (step && typeof step === "object") {
      const obj = step as Raw;
      return {
        text: String(obj["text"] ?? obj["title"] ?? obj["step"] ?? ""),
        status: typeof obj["status"] === "string" ? obj["status"] : undefined,
      };
    }
    return { text: String(step) };
  });
}

/** Apply one turn.* event to a TurnView. Returns null when the event is not a turn event. */
export function applyTurnEvent(view: TurnView, event: EventEnvelope): TurnView | null {
  if (!event.type.startsWith("turn.")) return null;
  const data = event.data;
  const next: TurnView = { ...view, tools: view.tools.slice(), plan: view.plan.slice() };
  switch (event.type) {
    case "turn.queued":
      next.status = "queued";
      next.queuedAt = next.queuedAt ?? event.occurred_at;
      break;
    case "turn.started":
      next.status = "running";
      next.startedAt = next.startedAt ?? event.occurred_at;
      break;
    case "turn.output.delta":
      next.output = appendText(next.output, textDelta(data));
      break;
    case "turn.thinking.delta":
      next.thinking = appendText(next.thinking, textDelta(data));
      break;
    case "turn.tool.started":
      next.tools = upsertTool(next.tools, toolFromData(data, "pending"));
      break;
    case "turn.tool.completed": {
      const tool = toolFromData(data, "completed");
      next.tools = upsertTool(next.tools, tool);
      break;
    }
    case "turn.plan.updated":
      next.plan = planFromData(data);
      break;
    case "turn.usage":
      next.usage = { ...(next.usage ?? {}), ...(data ?? {}) } as Usage;
      break;
    case "turn.completed":
      next.status = "succeeded";
      next.stopReason = typeof data?.["stop_reason"] === "string" ? data["stop_reason"] : next.stopReason;
      next.endedAt = event.occurred_at;
      if (data) next.usage = { ...(next.usage ?? {}), ...data } as Usage;
      next.degraded = !next.output && !next.thinking && next.tools.length === 0;
      break;
    case "turn.failed":
      next.status = "failed";
      next.endedAt = event.occurred_at;
      next.error = {
        code: typeof data?.["code"] === "string" ? data["code"] : undefined,
        message: typeof data?.["message"] === "string" ? data["message"] : undefined,
      };
      next.degraded = !next.output && !next.thinking && next.tools.length === 0;
      break;
    case "turn.cancelled":
      next.status = "cancelled";
      next.endedAt = event.occurred_at;
      break;
    default:
      return null;
  }
  return next;
}

/** Apply session.* state fields. Returns a new Session when changed. */
export function applySessionEvent(session: Session, event: EventEnvelope): Session | null {
  if (!event.type.startsWith("session.")) return null;
  const data = event.data ?? {};
  const next: Session = { ...session };
  switch (event.type) {
    case "session.created":
      return next;
    case "session.ready":
    case "session.resumed":
      next.status = "idle";
      break;
    case "session.parked": {
      next.status = "waiting";
      const reason = data["wait_reason"];
      if (typeof reason === "string") next.wait_reason = reason;
      break;
    }
    case "session.unparked":
      next.status = "running";
      break;
    case "session.failed":
      next.status = "failed";
      if (typeof data["code"] === "string") next.last_error = data["code"];
      break;
    case "session.closed":
      next.status = "closed";
      break;
    case "session.resume_failed":
    case "session.reclaimed":
    case "session.suspended":
      next.status = "suspended";
      if (typeof data["code"] === "string") next.last_error = data["code"];
      break;
    default:
      return null;
  }
  next.updated_at = event.occurred_at || next.updated_at;
  return next;
}

export function sessionAttention(
  session: Session,
  approvalBySession: Set<string>,
  escalationBySession: Set<string>,
): "escalation" | "approval" | "failed" | "waiting" | "none" {
  if (escalationBySession.has(session.id)) return "escalation";
  if (approvalBySession.has(session.id)) return "approval";
  if (session.status === "failed") return "failed";
  if (session.status === "waiting") return "waiting";
  return "none";
}

export function sortByCreatedDesc<T extends { created_at?: string }>(items: T[]): T[] {
  return items.slice().sort((a, b) => {
    const left = Date.parse(a.created_at ?? "") || 0;
    const right = Date.parse(b.created_at ?? "") || 0;
    return right - left;
  });
}

export function normalizeResync(payload: unknown): { reason: string; lastSeq?: number } {
  if (payload && typeof payload === "object") {
    const obj = payload as Raw;
    return {
      reason: typeof obj["reason"] === "string" ? obj["reason"] : "resync",
      lastSeq: typeof obj["last_seq"] === "number" ? obj["last_seq"] : undefined,
    };
  }
  return { reason: typeof payload === "string" ? payload : "resync" };
}

export function eventSessionId(event: EventEnvelope): string | undefined {
  return event.session_id || undefined;
}

export function eventTurnId(event: EventEnvelope): string | undefined {
  return event.turn_id || undefined;
}

export function asIso(value: unknown): string | undefined {
  return isoOrUndefined(value);
}
