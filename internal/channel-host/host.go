// Package channelhost implements the ACP ChannelHost and ChannelModule ports
// (detailed-design/channel-host.md): one logical interface across the builtin,
// source and process forms; inbound -> binding -> dedup -> turn injection; and
// ordered, bounded, per-binding outbound queues that isolate a slow or failing
// channel from the rest.
//
// It imports only the standard library, internal/platform/db and internal/ports.
package channelhost

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

// Injector enqueues a turn into a resident session. The supervisor satisfies it.
type Injector interface {
	Prompt(ctx context.Context, sessionID string, in ports.TurnInput) (ports.TurnID, error)
}

// Options configures the channel host.
type Options struct {
	DB          *db.DB
	Events      ports.EventLog
	Injector    Injector
	Idempotency ports.IdempotencyStore
	Now         func() time.Time
	// QueueSize bounds each binding's outbound queue (<=0 uses 256).
	QueueSize int
}

// Host implements ports.ChannelHost.
type Host struct {
	opt  Options
	ctx  context.Context
	stop context.CancelFunc

	mu      sync.Mutex
	modules map[string]ports.ChannelModule // keyed by Manifest().Key
	workers map[string]*worker             // keyed by binding id
	subs    map[string]subEntry            // keyed by binding id
	seen    map[string]struct{}            // in-process dedup fallback
	seenQ   []string
}

type subEntry struct {
	cancel    context.CancelFunc
	channelID string
}

var _ ports.ChannelHost = (*Host)(nil)

// New builds a channel host over the shared database.
func New(opt Options) *Host {
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.QueueSize <= 0 {
		opt.QueueSize = 256
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Host{
		opt:     opt,
		ctx:     ctx,
		stop:    cancel,
		modules: make(map[string]ports.ChannelModule),
		workers: make(map[string]*worker),
		subs:    make(map[string]subEntry),
		seen:    make(map[string]struct{}),
	}
}

// Close stops every subscription and outbound worker.
func (h *Host) Close() {
	h.stop()
	h.mu.Lock()
	for _, s := range h.subs {
		s.cancel()
	}
	for _, w := range h.workers {
		close(w.stop)
	}
	h.mu.Unlock()
}

// Register implements ports.ChannelHost. The module is keyed by its manifest key,
// which is the channel key/plugin name used to resolve a channel row.
func (h *Host) Register(ctx context.Context, m ports.ChannelModule) error {
	if m == nil {
		return validation("module is required", "/module")
	}
	key := m.Manifest().Key
	if key == "" {
		return validation("module manifest key is required", "/manifest/key")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.modules[key]; ok {
		return &ports.Error{Code: "channel_conflict", Message: "module already registered: " + key, HTTPStatus: 409}
	}
	h.modules[key] = m
	return nil
}

// Unregister removes the module registered under key, if any. It never closes a
// live subscription or outbound worker: a running channel whose module
// disappeared fails its next start/send with channel_module_missing, so one
// plugin leaving cannot crash the host or other channels (FR-C8).
func (h *Host) Unregister(key string) {
	if key == "" {
		return
	}
	h.mu.Lock()
	delete(h.modules, key)
	h.mu.Unlock()
}

// managedModule is implemented by modules whose spawn/hello/start/stop lifecycle
// belongs to another host (the plugin host for process-form plugins). The
// channel host only attaches routing to the live instance; starting it again
// here would spawn a second child (FR-C8).
type managedModule interface{ Managed() bool }

func isManaged(m ports.ChannelModule) bool {
	mm, ok := m.(managedModule)
	return ok && mm.Managed()
}

// Start implements ports.ChannelHost: it negotiates and starts the channel's
// module, then subscribes to every active binding of the channel. A managed
// module was already negotiated and started by its owning host, so Start only
// checks its health and attaches routing.
func (h *Host) Start(ctx context.Context, channelID string) error {
	ch, err := h.loadChannel(ctx, channelID)
	if err != nil {
		return err
	}
	mod := h.moduleFor(ch)
	if mod == nil {
		return &ports.Error{Code: "channel_module_missing", Message: "no module registered for channel", HTTPStatus: 503}
	}
	manifest := mod.Manifest()
	if manifest.Kind != "" && manifest.Kind != "channel" {
		return validation("module kind must be channel", "/manifest/kind")
	}
	if isManaged(mod) {
		if hl, err := mod.Health(ctx); err != nil {
			h.setChannelStatus(ctx, ch.id, "failed")
			return &ports.Error{Code: "channel_start_failed", Message: "plugin health check failed: " + err.Error(), HTTPStatus: 502}
		} else if hl.Status == "failed" {
			h.setChannelStatus(ctx, ch.id, "failed")
			return &ports.Error{Code: "channel_start_failed", Message: "plugin is not healthy", HTTPStatus: 502}
		}
	} else {
		if _, err := mod.Hello(ctx); err != nil {
			h.setChannelStatus(ctx, ch.id, "failed")
			return &ports.Error{Code: "channel_start_failed", Message: err.Error(), HTTPStatus: 502}
		}
		if err := mod.Start(ctx, ports.BindingConfig{ChannelID: ch.id, Config: ch.config}); err != nil {
			h.setChannelStatus(ctx, ch.id, "failed")
			return &ports.Error{Code: "channel_start_failed", Message: err.Error(), HTTPStatus: 502}
		}
	}
	h.setChannelStatus(ctx, ch.id, "running")
	h.emit(ctx, ch, "channel.started", map[string]any{"channel_id": ch.id})
	h.bindSubscriptions(ctx, ch)
	return nil
}

// Stop implements ports.ChannelHost. A managed module keeps running: its
// lifecycle is owned by the plugin host, so stopping a channel only detaches
// routing.
func (h *Host) Stop(ctx context.Context, channelID string, reason string) error {
	ch, err := h.loadChannel(ctx, channelID)
	if err != nil {
		return err
	}
	h.unsubscribeChannel(ch.id)
	if mod := h.moduleFor(ch); mod != nil && !isManaged(mod) {
		_ = mod.Stop(ctx, reason)
	}
	h.setChannelStatus(ctx, ch.id, "stopped")
	h.emit(ctx, ch, "channel.stopped", map[string]any{"channel_id": ch.id, "reason": reason})
	return nil
}

// Ingest implements ports.ChannelHost: resolve binding, dedup by
// (binding_id, platform_message_id), and inject one turn (design §4).
func (h *Host) Ingest(ctx context.Context, in ports.Inbound) error {
	b, err := h.loadBinding(ctx, in.BindingRef)
	if err != nil {
		h.emitRef(ctx, in.BindingRef, "channel.rejected", map[string]any{"binding_id": in.BindingRef.BindingID, "code": codeOf(err)})
		return err
	}
	ch, err := h.loadChannel(ctx, b.channelID)
	if err != nil {
		return err
	}
	if ch.direction == "outbound_only" {
		// C5: a one-way channel is never a reply/inbound entry point.
		h.emit(ctx, ch, "channel.rejected", map[string]any{"binding_id": b.id, "code": "channel_one_way"})
		return &ports.Error{Code: "channel_one_way", Message: "channel is outbound-only", HTTPStatus: 422}
	}
	if b.status != "active" {
		h.emit(ctx, ch, "channel.rejected", map[string]any{"binding_id": b.id, "code": "channel_rejected"})
		return &ports.Error{Code: "channel_rejected", Message: "binding is not active", HTTPStatus: 403}
	}
	if len(b.allowlist) > 0 {
		sender := metaStr(in.Meta, "sender")
		if !contains(b.allowlist, sender) {
			h.emit(ctx, ch, "channel.rejected", map[string]any{"binding_id": b.id, "code": "channel_rejected"})
			return &ports.Error{Code: "channel_rejected", Message: "sender not in allowlist", HTTPStatus: 403}
		}
	}
	// C2: dedup by (binding_id, platform_message_id).
	dup, err := h.markSeen(ctx, b, in)
	if err != nil {
		return err
	}
	if dup {
		return nil
	}
	if h.opt.Injector == nil {
		return &ports.Error{Code: "channel_ingest_unavailable", Message: "no injector wired", HTTPStatus: 503}
	}
	_, err = h.opt.Injector.Prompt(ctx, b.sessionID, ports.TurnInput{
		Text:           in.Text,
		Source:         "channel",
		IdempotencyKey: "channel:" + b.id + ":" + in.PlatformMessageID,
		TraceID:        in.PlatformMessageID,
	})
	if err != nil {
		h.abandonSeen(ctx, b, in)
		return err
	}
	_, _ = h.opt.DB.ExecContext(ctx,
		`UPDATE channel_binding SET last_inbound_at=?, updated_at=? WHERE id=?`,
		nowRFC(h.opt.Now), nowRFC(h.opt.Now), b.id)
	preview := in.Text
	if len(preview) > 120 {
		preview = preview[:120]
	}
	h.emit(ctx, ch, "channel.inbound", map[string]any{
		"binding_id":          b.id,
		"channel_id":          ch.id,
		"sender":              metaStr(in.Meta, "sender"),
		"platform_message_id": in.PlatformMessageID,
		"text_preview":        preview,
	})
	return nil
}

// outKind is the closed set of 5 ordered outbound kinds (C3).
var outKinds = map[string]bool{
	"message": true, "question": true, "error": true, "files": true, "idle": true,
}

// Deliver implements ports.ChannelHost: it normalizes to one of 5 kinds and
// enqueues onto the binding's ordered, bounded queue. It never blocks the caller
// and never blocks the agent (C3).
func (h *Host) Deliver(ctx context.Context, out ports.Outbound) error {
	if !outKinds[out.Kind] {
		return validation("kind must be one of message|question|error|files|idle", "/kind")
	}
	b, err := h.loadBinding(ctx, out.BindingRef)
	if err != nil {
		return err
	}
	ch, err := h.loadChannel(ctx, b.channelID)
	if err != nil {
		return err
	}
	if b.direction == "inbound" {
		return &ports.Error{Code: "channel_one_way", Message: "binding is inbound-only", HTTPStatus: 422}
	}
	w := h.workerFor(b)
	h.enqueue(ctx, ch, w, out)
	return nil
}

// --- outbound worker: per binding, ordered and bounded ----------------------

type outItem struct {
	kind string
	text string
	meta map[string]any
	seq  uint64
}

type worker struct {
	mu      sync.Mutex
	items   []outItem
	max     int
	seq     uint64
	wake    chan struct{}
	stop    chan struct{}
	binding bindingRow
	host    *Host
}

func (h *Host) workerFor(b bindingRow) *worker {
	h.mu.Lock()
	defer h.mu.Unlock()
	if w, ok := h.workers[b.id]; ok {
		return w
	}
	w := &worker{
		max:     h.opt.QueueSize,
		wake:    make(chan struct{}, 1),
		stop:    make(chan struct{}),
		binding: b,
		host:    h,
	}
	h.workers[b.id] = w
	go w.run()
	return w
}

func (h *Host) enqueue(ctx context.Context, ch channelRow, w *worker, out ports.Outbound) {
	w.mu.Lock()
	w.seq++
	seq := w.seq
	var dropped []uint64
	for len(w.items) >= w.max {
		dropped = append(dropped, w.items[0].seq)
		w.items = w.items[1:]
	}
	w.items = append(w.items, outItem{kind: out.Kind, text: out.Text, meta: out.Meta, seq: seq})
	w.mu.Unlock()
	// C3: overflow is explicit (channel.dropped) and drops oldest, never blocks.
	for _, d := range dropped {
		h.emit(ctx, ch, "channel.dropped", map[string]any{
			"binding_id": w.binding.id, "gap_from": d, "gap_to": d,
		})
	}
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *worker) run() {
	for {
		w.mu.Lock()
		if len(w.items) == 0 {
			w.mu.Unlock()
			select {
			case <-w.wake:
				continue
			case <-w.stop:
				return
			}
		}
		it := w.items[0]
		w.items = w.items[1:]
		w.mu.Unlock()

		ch, err := w.host.loadChannel(context.Background(), w.binding.channelID)
		if err != nil {
			continue
		}
		mod := w.host.moduleFor(ch)
		if mod == nil {
			w.host.emit(context.Background(), ch, "channel.error", map[string]any{"channel_id": ch.id, "code": "channel_module_missing"})
			continue
		}
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, serr := mod.Send(cctx, ports.Outbound{
			BindingRef: ports.BindingRef{BindingID: w.binding.id, ChannelID: w.binding.channelID},
			Kind:       it.kind, Text: it.text, Meta: it.meta,
		})
		cancel()
		if serr != nil {
			// A failing channel records its own error; other bindings' workers
			// are independent, so the failure never spreads (C8).
			w.host.emit(context.Background(), ch, "channel.error", map[string]any{"channel_id": ch.id, "code": codeOf(serr)})
			continue
		}
		_, _ = w.host.opt.DB.ExecContext(context.Background(),
			`UPDATE channel_binding SET last_outbound_at=?, updated_at=? WHERE id=?`,
			nowRFC(w.host.opt.Now), nowRFC(w.host.opt.Now), w.binding.id)
		w.host.emit(context.Background(), ch, "channel.outbound", map[string]any{
			"binding_id": w.binding.id, "kind": it.kind, "seq": it.seq,
		})
	}
}

// --- subscriptions: module inbound -> Ingest --------------------------------

func (h *Host) bindSubscriptions(ctx context.Context, ch channelRow) {
	bindings, err := h.activeBindings(ctx, ch.id)
	if err != nil {
		return
	}
	mod := h.moduleFor(ch)
	if mod == nil {
		return
	}
	for _, b := range bindings {
		h.mu.Lock()
		if _, ok := h.subs[b.id]; ok {
			h.mu.Unlock()
			continue
		}
		sctx, cancel := context.WithCancel(h.ctx)
		h.subs[b.id] = subEntry{cancel: cancel, channelID: ch.id}
		h.mu.Unlock()
		ref := ports.BindingRef{BindingID: b.id, ChannelID: ch.id, WorkspaceID: b.workspaceID, EnvironmentID: b.environmentID}
		chCh, serr := mod.Subscribe(sctx, ref)
		if serr != nil {
			continue
		}
		go func(bindingID string, in <-chan ports.Inbound) {
			for {
				select {
				case <-sctx.Done():
					return
				case msg, ok := <-in:
					if !ok {
						return
					}
					if msg.BindingRef.BindingID == "" {
						msg.BindingRef.BindingID = bindingID
					}
					iCtx, c := context.WithTimeout(sctx, 10*time.Second)
					_ = h.Ingest(iCtx, msg)
					c()
				}
			}
		}(b.id, chCh)
	}
}

func (h *Host) unsubscribeChannel(channelID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, s := range h.subs {
		if s.channelID == channelID {
			s.cancel()
			delete(h.subs, id)
		}
	}
}

func (h *Host) activeBindings(ctx context.Context, channelID string) ([]bindingRow, error) {
	rows, err := h.opt.DB.QueryContext(ctx,
		`SELECT id, workspace_id, environment_id, channel_id, session_id, target, direction, status,
		        COALESCE(allowlist,''), last_inbound_at, last_outbound_at
		   FROM channel_binding WHERE channel_id=? AND status='active'`, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []bindingRow
	for rows.Next() {
		b, err := scanBinding(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// --- dedup ------------------------------------------------------------------

func (h *Host) markSeen(ctx context.Context, b bindingRow, in ports.Inbound) (bool, error) {
	if in.PlatformMessageID == "" {
		return false, nil
	}
	if h.opt.Idempotency != nil {
		sum := sha256.Sum256([]byte(in.Text))
		res, err := h.opt.Idempotency.Begin(ctx,
			ports.IdemScope{WorkspaceID: b.workspaceID, EnvironmentID: b.environmentID, Method: "channel.inbound", Path: b.id},
			in.PlatformMessageID, hex.EncodeToString(sum[:]))
		if err != nil {
			return false, err
		}
		if res.Conflict {
			return false, &ports.Error{Code: "channel_conflict", Message: "platform message id reused with a different body", HTTPStatus: 409}
		}
		return res.Hit, nil
	}
	// In-process fallback (no durable store wired): bounded seen-set.
	key := b.id + "|" + in.PlatformMessageID
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.seen[key]; ok {
		return true, nil
	}
	if len(h.seenQ) >= 1<<16 {
		oldest := h.seenQ[0]
		h.seenQ = h.seenQ[1:]
		delete(h.seen, oldest)
	}
	h.seen[key] = struct{}{}
	h.seenQ = append(h.seenQ, key)
	return false, nil
}

func (h *Host) abandonSeen(ctx context.Context, b bindingRow, in ports.Inbound) {
	if h.opt.Idempotency == nil || in.PlatformMessageID == "" {
		return
	}
	_ = h.opt.Idempotency.Abandon(ctx, ports.IdemScope{
		WorkspaceID: b.workspaceID, EnvironmentID: b.environmentID, Method: "channel.inbound", Path: b.id,
	}, in.PlatformMessageID)
}

// --- channel / binding CRUD -------------------------------------------------

// CreateChannel registers a channel row (status stopped).
func (h *Host) CreateChannel(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error) {
	key := strings.TrimSpace(str(body["key"]))
	kind := strings.TrimSpace(str(body["kind"]))
	if key == "" || kind == "" {
		return nil, validation("key and kind are required", "/key")
	}
	plugin := str(body["plugin"])
	if plugin == "" {
		plugin = key
	}
	direction := str(body["direction"])
	if direction == "" {
		direction = "bidirectional"
	}
	if direction != "bidirectional" && direction != "outbound_only" {
		return nil, validation("direction must be bidirectional|outbound_only", "/direction")
	}
	config, _ := body["config"].(map[string]any)
	configRaw, _ := json.Marshal(config)
	now := nowRFC(h.opt.Now)
	id := newID("chn_")
	err := h.immediate(ctx, func(conn *sql.Conn) error {
		_, e := conn.ExecContext(ctx,
			`INSERT INTO channel (id, key, workspace_id, environment_id, kind, name, plugin,
			                     config, direction, credential_ref, status, generation, created_at, updated_at)
			 VALUES (?,?,?,?,?,?,?,?,?,?, 'stopped', 1, ?, ?)`,
			id, key, env.WorkspaceID, env.EnvironmentID, kind, nullable(str(body["name"])), plugin,
			nullable(string(configRaw)), direction, nullable(str(body["credential_ref"])), now, now)
		return e
	})
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, &ports.Error{Code: "channel_conflict", Message: "channel key exists", HTTPStatus: 409}
		}
		return nil, err
	}
	return h.GetChannel(ctx, env, id)
}

// GetChannel returns a channel projection.
func (h *Host) GetChannel(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error) {
	ch, err := h.loadChannelScoped(ctx, env, id)
	if err != nil {
		return nil, err
	}
	return channelProjection(ch), nil
}

// ListChannels lists channels in scope.
func (h *Host) ListChannels(ctx context.Context, env ports.EnvScope, limit int) ([]map[string]any, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	rows, err := h.opt.DB.QueryContext(ctx,
		`SELECT id, workspace_id, environment_id, kind, plugin, config, direction, status
		   FROM channel WHERE workspace_id=? AND environment_id=? ORDER BY created_at ASC LIMIT ?`,
		env.WorkspaceID, env.EnvironmentID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		ch, err := scanChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, channelProjection(ch))
	}
	return out, rows.Err()
}

// DeleteChannel stops and deletes a channel and its bindings.
func (h *Host) DeleteChannel(ctx context.Context, env ports.EnvScope, id string) error {
	ch, err := h.loadChannelScoped(ctx, env, id)
	if err != nil {
		return err
	}
	h.unsubscribeChannel(ch.id)
	_, err = h.opt.DB.ExecContext(ctx,
		`DELETE FROM channel_binding WHERE channel_id=?`, ch.id)
	if err != nil {
		return err
	}
	res, err := h.opt.DB.ExecContext(ctx, `DELETE FROM channel WHERE id=?`, ch.id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// StartChannel starts a channel through the port and returns its projection.
func (h *Host) StartChannel(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error) {
	ch, err := h.loadChannelScoped(ctx, env, id)
	if err != nil {
		return nil, err
	}
	if err := h.Start(ctx, ch.id); err != nil {
		return nil, err
	}
	return h.GetChannel(ctx, env, ch.id)
}

// StopChannel stops a channel and returns its projection.
func (h *Host) StopChannel(ctx context.Context, env ports.EnvScope, id, reason string) (map[string]any, error) {
	ch, err := h.loadChannelScoped(ctx, env, id)
	if err != nil {
		return nil, err
	}
	if err := h.Stop(ctx, ch.id, reason); err != nil {
		return nil, err
	}
	return h.GetChannel(ctx, env, ch.id)
}

// CreateBinding binds a channel target to a session. A target carries at most
// one live binding: re-binding it to a different session replaces the old row
// in the same transaction and audits the replacement (FR-C4). Re-binding the
// same target to the same session is idempotent and returns the existing row.
func (h *Host) CreateBinding(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error) {
	chRef := str(body["channel"])
	session := str(body["session"])
	if chRef == "" || session == "" {
		return nil, validation("channel and session are required", "/channel")
	}
	ch, err := h.resolveChannel(ctx, env, chRef)
	if err != nil {
		return nil, err
	}
	target, _ := body["target"].(map[string]any)
	targetRaw, _ := json.Marshal(target)
	direction := str(body["direction"])
	if direction == "" {
		direction = "both"
	}
	allow, _ := json.Marshal(body["allowlist"])
	now := nowRFC(h.opt.Now)
	id := newID("cbd_")
	var (
		keepID     string // existing binding returned unchanged (idempotent)
		oldID      string // binding replaced by this call
		oldSession string
		oldGen     int
	)
	err = h.immediate(ctx, func(conn *sql.Conn) error {
		var sess int
		if e := conn.QueryRowContext(ctx, `SELECT 1 FROM agent_session WHERE id=?`, session).Scan(&sess); e != nil {
			if errors.Is(e, sql.ErrNoRows) {
				return &ports.Error{Code: "session_not_found", Message: "binding session does not exist", HTTPStatus: 404}
			}
			return e
		}
		// A target is stored as deterministic JSON (encoding/json sorts object
		// keys), so the stored text identifies the same target.
		var prevStatus string
		e := conn.QueryRowContext(ctx,
			`SELECT id, session_id, status, generation FROM channel_binding
			  WHERE workspace_id=? AND environment_id=? AND channel_id=? AND target=?`,
			env.WorkspaceID, env.EnvironmentID, ch.id, string(targetRaw)).
			Scan(&keepID, &oldSession, &prevStatus, &oldGen)
		switch {
		case errors.Is(e, sql.ErrNoRows):
			keepID, oldSession, oldGen = "", "", 0
		case e != nil:
			return e
		case oldSession == session && prevStatus == "active":
			// Same target, same session: keep exactly what is already live.
			return nil
		default:
			// Different session (or a non-active leftover): delete the old row
			// first so the UNIQUE(channel_id,target) slot stays single-owner.
			if _, e := conn.ExecContext(ctx, `DELETE FROM channel_binding WHERE id=?`, keepID); e != nil {
				return e
			}
			oldID, keepID = keepID, ""
		}
		gen := 1
		if oldID != "" {
			gen = oldGen + 1
		}
		_, e = conn.ExecContext(ctx,
			`INSERT INTO channel_binding (id, workspace_id, environment_id, channel_id, session_id,
			                              target, direction, status, allowlist, generation, created_at, updated_at)
			 VALUES (?,?,?,?,?,?,?, 'active', ?, ?, ?, ?)`,
			id, env.WorkspaceID, env.EnvironmentID, ch.id, session, string(targetRaw), direction,
			string(allow), gen, now, now)
		return e
	})
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, &ports.Error{Code: "binding_conflict", Message: "target already bound", HTTPStatus: 409}
		}
		return nil, err
	}
	if keepID != "" {
		return h.getBinding(ctx, env, keepID)
	}
	// After commit: retire the replaced binding's in-memory subscription and
	// outbound worker, then subscribe the new binding if the channel is running.
	// The audit event is emitted only after the durable state is committed.
	if oldID != "" {
		h.stopBindingRuntime(oldID)
	}
	if ch.status == "running" {
		h.bindSubscriptions(ctx, ch)
	}
	if oldID != "" {
		h.emit(ctx, ch, "channel.binding_replaced", map[string]any{
			"channel_id":     ch.id,
			"old_binding_id": oldID,
			"new_binding_id": id,
			"old_session_id": oldSession,
			"new_session_id": session,
			"target":         target,
			"direction":      direction,
		})
	}
	return h.getBinding(ctx, env, id)
}

// ListBindings lists bindings in scope.
func (h *Host) ListBindings(ctx context.Context, env ports.EnvScope, limit int) ([]map[string]any, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	rows, err := h.opt.DB.QueryContext(ctx,
		`SELECT id, workspace_id, environment_id, channel_id, session_id, target, direction, status,
		        COALESCE(allowlist,''), last_inbound_at, last_outbound_at
		   FROM channel_binding WHERE workspace_id=? AND environment_id=? ORDER BY created_at ASC LIMIT ?`,
		env.WorkspaceID, env.EnvironmentID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		b, err := scanBinding(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, bindingProjection(b))
	}
	return out, rows.Err()
}

// DeleteBinding removes a binding and stops its subscription/worker.
func (h *Host) DeleteBinding(ctx context.Context, env ports.EnvScope, id string) error {
	b, err := h.getBindingRow(ctx, env, id)
	if err != nil {
		return err
	}
	h.stopBindingRuntime(b.id)
	res, err := h.opt.DB.ExecContext(ctx, `DELETE FROM channel_binding WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// stopBindingRuntime cancels the in-memory subscription and closes the outbound
// worker for one binding id (if any). The durable row is the caller's concern.
func (h *Host) stopBindingRuntime(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s, ok := h.subs[id]; ok {
		s.cancel()
		delete(h.subs, id)
	}
	if w, ok := h.workers[id]; ok {
		close(w.stop)
		delete(h.workers, id)
	}
}

// GetBinding returns one binding projection scoped to the workspace/environment.
// The public inbound/outbound data plane resolves the target binding through it
// before calling Ingest/Deliver, so a foreign id stays 404.
func (h *Host) GetBinding(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error) {
	return h.getBinding(ctx, env, id)
}

func (h *Host) getBinding(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error) {
	b, err := h.getBindingRow(ctx, env, id)
	if err != nil {
		return nil, err
	}
	return bindingProjection(b), nil
}

// --- rows and loaders -------------------------------------------------------

type channelRow struct {
	id            string
	workspaceID   string
	environmentID string
	kind          string
	plugin        string
	config        map[string]any
	direction     string
	status        string
}

type bindingRow struct {
	id            string
	workspaceID   string
	environmentID string
	channelID     string
	sessionID     string
	target        string
	direction     string
	status        string
	allowlist     []string
}

func (h *Host) loadChannel(ctx context.Context, id string) (channelRow, error) {
	return h.loadChannelScoped(ctx, ports.EnvScope{}, id)
}

func (h *Host) loadChannelScoped(ctx context.Context, env ports.EnvScope, id string) (channelRow, error) {
	q := `SELECT id, workspace_id, environment_id, kind, plugin, COALESCE(config,'{}'), direction, status
	        FROM channel WHERE id=?`
	args := []any{id}
	if env.WorkspaceID != "" {
		q += ` AND workspace_id=? AND environment_id=?`
		args = append(args, env.WorkspaceID, env.EnvironmentID)
	}
	ch, err := scanChannel(h.opt.DB.QueryRowContext(ctx, q, args...))
	if errors.Is(err, ports.ErrNotFound) {
		return ch, ports.ErrNotFound
	}
	return ch, err
}

func (h *Host) resolveChannel(ctx context.Context, env ports.EnvScope, ref string) (channelRow, error) {
	ch, err := h.loadChannelScoped(ctx, env, ref)
	if err == nil {
		return ch, nil
	}
	if !errors.Is(err, ports.ErrNotFound) {
		return ch, err
	}
	q := `SELECT id, workspace_id, environment_id, kind, plugin, COALESCE(config,'{}'), direction, status
	        FROM channel WHERE key=? AND workspace_id=? AND environment_id=?`
	return scanChannel(h.opt.DB.QueryRowContext(ctx, q, ref, env.WorkspaceID, env.EnvironmentID))
}

func scanChannel(sc scanner) (channelRow, error) {
	var (
		ch     channelRow
		config string
	)
	err := sc.Scan(&ch.id, &ch.workspaceID, &ch.environmentID, &ch.kind, &ch.plugin, &config, &ch.direction, &ch.status)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ch, ports.ErrNotFound
		}
		return ch, err
	}
	ch.config = map[string]any{}
	_ = json.Unmarshal([]byte(config), &ch.config)
	return ch, nil
}

func channelProjection(ch channelRow) map[string]any {
	return map[string]any{
		"id":        ch.id,
		"kind":      ch.kind,
		"plugin":    ch.plugin,
		"config":    ch.config,
		"direction": ch.direction,
		"status":    ch.status,
	}
}

func (h *Host) loadBinding(ctx context.Context, ref ports.BindingRef) (bindingRow, error) {
	if ref.BindingID == "" {
		return bindingRow{}, &ports.Error{Code: "binding_not_found", Message: "binding_id is required", HTTPStatus: 404}
	}
	q := `SELECT id, workspace_id, environment_id, channel_id, session_id, target, direction, status,
	             COALESCE(allowlist,''), last_inbound_at, last_outbound_at
	        FROM channel_binding WHERE id=?`
	args := []any{ref.BindingID}
	if ref.WorkspaceID != "" {
		q += ` AND workspace_id=? AND environment_id=?`
		args = append(args, ref.WorkspaceID, ref.EnvironmentID)
	}
	b, err := scanBinding(h.opt.DB.QueryRowContext(ctx, q, args...))
	if errors.Is(err, ports.ErrNotFound) {
		return b, &ports.Error{Code: "binding_not_found", Message: "binding does not exist", HTTPStatus: 404}
	}
	return b, err
}

func (h *Host) getBindingRow(ctx context.Context, env ports.EnvScope, id string) (bindingRow, error) {
	return scanBinding(h.opt.DB.QueryRowContext(ctx,
		`SELECT id, workspace_id, environment_id, channel_id, session_id, target, direction, status,
		        COALESCE(allowlist,''), last_inbound_at, last_outbound_at
		   FROM channel_binding WHERE id=? AND workspace_id=? AND environment_id=?`,
		id, env.WorkspaceID, env.EnvironmentID))
}

func scanBinding(sc scanner) (bindingRow, error) {
	var (
		b             bindingRow
		allow, lb, ob sql.NullString
	)
	err := sc.Scan(&b.id, &b.workspaceID, &b.environmentID, &b.channelID, &b.sessionID, &b.target,
		&b.direction, &b.status, &allow, &lb, &ob)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return b, ports.ErrNotFound
		}
		return b, err
	}
	if allow.String != "" {
		_ = json.Unmarshal([]byte(allow.String), &b.allowlist)
	}
	return b, nil
}

func bindingProjection(b bindingRow) map[string]any {
	var target map[string]any
	_ = json.Unmarshal([]byte(b.target), &target)
	return map[string]any{
		"id":         b.id,
		"channel_id": b.channelID,
		"session_id": b.sessionID,
		"target":     target,
		"direction":  b.direction,
		"status":     b.status,
		"allowlist":  b.allowlist,
	}
}

// --- module registry --------------------------------------------------------

func (h *Host) moduleFor(ch channelRow) ports.ChannelModule {
	h.mu.Lock()
	defer h.mu.Unlock()
	if mod, ok := h.modules[ch.plugin]; ok {
		return mod
	}
	return h.modules[ch.id]
}

func (h *Host) setChannelStatus(ctx context.Context, id, status string) {
	_, _ = h.opt.DB.ExecContext(ctx,
		`UPDATE channel SET status=?, updated_at=? WHERE id=?`, status, nowRFC(h.opt.Now), id)
}

// --- plumbing ---------------------------------------------------------------

type scanner interface{ Scan(...any) error }

func (h *Host) emit(ctx context.Context, ch channelRow, typ string, data map[string]any) {
	if h.opt.Events == nil || ch.workspaceID == "" {
		return
	}
	h.emitAt(ctx, ch.workspaceID, ch.environmentID, typ, data)
}

func (h *Host) emitRef(ctx context.Context, ref ports.BindingRef, typ string, data map[string]any) {
	if h.opt.Events == nil || ref.WorkspaceID == "" {
		return
	}
	h.emitAt(ctx, ref.WorkspaceID, ref.EnvironmentID, typ, data)
}

func (h *Host) emitAt(ctx context.Context, ws, env, typ string, data map[string]any) {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_, _ = h.opt.Events.Append(cctx, []ports.Event{{WorkspaceID: ws, EnvironmentID: env, Type: typ, Data: data}})
}

func (h *Host) immediate(ctx context.Context, fn func(conn *sql.Conn) error) error {
	conn, err := h.opt.DB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	if err := fn(conn); err != nil {
		_, _ = conn.ExecContext(ctx, "ROLLBACK")
		return err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		_, _ = conn.ExecContext(ctx, "ROLLBACK")
		return err
	}
	return nil
}

func contains(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

func metaStr(meta map[string]any, key string) string {
	if meta == nil {
		return ""
	}
	s, _ := meta[key].(string)
	return s
}

func validation(msg, pointer string) *ports.Error {
	return &ports.Error{Code: "validation_failed", Message: msg, HTTPStatus: 422, Pointers: []string{pointer}}
}

func codeOf(err error) string {
	var pe *ports.Error
	if errors.As(err, &pe) && pe.Code != "" {
		return pe.Code
	}
	return "channel_error"
}

func nowRFC(now func() time.Time) string { return now().UTC().Format(time.RFC3339) }

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func newID(prefix string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("channelhost: entropy source failed: " + err.Error())
	}
	return prefix + hex.EncodeToString(b[:])
}
