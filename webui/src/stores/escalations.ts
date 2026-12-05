import { defineStore } from "pinia";
import { computed, ref } from "vue";
import { friendlyError, type FriendlyError } from "../lib/errors";
import type { Escalation, EventEnvelope } from "../types";
import { useAuthStore } from "./auth";

export const useEscalationsStore = defineStore("escalations", () => {
  const items = ref<Escalation[]>([]);
  const filterStatus = ref("open");
  const loading = ref(false);
  const loaded = ref(false);
  const error = ref<FriendlyError | null>(null);
  const replying = ref<Set<string>>(new Set());

  const openCount = computed(() => items.value.filter((item) => item.status === "open" || item.status === "awaiting_reply" || item.status === "nudged" || item.status === "notifying").length);
  const openSessionIds = computed(() => {
    const set = new Set<string>();
    for (const item of items.value) {
      if (item.status === "open" || item.status === "awaiting_reply" || item.status === "nudged" || item.status === "notifying") {
        set.add(item.session_id);
      }
    }
    return set;
  });

  async function load(status = filterStatus.value): Promise<void> {
    if (loading.value) return;
    loading.value = true;
    error.value = null;
    try {
      const auth = useAuthStore();
      const page = await auth.client().listEscalations({ status: status || undefined, limit: 100 });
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
      const page = await auth.client().listEscalations({ session_id: sessionId, limit: 100 });
      const map = new Map(items.value.map((item) => [item.id, item]));
      for (const item of page.data ?? []) map.set(item.id, item);
      items.value = Array.from(map.values());
    } catch (err) {
      error.value = friendlyError(err);
    }
  }

  async function reply(id: string, text: string): Promise<void> {
    if (replying.value.has(id)) return;
    replying.value = new Set(replying.value).add(id);
    try {
      const auth = useAuthStore();
      await auth.client().replyEscalation(id, text);
      items.value = items.value.map((item) =>
        item.id === id ? { ...item, reply: text } : item,
      );
    } finally {
      const next = new Set(replying.value);
      next.delete(id);
      replying.value = next;
    }
  }

  function applyEvent(event: EventEnvelope): void {
    if (!event.type.startsWith("escalation.")) return;
    const id = typeof event.data?.["escalation_id"] === "string" ? event.data["escalation_id"] : "";
    if (!id) {
      if (event.type === "escalation.opened") void load();
      return;
    }
    const index = items.value.findIndex((item) => item.id === id);
    if (event.type === "escalation.opened") {
      if (index === -1) void load();
      return;
    }
    if (index === -1) return;
    let status = items.value[index]!.status;
    if (event.type === "escalation.resolved") status = "resolved";
    if (event.type === "escalation.expired") status = "expired";
    if (event.type === "escalation.replied") status = "awaiting_reply";
    const next = items.value.slice();
    next[index] = { ...next[index]!, status };
    items.value = filterStatus.value === "open"
      ? next.filter((item) => ["open", "awaiting_reply", "notifying", "nudged"].includes(item.status))
      : next;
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
    replying,
    openCount,
    openSessionIds,
    load,
    loadForSession,
    reply,
    applyEvent,
    clear,
  };
});
