// Package notifier implements the ACP Notifier port (detailed-design/notifier.md).
//
// It is stateless; channel policy is not its concern, but every outbound
// callback goes through internal/platform/netpolicy (https-only, no private
// targets by default). Each Send dispatches exactly one channel and
// returns that channel's receipt. The evaluator fans an escalation across its
// channels and aggregates receipts, so one failing channel never blocks another
// (invariant K2). The notifier never writes resource tables and never touches a
// session; the durable inbox is the escalation row itself.
//
// The boundary is the envelope, not the session: a notifier sees a bounded,
// redacted NotificationEnvelope and an opaque reply token, never the internal
// session id or any other Kernel state. Registry is the builtin/source swap
// surface (invariant K5) and IngestReply hands inbound replies back to the
// Kernel's ReplySink without interpreting them (invariant K4).
package notifier

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"acpprod/internal/platform/netpolicy"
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
	// AllowPrivate permits loopback/private callback targets. Production keeps
	// this false so a misconfigured callback cannot be used as an SSRF pivot;
	// in-process tests that target 127.0.0.1 set it.
	AllowPrivate bool
	// Timeout bounds one callback delivery.
	Timeout time.Duration
	// Inbox, when set, records a local inbox delivery. The escalation row is
	// already the durable inbox, so production wires this to a no-op/observer.
	Inbox func(ctx context.Context, env ports.NotificationEnvelope) error
	// ReplySink receives an inbound human reply. The notifier only forwards it:
	// ownership resolution (token -> unique open escalation) belongs to the
	// Kernel (invariants K2/K4), and a sink error only means "not acked".
	ReplySink ports.ReplySink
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
	client := netpolicy.SafeClient(opt.HTTPClient, opt.Timeout, opt.AllowPrivate)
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

// IngestReply forwards an inbound reply to the Kernel-provided sink. The
// notifier is stateless and never interprets the reply token or resolves its
// owner (invariant K4); a sink error only means the Kernel did not ack it.
// Without a wired sink the reply has nowhere to go: a typed 404, never a
// silent ack that would look like a delivered reply.
func (n *Notifier) IngestReply(ctx context.Context, r ports.Reply) error {
	if n.opt.ReplySink == nil {
		return &ports.Error{Code: "reply_unroutable", Message: "no reply sink wired", HTTPStatus: http.StatusNotFound}
	}
	return n.opt.ReplySink(ctx, r)
}

func (n *Notifier) inbox(ctx context.Context, env ports.NotificationEnvelope) (ports.DeliveryReceipt, error) {
	if n.opt.Inbox != nil {
		if err := n.opt.Inbox(ctx, env); err != nil {
			return ports.DeliveryReceipt{}, err
		}
	}
	return ports.DeliveryReceipt{ID: newID("ntf_"), Status: "delivered", At: time.Now().UTC()}, nil
}

// callbackPayload is the exact outbound JSON contract (docs/05 §5.12.4). It is
// a closed set: this struct is the only way to widen what a remote notifier
// sees, and the internal session id is deliberately absent (invariant K2).
type callbackPayload struct {
	NotificationID string         `json:"notification_id"`
	EscalationID   string         `json:"escalation_id"`
	Channel        string         `json:"channel"`
	Text           string         `json:"text"`
	Target         map[string]any `json:"target"`
	ReplyToken     string         `json:"reply_token,omitempty"`
	ThreadAnchor   string         `json:"thread_anchor,omitempty"`
	CreatedAt      time.Time      `json:"created_at"`
}

func (n *Notifier) callback(ctx context.Context, env ports.NotificationEnvelope) (ports.DeliveryReceipt, error) {
	if n.opt.CallbackURL == "" {
		return ports.DeliveryReceipt{ID: newID("ntf_"), Status: "skipped", At: time.Now().UTC()}, nil
	}
	cctx, cancel := context.WithTimeout(ctx, n.opt.Timeout)
	defer cancel()
	// The callback URL is operator-configured but still an outbound request: a
	// misconfigured or compromised value must not become an SSRF pivot.
	if err := netpolicy.CheckURL(cctx, n.opt.CallbackURL, n.opt.AllowPrivate); err != nil {
		return ports.DeliveryReceipt{}, &ports.Error{Code: "callback_url_blocked", Message: err.Error(), HTTPStatus: http.StatusUnprocessableEntity}
	}
	target := env.Target
	if target == nil {
		target = map[string]any{}
	}
	body, err := json.Marshal(callbackPayload{
		NotificationID: env.NotificationID,
		EscalationID:   env.EscalationID,
		Channel:        env.Channel,
		Text:           env.Text,
		Target:         target,
		ReplyToken:     env.ReplyToken,
		ThreadAnchor:   env.ThreadAnchor,
		CreatedAt:      env.CreatedAt,
	})
	if err != nil {
		return ports.DeliveryReceipt{}, err
	}
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, n.opt.CallbackURL, bytes.NewReader(body))
	if err != nil {
		return ports.DeliveryReceipt{}, ports.New("callback_failed", err.Error())
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := n.client.Do(req)
	if err != nil {
		// The shared policy can also reject at redirect or dial time.
		var npe *netpolicy.Error
		if errors.As(err, &npe) {
			return ports.DeliveryReceipt{}, &ports.Error{Code: "callback_url_blocked", Message: npe.Error(), HTTPStatus: http.StatusUnprocessableEntity}
		}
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
