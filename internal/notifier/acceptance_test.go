package notifier

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"acpprod/internal/ports"
)

// N2：Send 返回逐通道回执；单通道崩溃不影响其他通道。
func TestAcceptance_N2(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	inboxCalled := false
	n := New(Options{
		CallbackURL:  srv.URL,
		HTTPClient:   srv.Client(),
		AllowPrivate: true,
		Inbox: func(context.Context, ports.NotificationEnvelope) error {
			inboxCalled = true
			return nil
		},
	})

	// The crashing channel returns its own error (no panic, no hang).
	if _, err := n.Send(context.Background(), envelope("callback")); err == nil {
		t.Fatal("N2: callback failure must surface as an error")
	}
	// The other channel is still delivered independently.
	rc, err := n.Send(context.Background(), envelope("inbox"))
	if err != nil {
		t.Fatalf("N2: inbox after callback failure: %v", err)
	}
	if rc.Status != "delivered" || !inboxCalled {
		t.Fatalf("N2: inbox receipt=%+v called=%v want delivered+called", rc, inboxCalled)
	}
}
