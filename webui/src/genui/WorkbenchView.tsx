import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { isApiError, type ApiError } from "../core/api";
import { useAuthStore } from "../state/auth";
import { useEventsStore } from "../state/events";
import { useUiStore } from "../state/ui";
import { openUIPlain, parseOpenUI } from "./openui";
import { projectIntents } from "./projection";
import type {
  GenUICaps,
  GenUIConfirmation,
  GenUIIntent,
  GenUIPlan,
  GenUIReceipt,
  GenUISnapshot,
  GenUITemplate,
} from "./types";

type Row = Record<string, unknown>;

interface Column {
  key: string;
  label: string;
  unit?: string;
}

type LeafBlock =
  | { kind: "title"; text: string }
  | { kind: "text"; text: string }
  | { kind: "metric"; label: string; value: string; unit: string }
  | { kind: "table"; title: string; columns: Column[]; rows: Row[]; binding: string }
  | { kind: "list"; title: string; primary: string; secondary: string; rows: Row[]; binding: string }
  | { kind: "keyvalue"; title: string; rows: Row[] }
  | { kind: "chart"; title: string; unit: string; bars: { label: string; count: number }[] }
  | { kind: "button"; label: string; page: string; business: boolean }
  | { kind: "openui"; lines: string[] }
  | { kind: "openui-error"; preview: string };

type Block = LeafBlock | { kind: "grid"; cols: number; items: LeafBlock[] };

function errorDetail(err: unknown): string {
  if (isApiError(err)) {
    const e = err as ApiError;
    return `${e.code}${e.problem.detail ? ` · ${e.problem.detail}` : ""}`;
  }
  return err instanceof Error ? err.message : "请求失败";
}

function templatesCacheKey(baseUrl: string): string {
  return `acp.genui.templates.${baseUrl}`;
}

function readTemplatesCache(key: string): GenUITemplate[] | null {
  try {
    const raw = sessionStorage.getItem(key);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as GenUITemplate[];
    return Array.isArray(parsed) && parsed.length ? parsed : null;
  } catch {
    return null;
  }
}

function writeTemplatesCache(key: string, templates: GenUITemplate[]): void {
  try {
    sessionStorage.setItem(key, JSON.stringify(templates));
  } catch {
    // storage may be unavailable; the workbench still works without the cache
  }
}

export function WorkbenchView() {
  const auth = useAuthStore();
  const events = useEventsStore();
  const ui = useUiStore();
  const [params, setParams] = useSearchParams();
  const requestedTemplate = params.get("template") ?? "";
  const requestedWorkbench = params.get("workbench") ?? "";

  // Built-in template definitions are cached in sessionStorage: restore the
  // compiled structure synchronously on reload/first render (snapshots are
  // still re-fetched) so reload recovery does not wait for a definition fetch.
  const cachedTemplates = useMemo(() => readTemplatesCache(templatesCacheKey(auth.baseUrl || "")) ?? [], [auth.baseUrl]);
  const initialTemplateId = requestedTemplate || "sessions-approvals";
  const cachedChosen = !requestedWorkbench ? cachedTemplates.find((t) => t.id === initialTemplateId) ?? cachedTemplates[0] : undefined;
  const [templates, setTemplates] = useState<GenUITemplate[]>(cachedTemplates);
  const [templateId, setTemplateId] = useState(initialTemplateId);
  const [workbench, setWorkbench] = useState(requestedWorkbench);
  const [plan, setPlan] = useState<GenUIPlan | null>(
    cachedChosen ? { ...cachedChosen.definition, generation: 0, digest: "" } : null,
  );
  const [revision, setRevision] = useState(0);
  const [snapshots, setSnapshots] = useState<Record<string, GenUISnapshot | undefined>>({});
  const [active, setActive] = useState(cachedChosen ? cachedChosen.definition.home : "");
  const [selected, setSelected] = useState<Record<string, string>>({});
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [pendingIntent, setPendingIntent] = useState<{
    operation: string;
    resource_id: string;
    expected_version: number;
    args: Record<string, unknown>;
  } | null>(null);
  const [pendingConfirm, setPendingConfirm] = useState<GenUIConfirmation | null>(null);
  const [lastReceipt, setLastReceipt] = useState<GenUIReceipt | null>(null);
  const [busy, setBusy] = useState(false);
  const [viewportWidth, setViewportWidth] = useState(typeof window !== "undefined" ? window.innerWidth : 1280);
  const [tableState, setTableState] = useState<Record<string, { filter: string; sortKey: string; sortDir: 1 | -1; page: number }>>({});
  const [editorOpen, setEditorOpen] = useState(false);
  const [editorText, setEditorText] = useState("");
  const [editorBase, setEditorBase] = useState(0);
  const [publishMsg, setPublishMsg] = useState("");
  const [conflict, setConflict] = useState<{
    detail?: string;
    current_revision: number;
    diff: Array<{ pointer: string; kind: string; before?: unknown; after?: unknown }>;
  } | null>(null);
  const refreshSeq = useRef(0);
  const lastRefreshAt = useRef(0);
  const lastEventSeq = useRef(0);
  const eventRefreshTimer = useRef<ReturnType<typeof setTimeout> | null>(null);

  const caps = useMemo<GenUICaps>(
    () => ({
      width: viewportWidth,
      height: typeof window !== "undefined" ? window.innerHeight : 800,
      interactive: true,
      color: true,
      unicode: true,
      availableCommands: auth.can("approvals:write") ? ["approval.decide"] : [],
      trustedBridge: true,
    }),
    [viewportWidth, auth],
  );
  const narrow = viewportWidth < 720;

  const rowsOf = useCallback(
    (binding: string): Row[] => {
      const snap = snapshots[binding];
      const items = (snap?.structured as { items?: unknown } | undefined)?.items;
      return Array.isArray(items) ? (items as Row[]) : [];
    },
    [snapshots],
  );

  const selectableNode = useCallback(
    (page: string): { binding: string; kind: string } | null => {
      if (!plan) return null;
      const root = plan.pages[page]?.root;
      let found: { binding: string; kind: string } | null = null;
      const walk = (name: string): void => {
        if (found) return;
        const node = plan.nodes[name];
        if (!node) return;
        if (node.kind === "List" || node.kind === "Table") {
          found = { binding: node.query ?? "", kind: node.kind };
          return;
        }
        for (const child of node.children ?? []) walk(child);
      };
      if (root) walk(root);
      return found;
    },
    [plan],
  );

  const validateSelection = useCallback(
    (nextSnapshots: Record<string, GenUISnapshot | undefined>) => {
      setSelected((prev) => {
        const out = { ...prev };
        let changed = false;
        for (const page of Object.keys(out)) {
          const sel = out[page];
          if (!sel) continue;
          const node = selectableNode(page);
          const items = (nextSnapshots[node?.binding ?? ""]?.structured as { items?: unknown } | undefined)?.items;
          const rows = Array.isArray(items) ? (items as Row[]) : [];
          if (!node || !rows.some((r) => String(r.id) === sel)) {
            delete out[page];
            changed = true;
          }
        }
        return changed ? out : prev;
      });
    },
    [selectableNode],
  );

  const ensureSelection = useCallback(
    (page: string, nextSnapshots: Record<string, GenUISnapshot | undefined>) => {
      const node = selectableNode(page);
      if (!node) return;
      const items = (nextSnapshots[node.binding]?.structured as { items?: unknown } | undefined)?.items;
      const rows = Array.isArray(items) ? (items as Row[]) : [];
      if (!rows.length) return;
      setSelected((prev) => (prev[page] ? prev : { ...prev, [page]: String(rows[0]?.id ?? "") }));
    },
    [selectableNode],
  );

  // pageBindings returns the query bindings referenced by one page's node tree
  // (excluding turns.recent which is bound dynamically to the selected session).
  const pageBindings = useCallback(
    (page: string): string[] => {
      if (!plan) return [];
      const root = plan.pages[page]?.root;
      if (!root) return [];
      const out = new Set<string>();
      const walk = (name: string): void => {
        const node = plan.nodes[name];
        if (!node) return;
        if (node.query && plan.queries[node.query] && plan.queries[node.query] !== "turns.recent") {
          out.add(node.query);
        }
        for (const child of node.children ?? []) walk(child);
      };
      walk(root);
      return Array.from(out).sort();
    },
    [plan],
  );

  const refresh = useCallback(
    async (force = true): Promise<void> => {
      if (!plan) return;
      const seq = ++refreshSeq.current;
      lastRefreshAt.current = Date.now();
      setLoading(true);
      try {
        const client = auth.client();
        const next: Record<string, GenUISnapshot | undefined> = { ...snapshots };
        const all = pageBindings(active);
        // Lazy per-page snapshots: initial load/reload/page switch only fetches
        // the bindings the active page needs (parallel); explicit refresh and
        // resync force re-read all bindings of the active page.
        const bindings = force ? all : all.filter((b) => next[b] === undefined);
        if (bindings.length > 0) {
          const results = await Promise.all(
            bindings.map(async (binding) => {
              try {
                return [binding, await client.genuiQuery({ query: plan.queries[binding]!, args: {} })] as const;
              } catch {
                return [binding, undefined] as const;
              }
            }),
          );
          for (const [binding, snap] of results) next[binding] = snap;
        }
        if (seq !== refreshSeq.current) return; // stale response discarded
        setSnapshots(next);
        validateSelection(next);
        ensureSelection(active, next);
      } finally {
        if (seq === refreshSeq.current) setLoading(false);
      }
    },
    [plan, auth, snapshots, validateSelection, ensureSelection, active, pageBindings],
  );

  const load = useCallback(async (): Promise<void> => {
    setLoadError("");
    try {
      const client = auth.client();
      if (workbench) {
        const wb = await client.genuiWorkbench(workbench);
        setPlan(wb.plan);
        setRevision(wb.revision);
        setActive(wb.plan.home);
      } else {
        // Built-in template definitions are structural/immutable: cache them in
        // sessionStorage so reload/switch restores structure instantly while
        // snapshots (business data) are always re-fetched.
        const cacheKey = templatesCacheKey(auth.baseUrl || "");
        let list = readTemplatesCache(cacheKey) ?? [];
        if (!list.some((t) => t.id === templateId)) {
          const res = await client.genuiTemplates();
          list = res.templates ?? [];
          writeTemplatesCache(cacheKey, list);
        }
        setTemplates(list);
        const chosen = list.find((t) => t.id === templateId) ?? list[0];
        if (!chosen) {
          setLoadError("没有可用模板");
          return;
        }
        setTemplateId(chosen.id);
        const sameStructure =
          plan && plan.generation === 0 && JSON.stringify(definitionOfPlan(plan)) === JSON.stringify(chosen.definition);
        if (sameStructure && active === chosen.definition.home) {
          // Structure already restored from cache; the [plan, active] effect
          // re-fetches the business snapshots.
          setLoadError("");
          return;
        }
        setPlan({ ...chosen.definition, generation: 0, digest: "" });
        setRevision(0);
        setActive(chosen.definition.home);
      }
      setSnapshots({});
      setSelected({});
    } catch (err) {
      setLoadError(errorDetail(err));
    }
  }, [auth, workbench, templateId]);

  useEffect(() => {
    setWorkbench(requestedWorkbench);
    setTemplateId(requestedTemplate || "sessions-approvals");
  }, [requestedTemplate, requestedWorkbench]);

  useEffect(() => {
    void load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [templateId, workbench, auth.workspace, auth.environment]);

  useEffect(() => {
    if (plan) void refresh(false);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [plan, active]);

  useEffect(() => {
    const onResize = () => setViewportWidth(window.innerWidth);
    window.addEventListener("resize", onResize);
    return () => window.removeEventListener("resize", onResize);
  }, []);

  useEffect(() => {
    // A resync right after a fresh load/refresh would duplicate the same
    // authoritative reads; skip it when a refresh just completed.
    if (events.resyncToken > 0 && plan && Date.now() - lastRefreshAt.current > 400) void refresh(true);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [events.resyncToken]);

  useEffect(() => {
    // Live approval/escalation events refresh the active page snapshots
    // (debounced); other event types still rely on resync or explicit refresh.
    const fresh = events.visible.filter((e) => e.seq > lastEventSeq.current);
    if (!fresh.length) return;
    lastEventSeq.current = Math.max(...fresh.map((e) => e.seq));
    if (!fresh.some((e) => /^(approval|escalation)\./.test(e.type))) return;
    if (eventRefreshTimer.current) clearTimeout(eventRefreshTimer.current);
    eventRefreshTimer.current = setTimeout(() => {
      if (Date.now() - lastRefreshAt.current > 200) void refresh(true);
    }, 150);
    return () => {
      if (eventRefreshTimer.current) clearTimeout(eventRefreshTimer.current);
    };
  }, [events.visible, refresh]);

  const blockFromNode = useCallback(
    (name: string, out: Block[]): void => {
      if (!plan) return;
      const node = plan.nodes[name];
      if (!node) {
        out.push({ kind: "text", text: "(未知节点)" });
        return;
      }
      switch (node.kind) {
        case "Section":
          out.push({ kind: "title", text: node.title ?? "" });
          for (const child of node.children ?? []) blockFromNode(child, out);
          return;
        case "Grid": {
          const cols = narrow ? 1 : Math.max(1, Number((node.columns as { wide?: number } | undefined)?.wide ?? 1));
          const items: LeafBlock[] = [];
          for (const child of node.children ?? []) {
            const tmp: Block[] = [];
            blockFromNode(child, tmp);
            for (const b of tmp) if (b.kind !== "grid") items.push(b as LeafBlock);
          }
          if (cols > 1) out.push({ kind: "grid", cols, items });
          else out.push(...items);
          return;
        }
        case "Metric": {
          const binding = node.query ?? "";
          const structured = snapshots[binding]?.structured as { value?: unknown } | undefined;
          const value = structured?.value === undefined ? "-" : String(structured.value);
          out.push({ kind: "metric", label: node.label ?? "", value, unit: node.unit ?? "" });
          return;
        }
        case "Table": {
          const binding = node.query ?? "";
          const rows = rowsOf(binding);
          let columns: Column[] = [];
          if (Array.isArray(node.columns)) {
            columns = (node.columns as Column[]).map((c) => ({ key: c.key, label: c.label, unit: c.unit }));
          } else if (rows.length) {
            columns = Object.keys(rows[0] ?? {}).sort().map((k) => ({ key: k, label: k }));
          }
          out.push({ kind: "table", title: node.title ?? "", columns, rows, binding });
          return;
        }
        case "List": {
          const binding = node.query ?? "";
          out.push({
            kind: "list",
            title: node.title ?? "",
            primary: node.primary ?? "id",
            secondary: node.secondary ?? "",
            rows: rowsOf(binding),
            binding,
          });
          return;
        }
        case "KeyValue":
          out.push({ kind: "keyvalue", title: node.title ?? "", rows: rowsOf(node.query ?? "") });
          return;
        case "Chart": {
          const group = node.group ?? "session_id";
          const counts = new Map<string, number>();
          for (const row of rowsOf(node.query ?? "")) {
            const key = String(row[group] ?? row.id ?? "");
            counts.set(key, (counts.get(key) ?? 0) + 1);
          }
          const bars = [...counts.entries()]
            .sort(([a], [b]) => a.localeCompare(b))
            .map(([label, count]) => ({ label, count }));
          out.push({ kind: "chart", title: node.title ?? "", unit: node.unit ?? "", bars });
          return;
        }
        case "Text":
          out.push({ kind: "text", text: node.text ?? "" });
          return;
        case "Button": {
          const def = plan.actions[node.action ?? ""];
          if (!def) return;
          out.push({
            kind: "button",
            label: node.label ?? "",
            page: def.kind === "navigate" ? def.page ?? "" : "",
            business: def.kind !== "navigate",
          });
          return;
        }
        case "OpenUI": {
          const parsed = parseOpenUI(node.content ?? "");
          if (!parsed) {
            out.push({ kind: "openui-error", preview: (node.content ?? "").slice(0, 60) });
            return;
          }
          out.push({ kind: "openui", lines: openUIPlain(parsed) });
          return;
        }
        default:
          out.push({ kind: "text", text: `(不支持的组件: ${node.kind})` });
      }
    },
    [plan, snapshots, narrow, rowsOf],
  );

  const blocks = useMemo<Block[]>(() => {
    if (!plan) return [];
    const page = plan.pages[active];
    if (!page) return [];
    const out: Block[] = [];
    blockFromNode(page.root, out);
    return out;
  }, [plan, active, blockFromNode]);

  const selectedRow = useMemo<Row | null>(() => {
    const sel = selected[active];
    if (!sel) return null;
    const node = selectableNode(active);
    if (!node) return null;
    return rowsOf(node.binding).find((r) => String(r.id) === sel) ?? null;
  }, [selected, active, selectableNode, rowsOf]);

  const selectedBinding = useMemo(() => selectableNode(active)?.binding ?? "", [selectableNode, active]);

  const availableIntents = useMemo<GenUIIntent[]>(() => {
    if (!plan) return [];
    return projectIntents(plan, snapshots, caps);
  }, [plan, snapshots, caps]);

  const PAGE_SIZE = 5;
  const tableStateOf = (binding: string) => tableState[binding] ?? { filter: "", sortKey: "", sortDir: 1 as const, page: 0 };
  const updateTable = (binding: string, patch: Partial<{ filter: string; sortKey: string; sortDir: 1 | -1; page: number }>) =>
    setTableState((prev) => ({ ...prev, [binding]: { ...tableStateOf(binding), ...patch } }));
  const viewRows = (binding: string, rows: Row[]): { rows: Row[]; page: number; pages: number } => {
    const st = tableStateOf(binding);
    let out = rows;
    const q = st.filter.trim().toLowerCase();
    if (q) {
      out = out.filter(
        (r) =>
          String(r.id ?? "").toLowerCase().includes(q) ||
          Object.values(r).some((v) => String(v ?? "").toLowerCase().includes(q)),
      );
    }
    if (st.sortKey) {
      out = [...out].sort((a, b) => {
        const av = String(a[st.sortKey] ?? "");
        const bv = String(b[st.sortKey] ?? "");
        return av < bv ? -st.sortDir : av > bv ? st.sortDir : 0;
      });
    }
    const pages = Math.max(1, Math.ceil(out.length / PAGE_SIZE));
    const page = Math.min(st.page, pages - 1);
    return { rows: out.slice(page * PAGE_SIZE, page * PAGE_SIZE + PAGE_SIZE), page, pages };
  };
  function tableControls(binding: string, keys: string[]) {
    const st = tableStateOf(binding);
    const view = viewRows(binding, rowsOf(binding));
    return (
      <div className="genui-controls" data-testid={`genui-controls-${binding}`}>
        <input
          className="acp-input"
          aria-label={`筛选 ${binding}`}
          placeholder="筛选…"
          data-testid={`genui-filter-${binding}`}
          value={st.filter}
          onChange={(e) => updateTable(binding, { filter: e.target.value, page: 0 })}
        />
        <select
          className="acp-select"
          aria-label={`排序 ${binding}`}
          data-testid={`genui-sort-${binding}`}
          value={st.sortKey}
          onChange={(e) => updateTable(binding, { sortKey: e.target.value, page: 0 })}
        >
          <option value="">默认顺序</option>
          {keys.map((k) => (
            <option key={k} value={k}>
              按 {k}
            </option>
          ))}
        </select>
        <button
          className="acp-button"
          type="button"
          data-testid={`genui-sortdir-${binding}`}
          onClick={() => updateTable(binding, { sortDir: st.sortDir === 1 ? -1 : 1, page: 0 })}
        >
          {st.sortDir === 1 ? "升序" : "降序"}
        </button>
        <button
          className="acp-button"
          type="button"
          disabled={view.page <= 0}
          data-testid={`genui-prev-${binding}`}
          onClick={() => updateTable(binding, { page: Math.max(0, view.page - 1) })}
        >
          上一页
        </button>
        <span className="acp-muted" data-testid={`genui-page-${binding}`}>
          第 {view.page + 1}/{view.pages} 页 · {view.rows.length} 条
        </span>
        <button
          className="acp-button"
          type="button"
          disabled={view.page >= view.pages - 1}
          data-testid={`genui-next-${binding}`}
          onClick={() => updateTable(binding, { page: Math.min(view.pages - 1, view.page + 1) })}
        >
          下一页
        </button>
      </div>
    );
  }

  function onRowKey(e: React.KeyboardEvent<HTMLElement>, rows: Row[], idx: number): void {
    if (e.key === "Enter" || e.key === " ") {
      e.preventDefault();
      setSelected((prev) => ({ ...prev, [active]: String(rows[idx]?.id ?? "") }));
      return;
    }
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      const next = e.key === "ArrowDown" ? Math.min(rows.length - 1, idx + 1) : Math.max(0, idx - 1);
      setSelected((prev) => ({ ...prev, [active]: String(rows[next]?.id ?? "") }));
      const el = e.currentTarget as HTMLElement;
      const sib = e.key === "ArrowDown" ? el.nextElementSibling : el.previousElementSibling;
      (sib as HTMLElement | null)?.focus?.();
    }
  }

  function definitionOfPlan(p: GenUIPlan | null): Record<string, unknown> | null {
    if (!p) return null;
    const { schema, theme, home, navigation, pages, nodes, queries, actions } = p;
    return { schema, theme, home, navigation, pages, nodes, queries, actions };
  }

  const editorWorkbench = workbench || "ops";

  function openEditor(): void {
    const current = plan ? definitionOfPlan(plan) : templates.find((t) => t.id === templateId)?.definition ?? null;
    setEditorText(JSON.stringify(current ?? {}, null, 2));
    setEditorBase(revision);
    setConflict(null);
    setPublishMsg("");
    setEditorOpen(true);
  }

  async function publishDefinition(): Promise<void> {
    let parsed: unknown;
    try {
      parsed = JSON.parse(editorText);
    } catch {
      ui.toast("定义不是合法 JSON", "danger");
      return;
    }
    try {
      setBusy(true);
      setConflict(null);
      const out = await auth.client().genuiPublish(editorWorkbench, { base: editorBase, definition: parsed });
      setPublishMsg(`已发布修订 ${out.revision}`);
      setConflict(null);
      // The URL is the source of truth: point it at the published workbench so
      // navigation and reload (F5) keep rendering it instead of the default template.
      if (requestedWorkbench !== editorWorkbench) {
        setParams({ workbench: editorWorkbench }, { replace: true });
      }
      const wb = await auth.client().genuiWorkbench(editorWorkbench);
      setWorkbench(editorWorkbench);
      setPlan(wb.plan);
      setRevision(wb.revision);
      setActive(wb.plan.home);
      setEditorBase(wb.revision);
      setEditorText(JSON.stringify(definitionOfPlan(wb.plan), null, 2));
      setSnapshots({});
      setSelected({});
      ui.toast(`已发布修订 ${out.revision}`, "success");
    } catch (err) {
      if (isApiError(err) && err.status === 409) {
        const p = err.problem;
        setConflict({
          detail: p.detail,
          current_revision: Number(p.current_revision ?? 0),
          diff: Array.isArray(p.diff) ? p.diff : [],
        });
        ui.toast("发布冲突", "warning", p.detail ?? "base 与当前修订不一致");
      } else {
        ui.toast("发布失败", "danger", errorDetail(err));
      }
    } finally {
      setBusy(false);
    }
  }

  async function loadCurrentRevision(): Promise<void> {
    try {
      const wb = await auth.client().genuiWorkbench(editorWorkbench);
      setPlan(wb.plan);
      setRevision(wb.revision);
      setEditorBase(wb.revision);
      setEditorText(JSON.stringify(definitionOfPlan(wb.plan), null, 2));
      setConflict(null);
      setPublishMsg(`已载入当前修订 ${wb.revision}`);
      setSnapshots({});
      setSelected({});
    } catch (err) {
      ui.toast("载入当前修订失败", "danger", errorDetail(err));
    }
  }

  async function rollbackWorkbench(): Promise<void> {
    const target = Math.max(1, (conflict?.current_revision ?? revision) - 1);
    try {
      setBusy(true);
      const out = await auth.client().genuiRollback(editorWorkbench, target);
      if (requestedWorkbench !== editorWorkbench) {
        setParams({ workbench: editorWorkbench }, { replace: true });
      }
      const wb = await auth.client().genuiWorkbench(editorWorkbench);
      setWorkbench(editorWorkbench);
      setPlan(wb.plan);
      setRevision(wb.revision);
      setEditorBase(wb.revision);
      setEditorText(JSON.stringify(definitionOfPlan(wb.plan), null, 2));
      setConflict(null);
      setPublishMsg(`已回滚为修订 ${out.revision}`);
      setSnapshots({});
      setSelected({});
      ui.toast(`已回滚为修订 ${out.revision}`, "success");
    } catch (err) {
      ui.toast("回滚失败", "danger", errorDetail(err));
    } finally {
      setBusy(false);
    }
  }

  async function exportTemplate(): Promise<void> {
    try {
      setBusy(true);
      const exp = await auth.client().genuiExport(editorWorkbench);
      setEditorText(JSON.stringify(exp, null, 2));
      setConflict(null);
      setPublishMsg("已导出模板（仅结构/符号引用，不含业务数据/凭据）");
    } catch (err) {
      ui.toast("导出失败", "danger", errorDetail(err));
    } finally {
      setBusy(false);
    }
  }

  async function importTemplate(): Promise<void> {
    let parsed: Record<string, unknown>;
    try {
      parsed = JSON.parse(editorText) as Record<string, unknown>;
    } catch {
      ui.toast("模板不是合法 JSON", "danger");
      return;
    }
    if (parsed.format !== "acp-genui-template" && !parsed.definition) {
      ui.toast("导入需要 acp-genui-template 格式（可先导出查看结构）", "warning");
      return;
    }
    try {
      setBusy(true);
      setConflict(null);
      const out = await auth.client().genuiImport(editorWorkbench, { base: editorBase, template: parsed });
      const rb = out.rebound;
      const reboundNote = rb && (rb.dropped_actions.length || rb.dropped_queries.length)
        ? `（按当前权限降级：动作 ${rb.dropped_actions.join(",") || "-"}；查询 ${rb.dropped_queries.join(",") || "-"}）`
        : "";
      setPublishMsg(`已导入修订 ${out.revision}${reboundNote}`);
      const wb = await auth.client().genuiWorkbench(editorWorkbench);
      if (requestedWorkbench !== editorWorkbench) {
        setParams({ workbench: editorWorkbench }, { replace: true });
      }
      setWorkbench(editorWorkbench);
      setPlan(wb.plan);
      setRevision(wb.revision);
      setActive(wb.plan.home);
      setEditorBase(wb.revision);
      setEditorText(JSON.stringify(definitionOfPlan(wb.plan), null, 2));
      setSnapshots({});
      setSelected({});
      ui.toast(`已导入修订 ${out.revision}`, "success");
    } catch (err) {
      if (isApiError(err) && err.status === 409) {
        const p = err.problem;
        setConflict({
          detail: p.detail,
          current_revision: Number(p.current_revision ?? 0),
          diff: Array.isArray(p.diff) ? p.diff : [],
        });
        ui.toast("导入冲突", "warning", p.detail ?? "base 与当前修订不一致");
      } else {
        ui.toast("导入失败", "danger", errorDetail(err));
      }
    } finally {
      setBusy(false);
    }
  }

  function selectPage(page: string): void {
    setActive(page);
    const node = selectableNode(page);
    if (!node) return;
    const rows = rowsOf(node.binding);
    if (rows.length && !selected[page]) {
      setSelected((prev) => ({ ...prev, [page]: String(rows[0]?.id ?? "") }));
    }
  }

  function switchTemplate(id: string): void {
    setTemplateId(id);
    setWorkbench("");
    setParams(id === "sessions-approvals" ? {} : { template: id }, { replace: true });
  }

  async function startConfirm(decision: "approve" | "deny"): Promise<void> {
    if (!selectedRow) return;
    const intent = {
      operation: "approval.decide",
      resource_id: String(selectedRow.id ?? ""),
      expected_version: Number(selectedRow.version ?? 0),
      args: { approval_id: String(selectedRow.id ?? ""), decision },
    };
    try {
      setBusy(true);
      setPendingIntent(intent);
      setPendingConfirm(await auth.client().genuiConfirm(intent));
    } catch (err) {
      setPendingConfirm(null);
      setPendingIntent(null);
      ui.toast("确认请求被拒绝", "danger", errorDetail(err));
    } finally {
      setBusy(false);
    }
  }

  function cancelConfirm(): void {
    setPendingConfirm(null);
    setPendingIntent(null);
  }

  async function submitConfirmed(): Promise<void> {
    if (!pendingConfirm || !pendingIntent) return;
    try {
      setBusy(true);
      const receipt = await auth.client().genuiAct({
        ...pendingIntent,
        confirmation_id: pendingConfirm.confirmation_id,
      });
      setLastReceipt(receipt);
      ui.toast("已提交并生效", "success");
    } catch (err) {
      ui.toast("提交被拒绝", "danger", errorDetail(err));
    } finally {
      setPendingConfirm(null);
      setPendingIntent(null);
      setBusy(false);
      await refresh(true);
    }
  }

  const pageTitle = workbench ? workbench : templates.find((t) => t.id === templateId)?.title ?? "工作台";

  return (
    <div
      className="acp-page genui-workbench"
      data-testid="genui-workbench"
      data-theme={plan?.theme ?? "default"}
      data-active={active}
      data-revision={revision}
      data-projection={JSON.stringify(availableIntents)}
    >
      <header className="acp-page-head">
        <div>
          <h1>{pageTitle}</h1>
          <p className="acp-muted">
            定义驱动的工作台 · 主题 {plan?.theme ?? "-"} · 修订 {revision} · 只读刷新不调用模型
          </p>
        </div>
        <div className="genui-toolbar">
          {!workbench ? (
            <select
              className="acp-select"
              aria-label="选择模板"
              data-testid="genui-template"
              value={templateId}
              onChange={(e) => switchTemplate(e.target.value)}
            >
              {templates.map((tpl) => (
                <option key={tpl.id} value={tpl.id}>
                  {tpl.title}
                </option>
              ))}
            </select>
          ) : null}
          <button className="acp-button" type="button" disabled={loading} data-testid="genui-refresh" onClick={() => void refresh()}>
            刷新
          </button>
        </div>
      </header>

      {loadError ? (
        <p className="genui-error" role="alert" data-testid="genui-load-error">
          {loadError}
        </p>
      ) : null}

      {plan ? (
        <nav className="genui-nav" data-placement={plan.navigation.placement} aria-label="工作台导航">
          {plan.navigation.items.map((page, i) => (
            <button
              key={page}
              type="button"
              className={`genui-nav-item${page === active ? " active" : ""}`}
              data-testid={`genui-nav-${page}`}
              onClick={() => selectPage(page)}
            >
              {i + 1}. {page}
            </button>
          ))}
        </nav>
      ) : null}

      {plan ? (
        <div className="genui-body" data-narrow={narrow ? "true" : "false"}>
          {blocks.map((block, bi) => {
            switch (block.kind) {
              case "title":
                return (
                  <h2 key={bi} className="genui-section-title">
                    {block.text}
                  </h2>
                );
              case "text":
                return (
                  <p key={bi} className="genui-text">
                    {block.text}
                  </p>
                );
              case "metric":
                return (
                  <div key={bi} className="genui-metric">
                    <span className="genui-metric-label">{block.label}</span>
                    <strong className="genui-metric-value">{block.value}</strong>
                    <span className="genui-metric-unit">{block.unit}</span>
                  </div>
                );
              case "grid":
                return (
                  <div key={bi} className="genui-grid" style={{ gridTemplateColumns: `repeat(${block.cols}, minmax(0, 1fr))` }}>
                    {block.items.map((item, ii) =>
                      item.kind === "metric" ? (
                        <div key={ii} className="genui-metric">
                          <span className="genui-metric-label">{item.label}</span>
                          <strong className="genui-metric-value">{item.value}</strong>
                          <span className="genui-metric-unit">{item.unit}</span>
                        </div>
                      ) : item.kind === "text" ? (
                        <p key={ii} className="genui-text">
                          {item.text}
                        </p>
                      ) : null,
                    )}
                  </div>
                );
              case "table": {
                const view = viewRows(block.binding, block.rows);
                const keys = block.columns.map((c) => c.key);
                return (
                  <section key={bi} className="genui-block">
                    {block.title ? <h3>{block.title}</h3> : null}
                    {block.rows.length ? tableControls(block.binding, keys) : null}
                    {!block.rows.length ? (
                      <p className="acp-muted">(无条目)</p>
                    ) : narrow ? (
                      <ul className="genui-list" data-testid="genui-table-narrow">
                        {view.rows.map((row, idx) => (
                          <li
                            key={String(row.id)}
                            tabIndex={0}
                            role="option"
                            aria-selected={selected[active] === String(row.id)}
                            className={selected[active] === String(row.id) ? "selected" : ""}
                            data-testid={`genui-row-${String(row.id)}`}
                            onClick={() => setSelected((prev) => ({ ...prev, [active]: String(row.id ?? "") }))}
                            onKeyDown={(e) => onRowKey(e, view.rows, idx)}
                          >
                            {block.columns.map((col) => (
                              <div key={col.key}>
                                <span className="acp-muted">{col.label}: </span>
                                {String(row[col.key] ?? "")}
                                {col.unit ? ` ${col.unit}` : ""}
                              </div>
                            ))}
                          </li>
                        ))}
                      </ul>
                    ) : (
                      <table className="genui-table">
                        <thead>
                          <tr>
                            {block.columns.map((col) => (
                              <th key={col.key}>{col.label}</th>
                            ))}
                          </tr>
                        </thead>
                        <tbody>
                          {view.rows.map((row, idx) => (
                            <tr
                              key={String(row.id)}
                              tabIndex={0}
                              role="row"
                              aria-selected={selected[active] === String(row.id)}
                              className={selected[active] === String(row.id) ? "selected" : ""}
                              data-testid={`genui-row-${String(row.id)}`}
                              onClick={() => setSelected((prev) => ({ ...prev, [active]: String(row.id ?? "") }))}
                              onKeyDown={(e) => onRowKey(e, view.rows, idx)}
                            >
                              {block.columns.map((col) => (
                                <td key={col.key}>
                                  {String(row[col.key] ?? "")}
                                  {col.unit ? ` ${col.unit}` : ""}
                                </td>
                              ))}
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    )}
                  </section>
                );
              }
              case "list": {
                const view = viewRows(block.binding, block.rows);
                const keys = block.rows.length ? Object.keys(block.rows[0] ?? {}).sort() : [block.primary, block.secondary].filter(Boolean);
                return (
                  <section key={bi} className="genui-block">
                    {block.title ? <h3>{block.title}</h3> : null}
                    {block.rows.length ? tableControls(block.binding, keys) : null}
                    {!block.rows.length ? (
                      <p className="acp-muted">(无条目)</p>
                    ) : (
                      <ul className="genui-list">
                        {view.rows.map((row, idx) => (
                          <li
                            key={String(row.id)}
                            tabIndex={0}
                            role="option"
                            aria-selected={selected[active] === String(row.id)}
                            className={selected[active] === String(row.id) ? "selected" : ""}
                            data-testid={`genui-row-${String(row.id)}`}
                            onClick={() => setSelected((prev) => ({ ...prev, [active]: String(row.id ?? "") }))}
                            onKeyDown={(e) => onRowKey(e, view.rows, idx)}
                          >
                            <strong>{String(row[block.primary] ?? "")}</strong>
                            {block.secondary ? <span className="acp-muted"> {String(row[block.secondary] ?? "")}</span> : null}
                          </li>
                        ))}
                      </ul>
                    )}
                  </section>
                );
              }
              case "keyvalue":
                return (
                  <section key={bi} className="genui-block">
                    {block.title ? <h3>{block.title}</h3> : null}
                    {block.rows.map((row, ri) => (
                      <dl key={ri} className="genui-kv">
                        {Object.keys(row)
                          .sort()
                          .map((key) => (
                            <div key={key}>
                              <dt>{key}</dt>
                              <dd>{String(row[key] ?? "")}</dd>
                            </div>
                          ))}
                      </dl>
                    ))}
                  </section>
                );
              case "chart":
                return (
                  <section key={bi} className="genui-block">
                    <h3>{block.title}</h3>
                    {!block.bars.length ? (
                      <p className="acp-muted">(无数据)</p>
                    ) : (
                      block.bars.map((bar) => (
                        <div key={bar.label} className="genui-bar-row">
                          <span className="genui-bar-label">{bar.label}</span>
                          <span className="genui-bar" style={{ width: `${Math.min(100, bar.count * 12)}%` }} />
                          <span className="genui-bar-value">
                            {bar.count} {block.unit}
                          </span>
                        </div>
                      ))
                    )}
                  </section>
                );
              case "button":
                if (block.business) {
                  return (
                    <p key={bi} className="acp-muted">
                      [{block.label}]（动作走可信动作条）
                    </p>
                  );
                }
                return (
                  <button key={bi} className="acp-button" type="button" onClick={() => selectPage(block.page)}>
                    {block.label}
                  </button>
                );
              case "openui":
                return (
                  <div key={bi} className="genui-openui">
                    {block.lines.map((line, li) => (
                      <p key={li}>{line}</p>
                    ))}
                  </div>
                );
              case "openui-error":
                return (
                  <p key={bi} className="genui-error">
                    (OpenUI 内容无法解析，已安全退化: {block.preview})
                  </p>
                );
              default:
                return null;
            }
          })}

          <section className="genui-trusted" data-testid="genui-trusted">
            <h3>可信动作</h3>
            {!selectedRow ? (
              <p className="acp-muted">选择一条记录以查看可用动作。</p>
            ) : (
              <>
                <p className="acp-muted">
                  目标：{selectedBinding} / {String(selectedRow.id ?? "")}（版本 {String(selectedRow.version ?? 0)}）
                </p>
                {selectedBinding && plan.queries[selectedBinding] === "approvals.pending" ? (
                  !availableIntents.length ? (
                    <p className="acp-muted" data-testid="genui-no-actions">
                      当前凭据没有可提交的业务动作（只读）。
                    </p>
                  ) : (
                    <div className="genui-action-row">
                      <button className="acp-button" type="button" data-testid="genui-approve" disabled={busy} onClick={() => void startConfirm("approve")}>
                        批准
                      </button>
                      <button className="acp-button danger" type="button" data-testid="genui-deny" disabled={busy} onClick={() => void startConfirm("deny")}>
                        拒绝
                      </button>
                    </div>
                  )
                ) : null}
              </>
            )}

            {lastReceipt ? (
              <p className="genui-receipt" data-testid="genui-receipt" role="status">
                受理：{lastReceipt.operation} / {lastReceipt.resource_id} → {lastReceipt.outcome} {lastReceipt.decision ?? ""}
                （版本 {lastReceipt.resource?.version ?? "-"}）
              </p>
            ) : null}

            <section className="genui-editor" data-testid="genui-editor">
              <h4>编辑与发布（{editorWorkbench} · 当前修订 {revision}）</h4>
              {!editorOpen ? (
                <button className="acp-button" type="button" data-testid="genui-editor-open" onClick={openEditor}>
                  编辑 / 发布定义
                </button>
              ) : (
                <>
                  <div className="genui-action-row">
                    <label className="acp-muted">
                      base 修订
                      <input
                        className="acp-input"
                        type="number"
                        min={0}
                        data-testid="genui-editor-base"
                        value={editorBase}
                        onChange={(e) => setEditorBase(Number(e.target.value))}
                        style={{ width: 80, marginLeft: 6 }}
                      />
                    </label>
                    <button className="acp-button" type="button" data-testid="genui-publish" disabled={busy} onClick={() => void publishDefinition()}>
                      发布
                    </button>
                    <button className="acp-button" type="button" data-testid="genui-rollback" disabled={busy} onClick={() => void rollbackWorkbench()}>
                      回滚到上一修订
                    </button>
                    <button className="acp-button" type="button" data-testid="genui-export" disabled={busy} onClick={() => void exportTemplate()}>
                      导出模板
                    </button>
                    <button className="acp-button" type="button" data-testid="genui-import" disabled={busy} onClick={() => void importTemplate()}>
                      导入模板
                    </button>
                  </div>
                  <textarea
                    className="genui-editor-text"
                    data-testid="genui-editor-text"
                    aria-label="工作台定义 JSON"
                    rows={10}
                    value={editorText}
                    onChange={(e) => setEditorText(e.target.value)}
                  />
                  {publishMsg ? (
                    <p className="genui-receipt" data-testid="genui-publish-msg" role="status">
                      {publishMsg}
                    </p>
                  ) : null}
                  {conflict ? (
                    <div className="genui-conflict" data-testid="genui-conflict" role="alert">
                      <p>
                        <strong>修订冲突</strong>：base {editorBase}，当前修订 {conflict.current_revision}
                      </p>
                      <p className="acp-muted">{conflict.detail}</p>
                      <ul data-testid="genui-conflict-diff">
                        {conflict.diff.map((d, i) => (
                          <li key={i} data-testid="genui-conflict-row">
                            <code>{d.pointer}</code> <span className="acp-muted">{d.kind}</span>
                            {d.kind === "changed" ? (
                              <span className="acp-muted">
                                {" "}
                                {JSON.stringify(d.before)} → {JSON.stringify(d.after)}
                              </span>
                            ) : null}
                          </li>
                        ))}
                      </ul>
                      <button className="acp-button" type="button" data-testid="genui-reload-current" onClick={() => void loadCurrentRevision()}>
                        载入当前修订并重新应用
                      </button>
                    </div>
                  ) : null}
                </>
              )}
            </section>

            {pendingConfirm ? (
              <div className="genui-confirm" role="dialog" aria-label="确认动作" data-testid="genui-confirm">
                <h4>确认真实动作</h4>
                <p>
                  <strong>{pendingConfirm.summary.operation}</strong> → {pendingConfirm.summary.resource_kind}{" "}
                  {pendingConfirm.summary.resource_id}
                </p>
                <p className="acp-muted">参数：{pendingConfirm.summary.canonical_args}</p>
                <p className="acp-muted">期望版本：{pendingConfirm.summary.expected_version}</p>
                <p className="acp-muted">{pendingConfirm.summary.consequence}</p>
                <p className="acp-muted">确认有效期至：{pendingConfirm.summary.expires_at}</p>
                <div className="genui-action-row">
                  <button className="acp-button" type="button" data-testid="genui-confirm-submit" disabled={busy} onClick={() => void submitConfirmed()}>
                    确认提交
                  </button>
                  <button className="acp-button" type="button" data-testid="genui-confirm-cancel" onClick={cancelConfirm}>
                    取消
                  </button>
                </div>
              </div>
            ) : null}
          </section>
        </div>
      ) : null}
    </div>
  );
}
