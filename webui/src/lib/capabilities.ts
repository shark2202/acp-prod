import type { Capability } from "../types";

/** True when the token's scopes satisfy `required`. Supports `admin:*`, `x:*`, `*`. */
export function hasScope(scopes: string[] | undefined, required: string): boolean {
  if (!scopes || scopes.length === 0) return false;
  for (const scope of scopes) {
    if (scope === required) return true;
    if (scope === "*" || scope === "admin:*") return true;
    if (scope.endsWith(":*")) {
      const prefix = scope.slice(0, -1); // keep the colon
      if (required.startsWith(prefix)) return true;
    }
  }
  return false;
}

export const SCOPES = {
  sessionsRead: "sessions:read",
  sessionsWrite: "sessions:write",
  turnsWrite: "turns:write",
  approvalsRead: "approvals:read",
  approvalsWrite: "approvals:write",
  supervisionRead: "supervision:read",
  supervisionWrite: "supervision:write",
  eventsRead: "events:read",
  agentsWrite: "agents:write",
  admin: "admin:*",
} as const;

export const KNOWN_GAPS: Record<string, Capability> = {
  streaming: {
    id: "streaming",
    available: false,
    reason: "当前运行时尚未发布 turn.output.delta / turn.tool.*（G-01）",
    gap: "G-01",
  },
  transcript: {
    id: "transcript",
    available: false,
    reason: "当前运行时未提供 transcript/历史端点（G-02）",
    gap: "G-02",
  },
  websocket: {
    id: "websocket",
    available: false,
    reason: "浏览器 WebSocket 无法携带 Authorization；v1 使用 fetch-SSE（G-03）",
    gap: "G-03",
  },
  configCatalog: {
    id: "configCatalog",
    available: false,
    reason: "会话配置 catalog 未暴露（G-05）",
    gap: "G-05",
  },
  approvalRemember: {
    id: "approvalRemember",
    available: false,
    reason: "审批 remember 规则未在契约中确认（G-06/FR-UI-APP5 P1）",
    gap: "G-06",
  },
  escalationResolve: {
    id: "escalationResolve",
    available: false,
    reason: "升级 resolve/reopen 端点缺失（G-07）",
    gap: "G-07",
  },
};

export function capability(id: keyof typeof KNOWN_GAPS): Capability {
  const override = (globalThis as { __ACP_CAPABILITIES__?: Record<string, Capability> })
    .__ACP_CAPABILITIES__;
  return override?.[id] ?? KNOWN_GAPS[id]!;
}
