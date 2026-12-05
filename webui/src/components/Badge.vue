<script setup lang="ts">
defineProps<{ count: number; label: string; tone?: "warning" | "danger" | "info" }>();
</script>

<template>
  <span v-if="count > 0" class="badge" :data-tone="tone ?? 'warning'" :aria-label="`${label} ${count}`">
    {{ count > 99 ? "99+" : count }}
  </span>
</template>
