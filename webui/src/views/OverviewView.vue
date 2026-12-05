<script setup lang="ts">
import { computed, onMounted, watch } from "vue";
import { RouterLink } from "vue-router";
import EmptyState from "../components/EmptyState.vue";
import ErrorState from "../components/ErrorState.vue";
import StatusChip from "../components/StatusChip.vue";
import { formatCountdown, relativeTime, usageText, waitReasonLabel } from "../lib/format";
import { useAgentsStore } from "../stores/agents";
import { useApprovalsStore } from "../stores/approvals";
import { useAuthStore } from "../stores/auth";
import { useConnectionStore } from "../stores/connection";
import { useEscalationsStore } from "../stores/escalations";
import { useEventsStore } from "../stores/events";
import { useSessionsStore } from "../stores/sessions";

const auth = useAuthStore();
const sessions = useSessionsStore();
const approvals = useApprovalsStore();
const escalations = useEscalationsStore();
const agents = useAgentsStore();
const connection = useConnectionStore();
const events = useEventsStore();

const waiting = computed(() => sessions.items.filter((item) => item.status === "waiting"));
const failed = computed(() => sessions.items.filter((item) => item.status === "failed"));
const pendingApprovals = computed(() =>
  approvals.items.filter((item) => item.status === "pending").slice(0, 4),
);
const openEscalations = computed(() =>
  escalations.items
    .filter((item) => ["open", "awaiting_reply", "notifying", "nudged"].includes(item.status))
    .slice(0, 4),
);
const recent = computed(() => sessions.items.slice(0, 8));
const needsAttention = computed(
  () => pendingApprovals.value.length + openEscalations.value.length + failed.value.length + waiting.value.length,
);

async function loadAll(): Promise<void> {
  if (auth.can("sessions:read")) await sessions.load(true);
  if (auth.can("approvals:read")) await approvals.load("pending");
  if (auth.can("supervision:read")) await escalations.load("open");
  if (auth.can("sessions:read")) await agents.load();
}

onMounted(() => {
  void loadAll();
});

watch(
  () => events.resyncToken,
  () => void loadAll(),
);

function sessionLabel(id: string): string {
  const session = sessions.items.find((item) => item.id === id);
  return session?.name || session?.key || id;
}
</script>

<template>
  <div class="page">
    <header class="page-head">
      <div>
        <h2>需要你处理</h2>
        <p class="meta">来自会话、审批与升级的真实状态；不推断任务完成。</p>
      </div>
      <button class="btn" type="button" :disabled="sessions.loading" @click="loadAll">刷新</button>
    </header>

    <ErrorState :error="sessions.error || approvals.error || escalations.error" @retry="loadAll" />

    <section class="stat-grid" aria-label="注意力统计">
      <RouterLink to="/sessions?status=waiting" class="stat-card">
        <span class="stat-label">等待中会话</span>
        <strong>{{ waiting.length }}</strong>
        <span class="meta">wait_reason 可见</span>
      </RouterLink>
      <RouterLink to="/approvals" class="stat-card" data-testid="stat-approvals">
        <span class="stat-label">待审批</span>
        <strong>{{ approvals.pendingCount }}</strong>
        <span class="meta">过期前处理</span>
      </RouterLink>
      <RouterLink to="/escalations" class="stat-card" data-testid="stat-escalations">
        <span class="stat-label">开放升级</span>
        <strong>{{ escalations.openCount }}</strong>
        <span class="meta">无人值守升级</span>
      </RouterLink>
      <RouterLink to="/events" class="stat-card">
        <span class="stat-label">事件流</span>
        <strong class="stat-small">{{ connection.statusText() }}</strong>
        <span class="meta">
          最后事件 {{ connection.lastEventAt ? relativeTime(connection.lastEventAt) : "—" }}
          · 重连 {{ connection.reconnects }}
        </span>
      </RouterLink>
    </section>

    <div v-if="needsAttention === 0" class="panel">
      <EmptyState title="当前没有需要处理的事项" detail="新的审批、升级或等待会话会自动出现在这里。" />
    </div>

    <div v-else class="two-col">
      <section class="panel">
        <h3>待审批</h3>
        <ul v-if="pendingApprovals.length" class="attention-list">
          <li v-for="approval in pendingApprovals" :key="approval.id">
            <div>
              <strong>{{ approval.request?.tool || approval.request?.title || approval.kind }}</strong>
              <p class="meta">
                {{ sessionLabel(approval.session_id) }}
                <span v-if="approval.request?.risk"> · 风险 {{ approval.request.risk }}</span>
                · 剩余 {{ formatCountdown(approval.expires_at) }}
              </p>
            </div>
            <RouterLink to="/approvals" class="btn btn-small">处理</RouterLink>
          </li>
        </ul>
        <EmptyState v-else title="没有待审批" detail="审批请求会实时进入这里。" />
      </section>

      <section class="panel">
        <h3>开放升级</h3>
        <ul v-if="openEscalations.length" class="attention-list">
          <li v-for="escalation in openEscalations" :key="escalation.id">
            <div>
              <strong>{{ escalation.question || escalation.reason || escalation.kind }}</strong>
              <p class="meta">
                {{ sessionLabel(escalation.session_id) }} · {{ escalation.kind }}
                · {{ relativeTime(escalation.created_at) }}
              </p>
            </div>
            <RouterLink to="/escalations" class="btn btn-small">回复</RouterLink>
          </li>
        </ul>
        <EmptyState v-else title="没有开放升级" detail="Sentinel 升级会实时进入这里。" />
      </section>
    </div>

    <section class="panel">
      <div class="panel-head">
        <h3>等待 / 失败会话</h3>
        <RouterLink to="/sessions" class="link">查看全部</RouterLink>
      </div>
      <div v-if="!waiting.length && !failed.length" class="meta">没有等待或失败的会话。</div>
      <table v-else class="table">
        <thead>
          <tr>
            <th>会话</th>
            <th>Agent</th>
            <th>状态</th>
            <th>原因</th>
            <th>用量</th>
            <th>更新</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="session in [...failed, ...waiting]" :key="session.id">
            <td>
              <RouterLink :to="`/sessions/${session.id}`" class="link">
                {{ session.name || session.key || session.id }}
              </RouterLink>
              <div class="meta mono">{{ session.id }}</div>
            </td>
            <td>{{ agents.nameFor(session.agent_id) }}</td>
            <td><StatusChip :status="session.status" /></td>
            <td>{{ waitReasonLabel(session.wait_reason) || "—" }}</td>
            <td>{{ usageText(session.usage) }}</td>
            <td>{{ relativeTime(session.updated_at) }}</td>
          </tr>
        </tbody>
      </table>
    </section>

    <section class="panel">
      <div class="panel-head">
        <h3>最近会话</h3>
        <RouterLink to="/sessions" class="link">查看全部</RouterLink>
      </div>
      <div v-if="!recent.length" class="meta">还没有会话。</div>
      <table v-else class="table">
        <thead>
          <tr>
            <th>会话</th>
            <th>Agent</th>
            <th>状态</th>
            <th>等待原因</th>
            <th>最后活跃</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="session in recent" :key="session.id">
            <td>
              <RouterLink :to="`/sessions/${session.id}`" class="link">
                {{ session.name || session.key || session.id }}
              </RouterLink>
            </td>
            <td>{{ agents.nameFor(session.agent_id) }}</td>
            <td><StatusChip :status="session.status" /></td>
            <td>{{ waitReasonLabel(session.wait_reason) || "—" }}</td>
            <td>{{ relativeTime(session.last_active_at || session.updated_at) }}</td>
          </tr>
        </tbody>
      </table>
    </section>
  </div>
</template>
