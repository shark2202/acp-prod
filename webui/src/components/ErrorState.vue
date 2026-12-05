<script setup lang="ts">
import type { FriendlyError } from "../lib/errors";

defineProps<{ error: FriendlyError | null; retryLabel?: string }>();
defineEmits<{ retry: [] }>();
</script>

<template>
  <div v-if="error" class="error-state" role="alert">
    <div class="error-icon" aria-hidden="true">!</div>
    <div>
      <h3>{{ error.title }}</h3>
      <p v-if="error.detail">{{ error.detail }}</p>
      <p class="meta">
        <span v-if="error.code">code: {{ error.code }}</span>
        <span v-if="error.requestId"> · request_id: {{ error.requestId }}</span>
        <span v-if="error.retryAfter"> · {{ error.retryAfter }}s 后重试</span>
      </p>
      <button class="btn" type="button" @click="$emit('retry')">{{ retryLabel ?? "重试" }}</button>
    </div>
  </div>
</template>
