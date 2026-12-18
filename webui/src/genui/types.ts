export interface GenUINode {
  kind: string;
  title?: string;
  label?: string;
  text?: string;
  query?: string;
  action?: string;
  primary?: string;
  secondary?: string;
  unit?: string;
  group?: string;
  content?: string;
  columns?: unknown;
  children?: string[];
}

export interface GenUIActionDef {
  kind: string;
  page?: string;
  params?: Record<string, unknown>;
}

export interface GenUIDefinition {
  schema: number;
  theme: string;
  home: string;
  navigation: { placement: string; items: string[] };
  pages: Record<string, { root: string }>;
  nodes: Record<string, GenUINode>;
  queries: Record<string, string>;
  actions: Record<string, GenUIActionDef>;
}

export interface GenUIPlan extends GenUIDefinition {
  generation: number;
  digest: string;
}

export interface GenUITemplate {
  id: string;
  title: string;
  definition: GenUIDefinition;
}

export interface GenUISnapshot {
  query: string;
  result_version: number;
  cursor: number;
  structured: Record<string, unknown>;
  fields?: string[];
}

export interface GenUICaps {
  width: number;
  height: number;
  interactive: boolean;
  color: boolean;
  unicode: boolean;
  availableCommands: string[];
  trustedBridge: boolean;
}

export interface GenUIIntent {
  operation: string;
  resource_id: string;
  expected_version: number;
  canonical_args: string;
  intent_id: string;
  risky: boolean;
  scope: string;
  args: Record<string, unknown>;
}

export interface GenUIConfirmation {
  confirmation_id: string;
  intent_id: string;
  expires_at: string;
  summary: {
    operation: string;
    resource_id: string;
    resource_kind: string;
    expected_version: number;
    canonical_args: string;
    risky: boolean;
    consequence: string;
    expires_at: string;
  };
}

export interface GenUIReceipt {
  intent_id: string;
  operation: string;
  resource_id: string;
  outcome: string;
  decision?: string;
  decision_key?: string;
  replayed?: boolean;
  resource?: { id: string; status: string; version: number; decided_by?: string; decided_at?: string };
}

export interface GenUIRedeemResult {
  ticket_id: string;
  session_id: string;
  call_id: string;
  result_version: number;
  host: string;
  redeemed_at: string;
  read_only: boolean;
  implicit_approval: boolean;
  tool_reinvoked: boolean;
  result: {
    call_id: string;
    result_version: number;
    structured?: Record<string, unknown>;
    safe_text?: string;
    app_ref?: { app_id: string; version: string; resource_uri?: string; mime_type?: string };
  };
}
