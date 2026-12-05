<script setup lang="ts">
import { computed, ref } from "vue";
import { useRoute, useRouter } from "vue-router";
import ErrorState from "../components/ErrorState.vue";
import { friendlyError, type FriendlyError } from "../lib/errors";
import { useAuthStore } from "../stores/auth";
import { loadBaseUrl } from "../lib/storage";

const auth = useAuthStore();
const router = useRouter();
const route = useRoute();

const baseUrl = ref(auth.baseUrl || loadBaseUrl() || (typeof location !== "undefined" ? location.origin : ""));
const token = ref("");
const remember = ref(auth.remember);
const busy = ref(false);
const error = ref<FriendlyError | null>(auth.error);

const nextPath = computed(() => {
  const next = route.query.next;
  return typeof next === "string" && next.startsWith("/") && !next.startsWith("//") ? next : "/overview";
});

async function submit(): Promise<void> {
  if (busy.value) return;
  busy.value = true;
  error.value = null;
  try {
    await auth.connect({ baseUrl: baseUrl.value, token: token.value, remember: remember.value });
    token.value = "";
    await router.push(nextPath.value);
  } catch (err) {
    error.value = friendlyError(err);
  } finally {
    busy.value = false;
  }
}
</script>

<template>
  <div class="connect-page">
    <div class="connect-card">
      <header class="connect-head">
        <div class="brand-mark large" aria-hidden="true">A</div>
        <div>
          <h1>ACP Prod WebUI</h1>
          <p class="meta">独立控制台 · 只连接公开 /v1 API</p>
        </div>
      </header>

      <form class="connect-form" @submit.prevent="submit">
        <label class="field">
          <span class="field-label">Base URL</span>
          <input v-model="baseUrl" data-testid="base-url" type="url" autocomplete="url" placeholder="https://acp.example.com" required />
          <span class="field-hint">同源部署时保持当前地址；跨源直连需要运行时支持 CORS。</span>
        </label>

        <label class="field">
          <span class="field-label">Bearer token</span>
          <input
            v-model="token"
            data-testid="token"
            type="password"
            autocomplete="off"
            spellcheck="false"
            placeholder="粘贴 API key 或短期 token"
            required
          />
          <span class="field-hint">token 默认只保存在内存；不会写入 URL 或 localStorage。</span>
        </label>

        <label class="checkbox">
          <input v-model="remember" type="checkbox" />
          <span>记住到本标签页（sessionStorage；关闭标签页即清除）</span>
        </label>

        <ErrorState :error="error" retry-label="重试连接" @retry="submit" />

        <button class="btn btn-primary btn-block" data-testid="connect-submit" type="submit" :disabled="busy">
          {{ busy ? "正在验证…" : "连接" }}
        </button>
      </form>

      <footer class="connect-foot">
        <p class="meta">
          需要 <code>sessions:read</code> 起步；审批/升级/事件分别需要
          <code>approvals:read</code>、<code>supervision:read</code>、<code>events:read</code>。
        </p>
        <p class="meta">同源反代部署说明见 <code>webui/deploy/nginx.conf</code> 与 <code>webui/DELIVERY.md</code>。</p>
      </footer>
    </div>
  </div>
</template>
