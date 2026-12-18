import { create } from "zustand";
import { friendlyError, type FriendlyError } from "../core/errors";
import type { Agent } from "../core/types";
import { useAuthStore } from "./auth";

interface AgentsState {
  items: Agent[];
  loading: boolean;
  loaded: boolean;
  error: FriendlyError | null;
  load: (force?: boolean) => Promise<void>;
  upsert: (agent: Agent) => void;
  byId: () => Record<string, Agent>;
  nameFor: (id: string | undefined) => string;
}

export const useAgentsStore = create<AgentsState>((set, get) => ({
  items: [],
  loading: false,
  loaded: false,
  error: null,

  load: async (force = false) => {
    if (get().loading) return;
    if (get().loaded && !force) return;
    set({ loading: true, error: null });
    try {
      const page = await useAuthStore.getState().client().listAgents({ limit: 100 });
      set({ items: page.data ?? [], loaded: true });
    } catch (error) {
      set({ error: friendlyError(error) });
    } finally {
      set({ loading: false });
    }
  },

  upsert: (agent) => {
    const index = get().items.findIndex((item) => item.id === agent.id);
    if (index === -1) {
      set((state) => ({ items: [...state.items, agent] }));
      return;
    }
    const next = get().items.slice();
    next[index] = { ...next[index], ...agent };
    set({ items: next });
  },

  byId: () => {
    const map: Record<string, Agent> = {};
    for (const agent of get().items) map[agent.id] = agent;
    return map;
  },

  nameFor: (id) => {
    if (!id) return "—";
    const agent = get().byId()[id];
    return agent?.name || agent?.key || id;
  },
}));
