import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { normalizeBaseUrl } from "../core/api";
import { useAuthStore } from "../state/auth";
import { useUiStore } from "../state/ui";

const IGNORED = /^(approval\.decide|genui\.|acp:action|navigate|fullscreen|ticket)/i;

function errorText(err: unknown): string {
  if (err && typeof err === "object" && "problem" in err) {
    const p = (err as { problem?: { detail?: string; code?: string } }).problem;
    return p?.detail ?? p?.code ?? "请求失败";
  }
  return err instanceof Error ? err.message : "请求失败";
}

/**
 * G10 MCP Apps isolated host. The third-party app HTML is only ever loaded
 * inside a sandboxed iframe without allow-same-origin (opaque origin) and with
 * a strict CSP, via a one-time short-lived app-view ticket — never with the
 * parent bearer token. When the iframe capability is not negotiated (or
 * disabled) the page falls back to L1 structured/safe-text/unavailable.
 * Messages from the frame are never acted upon; only whitelisted notifications
 * are accepted and everything else is recorded as rejected.
 */
export function McpAppHostView() {
  const auth = useAuthStore();
  const ui = useUiStore();
  const [params] = useSearchParams();
  const callId = (params.get("call") ?? "").trim();
  const capabilityOff = params.get("cap") === "off" || params.get("noiframe") === "1";

  const [result, setResult] = useState<Record<string, unknown> | null>(null);
  const [loadError, setLoadError] = useState("");
  const [ticketPath, setTicketPath] = useState("");
  const [opening, setOpening] = useState(false);
  const [securityLog, setSecurityLog] = useState<string[]>([]);
  const [accepted, setAccepted] = useState(0);
  const frameRef = useRef<HTMLIFrameElement | null>(null);

  const iframeSupported = useMemo(
    () => typeof window !== "undefined" && "HTMLIFrameElement" in window && !capabilityOff,
    [capabilityOff],
  );

  useEffect(() => {
    if (!callId) return;
    let alive = true;
    auth
      .client()
      .genuiGetResult(callId)
      .then((r) => {
        if (alive) setResult(r);
      })
      .catch((err) => {
        if (alive) setLoadError(errorText(err));
      });
    return () => {
      alive = false;
    };
  }, [auth, callId]);

  const onMessage = useCallback((event: MessageEvent) => {
    const frame = frameRef.current;
    if (!frame || event.source !== frame.contentWindow) return;
    const data = event.data as { type?: unknown } | null;
    const type = typeof data?.type === "string" ? data.type : "";
    if (type === "mcp-app:ready" || type === "mcp-app:probe" || type === "acp:result:ack") {
      setAccepted((n) => n + 1);
      if (type === "mcp-app:probe") {
        setSecurityLog((prev) => [...prev, `probe:${JSON.stringify(data).slice(0, 200)}`]);
      }
      return;
    }
    if (type === "acp:result") {
      // The frame may not forge result messages toward the host.
      setSecurityLog((prev) => [...prev, "rejected:forged-result-message"]);
      return;
    }
    // Never act on any other message (approvals, tickets, navigation, fullscreen).
    setSecurityLog((prev) => [...prev, `rejected:${type || "unknown"}${IGNORED.test(type) ? ":forbidden" : ""}`]);
  }, []);

  useEffect(() => {
    window.addEventListener("message", onMessage);
    return () => window.removeEventListener("message", onMessage);
  }, [onMessage]);

  const postWhitelistedResult = useCallback(() => {
    const frame = frameRef.current;
    if (!frame || !result) return;
    // Whitelisted, already-authorized result data only: no token, no approvals,
    // no session list, no ticket.
    const payload = {
      type: "acp:result",
      call_id: String(result.call_id ?? callId),
      result_version: Number(result.result_version ?? 0),
      structured: result.structured ?? null,
      safe_text: typeof result.safe_text === "string" ? result.safe_text : "",
    };
    frame.contentWindow?.postMessage(payload, "*");
  }, [result, callId]);

  async function openApp(): Promise<void> {
    if (!callId || !iframeSupported) return;
    setOpening(true);
    try {
      const t = await auth.client().genuiIssueAppTicket(callId);
      setTicketPath(t.path);
      setSecurityLog([]);
      setAccepted(0);
    } catch (err) {
      ui.toast("无法打开隔离应用", "danger", errorText(err));
    } finally {
      setOpening(false);
    }
  }

  const base = normalizeBaseUrl(auth.baseUrl || (typeof window !== "undefined" ? window.location.origin : ""));
  const frameSrc = ticketPath ? `${base}${ticketPath}` : "";
  const structured = result?.structured as Record<string, unknown> | undefined;
  const safeText = typeof result?.safe_text === "string" ? (result.safe_text as string) : "";
  const appRef = result?.app_ref as { app_id?: string; version?: string } | undefined;

  return (
    <div className="acp-page genui-mcp-app" data-testid="mcp-app-host" data-capability={iframeSupported ? "iframe" : "l1-fallback"}>
      <header className="acp-page-head">
        <div>
          <h1>MCP Apps 隔离宿主</h1>
          <p className="acp-muted">
            第三方应用在无 same-origin 的沙箱 iframe 中运行；不携带父页凭据，只接收白名单结果数据。
          </p>
        </div>
      </header>

      {!callId ? (
        <p className="genui-error" role="alert" data-testid="mcp-app-missing">
          缺少调用标识（URL 需要 ?call=&lt;call_id&gt;）。
        </p>
      ) : null}
      {loadError ? (
        <p className="genui-error" role="alert" data-testid="mcp-app-load-error">
          {loadError}
        </p>
      ) : null}

      {result ? (
        <section className="genui-l1" data-testid="mcp-app-l1">
          <h2>L1 结构化 / 安全摘要</h2>
          <p className="acp-muted" data-testid="mcp-app-appref">
            应用：{appRef ? `${appRef.app_id} v${appRef.version}` : "无"} · 调用 {String(result.call_id ?? callId)} · 结果版本{" "}
            {String(result.result_version ?? 0)}
          </p>
          {structured ? (
            <dl className="genui-kv" data-testid="mcp-app-structured">
              {Object.keys(structured)
                .sort()
                .map((k) => (
                  <div key={k}>
                    <dt>{k}</dt>
                    <dd>{JSON.stringify(structured[k])}</dd>
                  </div>
                ))}
            </dl>
          ) : null}
          {safeText ? (
            <p data-testid="mcp-app-safe-text">
              <strong>安全摘要：</strong>
              {safeText}
            </p>
          ) : null}
          {!structured && !safeText ? (
            <p className="genui-error" data-testid="mcp-app-unavailable">
              只有应用资源，没有结构化结果或安全摘要；当前环境无法显示替代内容。
            </p>
          ) : null}
        </section>
      ) : null}

      {!iframeSupported ? (
        <section className="genui-refusal" role="status" data-testid="mcp-app-fallback">
          <h3>已回退到 L1</h3>
          <p className="acp-muted">
            未协商 iframe 隔离宿主能力（或已被禁用），不加载第三方 HTML；继续显示上面的结构化结果 / 安全摘要 / 不可显示提示。
          </p>
        </section>
      ) : (
        <section className="genui-block" data-testid="mcp-app-open-section">
          <div className="genui-action-row">
            <button
              className="acp-button"
              type="button"
              data-testid="genui-app-open"
              disabled={opening || !result || ticketPath !== ""}
              onClick={() => void openApp()}
            >
              {opening ? "准备隔离宿主…" : "在隔离宿主中打开应用"}
            </button>
            <span className="acp-muted">显式操作：不会自动加载第三方 HTML，也不会隐式审批或重调工具。</span>
          </div>
          {frameSrc ? (
            <div className="genui-app-frame-wrap" data-testid="mcp-app-frame-wrap">
              <iframe
                ref={frameRef}
                data-testid="mcp-app-frame"
                title="MCP App (isolated sandbox)"
                sandbox="allow-scripts"
                referrerPolicy="no-referrer"
                src={frameSrc}
                className="genui-app-frame"
                onLoad={() => postWhitelistedResult()}
              />
            </div>
          ) : null}
        </section>
      )}

      <section className="genui-trusted" data-testid="mcp-app-trusted">
        <h3>可信操作区（位于隔离宿主之外）</h3>
        <p className="acp-muted">
          第三方视图不能覆盖、定位或全屏此区域；任何审批/票据/会话动作只能由可信宿主在此发起。
        </p>
        <p className="acp-muted" data-testid="mcp-app-accepted">
          已接受的白名单通知：{accepted}
        </p>
        <ul data-testid="mcp-app-security-log">
          {securityLog.map((entry, i) => (
            <li key={i}>{entry}</li>
          ))}
        </ul>
      </section>
    </div>
  );
}
