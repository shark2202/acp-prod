<script setup lang="ts">
import { computed } from "vue";
import { useRouter } from "vue-router";
import { relativeTime } from "../lib/format";
import { useAuthStore } from "../stores/auth";
import { useConnectionStore } from "../stores/connection";
import { useUiStore } from "../stores/ui";

const auth = useAuthStore();
const connection = useConnectionStore();
const ui = useUiStore();
const router = useRouter();
const appVersion = __APP_VERSION__;
const isProd = import.meta.env.PROD;

const scopes = computed(() => auth.scopes.join(", ") || "—");

function logout(): void {
  auth.logout();
  void router.push("/connect");
}
</script>

<template>
  <div class="page">
    <header class="page-head">
      <div>
        <h2>设置</h2>
        <p class="meta">连接、身份与本地偏好；token 与 secret 不在此处显示。</p>
      </div>
      <button class="btn btn-danger" type="button" @click="logout">退出连接</button>
    </header>

    <section class="panel">
      <h3>连接</h3>
      <dl class="meta-grid">
        <div><dt>Base URL</dt><dd class="mono">{{ auth.baseUrl }}</dd></div>
        <div><dt>workspace</dt><dd class="mono">{{ auth.workspace || "—" }}</dd></div>
        <div><dt>environment</dt><dd class="mono">{{ auth.environment || "—" }}</dd></div>
        <div><dt>kind</dt><dd>{{ auth.principal?.kind || "—" }}</dd></div>
        <div><dt>实时状态</dt><dd>{{ connection.statusText() }} <span v-if="connection.detail" class="meta">· {{ connection.detail }}</span></dd></div>
        <div><dt>最后事件</dt><dd>{{ connection.lastEventAt ? relativeTime(connection.lastEventAt) : "—" }}</dd></div>
        <div><dt>重连次数</dt><dd>{{ connection.reconnects }}</dd></div>
        <div><dt>事件游标</dt><dd class="mono">{{ connection.state === "open" ? "已连接" : "—" }}</dd></div>
      </dl>
      <p class="meta">scopes: <code>{{ scopes }}</code></p>
      <div class="actions">
        <button class="btn" type="button" @click="connection.restart()">重连实时流</button>
        <button class="btn" type="button" @click="auth.clearError()">清除错误提示</button>
      </div>
    </section>

    <section class="panel">
      <h3>本地偏好</h3>
      <label class="field">
        <span class="field-label">主题</span>
        <select :value="ui.theme" @change="ui.setTheme(($event.target as HTMLSelectElement).value as 'light' | 'dark' | 'system')">
          <option value="system">跟随系统</option>
          <option value="light">浅色</option>
          <option value="dark">深色</option>
        </select>
      </label>
      <p class="meta">
        token 存储：
        <strong>{{ auth.remember ? "sessionStorage（本标签页）" : "仅内存" }}</strong>。
        关闭标签页即清除 sessionStorage；不会写入 localStorage。
      </p>
    </section>

    <section class="panel">
      <h3>范围与限制</h3>
      <ul class="plain-list">
        <li>v1.0 交付 P0：连接、会话、回合、实时、审批、升级、Agent 只读、事件检查器、设置。</li>
        <li>v1.1（P1）未交付：Trigger、Webhook、订阅、Sender/Channel、配置 apply、审计/用量。</li>
        <li>流式对话依赖运行时补 G-01；transcript 依赖 G-02；浏览器 WS 不使用（G-03）。</li>
        <li>部署必须同源反代（G-13）；参考 <code>deploy/nginx.conf</code>。</li>
      </ul>
    </section>

    <section class="panel">
      <h3>关于</h3>
      <dl class="meta-grid">
        <div><dt>版本</dt><dd>v{{ appVersion }}</dd></div>
        <div><dt>构建</dt><dd>{{ isProd ? "production" : "development" }}</dd></div>
        <div><dt>设计链检查</dt><dd class="mono">uv run --no-project webui/tools/check_design.py</dd></div>
        <div><dt>验收</dt><dd class="mono">npm run acceptance</dd></div>
      </dl>
      <p class="meta">参考客户端基于 formulahendry/acp-ui 的交互与 Web 架构（MIT）；传输、会话与权限按 ACP Prod 重写。</p>
    </section>
  </div>
</template>
