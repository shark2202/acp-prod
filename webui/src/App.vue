<script setup lang="ts">
import { computed, onMounted, watch } from "vue";
import { RouterLink, RouterView, useRoute } from "vue-router";
import Badge from "./components/Badge.vue";
import { useAgentsStore } from "./stores/agents";
import { useApprovalsStore } from "./stores/approvals";
import { useAuthStore } from "./stores/auth";
import { useConnectionStore } from "./stores/connection";
import { useEscalationsStore } from "./stores/escalations";
import { useUiStore } from "./stores/ui";

const auth = useAuthStore();
const connection = useConnectionStore();
const approvals = useApprovalsStore();
const escalations = useEscalationsStore();
const agents = useAgentsStore();
const ui = useUiStore();
const route = useRoute();
const appVersion = __APP_VERSION__;

const title = computed(() => {
  const map: Record<string, string> = {
    overview: "总览",
    sessions: "会话",
    session: "会话工作区",
    approvals: "审批",
    escalations: "升级",
    agents: "Agents",
    events: "事件",
    settings: "设置",
    connect: "连接",
  };
  return map[String(route.name ?? "")] ?? "ACP Prod WebUI";
});

const showBanner = computed(
  () => auth.connected && connection.state !== "open" && connection.state !== "idle",
);

function loadBadges(): void {
  if (auth.can("approvals:read")) void approvals.load("pending");
  if (auth.can("supervision:read")) void escalations.load("open");
  if (auth.can("sessions:read")) void agents.load();
}

onMounted(() => {
  ui.applyTheme();
  if (auth.connected) {
    connection.start();
    loadBadges();
  }
});

watch(
  () => auth.connected,
  (connected) => {
    if (connected) {
      connection.start();
      loadBadges();
    } else {
      connection.stop();
    }
  },
);

watch(
  () => route.fullPath,
  () => ui.toggleSidebar(false),
);
</script>

<template>
  <a class="skip-link" href="#main">跳到主内容</a>

  <div v-if="!auth.connected || route.name === 'connect'" class="connect-shell">
    <RouterView />
  </div>

  <div v-else class="app-shell" :class="{ 'sidebar-open': ui.sidebarOpen }">
    <aside class="sidebar" aria-label="主导航">
      <div class="brand">
        <span class="brand-mark" aria-hidden="true">A</span>
        <div>
          <strong>ACP Prod</strong>
          <small>WebUI</small>
        </div>
      </div>
      <nav class="nav">
        <RouterLink to="/overview" class="nav-item" data-testid="nav-overview" active-class="active">总览</RouterLink>
        <RouterLink to="/sessions" class="nav-item" data-testid="nav-sessions" active-class="active">会话</RouterLink>
        <RouterLink to="/approvals" class="nav-item" data-testid="nav-approvals" active-class="active">
          审批 <Badge :count="approvals.pendingCount" label="待审批" />
        </RouterLink>
        <RouterLink to="/escalations" class="nav-item" data-testid="nav-escalations" active-class="active">
          升级 <Badge :count="escalations.openCount" label="开放升级" />
        </RouterLink>
        <div class="nav-sep" />
        <RouterLink to="/agents" class="nav-item" data-testid="nav-agents" active-class="active">Agents</RouterLink>
        <RouterLink to="/events" class="nav-item" data-testid="nav-events" active-class="active">事件</RouterLink>
        <RouterLink to="/settings" class="nav-item" data-testid="nav-settings" active-class="active">设置</RouterLink>
      </nav>
      <div class="sidebar-foot">
        <span class="mono small">{{ auth.workspace || "—" }} / {{ auth.environment || "—" }}</span>
        <span class="meta">v{{ appVersion }}</span>
      </div>
    </aside>

    <button class="backdrop" type="button" aria-label="关闭导航" @click="ui.toggleSidebar(false)" />

    <div class="app-main">
      <header class="topbar">
        <button class="icon-btn menu-btn" type="button" aria-label="打开导航" @click="ui.toggleSidebar()">
          ☰
        </button>
        <h1>{{ title }}</h1>
        <div class="topbar-right">
          <span class="conn" :data-state="connection.state" :title="connection.detail">
            <span class="conn-dot" aria-hidden="true" />
            {{ connection.statusText() }}
          </span>
          <span class="meta mono">{{ auth.workspace }}/{{ auth.environment }}</span>
          <button class="btn btn-small" type="button" @click="auth.logout()">退出</button>
        </div>
      </header>

      <div v-if="showBanner" class="banner" role="status">
        <span>{{ connection.statusText() }}</span>
        <span v-if="connection.detail" class="meta">{{ connection.detail }}</span>
        <button v-if="connection.state === 'auth_error'" class="btn btn-small" type="button" @click="auth.logout()">
          重新连接
        </button>
        <button v-else class="btn btn-small" type="button" @click="connection.restart()">重连</button>
      </div>

      <main id="main" class="main">
        <RouterView />
      </main>
    </div>

    <div class="toasts" aria-live="polite">
      <div v-for="toast in ui.toasts" :key="toast.id" class="toast" :data-tone="toast.tone" role="status">
        <div>
          <strong>{{ toast.message }}</strong>
          <p v-if="toast.detail" class="meta">{{ toast.detail }}</p>
        </div>
        <button class="icon-btn" type="button" aria-label="关闭提示" @click="ui.dismiss(toast.id)">×</button>
      </div>
    </div>
  </div>
</template>
