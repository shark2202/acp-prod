<script setup lang="ts">
import { computed } from "vue";
import type { TurnView } from "../types";
import { formatInt, formatUtc, relativeTime, usageText } from "../lib/format";
import MarkdownView from "./MarkdownView.vue";
import StatusChip from "./StatusChip.vue";
import ToolCallCard from "./ToolCallCard.vue";

const props = defineProps<{ turn: TurnView }>();
const terminal = computed(
  () => props.turn.status === "succeeded" || props.turn.status === "failed" || props.turn.status === "cancelled",
);
const errorText = computed(() => {
  const error = props.turn.error;
  if (!error) return "";
  if (typeof error === "string") return error;
  return [error.code, error.message].filter(Boolean).join(" · ");
});
const hasBody = computed(
  () => !!props.turn.output || !!props.turn.thinking || props.turn.tools.length > 0 || props.turn.plan.length > 0,
);
</script>

<template>
  <article class="turn" :data-status="turn.status">
    <header class="turn-head">
      <div class="turn-title">
        <StatusChip :status="turn.status" />
        <code class="mono small">{{ turn.id }}</code>
        <span v-if="turn.source" class="meta">via {{ turn.source }}</span>
      </div>
      <time class="meta" :title="formatUtc(turn.queuedAt || turn.startedAt)">
        {{ relativeTime(turn.endedAt || turn.startedAt || turn.queuedAt) }}
      </time>
    </header>

    <section class="turn-input">
      <div class="turn-label">你</div>
      <p v-if="turn.inputText" class="turn-input-text">{{ turn.inputText }}</p>
      <p v-else class="meta">（无输入文本）</p>
    </section>

    <section class="turn-output">
      <div class="turn-label">助手</div>
      <MarkdownView v-if="turn.output" :source="turn.output" />
      <p v-else-if="turn.status === 'sending'" class="meta">发送中…</p>
      <p v-else-if="!terminal" class="meta">等待回合输出…</p>

      <details v-if="turn.thinking" class="thinking">
        <summary>思考过程</summary>
        <MarkdownView :source="turn.thinking" />
      </details>

      <div v-if="turn.tools.length" class="tool-list">
        <ToolCallCard v-for="tool in turn.tools" :key="tool.id" :tool="tool" />
      </div>

      <ol v-if="turn.plan.length" class="plan">
        <li v-for="(step, index) in turn.plan" :key="index">
          <span class="plan-status">{{ step.status ?? "•" }}</span> {{ step.text }}
        </li>
      </ol>

      <p v-if="turn.degraded || (terminal && !hasBody)" class="degraded-note" role="note">
        当前运行时未提供流式内容（G-01/G-02）。这里只显示真实的回合生命周期与可用摘要，不生成占位文本。
      </p>
    </section>

    <footer class="turn-foot">
      <span v-if="turn.stopReason" class="meta">stop_reason: <code>{{ turn.stopReason }}</code></span>
      <span v-if="turn.usage" class="meta">
        tokens {{ usageText(turn.usage) }}<template v-if="turn.usage.cost_usd !== undefined">
          · ${{ Number(turn.usage.cost_usd).toFixed(2) }}</template>
      </span>
      <span v-if="errorText" class="turn-error">错误：{{ errorText }}</span>
      <span v-if="turn.queuedAt" class="meta" :title="formatUtc(turn.queuedAt)">
        入队 {{ relativeTime(turn.queuedAt) }}
      </span>
      <span v-if="turn.usage?.active_minutes" class="meta">
        活跃 {{ formatInt(turn.usage.active_minutes) }} 分钟
      </span>
    </footer>
  </article>
</template>
