import { useState } from "react";
import { useSearchParams } from "react-router-dom";
import { isApiError } from "../core/api";
import { useAuthStore } from "../state/auth";
import type { GenUIRedeemResult } from "./types";

function refusalText(err: unknown): { code: string; detail: string } {
  if (isApiError(err)) {
    const problem = (err as { problem?: { detail?: string; title?: string }; code?: string }).problem;
    return {
      code: (err as { code?: string }).code ?? "error",
      detail: problem?.detail ?? problem?.title ?? "兑换被拒绝",
    };
  }
  return { code: "error", detail: err instanceof Error ? err.message : "兑换被拒绝" };
}

function StructuredValue({ value }: { value: unknown }) {
  if (value && typeof value === "object" && !Array.isArray(value)) {
    return (
      <dl className="genui-kv">
        {Object.keys(value as Record<string, unknown>)
          .sort()
          .map((key) => (
            <div key={key}>
              <dt>{key}</dt>
              <dd>{JSON.stringify((value as Record<string, unknown>)[key])}</dd>
            </div>
          ))}
      </dl>
    );
  }
  return <pre className="genui-pre">{JSON.stringify(value, null, 2)}</pre>;
}

/**
 * L2 explicit browser handoff redemption. The user must choose to redeem; the
 * page never redeems on load, never approves anything and never re-invokes a
 * tool. Refusals (expired / cancelled / already redeemed / wrong scope) are
 * shown as explicit refusal states.
 */
export function HandoffRedeemView() {
  const auth = useAuthStore();
  const [params] = useSearchParams();
  const ticket = (params.get("ticket") ?? "").trim();
  const [busy, setBusy] = useState(false);
  const [mounted, setMounted] = useState<GenUIRedeemResult | null>(null);
  const [refusal, setRefusal] = useState<{ code: string; detail: string } | null>(null);

  async function redeem(): Promise<void> {
    if (!ticket) return;
    setBusy(true);
    setRefusal(null);
    try {
      const out = await auth.client().genuiHandoffRedeem(ticket, { host: "webui" });
      setMounted(out);
    } catch (err) {
      setMounted(null);
      setRefusal(refusalText(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="acp-page genui-handoff" data-testid="genui-handoff">
      <header className="acp-page-head">
        <div>
          <h1>浏览器交接兑换</h1>
          <p className="acp-muted">
            一次性票据 · 仅重新读取原结果 · 不会隐式审批、不会重调工具
          </p>
        </div>
      </header>

      {!ticket ? (
        <p className="genui-error" role="alert" data-testid="genui-handoff-missing">
          缺少票据（URL 需要 ?ticket=...）。
        </p>
      ) : (
        <>
          <p className="acp-mono" data-testid="genui-handoff-ticket">
            票据：{ticket}
          </p>
          <button
            className="acp-button"
            type="button"
            data-testid="genui-handoff-redeem"
            disabled={busy || mounted !== null}
            onClick={() => void redeem()}
          >
            {busy ? "兑换中…" : "兑换并查看原结果"}
          </button>
        </>
      )}

      {refusal ? (
        <section className="genui-refusal" role="alert" data-testid="genui-handoff-refusal">
          <h3>兑换被拒绝</h3>
          <p data-testid="genui-handoff-refusal-code">{refusal.code}</p>
          <p className="acp-muted">{refusal.detail}</p>
        </section>
      ) : null}

      {mounted ? (
        <section className="genui-mounted" data-testid="genui-handoff-mounted">
          <h2>已挂载原结果</h2>
          <p className="acp-muted">
            调用 {mounted.call_id} · 结果版本 {mounted.result_version} · 只读 {String(mounted.read_only)} · 隐式审批{" "}
            {String(mounted.implicit_approval)} · 重调工具 {String(mounted.tool_reinvoked)}
          </p>
          {mounted.result.structured ? (
            <div data-testid="genui-handoff-structured">
              <h3>结构化结果</h3>
              <StructuredValue value={mounted.result.structured} />
            </div>
          ) : null}
          {mounted.result.safe_text ? (
            <div data-testid="genui-handoff-text">
              <h3>安全摘要</h3>
              <p>{mounted.result.safe_text}</p>
            </div>
          ) : null}
          {!mounted.result.structured && !mounted.result.safe_text && mounted.result.app_ref ? (
            <p className="genui-error" data-testid="genui-handoff-app-only">
              只有应用资源（{mounted.result.app_ref.app_id} v{mounted.result.app_ref.version}），当前浏览器没有可显示的替代结果。
            </p>
          ) : null}
        </section>
      ) : null}
    </div>
  );
}
