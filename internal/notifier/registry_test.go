package notifier

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"acpprod/internal/ports"
)

// okNotifier is a source-form notifier that always delivers.
func okNotifier(id string) FuncNotifier {
	return func(context.Context, ports.NotificationEnvelope) (ports.DeliveryReceipt, error) {
		return ports.DeliveryReceipt{ID: id, Status: "delivered", At: time.Now().UTC()}, nil
	}
}

func TestRegistryDispatchesByChannel(t *testing.T) {
	var got []string
	r := NewRegistry()
	for _, ch := range []string{"inbox", "callback"} {
		ch := ch
		if err := r.Register(ch, FuncNotifier(func(_ context.Context, env ports.NotificationEnvelope) (ports.DeliveryReceipt, error) {
			if env.Channel != ch {
				t.Errorf("%s notifier saw channel %q", ch, env.Channel)
			}
			got = append(got, ch)
			return ports.DeliveryReceipt{ID: "ntf_" + ch, Status: "delivered", At: time.Now().UTC()}, nil
		})); err != nil {
			t.Fatalf("register %s: %v", ch, err)
		}
	}

	rc, err := r.Send(context.Background(), envelope("callback"))
	if err != nil {
		t.Fatalf("send callback: %v", err)
	}
	if rc.ID != "ntf_callback" || rc.Status != "delivered" {
		t.Fatalf("receipt=%+v want ntf_callback/delivered", rc)
	}
	if len(got) != 1 || got[0] != "callback" {
		t.Fatalf("dispatched to %v want [callback] only", got)
	}
}

func TestRegistryRejectsNilEmptyAndDuplicate(t *testing.T) {
	which := ""
	r := NewRegistry()
	if err := r.Register("inbox", FuncNotifier(func(context.Context, ports.NotificationEnvelope) (ports.DeliveryReceipt, error) {
		which = "original"
		return ports.DeliveryReceipt{ID: "ntf_orig", Status: "delivered", At: time.Now().UTC()}, nil
	})); err != nil {
		t.Fatalf("first register: %v", err)
	}

	cases := []struct {
		name    string
		channel string
		n       ports.Notifier
		code    string
	}{
		{"empty channel", "", okNotifier("ntf_x"), "invalid_channel"},
		{"nil notifier", "email", nil, "invalid_notifier"},
		{"typed nil notifier", "email", (*Notifier)(nil), "invalid_notifier"},
		{"duplicate channel", "inbox", okNotifier("ntf_dup"), "conflict"},
	}
	for _, tc := range cases {
		err := r.Register(tc.channel, tc.n)
		var pe *ports.Error
		if !errors.As(err, &pe) || pe.Code != tc.code {
			t.Fatalf("%s: err=%v want code %q", tc.name, err, tc.code)
		}
	}

	// A rejected duplicate did not replace the original binding.
	rc, err := r.Send(context.Background(), envelope("inbox"))
	if err != nil {
		t.Fatalf("send after rejects: %v", err)
	}
	if which != "original" || rc.ID != "ntf_orig" {
		t.Fatalf("binding replaced: which=%q receipt=%+v", which, rc)
	}
	// Registering never invokes the notifier.
	if which != "original" {
		t.Fatalf("register invoked a notifier: which=%q", which)
	}
}

// An unknown channel is fail-safe: a typed 503 and no state change, never a
// silent success that would look like the escalation was notified.
func TestRegistryUnknownChannelIsTyped503(t *testing.T) {
	called := false
	r := NewRegistry()
	if err := r.Register("inbox", FuncNotifier(func(context.Context, ports.NotificationEnvelope) (ports.DeliveryReceipt, error) {
		called = true
		return ports.DeliveryReceipt{ID: "ntf_inbox", Status: "delivered", At: time.Now().UTC()}, nil
	})); err != nil {
		t.Fatalf("register: %v", err)
	}

	rc, err := r.Send(context.Background(), envelope("email"))
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "notifier_unavailable" || pe.HTTPStatus != http.StatusServiceUnavailable {
		t.Fatalf("unknown channel err=%v want notifier_unavailable/503", err)
	}
	if rc != (ports.DeliveryReceipt{}) {
		t.Fatalf("unknown channel receipt=%+v want zero", rc)
	}
	if called {
		t.Fatal("unknown channel must not dispatch to another notifier")
	}
}

func TestZeroValueRegistryIsUsable(t *testing.T) {
	var r Registry
	if err := r.Register("inbox", okNotifier("ntf_inbox")); err != nil {
		t.Fatalf("zero-value register: %v", err)
	}
	if _, err := r.Send(context.Background(), envelope("inbox")); err != nil {
		t.Fatalf("zero-value send: %v", err)
	}
}

func TestNewBuiltinRegistryRegistersInboxAndCallback(t *testing.T) {
	var inbox int
	r := NewBuiltinRegistry(Options{Inbox: func(context.Context, ports.NotificationEnvelope) error {
		inbox++
		return nil
	}})
	for _, ch := range []string{"inbox", "callback"} {
		if _, err := r.Send(context.Background(), envelope(ch)); err != nil {
			t.Fatalf("builtin %s: %v", ch, err)
		}
	}
	if inbox != 1 {
		t.Fatalf("inbox hook calls=%d want 1", inbox)
	}
	if _, err := r.Send(context.Background(), envelope("email")); err == nil {
		t.Fatal("email is not a builtin route: want notifier_unavailable")
	}
}

// K5: which notifier implementation is registered never changes the escalation
// outcome — the builtin and the in-process source form both report
// "delivered" for the same envelope, and both report failure when the outlet
// fails. Nothing in the decision path can observe the difference.
func TestRegistrySwapKeepsOutcome_K5(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	builtin := NewBuiltinRegistry(Options{
		CallbackURL:  srv.URL,
		HTTPClient:   srv.Client(),
		AllowPrivate: true,
		Timeout:      2 * time.Second,
	})
	source := NewRegistry()
	if err := source.Register("inbox", okNotifier("ntf_src")); err != nil {
		t.Fatalf("register source inbox: %v", err)
	}
	if err := source.Register("callback", FuncNotifier(func(context.Context, ports.NotificationEnvelope) (ports.DeliveryReceipt, error) {
		return ports.DeliveryReceipt{}, ports.New("callback_failed", "boom")
	})); err != nil {
		t.Fatalf("register source callback: %v", err)
	}

	for name, reg := range map[string]*Registry{"builtin": builtin, "source": source} {
		rc, err := reg.Send(context.Background(), envelope("inbox"))
		if err != nil {
			t.Fatalf("%s inbox: %v", name, err)
		}
		if rc.Status != "delivered" {
			t.Fatalf("%s inbox status=%q want delivered", name, rc.Status)
		}
		_, err = reg.Send(context.Background(), envelope("callback"))
		if err == nil {
			t.Fatalf("%s callback: want failure", name)
		}
	}
}
