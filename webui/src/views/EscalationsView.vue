<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import EmptyState from "../components/EmptyState.vue";
import ErrorState from "../components/ErrorState.vue";
import EscalationCard from "../components/EscalationCard.vue";
import { errorSummary } from "../lib/errors";
import { relativeTime } from "../lib/format";
import type { Escalation } from "../types";
import { useEscalationsStore } from "../stores/escalations";
import { useEventsStore } from "../stores/events";
import { useSessionsStore } from "../stores/sessions";
import { useUiStore } from "../stores/ui";

const escalations = useEscalationsStore();
const sessions = useSessionsStore();
const events = useEventsStore();
const ui = useUiStore();

const selectedId = ref("");
const status = ref("open");

const selected = computed<Escalation | null>(
  () => escalations.items.find((item) => item.id === selectedId.value) ?? escalations.items[0] ?? null,
);

function titleOf(escalation: Escalation): string {
  return escalation.question || escalation.reason || escalation.kind;
}

function sessionLabel(id: string): string {
  const session = sessions.items.find((item) => item.id === id);
  return session?.name || session?.key || id;
}

async function load(): Promise<void> {
  await escalations.load(status.value);
  if (!selectedId.value || !escalations.items.some((item) => item.id === selectedId.value)) {
    selectedId.value = escalations.items[0]?.id ?? "";
  }
  if (!sessions.loaded) await sessions.load();
}

onMounted(() => void load());

watch(
  () => events.resyncToken,
  () => void load(),
);

watch(status, () => void load());

watch(
  () => escalations.items,
  () => {
    if (!escalations.items.some((item) => item.id === selectedId.value)) {
      selectedId.value = escalations.items[0]?.id ?? "";
    }
  },
);

async function reply(id: string, text: string): Promise<void> {
  try {
    await escalations.reply(id, text);
    ui.toast("回复已提交", "success", "等待会话唤醒事件；不会自动标记升级已解决。");
  } catch (err) {
    ui.toast("回复失败", "danger", errorSummary(err));
    throw err;
  }
}
</script>

<template>
  <div class="page">
    <header class="page-head">
      <div>
        <h2>升级</h2>
        <p class="meta">Sentinel 升级；回复需要 <code>supervision:write</code>，完成不等于解决。</p>
      </div>
      <div class="actions">
        <select v-model="status" aria-label="升级状态过滤">
          <option value="open">开放</option>
          <option value="">全部</option>
          <option value="resolved">已解决</option>
          <option value="expired">已过期</option>
        </select>
        <button class="btn" type="button" :disabled="escalations.loading" @click="load">刷新</button>
      </div>
    </header>

    <ErrorState :error="escalations.error" @retry="load" />

    <div v-if="escalations.loading && !escalations.items.length" class="panel meta">加载升级…</div>
    <div v-else-if="!escalations.items.length" class="panel">
      <EmptyState title="没有升级" detail="无人值守异常或阻塞会实时进入这里。" />
    </div>

    <div v-else class="master-detail">
      <section class="master panel" aria-label="升级列表">
        <ul class="select-list">
          <li v-for="escalation in escalations.items" :key="escalation.id">
            <button
              class="select-row"
              type="button"
              :class="{ active: selected?.id === escalation.id }"
              @click="selectedId = escalation.id"
            >
              <span class="select-title">{{ titleOf(escalation) }}</span>
              <span class="meta">{{ sessionLabel(escalation.session_id) }} · {{ escalation.kind }}</span>
              <span class="meta">
                {{ escalation.status }} · {{ relativeTime(escalation.created_at) }}
              </span>
            </button>
          </li>
        </ul>
      </section>

      <section class="detail-pane">
        <EscalationCard
          v-if="selected"
          :escalation="selected"
          :busy="escalations.replying.has(selected.id)"
          :on-reply="(text: string) => reply(selected!.id, text)"
        />
      </section>
    </div>
  </div>
</template>
