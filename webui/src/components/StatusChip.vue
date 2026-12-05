<script setup lang="ts">
import { computed } from "vue";
import { statusLabel } from "../lib/format";

const props = defineProps<{ status?: string; label?: string }>();
const info = computed(() => statusLabel(props.status));
</script>

<template>
  <span class="chip" :data-tone="info.tone">
    <span class="chip-dot" aria-hidden="true" />
    {{ label ?? info.label }}
  </span>
</template>
