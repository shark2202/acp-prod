<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from "vue";

const props = defineProps<{
  open: boolean;
  title: string;
  message?: string;
  confirmText?: string;
  cancelText?: string;
  tone?: "default" | "danger";
}>();
const emit = defineEmits<{ confirm: []; cancel: [] }>();
const dialog = ref<HTMLDialogElement | null>(null);

watch(
  () => props.open,
  (open) => {
    const element = dialog.value;
    if (!element) return;
    if (open && !element.open) element.showModal();
    if (!open && element.open) element.close();
  },
);

function cancel(): void {
  emit("cancel");
}

onBeforeUnmount(() => dialog.value?.close());
</script>

<template>
  <dialog ref="dialog" class="confirm-dialog" @cancel.prevent="cancel">
    <form method="dialog" @submit.prevent>
      <h2>{{ title }}</h2>
      <p v-if="message">{{ message }}</p>
      <slot />
      <div class="dialog-actions">
        <button class="btn" type="button" @click="cancel">{{ cancelText ?? "取消" }}</button>
        <button
          class="btn"
          :class="tone === 'danger' ? 'btn-danger' : 'btn-primary'"
          type="button"
          @click="emit('confirm')"
        >
          {{ confirmText ?? "确认" }}
        </button>
      </div>
    </form>
  </dialog>
</template>
