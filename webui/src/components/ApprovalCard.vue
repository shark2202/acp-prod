<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from "vue";
import { formatCountdown, formatUtc, relativeTime } from "../lib/format";
import type { Approval } from "../types";
import StatusChip from "./StatusChip.vue";

const props = defineProps<{ approval: Approval; busy?: boolean }>();
const emit = defineEmits<{ decide: [decision: "approve" | "deny"] }>();
const now = ref(Date.now());
const timer = setInterval(() => (now.value = Date.now()), 1000);
onBeforeUnmount(() => clearInterval(timer));

const request = computed<Record<string, unknown>>(() => props.approval.request ?? {});
const title = computed(() => {
  const value = request.value["tool"] ?? request.value["title"] ?? request.value["name"];
  return typeof value === "string" && value ? value : props.approval.kind;
});
const risk = computed(() => {
  const value = request.value["risk"] ?? request.value["risk_level"];
  return typeof value === "string" ? value : "";
});
const summary = computed(() => {
  const value =
    request.value["summary"] ??
    request.value["input_summary"] ??
    request.value["description"];
  return typeof value === "string" ? value : "";
});
const expiresAt = computed(() => props.approval.expires_at);
const expired = computed(() => {
  if (props.approval.status !== "pending") return true;
  if (!expiresAt.value) return false;
  const ms = Date.parse(expiresAt.value);
  return Number.isFinite(ms) && now.value >= ms;
});
const remaining = computed(() => formatCountdown(expiresAt.value, now.value));
const details = computed(() => JSON.stringify(request.value, null, 2));
</script>

<template>
  <article class="approval-card" :data-expired="expired">
    <header class="card-head">
      <div>
        <h3>{{ title }}</h3>
        <p class="meta">
          <span>{{ approval.kind }}</span>
          <span v-if="risk"> · 风险 {{ risk }}</span>
          <span> · {{ relativeTime(approval.created_at) }}</span>
        </p>
      </div>
      <StatusChip :status="approval.status" />
    </header>

    <p v-if="summary" class="card-summary">{{ summary }}</p>

    <p class="meta">
      会话
      <RouterLink :to="`/sessions/${approval.session_id}`" class="link mono">{{ approval.session_id }}</RouterLink>
      <template v-if="approval.turn_id">
        · 回合 <code>{{ approval.turn_id }}</code>
      </template>
    </p>

    <p class="countdown" :class="{ danger: expired }">
      <template v-if="approval.status !== 'pending'">已处理</template>
      <template v-else-if="expired">已过期，未执行</template>
      <template v-else-if="expiresAt">剩余 {{ remaining }}（{{ formatUtc(expiresAt) }}）</template>
      <template v-else>无过期时间</template>
    </p>

    <details class="request-details">
      <summary>请求详情</summary>
      <pre>{{ details }}</pre>
    </details>

    <div class="card-actions">
      <button
        class="btn"
        data-testid="deny"
        type="button"
        :disabled="busy || expired"
        @click="emit('decide', 'deny')"
      >
        拒绝
      </button>
      <button
        class="btn btn-primary"
        data-testid="approve"
        type="button"
        :disabled="busy || expired"
        @click="emit('decide', 'approve')"
      >
        批准
      </button>
    </div>
  </article>
</template>
