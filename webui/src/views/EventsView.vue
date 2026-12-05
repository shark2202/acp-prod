<script setup lang="ts">
import { computed, ref } from "vue";
import EmptyState from "../components/EmptyState.vue";
import { formatUtc, relativeTime } from "../lib/format";
import type { EventEnvelope } from "../types";
import { useConnectionStore } from "../stores/connection";
import { useEventsStore } from "../stores/events";
import { useUiStore } from "../stores/ui";

const events = useEventsStore();
const connection = useConnectionStore();
const ui = useUiStore();

const typeFilter = ref("");
const sessionFilter = ref("");
const onlyErrors = ref(false);
const onlyHttpErrors = ref(false);
const frozen = ref<EventEnvelope[] | null>(null);
const selectedId = ref("");
const tab = ref<"events" | "http">("events");

const displayEvents = computed(() => {
  const source = frozen.value ?? events.buffer;
  const type = typeFilter.value.trim().toLowerCase();
  const session = sessionFilter.value.trim().toLowerCase();
  return source.filter((event) => {
    if (type && !event.type.toLowerCase().includes(type)) return false;
    if (session && !(event.session_id ?? "").toLowerCase().includes(session)) return false;
    return true;
  });
});

const displayHttp = computed(() => {
  if (!onlyHttpErrors.value) return events.httpLog;
  return events.httpLog.filter((entry) => entry.status === 0 || entry.status >= 400);
});

const selected = computed<EventEnvelope | null>(
  () => displayEvents.value.find((event) => event.id === selectedId.value) ?? displayEvents.value[0] ?? null,
);

function togglePause(): void {
  if (events.paused) {
    events.togglePause();
    frozen.value = null;
  } else {
    events.togglePause();
    frozen.value = events.buffer.slice();
  }
}

function clear(): void {
  events.clearBuffer();
  frozen.value = null;
  selectedId.value = "";
}

async function copy(text: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(text);
    ui.toast("已复制", "success");
  } catch {
    ui.toast("复制失败（浏览器权限）", "danger");
  }
}

function eventJson(event: EventEnvelope): string {
  return JSON.stringify(event.raw ?? event, null, 2);
}
</script>

<template>
  <div class="page">
    <header class="page-head">
      <div>
        <h2>事件</h2>
        <p class="meta">SSE 事件与 HTTP 诊断；原始事件按到达顺序展示，按 event.id 去重。</p>
      </div>
      <div class="actions">
        <button class="btn" type="button" data-testid="pause-events" @click="togglePause">{{ events.paused ? "继续" : "暂停" }}</button>
        <button class="btn" type="button" @click="clear">清空</button>
      </div>
    </header>

    <section class="stat-grid small">
      <div class="stat-card"><span class="stat-label">连接</span><strong class="stat-small">{{ connection.statusText() }}</strong></div>
      <div class="stat-card"><span class="stat-label">游标 seq</span><strong>{{ events.cursor }}</strong></div>
      <div class="stat-card"><span class="stat-label">去重丢弃</span><strong>{{ events.dedupDropped }}</strong></div>
      <div class="stat-card"><span class="stat-label">缓冲丢弃</span><strong>{{ events.bufferDropped }}</strong></div>
      <div class="stat-card"><span class="stat-label">未知事件</span><strong>{{ events.unknownCount }}</strong></div>
      <div class="stat-card"><span class="stat-label">坏帧</span><strong>{{ events.deadLetters.length }}</strong></div>
    </section>

    <div v-if="events.lastResync" class="banner warning" role="status">
      事件缺口：{{ events.lastResync.reason }}（last_seq {{ events.lastResync.lastSeq ?? "—" }}，
      {{ relativeTime(events.lastResync.at) }}）；已触发快照重建。
    </div>

    <div class="tabs">
      <button class="tab" type="button" :class="{ active: tab === 'events' }" @click="tab = 'events'">事件流</button>
      <button class="tab" type="button" :class="{ active: tab === 'http' }" @click="tab = 'http'">HTTP 诊断</button>
    </div>

    <template v-if="tab === 'events'">
      <div class="toolbar">
        <input v-model="typeFilter" type="search" placeholder="类型过滤，如 turn." aria-label="事件类型过滤" />
        <input v-model="sessionFilter" type="search" placeholder="会话 id 过滤" aria-label="会话过滤" />
        <span class="meta">{{ displayEvents.length }} 条（缓冲上限 {{ 5000 }}）</span>
        <span v-if="frozen" class="chip" data-tone="warning">已暂停快照</span>
      </div>

      <div v-if="!displayEvents.length" class="panel">
        <EmptyState title="没有事件" detail="连接建立后，事件会实时出现在这里。" />
      </div>

      <div v-else class="event-layout">
        <ol class="event-list panel">
          <li
            v-for="event in displayEvents.slice(0, 300)"
            :key="event.id"
            :class="{ active: selected?.id === event.id }"
          >
            <button type="button" class="event-row" @click="selectedId = event.id">
              <span class="mono small">{{ event.type }}</span>
              <span class="meta">
                seq {{ event.seq }} · {{ relativeTime(event.occurred_at) }}
                <template v-if="event.session_id"> · {{ event.session_id }}</template>
              </span>
            </button>
          </li>
        </ol>

        <section v-if="selected" class="event-detail panel">
          <header class="card-head">
            <div>
              <h3 class="mono">{{ selected.type }}</h3>
              <p class="meta">{{ selected.id }} · seq {{ selected.seq }}</p>
            </div>
            <button class="btn btn-small" type="button" @click="copy(eventJson(selected))">复制 JSON</button>
          </header>
          <dl class="meta-grid">
            <div><dt>occurred_at</dt><dd>{{ formatUtc(selected.occurred_at) }}</dd></div>
            <div><dt>session</dt><dd class="mono">{{ selected.session_id || "—" }}</dd></div>
            <div><dt>turn</dt><dd class="mono">{{ selected.turn_id || "—" }}</dd></div>
            <div><dt>trace</dt><dd class="mono">{{ selected.trace_id || "—" }}</dd></div>
          </dl>
          <pre>{{ eventJson(selected) }}</pre>
          <p class="meta">事件 payload 可能包含业务数据；复制/分享前请自行确认。</p>
        </section>
      </div>
    </template>

    <template v-else>
      <div class="toolbar">
        <label class="checkbox"><input v-model="onlyHttpErrors" type="checkbox" /><span>仅错误</span></label>
        <span class="meta">{{ displayHttp.length }} 条（保留最近 200 条）</span>
      </div>
      <div v-if="!displayHttp.length" class="panel"><EmptyState title="没有 HTTP 记录" detail="API 请求会记录 method/path/status/时长/request_id。" /></div>
      <div v-else class="table-wrap panel">
        <table class="table">
          <thead><tr><th>时间</th><th>方法</th><th>路径</th><th>状态</th><th>耗时</th><th>code</th><th>request_id</th></tr></thead>
          <tbody>
            <tr v-for="entry in displayHttp" :key="entry.id">
              <td :title="formatUtc(entry.at)">{{ relativeTime(entry.at) }}</td>
              <td class="mono">{{ entry.method }}</td>
              <td class="mono">{{ entry.path }}</td>
              <td :class="{ 'danger-text': entry.status === 0 || entry.status >= 400 }">{{ entry.status || "—" }}</td>
              <td>{{ entry.durationMs }}ms</td>
              <td class="mono">{{ entry.code || "—" }}</td>
              <td class="mono">{{ entry.requestId || "—" }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>
  </div>
</template>
