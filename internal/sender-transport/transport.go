// Package sender implements the ACP SenderTransport port and the outbound
// message pipeline (detailed-design/sender-transport.md): accept -> reserve ->
// send -> complete, with suppression, quota, idempotency and reply routing.
//
// The module imports only the standard library, internal/platform/db and
// internal/ports; it never imports a sibling implementation package.
package sender

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"acpprod/internal/platform/netpolicy"
	"acpprod/internal/ports"
)

// DeliverError classifies a transport failure so the pipeline knows whether to
// retry. Only timeout/5xx/429 are retryable (design §4); everything else is
// terminal.
type DeliverError struct {
	Code       string
	Retryable  bool
	HTTPStatus int
	Err        error
}

func (e *DeliverError) Error() string {
	if e.Err != nil {
		return e.Code + ": " + e.Err.Error()
	}
	return e.Code
}

func (e *DeliverError) Unwrap() error { return e.Err }

func deliverErr(code string, retryable bool, status int, err error) *DeliverError {
	return &DeliverError{Code: code, Retryable: retryable, HTTPStatus: status, Err: err}
}

// asDeliverError extracts a *DeliverError, defaulting to terminal when a
// transport returns a bare error.
func asDeliverError(err error) *DeliverError {
	var de *DeliverError
	if errors.As(err, &de) {
		return de
	}
	return &DeliverError{Code: "delivery_error", Retryable: false, Err: err}
}

// signHMAC returns the lowercase hex HMAC-SHA256 of body under secret.
func signHMAC(secret, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// --- outbound webhook transport --------------------------------------------

const (
	defaultWebhookTimeout = 10 * time.Second
	defaultMaxResponse    = 64 << 10
)

// WebhookOptions configures the outbound webhook transport.
type WebhookOptions struct {
	// Client overrides the HTTP client (tests inject a TLS-trusting client).
	Client *http.Client
	// Timeout bounds one delivery (<=0 uses 10s).
	Timeout time.Duration
	// AllowPrivate permits loopback/private targets. Production keeps this false
	// so SSRF targets are rejected; in-process tests that target 127.0.0.1 set it.
	AllowPrivate bool
	// Resolver resolves a sender's secret_ref so the body can be HMAC-signed.
	// Nil means unsigned delivery.
	Resolver ports.SecretResolver
	// MaxResponseBytes bounds the response body read (<=0 uses 64 KiB).
	MaxResponseBytes int64
	// Now is injectable for deterministic receipts.
	Now func() time.Time
}

// WebhookTransport is the outbound webhook SenderTransport. It posts the message
// body to the sender's configured URL and treats only timeout/5xx/429 as
// retryable.
type WebhookTransport struct {
	opt    WebhookOptions
	client *http.Client
}

var _ ports.SenderTransport = (*WebhookTransport)(nil)

// NewWebhookTransport builds an outbound webhook transport. The delivery client
// always installs (a) a redirect policy that re-validates every hop against the
// same SSRF policy and (b) a dialer that resolves once, rejects forbidden
// addresses, and connects to the validated IP (so a DNS rebind between Verify
// and Send cannot reach a private target).
func NewWebhookTransport(opt WebhookOptions) *WebhookTransport {
	if opt.Timeout <= 0 {
		opt.Timeout = defaultWebhookTimeout
	}
	if opt.MaxResponseBytes <= 0 {
		opt.MaxResponseBytes = defaultMaxResponse
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	var client *http.Client
	if opt.Client == nil {
		client = netpolicy.SafeClient(nil, opt.Timeout, opt.AllowPrivate)
	} else {
		// Never mutate a caller-supplied client; enforce the redirect policy on a
		// copy (tests inject clients with a TLS-trusting transport).
		client = netpolicy.SafeClient(opt.Client, opt.Timeout, opt.AllowPrivate)
	}
	return &WebhookTransport{opt: opt, client: client}
}

// Type implements ports.SenderTransport.
func (t *WebhookTransport) Type() string { return "webhook" }

// Verify enforces the fixed outbound URL policy (SND3): https only and no SSRF
// targets unless explicitly allowed for in-process tests.
func (t *WebhookTransport) Verify(ctx context.Context, s ports.Sender) error {
	raw := specString(s.Spec, "url")
	if raw == "" {
		return &ports.Error{Code: "invalid_outbound_url", Message: "sender spec missing url", HTTPStatus: 422}
	}
	return CheckURL(ctx, raw, t.opt.AllowPrivate)
}

// Send posts the message to its sender URL. The URL, method, static headers and
// secret_ref travel in Message.Meta (assembled from the persisted sender spec
// at send time), never in argv or logs.
func (t *WebhookTransport) Send(ctx context.Context, msg ports.Message) (ports.DeliveryReceipt, error) {
	raw := metaString(msg.Meta, "url")
	if raw == "" {
		return ports.DeliveryReceipt{}, deliverErr("invalid_outbound_url", false, 422, nil)
	}
	// Re-validate at send time: Send must be safe even when a caller did not run
	// Verify first, and the redirect policy re-checks every subsequent hop.
	if err := CheckURL(ctx, raw, t.opt.AllowPrivate); err != nil {
		return ports.DeliveryReceipt{}, deliverErr("invalid_outbound_url", false, http.StatusUnprocessableEntity, err)
	}
	method := metaString(msg.Meta, "method")
	if method == "" {
		method = http.MethodPost
	}
	body := []byte(msg.Body)
	cctx, cancel := context.WithTimeout(ctx, t.opt.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, method, raw, strings.NewReader(msg.Body))
	if err != nil {
		return ports.DeliveryReceipt{}, deliverErr("invalid_outbound_url", false, 422, err)
	}
	contentType := metaString(msg.Meta, "content_type")
	if contentType == "" {
		contentType = "application/json"
	}
	req.Header.Set("Content-Type", contentType)
	for k, v := range msg.Headers {
		req.Header.Set(k, v)
	}
	// Sign with the resolved sender secret when one is configured.
	if ref := metaString(msg.Meta, "secret_ref"); ref != "" && t.opt.Resolver != nil {
		secret, serr := t.opt.Resolver.Resolve(cctx, ref)
		if serr != nil {
			return ports.DeliveryReceipt{}, deliverErr("secret_unresolved", false, 422, serr)
		}
		req.Header.Set("X-ACP-Signature", signHMAC(secret.Value, body))
	}
	resp, err := t.client.Do(req)
	if err != nil {
		// The shared policy can reject at redirect or dial time, after the
		// URL-level CheckURL above; that is terminal, not retryable.
		var npe *netpolicy.Error
		if errors.As(err, &npe) {
			return ports.DeliveryReceipt{}, deliverErr("invalid_outbound_url", false, http.StatusUnprocessableEntity, err)
		}
		// A redirect/URL policy rejection is terminal, not a retryable transport
		// failure: retrying an SSRF target cannot succeed.
		var pe *ports.Error
		if errors.As(err, &pe) && pe.Code == "invalid_outbound_url" {
			return ports.DeliveryReceipt{}, deliverErr("invalid_outbound_url", false, http.StatusUnprocessableEntity, err)
		}
		// Network/timeout failures are retryable.
		return ports.DeliveryReceipt{}, deliverErr("webhook_delivery_failed", true, 502, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, t.opt.MaxResponseBytes))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		id := resp.Header.Get("X-ACP-Message-Id")
		return ports.DeliveryReceipt{
			ID:                id,
			Status:            "sent",
			ProviderMessageID: id,
			At:                t.opt.Now().UTC(),
		}, nil
	}
	retryable := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
	return ports.DeliveryReceipt{}, deliverErr("webhook_delivery_failed", retryable, resp.StatusCode,
		errors.New("webhook returned "+resp.Status))
}

// CheckURL validates an outbound URL against the shared SSRF policy. Scheme must
// be https and, unless allowPrivate, every resolved address must be public.
func CheckURL(ctx context.Context, raw string, allowPrivate bool) error {
	if err := netpolicy.CheckURL(ctx, raw, allowPrivate); err != nil {
		return &ports.Error{Code: "invalid_outbound_url", Message: err.Error(), HTTPStatus: http.StatusUnprocessableEntity}
	}
	return nil
}

// redirectPolicy re-validates every redirect hop against the same SSRF policy
// as Verify. Without it, an already-verified public URL could 302 to a private
// or metadata address (D6 blocker: the client followed redirects by default).
func redirectPolicy(allowPrivate bool) func(*http.Request, []*http.Request) error {
	inner := netpolicy.RedirectPolicy(allowPrivate)
	return func(req *http.Request, via []*http.Request) error {
		if err := inner(req, via); err != nil {
			return &ports.Error{Code: "invalid_outbound_url", Message: err.Error(), HTTPStatus: http.StatusUnprocessableEntity}
		}
		return nil
	}
}

// safeWebhookTransport is the production delivery transport. Proxy is nil on
// purpose: an environment proxy would resolve the target itself and bypass the
// pinned dialer. The dialer resolves once, validates every address, and connects
// to a validated IP, so a DNS rebind between Verify and Send cannot reach a
// private target.
func safeWebhookTransport(allowPrivate bool) *http.Transport {
	return netpolicy.SafeTransport(allowPrivate)
}

// safeDialContext returns the shared policy dialer (kept as a package-local
// wrapper so the D6 regression tests exercise the exact transport path).
func safeDialContext(allowPrivate bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return netpolicy.DialContext(allowPrivate)
}

// isForbiddenIP is the package-local name used by the D6 regression tests; the
// policy itself lives in internal/platform/netpolicy so every outbound component
// shares one implementation.
func isForbiddenIP(ip netip.Addr) bool { return netpolicy.IsForbiddenIP(ip) }

// --- small spec/meta helpers ------------------------------------------------

func specString(spec map[string]any, key string) string {
	if spec == nil {
		return ""
	}
	v, _ := spec[key].(string)
	return v
}

func metaString(meta map[string]any, key string) string {
	if meta == nil {
		return ""
	}
	v, _ := meta[key].(string)
	return v
}
