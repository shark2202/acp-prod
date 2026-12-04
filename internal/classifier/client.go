package classifier

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"acpprod/internal/platform/netpolicy"
	"acpprod/internal/ports"
	secret "acpprod/internal/secret-resolver"
)

const (
	verdictContinue   = "continue"
	verdictNeedsHuman = "needs_human"
	verdictErrored    = "errored"

	defaultTimeout   = 5 * time.Second
	maxRequestBytes  = 16 << 10
	maxResponseBytes = 64 << 10
)

// Options configures the classifier client.
type Options struct {
	// URL is the operator-configured classifier endpoint. Empty disables the
	// adapter (New returns a nil client and nil error).
	URL string
	// Model is the optional model name sent with every request
	// (ACP_PROD_CLASSIFIER_MODEL).
	Model string
	// APIKeyRef is an optional secret reference. Only env:NAME and file:/path
	// are accepted; a raw literal is rejected so a key cannot be pasted into a
	// config value that is later logged. Empty disables the Authorization
	// header.
	APIKeyRef string
	// Timeout bounds one request. <=0 uses 5s. The Sentinel evaluator also
	// applies its own deadline around the call.
	Timeout time.Duration
	// AllowPrivate permits a loopback plain-http endpoint for a local sidecar.
	// Public production endpoints stay https-only. When true, https is still
	// accepted and dialed directly; plain http is restricted to loopback.
	AllowPrivate bool
	// HTTPClient overrides the HTTP client (tests inject one). Its redirect
	// policy is always replaced with a deny-all policy.
	HTTPClient *http.Client
}

// Client implements ports.ClassifyFn over a bounded HTTP JSON exchange.
type Client struct {
	url    string
	model  string
	apiKey string
	client *http.Client
}

// classifyRequest is the v1 request body. Field names are part of the wire
// contract documented in doc.go.
type classifyRequest struct {
	Model          string `json:"model,omitempty"`
	SessionID      string `json:"session_id"`
	LastReport     string `json:"last_report,omitempty"`
	WaitingSeconds int    `json:"waiting_seconds"`
}

// classifyResponse is the strict v1 response body. Unknown fields are rejected.
type classifyResponse struct {
	Kind       string  `json:"kind"`
	Confidence float64 `json:"confidence,omitempty"`
	Reason     string  `json:"reason,omitempty"`
}

// New validates the endpoint and resolves the optional API key. An empty URL
// returns (nil, nil): the caller keeps its current nil-classifier behavior.
func New(ctx context.Context, opt Options) (*Client, error) {
	rawURL := strings.TrimSpace(opt.URL)
	if rawURL == "" {
		return nil, nil
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return nil, errors.New("classifier: malformed url")
	}
	if u.User != nil {
		return nil, errors.New("classifier: url must not contain credentials")
	}
	if err := validateURL(ctx, u, rawURL, opt.AllowPrivate); err != nil {
		return nil, fmt.Errorf("classifier: %w", err)
	}
	key, err := resolveAPIKey(ctx, opt.APIKeyRef)
	if err != nil {
		return nil, err
	}
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	var client http.Client
	if opt.HTTPClient != nil {
		client = *opt.HTTPClient
	}
	if client.Timeout == 0 {
		client.Timeout = timeout
	}
	// A redirect is an endpoint change: never follow one. A 3xx becomes a
	// non-2xx response and therefore a fail-safe classifier error.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if client.Transport == nil {
		client.Transport = netpolicy.SafeTransport(opt.AllowPrivate)
	}
	return &Client{url: rawURL, model: strings.TrimSpace(opt.Model), apiKey: key, client: &client}, nil
}

// ClassifyFn returns the bound function for RuntimeConfig wiring. A nil client
// returns nil so the evaluator keeps its nil-classifier fail-safe path.
func (c *Client) ClassifyFn() ports.ClassifyFn {
	if c == nil {
		return nil
	}
	return c.Classify
}

// Classify sends one bounded request and validates the strict JSON verdict.
// Every failure returns the fail-safe errored verdict plus an error; the
// evaluator converts that into NOOP.
func (c *Client) Classify(ctx context.Context, in ports.ClassifyInput) (ports.ClassifyResult, error) {
	body, err := json.Marshal(classifyRequest{
		Model:          c.model,
		SessionID:      in.SessionID,
		LastReport:     in.LastReport,
		WaitingSeconds: in.WaitingSeconds,
	})
	if err != nil {
		return errored(), errors.New("classifier: marshal request")
	}
	if len(body) > maxRequestBytes {
		return errored(), errors.New("classifier: request exceeds limit")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return errored(), errors.New("classifier: build request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		// The wrapped error is transport text (timeout/connection), never a
		// header or key. Avoid echoing the URL to keep operator config out of
		// logs/errors.
		return errored(), fmt.Errorf("classifier: request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return errored(), fmt.Errorf("classifier: upstream status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return errored(), errors.New("classifier: read response")
	}
	if len(raw) > maxResponseBytes {
		return errored(), errors.New("classifier: response exceeds limit")
	}
	var out classifyResponse
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		return errored(), errors.New("classifier: invalid response JSON")
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return errored(), errors.New("classifier: trailing response data")
	}
	if out.Confidence < 0 || out.Confidence > 1 {
		return errored(), errors.New("classifier: confidence outside [0,1]")
	}
	switch out.Kind {
	case verdictContinue, verdictNeedsHuman, verdictErrored:
		return ports.ClassifyResult{Kind: out.Kind, Confidence: out.Confidence, Reason: out.Reason}, nil
	default:
		// Includes "done", which FR-SEN4 forbids: unknown verdicts are errored
		// and never treated as continue.
		return errored(), errors.New("classifier: response verdict outside the allowed enum")
	}
}

func errored() ports.ClassifyResult { return ports.ClassifyResult{Kind: verdictErrored} }

// validateURL enforces the outbound policy: https public endpoints by default;
// a plain-http endpoint only for loopback when private targets are explicitly
// enabled (local sidecar). This keeps the local acceptance/development path
// usable without weakening the production default.
func validateURL(ctx context.Context, u *url.URL, raw string, allowPrivate bool) error {
	switch u.Scheme {
	case "https":
		if allowPrivate {
			return nil
		}
		return netpolicy.CheckURL(ctx, raw, false)
	case "http":
		if !allowPrivate {
			return errors.New("url must be https unless private targets are explicitly allowed")
		}
		host := strings.ToLower(u.Hostname())
		if host == "localhost" {
			return nil
		}
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.IsLoopback() {
			return errors.New("plain-http url must target loopback")
		}
		return nil
	default:
		return errors.New("url scheme must be https")
	}
}

// resolveAPIKey resolves the optional env:/file: reference through the shared
// secret resolver. Raw literals are rejected so a key cannot be committed in a
// config value that is later logged. Errors carry only the reference, never the
// resolved value.
func resolveAPIKey(ctx context.Context, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", nil
	}
	if !strings.HasPrefix(ref, "env:") && !strings.HasPrefix(ref, "file:") {
		return "", errors.New("classifier: api key must be an env: or file: reference")
	}
	sec, err := secret.New().Resolve(ctx, ref)
	if err != nil {
		return "", fmt.Errorf("classifier: resolve api key: %w", err)
	}
	key := strings.TrimSpace(string(sec.Value))
	if key == "" {
		return "", errors.New("classifier: api key reference resolved empty")
	}
	return key, nil
}
