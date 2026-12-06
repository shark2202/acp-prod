package app_test

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"acpprod/internal/app"
	"acpprod/internal/notifier"
	"acpprod/internal/ports"
)

const sen14HelperArg = "sen14-notifier-helper"

// TestSEN14NotifierHelper is the process-form notifier child used by the
// Kernel-boundary interchange test. It speaks the same NDJSON JSON-RPC dialect
// as an external notifier: send/health/stop requests in, reply notifications
// out.
func TestSEN14NotifierHelper(t *testing.T) {
	if !hasArg(sen14HelperArg) {
		return
	}
	capture := ""
	reply := hasArg("reply=1")
	crash := hasArg("crash=1")
	for _, a := range os.Args {
		if strings.HasPrefix(a, "capture=") {
			capture = strings.TrimPrefix(a, "capture=")
		}
	}
	var writeMu sync.Mutex
	out := bufio.NewWriter(os.Stdout)
	enc := func(v any) {
		writeMu.Lock()
		defer writeMu.Unlock()
		b, _ := json.Marshal(v)
		_, _ = out.Write(b)
		_ = out.WriteByte('\n')
		_ = out.Flush()
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      uint64          `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			continue
		}
		switch req.Method {
		case "hello":
			enc(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
				"protocol":     "acp-sentinel-notifier/1",
				"capabilities": map[string]any{"inbound": true, "outbound": true},
			}})
		case "send":
			if crash {
				os.Exit(7)
			}
			if capture != "" {
				_ = os.WriteFile(capture, req.Params, 0o600)
			}
			var params map[string]any
			_ = json.Unmarshal(req.Params, &params)
			enc(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
				"id": "ntf_proc", "status": "delivered",
			}})
			if reply {
				token, _ := params["reply_token"].(string)
				go func() {
					time.Sleep(150 * time.Millisecond)
					enc(map[string]any{"jsonrpc": "2.0", "method": "reply", "params": map[string]any{
						"reply_token": token, "text": "process says yes", "by": "human",
					}})
				}()
			}
		case "health":
			enc(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"status": "healthy"}})
		case "stop":
			enc(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
			os.Exit(0)
		}
	}
	os.Exit(0)
}

func sen14NotifierArgv(extra ...string) []string {
	base := []string{os.Args[0], "-test.run=^TestSEN14NotifierHelper$", "--", sen14HelperArg}
	return append(base, extra...)
}

// sen14ReplyToken reproduces the Kernel's deterministic HMAC token derivation
// so a black-box test can reply with the plaintext token that is no longer
// stored at rest.
func sen14ReplyToken(secret []byte, escalationID, sessionID string) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(escalationID + "|" + sessionID))
	return hex.EncodeToString(mac.Sum(nil)[:12])
}

func sen14TokenDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func installSourceNotifierRow(t *testing.T, rt interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, key string) {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := rt.ExecContext(context.Background(), `
		INSERT INTO plugin (id, key, workspace_id, environment_id, kind, integration, version,
		                    protocol, entrypoint, capabilities, status, enabled, generation, created_at, updated_at)
		VALUES (?, ?, 'default', 'dev', 'notifier', 'source', '1.0.0', '', '[]', '{}', 'registered', 1, 1, ?, ?)`,
		"plg_"+key, key, now, now); err != nil {
		t.Fatalf("install source notifier row %s: %v", key, err)
	}
}

type escalationView struct {
	ID            string
	Status        string
	Token         string
	TokenHash     string
	Reply         string
	Notifications string
}

func loadEscalation(t *testing.T, rt interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, sessionID string) escalationView {
	t.Helper()
	var (
		esc     escalationView
		reply   sql.NullString
		notifs  sql.NullString
		token   sql.NullString
		hash    sql.NullString
		status  string
		created string
	)
	if err := rt.QueryRowContext(context.Background(), `
		SELECT id, status, COALESCE(token,''), COALESCE(token_hash,''), COALESCE(notifications,''), reply, created_at
		  FROM escalation WHERE session_id = ?`, sessionID).
		Scan(&esc.ID, &status, &token, &hash, &notifs, &reply, &created); err != nil {
		t.Fatalf("load escalation: %v", err)
	}
	esc.Status, esc.Token, esc.TokenHash, esc.Notifications, esc.Reply = status, token.String, hash.String, notifs.String, reply.String
	return esc
}

// FR-SEN14 three-form interchange at the Kernel boundary: builtin inbox, a
// source FuncNotifier and a process notifier all receive the same escalation,
// the process reply flows ReplySink -> ReplyByToken -> the same session wakes,
// and a duplicate reply cannot resolve it twice.
func TestAppSEN14_ThreeFormInterchange(t *testing.T) {
	t.Run("source_binding_wins_duplicate", testAppSEN14SourceBindingWinsDuplicateProcess)
	t.Run("admin_install_goes_live", testAppSEN14AdminInstallGoesLive)
	t.Run("plugins_file_reapply_updates_notifier", testAppSEN14PluginsFileReapplyUpdatesNotifier)
	capturePath := filepath.Join(t.TempDir(), "process-envelope.json")
	var srcEnv ports.NotificationEnvelope
	_, rt, srv := startA3RuntimeWith(t, filepath.Join(t.TempDir(), "sen14.db"), helperArgv("resume=1"), nil, "", func(cfg *app.RuntimeConfig) {
		// Source form: the compiled-in constructor is registered at runtime
		// construction, before process discovery.
		cfg.SourceNotifiers = map[string]func() ports.Notifier{
			"src.notify": func() ports.Notifier {
				return notifier.FuncNotifier(func(_ context.Context, env ports.NotificationEnvelope) (ports.DeliveryReceipt, error) {
					srcEnv = env
					return ports.DeliveryReceipt{ID: "ntf_src", Status: "delivered", At: time.Now().UTC()}, nil
				})
			},
		}
	})
	sid := createSession(t, srv)
	park(t, rt, sid, "ask_user")

	// Process form: a real child process discovered from a kind=notifier row.
	spec := ports.PluginSpec{
		Key: "proc.notify", Kind: "notifier", Integration: "process", Version: "1.0.0",
		Entrypoint: sen14NotifierArgv("capture="+capturePath, "reply=1"),
		Config:     map[string]any{"env_allow": []any{"PATH", "HOME", "TMPDIR"}},
	}
	if _, err := rt.Plugin.Install(context.Background(), spec); err != nil {
		t.Fatalf("install process notifier: %v", err)
	}
	if err := rt.RefreshNotifiers(context.Background()); err != nil {
		t.Fatalf("refresh notifiers: %v", err)
	}

	// The source row makes the compiled-in key visible to policy validation.
	installSourceNotifierRow(t, rt.DB, "src.notify")

	putPolicy(t, srv, sid, map[string]any{
		"enabled": true, "classify_after_seconds": 0, "max_nudges": 5,
		"modules": map[string]any{"notifiers": []any{"inbox", "src.notify", "proc.notify"}},
	})
	if _, err := rt.Sentinel.Tick(context.Background(), time.Now().UTC()); err != nil {
		t.Fatalf("tick: %v", err)
	}

	esc := loadEscalation(t, rt.DB, sid)
	if esc.Status != "awaiting_reply" {
		t.Fatalf("three-form escalation status=%q want awaiting_reply", esc.Status)
	}
	var records []map[string]any
	if err := json.Unmarshal([]byte(esc.Notifications), &records); err != nil {
		t.Fatalf("decode notifications: %v (%q)", err, esc.Notifications)
	}
	if len(records) != 3 {
		t.Fatalf("notifications=%v want 3 delivered records", records)
	}
	delivered := map[string]bool{}
	for _, rec := range records {
		ch, _ := rec["channel"].(string)
		if rec["status"] != "delivered" {
			t.Fatalf("channel %s status=%v want delivered: %v", ch, rec["status"], records)
		}
		delivered[ch] = true
	}
	for _, ch := range []string{"inbox", "src.notify", "proc.notify"} {
		if !delivered[ch] {
			t.Fatalf("three-form channels=%v missing %s", delivered, ch)
		}
	}

	// K2: the process child saw the same envelope (escalation + opaque token)
	// as the in-process forms, and no session id.
	raw, err := os.ReadFile(capturePath)
	if err != nil {
		t.Fatalf("read process envelope: %v", err)
	}
	var captured map[string]any
	if err := json.Unmarshal(raw, &captured); err != nil {
		t.Fatalf("decode process envelope: %v", err)
	}
	capturedToken, _ := captured["reply_token"].(string)
	if captured["escalation_id"] != esc.ID || capturedToken == "" {
		t.Fatalf("process envelope=%v want escalation %s and a reply token", captured, esc.ID)
	}
	if esc.Token != "" || esc.TokenHash == "" || esc.TokenHash == capturedToken {
		t.Fatalf("token at rest: token=%q hash=%q want only a digest", esc.Token, esc.TokenHash)
	}
	if strings.Contains(strings.ToLower(string(raw)), "session") {
		t.Fatalf("K2: process envelope leaks a session identifier: %s", raw)
	}
	if srcEnv.EscalationID != esc.ID || srcEnv.ReplyToken != capturedToken || srcEnv.Text == "" {
		t.Fatalf("source envelope=%+v want the same escalation/token/text", srcEnv)
	}

	// The process reply travels ReplySink -> ReplyByToken and wakes the session.
	deadline := time.Now().Add(15 * time.Second)
	for {
		esc = loadEscalation(t, rt.DB, sid)
		if esc.Status == "resolved" && esc.Reply == "process says yes" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("process reply did not resolve the escalation: %+v", esc)
		}
		time.Sleep(20 * time.Millisecond)
	}
	deadline = time.Now().Add(15 * time.Second)
	var turns int
	for {
		_ = rt.DB.QueryRowContext(context.Background(),
			`SELECT COUNT(*) FROM turn WHERE session_id=? AND source='supervision_reply'`, sid).Scan(&turns)
		if turns > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("process reply did not wake the session (no supervision_reply turn)")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Builtin inbound replies take the same sink path: Runtime.IngestReply ->
// ReplySink -> ReplyByToken. An unknown token is a typed 404 and resolves
// nothing.
func TestAppSEN14_BuiltinIngestReplyByToken(t *testing.T) {
	secret := []byte("sen14-test-token-secret")
	_, rt, srv := startA3RuntimeWith(t, filepath.Join(t.TempDir(), "sen14b.db"), helperArgv("resume=1"), nil, "", func(cfg *app.RuntimeConfig) {
		cfg.SupervisionTokenSecret = secret
	})
	sid := createSession(t, srv)
	park(t, rt, sid, "ask_user")
	putPolicy(t, srv, sid, map[string]any{
		"enabled": true, "classify_after_seconds": 0, "max_nudges": 5,
		"modules": map[string]any{"notifiers": []any{"inbox"}},
	})
	if _, err := rt.Sentinel.Tick(context.Background(), time.Now().UTC()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	esc := loadEscalation(t, rt.DB, sid)
	if esc.Status != "awaiting_reply" || esc.TokenHash == "" || esc.Token != "" {
		t.Fatalf("escalation=%+v want awaiting_reply with only a token hash", esc)
	}
	token := sen14ReplyToken(secret, esc.ID, sid)
	if esc.TokenHash != sen14TokenDigest(token) {
		t.Fatalf("token hash=%q does not match the derived token", esc.TokenHash)
	}

	err := rt.IngestReply(context.Background(), ports.Reply{Token: "not-a-token", Text: "nope", By: "human"})
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.HTTPStatus != 404 {
		t.Fatalf("invalid builtin reply err=%v want 404", err)
	}
	if got := loadEscalation(t, rt.DB, sid); got.Status != "awaiting_reply" {
		t.Fatalf("invalid reply resolved the escalation: %+v", got)
	}

	if err := rt.IngestReply(context.Background(), ports.Reply{Token: token, Text: "builtin reply", By: "human"}); err != nil {
		t.Fatalf("builtin ingest reply: %v", err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		got := loadEscalation(t, rt.DB, sid)
		if got.Status == "resolved" && got.Reply == "builtin reply" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("builtin reply did not resolve: %+v", got)
		}
		time.Sleep(20 * time.Millisecond)
	}
	var turns int
	for {
		_ = rt.DB.QueryRowContext(context.Background(),
			`SELECT COUNT(*) FROM turn WHERE session_id=? AND source='supervision_reply'`, sid).Scan(&turns)
		if turns > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("builtin reply did not wake the session")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A crashing process notifier is isolated at the Kernel boundary: inbox still
// delivers, the escalation still reaches awaiting_reply, and the failing
// channel is recorded as failed rather than blocking the others.
func TestAppSEN14_CrashingProcessDoesNotBlockInbox(t *testing.T) {
	_, rt, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "sen14c.db"), helperArgv("resume=1"), nil)
	sid := createSession(t, srv)
	park(t, rt, sid, "ask_user")

	spec := ports.PluginSpec{
		Key: "proc.crash", Kind: "notifier", Integration: "process", Version: "1.0.0",
		Entrypoint: sen14NotifierArgv("crash=1"),
		Config:     map[string]any{"env_allow": []any{"PATH", "HOME", "TMPDIR"}},
	}
	if _, err := rt.Plugin.Install(context.Background(), spec); err != nil {
		t.Fatalf("install crashing notifier: %v", err)
	}
	if err := rt.RefreshNotifiers(context.Background()); err != nil {
		t.Fatalf("refresh notifiers: %v", err)
	}
	putPolicy(t, srv, sid, map[string]any{
		"enabled": true, "classify_after_seconds": 0, "max_nudges": 5,
		"modules": map[string]any{"notifiers": []any{"proc.crash", "inbox"}},
	})
	if _, err := rt.Sentinel.Tick(context.Background(), time.Now().UTC()); err != nil {
		t.Fatalf("tick: %v", err)
	}

	esc := loadEscalation(t, rt.DB, sid)
	if esc.Status != "awaiting_reply" {
		t.Fatalf("status=%q want awaiting_reply (inbox delivered)", esc.Status)
	}
	var records []map[string]any
	if err := json.Unmarshal([]byte(esc.Notifications), &records); err != nil {
		t.Fatalf("decode notifications: %v", err)
	}
	status := map[string]string{}
	for _, rec := range records {
		ch, _ := rec["channel"].(string)
		st, _ := rec["status"].(string)
		status[ch] = st
	}
	if status["inbox"] != "delivered" || status["proc.crash"] != "failed" {
		t.Fatalf("notifications=%v want inbox delivered and proc.crash failed", records)
	}
	// A crash marks only that plugin failed.
	deadline := time.Now().Add(2 * time.Second)
	for {
		var st string
		if err := rt.DB.QueryRowContext(context.Background(),
			`SELECT status FROM plugin WHERE workspace_id='default' AND environment_id='dev' AND key='proc.crash'`).Scan(&st); err != nil {
			t.Fatalf("read plugin status: %v", err)
		}
		if st == "failed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("plugin status=%q want failed after notifier crash", st)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
