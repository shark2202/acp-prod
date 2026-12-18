import { create } from "zustand";
import { friendlyError, type FriendlyError } from "../core/errors";
import type { Approval, EventEnvelope } from "../core/types";
import { useAuthStore } from "./auth";

interface ApprovalsState {
  items: Approval[];
  filterStatus: string;
  loading: boolean;
  loaded: boolean;
  error: FriendlyError | null;
  deciding: string[];
  load: (status?: string) => Promise<void>;
  loadForSession: (sessionId: string) => Promise<void>;
  decide: (id: string, decision: "approve" | "deny") => Promise<void>;
  applyEvent: (event: EventEnvelope) => void;
  clear: () => void;
}

const pending = (status: string) => status === "pending";

export const useApprovalsStore = create<ApprovalsState>((set, get) => ({
  items: [],
  filterStatus: "pending",
  loading: false,
  loaded: false,
  error: null,
  deciding: [],

  load: async (status = get().filterStatus) => {
    if (get().loading) return;
    set({ loading: true, error: null });
    try {
      const page = await useAuthStore.getState().client().listApprovals({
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
      const page = await useAuthStore.getState().client().listApprovals({ session_id: sessionId, limit: 100 });
      const map = new Map(get().items.map((item) => [item.id, item]));
      for (const item of page.data ?? []) map.set(item.id, item);
      set({ items: Array.from(map.values()) });
    } catch (error) {
      set({ error: friendlyError(error) });
    }
  },

  decide: async (id, decision) => {
    if (!useAuthStore.getState().can("approvals:write")) {
      throw new Error("Missing approvals:write scope");
    }
    if (get().deciding.includes(id)) return;
    set((state) => ({ deciding: [...state.deciding, id] }));
    try {
      await useAuthStore.getState().client().decideApproval(id, decision);
      const updated = get().items.map((item) =>
        item.id === id
          ? {
              ...item,
              status: decision === "approve" ? "approved" : "denied",
              decided_at: new Date().toISOString(),
              decided_by: "human",
            }
          : item,
      );
      set({
        items: get().filterStatus === "pending" ? updated.filter((item) => pending(item.status)) : updated,
      });
    } catch (error) {
      await get().load();
      throw error;
    } finally {
      set((state) => ({ deciding: state.deciding.filter((item) => item !== id) }));
    }
  },

  applyEvent: (event) => {
    if (!event.type.startsWith("approval.")) return;
    const id = typeof event.data?.["approval_id"] === "string" ? event.data["approval_id"] : "";
    if (!id) {
      if (event.type === "approval.requested") void get().load();
      return;
    }
    const index = get().items.findIndex((item) => item.id === id);
    if (event.type === "approval.requested") {
      if (index === -1) void get().load();
      return;
    }
    if (index === -1) return;
    let status = get().items[index]!.status;
    if (event.type === "approval.expired") status = "expired";
    if (event.type === "approval.decided") {
      const decision = event.data?.["decision"];
      status =
        decision === "approve" || decision === "approved"
          ? "approved"
          : decision === "deny" || decision === "denied"
            ? "denied"
            : "approved";
    }
    const next = get().items.slice();
    next[index] = { ...next[index]!, status };
    set({ items: get().filterStatus === "pending" ? next.filter((item) => pending(item.status)) : next });
  },

  clear: () => set({ items: [], loaded: false, error: null, deciding: [] }),
}));
