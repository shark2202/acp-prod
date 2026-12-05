<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { RouterLink, useRoute, useRouter } from "vue-router";
import Badge from "../components/Badge.vue";
import EmptyState from "../components/EmptyState.vue";
import ErrorState from "../components/ErrorState.vue";
import StatusChip from "../components/StatusChip.vue";
import { errorSummary } from "../lib/errors";
import { relativeTime, waitReasonLabel } from "../lib/format";
import { sessionAttention } from "../lib/reducer";
import type { Session } from "../types";
import { useAgentsStore } from "../stores/agents";
import { useApprovalsStore } from "../stores/approvals";
import { useAuthStore } from "../stores/auth";
import { useEscalationsStore } from "../stores/escalations";
import { useEventsStore } from "../stores/events";
import { useSessionsStore } from "../stores/sessions";
import { useUiStore } from "../stores/ui";

const auth = useAuthStore();
const sessions = useSessionsStore();
const agents = useAgentsStore();
const approvals = useApprovalsStore();
const escalations = useEscalationsStore();
const events = useEventsStore();
const ui = useUiStore();
const router = useRouter();
const route = useRoute();

const search = ref("");
const createOpen = ref(false);
const creating = ref(false);
const createError = ref("");
const form = ref({
  agent: "",
  name: "",
  workdir: "",
  policy: "approve-reads",
  supervision: true,
});

const filtered = computed(() => {
  const needle = search.value.trim().toLowerCase();
  if (!needle) return sessions.items;
  return sessions.items.filter((session) =>
    [session.name, session.key, session.id, session.agent_id]
      .filter(Boolean)
      .some((value) => String(value).toLowerCase().includes(needle)),
  );
});

function attentionFor(session: Session): string {
  return sessionAttention(session, approvals.pendingSessionIds, escalations.openSessionIds);
}

function badgeLabel(attention: string): string {
  switch (attention) {
    case "escalation":
      return "升级";
    case "approval":
      return "审批";
    case "failed":
      return "失败";
    case "waiting":
      return "等待";
    default:
      return "";
  }
}

async function loadAll(): Promise<void> {
  await sessions.load(true);
  if (auth.can("approvals:read")) await approvals.load("pending");
  if (auth.can("supervision:read")) await escalations.load("open");
  if (auth.can("sessions:read")) await agents.load();
}

onMounted(() => {
  const status = route.query.status;
  if (typeof status === "string") sessions.filter.status = status;
  void loadAll();
});

watch(
  () => route.query.status,
  (status) => {
    if (typeof status === "string" && status !== sessions.filter.status) {
      sessions.filter.status = status;
      void sessions.load(true);
    }
  },
);

watch(
  () => events.resyncToken,
  () => void sessions.load(true),
);

function openCreate(): void {
  createError.value = "";
  form.value = {
    agent: agents.items[0]?.key ?? "",
    name: "",
    workdir: "",
    policy: "approve-reads",
    supervision: true,
  };
  createOpen.value = true;
}

async function create(): Promise<void> {
  if (creating.value) return;
  createError.value = "";
  if (!form.value.agent) {
    createError.value = "请选择 Agent";
    return;
  }
  creating.value = true;
  try {
    const session = await sessions.create({
      agent: form.value.agent,
      name: form.value.name || undefined,
      workdir: form.value.workdir || undefined,
      permission_policy: form.value.policy,
      supervision_enabled: form.value.supervision,
    });
    createOpen.value = false;
    ui.toast("会话已创建", "success", session.id);
    await router.push(`/sessions/${session.id}`);
  } catch (err) {
    createError.value = errorSummary(err);
  } finally {
    creating.value = false;
  }
}
</script>

<template>
  <div class="page">
    <header class="page-head">
      <div>
        <h2>会话</h2>
        <p class="meta">常驻 ACP 会话；状态与等待原因来自服务端。</p>
      </div>
      <div class="actions">
        <button class="btn" type="button" :disabled="sessions.loading" @click="loadAll">刷新</button>
        <button class="btn btn-primary" type="button" data-testid="create-session" @click="openCreate">新建会话</button>
      </div>
    </header>

    <div class="toolbar">
      <input v-model="search" type="search" placeholder="搜索名称 / key / id" aria-label="搜索会话" />
      <select v-model="sessions.filter.status" aria-label="按状态过滤" @change="sessions.load(true)">
        <option value="">全部状态</option>
        <option value="provisioning">准备中</option>
        <option value="idle">空闲</option>
        <option value="running">运行中</option>
        <option value="waiting">等待</option>
        <option value="suspended">已挂起</option>
        <option value="failed">失败</option>
        <option value="closed">已关闭</option>
      </select>
      <select v-model="sessions.filter.agent_id" aria-label="按 Agent 过滤" @change="sessions.load(true)">
        <option value="">全部 Agent</option>
        <option v-for="agent in agents.items" :key="agent.id" :value="agent.id">
          {{ agent.name }} ({{ agent.key }})
        </option>
      </select>
      <span class="meta">{{ sessions.items.length }} 个会话</span>
    </div>

    <ErrorState :error="sessions.error" @retry="loadAll" />

    <div v-if="sessions.loading && !sessions.items.length" class="panel meta">加载中…</div>

    <div v-else-if="!filtered.length" class="panel">
      <EmptyState title="没有会话" detail="创建第一个会话，或调整过滤条件。">
        <button class="btn btn-primary" type="button" data-testid="create-session" @click="openCreate">新建会话</button>
      </EmptyState>
    </div>

    <div v-else class="table-wrap">
      <table class="table">
        <thead>
          <tr>
            <th>会话</th>
            <th>Agent</th>
            <th>状态</th>
            <th>等待原因</th>
            <th>注意</th>
            <th>监督</th>
            <th>更新</th>
            <th />
          </tr>
        </thead>
        <tbody>
          <tr v-for="session in filtered" :key="session.id">
            <td>
              <RouterLink :to="`/sessions/${session.id}`" class="link">
                {{ session.name || session.key || session.id }}
              </RouterLink>
              <div class="meta mono">{{ session.key || session.id }}</div>
            </td>
            <td>{{ agents.nameFor(session.agent_id) }}</td>
            <td><StatusChip :status="session.status" /></td>
            <td>{{ waitReasonLabel(session.wait_reason) || "—" }}</td>
            <td>
              <span v-if="attentionFor(session) !== 'none'" class="chip" :data-tone="attentionFor(session) === 'failed' ? 'danger' : 'warning'">
                {{ badgeLabel(attentionFor(session)) }}
              </span>
              <span v-else class="meta">—</span>
            </td>
            <td>{{ session.supervision_enabled ? "开" : "关" }}</td>
            <td>{{ relativeTime(session.updated_at || session.last_active_at) }}</td>
            <td><RouterLink :to="`/sessions/${session.id}`" class="btn btn-small">打开</RouterLink></td>
          </tr>
        </tbody>
      </table>
      <button v-if="sessions.hasMore" class="btn btn-block" type="button" :disabled="sessions.loading" @click="sessions.loadMore">
        {{ sessions.loading ? "加载中…" : "加载更多" }}
      </button>
    </div>

    <dialog v-if="createOpen" class="modal" open @cancel.prevent="createOpen = false">
      <form class="modal-body" @submit.prevent="create">
        <h2>新建会话</h2>
        <label class="field">
          <span class="field-label">Agent *</span>
          <select v-model="form.agent" data-testid="agent-select" required>
            <option value="" disabled>选择 Agent</option>
            <option v-for="agent in agents.items" :key="agent.id" :value="agent.key">
              {{ agent.name }} ({{ agent.key }}) · {{ agent.status }}
            </option>
          </select>
        </label>
        <label class="field">
          <span class="field-label">名称</span>
          <input v-model="form.name" data-testid="session-name" type="text" placeholder="可选" />
        </label>
        <label class="field">
          <span class="field-label">Workdir</span>
          <input v-model="form.workdir" type="text" placeholder="可选；留空由运行时决定" />
        </label>
        <label class="field">
          <span class="field-label">权限策略</span>
          <select v-model="form.policy">
            <option value="approve-reads">approve-reads（读自动批准）</option>
            <option value="approve-all">approve-all（全部需审批）</option>
            <option value="deny-all">deny-all（全部拒绝）</option>
          </select>
        </label>
        <label class="checkbox">
          <input v-model="form.supervision" type="checkbox" />
          <span>启用监督（回合末 park，等待 Sentinel）</span>
        </label>
        <p v-if="createError" class="inline-error" role="alert">{{ createError }}</p>
        <div class="modal-actions">
          <button class="btn" type="button" @click="createOpen = false">取消</button>
          <button class="btn btn-primary" type="submit" data-testid="create-submit" :disabled="creating">
            {{ creating ? "创建中…" : "创建" }}
          </button>
        </div>
      </form>
    </dialog>
  </div>
</template>
