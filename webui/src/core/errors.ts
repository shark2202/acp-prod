import { isApiError } from "./api";

export interface FriendlyError {
  title: string;
  detail?: string;
  code?: string;
  status?: number;
  requestId?: string;
  retryAfter?: number;
  fields?: Array<{ field?: string; code?: string; detail?: string }>;
}

const TITLES: Record<string, string> = {
  unauthorized: "凭据无效或已过期",
  insufficient_scope: "凭据缺少所需权限",
  forbidden: "操作被策略拒绝",
  not_found: "资源不存在或无权访问",
  session_not_found: "会话不存在",
  turn_not_found: "回合不存在",
  approval_not_found: "审批不存在",
  escalation_not_found: "升级不存在",
  validation_failed: "请求参数不合法",
  invalid_request: "请求格式不合法",
  invalid_schedule: "调度配置不合法",
  conflict: "状态冲突，请刷新后重试",
  idempotency_conflict: "重复请求使用了不同的内容",
  precondition_failed: "资源已被他人修改，请刷新",
  approval_expired: "审批已过期",
  approval_not_pending: "审批已被处理",
  turn_not_cancellable: "回合已结束，无法取消",
  session_closed: "会话已关闭",
  session_busy: "会话正在切换，请稍后重试",
  queue_full: "会话队列已满",
  rate_limited: "请求过于频繁",
  quota_exceeded: "配额已用尽",
  service_unavailable: "服务暂不可用",
  deadline_exceeded: "请求超时",
  internal_error: "服务内部错误",
  agent_unavailable: "Agent 不可用",
  agent_crashed: "Agent 进程异常退出",
  agent_handshake_failed: "Agent 握手失败",
  escalation_reply_failed: "回复未能唤醒会话",
  network_error: "无法连接服务",
};

export function friendlyError(error: unknown): FriendlyError {
  if (isApiError(error)) {
    return {
      title: TITLES[error.code] || error.problem.title || "请求失败",
      detail: error.problem.detail,
      code: error.code,
      status: error.status,
      requestId: error.requestId,
      retryAfter: error.problem.retry_after,
      fields: error.problem.errors,
    };
  }
  if (error instanceof Error) {
    const message = error.message || "";
    if (message.includes("Failed to fetch") || message.includes("NetworkError") || message.includes("fetch failed")) {
      return { title: TITLES.network_error ?? "无法连接服务", detail: message, code: "network_error" };
    }
    return { title: "发生错误", detail: message };
  }
  return { title: "发生错误", detail: String(error) };
}

export function errorSummary(error: unknown): string {
  const friendly = friendlyError(error);
  const parts = [friendly.title];
  if (friendly.code) parts.push(`(${friendly.code})`);
  if (friendly.requestId) parts.push(`request_id ${friendly.requestId}`);
  return parts.join(" ");
}
