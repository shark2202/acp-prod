import { create } from "zustand";
import { RealtimeConnection, type RealtimeState } from "../core/sse";
import { useAuthStore } from "./auth";
import { useEventsStore } from "./events";

const TYPES = [
  "session.*",
  "turn.*",
  "approval.*",
  "escalation.*",
  "anomaly.*",
  "supervision.*",
  "trigger.*",
  "webhook.*",
  "message.*",
  "email.*",
  "channel.*",
  "callback.*",
  "config.*",
  "mcp.*",
].join(",");

interface ConnectionState {
  state: RealtimeState;
  detail: string;
  lastEventAt: string | null;
  reconnects: number;
  startedAt: string | null;
  start: () => void;
  stop: () => void;
  restart: () => void;
  statusText: () => string;
}

let connection: RealtimeConnection | null = null;

export const useConnectionStore = create<ConnectionState>((set, get) => ({
  state: "idle",
  detail: "",
  lastEventAt: null,
  reconnects: 0,
  startedAt: null,

  start: () => {
    const auth = useAuthStore.getState();
    if (!auth.connected || !auth.token) return;
    const events = useEventsStore.getState();
    events.init();
    get().stop();
    const base = auth.baseUrl.replace(/\/+$/, "");
    connection = new RealtimeConnection({
      url: `${base}/v1/events`,
      token: auth.token,
      types: TYPES,
      cursor: events.cursor,
      onFrame: (frame) => {
        set({ lastEventAt: new Date().toISOString() });
        useEventsStore.getState().ingest(frame);
      },
      onResync: (payload) => {
        set({ lastEventAt: new Date().toISOString() });
        useEventsStore.getState().noteResync(payload);
      },
      onState: (next, why) => {
        const previous = get().state;
        if (next === "closed" && previous === "auth_error") return;
        set({
          state: next,
          detail: why ?? "",
          reconnects: next === "reconnecting" && previous !== "reconnecting"
            ? get().reconnects + 1
            : get().reconnects,
          startedAt: next === "open" ? new Date().toISOString() : get().startedAt,
          lastEventAt: next === "open" ? new Date().toISOString() : get().lastEventAt,
        });
      },
    });
    connection.start();
  },

  stop: () => {
    connection?.stop();
    connection = null;
    set({ state: "idle", detail: "" });
  },

  restart: () => {
    if (connection) connection.restart();
    else get().start();
  },

  statusText: () => {
    switch (get().state) {
      case "open":
        return "connection.open";
      case "connecting":
        return "connection.connecting";
      case "reconnecting":
        return "connection.reconnecting";
      case "stale":
        return "connection.stale";
      case "auth_error":
        return "connection.authError";
      case "closed":
        return "connection.closed";
      default:
        return "connection.idle";
    }
  },
}));
