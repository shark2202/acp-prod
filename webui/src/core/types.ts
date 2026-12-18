export type ISODate = string;

export interface Principal {
  workspace_id: string;
  environment_id: string;
  scopes: string[];
  kind: string;
  session_id?: string;
}

export interface Agent {
  id: string;
  key: string;
  name: string;
  adapter?: string;
  argv?: unknown[];
  access_mode?: string;
  status?: string;
  cwd?: string;
  env_allow?: string[];
  env_block?: string[];
  capabilities?: Record<string, unknown>;
  last_error?: string;
  created_at?: ISODate;
  updated_at?: ISODate;
  [key: string]: unknown;
}

export type SessionStatus =
  | "provisioning"
  | "idle"
  | "running"
  | "waiting"
  | "suspended"
  | "failed"
  | "closed"
  | string;

export interface Session {
  id: string;
  key?: string;
  agent_id: string;
  name?: string;
  mode?: string;
  status: SessionStatus;
  wait_reason?: string;
  workdir?: string;
  permission_policy?: string;
  supervision_enabled?: boolean;
  metadata?: Record<string, unknown>;
  usage?: Usage;
  created_at?: ISODate;
  updated_at?: ISODate;
  last_active_at?: ISODate;
  closed_at?: ISODate;
  [key: string]: unknown;
}

export interface Usage {
  input_tokens?: number;
  output_tokens?: number;
  inputTokens?: number;
  outputTokens?: number;
  cached_input_tokens?: number;
  cost_usd?: number | null;
  active_minutes?: number;
  tokens_reported?: boolean;
  context_reported?: boolean;
  context_tokens?: number | null;
  cost_status?: "ok" | "unreported_tokens" | "no_pricing" | "invalid_pricing" | string;
  currency?: string;
  pricing_source?: string;
  pricing_fetched_at?: string;
  model?: string;
  provider?: string;
  [key: string]: unknown;
}

export type TurnStatus =
  | "queued"
  | "running"
  | "succeeded"
  | "failed"
  | "cancelled"
  | string;

export interface Turn {
  id: string;
  session_id: string;
  status: TurnStatus;
  source?: string;
  input?: unknown;
  output?: unknown;
  error?: unknown;
  idempotency_key?: string;
  queued_at?: ISODate;
  started_at?: ISODate;
  ended_at?: ISODate;
  [key: string]: unknown;
}

export type ApprovalStatus =
  | "pending"
  | "approved"
  | "denied"
  | "expired"
  | "cancelled"
  | string;

export interface Approval {
  id: string;
  session_id: string;
  turn_id?: string;
  kind: string;
  status: ApprovalStatus;
  request?: Record<string, unknown>;
  expires_at?: ISODate;
  created_at?: ISODate;
  decided_by?: string;
  decided_at?: ISODate;
  [key: string]: unknown;
}

export type EscalationStatus =
  | "open"
  | "notifying"
  | "awaiting_reply"
  | "nudged"
  | "resolved"
  | "expired"
  | "cancelled"
  | string;

export interface EscalationNotification {
  channel?: string;
  status?: string;
  delivery_id?: string;
  code?: string;
  at?: ISODate;
  [key: string]: unknown;
}

export interface Escalation {
  id: string;
  session_id: string;
  kind: string;
  status: EscalationStatus;
  resolution?: string;
  reason?: string;
  question?: string;
  reply?: string;
  notifications?: EscalationNotification[];
  created_at?: ISODate;
  updated_at?: ISODate;
  resolved_at?: ISODate;
  [key: string]: unknown;
}

export interface EventEnvelope {
  id: string;
  seq: number;
  workspace_id?: string;
  session_id?: string;
  turn_id?: string;
  type: string;
  occurred_at: ISODate;
  data?: Record<string, unknown>;
  trace_id?: string;
  storage_ref?: string;
  raw?: unknown;
}

export interface Problem {
  type?: string;
  title?: string;
  status: number;
  code: string;
  detail?: string;
  request_id?: string;
  retry_after?: number;
  errors?: Array<{ field?: string; code?: string; detail?: string }>;
  base?: number;
  current_revision?: number;
  current_digest?: string;
  diff?: Array<{ pointer: string; kind: string; before?: unknown; after?: unknown }>;
  extra?: Record<string, unknown>;
}

export interface Page<T> {
  data: T[];
  next_cursor?: string;
  has_more?: boolean;
}

export interface EventPage {
  data: EventEnvelope[];
  has_more?: boolean;
  next_cursor?: string;
}

export interface HttpLogEntry {
  id: string;
  at: string;
  method: string;
  path: string;
  status: number;
  durationMs: number;
  requestId?: string;
  code?: string;
}

export interface Capability {
  id: string;
  available: boolean;
  reason?: string;
  gap?: string;
}

export interface TurnTool {
  id: string;
  title: string;
  kind: string;
  status: string;
  inputSummary?: string;
  outputSummary?: string;
  locations?: unknown;
  raw?: Record<string, unknown>;
}

export interface PlanStep {
  text: string;
  status?: string;
}

export interface TurnView {
  id: string;
  clientId?: string;
  sessionId: string;
  status: TurnStatus | "sending";
  inputText: string;
  output: string;
  thinking: string;
  tools: TurnTool[];
  plan: PlanStep[];
  usage?: Usage;
  stopReason?: string;
  error?: { code?: string; message?: string } | string;
  queuedAt?: ISODate;
  startedAt?: ISODate;
  endedAt?: ISODate;
  degraded?: boolean;
  source?: string;
  rawTurn?: Turn;
}
