package webhookmatcher

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

var testEnv = ports.EnvScope{WorkspaceID: "ws1", EnvironmentID: "env1"}

func openDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open("")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return d
}

type fakeInjector struct {
	mu    sync.Mutex
	calls []ports.TurnInput
	byKey map[string]ports.TurnID
}

func (f *fakeInjector) Prompt(_ context.Context, _ string, in ports.TurnInput) (ports.TurnID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.byKey == nil {
		f.byKey = map[string]ports.TurnID{}
	}
	if id, ok := f.byKey[in.IdempotencyKey]; ok {
		return id, nil
	}
	id := ports.TurnID("turn_" + strconv.Itoa(len(f.calls)))
	f.calls = append(f.calls, in)
	f.byKey[in.IdempotencyKey] = id
	return id, nil
}

func (f *fakeInjector) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeInjector) last() ports.TurnInput {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[len(f.calls)-1]
}

type recLog struct {
	mu     sync.Mutex
	events []ports.Event
}

func (r *recLog) Append(_ context.Context, evs []ports.Event) ([]uint64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	seqs := make([]uint64, len(evs))
	for i, e := range evs {
		r.events = append(r.events, e)
		seqs[i] = uint64(len(r.events))
	}
	return seqs, nil
}

func (r *recLog) Read(context.Context, uint64, int, ports.Filter) ([]ports.Event, uint64, error) {
	return nil, 0, nil
}

func (r *recLog) Subscribe(context.Context, ports.Filter, uint64) (<-chan ports.Event, error) {
	ch := make(chan ports.Event)
	close(ch)
	return ch, nil
}

func (r *recLog) Head(context.Context) (uint64, error) { return 0, nil }

func (r *recLog) types() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.events))
	for _, e := range r.events {
		out = append(out, e.Type)
	}
	return out
}

func (r *recLog) has(typ string) bool {
	for _, t := range r.types() {
		if t == typ {
			return true
		}
	}
	return false
}

func newIngress(t *testing.T, d *db.DB, inj Injector, events ports.EventLog, now time.Time) *Ingress {
	t.Helper()
	ing := New(d, Options{Now: func() time.Time { return now }, Injector: inj, Events: events})
	t.Cleanup(ing.Close)
	return ing
}

// waitIdle blocks until the ingress has persisted every submitted delivery and
// finished all async match/inject work.
func waitIdle(t *testing.T, ing *Ingress) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := ing.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle: %v", err)
	}
}

func createEndpoint(t *testing.T, ing *Ingress, secret string, maxBody int) (string, string) {
	t.Helper()
	out, err := ing.CreateEndpoint(context.Background(), testEnv, map[string]any{
		"name": "ci", "secret": secret, "max_body_bytes": maxBody,
	})
	if err != nil {
		t.Fatalf("CreateEndpoint: %v", err)
	}
	return out["id"].(string), out["endpoint_key"].(string)
}

func insertWebhookTrigger(t *testing.T, d *db.DB, name, endpointKey, method, prompt, filterExtra string) string {
	t.Helper()
	filter := map[string]any{"endpoint": endpointKey}
	if method != "" {
		filter["method"] = method
	}
	var conds []any
	if filterExtra != "" {
		_ = json.Unmarshal([]byte(filterExtra), &conds)
		filter["conditions"] = conds
	}
	rawFilter, _ := json.Marshal(filter)
	target, _ := json.Marshal(map[string]any{"kind": "session", "session": "sess_" + name})
	id := "trg_" + name
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := d.ExecContext(context.Background(), `
		INSERT INTO trigger
		  (id, key, workspace_id, environment_id, name, type, target, schedule,
		   webhook_filter, prompt_template, payload_mode, enabled, misfire_policy,
		   run_count, completed, generation, created_at, updated_at)
		VALUES (?, ?, 'ws1', 'env1', ?, 'webhook', ?, NULL, ?, ?, 'json_block', 1,
		        'skip', 0, 0, 1, ?, ?)`,
		id, id, name, string(target), string(rawFilter), prompt, now, now); err != nil {
		t.Fatalf("insert trigger: %v", err)
	}
	return id
}

func signedRequest(endpointKey, secret string, ts time.Time, body []byte) *http.Request {
	tsRaw := strconv.FormatInt(ts.Unix(), 10)
	req := httptest.NewRequest(http.MethodPost, "/hooks/"+endpointKey, bytes.NewReader(body))
	req.Header.Set("X-ACP-Timestamp", tsRaw)
	req.Header.Set("X-ACP-Signature", signHMAC([]byte(secret), tsRaw, body))
	return req
}

func TestW2_SignatureWindowAndBodyCap(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	ing := newIngress(t, openDB(t), &fakeInjector{}, nil, now)
	_, key := createEndpoint(t, ing, "s3cr3t", 64)
	body := []byte(`{"action":"completed"}`)

	// Valid signature is accepted with 202 (the no_match classification happens
	// on the async worker after the delivery is durable).
	code, out, err := ing.ReceiveHook(context.Background(), key, signedRequest(key, "s3cr3t", now, body))
	if err != nil || code != http.StatusAccepted {
		t.Fatalf("valid request: code=%d err=%v", code, err)
	}
	if out["status"] != "accepted" {
		t.Fatalf("status=%v want accepted", out["status"])
	}
	waitIdle(t, ing)
	deliveries, err := ing.ListDeliveries(context.Background(), testEnv, 10)
	if err != nil || len(deliveries) != 1 {
		t.Fatalf("deliveries=%v err=%v", deliveries, err)
	}
	if deliveries[0]["status"] != "no_match" {
		t.Fatalf("delivery status=%v want no_match", deliveries[0]["status"])
	}

	// Wrong secret is rejected with 401 invalid_signature.
	badReq := signedRequest(key, "wrong", now, body)
	_, _, err = ing.ReceiveHook(context.Background(), key, badReq)
	if pe, ok := err.(*ports.Error); !ok || pe.Code != "invalid_signature" || pe.HTTPStatus != 401 {
		t.Fatalf("bad signature: %v", err)
	}

	// Stale timestamp is rejected with 401 timestamp_out_of_window.
	stale := signedRequest(key, "s3cr3t", now.Add(-10*time.Minute), body)
	_, _, err = ing.ReceiveHook(context.Background(), key, stale)
	if pe, ok := err.(*ports.Error); !ok || pe.Code != "timestamp_out_of_window" {
		t.Fatalf("stale timestamp: %v", err)
	}

	// Oversized body is rejected with 413.
	big := bytes.Repeat([]byte("a"), 100)
	_, _, err = ing.ReceiveHook(context.Background(), key, signedRequest(key, "s3cr3t", now, big))
	if pe, ok := err.(*ports.Error); !ok || pe.Code != "payload_too_large" || pe.HTTPStatus != 413 {
		t.Fatalf("oversized body: %v", err)
	}

	// Unknown endpoint key is 404.
	_, _, err = ing.ReceiveHook(context.Background(), "whk_missing", signedRequest(key, "s3cr3t", now, body))
	if pe, ok := err.(*ports.Error); !ok || pe.Code != "webhook_endpoint_not_found" {
		t.Fatalf("unknown endpoint: %v", err)
	}
}

func TestW3_DedupReturnsSameDeliveryAndInjectsOnce(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	d := openDB(t)
	inj := &fakeInjector{}
	ing := newIngress(t, d, inj, nil, now)
	_, key := createEndpoint(t, ing, "s3cr3t", 1024)
	insertWebhookTrigger(t, d, "ci", key, "POST", "repo={{payload.repo}}", "")

	body := []byte(`{"action":"completed","repo":"acme/app"}`)
	req1 := signedRequest(key, "s3cr3t", now, body)
	code1, out1, err := ing.ReceiveHook(context.Background(), key, req1)
	if err != nil || code1 != http.StatusAccepted {
		t.Fatalf("first: code=%d err=%v", code1, err)
	}
	req2 := signedRequest(key, "s3cr3t", now, body)
	code2, out2, err := ing.ReceiveHook(context.Background(), key, req2)
	if err != nil || code2 != http.StatusAccepted {
		t.Fatalf("second: code=%d err=%v", code2, err)
	}
	if out2["status"] != "duplicate" {
		t.Fatalf("second status=%v want duplicate", out2["status"])
	}
	if out1["delivery_id"] != out2["delivery_id"] {
		t.Fatalf("duplicate delivery_id=%v want %v", out2["delivery_id"], out1["delivery_id"])
	}
	waitIdle(t, ing)
	if inj.count() != 1 {
		t.Fatalf("duplicate delivered %d injections, want 1", inj.count())
	}
}

func TestW5_MatchEndpointMethodJSONPathFanout(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	d := openDB(t)
	inj := &fakeInjector{}
	ing := newIngress(t, d, inj, nil, now)
	_, key := createEndpoint(t, ing, "s3cr3t", 4096)

	conds := `[{"path":"$.action","equals":"completed"},{"path":"$.conclusion","equals":"failure"}]`
	insertWebhookTrigger(t, d, "fix", key, "POST", "run={{payload.run_id}}", conds)
	insertWebhookTrigger(t, d, "notify", key, "", "notify {{payload.run_id}}", conds)
	// Condition does not match: must not receive a turn.
	insertWebhookTrigger(t, d, "success", key, "", "success path", `[{"path":"$.conclusion","equals":"success"}]`)
	// Different endpoint: must not match.
	insertWebhookTrigger(t, d, "other", "whk_other", "", "other path", "")

	body := []byte(`{"action":"completed","conclusion":"failure","run_id":8812,"repo":"acme/app"}`)
	code, _, err := ing.ReceiveHook(context.Background(), key, signedRequest(key, "s3cr3t", now, body))
	if err != nil || code != http.StatusAccepted {
		t.Fatalf("receive: code=%d err=%v", code, err)
	}
	waitIdle(t, ing)
	if inj.count() != 2 {
		t.Fatalf("injections=%d want 2", inj.count())
	}
	deliveries, err := ing.ListDeliveries(context.Background(), testEnv, 10)
	if err != nil || len(deliveries) != 1 {
		t.Fatalf("deliveries=%v err=%v", deliveries, err)
	}
	if matched, _ := deliveries[0]["matched_triggers"].([]string); len(matched) != 2 {
		t.Fatalf("matched=%v want 2 triggers", matched)
	}
	seen := map[string]bool{}
	for i := 0; i < inj.count(); i++ {
		seen[inj.calls[i].Source] = true
	}
	if !seen["webhook"] {
		t.Fatalf("injections not tagged source=webhook: %v", seen)
	}
	if !strings.Contains(inj.calls[0].Text, "run=8812") && !strings.Contains(inj.calls[1].Text, "run=8812") {
		t.Fatalf("payload not rendered into envelope")
	}
}

func TestW6_StatusTransitionsAndNoMatch(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	d := openDB(t)
	ing := newIngress(t, d, &fakeInjector{}, nil, now)
	epID, key := createEndpoint(t, ing, "s3cr3t", 4096)
	insertWebhookTrigger(t, d, "ci", key, "POST", "x", `[{"path":"$.action","equals":"completed"}]`)

	// Non-matching body -> no_match (recorded by the async worker).
	body := []byte(`{"action":"started"}`)
	_, out, err := ing.ReceiveHook(context.Background(), key, signedRequest(key, "s3cr3t", now, body))
	if err != nil {
		t.Fatal(err)
	}
	if out["status"] != "accepted" {
		t.Fatalf("response status=%v want accepted", out["status"])
	}
	waitIdle(t, ing)
	deliveries, err := ing.ListDeliveries(context.Background(), testEnv, 10)
	if err != nil || len(deliveries) != 1 {
		t.Fatalf("deliveries=%v err=%v", deliveries, err)
	}
	if deliveries[0]["status"] != "no_match" || deliveries[0]["endpoint_id"] != epID {
		t.Fatalf("delivery projection=%v", deliveries[0])
	}

	// Matching body -> injected.
	body = []byte(`{"action":"completed"}`)
	_, _, err = ing.ReceiveHook(context.Background(), key, signedRequest(key, "s3cr3t", now, body))
	if err != nil {
		t.Fatal(err)
	}
	waitIdle(t, ing)
	deliveries, _ = ing.ListDeliveries(context.Background(), testEnv, 10)
	statuses := map[string]bool{}
	for _, dv := range deliveries {
		statuses[dv["status"].(string)] = true
	}
	if !statuses["injected"] || !statuses["no_match"] {
		t.Fatalf("statuses=%v want injected+no_match", statuses)
	}
}

func TestW7_ReplayDoesNotReverifySignature(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	d := openDB(t)
	events := &recLog{}
	inj := &fakeInjector{}
	ing := newIngress(t, d, inj, events, now)
	epID, key := createEndpoint(t, ing, "s3cr3t", 4096)
	insertWebhookTrigger(t, d, "ci", key, "POST", "replay {{payload.run_id}}", "")

	body := []byte(`{"action":"completed","run_id":1}`)
	_, out, err := ing.ReceiveHook(context.Background(), key, signedRequest(key, "s3cr3t", now, body))
	if err != nil {
		t.Fatal(err)
	}
	waitIdle(t, ing)
	if inj.count() != 1 {
		t.Fatalf("initial injections=%d", inj.count())
	}

	// Rotate the secret: the old signature would now fail verification.
	if _, err := ing.UpdateEndpoint(context.Background(), testEnv, epID,
		map[string]any{"secret": "rotated"}); err != nil {
		t.Fatalf("UpdateEndpoint: %v", err)
	}
	replayed, err := ing.ReplayDelivery(context.Background(), testEnv, out["delivery_id"].(string), "ops@acme")
	if err != nil {
		t.Fatalf("ReplayDelivery: %v", err)
	}
	if replayed["delivery_id"] != out["delivery_id"] {
		t.Fatalf("replay delivery id=%v", replayed["delivery_id"])
	}
	if inj.count() != 2 {
		t.Fatalf("replay injections=%d want 2", inj.count())
	}
	if !events.has("webhook.replay") {
		t.Fatalf("webhook.replay event not emitted: %v", events.types())
	}
	// The replay event records the operator.
	for _, e := range events.events {
		if e.Type == "webhook.replay" {
			if e.Data["by"] != "ops@acme" {
				t.Fatalf("replay by=%v", e.Data["by"])
			}
		}
	}
}

// TestW8_SecretRotationDualRead covers FR-W8: after rotating the secret the new
// value always verifies, the old value verifies inside the grace window, and the
// old value is rejected once the window has elapsed.
func TestW8_SecretRotationDualRead(t *testing.T) {
	clock := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	d := openDB(t)
	ing := New(d, Options{
		Now:         func() time.Time { return clock },
		Injector:    &fakeInjector{},
		SecretGrace: time.Hour,
	})
	t.Cleanup(ing.Close)

	out, err := ing.CreateEndpoint(context.Background(), testEnv, map[string]any{
		"name": "rot", "secret": "old-secret", "max_body_bytes": 4096,
	})
	if err != nil {
		t.Fatalf("CreateEndpoint: %v", err)
	}
	epID := out["id"].(string)
	key := out["endpoint_key"].(string)
	body := []byte(`{"x":1}`)

	// Before rotation the old secret works.
	if code, _, err := ing.ReceiveHook(context.Background(), key,
		signedDedupRequest(key, "old-secret", "w8-before", clock, body)); err != nil || code != http.StatusAccepted {
		t.Fatalf("pre-rotation old secret: code=%d err=%v", code, err)
	}

	rotatedAt := clock
	if _, err := ing.UpdateEndpoint(context.Background(), testEnv, epID,
		map[string]any{"secret": "new-secret"}); err != nil {
		t.Fatalf("rotate: %v", err)
	}

	// New secret verifies immediately after rotation.
	if code, _, err := ing.ReceiveHook(context.Background(), key,
		signedDedupRequest(key, "new-secret", "w8-new", clock, body)); err != nil || code != http.StatusAccepted {
		t.Fatalf("new secret after rotation: code=%d err=%v", code, err)
	}
	// Old secret still verifies inside the grace window.
	clock = rotatedAt.Add(30 * time.Minute)
	if code, _, err := ing.ReceiveHook(context.Background(), key,
		signedDedupRequest(key, "old-secret", "w8-grace", clock, body)); err != nil || code != http.StatusAccepted {
		t.Fatalf("old secret inside grace window: code=%d err=%v", code, err)
	}

	// Once the window elapses the old secret is rejected and the new one still
	// verifies (timestamp is current, so this is a genuine signature failure).
	clock = rotatedAt.Add(2 * time.Hour)
	_, _, err = ing.ReceiveHook(context.Background(), key,
		signedDedupRequest(key, "old-secret", "w8-expired", clock, body))
	if pe, ok := err.(*ports.Error); !ok || pe.Code != "invalid_signature" || pe.HTTPStatus != 401 {
		t.Fatalf("old secret after window: err=%v want invalid_signature(401)", err)
	}
	if code, _, err := ing.ReceiveHook(context.Background(), key,
		signedDedupRequest(key, "new-secret", "w8-new-2", clock, body)); err != nil || code != http.StatusAccepted {
		t.Fatalf("new secret after window: code=%d err=%v", code, err)
	}

	var prevRef, rotatedRaw, untilRaw sql.NullString
	if err := d.QueryRowContext(context.Background(),
		`SELECT secret_prev_ref, secret_rotated_at, secret_prev_until FROM webhook_endpoint WHERE id = ?`,
		epID).Scan(&prevRef, &rotatedRaw, &untilRaw); err != nil {
		t.Fatalf("read rotation columns: %v", err)
	}
	if prevRef.String != "literal:old-secret" {
		t.Fatalf("secret_prev_ref=%q want literal:old-secret", prevRef.String)
	}
	if rotatedRaw.String == "" || untilRaw.String == "" {
		t.Fatalf("rotation timestamps not recorded: rotated=%q until=%q", rotatedRaw.String, untilRaw.String)
	}
}

func TestMatchPortUsesStoredDelivery(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	d := openDB(t)
	ing := newIngress(t, d, &fakeInjector{}, nil, now)
	epID, key := createEndpoint(t, ing, "s3cr3t", 4096)
	want := insertWebhookTrigger(t, d, "ci", key, "POST", "x", `[{"path":"$.action","equals":"completed"}]`)

	refs, err := ing.Match(context.Background(), testEnv, ports.WebhookDelivery{
		EndpointID: epID, Method: "POST",
		Body: []byte(`{"action":"completed"}`),
	})
	if err != nil {
		t.Fatalf("Match: %v", err)
	}
	if len(refs) != 1 || refs[0].TriggerID != want {
		t.Fatalf("refs=%v want %s", refs, want)
	}
}
