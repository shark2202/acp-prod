package notifier

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"acpprod/internal/ports"
)

func envelope(channel string) ports.NotificationEnvelope {
	return ports.NotificationEnvelope{
		NotificationID: "ntf_1",
		EscalationID:   "esc_1",
		Channel:        channel,
		Text:           "continue or stop?",
		Target:         map[string]any{"notifier": channel},
		ReplyToken:     "rt_1",
		ThreadAnchor:   "th_1",
		CreatedAt:      time.Date(2026, 11, 30, 10, 12, 0, 0, time.UTC),
	}
}

func TestSendInboxDelivered(t *testing.T) {
	var got ports.NotificationEnvelope
	n := New(Options{Inbox: func(_ context.Context, env ports.NotificationEnvelope) error {
		got = env
		return nil
	}})
	rc, err := n.Send(context.Background(), envelope("inbox"))
	if err != nil {
		t.Fatalf("inbox send: %v", err)
	}
	if rc.Status != "delivered" || rc.ID == "" {
		t.Fatalf("inbox receipt=%+v want delivered+id", rc)
	}
	if got.EscalationID != "esc_1" {
		t.Fatalf("inbox hook got %+v", got)
	}
}

func TestSendCallbackDelivered(t *testing.T) {
	var received map[string]any
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method=%s want POST", r.Method)
		}
		_ = json.NewDecoder(r.Body).Decode(&received)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	n := New(Options{CallbackURL: srv.URL, HTTPClient: srv.Client(), AllowPrivate: true, Timeout: 2 * time.Second})
	rc, err := n.Send(context.Background(), envelope("callback"))
	if err != nil {
		t.Fatalf("callback send: %v", err)
	}
	if rc.Status != "delivered" {
		t.Fatalf("callback receipt=%+v want delivered", rc)
	}
	if received["escalation_id"] != "esc_1" || received["channel"] != "callback" {
		t.Fatalf("callback body=%v", received)
	}
}

// N2: a failing channel returns an error for that channel only; a subsequent
// (independent) channel still delivers.
func TestSendCallbackFailureDoesNotBlockOtherChannels(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	inboxCalled := false
	n := New(Options{
		CallbackURL:  srv.URL,
		HTTPClient:   srv.Client(),
		AllowPrivate: true,
		Timeout:      2 * time.Second,
		Inbox: func(context.Context, ports.NotificationEnvelope) error {
			inboxCalled = true
			return nil
		},
	})

	// The callback channel fails.
	_, err := n.Send(context.Background(), envelope("callback"))
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "callback_failed" || pe.HTTPStatus != http.StatusBadGateway {
		t.Fatalf("callback failure err=%v want callback_failed/502", err)
	}

	// A different channel is unaffected.
	rc, err := n.Send(context.Background(), envelope("inbox"))
	if err != nil {
		t.Fatalf("inbox after callback failure: %v", err)
	}
	if rc.Status != "delivered" || !inboxCalled {
		t.Fatalf("inbox receipt=%+v called=%v want delivered+called", rc, inboxCalled)
	}
}

// The callback URL is operator-configured, but a misconfigured or compromised
// value must not become an SSRF pivot: by default a loopback/private target is
// rejected before any request leaves the process.
func TestSendCallbackBlockedByPolicy(t *testing.T) {
	hit := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	n := New(Options{CallbackURL: srv.URL, HTTPClient: srv.Client(), Timeout: 2 * time.Second})
	_, err := n.Send(context.Background(), envelope("callback"))
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "callback_url_blocked" || pe.HTTPStatus != http.StatusUnprocessableEntity {
		t.Fatalf("blocked callback err=%v want callback_url_blocked/422", err)
	}
	if hit {
		t.Fatal("blocked callback still reached the target")
	}
}

// A plain-http callback is rejected even when private targets are allowed, so
// the payload is never sent in clear text.
func TestSendCallbackRequiresHTTPS(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	n := New(Options{CallbackURL: srv.URL, AllowPrivate: true, Timeout: 2 * time.Second})
	_, err := n.Send(context.Background(), envelope("callback"))
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "callback_url_blocked" {
		t.Fatalf("http callback err=%v want callback_url_blocked", err)
	}
}

func TestSendUnconfiguredAndUnknownAreSkipped(t *testing.T) {
	n := New(Options{}) // no callback URL
	for _, ch := range []string{"callback", "email", "channel", "weird"} {
		rc, err := n.Send(context.Background(), envelope(ch))
		if err != nil {
			t.Fatalf("%s: unexpected error %v", ch, err)
		}
		if rc.Status != "skipped" {
			t.Fatalf("%s: status=%q want skipped", ch, rc.Status)
		}
	}
}

func TestSendDuplicateShortCircuits(t *testing.T) {
	inboxCalled := false
	n := New(Options{
		Delivered: func(context.Context, string, string) (bool, error) { return true, nil },
		Inbox: func(context.Context, ports.NotificationEnvelope) error {
			inboxCalled = true
			return nil
		},
	})
	rc, err := n.Send(context.Background(), envelope("inbox"))
	if err != nil {
		t.Fatalf("duplicate send: %v", err)
	}
	if rc.Status != "duplicate" {
		t.Fatalf("duplicate: status=%q want duplicate", rc.Status)
	}
	if inboxCalled {
		t.Fatal("duplicate must not re-deliver")
	}
}

// K2: the callback body is the closed, sanitized contract (docs/05 §5.12.4).
// It carries the new envelope fields and must never contain the internal
// session id — not as a field, not nested in a meta bag.
func TestCallbackBodyIsSanitized_K2(t *testing.T) {
	var raw []byte
	var received map[string]any
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ = io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &received)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	n := New(Options{CallbackURL: srv.URL, HTTPClient: srv.Client(), AllowPrivate: true, Timeout: 2 * time.Second})
	if _, err := n.Send(context.Background(), envelope("callback")); err != nil {
		t.Fatalf("callback send: %v", err)
	}
	if strings.Contains(strings.ToLower(string(raw)), "session") {
		t.Fatalf("K2: callback body leaks a session identifier: %s", raw)
	}
	want := map[string]any{
		"notification_id": "ntf_1",
		"escalation_id":   "esc_1",
		"channel":         "callback",
		"text":            "continue or stop?",
		"reply_token":     "rt_1",
		"thread_anchor":   "th_1",
	}
	for k, v := range want {
		if got, ok := received[k]; !ok || got != v {
			t.Fatalf("K2: callback body[%q]=%v (present=%v) want %v: %s", k, got, ok, v, raw)
		}
	}
	target, ok := received["target"].(map[string]any)
	if !ok || target["notifier"] != "callback" {
		t.Fatalf("K2: callback target=%v want {notifier:callback}", received["target"])
	}
	if _, ok := received["created_at"]; !ok {
		t.Fatalf("K2: callback body missing created_at: %s", raw)
	}
	for _, legacy := range []string{"title", "body", "meta", "session_id"} {
		if _, ok := received[legacy]; ok {
			t.Fatalf("K2: callback body carries %q: %s", legacy, raw)
		}
	}
}

// The optional envelope fields are omitted, not serialized as empty strings.
func TestCallbackBodyOmitsOptionalFields(t *testing.T) {
	var received map[string]any
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&received)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	env := envelope("callback")
	env.ReplyToken, env.ThreadAnchor = "", ""
	n := New(Options{CallbackURL: srv.URL, HTTPClient: srv.Client(), AllowPrivate: true, Timeout: 2 * time.Second})
	if _, err := n.Send(context.Background(), env); err != nil {
		t.Fatalf("callback send: %v", err)
	}
	for _, optional := range []string{"reply_token", "thread_anchor"} {
		if _, ok := received[optional]; ok {
			t.Fatalf("%q must be omitted when empty: %v", optional, received)
		}
	}
}

// K2: the inbox hook sees exactly the same envelope, and the envelope type has
// no field that could carry the internal session id.
func TestInboxEnvelopeHasNoSessionID_K2(t *testing.T) {
	var got ports.NotificationEnvelope
	n := New(Options{Inbox: func(_ context.Context, env ports.NotificationEnvelope) error {
		got = env
		return nil
	}})
	if _, err := n.Send(context.Background(), envelope("inbox")); err != nil {
		t.Fatalf("inbox send: %v", err)
	}

	typ := reflect.TypeOf(got)
	for i := 0; i < typ.NumField(); i++ {
		if strings.Contains(strings.ToLower(typ.Field(i).Name), "session") {
			t.Fatalf("K2: NotificationEnvelope exposes field %q", typ.Field(i).Name)
		}
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal inbox envelope: %v", err)
	}
	if strings.Contains(strings.ToLower(string(raw)), "session") {
		t.Fatalf("K2: inbox envelope serializes a session identifier: %s", raw)
	}
	if got.NotificationID != "ntf_1" || got.EscalationID != "esc_1" || got.ReplyToken != "rt_1" || got.ThreadAnchor != "th_1" {
		t.Fatalf("K2: inbox envelope=%+v want the sanitized payload", got)
	}
}

func TestIngestReplyForwards(t *testing.T) {
	var got ports.Reply
	n := New(Options{ReplySink: func(_ context.Context, r ports.Reply) error {
		got = r
		return nil
	}})
	want := ports.Reply{EscalationID: "esc_1", Text: "continue", By: "human"}
	if err := n.IngestReply(context.Background(), want); err != nil {
		t.Fatalf("ingest reply: %v", err)
	}
	if got != want {
		t.Fatalf("reply sink got %+v want %+v", got, want)
	}
}

// N3: a sink error only means "not acked"; it is returned verbatim and never
// interpreted as a business outcome.
func TestIngestReplyPropagatesSinkError(t *testing.T) {
	boom := errors.New("kernel did not ack")
	n := New(Options{ReplySink: func(context.Context, ports.Reply) error { return boom }})
	if err := n.IngestReply(context.Background(), ports.Reply{Text: "continue"}); !errors.Is(err, boom) {
		t.Fatalf("ingest reply err=%v want %v", err, boom)
	}
}

// A notifier with no reply sink cannot route a reply: typed 404, never a
// silent success that would look like the Kernel accepted it.
func TestIngestReplyWithoutSinkIsUnroutable(t *testing.T) {
	n := New(Options{})
	err := n.IngestReply(context.Background(), ports.Reply{Text: "continue"})
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "reply_unroutable" || pe.HTTPStatus != http.StatusNotFound {
		t.Fatalf("ingest reply err=%v want reply_unroutable/404", err)
	}
}
