package sentinolevaluator

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"testing"
	"time"

	"acpprod/internal/ports"
)

func escalationToken(t *testing.T, e *Evaluator, d interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, sessionID string) string {
	t.Helper()
	var id, sid, token, hash string
	if err := d.QueryRowContext(context.Background(),
		`SELECT id, session_id, COALESCE(token,''), COALESCE(token_hash,'') FROM escalation WHERE session_id = ?`,
		sessionID).Scan(&id, &sid, &token, &hash); err != nil {
		t.Fatalf("read token for %s: %v", sessionID, err)
	}
	if token != "" {
		return token // legacy plaintext row
	}
	if hash == "" {
		t.Fatalf("escalation for %s has neither plaintext nor hash", sessionID)
	}
	return e.tokenFor(id, sid)
}

// ReplyByToken resolves the opaque notifier token to its one escalation, wakes
// the session, and refuses a duplicate/unknown token without side effects.
func TestReplyByTokenResolvesAndRejectsDuplicate(t *testing.T) {
	t.Run("legacy_plaintext_dual_read", testReplyByTokenLegacyPlaintextDualRead)
	d, _ := newTestDB(t)
	wakes := 0
	e := New(d, Options{
		Classify: classifyAs(verdictNeedsHuman),
		WakeReply: func(_ context.Context, sid, text string) error {
			wakes++
			if sid != "tok1" || text != "go ahead" {
				t.Fatalf("wake=%s/%q want tok1/go ahead", sid, text)
			}
			return nil
		},
	})
	seedWaitingSession(t, d, "tok1", waitAskUser)
	mustUpsert(t, e, "tok1", policy(0, 5, true))
	if res := mustTick(t, e, "tok1"); res.Action != ActionEscalate {
		t.Fatalf("tick action=%q want escalate", res.Action)
	}
	token := escalationToken(t, e, d, "tok1")
	if token == "" {
		t.Fatal("escalation has no token")
	}
	// At rest only the SHA-256 digest and its short prefix are stored; the
	// bearer token itself must never be in the escalation row.
	var storedToken, storedHash, storedPrefix string
	if err := d.QueryRowContext(context.Background(),
		`SELECT COALESCE(token,''), COALESCE(token_hash,''), COALESCE(token_prefix,'') FROM escalation WHERE session_id = ?`,
		"tok1").Scan(&storedToken, &storedHash, &storedPrefix); err != nil {
		t.Fatalf("read stored token: %v", err)
	}
	if storedToken != "" {
		t.Fatalf("plaintext token at rest: %q", storedToken)
	}
	if storedHash != tokenDigest(token) {
		t.Fatalf("stored hash=%q want sha256 of the reply token", storedHash)
	}
	if storedPrefix != storedHash[:8] {
		t.Fatalf("stored prefix=%q want digest prefix %q", storedPrefix, storedHash[:8])
	}

	// Unknown token: 404, no resolve, no wake.
	_, err := e.ReplyByToken(context.Background(), testScope, "not-a-token", "go ahead", "human")
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.HTTPStatus != http.StatusNotFound {
		t.Fatalf("unknown token err=%v want 404", err)
	}
	if wakes != 0 {
		t.Fatalf("unknown token woke the session %d times", wakes)
	}
	if esc, _ := escFor(t, e, "tok1"); esc["status"] == "resolved" {
		t.Fatalf("unknown token resolved the escalation: %v", esc)
	}

	// A token resolved in another workspace is not visible here.
	wrongScope := ports.EnvScope{WorkspaceID: "other", EnvironmentID: testEnv}
	if _, err := e.ReplyByToken(context.Background(), wrongScope, token, "go ahead", "human"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-scope token err=%v want 404", err)
	}
	if wakes != 0 {
		t.Fatalf("cross-scope token woke the session")
	}

	out, err := e.ReplyByToken(context.Background(), testScope, token, "go ahead", "human")
	if err != nil {
		t.Fatalf("reply by token: %v", err)
	}
	if out["status"] != "resolved" || wakes != 1 {
		t.Fatalf("reply by token: status=%v wakes=%d want resolved/1", out["status"], wakes)
	}

	// A duplicate reply (already-resolved escalation) is a 412 and must not
	// wake the session again.
	_, err = e.ReplyByToken(context.Background(), testScope, token, "go ahead", "human")
	if !errors.As(err, &pe) || pe.HTTPStatus != http.StatusPreconditionFailed {
		t.Fatalf("duplicate reply err=%v want 412", err)
	}
	if wakes != 1 {
		t.Fatalf("duplicate reply woke the session again (wakes=%d)", wakes)
	}
	if esc, _ := escFor(t, e, "tok1"); esc["status"] != "resolved" {
		t.Fatalf("duplicate reply changed escalation: %v", esc)
	}
}

// A token matching more than one escalation is ambiguous: 412, and neither
// escalation may be resolved or woken (docs/05 §5.12.5).
func TestReplyByTokenAmbiguousIs412(t *testing.T) {
	d, _ := newTestDB(t)
	wakes := 0
	e := New(d, Options{
		Classify: classifyAs(verdictNeedsHuman),
		WakeReply: func(context.Context, string, string) error {
			wakes++
			return nil
		},
	})
	for _, sid := range []string{"amb1", "amb2"} {
		seedWaitingSession(t, d, sid, waitAskUser)
		mustUpsert(t, e, sid, policy(0, 5, true))
		if res := mustTick(t, e, sid); res.Action != ActionEscalate {
			t.Fatalf("%s action=%q want escalate", sid, res.Action)
		}
	}
	token := escalationToken(t, e, d, "amb1")
	other := escalationToken(t, e, d, "amb2")
	if token == "" || other == "" || token == other {
		t.Fatalf("tokens=%q/%q want two distinct non-empty tokens", token, other)
	}
	digest := tokenDigest(token)
	if _, err := d.ExecContext(context.Background(),
		`UPDATE escalation SET token_hash = ?, token_prefix = ? WHERE session_id = ?`,
		digest, tokenPrefix(digest), "amb2"); err != nil {
		t.Fatalf("duplicate token setup: %v", err)
	}

	_, err := e.ReplyByToken(context.Background(), testScope, token, "go ahead", "human")
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.HTTPStatus != http.StatusPreconditionFailed || pe.Code != "ambiguous_reply_token" {
		t.Fatalf("ambiguous token err=%v want ambiguous_reply_token/412", err)
	}
	if wakes != 0 {
		t.Fatalf("ambiguous token woke a session %d times", wakes)
	}
	for _, sid := range []string{"amb1", "amb2"} {
		if esc, _ := escFor(t, e, sid); esc["status"] == "resolved" {
			t.Fatalf("ambiguous token resolved %s: %v", sid, esc)
		}
	}
}

// A pre-migration escalation keeps its plaintext token and NULL hash. The
// bounded dual-read must still resolve it so an upgrade does not strand open
// escalations; new rows never take this path.
func testReplyByTokenLegacyPlaintextDualRead(t *testing.T) {
	d, _ := newTestDB(t)
	wakes := 0
	e := New(d, Options{
		WakeReply: func(_ context.Context, sid, text string) error {
			wakes++
			if sid != "legacy1" || text != "legacy reply" {
				t.Fatalf("wake=%s/%q want legacy1/legacy reply", sid, text)
			}
			return nil
		},
	})
	seedWaitingSession(t, d, "legacy1", waitAskUser)
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := d.ExecContext(context.Background(), `
		INSERT INTO escalation (id, session_id, workspace_id, environment_id, kind, status, question, token, created_at, updated_at)
		VALUES ('esc_legacy', 'legacy1', ?, ?, 'question', 'awaiting_reply', 'legacy?', 'legacy-token-1', ?, ?)`,
		testWS, testEnv, now, now); err != nil {
		t.Fatalf("insert legacy escalation: %v", err)
	}
	out, err := e.ReplyByToken(context.Background(), testScope, "legacy-token-1", "legacy reply", "human")
	if err != nil {
		t.Fatalf("legacy reply by token: %v", err)
	}
	if out["status"] != "resolved" || wakes != 1 {
		t.Fatalf("legacy reply status=%v wakes=%d want resolved/1", out["status"], wakes)
	}
}

// An empty or over-long token is a 404 before any database work.
func TestReplyByTokenRejectsMalformed(t *testing.T) {
	d, _ := newTestDB(t)
	e := New(d, Options{})
	long := make([]byte, maxReplyTokenLen+1)
	for i := range long {
		long[i] = 'a'
	}
	for _, token := range []string{"", string(long)} {
		if _, err := e.ReplyByToken(context.Background(), testScope, token, "go", "human"); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("token len=%d err=%v want 404", len(token), err)
		}
	}
}
