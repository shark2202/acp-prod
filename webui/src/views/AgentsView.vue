<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import EmptyState from "../components/EmptyState.vue";
import ErrorState from "../components/ErrorState.vue";
import StatusChip from "../components/StatusChip.vue";
import { formatUtc, relativeTime } from "../lib/format";
import type { Agent } from "../types";
import { useAgentsStore } from "../stores/agents";
import { useEventsStore } from "../stores/events";

const agents = useAgentsStore();
const events = useEventsStore();
const search = ref("");
const selectedId = ref("");

const filtered = computed(() => {
  const needle = search.value.trim().toLowerCase();
  if (!needle) return agents.items;
  return agents.items.filter((agent) =>
    [agent.name, agent.key, agent.id, agent.adapter]
      .filter(Boolean)
      .some((value) => String(value).toLowerCase().includes(needle)),
  );
});

const selected = computed<Agent | null>(
  () => agents.items.find((agent) => agent.id === selectedId.value) ?? agents.items[0] ?? null,
);

async function load(): Promise<void> {
  await agents.load(true);
  if (!selectedId.value || !agents.items.some((agent) => agent.id === selectedId.value)) {
    selectedId.value = agents.items[0]?.id ?? "";
  }
}

onMounted(() => void load());
watch(() => events.resyncToken, () => void load());
</script>

<template>
  <div class="page">
    <header class="page-head">
      <div>
        <h2>Agents</h2>
        <p class="meta">服务端 Agent 注册表；只展示状态与能力，不展示 secret 值。</p>
      </div>
      <button class="btn" type="button" :disabled="agents.loading" @click="load">刷新</button>
    </header>

    <div class="toolbar">
      <input v-model="search" type="search" placeholder="搜索 name / key / adapter" aria-label="搜索 Agent" />
      <span class="meta">{{ agents.items.length }} 个 Agent</span>
    </div>

    <ErrorState :error="agents.error" @retry="load" />

    <div v-if="agents.loading && !agents.items.length" class="panel meta">加载 Agents…</div>
    <div v-else-if="!agents.items.length" class="panel">
      <EmptyState title="没有 Agent" detail="先通过 API/CLI 注册一个 ACP agent。" />
    </div>

    <div v-else class="master-detail">
      <section class="master panel" aria-label="Agent 列表">
        <ul class="select-list">
          <li v-for="agent in filtered" :key="agent.id">
            <button
              class="select-row"
              type="button"
              :class="{ active: selected?.id === agent.id }"
              @click="selectedId = agent.id"
            >
              <span class="select-title">{{ agent.name }}</span>
              <span class="meta mono">{{ agent.key }} · {{ agent.adapter || "—" }}</span>
              <span class="meta">
                <StatusChip :status="agent.status" /> · {{ agent.access_mode || "—" }}
              </span>
            </button>
          </li>
        </ul>
      </section>

      <section v-if="selected" class="detail-pane panel">
        <header class="card-head">
          <div>
            <h3>{{ selected.name }}</h3>
            <p class="meta mono">{{ selected.id }}</p>
          </div>
          <StatusChip :status="selected.status" />
        </header>

        <dl class="meta-grid">
          <div><dt>key</dt><dd class="mono">{{ selected.key }}</dd></div>
          <div><dt>adapter</dt><dd>{{ selected.adapter || "—" }}</dd></div>
          <div><dt>access_mode</dt><dd>{{ selected.access_mode || "—" }}</dd></div>
          <div><dt>cwd</dt><dd class="mono">{{ selected.cwd || "—" }}</dd></div>
          <div><dt>更新</dt><dd :title="formatUtc(selected.updated_at)">{{ relativeTime(selected.updated_at) }}</dd></div>
        </dl>

        <h4>env 键名（值不展示）</h4>
        <p class="meta">
          allow: {{ selected.env_allow?.join(", ") || "—" }}<br />
          block: {{ selected.env_block?.join(", ") || "—" }}
        </p>

        <h4>capabilities</h4>
        <pre>{{ JSON.stringify(selected.capabilities ?? {}, null, 2) }}</pre>

        <p v-if="selected.last_error" class="inline-error" role="alert">
          last_error: {{ selected.last_error }}
        </p>
        <p class="meta">凭据只通过 env / secret_ref 注入；本页不提供密钥编辑。</p>
      </section>
    </div>
  </div>
</template>
