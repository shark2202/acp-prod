import { createRouter, createWebHistory } from "vue-router";
import { useAuthStore } from "./stores/auth";
import ConnectView from "./views/ConnectView.vue";
import OverviewView from "./views/OverviewView.vue";
import SessionsView from "./views/SessionsView.vue";
import SessionView from "./views/SessionView.vue";
import ApprovalsView from "./views/ApprovalsView.vue";
import EscalationsView from "./views/EscalationsView.vue";
import AgentsView from "./views/AgentsView.vue";
import EventsView from "./views/EventsView.vue";
import SettingsView from "./views/SettingsView.vue";
import NotFoundView from "./views/NotFoundView.vue";

const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: "/", redirect: "/overview" },
    { path: "/connect", name: "connect", component: ConnectView },
    { path: "/overview", name: "overview", component: OverviewView },
    { path: "/sessions", name: "sessions", component: SessionsView },
    { path: "/sessions/:id", name: "session", component: SessionView, props: true },
    { path: "/approvals", name: "approvals", component: ApprovalsView },
    { path: "/escalations", name: "escalations", component: EscalationsView },
    { path: "/agents", name: "agents", component: AgentsView },
    { path: "/events", name: "events", component: EventsView },
    { path: "/settings", name: "settings", component: SettingsView },
    { path: "/:pathMatch(.*)*", name: "not-found", component: NotFoundView },
  ],
});

router.beforeEach((to) => {
  const auth = useAuthStore();
  if (to.name !== "connect" && !auth.connected) {
    return { name: "connect", query: { next: to.fullPath } };
  }
  if (to.name === "connect" && auth.connected) {
    return { name: "overview" };
  }
  return true;
});

export default router;
