package observer

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"acpprod/internal/ports"
)

// Check is one readiness probe.
type Check struct {
	Name string
	Fn   func(context.Context) error
}

// Health implements ports.Health and exposes /healthz, /readyz, /metrics.
// Liveness (healthz) is process-only; readiness (readyz) reflects dependencies
// such as db/migrations/required plugins (OB4).
type Health struct {
	mu      sync.Mutex
	checks  []Check
	timeout time.Duration
	ready   atomic.Bool
}

func NewHealth(checks ...Check) *Health {
	h := &Health{checks: checks, timeout: 2 * time.Second}
	for range checks {
		// pessimistic until first successful probe
	}
	return h
}

// AddChecks registers additional readiness probes. The assembly calls it once a
// runtime with its db/migration/plugin dependencies is attached (OB4).
func (h *Health) AddChecks(checks ...Check) {
	if len(checks) == 0 {
		return
	}
	h.mu.Lock()
	h.checks = append(h.checks, checks...)
	h.mu.Unlock()
}

// Check runs every probe with an independent timeout and aggregates status.
func (h *Health) Check(ctx context.Context) (ports.HealthReport, error) {
	h.mu.Lock()
	checks := append([]Check(nil), h.checks...)
	h.mu.Unlock()

	rep := ports.HealthReport{Status: "up", Checks: make(map[string]string, len(checks))}
	down := false
	for _, c := range checks {
		cctx, cancel := context.WithTimeout(ctx, h.timeout)
		err := c.Fn(cctx)
		cancel()
		if err != nil {
			rep.Checks[c.Name] = "down"
			down = true
		} else {
			rep.Checks[c.Name] = "up"
		}
	}
	if down {
		rep.Status = "down"
	}
	h.ready.Store(!down)
	return rep, nil
}

// Ready reports the last aggregated readiness, for write gating.
func (h *Health) Ready() bool { return h.ready.Load() }

func (h *Health) Healthz(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "ok\n")
}

func (h *Health) Readyz(w http.ResponseWriter, r *http.Request) {
	rep, _ := h.Check(r.Context())
	w.Header().Set("Content-Type", "application/json")
	if rep.Status == "up" {
		w.WriteHeader(http.StatusOK)
	} else {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	_ = json.NewEncoder(w).Encode(rep)
}

// Register mounts the liveness and readiness handlers on mux.
func (h *Health) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /healthz", h.Healthz)
	mux.HandleFunc("GET /readyz", h.Readyz)
}

// MetricsHandler serves Prometheus text for a Telemetry.
func (t *Telemetry) MetricsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = io.WriteString(w, t.RenderMetrics())
	})
}

// WriteGuard rejects writes with 503 problem+json while not ready (OB3).
func WriteGuard(ready func() bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ready != nil && isWrite(r.Method) && !ready() {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"type":"https://acp.prod/errors/service_unavailable","title":"Service unavailable","status":503,"code":"service_unavailable"}`)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isWrite(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}
