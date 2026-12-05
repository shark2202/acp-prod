import type { Server } from "node:http";

export interface FakeServerState {
  workspace: string;
  environment: string;
  agents: Array<Record<string, unknown>>;
  sessions: Array<Record<string, unknown>>;
  turns: Array<Record<string, unknown>>;
  approvals: Array<Record<string, unknown>>;
  escalations: Array<Record<string, unknown>>;
}

export interface FakeServer {
  server: Server;
  port: number;
  url: string;
  token: string;
  state: FakeServerState;
  emit: (type: string, data?: Record<string, unknown>, sessionId?: string, turnId?: string) => number;
  reset: () => void;
  close: () => Promise<void>;
}

export function startFakeServer(options?: {
  port?: number;
  staticDir?: string;
  token?: string;
}): Promise<FakeServer>;
