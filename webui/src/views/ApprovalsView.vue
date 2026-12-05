<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import ApprovalCard from "../components/ApprovalCard.vue";
import EmptyState from "../components/EmptyState.vue";
import ErrorState from "../components/ErrorState.vue";
import { errorSummary } from "../lib/errors";
import { formatCountdown, relativeTime } from "../lib/format";
import type { Approval } from "../types";
import { useApprovalsStore } from "../stores/approvals";
import { useEventsStore } from "../stores/events";
import { useSessionsStore } from "../stores/sessions";
import { useUiStore } from "../stores/ui";

const approvals = useApprovalsStore();
const sessions = useSessionsStore();
const events = useEventsStore();
const ui = useUiStore();

const selectedId = ref("");
const status = ref("pending");

const selected = computed<Approval | null>(
  () => approvals.items.find((item) => item.id === selectedId.value) ?? approvals.items[0] ?? null,
);

function titleOf(approval: Approval): string {
  const value = approval.request?.tool ?? approval.request?.title ?? approval.request?.name;
  return typeof value === "string" && value ? value : approval.kind;
}

function riskOf(approval: Approval): string {
  const value = approval.request?.risk ?? approval.request?.risk_level;
  return typeof value === "string" ? value : "";
}

function sessionLabel(id: string): string {
  const session = sessions.items.find((item) => item.id === id);
  return session?.name || session?.key || id;
}

async function load(): Promise<void> {
  await approvals.load(status.value);
  if (!selectedId.value || !approvals.items.some((item) => item.id === selectedId.value)) {
    selectedId.value = approvals.items[0]?.id ?? "";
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
  () => approvals.items,
  () => {
    if (!approvals.items.some((item) => item.id === selectedId.value)) {
      selectedId.value = approvals.items[0]?.id ?? "";
    }
  },
);

async function decide(id: string, decision: "approve" | "deny"): Promise<void> {
  try {
    await approvals.decide(id, decision);
    ui.toast(decision === "approve" ? "已批准" : "已拒绝", "success");
  } catch (err) {
    ui.toast("决策失败", "danger", errorSummary(err));
  }
}
</script>

<template>
  <div class="page">
    <header class="page-head">
      <div>
        <h2>审批</h2>
        <p class="meta">权限请求是持久 Approval 资源；决策需要 <code>approvals:write</code>。</p>
      </div>
      <div class="actions">
        <select v-model="status" aria-label="审批状态过滤">
          <option value="pending">待处理</option>
          <option value="">全部</option>
          <option value="approved">已批准</option>
          <option value="denied">已拒绝</option>
          <option value="expired">已过期</option>
        </select>
        <button class="btn" type="button" :disabled="approvals.loading" @click="load">刷新</button>
      </div>
    </header>

    <ErrorState :error="approvals.error" @retry="load" />

    <div v-if="approvals.loading && !approvals.items.length" class="panel meta">加载审批…</div>
    <div v-else-if="!approvals.items.length" class="panel">
      <EmptyState title="没有审批" detail="新的权限请求会实时进入这里。" />
    </div>

    <div v-else class="master-detail">
      <section class="master panel" aria-label="审批列表">
        <ul class="select-list">
          <li v-for="approval in approvals.items" :key="approval.id">
            <button
              class="select-row"
              type="button"
              :class="{ active: selected?.id === approval.id }"
              @click="selectedId = approval.id"
            >
              <span class="select-title">{{ titleOf(approval) }}</span>
              <span class="meta">
                {{ sessionLabel(approval.session_id) }}
                <template v-if="riskOf(approval)"> · 风险 {{ riskOf(approval) }}</template>
              </span>
              <span class="meta">
                {{ approval.status === "pending" ? `剩余 ${formatCountdown(approval.expires_at)}` : approval.status }}
                · {{ relativeTime(approval.created_at) }}
              </span>
            </button>
          </li>
        </ul>
      </section>

      <section class="detail-pane">
        <ApprovalCard
          v-if="selected"
          :approval="selected"
          :busy="approvals.deciding.has(selected.id)"
          @decide="(decision) => decide(selected!.id, decision)"
        />
      </section>
    </div>
  </div>
</template>
