package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
	snd "acpprod/internal/sender-transport"
)

// senderAdminAdapter mirrors the composition-root adapter (app/b_wiring.go):
// the dispatcher's CRUD/read methods are promoted; only the request-shaped
// methods are renamed.
type senderAdminAdapter struct{ *snd.Dispatcher }

func (a senderAdminAdapter) ProcessMessage(ctx context.Context, messageID string) error {
	return a.Dispatcher.Process(ctx, messageID)
}

func (a senderAdminAdapter) AcceptMessage(context.Context, ports.EnvScope, map[string]any) (map[string]any, error) {
	return nil, ports.ErrUnsupported
}

func (a senderAdminAdapter) ReplayMessage(context.Context, ports.EnvScope, string) (map[string]any, error) {
	return nil, ports.ErrUnsupported
}

func (a senderAdminAdapter) RouteReply(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error) {
	conversation, _ := body["conversation_token"].(string)
	from, _ := body["from"].(string)
	text, _ := body["text"].(string)
	return a.Dispatcher.RouteReply(ctx, env, snd.InboundReply{
		ConversationToken: conversation,
		From:              from,
		Text:              text,
	})
}

// sendCounter is a transport that records deliveries so the test can prove a
// quota rejection never reaches the outbound transport (no extra attempt).
type sendCounter struct {
	mu    sync.Mutex
	sends int
}

func (c *sendCounter) Type() string                               { return "email" }
func (c *sendCounter) Verify(context.Context, ports.Sender) error { return nil }
func (c *sendCounter) count() int                                 { c.mu.Lock(); defer c.mu.Unlock(); return c.sends }
func (c *sendCounter) Send(context.Context, ports.Message) (ports.DeliveryReceipt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sends++
	return ports.DeliveryReceipt{ID: "prov_1", Status: "sent", ProviderMessageID: "prov_1", At: time.Now().UTC()}, nil
}

func openSenderTestDB(t *testing.T) *db.DB {
	t.Helper()
	database, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := database.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

var senderTestEnv = ports.EnvScope{WorkspaceID: "ws_1", EnvironmentID: "env_1"}

func newSenderAPIServer(t *testing.T, d *snd.Dispatcher) *httptest.Server {
	t.Helper()
	srv := NewServer(Deps{
		Authenticator: staticAuth{tokens: map[string]ports.Principal{"tok": testPrincipal()}},
		SenderAdmin:   senderAdminAdapter{Dispatcher: d},
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func postProcess(t *testing.T, ts *httptest.Server, id string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/v1/messages/"+id+"/process", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer tok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST process %s: %v", id, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(raw)
}

func mustAccept(t *testing.T, d *snd.Dispatcher, key string) string {
	t.Helper()
	acc, err := d.Accept(context.Background(), senderTestEnv, snd.SendRequest{
		SenderKey:      "mail",
		To:             []string{"ok@a.test"},
		Subject:        "s",
		Body:           key,
		IdempotencyKey: key,
	})
	if err != nil {
		t.Fatalf("accept %s: %v", key, err)
	}
	return acc["message_id"].(string)
}

// FR-SND8: exhausting the daily sender quota must surface as the contract's
// structured 429 (problem+json quota_exceeded + Retry-After), while the message
// row stays failed/quota_exceeded for audit and idempotency and no delivery is
// attempted for the rejected message.
func TestProcessMessageQuotaExceededReturns429(t *testing.T) {
	database := openSenderTestDB(t)
	transport := &sendCounter{}
	d := snd.New(snd.Options{DB: database, Transports: map[string]ports.SenderTransport{"email": transport}})
	ctx := context.Background()

	if _, err := d.UpsertSender(ctx, senderTestEnv, map[string]any{
		"key": "mail", "type": "email", "daily_limit": 1,
		"spec": map[string]any{"from_email": "b@a.test"},
	}); err != nil {
		t.Fatalf("upsert sender: %v", err)
	}
	first := mustAccept(t, d, "snd8-first")
	over := mustAccept(t, d, "snd8-over")
	ts := newSenderAPIServer(t, d)

	// The allowed send keeps the existing 200 projection.
	resp, body := postProcess(t, ts, first)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("allowed send status=%d want 200: %s", resp.StatusCode, body)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(body), &sent); err != nil {
		t.Fatalf("decode sent projection: %v", err)
	}
	if sent["status"] != "sent" {
		t.Fatalf("allowed send status=%v want sent", sent["status"])
	}
	if got := transport.count(); got != 1 {
		t.Fatalf("deliveries after allowed send=%d want 1", got)
	}

	// Over-quota: structured 429, not a 200 with a failed projection.
	resp, body = postProcess(t, ts, over)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("over-quota status=%d want 429: %s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("over-quota content-type=%q want application/problem+json", ct)
	}
	ra := resp.Header.Get("Retry-After")
	if secs, err := strconv.Atoi(ra); err != nil || secs < 1 {
		t.Fatalf("Retry-After=%q want positive seconds", ra)
	}
	var doc problemDoc
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatalf("decode problem: %v", err)
	}
	if doc.Status != http.StatusTooManyRequests || doc.Code != "quota_exceeded" {
		t.Fatalf("problem status=%d code=%q want 429/quota_exceeded", doc.Status, doc.Code)
	}
	if doc.RetryAfter == nil || *doc.RetryAfter < 1 {
		t.Fatalf("problem retry_after=%v want positive", doc.RetryAfter)
	}

	// The row remains failed/quota_exceeded so audit and idempotent reuse see
	// the rejection even though HTTP reported it as 429.
	row, err := d.GetMessage(ctx, senderTestEnv, over)
	if err != nil {
		t.Fatalf("get over-quota message: %v", err)
	}
	if row["status"] != "failed" || row["error"] != "quota_exceeded" {
		t.Fatalf("over-quota row=%v want failed/quota_exceeded", row)
	}

	// No extra delivery attempt: the transport saw only the allowed message,
	// and re-processing the rejected id stays terminal without sending.
	if got := transport.count(); got != 1 {
		t.Fatalf("deliveries after quota rejection=%d want 1 (no extra attempt)", got)
	}
	resp, body = postProcess(t, ts, over)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("repeated over-quota status=%d want 429: %s", resp.StatusCode, body)
	}
	if got := transport.count(); got != 1 {
		t.Fatalf("deliveries after repeated process=%d want 1 (no extra delivery)", got)
	}
}

// A non-quota terminal failure is still a processed message: it keeps the 200
// projection so callers can read the recorded transport_unavailable outcome.
func TestProcessMessageTransportUnavailableKeeps200(t *testing.T) {
	database := openSenderTestDB(t)
	d := snd.New(snd.Options{DB: database}) // no email transport wired
	ctx := context.Background()
	if _, err := d.UpsertSender(ctx, senderTestEnv, map[string]any{
		"key": "mail", "type": "email",
		"spec": map[string]any{"from_email": "b@a.test"},
	}); err != nil {
		t.Fatalf("upsert sender: %v", err)
	}
	id := mustAccept(t, d, "snd8-unavailable")
	ts := newSenderAPIServer(t, d)

	resp, body := postProcess(t, ts, id)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("transport_unavailable status=%d want 200: %s", resp.StatusCode, body)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode projection: %v", err)
	}
	if out["status"] != "failed" || out["error"] != "transport_unavailable" {
		t.Fatalf("projection=%v want failed/transport_unavailable", out)
	}
}
