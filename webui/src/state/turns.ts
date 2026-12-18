import { create } from "zustand";
import { friendlyError, type FriendlyError } from "../core/errors";
import { newId } from "../core/id";
import { applyTurnEvent, emptyTurnView, turnFromApi } from "../core/reducer";
import type { EventEnvelope, Turn, TurnView, Usage } from "../core/types";
import { useAuthStore } from "./auth";

interface TurnListState {
  loading: boolean;
  loaded: boolean;
  nextCursor: string;
  hasMore: boolean;
  error: FriendlyError | null;
}

interface TurnsState {
  bySession: Record<string, TurnView[]>;
  stateBySession: Record<string, TurnListState>;
  sending: Record<string, number>;
  state: (sessionId: string) => TurnListState;
  turnsFor: (sessionId: string) => TurnView[];
  load: (sessionId: string, reset?: boolean) => Promise<void>;
  ensure: (sessionId: string) => Promise<void>;
  send: (sessionId: string, text: string, idempotencyKey?: string) => Promise<TurnView>;
  cancel: (turnId: string) => Promise<void>;
  applyEvent: (event: EventEnvelope) => void;
  clear: (sessionId?: string) => void;
}

function emptyState(): TurnListState {
  return { loading: false, loaded: false, nextCursor: "", hasMore: false, error: null };
}

function isTerminal(status: string): boolean {
  return status === "succeeded" || status === "failed" || status === "cancelled";
}

function mergeView(loaded: TurnView, existing: TurnView | undefined): TurnView {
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
    status: isTerminal(existing.status) && !isTerminal(loaded.status) ? existing.status : loaded.status,
    degraded:
      isTerminal(loaded.status) &&
      !(existing.output || loaded.output) &&
      !(existing.thinking || loaded.thinking) &&
      !(existing.tools.length || loaded.tools.length),
  };
}

const verifying = new Set<string>();

// Usage received before the turn list finished loading (fast agent: the
// terminal event can beat the turns reload) is buffered per turn and merged
// once the turn appears, so turn meta never silently loses usage.
const pendingUsage = new Map<string, Usage>();

function bufferUsage(turnId: string, data: Record<string, unknown> | undefined): void {
  if (!data) return;
  if (!("input_tokens" in data) && !("output_tokens" in data) && !("tokens_reported" in data) && !("cost_status" in data)) return;
  pendingUsage.set(turnId, { ...(pendingUsage.get(turnId) ?? {}), ...(data as Usage) });
}

function takePendingUsage(turnId: string): Usage | undefined {
  const usage = pendingUsage.get(turnId);
  if (usage) pendingUsage.delete(turnId);
  return usage;
}

export const useTurnsStore = create<TurnsState>((set, get) => ({
  bySession: {},
  stateBySession: {},
  sending: {},

  state: (sessionId) => get().stateBySession[sessionId] ?? emptyState(),

  turnsFor: (sessionId) => get().bySession[sessionId] ?? [],

  load: async (sessionId, reset = true) => {
    const current = get().state(sessionId);
    if (current.loading) return;
    set((state) => ({
      stateBySession: {
        ...state.stateBySession,
        [sessionId]: { ...current, loading: true, error: null },
      },
      bySession: reset && !current.loaded ? { ...state.bySession, [sessionId]: [] } : state.bySession,
    }));
    try {
      const page = await useAuthStore.getState().client().listTurns(sessionId, { limit: 100 });
      const loaded = (page.data ?? []).map(turnFromApi).reverse();
      const existing = get().bySession[sessionId] ?? [];
      const existingById = new Map(existing.map((turn) => [turn.id, turn]));
      const merged = loaded.map((turn) => {
        const base = mergeView(turn, existingById.get(turn.id));
        const pending = takePendingUsage(turn.id);
        return pending ? { ...base, usage: { ...(base.usage ?? {}), ...pending } } : base;
      });
      const optimistic = existing.filter((turn) => turn.status === "sending");
      set((state) => ({
        bySession: { ...state.bySession, [sessionId]: [...merged, ...optimistic] },
        stateBySession: {
          ...state.stateBySession,
          [sessionId]: {
            ...state.stateBySession[sessionId]!,
            loading: false,
            loaded: true,
            nextCursor: page.next_cursor ?? "",
            hasMore: !!page.has_more,
            error: null,
          },
        },
      }));
    } catch (error) {
      set((state) => ({
        stateBySession: {
          ...state.stateBySession,
          [sessionId]: { ...state.stateBySession[sessionId]!, loading: false, error: friendlyError(error) },
        },
      }));
    }
  },

  ensure: async (sessionId) => {
    const current = get().state(sessionId);
    if (current.loaded || current.loading) return;
    await get().load(sessionId, true);
  },

  send: async (sessionId, text, idempotencyKey = newId("idem")) => {
    const trimmed = text.trim();
    if (!trimmed) throw new Error("Message must not be empty");
    const localId = newId("client");
    const optimistic: TurnView = {
      ...emptyTurnView(sessionId, localId, "sending"),
      inputText: trimmed,
    };
    set((state) => ({
      bySession: { ...state.bySession, [sessionId]: [...get().turnsFor(sessionId), optimistic] },
      sending: { ...state.sending, [sessionId]: (state.sending[sessionId] ?? 0) + 1 },
    }));
    try {
      const response = await useAuthStore.getState().client().createTurn(sessionId, trimmed, idempotencyKey);
      const current = get().turnsFor(sessionId);
      const optimisticEntry = current.find((turn) => turn.id === localId);
      const eventBacked = current.find((turn) => turn.id === response.turn_id);
      if (eventBacked) {
        const merged = optimisticEntry ? mergeView(eventBacked, optimisticEntry) : eventBacked;
        set((state) => ({
          bySession: {
            ...state.bySession,
            [sessionId]: current
              .filter((turn) => turn.id !== localId)
              .map((turn) => (turn.id === response.turn_id ? merged : turn)),
          },
        }));
        return merged;
      }
      const next = current.map((turn) =>
        turn.id === localId
          ? { ...turn, id: response.turn_id, status: "queued" as const, queuedAt: new Date().toISOString() }
          : turn,
      );
      set((state) => ({ bySession: { ...state.bySession, [sessionId]: next } }));
      return next.find((turn) => turn.id === response.turn_id)!;
    } catch (error) {
      set((state) => ({
        bySession: {
          ...state.bySession,
          [sessionId]: get().turnsFor(sessionId).filter((turn) => turn.id !== localId),
        },
      }));
      throw error;
    } finally {
      set((state) => ({
        sending: { ...state.sending, [sessionId]: Math.max(0, (state.sending[sessionId] ?? 0) - 1) },
      }));
    }
  },

  cancel: async (turnId) => {
    await useAuthStore.getState().client().cancelTurn(turnId);
    set((state) => {
      const bySession = Object.fromEntries(
        Object.entries(state.bySession).map(([sessionId, turns]) => [
          sessionId,
          turns.map((turn) => (turn.id === turnId ? { ...turn, status: "cancelled" as const } : turn)),
        ]),
      );
      return { bySession };
    });
  },

  applyEvent: (event) => {
    const sessionId = event.session_id;
    const turnId = event.turn_id;
    if (!sessionId || !turnId) return;
    const state = get();
    const list = state.turnsFor(sessionId);
    const index = list.findIndex((turn) => turn.id === turnId);
    if (index === -1) {
      if (event.type === "turn.completed" || event.type === "turn.failed" || event.type === "turn.cancelled" || event.type === "turn.usage") {
        bufferUsage(turnId, event.data as Record<string, unknown> | undefined);
        void get().load(sessionId, true);
      } else if (event.type === "turn.queued" || event.type === "turn.started") {
        void get().load(sessionId, true);
      }
      return;
    }
    const view = list[index]!;
    const next = applyTurnEvent(view, event);
    if (!next) return;
    const copy = list.slice();
    copy[index] = next;
    set((store) => ({ bySession: { ...store.bySession, [sessionId]: copy } }));
    if (event.type === "turn.completed" && !verifying.has(turnId)) {
      verifying.add(turnId);
      void useAuthStore
        .getState()
        .client()
        .getTurn(turnId)
        .then((turn) => {
          const current = get().turnsFor(sessionId);
          const currentIndex = current.findIndex((item) => item.id === turnId);
          if (currentIndex === -1) return;
          const merged = mergeView(turnFromApi(turn as Turn), current[currentIndex]);
          const nextList = current.slice();
          nextList[currentIndex] = merged;
          set((store) => ({ bySession: { ...store.bySession, [sessionId]: nextList } }));
        })
        .catch(() => undefined)
        .finally(() => verifying.delete(turnId));
    }
  },

  clear: (sessionId) => {
    if (!sessionId) {
      set({ bySession: {}, stateBySession: {}, sending: {} });
      return;
    }
    set((state) => ({
      bySession: { ...state.bySession, [sessionId]: [] },
      stateBySession: { ...state.stateBySession, [sessionId]: emptyState() },
    }));
  },
}));
