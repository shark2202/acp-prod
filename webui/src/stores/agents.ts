import { defineStore } from "pinia";
import { computed, ref } from "vue";
import { friendlyError, type FriendlyError } from "../lib/errors";
import type { Agent } from "../types";
import { useAuthStore } from "./auth";

export const useAgentsStore = defineStore("agents", () => {
  const items = ref<Agent[]>([]);
  const loading = ref(false);
  const loaded = ref(false);
  const error = ref<FriendlyError | null>(null);

  const byId = computed(() => {
    const map: Record<string, Agent> = {};
    for (const agent of items.value) map[agent.id] = agent;
    return map;
  });

  function nameFor(id: string | undefined): string {
    if (!id) return "—";
    const agent = byId.value[id];
    return agent?.name || agent?.key || id;
  }

  async function load(force = false): Promise<void> {
    if (loading.value) return;
    if (loaded.value && !force) return;
    loading.value = true;
    error.value = null;
    try {
      const auth = useAuthStore();
      const page = await auth.client().listAgents({ limit: 100 });
      items.value = page.data ?? [];
      loaded.value = true;
    } catch (err) {
      error.value = friendlyError(err);
    } finally {
      loading.value = false;
    }
  }

  function upsert(agent: Agent): void {
    const index = items.value.findIndex((item) => item.id === agent.id);
    if (index === -1) items.value.push(agent);
    else items.value[index] = { ...items.value[index], ...agent };
  }

  return { items, loading, loaded, error, byId, nameFor, load, upsert };
});
