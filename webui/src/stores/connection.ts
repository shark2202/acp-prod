import { defineStore } from "pinia";
import { computed, ref } from "vue";
import { RealtimeConnection, type RealtimeState } from "../lib/sse";
import { useAuthStore } from "./auth";
import { useEventsStore } from "./events";

const TYPES = [
  "session.*",
  "turn.*",
  "approval.*",
  "escalation.*",
  "anomaly.*",
  "supervision.*",
  "trigger.*",
  "webhook.*",
  "message.*",
  "email.*",
  "channel.*",
  "callback.*",
  "config.*",
  "mcp.*",
].join(",");

export const useConnectionStore = defineStore("connection", () => {
  const state = ref<RealtimeState>("idle");
  const detail = ref("");
  const lastEventAt = ref<string | null>(null);
  const reconnects = ref(0);
  const startedAt = ref<string | null>(null);
  let connection: RealtimeConnection | null = null;

  const isOpen = computed(() => state.value === "open");
  const isDegraded = computed(() =>
    state.value === "stale" || state.value === "reconnecting" || state.value === "auth_error",
  );
  const lastEventAgeMs = computed(() => {
    if (!lastEventAt.value) return null;
    return Date.now() - Date.parse(lastEventAt.value);
  });

  function start(): void {
    const auth = useAuthStore();
    if (!auth.connected || !auth.token) return;
    const events = useEventsStore();
    events.init();
    stop();
    const base = auth.baseUrl.replace(/\/+$/, "");
    connection = new RealtimeConnection({
      url: `${base}/v1/events`,
      token: auth.token,
      types: TYPES,
      cursor: events.cursor,
      onFrame: (frame) => {
        lastEventAt.value = new Date().toISOString();
        events.ingest(frame);
      },
      onResync: (payload) => {
        lastEventAt.value = new Date().toISOString();
        events.noteResync(payload);
      },
      onState: (next, why) => {
        if (next === "reconnecting" && state.value !== "reconnecting") reconnects.value++;
        state.value = next;
        detail.value = why ?? "";
        if (next === "open") {
          startedAt.value = new Date().toISOString();
          lastEventAt.value = new Date().toISOString();
        }
      },
    });
    connection.start();
  }

  function stop(): void {
    connection?.stop();
    connection = null;
    state.value = "idle";
    detail.value = "";
  }

  function restart(): void {
    if (connection) connection.restart();
    else start();
  }

  function statusText(): string {
    switch (state.value) {
      case "open":
        return "实时已连接";
      case "connecting":
        return "正在连接";
      case "reconnecting":
        return "正在重连";
      case "stale":
        return "事件流停滞";
      case "auth_error":
        return "实时鉴权失败";
      case "closed":
        return "实时已关闭";
      default:
        return "实时未连接";
    }
  }

  return {
    state,
    detail,
    lastEventAt,
    reconnects,
    startedAt,
    isOpen,
    isDegraded,
    lastEventAgeMs,
    start,
    stop,
    restart,
    statusText,
  };
});
