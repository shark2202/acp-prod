import type { ActionEvent } from "@openuidev/react-lang";
import { z } from "zod/v4";
import type { ApiClient } from "../core/api";
import type { AcpUiActions } from "./acpContext";

const decideSchema = z.object({
  approvalId: z.string().min(1),
  decision: z.enum(["approve", "deny"]),
});

const replySchema = z.object({
  escalationId: z.string().min(1),
  text: z.string().min(1).max(32000),
});

const sessionSchema = z.object({
  sessionId: z.string().min(1),
});

export type ToolProvider = Record<string, (args: unknown) => Promise<unknown>>;

export function createToolProvider(client: () => ApiClient, can: (scope: string) => boolean): ToolProvider {
  return {
    approval_decide: async (args) => {
      const parsed = decideSchema.safeParse(args);
      if (!parsed.success) throw new Error("Invalid approval_decide arguments");
      if (!can("approvals:write")) throw new Error("Missing approvals:write scope");
      return client().decideApproval(parsed.data.approvalId, parsed.data.decision);
    },
    escalation_reply: async (args) => {
      const parsed = replySchema.safeParse(args);
      if (!parsed.success) throw new Error("Invalid escalation_reply arguments");
      if (!can("supervision:write")) throw new Error("Missing supervision:write scope");
      return client().replyEscalation(parsed.data.escalationId, parsed.data.text);
    },
    session_suspend: async (args) => {
      const parsed = sessionSchema.safeParse(args);
      if (!parsed.success) throw new Error("Invalid session_suspend arguments");
      if (!can("sessions:write")) throw new Error("Missing sessions:write scope");
      return client().suspendSession(parsed.data.sessionId);
    },
    session_resume: async (args) => {
      const parsed = sessionSchema.safeParse(args);
      if (!parsed.success) throw new Error("Invalid session_resume arguments");
      if (!can("sessions:write")) throw new Error("Missing sessions:write scope");
      return client().resumeSession(parsed.data.sessionId);
    },
  };
}

export async function handleGeneratedAction(event: ActionEvent, acp: AcpUiActions): Promise<void> {
  switch (event.type) {
    case "continue_conversation":
      acp.sendMessage(event.humanFriendlyMessage);
      return;
    case "OpenSession": {
      const parsed = sessionSchema.safeParse(event.params);
      if (parsed.success) acp.openSession(parsed.data.sessionId);
      else acp.toast("Invalid session action", "danger");
      return;
    }
    case "OpenInspector": {
      const parsed = z
        .object({ tab: z.enum(["details", "approvals", "escalations", "events", "usage"]) })
        .safeParse(event.params);
      if (parsed.success) acp.openInspector(parsed.data.tab);
      else acp.toast("Invalid inspector action", "danger");
      return;
    }
    case "CopyText": {
      const parsed = z.object({ text: z.string() }).safeParse(event.params);
      if (parsed.success) await navigator.clipboard.writeText(parsed.data.text);
      else acp.toast("Invalid copy action", "danger");
      return;
    }
    case "open_url": {
      const parsed = z.object({ url: z.string().url() }).safeParse(event.params);
      if (parsed.success && /^https?:\/\//.test(parsed.data.url)) {
        window.open(parsed.data.url, "_blank", "noopener,noreferrer");
      } else {
        acp.toast("Blocked URL", "danger");
      }
      return;
    }
    default:
      acp.toast(`Unsupported action: ${event.type}`, "warning");
  }
}
