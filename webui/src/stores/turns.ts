import { defineStore } from "pinia";
import { computed, ref } from "vue";
import { friendlyError, type FriendlyError } from "../lib/errors";
import { newId } from "../lib/id";
import { applyTurnEvent, emptyTurnView, turnFromApi } from "../lib/reducer";
import { isTerminalTurn } from "../lib/format";
import type { EventEnvelope, TurnView } from "../types";
import { useAuthStore } from "./auth";

interface TurnListState {
  loading: boolean;
  loaded: boolean;
  nextCursor: string;
  hasMore: boolean;
  error: FriendlyError | null;
}

function emptyState(): TurnListState {
  return { loading: false, loaded: false, nextCursor: "", hasMore: false, error: null };
}

function mergeViews(loaded: TurnView, existing: TurnView | undefined): TurnView {
  if (!existing) return loaded;
  return {
    ...loaded,
    inputText: existing.inputText || loaded.inputText,
    output: existing.output || loaded.output,
    thinking: existing.thinking || loaded.thinking,
    tools: existing.tools.length ? existing.tools : loaded.tools,
    plan: existing.plan.length ? existing.plan : loaded.plan,
    usage: existing.usage ?? loaded.usage,
    stopReason: existing.stopReason ?? loaded.stopReason,
    error: existing.error ?? loaded.error,
    status:
      isTerminalTurn(existing.status) && !isTerminalTurn(loaded.status) ? existing.status : loaded.status,
    degraded:
      isTerminalTurn(loaded.status) && !(existing.output || loaded.output) &&
      !(existing.thinking || loaded.thinking) && !(existing.tools.length || loaded.tools.length),
  };
}

export const useTurnsStore = defineStore("turns", () => {
  const bySession = ref<Record<string, TurnView[]>>({});
  const stateBySession = ref<Record<string, TurnListState>>({});
  const sending = ref<Record<string, number>>({});
  const verifying = new Set<string>();

  function state(sessionId: string): TurnListState {
    if (!stateBySession.value[sessionId]) stateBySession.value[sessionId] = emptyState();
    return stateBySession.value[sessionId]!;
  }

  function turnsFor(sessionId: string): TurnView[] {
    return bySession.value[sessionId] ?? [];
  }

  const runningTurn = computed(() => (sessionId: string) =>
    turnsFor(sessionId).find((turn) => turn.status === "running" || turn.status === "queued"),
  );

  async function load(sessionId: string, reset = true): Promise<void> {
    const currentState = state(sessionId);
    if (currentState.loading) return;
    currentState.loading = true;
    currentState.error = null;
    if (reset && !currentState.loaded) {
      bySession.value[sessionId] = [];
    }
    try {
      const auth = useAuthStore();
      const page = await auth.client().listTurns(sessionId, { limit: 100 });
      const loaded = (page.data ?? []).map(turnFromApi).reverse();
      const existing = bySession.value[sessionId] ?? [];
      const existingById = new Map(existing.map((turn) => [turn.id, turn]));
      const merged = loaded.map((turn) => mergeViews(turn, existingById.get(turn.id)));
      const optimistic = existing.filter((turn) => turn.status === "sending");
      bySession.value[sessionId] = [...merged, ...optimistic];
      currentState.nextCursor = page.next_cursor ?? "";
      currentState.hasMore = !!page.has_more;
      currentState.loaded = true;
    } catch (err) {
      currentState.error = friendlyError(err);
    } finally {
      currentState.loading = false;
    }
  }

  async function ensure(sessionId: string): Promise<void> {
    const currentState = state(sessionId);
    if (currentState.loaded || currentState.loading) return;
    await load(sessionId, true);
  }

  function bumpSending(sessionId: string, delta: number): void {
    sending.value = {
      ...sending.value,
      [sessionId]: Math.max(0, (sending.value[sessionId] ?? 0) + delta),
    };
  }

  async function send(sessionId: string, text: string): Promise<TurnView> {
    const trimmed = text.trim();
    if (!trimmed) throw new Error("消息不能为空");
    const localId = newId("client");
    const optimistic: TurnView = {
      ...emptyTurnView(sessionId, localId, "sending"),
      inputText: trimmed,
    };
    bySession.value[sessionId] = [...turnsFor(sessionId), optimistic];
    bumpSending(sessionId, 1);
    try {
      const auth = useAuthStore();
      const response = await auth.client().createTurn(sessionId, trimmed, newId("idem"));
      const current = turnsFor(sessionId);
      const optimisticEntry = current.find((turn) => turn.id === localId);
      const eventBacked = current.find((turn) => turn.id === response.turn_id);
      if (eventBacked) {
        // The runtime can emit turn.queued before the POST response is
        // delivered. Keep the event-backed turn and fold the optimistic input
        // into it instead of materializing a second row with the same id.
        const merged = optimisticEntry ? mergeViews(eventBacked, optimisticEntry) : eventBacked;
        bySession.value[sessionId] = current
          .filter((turn) => turn.id !== localId)
          .map((turn) => (turn.id === response.turn_id ? merged : turn));
        return merged;
      }
      const list = current.map((turn) =>
        turn.id === localId
          ? {
              ...turn,
              id: response.turn_id,
              status: "queued" as const,
              queuedAt: new Date().toISOString(),
            }
          : turn,
      );
      bySession.value[sessionId] = list;
      return list.find((turn) => turn.id === response.turn_id)!;
    } catch (err) {
      bySession.value[sessionId] = turnsFor(sessionId).filter((turn) => turn.id !== localId);
      throw err;
    } finally {
      bumpSending(sessionId, -1);
    }
  }

  async function cancel(turnId: string): Promise<void> {
    const auth = useAuthStore();
    await auth.client().cancelTurn(turnId);
    for (const [sessionId, list] of Object.entries(bySession.value)) {
      const next = list.map((turn) => (turn.id === turnId ? { ...turn, status: "cancelled" as const } : turn));
      if (next !== list) bySession.value[sessionId] = next;
    }
  }

  function applyEvent(event: EventEnvelope): void {
    const sessionId = event.session_id;
    const turnId = event.turn_id;
    if (!sessionId || !turnId) return;
    const list = turnsFor(sessionId);
    const index = list.findIndex((turn) => turn.id === turnId);
    const base =
      index === -1
        ? {
            ...emptyTurnView(sessionId, turnId, "queued"),
            inputText: typeof event.data?.["text"] === "string" ? event.data["text"] : "",
          }
        : list[index]!;
    const next = applyTurnEvent(base, event);
    if (!next) return;
    if (index === -1) bySession.value[sessionId] = [...list, next];
    else {
      const copy = list.slice();
      copy[index] = next;
      bySession.value[sessionId] = copy;
    }
    if (isTerminalTurn(next.status)) void verify(turnId);
  }

  async function verify(turnId: string): Promise<void> {
    if (verifying.has(turnId)) return;
    verifying.add(turnId);
    try {
      const auth = useAuthStore();
      const turn = await auth.client().getTurn(turnId);
      for (const [sessionId, list] of Object.entries(bySession.value)) {
        const index = list.findIndex((item) => item.id === turnId);
        if (index === -1) continue;
        const loaded = turnFromApi(turn);
        const merged = mergeViews(loaded, list[index]);
        const copy = list.slice();
        copy[index] = merged;
        bySession.value[sessionId] = copy;
      }
    } catch {
      // Verification is best-effort; the event projection remains usable.
    } finally {
      verifying.delete(turnId);
    }
  }

  function clear(sessionId?: string): void {
    if (sessionId) {
      delete bySession.value[sessionId];
      delete stateBySession.value[sessionId];
    } else {
      bySession.value = {};
      stateBySession.value = {};
      sending.value = {};
    }
  }

  return {
    bySession,
    stateBySession,
    sending,
    turnsFor,
    state,
    runningTurn,
    load,
    ensure,
    send,
    cancel,
    applyEvent,
    verify,
    clear,
  };
});
