// Package notifier implements the ACP Notifier port (detailed-design/notifier.md).
//
// It is stateless and policy-free: each Send dispatches exactly one channel and
// returns that channel's receipt. The evaluator fans an escalation across its
// channels and aggregates receipts, so one failing channel never blocks another
// (invariant K2). The notifier never writes resource tables and never touches a
// session; the durable inbox is the escalation row itself.
package notifier

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"acpprod/internal/ports"
)

const (
	defaultTimeout   = 5 * time.Second
	maxResponseBytes = 64 << 10
)

// Options configures the notifier's outlets.
type Options struct {
	// CallbackURL is the outbound webhook target. Empty disables the callback
	// outlet (Send returns a "skipped" receipt, never an error).
	CallbackURL string
	// HTTPClient overrides the callback client (tests inject an httptest client).
	HTTPClient *http.Client
	// Timeout bounds one callback delivery.
	Timeout time.Duration
	// Inbox, when set, records a local inbox delivery. The escalation row is
	// already the durable inbox, so production wires this to a no-op/observer.
	Inbox func(ctx context.Context, env ports.NotificationEnvelope) error
	// Delivered, when set, reports whether (escalation_id, channel) was already
	// notified. It lets a caller make Send idempotent without the notifier
	// touching the database directly (invariant K5).
	Delivered func(ctx context.Context, escalationID, channel string) (bool, error)
}

// Notifier implements ports.Notifier.
type Notifier struct {
	opt    Options
	client *http.Client
}

var _ ports.Notifier = (*Notifier)(nil)

// New builds a notifier.
func New(opt Options) *Notifier {
	if opt.Timeout <= 0 {
		opt.Timeout = defaultTimeout
	}
	client := opt.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: opt.Timeout}
	}
	return &Notifier{opt: opt, client: client}
}

// Send dispatches one channel named by env.Channel and returns its receipt.
// Failures are returned as errors so the caller can record a per-channel
// notify_failed timeline entry; a failure never corrupts another channel.
func (n *Notifier) Send(ctx context.Context, env ports.NotificationEnvelope) (ports.DeliveryReceipt, error) {
	if n.opt.Delivered != nil {
		dup, err := n.opt.Delivered(ctx, env.EscalationID, env.Channel)
		if err != nil {
			return ports.DeliveryReceipt{}, err
		}
		if dup {
			return ports.DeliveryReceipt{ID: newID("ntf_"), Status: "duplicate", At: time.Now().UTC()}, nil
		}
	}
	switch env.Channel {
	case "inbox":
		return n.inbox(ctx, env)
	case "callback":
		return n.callback(ctx, env)
	default:
		// email/channel are B-phase transports and unknown plugin routes are not
		// linked in the A3 MVP: report skipped, not failed.
		return ports.DeliveryReceipt{ID: newID("ntf_"), Status: "skipped", At: time.Now().UTC()}, nil
	}
}

func (n *Notifier) inbox(ctx context.Context, env ports.NotificationEnvelope) (ports.DeliveryReceipt, error) {
	if n.opt.Inbox != nil {
		if err := n.opt.Inbox(ctx, env); err != nil {
			return ports.DeliveryReceipt{}, err
		}
	}
	return ports.DeliveryReceipt{ID: newID("ntf_"), Status: "delivered", At: time.Now().UTC()}, nil
}

func (n *Notifier) callback(ctx context.Context, env ports.NotificationEnvelope) (ports.DeliveryReceipt, error) {
	if n.opt.CallbackURL == "" {
		return ports.DeliveryReceipt{ID: newID("ntf_"), Status: "skipped", At: time.Now().UTC()}, nil
	}
	body, err := json.Marshal(map[string]any{
		"escalation_id": env.EscalationID,
		"session_id":    env.SessionID,
		"channel":       env.Channel,
		"title":         env.Title,
		"body":          env.Body,
		"meta":          env.Meta,
	})
	if err != nil {
		return ports.DeliveryReceipt{}, err
	}
	cctx, cancel := context.WithTimeout(ctx, n.opt.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, n.opt.CallbackURL, bytes.NewReader(body))
	if err != nil {
		return ports.DeliveryReceipt{}, ports.New("callback_failed", err.Error())
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := n.client.Do(req)
	if err != nil {
		return ports.DeliveryReceipt{}, &ports.Error{Code: "callback_failed", Message: err.Error(), HTTPStatus: 502}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ports.DeliveryReceipt{}, &ports.Error{Code: "callback_failed", Message: "callback returned " + resp.Status, HTTPStatus: 502}
	}
	return ports.DeliveryReceipt{ID: newID("ntf_"), Status: "delivered", At: time.Now().UTC()}, nil
}

func newID(prefix string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("notifier: entropy source failed: " + err.Error())
	}
	return prefix + hex.EncodeToString(b[:])
}
