package sender

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"acpprod/internal/ports"
)

// roundTripFunc lets a test drive the webhook client without a network: each
// call returns a canned response so redirect policy is exercised deterministically.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func respWith(status int, location string) *http.Response {
	h := make(http.Header)
	if location != "" {
		h.Set("Location", location)
	}
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(""))}
}

// TestD6_SendRevalidatesTarget proves Send is safe without a prior Verify: a
// caller cannot bypass the URL policy by calling the transport directly, and
// the rejection is terminal (not retryable).
func TestD6_SendRevalidatesTarget(t *testing.T) {
	called := 0
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		called++
		return respWith(http.StatusOK, ""), nil
	})}
	tr := NewWebhookTransport(WebhookOptions{AllowPrivate: false, Client: client})
	_, err := tr.Send(context.Background(), ports.Message{Meta: map[string]any{"url": "http://127.0.0.1/hook"}})
	if err == nil {
		t.Fatal("Send to a private http target must be rejected")
	}
	var de *DeliverError
	if !errors.As(err, &de) || de.Code != "invalid_outbound_url" || de.Retryable {
		t.Fatalf("error=%v want terminal invalid_outbound_url", err)
	}
	if called != 0 {
		t.Fatalf("transport called %d times, want 0 (policy must run before dispatch)", called)
	}
}

// TestD6_RedirectToMetadataRejected is the regression for the D-G3 blocker: an
// already-verified public URL must not 302 into the cloud metadata endpoint.
// The initial URL is a public IP literal so CheckURL passes; the first hop
// returns 302 to 169.254.169.254 and CheckRedirect must abort before the second
// request is issued.
func TestD6_RedirectToMetadataRejected(t *testing.T) {
	calls := 0
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return respWith(http.StatusFound, "http://169.254.169.254/latest/meta-data/"), nil
	})}
	tr := NewWebhookTransport(WebhookOptions{AllowPrivate: false, Client: client})
	_, err := tr.Send(context.Background(), ports.Message{Meta: map[string]any{"url": "https://8.8.8.8/hook"}})
	if err == nil {
		t.Fatal("redirect to metadata endpoint must be rejected")
	}
	var de *DeliverError
	if !errors.As(err, &de) || de.Code != "invalid_outbound_url" || de.Retryable {
		t.Fatalf("error=%v want terminal invalid_outbound_url", err)
	}
	if calls != 1 {
		t.Fatalf("transport calls=%d want 1 (second hop must never be issued)", calls)
	}
}

// TestD6_RedirectPolicyRejectsPrivateAndNonHTTPS pins the per-hop policy itself,
// independent of the client machinery.
func TestD6_RedirectPolicyRejectsPrivateAndNonHTTPS(t *testing.T) {
	policy := redirectPolicy(false)
	cases := map[string]bool{
		"http://169.254.169.254/latest/meta-data/":  true, // metadata + not https
		"https://169.254.169.254/latest/meta-data/": true, // metadata
		"https://127.0.0.1/hook":                    true, // loopback
		"https://10.0.0.5/hook":                     true, // private
		"https://8.8.8.8/hook":                      false,
	}
	for raw, wantErr := range cases {
		req, err := http.NewRequest(http.MethodGet, raw, nil)
		if err != nil {
			t.Fatalf("new request %s: %v", raw, err)
		}
		err = policy(req, nil)
		if wantErr && err == nil {
			t.Fatalf("%s: policy allowed the hop, want rejection", raw)
		}
		if !wantErr && err != nil {
			t.Fatalf("%s: policy rejected a public hop: %v", raw, err)
		}
	}
}

// TestD6_AllowedRedirectStillFollowed proves the policy does not simply disable
// redirects: with explicit allowPrivate (in-process tests), a 302 is followed
// and the final 200 produces a sent receipt.
func TestD6_AllowedRedirectStillFollowed(t *testing.T) {
	var urls []string
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		urls = append(urls, req.URL.String())
		if len(urls) == 1 {
			return respWith(http.StatusFound, "https://127.0.0.1:9443/next"), nil
		}
		return respWith(http.StatusOK, ""), nil
	})}
	tr := NewWebhookTransport(WebhookOptions{AllowPrivate: true, Client: client})
	receipt, err := tr.Send(context.Background(), ports.Message{Meta: map[string]any{"url": "https://127.0.0.1:9443/hook"}})
	if err != nil {
		t.Fatalf("allowed redirect: %v", err)
	}
	if receipt.Status != "sent" || len(urls) != 2 {
		t.Fatalf("receipt=%+v urls=%v want sent after 2 hops", receipt, urls)
	}
}

// TestD6_DialRejectsForbidden pins the connection-time check that defeats a DNS
// rebind between Verify and Send: forbidden addresses are refused before any
// connection is attempted.
func TestD6_DialRejectsForbidden(t *testing.T) {
	dial := safeDialContext(false)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, addr := range []string{"127.0.0.1:443", "169.254.169.254:80", "10.0.0.5:443"} {
		conn, err := dial(ctx, "tcp", addr)
		if err == nil {
			conn.Close()
			t.Fatalf("dial %s succeeded, want a forbidden-address rejection", addr)
		}
	}
}

// TestD6_AllowedRedirectEndToEnd proves the real HTTP client still follows a
// legitimate redirect (two live TLS servers) when AllowPrivate is explicitly
// set; the policy blocks only forbidden hops, it does not disable redirects.
func TestD6_AllowedRedirectEndToEnd(t *testing.T) {
	var destHits int32
	dest := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&destHits, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer dest.Close()
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, dest.URL+"/next", http.StatusFound)
	}))
	defer origin.Close()

	// Both test servers use distinct self-signed certs; trust them for this test
	// only via a dedicated transport.
	client := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // test-only
	}}
	tr := NewWebhookTransport(WebhookOptions{AllowPrivate: true, Client: client, Timeout: 3 * time.Second})
	receipt, err := tr.Send(context.Background(), ports.Message{Meta: map[string]any{"url": origin.URL}})
	if err != nil {
		t.Fatalf("allowed redirect: %v", err)
	}
	if receipt.Status != "sent" {
		t.Fatalf("receipt status=%q want sent", receipt.Status)
	}
	if got := atomic.LoadInt32(&destHits); got != 1 {
		t.Fatalf("destination hits=%d want 1", got)
	}
}

// TestD6_DialRejectsLocalhostHostname covers the DNS path (a name resolving to a
// forbidden address), not just IP literals.
func TestD6_DialRejectsLocalhostHostname(t *testing.T) {
	dial := safeDialContext(false)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, err := dial(ctx, "tcp", net.JoinHostPort("localhost", "443"))
	if err == nil {
		conn.Close()
		t.Fatal("dial localhost succeeded, want a forbidden-address rejection")
	}
}
