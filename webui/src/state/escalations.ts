import { create } from "zustand";
import { friendlyError, type FriendlyError } from "../core/errors";
import type { Escalation, EventEnvelope } from "../core/types";
import { useAuthStore } from "./auth";

const OPEN = new Set(["open", "awaiting_reply", "notifying", "nudged"]);

interface EscalationsState {
  items: Escalation[];
  filterStatus: string;
  loading: boolean;
  loaded: boolean;
  error: FriendlyError | null;
  replying: string[];
  openCount: () => number;
  openSessionIds: () => Set<string>;
  load: (status?: string) => Promise<void>;
  loadForSession: (sessionId: string) => Promise<void>;
  reply: (id: string, text: string) => Promise<void>;
  applyEvent: (event: EventEnvelope) => void;
  clear: () => void;
}

export const useEscalationsStore = create<EscalationsState>((set, get) => ({
  items: [],
  filterStatus: "open",
  loading: false,
  loaded: false,
  error: null,
  replying: [],

  openCount: () => get().items.filter((item) => OPEN.has(item.status)).length,

  openSessionIds: () => {
    const ids = new Set<string>();
    for (const item of get().items) if (OPEN.has(item.status)) ids.add(item.session_id);
    return ids;
  },

  load: async (status = get().filterStatus) => {
    if (get().loading) return;
    set({ loading: true, error: null });
    try {
      const page = await useAuthStore.getState().client().listEscalations({
        status: status || undefined,
        limit: 100,
      });
      set({ items: page.data ?? [], loaded: true, filterStatus: status });
    } catch (error) {
      set({ error: friendlyError(error) });
    } finally {
      set({ loading: false });
    }
  },

  loadForSession: async (sessionId) => {
    try {
      const page = await useAuthStore.getState().client().listEscalations({ session_id: sessionId, limit: 100 });
      const map = new Map(get().items.map((item) => [item.id, item]));
      for (const item of page.data ?? []) map.set(item.id, item);
      set({ items: Array.from(map.values()) });
    } catch (error) {
      set({ error: friendlyError(error) });
    }
  },

  reply: async (id, text) => {
    if (!useAuthStore.getState().can("supervision:write")) {
      throw new Error("Missing supervision:write scope");
    }
    if (get().replying.includes(id)) return;
    set((state) => ({ replying: [...state.replying, id] }));
    try {
      await useAuthStore.getState().client().replyEscalation(id, text);
      set((state) => ({
        items: state.items.map((item) => (item.id === id ? { ...item, reply: text } : item)),
      }));
    } finally {
      set((state) => ({ replying: state.replying.filter((item) => item !== id) }));
    }
  },

  applyEvent: (event) => {
    if (!event.type.startsWith("escalation.")) return;
    const id = typeof event.data?.["escalation_id"] === "string" ? event.data["escalation_id"] : "";
    if (!id) {
      if (event.type === "escalation.opened") void get().load();
      return;
    }
    const index = get().items.findIndex((item) => item.id === id);
    if (event.type === "escalation.opened") {
      if (index === -1) void get().load();
      return;
    }
    if (index === -1) return;
    let status = get().items[index]!.status;
    if (event.type === "escalation.resolved") status = "resolved";
    if (event.type === "escalation.expired") status = "expired";
    if (event.type === "escalation.replied") status = "awaiting_reply";
    const next = get().items.slice();
    next[index] = { ...next[index]!, status };
    set({
      items: get().filterStatus === "open" ? next.filter((item) => OPEN.has(item.status)) : next,
    });
  },

  clear: () => set({ items: [], loaded: false, error: null, replying: [] }),
}));
