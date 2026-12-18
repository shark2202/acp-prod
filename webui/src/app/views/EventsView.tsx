import { useState } from "react";
import { useI18nValue } from "../Providers";
import { redactEvent } from "../features/events/redact";
import { useEventsStore } from "../../state/events";
import { useUiStore } from "../../state/ui";

export function EventsView() {
  const { t, formatDate } = useI18nValue();
  const events = useEventsStore();
  const ui = useUiStore();
  const [filter, setFilter] = useState("");
  const [frozen, setFrozen] = useState<typeof events.buffer | null>(null);

  const items = (frozen ?? events.buffer).filter((event) =>
    event.type.toLowerCase().includes(filter.toLowerCase()),
  );

  const deadLetters = events.deadLetters.map((letter) => {
    const raw = (letter.raw ?? {}) as { id?: string; event?: string; data?: string };
    let data: unknown = "[unparseable data]";
    if (typeof raw.data === "string") {
      try {
        data = redactEvent(JSON.parse(raw.data));
      } catch {
        data = "[unparseable data]";
      }
    }
    return { at: letter.at, frame: { id: raw.id, event: raw.event, data } };
  });

  function togglePause() {
    if (events.paused) {
      setFrozen(null);
    } else {
      setFrozen(events.buffer);
    }
    events.togglePause();
  }

  return (
    <section className="acp-page">
      <header className="acp-page-head">
        <h1>{t("events.title")}</h1>
        <div className="acp-page-actions">
          <button className="acp-button" type="button" onClick={togglePause}>
            {events.paused ? t("events.resume") : t("events.pause")}
          </button>
          <button className="acp-button" type="button" onClick={() => { setFrozen(null); events.clearBuffer(); }}>{t("events.clear")}</button>
        </div>
      </header>
      {events.lastResync ? (
        <div className="acp-error" role="status" data-testid="resync-notice">
          {t("events.resyncGap")}: {events.lastResync.reason}
          {` (last_seq ${events.lastResync.lastSeq ?? "—"}, ${formatDate(events.lastResync.at)})`}
        </div>
      ) : null}
      <input
        className="acp-session-search"
        aria-label={t("events.filter")}
        placeholder={t("events.filter")}
        value={filter}
        onChange={(event) => setFilter(event.target.value)}
      />
      <p className="acp-meta">
        cursor {events.cursor} · dedup {events.dedupDropped} · dropped {events.bufferDropped} · unknown {events.unknownCount}
      </p>
      <ul className="acp-inspector-list">
        {items.slice(0, 200).map((event) => (
          <li key={event.id}>
            <strong>{event.type}</strong>
            <span className="acp-mono">#{event.seq} · {formatDate(event.occurred_at)}</span>
            <pre>{JSON.stringify(redactEvent(event.data), null, 2)}</pre>
            <button
              className="acp-button"
              type="button"
              onClick={() => void navigator.clipboard.writeText(JSON.stringify(redactEvent(event), null, 2)).then(() => ui.toast(t("common.copy"), "success"))}
            >
              {t("common.copy")}
            </button>
          </li>
        ))}
      </ul>
      {deadLetters.length > 0 ? (
        <>
          <h2>{t("events.deadLetters")}</h2>
          <pre>{JSON.stringify(deadLetters, null, 2)}</pre>
        </>
      ) : null}
      <h2>{t("events.httpLog")}</h2>
      <ul className="acp-inspector-list">
        {events.httpLog.map((entry) => (
          <li key={entry.id}>
            <span className="acp-mono">{entry.method} {entry.path} → {entry.status} · {entry.durationMs}ms</span>
          </li>
        ))}
      </ul>
    </section>
  );
}
