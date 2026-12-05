import { defineStore } from "pinia";
import { computed, reactive, ref } from "vue";
import { friendlyError, type FriendlyError } from "../lib/errors";
import { newId } from "../lib/id";
import { applySessionEvent } from "../lib/reducer";
import type { EventEnvelope, Session } from "../types";
import { useAuthStore } from "./auth";

export interface SessionFilter {
  status: string;
  agent_id: string;
}

export const useSessionsStore = defineStore("sessions", () => {
  const items = ref<Session[]>([]);
  const nextCursor = ref("");
  const hasMore = ref(false);
  const loading = ref(false);
  const loaded = ref(false);
  const error = ref<FriendlyError | null>(null);
  const filter = reactive<SessionFilter>({ status: "", agent_id: "" });

  const current = ref<Session | null>(null);
  const currentLoading = ref(false);
  const currentError = ref<FriendlyError | null>(null);

  const inFlight = new Set<string>();

  const runningCount = computed(() => items.value.filter((s) => s.status === "running").length);
  const waitingCount = computed(() => items.value.filter((s) => s.status === "waiting").length);
  const failedCount = computed(() => items.value.filter((s) => s.status === "failed").length);

  function mergeItems(incoming: Session[]): void {
    const map = new Map(items.value.map((item) => [item.id, item]));
    for (const session of incoming) {
      const existing = map.get(session.id);
      map.set(session.id, existing ? { ...existing, ...session } : session);
    }
    items.value = Array.from(map.values());
  }

  async function load(reset = true): Promise<void> {
    if (loading.value) return;
    loading.value = true;
    error.value = null;
    if (reset) {
      items.value = [];
      nextCursor.value = "";
      hasMore.value = false;
      loaded.value = false;
    }
    try {
      const auth = useAuthStore();
      const page = await auth.client().listSessions({
        status: filter.status || undefined,
        agent_id: filter.agent_id || undefined,
        limit: 50,
      });
      if (reset) items.value = page.data ?? [];
      else mergeItems(page.data ?? []);
      nextCursor.value = page.next_cursor ?? "";
      hasMore.value = !!page.has_more;
      loaded.value = true;
    } catch (err) {
      error.value = friendlyError(err);
    } finally {
      loading.value = false;
    }
  }

  async function loadMore(): Promise<void> {
    if (!hasMore.value || !nextCursor.value || loading.value) return;
    loading.value = true;
    try {
      const auth = useAuthStore();
      const page = await auth.client().listSessions({
        status: filter.status || undefined,
        agent_id: filter.agent_id || undefined,
        after: nextCursor.value,
        limit: 50,
      });
      mergeItems(page.data ?? []);
      nextCursor.value = page.next_cursor ?? "";
      hasMore.value = !!page.has_more;
    } catch (err) {
      error.value = friendlyError(err);
    } finally {
      loading.value = false;
    }
  }

  async function open(id: string): Promise<Session | null> {
    currentLoading.value = true;
    currentError.value = null;
    try {
      const auth = useAuthStore();
      const session = await auth.client().getSession(id);
      current.value = session;
      upsert(session);
      return session;
    } catch (err) {
      currentError.value = friendlyError(err);
      current.value = null;
      return null;
    } finally {
      currentLoading.value = false;
    }
  }

  async function loadOne(id: string): Promise<void> {
    if (inFlight.has(id)) return;
    inFlight.add(id);
    try {
      const auth = useAuthStore();
      const session = await auth.client().getSession(id);
      upsert(session);
      if (current.value?.id === id) current.value = session;
    } catch (err) {
      // A missing session after delete is fine; keep the list usable.
      if (current.value?.id === id) currentError.value = friendlyError(err);
    } finally {
      inFlight.delete(id);
    }
  }

  async function create(body: {
    agent: string;
    name?: string;
    workdir?: string;
    permission_policy?: string;
    supervision_enabled?: boolean;
  }): Promise<Session> {
    const auth = useAuthStore();
    const created = await auth.client().createSession(body, newId("idem"));
    let session = await auth.client().getSession(created.session_id);
    // The live runtime ignores `name` on POST /sessions (G-18); apply it via PATCH.
    if (body.name && session.name !== body.name) {
      try {
        session = await auth.client().patchSession(created.session_id, { name: body.name });
      } catch {
        // Keep the created session even if the cosmetic rename fails.
      }
    }
    upsert(session);
    current.value = session;
    return session;
  }

  async function suspend(id: string): Promise<void> {
    await useAuthStore().client().suspendSession(id);
    await loadOne(id);
  }

  async function resume(id: string): Promise<void> {
    await useAuthStore().client().resumeSession(id);
    await loadOne(id);
  }

  async function park(id: string): Promise<void> {
    await useAuthStore().client().parkSession(id);
    await loadOne(id);
  }

  async function complete(id: string, summary?: string): Promise<void> {
    await useAuthStore().client().completeSession(id, {
      summary,
      idempotency_key: newId("idem"),
    });
    await loadOne(id);
  }

  async function remove(id: string): Promise<void> {
    await useAuthStore().client().deleteSession(id);
    items.value = items.value.filter((item) => item.id !== id);
    if (current.value?.id === id) current.value = null;
  }

  function upsert(session: Session): void {
    const index = items.value.findIndex((item) => item.id === session.id);
    if (index === -1) items.value = [session, ...items.value];
    else items.value[index] = { ...items.value[index]!, ...session };
  }

  function patch(id: string, partial: Partial<Session>): void {
    const index = items.value.findIndex((item) => item.id === id);
    if (index !== -1) items.value[index] = { ...items.value[index]!, ...partial };
    const currentValue = current.value;
    if (currentValue?.id === id) current.value = { ...currentValue, ...partial };
  }

  function applyEvent(event: EventEnvelope): void {
    const id = event.session_id;
    if (!id) return;
    const existing = items.value.find((item) => item.id === id);
    if (existing) {
      const next = applySessionEvent(existing, event);
      if (next) patch(id, next);
      return;
    }
    if (current.value?.id === id) {
      const currentValue = current.value;
      const next = applySessionEvent(currentValue, event);
      if (next) current.value = next;
      return;
    }
    if (event.type === "session.created" || event.type === "session.ready" || event.type === "session.resumed") {
      void loadOne(id);
    }
  }

  async function refresh(): Promise<void> {
    await load(true);
    if (current.value?.id) await open(current.value.id);
  }

  function clear(): void {
    items.value = [];
    current.value = null;
    currentError.value = null;
    nextCursor.value = "";
    hasMore.value = false;
    loaded.value = false;
    error.value = null;
  }

  return {
    items,
    nextCursor,
    hasMore,
    loading,
    loaded,
    error,
    filter,
    current,
    currentLoading,
    currentError,
    runningCount,
    waitingCount,
    failedCount,
    load,
    loadMore,
    open,
    loadOne,
    create,
    suspend,
    resume,
    park,
    complete,
    remove,
    upsert,
    patch,
    applyEvent,
    refresh,
    clear,
  };
});
