// Package netpolicy is the single outbound-address policy shared by every
// component that makes operator- or tenant-configured outbound requests
// (sender webhooks and notifier callbacks). Keeping one implementation means a
// bypass fixed here cannot stay open in a sibling package.
//
// The policy is: https only, literal and resolved addresses must be public
// unless allowPrivate is explicitly set, redirects are re-validated hop by hop,
// and the connection is dialed to the address that was validated (no DNS
// rebinding between check and connect).
package netpolicy

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"time"
)

// Error is a policy rejection. Callers map it to their own public error code
// (invalid_outbound_url for senders, callback_url_blocked for notifiers).
type Error struct{ Message string }

func (e *Error) Error() string { return e.Message }

func reject(msg string) error { return &Error{Message: msg} }

// CheckURL validates an outbound URL: scheme must be https and, unless
// allowPrivate, every resolved address must be public.
func CheckURL(ctx context.Context, raw string, allowPrivate bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return reject("malformed url")
	}
	if u.Scheme != "https" {
		return reject("url must be https")
	}
	host := u.Hostname()
	if allowPrivate {
		return nil
	}
	if ip, perr := netip.ParseAddr(host); perr == nil {
		if IsForbiddenIP(ip) {
			return reject("target address is not public")
		}
		return nil
	}
	// Resolve the host with a bounded context; a literal private target is a
	// classic SSRF pivot.
	dctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	addrs, lerr := net.DefaultResolver.LookupNetIP(dctx, "ip", host)
	if lerr != nil {
		return reject("cannot resolve host")
	}
	for _, a := range addrs {
		if IsForbiddenIP(a) {
			return reject("target address is not public")
		}
	}
	return nil
}

// RedirectPolicy re-validates every redirect hop against the same policy.
// Without it, an already-validated public URL could 302 to a private or
// metadata address.
func RedirectPolicy(allowPrivate bool) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return reject("too many redirects")
		}
		return CheckURL(req.Context(), req.URL.String(), allowPrivate)
	}
}

// SafeTransport returns the production outbound transport. Proxy is nil on
// purpose: an environment proxy would resolve the target itself and bypass the
// pinned dialer. The dialer resolves once, validates every address, and connects
// to a validated IP, so a DNS rebind between check and connect cannot reach a
// private target.
func SafeTransport(allowPrivate bool) *http.Transport {
	return &http.Transport{
		Proxy:                  nil,
		DialContext:            DialContext(allowPrivate),
		ForceAttemptHTTP2:      true,
		TLSHandshakeTimeout:    10 * time.Second,
		IdleConnTimeout:        90 * time.Second,
		MaxIdleConnsPerHost:    2,
		MaxResponseHeaderBytes: 64 << 10,
	}
}

// SafeClient wraps base (or a fresh client) with the redirect policy and, when
// base has no transport, the pinned dialer. A caller-supplied transport is
// preserved (in-process tests rely on a TLS-trusting transport); the redirect
// policy is always replaced.
func SafeClient(base *http.Client, timeout time.Duration, allowPrivate bool) *http.Client {
	var c http.Client
	if base != nil {
		c = *base
	}
	if c.Timeout == 0 {
		c.Timeout = timeout
	}
	c.CheckRedirect = RedirectPolicy(allowPrivate)
	if c.Transport == nil {
		c.Transport = SafeTransport(allowPrivate)
	}
	return &c
}

// DialContext returns a dialer that enforces the address policy at connection
// time. With allowPrivate it dials the given address directly (in-process tests
// and explicitly permissive deployments).
func DialContext(allowPrivate bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if allowPrivate {
			return dialer.DialContext(ctx, network, addr)
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, reject("target has no addresses")
		}
		for _, ip := range ips {
			if IsForbiddenIP(ip) {
				return nil, reject("target address is not public")
			}
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
	}
}

// extraForbiddenV4 lists special-use IPv4 blocks that are not covered by the
// netip predicates (this-network, CGNAT, documentation, benchmarking, reserved,
// multicast) but must never be outbound targets.
var extraForbiddenV4 = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), // deprecated 6to4 relay anycast
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

var (
	nat64Prefix   = netip.MustParsePrefix("64:ff9b::/96")
	sixToFourPrfx = netip.MustParsePrefix("2002::/16")
	teredoPrefix  = netip.MustParsePrefix("2001::/32")
	// extraForbiddenV6 covers translation/transition prefixes that embed IPv4 in
	// a non-standard position. They are rejected wholesale rather than decoded
	// (local-use NAT64 is for internal translation, never an outbound target).
	extraForbiddenV6 = []netip.Prefix{
		netip.MustParsePrefix("64:ff9b:1::/48"),
	}
)

// IsForbiddenIP reports loopback, private, link-local, ULA, unspecified,
// multicast and other special-use addresses that an outbound request must never
// reach. IPv4-mapped IPv6 (::ffff:a.b.c.d) is normalized first: netip's
// IsPrivate/IsLoopback/IsUnspecified do not classify 4-in-6 forms as IPv4, so
// ::ffff:0.0.0.0 previously slipped through as "public" (D-G3 round 2).
func IsForbiddenIP(ip netip.Addr) bool {
	if !ip.IsValid() {
		return true
	}
	ip = ip.Unmap()
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	if ip.Is4() {
		for _, p := range extraForbiddenV4 {
			if p.Contains(ip) {
				return true
			}
		}
		return false
	}
	// IPv6: reject IPv4-compatible ::a.b.c.d (all-zero high 96 bits), Teredo,
	// and classify the IPv4 destination embedded in NAT64 / 6to4 addresses
	// instead of allowing the translation prefix wholesale.
	b := ip.As16()
	zero96 := true
	for _, x := range b[:12] {
		if x != 0 {
			zero96 = false
			break
		}
	}
	if zero96 {
		return true
	}
	if teredoPrefix.Contains(ip) {
		return true
	}
	for _, p := range extraForbiddenV6 {
		if p.Contains(ip) {
			return true
		}
	}
	if nat64Prefix.Contains(ip) {
		return IsForbiddenIP(netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}))
	}
	if sixToFourPrfx.Contains(ip) {
		return IsForbiddenIP(netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]}))
	}
	return false
}
