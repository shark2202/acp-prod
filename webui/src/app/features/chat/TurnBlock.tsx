import type { ActionEvent } from "@openuidev/react-lang";
import { AssistantMessage } from "./AssistantMessage";
import { useI18nValue } from "../../Providers";
import { stripOpenUIPrompt } from "../../../openui/prompt";
import { usageCost, usageText } from "../../../core/format";
import type { TurnView } from "../../../core/types";

export function TurnBlock({
  turn,
  onAction,
  toolProvider,
}: {
  turn: TurnView;
  onAction: (event: ActionEvent) => void;
  toolProvider: Record<string, (args: unknown) => Promise<unknown>>;
}) {
  const { t, formatDate } = useI18nValue();
  const running = turn.status === "running" || turn.status === "queued" || turn.status === "sending";
  const userText = stripOpenUIPrompt(turn.inputText);

  return (
    <article className="acp-turn" data-status={turn.status}>
      <div className="acp-turn-user">
        <p>{userText}</p>
        {turn.queuedAt ? <time className="acp-meta">{formatDate(turn.queuedAt)}</time> : null}
      </div>
      <div className="acp-turn-assistant">
        {running && !turn.output ? <p className="acp-meta">{t("turn.running")}</p> : null}
        {turn.output ? (
          <AssistantMessage
            output={turn.output}
            onAction={onAction}
            toolProvider={toolProvider}
            isStreaming={running}
          />
        ) : null}
        {!running && !turn.output && !turn.error ? <p className="acp-meta">{t("turn.emptyOutput")}</p> : null}
        {turn.error ? (
          <p className="acp-error" role="alert">
            {typeof turn.error === "string" ? turn.error : turn.error.message || turn.error.code}
          </p>
        ) : null}
        {turn.thinking ? (
          <details>
            <summary>{t("turn.thinking")}</summary>
            <pre>{turn.thinking}</pre>
          </details>
        ) : null}
        {turn.tools.length > 0 ? (
          <ul className="acp-turn-tools">
            {turn.tools.map((tool) => (
              <li key={tool.id}>
                <strong>{tool.title}</strong>
                <span className="acp-meta">{tool.kind} · {tool.status}</span>
              </li>
            ))}
          </ul>
        ) : null}
        {turn.plan.length > 0 ? (
          <ol className="acp-turn-plan">
            {turn.plan.map((step, index) => (
              <li key={`${step.text}-${index}`}>{step.text}</li>
            ))}
          </ol>
        ) : null}
        <div className="acp-turn-meta">
          <span>{t(`status.${turn.status}`)}</span>
          {turn.usage ? <span data-testid="turn-usage">{usageText(turn.usage, t)}</span> : null}
          {turn.usage ? <span data-testid="turn-cost">{usageCost(turn.usage, t)}</span> : null}
          {turn.stopReason ? <span>{turn.stopReason}</span> : null}
          {turn.source ? <span>{turn.source}</span> : null}
        </div>
      </div>
    </article>
  );
}
