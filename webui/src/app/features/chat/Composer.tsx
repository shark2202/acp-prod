import { useMemo, useRef, useState } from "react";
import { useI18nValue } from "../../Providers";
import { isApiError } from "../../../core/api";
import { newId } from "../../../core/id";
import { acpLibrary } from "../../../openui/acpLibrary";
import {
  buildOpenUIInstructions,
  buildOpenUIReminder,
  markFullPromptInjected,
  openUIStateKey,
  shouldInjectFullPrompt,
  wrapOpenUIPrompt,
} from "../../../openui/prompt";
import { useUiStore } from "../../../state/ui";

const LIMIT = 32000;

function loadGenerative(sessionId: string): boolean {
  try {
    return localStorage.getItem(openUIStateKey(sessionId)) !== "off";
  } catch {
    return true;
  }
}

export function Composer({
  sessionId,
  disabled,
  running,
  onSend,
  onCancel,
}: {
  sessionId: string;
  disabled: boolean;
  running: boolean;
  onSend: (text: string, generative: boolean, idempotencyKey: string) => Promise<void> | void;
  onCancel: () => void;
}) {
  const { t, locale } = useI18nValue();
  const ui = useUiStore();
  const [text, setText] = useState("");
  const [generative, setGenerative] = useState(() => loadGenerative(sessionId));
  const [sending, setSending] = useState(false);
  const idemRef = useRef<{ key: string; text: string } | null>(null);
  const fullPrompt = useMemo(() => buildOpenUIInstructions(acpLibrary, locale), [locale]);

  function toggleGenerative(next: boolean) {
    setGenerative(next);
    try {
      localStorage.setItem(openUIStateKey(sessionId), next ? "on" : "off");
    } catch {
      return;
    }
  }

  function payloadFor(value: string): { payload: string; full: boolean } {
    if (!generative) return { payload: value, full: false };
    if (shouldInjectFullPrompt(sessionId)) {
      return { payload: wrapOpenUIPrompt(fullPrompt, value), full: true };
    }
    return { payload: wrapOpenUIPrompt(buildOpenUIReminder(locale), value), full: false };
  }

  async function submit() {
    const value = text.trim();
    if (!value || disabled || sending) return;
    setSending(true);
    const built = payloadFor(value);
    const payload = built.payload;
    const idempotencyKey =
      idemRef.current && idemRef.current.text === payload ? idemRef.current.key : newId("idem");
    idemRef.current = { key: idempotencyKey, text: payload };
    try {
      await onSend(payload, generative, idempotencyKey);
      if (built.full) markFullPromptInjected(sessionId);
      idemRef.current = null;
      setText("");
    } catch (error) {
      if (isApiError(error) && error.code === "queue_full") {
        ui.toast(t("turn.queueFull", { seconds: error.problem.retry_after ?? 0 }), "danger");
      } else {
        ui.toast(error instanceof Error ? error.message : String(error), "danger");
      }
    } finally {
      setSending(false);
    }
  }

  function onKeyDown(event: React.KeyboardEvent<HTMLTextAreaElement>) {
    if (event.nativeEvent.isComposing) return;
    if (event.key === "Enter" && !event.shiftKey) {
      event.preventDefault();
      void submit();
      return;
    }
    if (event.key === "Enter" && event.shiftKey) {
      event.preventDefault();
      const start = event.currentTarget.selectionStart ?? text.length;
      const end = event.currentTarget.selectionEnd ?? start;
      const next = `${text.slice(0, start)}\n${text.slice(end)}`.slice(0, LIMIT);
      setText(next);
    }
  }

  return (
    <div className="acp-composer">
      <textarea
        value={text}
        onChange={(event) => setText(event.target.value.slice(0, LIMIT))}
        onKeyDown={onKeyDown}
        placeholder={t("turn.send")}
        aria-label={t("turn.send")}
        rows={3}
        disabled={disabled}
      />
      <div className="acp-composer-bar">
        <label className="acp-check">
          <input type="checkbox" checked={generative} onChange={(event) => toggleGenerative(event.target.checked)} />
          <span>{t("turn.generative")}</span>
        </label>
        <span className="acp-meta">{t("turn.generativeHint")}</span>
        <span className="acp-meta">{text.length}/{LIMIT}</span>
        {running ? (
          <button className="acp-button" type="button" onClick={onCancel}>{t("turn.cancel")}</button>
        ) : (
          <button className="acp-button primary" type="button" onClick={() => void submit()} disabled={disabled || sending || !text.trim()}>
            {t("turn.send")}
          </button>
        )}
      </div>
    </div>
  );
}
