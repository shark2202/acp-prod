package notifier

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"acpprod/internal/ports"
)

func envelope(channel string) ports.NotificationEnvelope {
	return ports.NotificationEnvelope{
		SessionID:    "sess_1",
		EscalationID: "esc_1",
		Channel:      channel,
		Title:        "t",
		Body:         "b",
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
		t.Fatalf("duplicate: status=%q want duplicate", rc)
	}
	if inboxCalled {
		t.Fatal("duplicate must not re-deliver")
	}
}
