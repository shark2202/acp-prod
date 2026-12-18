import type { ISODate, Usage } from "./types";

export type Tone = "neutral" | "info" | "active" | "warning" | "danger" | "success" | "muted";

export function statusLabel(status: string | undefined): { label: string; tone: Tone } {
  switch (status) {
    case "provisioning":
      return { label: "准备中", tone: "info" };
    case "idle":
      return { label: "空闲", tone: "neutral" };
    case "running":
      return { label: "运行中", tone: "active" };
    case "waiting":
      return { label: "等待", tone: "warning" };
    case "suspended":
      return { label: "已挂起", tone: "muted" };
    case "failed":
      return { label: "失败", tone: "danger" };
    case "closed":
      return { label: "已关闭", tone: "muted" };
    case "queued":
      return { label: "排队中", tone: "info" };
    case "succeeded":
      return { label: "已结束", tone: "success" };
    case "cancelled":
      return { label: "已取消", tone: "muted" };
    case "sending":
      return { label: "发送中", tone: "info" };
    case "pending":
      return { label: "待处理", tone: "warning" };
    case "approved":
      return { label: "已批准", tone: "success" };
    case "denied":
      return { label: "已拒绝", tone: "danger" };
    case "expired":
      return { label: "已过期", tone: "muted" };
    case "open":
      return { label: "开放", tone: "warning" };
    case "awaiting_reply":
      return { label: "等待回复", tone: "warning" };
    case "notifying":
      return { label: "通知中", tone: "info" };
    case "nudged":
      return { label: "已催办", tone: "info" };
    case "resolved":
      return { label: "已解决", tone: "success" };
    default:
      return { label: status || "未知", tone: "neutral" };
  }
}

export function waitReasonLabel(reason: string | undefined): string {
  switch (reason) {
    case "ask_user":
      return "等待用户";
    case "permission":
      return "等待审批";
    case "channel_reply":
      return "等待通道回复";
    case "supervision":
      return "监督中";
    case "error":
      return "错误";
    case "blocker":
      return "硬阻塞";
    case "empty":
      return "空闲";
    default:
      return reason || "";
  }
}

export function relativeTime(iso: string | undefined, now = Date.now()): string {
  if (!iso) return "—";
  const ms = Date.parse(iso);
  if (!Number.isFinite(ms)) return iso;
  const delta = Math.round((now - ms) / 1000);
  const abs = Math.abs(delta);
  if (abs < 5) return "刚刚";
  if (abs < 60) return delta > 0 ? `${abs} 秒前` : `${abs} 秒后`;
  if (abs < 3600) return delta > 0 ? `${Math.floor(abs / 60)} 分钟前` : `${Math.floor(abs / 60)} 分钟后`;
  if (abs < 86400) return delta > 0 ? `${Math.floor(abs / 3600)} 小时前` : `${Math.floor(abs / 3600)} 小时后`;
  return delta > 0 ? `${Math.floor(abs / 86400)} 天前` : `${Math.floor(abs / 86400)} 天后`;
}

export function formatUtc(iso: string | undefined): string {
  if (!iso) return "—";
  const ms = Date.parse(iso);
  if (!Number.isFinite(ms)) return iso;
  return new Date(ms).toISOString();
}

export function formatLocal(iso: string | undefined): string {
  if (!iso) return "—";
  const ms = Date.parse(iso);
  if (!Number.isFinite(ms)) return iso;
  return new Date(ms).toLocaleString();
}

export function formatCountdown(iso: string | undefined, now = Date.now()): string {
  if (!iso) return "—";
  const ms = Date.parse(iso);
  if (!Number.isFinite(ms)) return iso;
  const left = Math.max(0, Math.round((ms - now) / 1000));
  const m = Math.floor(left / 60);
  const s = left % 60;
  return `${m}:${String(s).padStart(2, "0")}`;
}

export function formatInt(value: number | undefined): string {
  if (value === undefined || value === null || !Number.isFinite(value)) return "—";
  return new Intl.NumberFormat("zh-CN").format(value);
}

const USAGE_FALLBACK: Record<string, string> = {
  "usage.unreported": "未上报",
  "usage.notComputable": "不可计算",
  "usage.noPricing": "无价目表",
  "usage.invalidPricing": "价目表非法",
};

type Translator = (key: string) => string;

function usageT(t: Translator | undefined): Translator {
  return t ?? ((key: string) => USAGE_FALLBACK[key] ?? key);
}

// "unreported" must never render as 0/0: the agent did not report usage.
export function usageText(usage: Usage | undefined, t?: Translator): string {
  if (!usage) return "—";
  const tr = usageT(t);
  if (usage.tokens_reported === false || usage.cost_status === "unreported_tokens") {
    return tr("usage.unreported");
  }
  const input = usage.input_tokens ?? usage.inputTokens;
  const output = usage.output_tokens ?? usage.outputTokens;
  // Legacy/unknown payloads keep the neutral dash; only an explicit
  // tokens_reported=false is "unreported".
  if (input === undefined && output === undefined) return "—";
  return `${formatInt(input)} / ${formatInt(output)}`;
}

export function usageCost(usage: Usage | undefined, t?: Translator): string {
  if (!usage) return "—";
  const tr = usageT(t);
  switch (usage.cost_status) {
    case "unreported_tokens":
      return tr("usage.notComputable");
    case "no_pricing":
      return tr("usage.noPricing");
    case "invalid_pricing":
      return tr("usage.invalidPricing");
  }
  const cost = usage.cost_usd;
  if (cost === undefined || cost === null || !Number.isFinite(cost)) {
    return tr("usage.notComputable");
  }
  const currency = usage.currency;
  // Only a genuinely reported zero prints $0.00; tiny non-zero amounts must
  // stay visibly non-zero (e.g. 5e-06 USD must not collapse to $0.00).
  if (cost === 0) return currency && currency !== "USD" ? `0.00 ${currency}` : "$0.00";
  if (cost > 0 && cost < 0.01) return currency && currency !== "USD" ? `< 0.01 ${currency}` : "< $0.01";
  if (currency && currency !== "USD") return `${cost.toFixed(2)} ${currency}`;
  return `$${cost.toFixed(2)}`;
}

export function asText(value: unknown): string {
  if (value === null || value === undefined) return "";
  if (typeof value === "string") return value;
  try {
    return JSON.stringify(value, null, 2);
  } catch {
    return String(value);
  }
}

export function isTerminalTurn(status: string): boolean {
  return status === "succeeded" || status === "failed" || status === "cancelled";
}

export function attentionRank(session: { status?: string }): number {
  if (session.status === "failed") return 0;
  if (session.status === "waiting") return 1;
  if (session.status === "running") return 2;
  return 3;
}

export function isoOrUndefined(value: unknown): ISODate | undefined {
  return typeof value === "string" && value ? value : undefined;
}
