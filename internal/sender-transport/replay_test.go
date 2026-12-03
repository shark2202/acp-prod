package sender

import (
	"context"
	"errors"
	"testing"

	"acpprod/internal/ports"
)

// Replay derives a new idempotent message from the persisted target: the first
// call creates exactly one new message, a repeated call returns that message as
// duplicate, and the audit event is emitted once for the creation.
func TestReplay_CreatesOnceAndPreservesTarget(t *testing.T) {
	database := openDB(t)
	events := &captureLog{}
	d := New(Options{DB: database, Events: events, Transports: map[string]ports.SenderTransport{"email": &fakeTransport{}}})
	ctx := context.Background()

	snd, err := d.UpsertSender(ctx, env, map[string]any{
		"key": "mail", "type": "email", "spec": map[string]any{"from_email": "bot@acme.test"},
	})
	if err != nil {
		t.Fatalf("upsert sender: %v", err)
	}
	senderID, _ := snd["id"].(string)
	orig, err := d.Accept(ctx, env, SendRequest{
		SenderID: senderID, To: []string{"human@acme.test", "ops@acme.test"},
		Subject: "status", Body: "build green",
		Headers: map[string]string{"X-Trace": "t1"}, SessionID: "sess_1",
		IdempotencyKey: "original",
	})
	if err != nil {
		t.Fatalf("accept original: %v", err)
	}
	origID := orig["message_id"].(string)

	first, err := d.Replay(ctx, env, origID)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	newID, _ := first["message_id"].(string)
	if newID == "" || newID == origID {
		t.Fatalf("replay id=%q original=%q want a new id", newID, origID)
	}
	if first["status"] != "accepted" || first["kind"] != "email" || first["replayed_from"] != origID {
		t.Fatalf("replay result=%v", first)
	}

	og, err := d.GetMessage(ctx, env, origID)
	if err != nil {
		t.Fatalf("get original: %v", err)
	}
	ng, err := d.GetMessage(ctx, env, newID)
	if err != nil {
		t.Fatalf("get replay: %v", err)
	}
	ot, _ := og["target"].(messageTarget)
	nt, _ := ng["target"].(messageTarget)
	if nt.Subject != ot.Subject || nt.Body != ot.Body || nt.SessionID != ot.SessionID {
		t.Fatalf("replay target=%+v want original=%+v", nt, ot)
	}
	if len(nt.To) != len(ot.To) || nt.To[0] != ot.To[0] || nt.To[1] != ot.To[1] {
		t.Fatalf("replay recipients=%v want %v", nt.To, ot.To)
	}
	if nt.Headers["X-Trace"] != "t1" {
		t.Fatalf("replay headers=%v want X-Trace=t1", nt.Headers)
	}
	if ng["sender_id"] != og["sender_id"] || ng["kind"] != og["kind"] {
		t.Fatalf("replay sender/kind=%v/%v want %v/%v", ng["sender_id"], ng["kind"], og["sender_id"], og["kind"])
	}
	if ng["idempotency_key"] != "replay:"+origID {
		t.Fatalf("replay idempotency_key=%v want replay:%s", ng["idempotency_key"], origID)
	}

	second, err := d.Replay(ctx, env, origID)
	if err != nil {
		t.Fatalf("second replay: %v", err)
	}
	if second["status"] != "duplicate" || second["message_id"] != newID || second["replayed_from"] != origID {
		t.Fatalf("second replay=%v want duplicate id=%s", second, newID)
	}
	var n int
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM message`).Scan(&n); err != nil {
		t.Fatalf("count messages: %v", err)
	}
	if n != 2 {
		t.Fatalf("message rows=%d want 2 (original + one replay)", n)
	}
	if got := events.count("message.replayed"); got != 1 {
		t.Fatalf("message.replayed events=%d want 1", got)
	}
}

// Replay must not leak another environment's message: an id outside the caller's
// scope is not_found, exactly like an unknown id.
func TestReplay_ScopedNotFound(t *testing.T) {
	database := openDB(t)
	d := New(Options{DB: database})
	ctx := context.Background()
	if _, err := d.UpsertSender(ctx, env, map[string]any{
		"key": "mail", "type": "email", "spec": map[string]any{"from_email": "bot@acme.test"},
	}); err != nil {
		t.Fatalf("upsert sender: %v", err)
	}
	acc, err := d.Accept(ctx, env, SendRequest{
		SenderKey: "mail", To: []string{"human@acme.test"}, Subject: "s", Body: "b",
	})
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	id := acc["message_id"].(string)

	if _, err := d.Replay(ctx, env, "msg_missing"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("unknown id err=%v want not_found", err)
	}
	other := ports.EnvScope{WorkspaceID: "default", EnvironmentID: "prod"}
	if _, err := d.Replay(ctx, other, id); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-env err=%v want not_found", err)
	}
}

// Replay rejects originals whose data can no longer be replayed instead of
// panicking or silently sending a different target.
func TestReplay_RejectsUnusableOriginal(t *testing.T) {
	database := openDB(t)
	d := New(Options{DB: database, Transports: map[string]ports.SenderTransport{"email": &fakeTransport{}}})
	ctx := context.Background()
	snd, err := d.UpsertSender(ctx, env, map[string]any{
		"key": "mail", "type": "email", "spec": map[string]any{"from_email": "bot@acme.test"},
	})
	if err != nil {
		t.Fatalf("upsert sender: %v", err)
	}
	senderID, _ := snd["id"].(string)
	acc, err := d.Accept(ctx, env, SendRequest{
		SenderID: senderID, To: []string{"human@acme.test"}, Subject: "s", Body: "b",
	})
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	id := acc["message_id"].(string)

	if _, err := database.ExecContext(ctx, `UPDATE message SET target='{not json' WHERE id=?`, id); err != nil {
		t.Fatalf("corrupt target: %v", err)
	}
	wantValidation(t, replayErr(d, ctx, env, id))

	if _, err := database.ExecContext(ctx, `UPDATE message SET target='{"subject":"s","body":"b","request_hash":"h"}' WHERE id=?`, id); err != nil {
		t.Fatalf("clear recipients: %v", err)
	}
	wantValidation(t, replayErr(d, ctx, env, id))

	// A sender row can outlive its sender only when FK enforcement was bypassed
	// (the API delete is blocked by the message FK). Replay must still fail
	// validation rather than treating the missing sender as internal success.
	snd2, err := d.UpsertSender(ctx, env, map[string]any{
		"key": "mail2", "type": "email", "spec": map[string]any{"from_email": "bot2@acme.test"},
	})
	if err != nil {
		t.Fatalf("upsert sender2: %v", err)
	}
	sender2, _ := snd2["id"].(string)
	acc2, err := d.Accept(ctx, env, SendRequest{
		SenderID: sender2, To: []string{"human@acme.test"}, Subject: "s", Body: "b",
	})
	if err != nil {
		t.Fatalf("accept second: %v", err)
	}
	if _, err := database.ExecContext(ctx, `PRAGMA foreign_keys=OFF`); err != nil {
		t.Fatalf("disable fk: %v", err)
	}
	if _, err := database.ExecContext(ctx, `DELETE FROM sender WHERE id=?`, sender2); err != nil {
		t.Fatalf("delete sender2: %v", err)
	}
	if _, err := database.ExecContext(ctx, `PRAGMA foreign_keys=ON`); err != nil {
		t.Fatalf("restore fk: %v", err)
	}
	wantValidation(t, replayErr(d, ctx, env, acc2["message_id"].(string)))
}

func replayErr(d *Dispatcher, ctx context.Context, env ports.EnvScope, id string) error {
	_, err := d.Replay(ctx, env, id)
	return err
}

func wantValidation(t *testing.T, err error) {
	t.Helper()
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.HTTPStatus != 422 {
		t.Fatalf("err=%v want validation (422)", err)
	}
}
