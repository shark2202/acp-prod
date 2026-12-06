// Package pluginhost implements the ACP PluginHost port
// (detailed-design/plugin-host.md): host builtin, source and process channel /
// notifier modules behind one interface, negotiate, manage lifecycle, isolate a
// crashing plugin, and upgrade at a safe point with rollback.
//
// It imports only the standard library, internal/platform/db and internal/ports.
package pluginhost

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

// Options configures the plugin host.
type Options struct {
	DB     *db.DB
	Events ports.EventLog
	Now    func() time.Time
	// Env is the single runtime's workspace/environment scope for installs.
	Env ports.EnvScope
	// RuntimeVersion is compared against a manifest's min_runtime_version (PL2).
	RuntimeVersion string
	// SafePoint reports whether no turn is in flight (PL4). nil means always safe.
	SafePoint func(ctx context.Context) bool
	// UpgradeTimeout bounds the wait for a safe point (<=0 uses 30s).
	UpgradeTimeout time.Duration
}

// Host implements ports.PluginHost.
type Host struct {
	opt Options

	mu       sync.RWMutex
	registry map[string]func() ports.ChannelModule // builtin/source factories by key
	hosted   map[ports.PluginID]*hosted
}

var _ ports.PluginHost = (*Host)(nil)

// New builds a plugin host.
func New(opt Options) *Host {
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.UpgradeTimeout <= 0 {
		opt.UpgradeTimeout = 30 * time.Second
	}
	return &Host{
		opt:      opt,
		registry: make(map[string]func() ports.ChannelModule),
		hosted:   make(map[ports.PluginID]*hosted),
	}
}

// RegisterBuiltin makes an in-process module available to builtin/source
// plugins. new is a factory so each Start gets a fresh instance.
func (h *Host) RegisterBuiltin(key string, new func() ports.ChannelModule) {
	h.mu.Lock()
	h.registry[key] = new
	h.mu.Unlock()
}

// Close stops every running plugin. The composition root calls it at shutdown so
// no child process outlives the runtime.
func (h *Host) Close() {
	h.mu.Lock()
	ids := make([]ports.PluginID, 0, len(h.hosted))
	for id := range h.hosted {
		ids = append(ids, id)
	}
	h.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, id := range ids {
		_ = h.Stop(ctx, id, "shutdown")
	}
}

// Module returns the running module for an installed plugin, so the assembly can
// register it with the channel host.
func (h *Host) Module(id ports.PluginID) (ports.ChannelModule, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	m, ok := h.hosted[id]
	return m, ok
}

// --- PluginHost -------------------------------------------------------------

// Install validates and persists a plugin manifest; process entrypoints are
// recorded but not executed (design §4).
func (h *Host) Install(ctx context.Context, spec ports.PluginSpec) (ports.PluginID, error) {
	if err := h.validate(spec); err != nil {
		return "", err
	}
	if spec.Integration != "process" {
		h.mu.RLock()
		_, ok := h.registry[spec.Key]
		h.mu.RUnlock()
		if !ok {
			return "", &ports.Error{Code: "plugin_invalid", Message: "no builtin/source module registered: " + spec.Key, HTTPStatus: 422}
		}
	}
	ep, _ := json.Marshal(spec.Entrypoint)
	caps, _ := json.Marshal(spec.Config)
	id := newID("plg_")
	now := nowRFC(h.opt.Now)
	_, err := h.opt.DB.ExecContext(ctx,
		`INSERT INTO plugin (id, key, workspace_id, environment_id, kind, integration, version,
		                     protocol, entrypoint, capabilities, status, enabled, generation, created_at, updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?, 'registered', 1, 1, ?, ?)`,
		id, spec.Key, h.opt.Env.WorkspaceID, h.opt.Env.EnvironmentID, spec.Kind, spec.Integration,
		nullable(spec.Version), channelProtocol, string(ep), string(caps), now, now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return "", &ports.Error{Code: "plugin_name_conflict", Message: "plugin key already installed", HTTPStatus: 409}
		}
		return "", err
	}
	return ports.PluginID(id), nil
}

// UpdateNotifier updates the mutable spec (integration, version, entrypoint and
// capabilities) of an existing kind=notifier row. It is the plugins.json
// re-apply path: the row identity (workspace/environment/key/kind) never
// changes, and a non-notifier row still reports plugin_name_conflict so channel
// and builtin conflict behavior is preserved. The live set is reconciled by the
// caller's subsequent RefreshNotifiers, which fingerprints version+entrypoint+
// capabilities and respawns only when they changed.
func (h *Host) UpdateNotifier(ctx context.Context, spec ports.PluginSpec) (ports.PluginID, error) {
	if err := h.validate(spec); err != nil {
		return "", err
	}
	var (
		id   string
		kind string
	)
	err := h.opt.DB.QueryRowContext(ctx,
		`SELECT id, kind FROM plugin WHERE workspace_id=? AND environment_id=? AND key=?`,
		h.opt.Env.WorkspaceID, h.opt.Env.EnvironmentID, spec.Key).Scan(&id, &kind)
	if errors.Is(err, sql.ErrNoRows) {
		return "", &ports.Error{Code: "plugin_name_conflict", Message: "plugin key is not installed", HTTPStatus: 409}
	}
	if err != nil {
		return "", err
	}
	if kind != "notifier" || spec.Kind != "notifier" {
		return "", &ports.Error{Code: "plugin_name_conflict", Message: "plugin key is not a notifier row", HTTPStatus: 409}
	}
	ep, _ := json.Marshal(spec.Entrypoint)
	caps, _ := json.Marshal(spec.Config)
	if _, err := h.opt.DB.ExecContext(ctx,
		`UPDATE plugin SET integration=?, version=?, entrypoint=?, capabilities=?,
		        generation=generation+1, updated_at=?
		  WHERE id=?`,
		spec.Integration, nullable(spec.Version), string(ep), string(caps), nowRFC(h.opt.Now), id); err != nil {
		return "", err
	}
	return ports.PluginID(id), nil
}

// Start negotiates and starts a plugin. A process plugin is spawned with a
// filtered environment; a failed negotiation marks it failed and isolates the
// failure to this plugin.
func (h *Host) Start(ctx context.Context, id ports.PluginID) error {
	row, err := h.load(ctx, string(id))
	if err != nil {
		return err
	}
	spec := rowToSpec(row)
	m, err := h.build(spec, id)
	if err != nil {
		h.setStatus(ctx, string(id), "failed")
		h.emit(ctx, row, "plugin.crashed", map[string]any{"plugin_id": string(id), "code": "plugin_crashed"})
		return &ports.Error{Code: "plugin_crashed", Message: err.Error(), HTTPStatus: 502}
	}
	if _, err := m.Hello(ctx); err != nil {
		h.setStatus(ctx, string(id), "failed")
		h.emit(ctx, row, "plugin.crashed", map[string]any{"plugin_id": string(id), "code": "plugin_crashed"})
		return &ports.Error{Code: "plugin_crashed", Message: "negotiation failed: " + err.Error(), HTTPStatus: 502}
	}
	if err := m.Start(ctx, ports.BindingConfig{ChannelID: spec.Key, Config: spec.Config}); err != nil {
		h.setStatus(ctx, string(id), "failed")
		_ = m.Stop(ctx, "start_failed")
		h.emit(ctx, row, "plugin.crashed", map[string]any{"plugin_id": string(id), "code": "channel_start_failed"})
		return &ports.Error{Code: "channel_start_failed", Message: err.Error(), HTTPStatus: 502}
	}
	h.mu.Lock()
	h.hosted[id] = m
	h.mu.Unlock()
	h.setStatus(ctx, string(id), "running")
	h.emit(ctx, row, "plugin.started", map[string]any{"plugin_id": string(id), "version": spec.Version})
	return nil
}

// Stop drains and stops a plugin.
func (h *Host) Stop(ctx context.Context, id ports.PluginID, reason string) error {
	row, err := h.load(ctx, string(id))
	if err != nil {
		return err
	}
	h.mu.Lock()
	m := h.hosted[id]
	delete(h.hosted, id)
	h.mu.Unlock()
	if m != nil {
		_ = m.Stop(ctx, reason)
	}
	h.setStatus(ctx, string(id), "stopped")
	h.emit(ctx, row, "plugin.stopped", map[string]any{"plugin_id": string(id), "reason": reason})
	return nil
}

// Upgrade swaps a running plugin's implementation at a safe point (no in-flight
// turn). The new implementation is built and negotiated first; only on success
// is it swapped in and the old one stopped. A build/negotiation failure leaves
// the old version running (rollback).
func (h *Host) Upgrade(ctx context.Context, id ports.PluginID, spec ports.PluginSpec) error {
	if err := h.validate(spec); err != nil {
		return err
	}
	row, err := h.load(ctx, string(id))
	if err != nil {
		return err
	}
	h.mu.RLock()
	m := h.hosted[id]
	h.mu.RUnlock()
	if m == nil {
		return &ports.Error{Code: "plugin_not_running", Message: "plugin must be running to upgrade", HTTPStatus: 409}
	}
	if err := h.waitSafePoint(ctx); err != nil {
		h.emit(ctx, row, "plugin.upgrade_blocked", map[string]any{"plugin_id": string(id), "code": "safe_point_timeout"})
		return err
	}
	newInner, err := h.buildInner(spec, id)
	if err != nil || newInner == nil {
		h.emit(ctx, row, "plugin.upgrade_failed", map[string]any{"plugin_id": string(id), "code": "plugin_upgrade_failed"})
		return &ports.Error{Code: "plugin_upgrade_failed", Message: "new version failed to build", HTTPStatus: 502}
	}
	// Negotiate the new instance before touching the live one.
	if _, err := newInner.Hello(ctx); err != nil {
		_ = newInner.Stop(ctx, "hello_failed")
		h.emit(ctx, row, "plugin.upgrade_failed", map[string]any{"plugin_id": string(id), "code": "plugin_upgrade_failed"})
		return &ports.Error{Code: "plugin_upgrade_failed", Message: "new version failed negotiation", HTTPStatus: 502}
	}
	old := m.currentInner()
	m.setInner(newInner)
	m.rebind()
	if err := newInner.Start(ctx, ports.BindingConfig{ChannelID: spec.Key, Config: spec.Config}); err != nil {
		// Roll back to the old implementation, which was never stopped.
		m.setInner(old)
		m.rebind()
		_ = newInner.Stop(ctx, "start_failed")
		h.emit(ctx, row, "plugin.upgrade_failed", map[string]any{"plugin_id": string(id), "code": "plugin_upgrade_failed"})
		return &ports.Error{Code: "plugin_upgrade_failed", Message: "new version failed to start; rolled back", HTTPStatus: 502}
	}
	if old != nil {
		_ = old.Stop(ctx, "upgrade")
	}
	m.setSpec(spec)
	h.persistSpec(ctx, string(id), spec)
	h.emit(ctx, row, "plugin.upgraded", map[string]any{"plugin_id": string(id), "version": spec.Version})
	return nil
}

// Health reports a plugin's module health; a dead process reports failed.
func (h *Host) Health(ctx context.Context, id ports.PluginID) (ports.ModuleHealth, error) {
	h.mu.RLock()
	m := h.hosted[id]
	h.mu.RUnlock()
	if m != nil {
		return m.Health(ctx)
	}
	row, err := h.load(ctx, string(id))
	if err != nil {
		return ports.ModuleHealth{}, err
	}
	return ports.ModuleHealth{Status: map[string]string{"running": "healthy", "failed": "failed"}[row.status]}, nil
}

// build constructs a hosted wrapper, whose backing implementation can be
// swapped at upgrade time. It is only registered as live once Start succeeds.
func (h *Host) build(spec ports.PluginSpec, id ports.PluginID) (*hosted, error) {
	inner, err := h.buildInner(spec, id)
	if err != nil {
		return nil, err
	}
	return newHosted(id, spec, inner), nil
}

func (h *Host) buildInner(spec ports.PluginSpec, id ports.PluginID) (ports.ChannelModule, error) {
	if spec.Integration == "process" {
		return newProcClient(spec, h.crashHandler(id)), nil
	}
	h.mu.RLock()
	factory := h.registry[spec.Key]
	h.mu.RUnlock()
	if factory == nil {
		return nil, &ports.Error{Code: "plugin_invalid", Message: "no module for " + spec.Key, HTTPStatus: 422}
	}
	return factory(), nil
}

// crashHandler flips a crashed plugin to failed without affecting the host or
// other plugins (PL1 isolation).
func (h *Host) crashHandler(id ports.PluginID) func() {
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		h.setStatus(ctx, string(id), "failed")
		if row, err := h.load(ctx, string(id)); err == nil {
			h.emit(ctx, row, "plugin.crashed", map[string]any{"plugin_id": string(id), "code": "plugin_crashed"})
		}
	}
}

// --- validation -------------------------------------------------------------

func (h *Host) validate(spec ports.PluginSpec) error {
	if strings.TrimSpace(spec.Key) == "" || strings.TrimSpace(spec.Kind) == "" {
		return &ports.Error{Code: "plugin_invalid", Message: "key and kind are required", HTTPStatus: 422}
	}
	switch spec.Integration {
	case "builtin", "source", "process":
	default:
		return &ports.Error{Code: "plugin_invalid", Message: "integration must be builtin|source|process", HTTPStatus: 422}
	}
	if spec.Integration == "process" && len(spec.Entrypoint) == 0 {
		return &ports.Error{Code: "plugin_invalid", Message: "process plugin requires entrypoint argv", HTTPStatus: 422}
	}
	if v, _ := spec.Config["min_runtime_version"].(string); v != "" && !versionAtLeast(h.opt.RuntimeVersion, v) {
		return &ports.Error{
			Code:       "version_mismatch",
			Message:    "runtime " + h.opt.RuntimeVersion + " < min_runtime_version " + v,
			HTTPStatus: 422,
		}
	}
	return nil
}

func (h *Host) waitSafePoint(ctx context.Context) error {
	if h.opt.SafePoint == nil {
		return nil
	}
	deadline := h.opt.Now().Add(h.opt.UpgradeTimeout)
	for {
		if h.opt.SafePoint(ctx) {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if h.opt.Now().After(deadline) {
			return &ports.Error{Code: "plugin_upgrade_failed", Message: "safe point not reached in time", HTTPStatus: 409}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// --- persistence ------------------------------------------------------------

type pluginRow struct {
	id          string
	key         string
	kind        string
	integration string
	version     string
	entrypoint  string
	caps        string
	status      string
}

func (h *Host) load(ctx context.Context, id string) (pluginRow, error) {
	var (
		r          pluginRow
		ver, ep    sql.NullString
		caps       sql.NullString
		kind, intr string
	)
	err := h.opt.DB.QueryRowContext(ctx,
		`SELECT id, key, kind, integration, COALESCE(version,''), COALESCE(entrypoint,''), COALESCE(capabilities,''), status
		   FROM plugin WHERE id=? AND workspace_id=? AND environment_id=?`,
		id, h.opt.Env.WorkspaceID, h.opt.Env.EnvironmentID).
		Scan(&r.id, &r.key, &kind, &intr, &ver, &ep, &caps, &r.status)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ports.ErrNotFound
	}
	if err != nil {
		return r, err
	}
	r.kind, r.integration = kind, intr
	r.version, r.entrypoint, r.caps = ver.String, ep.String, caps.String
	return r, nil
}

func rowToSpec(r pluginRow) ports.PluginSpec {
	var ep []string
	_ = json.Unmarshal([]byte(r.entrypoint), &ep)
	cfg := map[string]any{}
	_ = json.Unmarshal([]byte(r.caps), &cfg)
	return ports.PluginSpec{Key: r.key, Kind: r.kind, Integration: r.integration, Version: r.version, Entrypoint: ep, Config: cfg}
}

func (h *Host) persistSpec(ctx context.Context, id string, spec ports.PluginSpec) {
	ep, _ := json.Marshal(spec.Entrypoint)
	caps, _ := json.Marshal(spec.Config)
	_, _ = h.opt.DB.ExecContext(ctx,
		`UPDATE plugin SET version=?, entrypoint=?, capabilities=?, generation=generation+1, updated_at=? WHERE id=?`,
		nullable(spec.Version), string(ep), string(caps), nowRFC(h.opt.Now), id)
}

func (h *Host) setStatus(ctx context.Context, id, status string) {
	_, _ = h.opt.DB.ExecContext(ctx,
		`UPDATE plugin SET status=?, updated_at=? WHERE id=?`, status, nowRFC(h.opt.Now), id)
}

// --- admin projections ------------------------------------------------------

// Get returns a plugin projection for the admin API.
func (h *Host) Get(ctx context.Context, id string) (map[string]any, error) {
	r, err := h.load(ctx, id)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id": r.id, "key": r.key, "kind": r.kind, "integration": r.integration,
		"version": r.version, "status": r.status,
	}, nil
}

// List lists plugins in scope.
func (h *Host) List(ctx context.Context, limit int) ([]map[string]any, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	rows, err := h.opt.DB.QueryContext(ctx,
		`SELECT id, key, kind, integration, COALESCE(version,''), status
		   FROM plugin WHERE workspace_id=? AND environment_id=? ORDER BY created_at ASC LIMIT ?`,
		h.opt.Env.WorkspaceID, h.opt.Env.EnvironmentID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var id, key, kind, integration, ver, status string
		if err := rows.Scan(&id, &key, &kind, &integration, &ver, &status); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{
			"id": id, "key": key, "kind": kind, "integration": integration, "version": ver, "status": status,
		})
	}
	return out, rows.Err()
}

// --- helpers ----------------------------------------------------------------

func (h *Host) emit(ctx context.Context, row pluginRow, typ string, data map[string]any) {
	if h.opt.Events == nil {
		return
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_, _ = h.opt.Events.Append(cctx, []ports.Event{{
		WorkspaceID: h.opt.Env.WorkspaceID, EnvironmentID: h.opt.Env.EnvironmentID, Type: typ, Data: data,
	}})
}

func versionAtLeast(have, want string) bool {
	w := parseVer(want)
	hv := parseVer(have)
	for i := 0; i < 3; i++ {
		if hv[i] != w[i] {
			return hv[i] > w[i]
		}
	}
	return true
}

func parseVer(s string) [3]int {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		s = s[:i]
	}
	var out [3]int
	for i, p := range strings.Split(s, ".") {
		if i >= 3 {
			break
		}
		out[i], _ = strconv.Atoi(p)
	}
	return out
}

func nowRFC(now func() time.Time) string { return now().UTC().Format(time.RFC3339) }

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func newID(prefix string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("pluginhost: entropy source failed: " + err.Error())
	}
	return prefix + hex.EncodeToString(b[:])
}
