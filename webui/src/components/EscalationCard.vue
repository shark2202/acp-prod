<script setup lang="ts">
import { computed, ref } from "vue";
import { formatUtc, relativeTime } from "../lib/format";
import { errorSummary } from "../lib/errors";
import type { Escalation } from "../types";
import StatusChip from "./StatusChip.vue";

const props = defineProps<{
  escalation: Escalation;
  busy?: boolean;
  onReply?: (text: string) => Promise<void>;
}>();
const draft = ref("");
const sending = ref(false);
const error = ref("");
const terminal = computed(() =>
  ["resolved", "expired", "cancelled"].includes(props.escalation.status),
);
const notifications = computed(() => props.escalation.notifications ?? []);

async function submit(): Promise<void> {
  const text = draft.value.trim();
  if (!text || sending.value || terminal.value) return;
  sending.value = true;
  error.value = "";
  try {
    await props.onReply?.(text);
    draft.value = "";
  } catch (err) {
    error.value = errorSummary(err);
  } finally {
    sending.value = false;
  }
}
</script>

<template>
  <article class="escalation-card">
    <header class="card-head">
      <div>
        <h3>{{ escalation.question || escalation.reason || escalation.kind }}</h3>
        <p class="meta">
          <span>{{ escalation.kind }}</span>
          <span> · {{ relativeTime(escalation.created_at) }}</span>
          <template v-if="escalation.resolution"> · resolution: {{ escalation.resolution }}</template>
        </p>
      </div>
      <StatusChip :status="escalation.status" />
    </header>

    <p v-if="escalation.reason && escalation.reason !== escalation.question" class="card-summary">
      {{ escalation.reason }}
    </p>

    <p class="meta">
      会话
      <RouterLink :to="`/sessions/${escalation.session_id}`" class="link mono">{{ escalation.session_id }}</RouterLink>
    </p>

    <div v-if="notifications.length" class="notification-list">
      <h4>通知记录</h4>
      <ul>
        <li v-for="(item, index) in notifications" :key="index">
          <span>{{ item.channel ?? "channel" }}</span>
          <span class="meta">{{ item.status ?? "" }}</span>
          <span v-if="item.code" class="meta">{{ item.code }}</span>
          <time v-if="item.at" class="meta" :title="formatUtc(item.at)">{{ relativeTime(item.at) }}</time>
        </li>
      </ul>
    </div>

    <p v-if="escalation.reply" class="card-summary">已回复：{{ escalation.reply }}</p>

    <div v-if="!terminal">
      <label class="field-label" :for="`reply-${escalation.id}`">以人的身份回复</label>
      <textarea
        :id="`reply-${escalation.id}`"
        v-model="draft"
        data-testid="escalation-reply"
        rows="3"
        :disabled="busy || sending"
        placeholder="回复内容会唤醒会话…"
      />
      <div class="card-actions">
        <button class="btn btn-primary" data-testid="escalation-send" type="button" :disabled="busy || sending || !draft.trim()" @click="submit">
          {{ sending ? "发送中…" : "发送回复" }}
        </button>
      </div>
    </div>
    <p v-else class="meta">该升级已结束，只读。</p>

    <p v-if="error" class="inline-error" role="alert">{{ error }}</p>
  </article>
</template>
