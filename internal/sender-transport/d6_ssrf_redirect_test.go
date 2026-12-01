package sender

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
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

// TestD6_ForbiddenIPMappedAndSpecialForms is the D-G3 round-2 regression: an
// IPv4-mapped IPv6 literal (::ffff:0.0.0.0) reached loopback because the old
// classifier did not normalize 4-in-6 addresses. Every special-use form must be
// refused, while genuinely public destinations (including public addresses
// embedded in NAT64/6to4 and mapped public IPv4) stay allowed.
func TestD6_ForbiddenIPMappedAndSpecialForms(t *testing.T) {
	forbidden := []string{
		"::ffff:0.0.0.0",         // mapped unspecified -> loopback
		"::ffff:127.0.0.1",       // mapped loopback
		"::ffff:10.0.0.1",        // mapped private
		"::ffff:169.254.169.254", // mapped link-local metadata
		"::ffff:100.64.0.1",      // mapped CGNAT
		"::127.0.0.1",            // IPv4-compatible (::/96)
		"0.0.0.0",
		"0.1.2.3",    // this-network
		"100.64.0.1", // CGNAT
		"192.0.2.1",  // documentation
		"198.18.0.1", // benchmarking
		"240.0.0.1",  // reserved
		"224.0.0.1",  // multicast
		"::1",
		"fe80::1",
		"2001::1",            // Teredo
		"64:ff9b::a00:1",     // NAT64 embedding 10.0.0.1
		"2002:a00:1::",       // 6to4 embedding 10.0.0.1
		"64:ff9b:1::a00:1",   // RFC 8215 local-use NAT64 (whole prefix refused)
		"64:ff9b:1::808:808", // local-use NAT64 even with a public embedding
		"192.88.99.1",        // deprecated 6to4 relay anycast
	}
	for _, raw := range forbidden {
		ip, err := netip.ParseAddr(raw)
		if err != nil {
			t.Fatalf("parse %s: %v", raw, err)
		}
		if !isForbiddenIP(ip) {
			t.Errorf("isForbiddenIP(%s)=false, want forbidden", raw)
		}
	}
	allowed := []string{
		"8.8.8.8",
		"1.1.1.1",
		"::ffff:8.8.8.8",       // mapped public IPv4
		"2606:4700:4700::1111", // public IPv6
		"64:ff9b::808:808",     // NAT64 embedding 8.8.8.8
		"2002:808:808::",       // 6to4 embedding 8.8.8.8
	}
	for _, raw := range allowed {
		ip, err := netip.ParseAddr(raw)
		if err != nil {
			t.Fatalf("parse %s: %v", raw, err)
		}
		if isForbiddenIP(ip) {
			t.Errorf("isForbiddenIP(%s)=true, want allowed", raw)
		}
	}
}

// TestD6_CheckURLRejectsMappedForms pins the URL-level guard for the literal
// forms that bypassed it: CheckURL must reject mapped unspecified/loopback and
// private NAT64 literals, but not a public NAT64 address.
func TestD6_CheckURLRejectsMappedForms(t *testing.T) {
	ctx := context.Background()
	for _, raw := range []string{
		"https://[::ffff:0.0.0.0]:8443/hook",
		"https://[::ffff:127.0.0.1]/hook",
		"https://[::ffff:10.0.0.1]/hook",
		"https://[64:ff9b::a00:1]/hook",
	} {
		if err := CheckURL(ctx, raw, false); err == nil {
			t.Fatalf("CheckURL(%s) allowed a forbidden literal", raw)
		}
	}
	if err := CheckURL(ctx, "https://[64:ff9b::808:808]/hook", false); err != nil {
		t.Fatalf("CheckURL rejected a public NAT64 address: %v", err)
	}
}

// TestD6_DialRejectsMappedForms pins the connection-time guard for mapped
// literals (the path the D-G3 probe used to reach a local listener).
func TestD6_DialRejectsMappedForms(t *testing.T) {
	dial := safeDialContext(false)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, addr := range []string{
		"[::ffff:0.0.0.0]:443",
		"[::ffff:127.0.0.1]:443",
		"[::ffff:10.0.0.1]:443",
		"[::ffff:169.254.169.254]:80",
	} {
		conn, err := dial(ctx, "tcp", addr)
		if err == nil {
			conn.Close()
			t.Fatalf("dial %s succeeded, want a forbidden-address rejection", addr)
		}
	}
}

// TestD6_SendRejectsMappedUnspecified reproduces the D-G3 round-2 probe: a
// concrete TCP listener counts accepts while Send targets the mapped-unspecified
// literal. Send must reject before any connection, so the listener sees zero.
func TestD6_SendRejectsMappedUnspecified(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	var accepted int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			atomic.AddInt32(&accepted, 1)
			c.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port

	tr := NewWebhookTransport(WebhookOptions{AllowPrivate: false, Timeout: 500 * time.Millisecond})
	_, err = tr.Send(context.Background(), ports.Message{Meta: map[string]any{
		"url": fmt.Sprintf("https://[::ffff:0.0.0.0]:%d/hook", port),
	}})
	var de *DeliverError
	if !errors.As(err, &de) || de.Code != "invalid_outbound_url" || de.Retryable {
		t.Fatalf("error=%v want terminal invalid_outbound_url", err)
	}
	time.Sleep(50 * time.Millisecond) // give a hypothetical dial a moment to land
	if got := atomic.LoadInt32(&accepted); got != 0 {
		t.Fatalf("listener accepted %d connection(s); Send must reject before dialing", got)
	}
}
