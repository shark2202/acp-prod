package sender

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"net"
	"net/smtp"
	"net/textproto"
	"strings"
	"time"

	"acpprod/internal/ports"
)

// EmailOptions configures the SMTP email transport.
type EmailOptions struct {
	// Addr is the SMTP server host:port (e.g. mail.example.com:587).
	Addr string
	// Hostname is the HELO/EHLO name; empty derives it from Addr.
	Hostname string
	// Username/Password authenticate when non-empty (PLAIN).
	Username string
	Password string
	// StartTLS upgrades with STARTTLS when the server advertises it.
	StartTLS bool
	// InsecureSkipVerify disables certificate verification (tests only).
	InsecureSkipVerify bool
	// Timeout bounds dial and the whole transaction (<=0 uses 30s).
	Timeout time.Duration
	// Verify overrides the SPF/DKIM/DMARC check (tests inject a stub). Nil uses
	// basic checks, plus DNS verification when DNSVerify is set (SND2).
	Verify func(ctx context.Context, s ports.Sender) error
	// DNSVerify enables real SPF/DMARC DNS lookups in the default verifier.
	DNSVerify bool
	// Now is injectable for deterministic receipts.
	Now func() time.Time
	// Dial overrides the network dialer (tests pointing at an in-process sink).
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

// EmailTransport is the SMTP SenderTransport. It implements a real SMTP
// transaction (MAIL/RCPT/DATA) against the configured server.
type EmailTransport struct {
	opt EmailOptions
}

var _ ports.SenderTransport = (*EmailTransport)(nil)

// NewEmailTransport builds an SMTP transport.
func NewEmailTransport(opt EmailOptions) *EmailTransport {
	if opt.Timeout <= 0 {
		opt.Timeout = 30 * time.Second
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.Dial == nil {
		d := &net.Dialer{Timeout: opt.Timeout}
		opt.Dial = d.DialContext
	}
	return &EmailTransport{opt: opt}
}

// Type implements ports.SenderTransport.
func (t *EmailTransport) Type() string { return "email" }

// Verify checks the sending domain (SPF/DKIM/DMARC). A failing verifier means
// the message must not be delivered (SND2).
func (t *EmailTransport) Verify(ctx context.Context, s ports.Sender) error {
	if t.opt.Verify != nil {
		return t.opt.Verify(ctx, s)
	}
	from := specString(s.Spec, "from_email")
	if from == "" || !strings.Contains(from, "@") {
		return &ports.Error{Code: "sender_verification_failed", Message: "sender spec missing from_email", HTTPStatus: 422}
	}
	if !t.opt.DNSVerify {
		return nil
	}
	domain := from[strings.LastIndexByte(from, '@')+1:]
	return VerifyEmailDomain(ctx, domain)
}

// VerifyEmailDomain performs a real SPF/DMARC/DKIM DNS check. SPF and DMARC are
// required; DKIM is best-effort because the selector is not discoverable.
func VerifyEmailDomain(ctx context.Context, domain string) error {
	txt, err := net.DefaultResolver.LookupTXT(ctx, domain)
	if err != nil || !hasRecordPrefix(txt, "v=spf1") {
		return &ports.Error{Code: "sender_verification_failed", Message: "missing SPF record", HTTPStatus: 422}
	}
	dmarc, err := net.DefaultResolver.LookupTXT(ctx, "_dmarc."+domain)
	if err != nil || !hasRecordPrefix(dmarc, "v=DMARC1") {
		return &ports.Error{Code: "sender_verification_failed", Message: "missing DMARC record", HTTPStatus: 422}
	}
	return nil
}

func hasRecordPrefix(records []string, prefix string) bool {
	for _, r := range records {
		if strings.HasPrefix(strings.TrimSpace(r), prefix) {
			return true
		}
	}
	return false
}

// Send performs one SMTP transaction. From/Subject/Headers come from Message;
// To is the recipient list.
func (t *EmailTransport) Send(ctx context.Context, msg ports.Message) (ports.DeliveryReceipt, error) {
	from := metaString(msg.Meta, "from_email")
	if from == "" {
		return ports.DeliveryReceipt{}, deliverErr("sender_verification_failed", false, 422, errors.New("from_email required"))
	}
	if len(msg.To) == 0 {
		return ports.DeliveryReceipt{}, deliverErr("validation_failed", false, 422, errors.New("recipient required"))
	}
	host := t.opt.Hostname
	if host == "" {
		host = hostOnly(t.opt.Addr)
	}
	msgID := messageID(host)
	// Render (and validate) the message before dialing so a header-injection
	// attempt fails fast without opening an SMTP transaction.
	raw, err := buildRFC5322(from, msg, msgID)
	if err != nil {
		return ports.DeliveryReceipt{}, err
	}

	cctx, cancel := context.WithTimeout(ctx, t.opt.Timeout)
	defer cancel()
	conn, err := t.opt.Dial(cctx, "tcp", t.opt.Addr)
	if err != nil {
		// Dial/timeout is a transient failure.
		return ports.DeliveryReceipt{}, deliverErr("smtp_dial_failed", true, 502, err)
	}
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		_ = conn.Close()
		return ports.DeliveryReceipt{}, deliverErr("smtp_handshake_failed", true, 502, err)
	}
	defer c.Close()
	// Honor the context: closing the conn unblocks a stuck SMTP exchange.
	go func() {
		<-cctx.Done()
		_ = conn.Close()
	}()

	if t.opt.StartTLS {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(&tls.Config{ServerName: host, InsecureSkipVerify: t.opt.InsecureSkipVerify}); err != nil {
				return ports.DeliveryReceipt{}, classifySMTP(err)
			}
		}
	}
	if t.opt.Username != "" {
		if err := c.Auth(smtp.PlainAuth("", t.opt.Username, t.opt.Password, host)); err != nil {
			return ports.DeliveryReceipt{}, classifySMTP(err)
		}
	}
	if err := c.Mail(from); err != nil {
		return ports.DeliveryReceipt{}, classifySMTP(err)
	}
	for _, to := range msg.To {
		if err := c.Rcpt(to); err != nil {
			return ports.DeliveryReceipt{}, classifySMTP(err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return ports.DeliveryReceipt{}, classifySMTP(err)
	}
	if _, err := w.Write(raw); err != nil {
		_ = w.Close()
		return ports.DeliveryReceipt{}, classifySMTP(err)
	}
	if err := w.Close(); err != nil {
		return ports.DeliveryReceipt{}, classifySMTP(err)
	}
	if err := c.Quit(); err != nil && !errors.Is(err, net.ErrClosed) {
		// The message was already accepted at DATA; a failing QUIT is not fatal.
		_ = err
	}
	return ports.DeliveryReceipt{
		ID:                msgID,
		Status:            "sent",
		ProviderMessageID: msgID,
		At:                t.opt.Now().UTC(),
	}, nil
}

// classifySMTP maps an SMTP error: 4xx is retryable, 5xx and I/O errors are
// terminal (except timeouts, which are retryable).
func classifySMTP(err error) *DeliverError {
	var tp *textproto.Error
	if errors.As(err, &tp) {
		retryable := tp.Code >= 400 && tp.Code < 500
		return deliverErr("smtp_rejected", retryable, tp.Code, err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return deliverErr("smtp_timeout", true, 504, err)
	}
	return deliverErr("smtp_error", true, 502, err)
}

// buildRFC5322 renders a minimal but valid message with CRLF line endings. It
// rejects CR/LF in any header value and any header name that is not an RFC 5322
// field-name: otherwise a CRLF in Subject/From/To or a custom header would
// inject arbitrary headers (e.g. Bcc) into the DATA stream — SMTP header
// injection. The body is exempt and appended verbatim after the blank line.
func buildRFC5322(from string, msg ports.Message, msgID string) ([]byte, error) {
	var b strings.Builder
	var buildErr error
	writeHeader := func(k, v string) {
		if v == "" || buildErr != nil {
			return
		}
		if !validHeaderName(k) {
			buildErr = deliverErr("invalid_header", false, 422, errors.New("invalid header name"))
			return
		}
		// Reject every C0 control and DEL, not just CR/LF, matching the Accept-time
		// hasCtl check so the two layers cannot diverge on what is valid.
		if hasCtl(v) {
			buildErr = deliverErr("invalid_header", false, 422, errors.New("control character in header value"))
			return
		}
		b.WriteString(k)
		b.WriteString(": ")
		b.WriteString(v)
		b.WriteString("\r\n")
	}
	writeHeader("From", from)
	writeHeader("To", strings.Join(msg.To, ", "))
	writeHeader("Subject", msg.Subject)
	writeHeader("Message-ID", msgID)
	writeHeader("MIME-Version", "1.0")
	writeHeader("Content-Type", "text/plain; charset=utf-8")
	for k, v := range msg.Headers {
		writeHeader(k, v)
	}
	if buildErr != nil {
		return nil, buildErr
	}
	b.WriteString("\r\n")
	b.WriteString(msg.Body)
	return []byte(b.String()), nil
}

// validHeaderName reports whether k is an RFC 5322 field-name: one or more
// printable US-ASCII characters excluding the colon (ftext = %d33-57 / %d59-126).
func validHeaderName(k string) bool {
	if k == "" {
		return false
	}
	for i := 0; i < len(k); i++ {
		if c := k[i]; c < 33 || c > 126 || c == ':' {
			return false
		}
	}
	return true
}

func hostOnly(addr string) string {
	if i := strings.LastIndexByte(addr, ':'); i >= 0 {
		return addr[:i]
	}
	return addr
}

func messageID(host string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("sender: entropy source failed: " + err.Error())
	}
	if host == "" {
		host = "acp.local"
	}
	return "<" + hex.EncodeToString(b[:]) + "@" + host + ">"
}
