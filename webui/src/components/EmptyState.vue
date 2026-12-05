<script setup lang="ts">
defineProps<{ title: string; detail?: string }>();
</script>

<template>
  <div class="empty-state">
    <div class="empty-icon" aria-hidden="true">○</div>
    <h3>{{ title }}</h3>
    <p v-if="detail">{{ detail }}</p>
    <slot />
  </div>
</template>
