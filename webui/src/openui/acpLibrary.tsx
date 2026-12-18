import { Button, Card } from "@openuidev/react-ui";
import { createLibrary, defineAction, defineComponent } from "@openuidev/react-lang";
import { useState } from "react";
import { z } from "zod/v4";
import { useAcpUi } from "./acpContext";
import { useI18nText } from "../i18n/context";

const approvalProps = z.object({
  approvalId: z.string(),
  kind: z.string(),
  tool: z.string().optional(),
  summary: z.string().optional(),
  risk: z.enum(["low", "medium", "high"]).optional(),
  expiresAt: z.string().optional(),
});

export function ApprovalCardView({ props }: { props: z.infer<typeof approvalProps> }) {
  const acp = useAcpUi();
  const { t, formatDate } = useI18nText();
  const [busy, setBusy] = useState<"approve" | "deny" | null>(null);
  async function decide(decision: "approve" | "deny") {
    setBusy(decision);
    try {
      await acp.decideApproval(props.approvalId, decision);
    } catch (error) {
      acp.toast(error instanceof Error ? error.message : "Decision failed", "danger");
    } finally {
      setBusy(null);
    }
  }
  return (
    <Card>
      <div className="acp-genui-card">
        <div>
          <strong>{props.tool ?? props.kind}</strong>
          <span className="acp-genui-meta">{props.kind}</span>
        </div>
        {props.summary ? <p>{props.summary}</p> : null}
        {props.risk ? <span className="acp-genui-tag">{t("approval.risk")}: {props.risk}</span> : null}
        {props.expiresAt ? <span className="acp-genui-meta">{t("approval.expires")}: {formatDate(props.expiresAt)}</span> : null}
        <div className="acp-genui-actions">
          <Button size="small" onClick={() => void decide("approve")} disabled={busy !== null}>
            {t("approval.approve")}
          </Button>
          <Button size="small" variant="secondary" onClick={() => void decide("deny")} disabled={busy !== null}>
            {t("approval.deny")}
          </Button>
        </div>
      </div>
    </Card>
  );
}

const escalationProps = z.object({
  escalationId: z.string(),
  kind: z.string(),
  status: z.string(),
  question: z.string().optional(),
  reason: z.string().optional(),
});

export function EscalationCardView({ props }: { props: z.infer<typeof escalationProps> }) {
  const acp = useAcpUi();
  const { t } = useI18nText();
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  async function reply() {
    if (!text.trim()) return;
    setBusy(true);
    try {
      await acp.replyEscalation(props.escalationId, text.trim());
      setText("");
    } catch (error) {
      acp.toast(error instanceof Error ? error.message : "Reply failed", "danger");
    } finally {
      setBusy(false);
    }
  }
  return (
    <Card>
      <div className="acp-genui-card">
        <div>
          <strong>{props.kind}</strong>
          <span className="acp-genui-meta">{props.status}</span>
        </div>
        {props.question ? <p>{props.question}</p> : null}
        {props.reason ? <p className="acp-genui-meta">{props.reason}</p> : null}
        <textarea
          value={text}
          onChange={(event) => setText(event.target.value)}
          placeholder={t("escalation.replyPlaceholder")}
          aria-label={t("escalation.reply")}
          rows={3}
        />
        <div className="acp-genui-actions">
          <Button size="small" onClick={() => void reply()} disabled={busy || !text.trim()}>
            {t("escalation.reply")}
          </Button>
          <Button size="small" variant="secondary" onClick={() => acp.openInspector("escalations")}>
            {t("common.open")}
          </Button>
        </div>
      </div>
    </Card>
  );
}

const sessionProps = z.object({
  sessionId: z.string(),
  name: z.string().optional(),
  status: z.string(),
  waitReason: z.string().optional(),
  agent: z.string().optional(),
});

export function SessionStatusView({ props }: { props: z.infer<typeof sessionProps> }) {
  const acp = useAcpUi();
  const { t } = useI18nText();
  return (
    <Card>
      <div className="acp-genui-card">
        <div>
          <strong>{props.name ?? props.sessionId}</strong>
          <span className="acp-genui-meta">{props.status}</span>
        </div>
        {props.agent ? <span className="acp-genui-meta">{props.agent}</span> : null}
        {props.waitReason ? <span className="acp-genui-tag">{props.waitReason}</span> : null}
        <div className="acp-genui-actions">
          <Button size="small" onClick={() => acp.openSession(props.sessionId)}>
            {t("session.open")}
          </Button>
        </div>
      </div>
    </Card>
  );
}

const usageProps = z.object({
  inputTokens: z.number().optional(),
  outputTokens: z.number().optional(),
  costUsd: z.number().optional(),
  activeMinutes: z.number().optional(),
});

export function TurnUsageView({ props }: { props: z.infer<typeof usageProps> }) {
  const { t } = useI18nText();
  return (
    <Card>
      <div className="acp-genui-card acp-genui-grid">
        <span>{t("usage.input")}: {props.inputTokens ?? t("common.unknown")}</span>
        <span>{t("usage.output")}: {props.outputTokens ?? t("common.unknown")}</span>
        <span>{t("usage.cost")}: {props.costUsd === undefined ? t("common.unknown") : `$${props.costUsd.toFixed(2)}`}</span>
        <span>{t("usage.minutes")}: {props.activeMinutes ?? t("common.unknown")}</span>
      </div>
    </Card>
  );
}

const toolProps = z.object({
  title: z.string(),
  kind: z.string(),
  status: z.string(),
  inputSummary: z.string().optional(),
  outputSummary: z.string().optional(),
});

export function ToolCallView({ props }: { props: z.infer<typeof toolProps> }) {
  return (
    <Card>
      <div className="acp-genui-card">
        <div>
          <strong>{props.title}</strong>
          <span className="acp-genui-meta">{props.kind} · {props.status}</span>
        </div>
        {props.inputSummary ? <p className="acp-genui-meta">{props.inputSummary}</p> : null}
        {props.outputSummary ? <p className="acp-genui-meta">{props.outputSummary}</p> : null}
      </div>
    </Card>
  );
}

const planProps = z.object({
  steps: z.array(z.object({ text: z.string(), status: z.string().optional() })),
});

export function PlanStepsView({ props }: { props: z.infer<typeof planProps> }) {
  return (
    <Card>
      <ol className="acp-genui-plan">
        {props.steps.map((step, index) => (
          <li key={`${step.text}-${index}`}>
            <span>{step.text}</span>
            {step.status ? <span className="acp-genui-meta">{step.status}</span> : null}
          </li>
        ))}
      </ol>
    </Card>
  );
}

const eventProps = z.object({
  events: z.array(z.object({ type: z.string(), at: z.string(), seq: z.number().optional() })),
});

export function EventListView({ props }: { props: z.infer<typeof eventProps> }) {
  return (
    <Card>
      <ul className="acp-genui-events">
        {props.events.map((event, index) => (
          <li key={`${event.type}-${event.at}-${index}`}>
            <span>{event.type}</span>
            <span className="acp-genui-meta">{event.at}</span>
          </li>
        ))}
      </ul>
    </Card>
  );
}

const ApprovalCard = defineComponent({
  name: "ApprovalCard",
  description: "ACP approval with approve and deny controls. Use only supplied identifiers.",
  props: approvalProps,
  component: ApprovalCardView,
});

const EscalationCard = defineComponent({
  name: "EscalationCard",
  description: "ACP escalation with a reply box. Use only supplied identifiers.",
  props: escalationProps,
  component: EscalationCardView,
});

const SessionStatus = defineComponent({
  name: "SessionStatus",
  description: "ACP session status card with an open action.",
  props: sessionProps,
  component: SessionStatusView,
});

const TurnUsage = defineComponent({
  name: "TurnUsage",
  description: "Token, cost, and active-minute usage.",
  props: usageProps,
  component: TurnUsageView,
});

const ToolCallCard = defineComponent({
  name: "ToolCallCard",
  description: "Read-only tool call summary.",
  props: toolProps,
  component: ToolCallView,
});

const PlanSteps = defineComponent({
  name: "PlanSteps",
  description: "Read-only plan steps.",
  props: planProps,
  component: PlanStepsView,
});

const EventList = defineComponent({
  name: "EventList",
  description: "Read-only compact event list.",
  props: eventProps,
  component: EventListView,
});

export const OpenSession = defineAction({
  name: "OpenSession",
  description: "Open an ACP session",
  params: z.object({ sessionId: z.string() }),
});

export const OpenInspector = defineAction({
  name: "OpenInspector",
  description: "Open an inspector tab",
  params: z.object({ tab: z.enum(["details", "approvals", "escalations", "events", "usage"]) }),
});

export const CopyText = defineAction({
  name: "CopyText",
  description: "Copy text to the clipboard",
  params: z.object({ text: z.string() }),
});

import { openuiChatLibrary } from "@openuidev/react-ui/genui-lib";

export const acpLibrary = openuiChatLibrary.extend({
  components: {
    add: [
      { component: ApprovalCard, slots: ["Card"] },
      { component: EscalationCard, slots: ["Card"] },
      { component: SessionStatus, slots: ["Card"] },
      { component: TurnUsage, slots: ["Card"] },
      { component: ToolCallCard, slots: ["Card"] },
      { component: PlanSteps, slots: ["Card"] },
      { component: EventList, slots: ["Card"] },
    ],
  },
  actions: {
    add: [OpenSession, OpenInspector, CopyText],
  },
});
