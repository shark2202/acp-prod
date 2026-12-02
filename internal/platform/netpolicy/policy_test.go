package netpolicy

import (
	"context"
	"net/http"
	"net/netip"
	"testing"
	"time"
)

func TestCheckURLPolicy(t *testing.T) {
	ctx := context.Background()
	blocked := []string{
		"",
		"http://example.com/hook",
		"https://127.0.0.1/hook",
		"https://[::1]/hook",
		"https://[::ffff:0.0.0.0]/hook",
		"https://[::ffff:127.0.0.1]/hook",
		"https://169.254.169.254/latest/meta-data/",
		"https://10.0.0.1/hook",
		"https://192.168.1.1/hook",
		"https://[fd00::1]/hook",
		"https://[64:ff9b::a9fe:a9fe]/hook", // NAT64 of 169.254.169.254
		"https://[2002:a9fe:a9fe::1]/hook",  // 6to4 of 169.254.169.254
	}
	for _, raw := range blocked {
		if err := CheckURL(ctx, raw, false); err == nil {
			t.Errorf("CheckURL(%q) allowed a forbidden target", raw)
		}
	}
	allowed := []string{
		"https://8.8.8.8/hook",
		"https://[64:ff9b::808:808]/hook", // NAT64 of public 8.8.8.8
	}
	for _, raw := range allowed {
		if err := CheckURL(ctx, raw, false); err != nil {
			t.Errorf("CheckURL(%q) rejected a public target: %v", raw, err)
		}
	}
	if err := CheckURL(ctx, "https://127.0.0.1/hook", true); err != nil {
		t.Errorf("allowPrivate should permit loopback: %v", err)
	}
	if err := CheckURL(ctx, "http://127.0.0.1/hook", true); err == nil {
		t.Error("http must stay rejected even with allowPrivate")
	}
}

func TestRedirectPolicyRejectsForbiddenHop(t *testing.T) {
	policy := RedirectPolicy(false)
	req, err := http.NewRequest(http.MethodGet, "https://169.254.169.254/latest/meta-data/", nil)
	if err != nil {
		t.Fatal(err)
	}
	via := []*http.Request{{}}
	if err := policy(req, via); err == nil {
		t.Fatal("redirect to a metadata address was allowed")
	}
}

func TestIsForbiddenIPNormalizesMapped(t *testing.T) {
	for _, raw := range []string{"::ffff:0.0.0.0", "::ffff:127.0.0.1", "0.0.0.0", "127.0.0.1", "169.254.169.254"} {
		ip := netip.MustParseAddr(raw)
		if !IsForbiddenIP(ip) {
			t.Errorf("IsForbiddenIP(%s)=false, want true", raw)
		}
	}
	for _, raw := range []string{"8.8.8.8", "1.1.1.1"} {
		if IsForbiddenIP(netip.MustParseAddr(raw)) {
			t.Errorf("IsForbiddenIP(%s)=true, want false", raw)
		}
	}
}

func TestSafeClientInstallsPolicy(t *testing.T) {
	c := SafeClient(nil, 3*time.Second, false)
	if c.Timeout != 3*time.Second {
		t.Fatalf("timeout=%v want 3s", c.Timeout)
	}
	if c.CheckRedirect == nil {
		t.Fatal("SafeClient must install a redirect policy")
	}
	if c.Transport == nil {
		t.Fatal("SafeClient must install a transport")
	}
	// A caller-supplied client is copied, never mutated.
	base := &http.Client{Timeout: time.Second}
	c2 := SafeClient(base, 3*time.Second, false)
	if base.CheckRedirect != nil {
		t.Fatal("SafeClient mutated the caller's client")
	}
	if c2.Timeout != time.Second {
		t.Fatalf("caller timeout overridden: %v", c2.Timeout)
	}
}
