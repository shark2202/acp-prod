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
	"net/url"
	"strings"
	"time"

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

// NewWebhookTransport builds an outbound webhook transport.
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
	client := opt.Client
	if client == nil {
		client = &http.Client{Timeout: opt.Timeout}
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

// CheckURL validates an outbound URL against the SSRF policy. Scheme must be
// https and, unless allowPrivate, every resolved address must be public.
func CheckURL(ctx context.Context, raw string, allowPrivate bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return &ports.Error{Code: "invalid_outbound_url", Message: "malformed url", HTTPStatus: 422}
	}
	if u.Scheme != "https" {
		return &ports.Error{Code: "invalid_outbound_url", Message: "webhook url must be https", HTTPStatus: 422}
	}
	host := u.Hostname()
	if allowPrivate {
		return nil
	}
	if ip, perr := netip.ParseAddr(host); perr == nil {
		if isForbiddenIP(ip) {
			return &ports.Error{Code: "invalid_outbound_url", Message: "target address is not public", HTTPStatus: 422}
		}
		return nil
	}
	// Resolve the host with a bounded context; a literal private target is a
	// classic SSRF pivot.
	dctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	addrs, lerr := net.DefaultResolver.LookupNetIP(dctx, "ip", host)
	if lerr != nil {
		return &ports.Error{Code: "invalid_outbound_url", Message: "cannot resolve host", HTTPStatus: 422}
	}
	for _, a := range addrs {
		if isForbiddenIP(a) {
			return &ports.Error{Code: "invalid_outbound_url", Message: "target address is not public", HTTPStatus: 422}
		}
	}
	return nil
}

// isForbiddenIP reports loopback, private, link-local, ULA and unspecified
// addresses that an outbound webhook must never reach.
func isForbiddenIP(ip netip.Addr) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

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
