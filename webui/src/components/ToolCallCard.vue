<script setup lang="ts">
import { computed, ref } from "vue";
import type { TurnTool } from "../types";
import StatusChip from "./StatusChip.vue";

const props = defineProps<{ tool: TurnTool }>();
const open = ref(false);
const icon = computed(() => {
  switch (props.tool.kind) {
    case "read":
      return "📖";
    case "edit":
      return "✏️";
    case "delete":
      return "🗑️";
    case "move":
      return "📦";
    case "search":
      return "🔍";
    case "execute":
      return "▶️";
    case "think":
      return "💭";
    case "fetch":
      return "🌐";
    default:
      return "🔧";
  }
});
</script>

<template>
  <div class="tool-card">
    <button class="tool-head" type="button" :aria-expanded="open" @click="open = !open">
      <span class="tool-icon" aria-hidden="true">{{ icon }}</span>
      <span class="tool-title">{{ tool.title }}</span>
      <span class="tool-kind">{{ tool.kind }}</span>
      <StatusChip :status="tool.status" />
      <span class="tool-chevron" aria-hidden="true">{{ open ? "▾" : "▸" }}</span>
    </button>
    <div v-if="open" class="tool-body">
      <p v-if="tool.inputSummary" class="tool-summary"><strong>输入</strong> {{ tool.inputSummary }}</p>
      <p v-if="tool.outputSummary" class="tool-summary"><strong>输出</strong> {{ tool.outputSummary }}</p>
      <pre v-if="tool.raw">{{ JSON.stringify(tool.raw, null, 2) }}</pre>
    </div>
  </div>
</template>
