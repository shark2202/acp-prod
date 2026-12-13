import type { Library } from "@openuidev/react-lang";
import type { Locale } from "../i18n";

export const OPENUI_START = "⟦acp:openui⟧";
export const OPENUI_END = "⟦/acp:openui⟧";

const FULL_PROMPT_PREFIX = "acpweb.openui.full.";

export function openUIStateKey(sessionId: string): string {
  return `acpweb.openui.${sessionId}`;
}

export function shouldInjectFullPrompt(sessionId: string): boolean {
  try {
    return localStorage.getItem(FULL_PROMPT_PREFIX + sessionId) !== "1";
  } catch {
    return true;
  }
}

export function markFullPromptInjected(sessionId: string): void {
  try {
    localStorage.setItem(FULL_PROMPT_PREFIX + sessionId, "1");
  } catch {
    return;
  }
}

export function wrapOpenUIPrompt(prompt: string, text: string): string {
  return `${OPENUI_START}\n${prompt.trim()}\n${OPENUI_END}\n\n${text}`;
}

export function stripOpenUIPrompt(text: string): string {
  const start = text.indexOf(OPENUI_START);
  if (start === -1) return text;
  const end = text.indexOf(OPENUI_END, start);
  if (end === -1) return text;
  return text.slice(end + OPENUI_END.length).replace(/^\s*\n/, "").trimStart();
}

export function hasOpenUIPrompt(text: string): boolean {
  return text.includes(OPENUI_START) && text.includes(OPENUI_END);
}

export function buildOpenUIInstructions(library: Library, locale: Locale): string {
  const language = locale === "en-US" ? "English" : "中文";
  const base = library.prompt({
    preamble: [
      "You are the ACP Prod operations assistant.",
      "Respond with an OpenUI Lang program, not free-form prose.",
      `Write user-facing text in ${language}.`,
    ].join(" "),
    additionalRules: [
      "The program must start with a root statement that calls a component.",
      "Use Markdown or Text for prose and the provided components for ACP data.",
      "Only use the components and actions listed in this library.",
      "Never invent session, approval, or escalation identifiers; use supplied values or write Unknown.",
      "Never output tokens, secrets, passwords, or raw event payloads.",
      "Do not generate park, complete, delete, or cancel actions.",
      "When data is missing, render Unknown instead of guessing.",
    ],
    examples: [
      'root = Card([Text("ACP Prod"), MarkDownRenderer("**2 approvals** are waiting.")])',
    ],
    tools: ["approval_decide", "escalation_reply", "session_suspend", "session_resume"],
    toolCalls: true,
  });
  return base;
}

export function buildOpenUIReminder(locale: Locale): string {
  const language = locale === "en-US" ? "English" : "中文";
  return [
    "Continue using OpenUI Lang for this reply.",
    "Start with a root component call.",
    "Use only the ACP components from the system instructions.",
    `Write user-facing text in ${language}.`,
    "Never invent identifiers or secrets.",
  ].join(" ");
}
