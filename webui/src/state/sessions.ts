import { create } from "zustand";
import { friendlyError, type FriendlyError } from "../core/errors";
import { newId } from "../core/id";
import { applySessionEvent } from "../core/reducer";
import type { EventEnvelope, Session } from "../core/types";
import { useAuthStore } from "./auth";

export interface SessionFilter {
  status: string;
  agent_id: string;
}

interface CreateSessionInput {
  agent: string;
  name?: string;
  workdir?: string;
  permission_policy?: string;
  supervision_enabled?: boolean;
}

interface SessionsState {
  items: Session[];
  nextCursor: string;
  hasMore: boolean;
  loading: boolean;
  loaded: boolean;
  error: FriendlyError | null;
  filter: SessionFilter;
  current: Session | null;
  currentLoading: boolean;
  currentError: FriendlyError | null;
  load: (reset?: boolean) => Promise<void>;
  loadMore: () => Promise<void>;
  open: (id: string) => Promise<Session | null>;
  loadOne: (id: string) => Promise<void>;
  create: (body: CreateSessionInput) => Promise<Session>;
  suspend: (id: string) => Promise<void>;
  resume: (id: string) => Promise<void>;
  park: (id: string) => Promise<void>;
  complete: (id: string, summary?: string) => Promise<void>;
  remove: (id: string) => Promise<void>;
  setFilter: (next: Partial<SessionFilter>) => void;
  applyEvent: (event: EventEnvelope) => void;
  refresh: () => Promise<void>;
  clear: () => void;
}

const inFlight = new Set<string>();

function upsert(items: Session[], session: Session): Session[] {
  const index = items.findIndex((item) => item.id === session.id);
  if (index === -1) return [session, ...items];
  const next = items.slice();
  next[index] = { ...items[index], ...session };
  return next;
}

export const useSessionsStore = create<SessionsState>((set, get) => ({
  items: [],
  nextCursor: "",
  hasMore: false,
  loading: false,
  loaded: false,
  error: null,
  filter: { status: "", agent_id: "" },
  current: null,
  currentLoading: false,
  currentError: null,

  load: async (reset = true) => {
    if (get().loading) return;
    set({ loading: true, error: null });
    if (reset) set({ items: [], nextCursor: "", hasMore: false, loaded: false });
    try {
      const client = useAuthStore.getState().client();
      const filter = get().filter;
      const page = await client.listSessions({
        status: filter.status || undefined,
        agent_id: filter.agent_id || undefined,
        limit: 50,
      });
      set({
        items: reset ? page.data ?? [] : mergeItems(get().items, page.data ?? []),
        nextCursor: page.next_cursor ?? "",
        hasMore: !!page.has_more,
        loaded: true,
      });
    } catch (error) {
      set({ error: friendlyError(error) });
    } finally {
      set({ loading: false });
    }
  },

  loadMore: async () => {
    const state = get();
    if (!state.hasMore || !state.nextCursor || state.loading) return;
    set({ loading: true });
    try {
      const client = useAuthStore.getState().client();
      const filter = state.filter;
      const page = await client.listSessions({
        status: filter.status || undefined,
        agent_id: filter.agent_id || undefined,
        after: state.nextCursor,
        limit: 50,
      });
      set({
        items: mergeItems(get().items, page.data ?? []),
        nextCursor: page.next_cursor ?? "",
        hasMore: !!page.has_more,
      });
    } catch (error) {
      set({ error: friendlyError(error) });
    } finally {
      set({ loading: false });
    }
  },

  open: async (id) => {
    set({ currentLoading: true, currentError: null });
    try {
      const session = await useAuthStore.getState().client().getSession(id);
      set({ current: session, items: upsert(get().items, session) });
      return session;
    } catch (error) {
      set({ currentError: friendlyError(error), current: null });
      return null;
    } finally {
      set({ currentLoading: false });
    }
  },

  loadOne: async (id) => {
    if (inFlight.has(id)) return;
    inFlight.add(id);
    try {
      const session = await useAuthStore.getState().client().getSession(id);
      set({
        items: upsert(get().items, session),
        current: get().current?.id === id ? session : get().current,
      });
    } catch (error) {
      if (get().current?.id === id) set({ currentError: friendlyError(error) });
    } finally {
      inFlight.delete(id);
    }
  },

  create: async (body) => {
    const client = useAuthStore.getState().client();
    const created = await client.createSession(body, newId("idem"));
    let session = await client.getSession(created.session_id);
    if (body.name && session.name !== body.name) {
      try {
        session = await client.patchSession(created.session_id, { name: body.name });
      } catch {
        set({ current: session });
      }
    }
    set({ items: upsert(get().items, session), current: session });
    return session;
  },

  suspend: async (id) => {
    await useAuthStore.getState().client().suspendSession(id);
    await get().loadOne(id);
  },

  resume: async (id) => {
    await useAuthStore.getState().client().resumeSession(id);
    await get().loadOne(id);
  },

  park: async (id) => {
    await useAuthStore.getState().client().parkSession(id);
    await get().loadOne(id);
  },

  complete: async (id, summary) => {
    await useAuthStore.getState().client().completeSession(id, {
      summary,
      idempotency_key: newId("idem"),
    });
    await get().loadOne(id);
  },

  remove: async (id) => {
    await useAuthStore.getState().client().deleteSession(id);
    set((state) => ({
      items: state.items.filter((item) => item.id !== id),
      current: state.current?.id === id ? null : state.current,
    }));
  },

  setFilter: (next) => set((state) => ({ filter: { ...state.filter, ...next } })),

  applyEvent: (event) => {
    const id = event.session_id;
    if (!id) return;
    const state = get();
    const existing = state.items.find((item) => item.id === id);
    if (existing) {
      const next = applySessionEvent(existing, event);
      if (!next) return;
      const current = state.current;
      if (current?.id === id) {
        const nextCurrent = applySessionEvent(current, event) ?? current;
        set({ items: upsert(state.items, next), current: nextCurrent });
      } else {
        set({ items: upsert(state.items, next) });
      }
      return;
    }
    if (state.current?.id === id) {
      const next = applySessionEvent(state.current, event);
      if (next) set({ current: next });
      return;
    }
    if (
      event.type === "session.created" ||
      event.type === "session.ready" ||
      event.type === "session.resumed"
    ) {
      void get().loadOne(id);
    }
  },

  refresh: async () => {
    await get().load(true);
    if (get().current?.id) await get().open(get().current!.id);
  },

  clear: () => set({
    items: [],
    current: null,
    currentError: null,
    nextCursor: "",
    hasMore: false,
    loaded: false,
  }),
}));

function mergeItems(current: Session[], incoming: Session[]): Session[] {
  const map = new Map(current.map((item) => [item.id, item]));
  for (const session of incoming) {
    const existing = map.get(session.id);
    map.set(session.id, existing ? { ...existing, ...session } : session);
  }
  return Array.from(map.values());
}
