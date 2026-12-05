import { defineStore } from "pinia";
import { computed, ref } from "vue";
import { setApiLogSink } from "../lib/api";
import { dispatchEvent, refreshAfterResync } from "../lib/dispatch";
import { normalizeEvent, normalizeResync } from "../lib/reducer";
import type { SseFrame } from "../lib/sse";
import type { EventEnvelope, HttpLogEntry } from "../types";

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

export const useEventsStore = defineStore("events", () => {
  const buffer = ref<EventEnvelope[]>([]);
  const httpLog = ref<HttpLogEntry[]>([]);
  const deadLetters = ref<Array<{ at: string; raw: unknown }>>([]);
  const paused = ref(false);
  const dedupDropped = ref(0);
  const bufferDropped = ref(0);
  const unknownCount = ref(0);
  const cursor = ref(0);
  const resyncToken = ref(0);
  const lastResync = ref<{ reason: string; lastSeq?: number; at: string } | null>(null);
  const initialized = ref(false);

  const seen = new Set<string>();
  const visible = computed(() => (paused.value ? buffer.value.slice(0, 0) : buffer.value));

  function init(): void {
    if (initialized.value) return;
    initialized.value = true;
    setApiLogSink((entry) => {
      httpLog.value = [entry, ...httpLog.value].slice(0, MAX_HTTP);
    });
  }

  function isKnown(type: string): boolean {
    return KNOWN_PREFIXES.some((prefix) => type.startsWith(prefix));
  }

  function ingest(frame: SseFrame): void {
    const parsed = safeParse(frame.data);
    const event = normalizeEvent(parsed, { id: frame.id, event: frame.event });
    if (!event) {
      deadLetters.value = [{ at: new Date().toISOString(), raw: frame }, ...deadLetters.value].slice(0, MAX_DEAD);
      return;
    }
    if (!Number.isFinite(event.seq) || !event.id) return;
    if (seen.has(event.id)) {
      dedupDropped.value++;
      return;
    }
    seen.add(event.id);
    cursor.value = Math.max(cursor.value, event.seq);
    buffer.value = [event, ...buffer.value];
    if (buffer.value.length > MAX_EVENTS) {
      buffer.value = buffer.value.slice(0, MAX_EVENTS);
      bufferDropped.value++;
      if (seen.size > MAX_EVENTS * 2) {
        seen.clear();
        for (const item of buffer.value) seen.add(item.id);
      }
    }
    if (!isKnown(event.type)) unknownCount.value++;
    dispatchEvent(event);
  }

  function noteResync(payload: unknown): void {
    const info = normalizeResync(payload);
    lastResync.value = { ...info, at: new Date().toISOString() };
    resyncToken.value++;
    refreshAfterResync();
  }

  function clearBuffer(): void {
    buffer.value = [];
    deadLetters.value = [];
    dedupDropped.value = 0;
    bufferDropped.value = 0;
    unknownCount.value = 0;
  }

  function togglePause(): void {
    paused.value = !paused.value;
  }

  return {
    buffer,
    visible,
    httpLog,
    deadLetters,
    paused,
    dedupDropped,
    bufferDropped,
    unknownCount,
    cursor,
    resyncToken,
    lastResync,
    initialized,
    init,
    ingest,
    noteResync,
    clearBuffer,
    togglePause,
  };
});

function safeParse(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return text;
  }
}
