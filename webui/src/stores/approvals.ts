import { defineStore } from "pinia";
import { computed, ref } from "vue";
import { friendlyError, type FriendlyError } from "../lib/errors";
import type { Approval, EventEnvelope } from "../types";
import { useAuthStore } from "./auth";

export const useApprovalsStore = defineStore("approvals", () => {
  const items = ref<Approval[]>([]);
  const filterStatus = ref("pending");
  const loading = ref(false);
  const loaded = ref(false);
  const error = ref<FriendlyError | null>(null);
  const deciding = ref<Set<string>>(new Set());

  const pendingCount = computed(() => items.value.filter((item) => item.status === "pending").length);
  const pendingSessionIds = computed(() => {
    const set = new Set<string>();
    for (const item of items.value) if (item.status === "pending") set.add(item.session_id);
    return set;
  });

  async function load(status = filterStatus.value): Promise<void> {
    if (loading.value) return;
    loading.value = true;
    error.value = null;
    try {
      const auth = useAuthStore();
      const page = await auth.client().listApprovals({
        status: status || undefined,
        limit: 100,
      });
      items.value = page.data ?? [];
      loaded.value = true;
    } catch (err) {
      error.value = friendlyError(err);
    } finally {
      loading.value = false;
    }
  }

  async function loadForSession(sessionId: string): Promise<void> {
    try {
      const auth = useAuthStore();
      const page = await auth.client().listApprovals({ session_id: sessionId, limit: 100 });
      const map = new Map(items.value.map((item) => [item.id, item]));
      for (const item of page.data ?? []) map.set(item.id, item);
      items.value = Array.from(map.values());
    } catch (err) {
      error.value = friendlyError(err);
    }
  }

  async function decide(id: string, decision: "approve" | "deny"): Promise<void> {
    if (deciding.value.has(id)) return;
    deciding.value = new Set(deciding.value).add(id);
    try {
      const auth = useAuthStore();
      await auth.client().decideApproval(id, decision);
      const updated = items.value.map((item) =>
        item.id === id
          ? {
              ...item,
              status: decision === "approve" ? "approved" : "denied",
              decided_at: new Date().toISOString(),
              decided_by: "human",
            }
          : item,
      );
      items.value = filterStatus.value === "pending" ? updated.filter((item) => item.status === "pending") : updated;
    } catch (err) {
      await load();
      throw err;
    } finally {
      const next = new Set(deciding.value);
      next.delete(id);
      deciding.value = next;
    }
  }

  function applyEvent(event: EventEnvelope): void {
    if (!event.type.startsWith("approval.")) return;
    const id = typeof event.data?.["approval_id"] === "string" ? event.data["approval_id"] : "";
    if (!id) {
      if (event.type === "approval.requested") void load();
      return;
    }
    const index = items.value.findIndex((item) => item.id === id);
    if (event.type === "approval.requested") {
      if (index === -1) void load();
      return;
    }
    if (index === -1) return;
    let status = items.value[index]!.status;
    if (event.type === "approval.expired") status = "expired";
    if (event.type === "approval.decided") {
      const decision = event.data?.["decision"];
      status = decision === "approve" || decision === "approved" ? "approved" : decision === "deny" || decision === "denied" ? "denied" : "approved";
    }
    const next = items.value.slice();
    next[index] = { ...next[index]!, status };
    items.value = filterStatus.value === "pending" ? next.filter((item) => item.status === "pending") : next;
  }

  function clear(): void {
    items.value = [];
    loaded.value = false;
    error.value = null;
  }

  return {
    items,
    filterStatus,
    loading,
    loaded,
    error,
    deciding,
    pendingCount,
    pendingSessionIds,
    load,
    loadForSession,
    decide,
    applyEvent,
    clear,
  };
});
