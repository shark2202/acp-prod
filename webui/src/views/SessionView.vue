<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { RouterLink, useRoute } from "vue-router";
import ApprovalCard from "../components/ApprovalCard.vue";
import ConfirmDialog from "../components/ConfirmDialog.vue";
import EmptyState from "../components/EmptyState.vue";
import ErrorState from "../components/ErrorState.vue";
import StatusChip from "../components/StatusChip.vue";
import TurnBlock from "../components/TurnBlock.vue";
import Composer from "../components/Composer.vue";
import { errorSummary } from "../lib/errors";
import { formatUtc, relativeTime, usageCost, usageText, waitReasonLabel } from "../lib/format";
import type { EventEnvelope } from "../types";
import { useAgentsStore } from "../stores/agents";
import { useApprovalsStore } from "../stores/approvals";
import { useAuthStore } from "../stores/auth";
import { useEscalationsStore } from "../stores/escalations";
import { useEventsStore } from "../stores/events";
import { useSessionsStore } from "../stores/sessions";
import { useTurnsStore } from "../stores/turns";
import { useUiStore } from "../stores/ui";

const route = useRoute();
const auth = useAuthStore();
const sessions = useSessionsStore();
const turns = useTurnsStore();
const approvals = useApprovalsStore();
const escalations = useEscalationsStore();
const agents = useAgentsStore();
const events = useEventsStore();
const ui = useUiStore();

const sessionId = computed(() => String(route.params.id ?? ""));
const session = computed(() => {
  if (sessions.current?.id === sessionId.value) return sessions.current;
  return sessions.items.find((item) => item.id === sessionId.value) ?? null;
});
const turnList = computed(() => turns.turnsFor(sessionId.value));
const turnState = computed(() => turns.state(sessionId.value));
const runningTurn = computed(() =>
  turnList.value.find((turn) => turn.status === "running" || turn.status === "queued"),
);
const sessionApprovals = computed(() =>
  approvals.items.filter((item) => item.session_id === sessionId.value && item.status === "pending"),
);
const sessionEscalations = computed(() =>
  escalations.items.filter(
    (item) =>
      item.session_id === sessionId.value &&
      ["open", "awaiting_reply", "notifying", "nudged"].includes(item.status),
  ),
);
const sessionEvents = computed<EventEnvelope[]>(() =>
  events.buffer.filter((event) => event.session_id === sessionId.value).slice(0, 50),
);
const inspectorTab = ref<"details" | "events" | "approvals" | "usage">("details");
const inspectorOpen = ref(true);
const actionBusy = ref(false);
const confirm = ref<{
  open: boolean;
  title: string;
  message: string;
  tone: "default" | "danger";
  action: () => Promise<void>;
} | null>(null);

const canWrite = computed(() => auth.can("sessions:write"));
const canTurns = computed(() => auth.can("turns:write"));
const canSupervision = computed(() => auth.can("supervision:write"));
const isRunning = computed(() => session.value?.status === "running");
const isClosed = computed(() => session.value?.status === "closed");
const composerDisabled = computed(() => !canTurns.value || isClosed.value);

async function loadAll(): Promise<void> {
  const id = sessionId.value;
  if (!id) return;
  await sessions.open(id);
  await turns.ensure(id);
  if (auth.can("approvals:read")) await approvals.loadForSession(id);
  if (auth.can("supervision:read")) await escalations.loadForSession(id);
  if (auth.can("sessions:read")) await agents.load();
}

onMounted(() => void loadAll());

watch(
  () => sessionId.value,
  () => void loadAll(),
);

watch(
  () => events.resyncToken,
  () => {
    void sessions.open(sessionId.value);
    void turns.load(sessionId.value, true);
  },
);

async function send(text: string): Promise<void> {
  await turns.send(sessionId.value, text);
}

async function cancel(): Promise<void> {
  const running = runningTurn.value;
  if (!running) return;
  try {
    await turns.cancel(running.id);
    ui.toast("已请求取消回合", "info");
  } catch (err) {
    ui.toast("取消失败", "danger", errorSummary(err));
    throw err;
  }
}

async function suspendOrResume(): Promise<void> {
  if (!session.value) return;
  actionBusy.value = true;
  try {
    if (session.value.status === "suspended") {
      await sessions.resume(session.value.id);
      ui.toast("会话已恢复", "success");
    } else {
      await sessions.suspend(session.value.id);
      ui.toast("会话已挂起", "success");
    }
  } catch (err) {
    ui.toast("操作失败", "danger", errorSummary(err));
  } finally {
    actionBusy.value = false;
  }
}

function askPark(): void {
  if (!session.value) return;
  confirm.value = {
    open: true,
    title: "置为等待？",
    message: "会话会变为 waiting 并成为 Sentinel 候选；不会关闭会话。",
    tone: "default",
    action: async () => {
      await sessions.park(session.value!.id);
      ui.toast("会话已置为等待", "success");
    },
  };
}

function askComplete(): void {
  if (!session.value) return;
  confirm.value = {
    open: true,
    title: "声明完成？",
    message: "完成由显式声明产生；它不会关闭会话，也不会代替未决审批。",
    tone: "default",
    action: async () => {
      await sessions.complete(session.value!.id);
      ui.toast("已提交完成声明", "success");
    },
  };
}

function askDelete(): void {
  if (!session.value) return;
  confirm.value = {
    open: true,
    title: "删除会话？",
    message: "会话将关闭并回收 agent 进程；该动作不可撤销。",
    tone: "danger",
    action: async () => {
      await sessions.remove(session.value!.id);
      ui.toast("会话已删除", "success");
    },
  };
}

async function runConfirm(): Promise<void> {
  const action = confirm.value?.action;
  if (!action) return;
  actionBusy.value = true;
  try {
    await action();
    confirm.value = null;
  } catch (err) {
    ui.toast("操作失败", "danger", errorSummary(err));
  } finally {
    actionBusy.value = false;
  }
}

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
  <div class="page session-page">
    <header class="page-head">
      <div>
        <p class="meta"><RouterLink to="/sessions" class="link">← 会话</RouterLink></p>
        <h2>{{ session?.name || session?.key || sessionId }}</h2>
        <p class="meta mono">{{ session?.id || sessionId }}</p>
      </div>
      <div class="actions">
        <button class="btn" type="button" @click="loadAll">刷新</button>
        <button class="btn" type="button" @click="inspectorOpen = !inspectorOpen">
          {{ inspectorOpen ? "收起检查器" : "打开检查器" }}
        </button>
      </div>
    </header>

    <div v-if="sessions.currentLoading && !session" class="panel meta">加载会话…</div>
    <ErrorState v-else-if="sessions.currentError" :error="sessions.currentError" @retry="loadAll" />
    <EmptyState
      v-else-if="!session"
      title="会话不可用"
      detail="它可能不存在、已删除，或不属于当前 workspace/environment。"
    />

    <template v-else>
      <section class="panel session-header">
        <div class="session-title" data-testid="session-status">
          <StatusChip :status="session.status" />
          <span v-if="session.wait_reason" class="chip" data-tone="warning">
            等待：{{ waitReasonLabel(session.wait_reason) }}
          </span>
          <span v-if="session.supervision_enabled" class="chip" data-tone="info">监督开</span>
        </div>
        <dl class="meta-grid">
          <div><dt>Agent</dt><dd>{{ agents.nameFor(session.agent_id) }}</dd></div>
          <div><dt>Workdir</dt><dd class="mono">{{ session.workdir || "—" }}</dd></div>
          <div><dt>权限策略</dt><dd>{{ session.permission_policy || "—" }}</dd></div>
          <div><dt>用量</dt><dd>{{ usageText(session.usage) }} · {{ usageCost(session.usage) }}</dd></div>
          <div><dt>更新</dt><dd :title="formatUtc(session.updated_at)">{{ relativeTime(session.updated_at) }}</dd></div>
        </dl>
        <div class="actions wrap">
          <button
            v-if="canWrite"
            class="btn"
            type="button"
            :disabled="actionBusy || isRunning"
            :title="isRunning ? '运行中回合会返回 409' : ''"
            @click="suspendOrResume"
          >
            {{ session.status === "suspended" ? "恢复" : "挂起" }}
          </button>
          <button v-if="canWrite" class="btn" type="button" :disabled="actionBusy || isRunning || isClosed" @click="askPark">
            置为等待
          </button>
          <button
            v-if="canSupervision && session.supervision_enabled && !isClosed"
            class="btn"
            type="button"
            :disabled="actionBusy"
            @click="askComplete"
          >
            声明完成
          </button>
          <button v-if="canWrite" class="btn btn-danger" type="button" :disabled="actionBusy" @click="askDelete">
            删除
          </button>
        </div>
      </section>

      <div v-if="sessionEscalations.length" class="banner warning" role="status">
        该会话有 {{ sessionEscalations.length }} 个开放升级。
        <RouterLink to="/escalations" class="link">去处理</RouterLink>
      </div>

      <div class="session-layout" :class="{ 'inspector-closed': !inspectorOpen }">
        <section class="timeline-pane">
          <div v-if="turnState.loading && !turnList.length" class="meta">加载回合…</div>
          <ErrorState :error="turnState.error" @retry="turns.load(sessionId, true)" />
          <div v-if="!turnList.length && !turnState.loading" class="panel">
            <EmptyState title="还没有回合" detail="在下方输入第一条消息。" />
          </div>
          <div v-else class="timeline">
            <TurnBlock v-for="turn in turnList" :key="turn.id" :turn="turn" />
          </div>
          <Composer
            :on-send="send"
            :on-cancel="runningTurn ? cancel : undefined"
            :disabled="composerDisabled"
            :cancelable="!!runningTurn && canTurns"
            :placeholder="isClosed ? '会话已关闭' : '输入消息…'"
          />
        </section>

        <aside v-if="inspectorOpen" class="inspector" aria-label="会话检查器">
          <div class="tabs" role="tablist">
            <button
              v-for="tab in (['details', 'events', 'approvals', 'usage'] as const)"
              :key="tab"
              class="tab"
              type="button"
              role="tab"
              :aria-selected="inspectorTab === tab"
              :class="{ active: inspectorTab === tab }"
              @click="inspectorTab = tab"
            >
              {{ { details: "详情", events: "事件", approvals: "审批", usage: "用量" }[tab] }}
            </button>
          </div>

          <div v-if="inspectorTab === 'details'" class="inspector-body">
            <dl class="meta-grid vertical">
              <div><dt>mode</dt><dd>{{ session.mode || "—" }}</dd></div>
              <div><dt>key</dt><dd class="mono">{{ session.key || "—" }}</dd></div>
              <div><dt>created</dt><dd>{{ formatUtc(session.created_at) }}</dd></div>
              <div><dt>updated</dt><dd>{{ formatUtc(session.updated_at) }}</dd></div>
              <div v-if="session.last_error"><dt>last_error</dt><dd class="danger-text">{{ session.last_error }}</dd></div>
            </dl>
            <h4>metadata</h4>
            <pre>{{ JSON.stringify(session.metadata ?? {}, null, 2) }}</pre>
          </div>

          <div v-else-if="inspectorTab === 'events'" class="inspector-body">
            <p class="meta">当前会话最近 {{ sessionEvents.length }} 条事件。</p>
            <ol class="event-list compact">
              <li v-for="event in sessionEvents" :key="event.id">
                <span class="mono small">{{ event.type }}</span>
                <span class="meta">seq {{ event.seq }} · {{ relativeTime(event.occurred_at) }}</span>
              </li>
            </ol>
            <RouterLink to="/events" class="link">打开事件检查器</RouterLink>
          </div>

          <div v-else-if="inspectorTab === 'approvals'" class="inspector-body">
            <ApprovalCard
              v-for="approval in sessionApprovals"
              :key="approval.id"
              :approval="approval"
              :busy="approvals.deciding.has(approval.id)"
              @decide="(decision) => decide(approval.id, decision)"
            />
            <EmptyState v-if="!sessionApprovals.length" title="没有待审批" detail="该会话没有 pending 审批。" />
          </div>

          <div v-else class="inspector-body">
            <dl class="meta-grid vertical">
              <div><dt>输入 tokens</dt><dd>{{ session.usage?.input_tokens ?? "—" }}</dd></div>
              <div><dt>输出 tokens</dt><dd>{{ session.usage?.output_tokens ?? "—" }}</dd></div>
              <div><dt>成本</dt><dd>{{ usageCost(session.usage) }}</dd></div>
              <div><dt>活跃分钟</dt><dd>{{ session.usage?.active_minutes ?? "—" }}</dd></div>
            </dl>
          </div>
        </aside>
      </div>
    </template>

    <ConfirmDialog
      v-if="confirm"
      :open="confirm.open"
      :title="confirm.title"
      :message="confirm.message"
      :tone="confirm.tone"
      confirm-text="确认"
      @confirm="runConfirm"
      @cancel="confirm = null"
    />
  </div>
</template>
