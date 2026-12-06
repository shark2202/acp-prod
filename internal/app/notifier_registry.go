package app

import (
	"context"
	"encoding/json"
	"log"
	"time"

	"acpprod/internal/notifier"
	"acpprod/internal/ports"
)

// processNotifierEntry tracks one spawned process-form notifier so a refresh
// can stop/replace it and shutdown can reap it.
type processNotifierEntry struct {
	proc        *notifier.ProcessNotifier
	fingerprint string
}

// RegisterNotifier binds an in-process (builtin/source) notifier to a channel
// name on the runtime's dispatch registry. It is the late injection point for
// source-form notifiers; RuntimeConfig.SourceNotifiers is the construction-time
// equivalent and is applied before process discovery. Duplicate channels are
// rejected by the registry.
func (r *Runtime) RegisterNotifier(channel string, n ports.Notifier) error {
	reg, ok := r.Notifier.(*notifier.Registry)
	if !ok {
		return &ports.Error{Code: "notifier_unavailable", Message: "runtime has no notifier registry", HTTPStatus: 503}
	}
	return reg.Register(channel, n)
}

// IngestReply hands an inbound reply from a builtin notifier (for example a
// callback webhook ingress) to the Kernel's ReplySink. The notifier itself
// keeps the fail-safe contract: with no sink it returns reply_unroutable/404,
// and a sink error only means the Kernel did not ack.
func (r *Runtime) IngestReply(ctx context.Context, reply ports.Reply) error {
	if r.builtinNotifier == nil {
		return &ports.Error{Code: "reply_unroutable", Message: "no builtin notifier wired", HTTPStatus: 404}
	}
	return r.builtinNotifier.IngestReply(ctx, reply)
}

// RefreshNotifiers reconciles the process-form notifier set with the
// kind='notifier' plugin rows in this runtime's scope. It is called at
// construction, after a plugins.json projection, and after an admin install.
// Rows explicitly stopped by an admin are left out, so the post-stop refresh
// removes the child rather than immediately respawning it.
//
// Fail-safe contract: one bad or crashing process notifier never blocks the
// builtin inbox/callback registry. A spawn or registration failure is logged,
// the plugin row is marked failed, and that channel simply stays unavailable
// (a typed 503 at Send time) while every other channel keeps working.
func (r *Runtime) RefreshNotifiers(ctx context.Context) error {
	if r == nil || r.DB == nil || r.Notifier == nil {
		return nil
	}
	reg, ok := r.Notifier.(*notifier.Registry)
	if !ok {
		return nil
	}
	rows, err := r.DB.QueryContext(ctx, `
		SELECT key, COALESCE(version, ''), COALESCE(entrypoint, ''), COALESCE(capabilities, '')
		  FROM plugin
		 WHERE workspace_id = ? AND environment_id = ?
		   AND kind = 'notifier' AND integration = 'process' AND enabled = 1
		   AND status <> 'stopped'
		 ORDER BY key`,
		r.configEnv.WorkspaceID, r.configEnv.EnvironmentID)
	if err != nil {
		return err
	}
	type discovered struct {
		spec    ports.PluginSpec
		rawCaps string
	}
	var found []discovered
	for rows.Next() {
		var key, version, entrypoint, caps string
		if err := rows.Scan(&key, &version, &entrypoint, &caps); err != nil {
			rows.Close()
			return err
		}
		var argv []string
		if err := json.Unmarshal([]byte(entrypoint), &argv); err != nil || len(argv) == 0 {
			log.Printf("app: notifier %q: invalid entrypoint; skipped", key)
			continue
		}
		config := map[string]any{}
		if caps != "" {
			if err := json.Unmarshal([]byte(caps), &config); err != nil {
				log.Printf("app: notifier %q: invalid config; using empty config", key)
				config = map[string]any{}
			}
		}
		found = append(found, discovered{
			spec: ports.PluginSpec{
				Key: key, Kind: "notifier", Integration: "process",
				Version: version, Entrypoint: argv, Config: config,
			},
			rawCaps: caps,
		})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	r.notifierMu.Lock()
	defer r.notifierMu.Unlock()
	seen := make(map[string]bool, len(found))
	for _, d := range found {
		key := d.spec.Key
		seen[key] = true
		fp := processNotifierFingerprint(d.spec, d.rawCaps)
		if cur, ok := r.processNotifiers[key]; ok {
			if cur.fingerprint == fp && cur.proc.Alive() {
				continue
			}
			// Entrypoint/config changed: stop the old child and replace the
			// binding rather than sending to a stale transport.
			_ = cur.proc.Stop(ctx)
			reg.Unregister(key)
			delete(r.processNotifiers, key)
		}
		proc := notifier.NewProcess(d.spec, notifier.ProcessOptions{
			ReplySink: r.replySink,
			OnCrash:   r.notifierCrashHandler(key),
		})
		if err := proc.Start(ctx); err != nil {
			log.Printf("app: notifier %q: start failed: %v", key, err)
			r.setPluginStatus(ctx, key, "failed")
			_ = proc.Stop(ctx)
			continue
		}
		if err := reg.Register(key, proc); err != nil {
			log.Printf("app: notifier %q: register failed: %v", key, err)
			_ = proc.Stop(ctx)
			continue
		}
		r.processNotifiers[key] = &processNotifierEntry{proc: proc, fingerprint: fp}
		r.setPluginStatus(ctx, key, "running")
	}
	// A row that disappeared or was disabled must not leave a live child or a
	// dispatch binding behind.
	for key, cur := range r.processNotifiers {
		if seen[key] {
			continue
		}
		_ = cur.proc.Stop(ctx)
		reg.Unregister(key)
		delete(r.processNotifiers, key)
	}
	return nil
}

// notifierCrashHandler marks only this notifier failed. Isolation is the point:
// a crashed process must not spread to inbox/callback or to another notifier.
func (r *Runtime) notifierCrashHandler(key string) func(error) {
	return func(err error) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		r.setPluginStatus(ctx, key, "failed")
		log.Printf("app: notifier %q: process exited: %v", key, err)
	}
}

// setPluginStatus is a best-effort projection of the notifier process state onto
// the plugin row. DB errors are ignored: observability must never break a
// fail-safe delivery path.
func (r *Runtime) setPluginStatus(ctx context.Context, key, status string) {
	if r.DB == nil {
		return
	}
	_, _ = r.DB.ExecContext(ctx, `
		UPDATE plugin SET status = ?, updated_at = ?
		 WHERE workspace_id = ? AND environment_id = ? AND key = ?`,
		status, time.Now().UTC().Format(time.RFC3339),
		r.configEnv.WorkspaceID, r.configEnv.EnvironmentID, key)
}

// stopProcessNotifiers stops every process child and removes its binding. It
// runs from Close so no notifier process outlives the reply sink it forwards
// into.
func (r *Runtime) stopProcessNotifiers() {
	r.notifierMu.Lock()
	entries := r.processNotifiers
	r.processNotifiers = make(map[string]*processNotifierEntry)
	r.notifierMu.Unlock()
	if len(entries) == 0 {
		return
	}
	reg, _ := r.Notifier.(*notifier.Registry)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for key, cur := range entries {
		_ = cur.proc.Stop(ctx)
		if reg != nil {
			reg.Unregister(key)
		}
		r.setPluginStatus(ctx, key, "stopped")
	}
}

// processNotifierFingerprint identifies the exact child invocation so a refresh
// replaces a changed entrypoint/config but never respawns an unchanged one.
func processNotifierFingerprint(spec ports.PluginSpec, rawConfig string) string {
	argv, _ := json.Marshal(spec.Entrypoint)
	return spec.Version + "\x00" + string(argv) + "\x00" + rawConfig
}
