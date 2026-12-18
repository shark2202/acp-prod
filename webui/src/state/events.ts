import { create } from "zustand";
import { setApiLogSink } from "../core/api";
import { normalizeEvent, normalizeResync } from "../core/reducer";
import type { SseFrame } from "../core/sse";
import type { EventEnvelope, HttpLogEntry } from "../core/types";
import { dispatchEvent, refreshAfterResync } from "./dispatch";

const MAX_EVENTS = 5000;
const MAX_HTTP = 200;
const MAX_DEAD = 20;

const KNOWN_PREFIXES = [
  "session.",
  "turn.",
  "trigger.",
  "webhook.",
  "message.",
  "email.",
  "channel.",
  "supervision.",
  "anomaly.",
  "escalation.",
  "approval.",
  "callback.",
  "config.",
  "mcp.",
];

function safeParse(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return text;
  }
}

interface EventsState {
  buffer: EventEnvelope[];
  visible: EventEnvelope[];
  httpLog: HttpLogEntry[];
  deadLetters: Array<{ at: string; raw: unknown }>;
  paused: boolean;
  dedupDropped: number;
  bufferDropped: number;
  unknownCount: number;
  cursor: number;
  resyncToken: number;
  lastResync: { reason: string; lastSeq?: number; at: string } | null;
  initialized: boolean;
  init: () => void;
  ingest: (frame: SseFrame) => void;
  noteResync: (payload: unknown) => void;
  clearResync: () => void;
  clearBuffer: () => void;
  togglePause: () => void;
}

const seen = new Set<string>();

export const useEventsStore = create<EventsState>((set, get) => ({
  buffer: [],
  visible: [],
  httpLog: [],
  deadLetters: [],
  paused: false,
  dedupDropped: 0,
  bufferDropped: 0,
  unknownCount: 0,
  cursor: 0,
  resyncToken: 0,
  lastResync: null,
  initialized: false,

  init: () => {
    if (get().initialized) return;
    set({ initialized: true });
    setApiLogSink((entry) => {
      set((state) => ({ httpLog: [entry, ...state.httpLog].slice(0, MAX_HTTP) }));
    });
  },

  ingest: (frame) => {
    const event = normalizeEvent(safeParse(frame.data), { id: frame.id, event: frame.event });
    if (!event) {
      set((state) => ({
        deadLetters: [{ at: new Date().toISOString(), raw: frame }, ...state.deadLetters].slice(0, MAX_DEAD),
      }));
      return;
    }
    if (!Number.isFinite(event.seq) || !event.id) return;
    if (seen.has(event.id)) {
      set((state) => ({ dedupDropped: state.dedupDropped + 1 }));
      return;
    }
    seen.add(event.id);
    const state = get();
    const nextBuffer = [event, ...state.buffer].slice(0, MAX_EVENTS);
    const isKnown = KNOWN_PREFIXES.some((prefix) => event.type.startsWith(prefix));
    set({
      buffer: nextBuffer,
      visible: state.paused ? [] : nextBuffer,
      cursor: Math.max(state.cursor, event.seq),
      bufferDropped: state.buffer.length >= MAX_EVENTS ? state.bufferDropped + 1 : state.bufferDropped,
      unknownCount: isKnown ? state.unknownCount : state.unknownCount + 1,
    });
    if (seen.size > MAX_EVENTS * 2) {
      seen.clear();
      for (const item of nextBuffer) seen.add(item.id);
    }
    dispatchEvent(event);
  },

  noteResync: (payload) => {
    const info = normalizeResync(payload);
    set((state) => ({
      lastResync: { ...info, at: new Date().toISOString() },
      resyncToken: state.resyncToken + 1,
    }));
    void refreshAfterResync();
  },

  clearResync: () => set({ lastResync: null }),

  clearBuffer: () => {
    seen.clear();
    set({
      buffer: [],
      visible: [],
      deadLetters: [],
      dedupDropped: 0,
      bufferDropped: 0,
      unknownCount: 0,
    });
  },

  togglePause: () => {
    set((state) => ({ paused: !state.paused, visible: state.paused ? state.buffer : [] }));
  },
}));
