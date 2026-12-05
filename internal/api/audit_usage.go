package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"acpprod/internal/ports"
)

// AuditAdmin is the append-only audit surface (D3). The runtime satisfies it.
// It is structural so api never imports the runtime implementation.
type AuditAdmin interface {
	AuditAppend(ctx context.Context, rec ports.AuditRecord) error
	AuditList(ctx context.Context, env ports.EnvScope, f ports.AuditFilter) ([]map[string]any, error)
}

// UsageAdmin is the usage_record aggregate surface (D3).
type UsageAdmin interface {
	UsageList(ctx context.Context, env ports.EnvScope, q ports.UsageQuery) ([]map[string]any, error)
}

// EventSubscriptionAdmin is the outbound callback subscription surface (P2).
type EventSubscriptionAdmin interface {
	EventSubscriptionCreate(ctx context.Context, env ports.EnvScope, in map[string]any) (map[string]any, error)
	EventSubscriptionList(ctx context.Context, env ports.EnvScope) ([]map[string]any, error)
	EventSubscriptionGet(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error)
	EventSubscriptionUpdate(ctx context.Context, env ports.EnvScope, id string, in map[string]any) (map[string]any, error)
	EventSubscriptionDelete(ctx context.Context, env ports.EnvScope, id string) error
	EventSubscriptionTest(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error)
	EventSubscriptionReplay(ctx context.Context, env ports.EnvScope, id string, in map[string]any) (map[string]any, error)
	EventSubscriptionDeliveries(ctx context.Context, env ports.EnvScope, id string) ([]map[string]any, error)
}

// statusWriter records the response status so the audit middleware can log the
// result of a write. It only wraps writes (SSE/WS reads bypass it entirely).
type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status = code
		w.wrote = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.wrote = true
	}
	return w.ResponseWriter.Write(b)
}

// auditActor is the stable, non-secret actor label used by every HTTP write.
// It hashes the credential rather than storing it.
func auditActor(r *http.Request) string { return "api_key:" + tokenID(r) }

// auditSurface distinguishes a native HTTP caller from the MCP bridge.
func auditSurface(r *http.Request) string {
	if r.Header.Get("X-ACP-Surface") == "mcp" {
		return "mcp"
	}
	return "http"
}

// recordAudit appends one audit row for a successful state-changing request. It
// is best-effort and bounded: a failed append never affects the response.
func (s *Server) recordAudit(r *http.Request, p ports.Principal, status int) {
	if s.deps.Audit == nil || status < 200 || status >= 300 {
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/v1/") {
		return
	}
	action := strings.ToLower(r.Method) + " " + r.URL.Path
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
	defer cancel()
	_ = s.deps.Audit.AuditAppend(ctx, ports.AuditRecord{
		WorkspaceID:   p.WorkspaceID,
		EnvironmentID: p.EnvironmentID,
		Surface:       auditSurface(r),
		Actor:         auditActor(r),
		Action:        action,
		Resource:      r.URL.Path,
		Result:        strconv.Itoa(status),
		UserAgent:     r.UserAgent(),
		RequestID:     requestIDFrom(r),
		CreatedAt:     s.deps.Now(),
	})
}

// recordConfigAudit appends the config-specific promotion event required by
// FR-ENV4 (in addition to the generic middleware row for applies). detail is
// stored as JSON object text: operator, source/target environment and a
// content-free diff summary. Document bodies and resolved secret values must
// never be passed here.
func (s *Server) recordConfigAudit(r *http.Request, action string, detail map[string]any) {
	if s.deps.Audit == nil {
		return
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		return
	}
	p, _ := principalFrom(r)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
	defer cancel()
	_ = s.deps.Audit.AuditAppend(ctx, ports.AuditRecord{
		WorkspaceID:   p.WorkspaceID,
		EnvironmentID: p.EnvironmentID,
		Surface:       auditSurface(r),
		Actor:         auditActor(r),
		Action:        action,
		Resource:      r.URL.Path,
		Result:        "200",
		UserAgent:     r.UserAgent(),
		RequestID:     requestIDFrom(r),
		Detail:        string(raw),
		CreatedAt:     s.deps.Now(),
	})
}

func (s *Server) handleListAudit(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "audit:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "audit"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Audit == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	q := r.URL.Query()
	limit := intParam(q.Get("limit"))
	items, err := s.deps.Audit.AuditList(r.Context(), envScope(p), ports.AuditFilter{
		Actor:    strings.TrimSpace(q.Get("actor")),
		Resource: strings.TrimSpace(q.Get("resource")),
		Action:   strings.TrimSpace(q.Get("action")),
		From:     parseTime(q.Get("from")),
		To:       parseTime(q.Get("to")),
		Before:   strings.TrimSpace(q.Get("before")),
		Limit:    limit,
	})
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	resp := map[string]any{"data": items, "next_cursor": ""}
	if len(items) == auditLimit(limit) {
		last := items[len(items)-1]
		ts, _ := last["created_at"].(string)
		id, _ := last["id"].(string)
		if ts != "" && id != "" {
			resp["next_cursor"] = ts + "|" + id
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// auditLimit mirrors the app-layer default/clamp so next_cursor is only
// emitted for a full page (a partial page is the end of the stream).
func auditLimit(v int) int {
	if v <= 0 || v > 1000 {
		return 200
	}
	return v
}

func (s *Server) handleListUsage(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "usage:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "usage"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Usage == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	q := r.URL.Query()
	items, err := s.deps.Usage.UsageList(r.Context(), envScope(p), ports.UsageQuery{
		GroupBy:   strings.TrimSpace(q.Get("group_by")),
		SessionID: strings.TrimSpace(q.Get("session_id")),
		AgentID:   strings.TrimSpace(q.Get("agent_id")),
		From:      parseTime(q.Get("from")),
		To:        parseTime(q.Get("to")),
		Limit:     intParam(q.Get("limit")),
	})
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": items})
}

func parseTime(v string) time.Time {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t
	}
	if t, err := time.Parse("2006-01-02", v); err == nil {
		return t
	}
	return time.Time{}
}

func intParam(v string) int {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return 0
	}
	return n
}
