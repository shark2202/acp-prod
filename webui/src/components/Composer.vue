<script setup lang="ts">
import { computed, ref } from "vue";
import { errorSummary } from "../lib/errors";

const props = defineProps<{
  onSend?: (text: string) => Promise<void>;
  onCancel?: () => void;
  disabled?: boolean;
  cancelable?: boolean;
  placeholder?: string;
}>();
const draft = ref("");
const busy = ref(false);
const composing = ref(false);
const error = ref("");
const maxLength = 20_000;
const nearLimit = computed(() => draft.value.length > maxLength * 0.8);

async function submit(): Promise<void> {
  if (busy.value || props.disabled) return;
  const text = draft.value.trim();
  if (!text) return;
  error.value = "";
  busy.value = true;
  try {
    await props.onSend?.(text);
    draft.value = "";
  } catch (err) {
    error.value = errorSummary(err);
  } finally {
    busy.value = false;
  }
}

function onKeydown(event: KeyboardEvent): void {
  if (event.key !== "Enter") return;
  if (composing.value || event.isComposing) return;
  if (event.shiftKey) return;
  event.preventDefault();
  void submit();
}

function onCompositionStart(): void {
  composing.value = true;
}
function onCompositionEnd(): void {
  composing.value = false;
}
</script>

<template>
  <div class="composer">
    <textarea
      v-model="draft"
      data-testid="composer"
      :maxlength="maxLength"
      :placeholder="placeholder ?? '输入消息…'"
      :disabled="disabled || busy"
      rows="3"
      aria-label="回合输入"
      @keydown="onKeydown"
      @compositionstart="onCompositionStart"
      @compositionend="onCompositionEnd"
    />
    <div class="composer-foot">
      <div class="composer-hints">
        <span class="meta">Enter 发送 · Shift+Enter 换行</span>
        <span v-if="nearLimit" class="meta">{{ draft.length }}/{{ maxLength }}</span>
      </div>
      <div class="composer-actions">
        <button
          v-if="cancelable && onCancel"
          class="btn"
          data-testid="cancel-turn"
          type="button"
          :disabled="disabled"
          @click="onCancel"
        >
          取消当前回合
        </button>
        <button class="btn btn-primary" data-testid="send" type="button" :disabled="disabled || busy || !draft.trim()" @click="submit">
          {{ busy ? "发送中…" : "发送" }}
        </button>
      </div>
    </div>
    <p v-if="error" class="inline-error" role="alert">{{ error }}</p>
  </div>
</template>
