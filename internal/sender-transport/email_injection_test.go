package sender

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"acpprod/internal/ports"
)

// Regression for the SMTP header injection caught by the throwaway probe: a
// CRLF in any header field must be rejected before the DATA stream, never
// written out. Covers Subject, From, To, and custom header name/value.
func TestSND_EmailRejectsHeaderInjection(t *testing.T) {
	sink := startSMTPSink(t)
	tr := NewEmailTransport(EmailOptions{Addr: sink.addr, Hostname: "localhost", Timeout: 3 * time.Second})
	base := func() ports.Message {
		return ports.Message{
			Kind:    "email",
			To:      []string{"human@acme.test"},
			Subject: "status",
			Body:    "body",
			Meta:    map[string]any{"from_email": "bot@acme.test"},
		}
	}
	cases := []struct {
		name string
		mut  func(*ports.Message)
	}{
		{"subject", func(m *ports.Message) { m.Subject = "hi\r\nBcc: evil@attacker.test" }},
		{"from", func(m *ports.Message) { m.Meta["from_email"] = "bot@acme.test\r\nBcc: evil@attacker.test" }},
		{"recipient", func(m *ports.Message) { m.To = []string{"human@acme.test\r\nBcc: evil@attacker.test"} }},
		{"header_value", func(m *ports.Message) { m.Headers = map[string]string{"X-Tag": "a\r\nBcc: evil@attacker.test"} }},
		{"header_name", func(m *ports.Message) { m.Headers = map[string]string{"X-Tag\r\nBcc": "evil@attacker.test"} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg := base()
			tc.mut(&msg)
			_, err := tr.Send(context.Background(), msg)
			if err == nil {
				t.Fatalf("CRLF in %s was not rejected", tc.name)
			}
			var de *DeliverError
			if !errors.As(err, &de) || de.Code != "invalid_header" {
				t.Fatalf("code want invalid_header, got %v", err)
			}
			if de.Retryable {
				t.Fatalf("header injection must be terminal, not retryable")
			}
		})
	}
	if got := len(sink.captured()); got != 0 {
		t.Fatalf("injected messages reached SMTP DATA: %d", got)
	}
}

// A legitimate multi-line body must still be delivered verbatim after the blank
// line and must never leak into the header block.
func TestSND_EmailBodyNewlinesAllowed(t *testing.T) {
	sink := startSMTPSink(t)
	tr := NewEmailTransport(EmailOptions{Addr: sink.addr, Hostname: "localhost", Timeout: 3 * time.Second})
	_, err := tr.Send(context.Background(), ports.Message{
		Kind:    "email",
		To:      []string{"human@acme.test"},
		Subject: "multi",
		Body:    "first\r\nsecond\r\nBcc: not-a-header",
		Meta:    map[string]any{"from_email": "bot@acme.test"},
	})
	if err != nil {
		t.Fatalf("legitimate body rejected: %v", err)
	}
	bodies := sink.captured()
	if len(bodies) != 1 {
		t.Fatalf("captured=%d want 1", len(bodies))
	}
	head, _, ok := strings.Cut(bodies[0], "\r\n\r\n")
	if !ok {
		t.Fatalf("message missing header/body separator: %q", bodies[0])
	}
	if strings.Contains(head, "Bcc:") {
		t.Fatalf("injected header in header block:\n%s", bodies[0])
	}
	if !strings.Contains(bodies[0], "first\r\nsecond\r\nBcc: not-a-header") {
		t.Fatalf("body not preserved verbatim: %q", bodies[0])
	}
}

// Defense in depth: even called directly with a malicious subject, the raw
// message builder must not emit a standalone Bcc:/Cc: header line. With the fix
// it returns an error and no bytes; the assertion guards against a regression
// that sanitizes by stripping the CRLF but still renders the smuggled line.
func TestSND_BuildRFC5322NoInjectedHeaderLine(t *testing.T) {
	for _, subj := range []string{
		"hello\r\nBcc: evil@attacker.test",
		"hello\r\nCc: evil@attacker.test",
		"hello\nBcc: evil@attacker.test",
	} {
		raw, err := buildRFC5322("bot@acme.test", ports.Message{
			To: []string{"human@acme.test"}, Subject: subj, Body: "x",
		}, "<mid@acme.test>")
		if err == nil {
			t.Fatalf("subject %q: expected an error, got a rendered message", subj)
		}
		for _, line := range strings.Split(string(raw), "\r\n") {
			if strings.HasPrefix(line, "Bcc:") || strings.HasPrefix(line, "Cc:") {
				t.Fatalf("subject %q rendered injected header line %q", subj, line)
			}
		}
	}
}

// The input boundary rejects injection attempts up front with validation_failed
// and persists nothing, rather than deferring detection to send time.
func TestSND_AcceptRejectsHeaderInjection(t *testing.T) {
	database := openDB(t)
	d := New(Options{DB: database, Transports: map[string]ports.SenderTransport{"email": &fakeTransport{}}})
	ctx := context.Background()
	if _, err := d.UpsertSender(ctx, env, map[string]any{
		"key": "mail", "type": "email", "spec": map[string]any{"from_email": "bot@acme.test"},
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	cases := []struct {
		name string
		req  SendRequest
	}{
		{"subject", SendRequest{SenderKey: "mail", To: []string{"h@acme.test"}, Subject: "hi\r\nBcc: evil@x", Body: "b"}},
		{"recipient", SendRequest{SenderKey: "mail", To: []string{"h@acme.test\r\nBcc: evil@x"}, Subject: "s", Body: "b"}},
		{"header_value", SendRequest{SenderKey: "mail", To: []string{"h@acme.test"}, Subject: "s", Body: "b", Headers: map[string]string{"X-T": "a\r\nBcc: evil@x"}}},
		{"header_name", SendRequest{SenderKey: "mail", To: []string{"h@acme.test"}, Subject: "s", Body: "b", Headers: map[string]string{"X-T\r\nBcc": "x"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := d.Accept(ctx, env, tc.req)
			pe, ok := err.(*ports.Error)
			if !ok || pe.Code != "validation_failed" {
				t.Fatalf("Accept(%s) err=%v want validation_failed", tc.name, err)
			}
		})
	}
	var n int
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM message`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 0 {
		t.Fatalf("rejected requests inserted %d message rows", n)
	}
}

// A CRLF in the sender's from_email is rejected at upsert, before it can become
// a From: header on every message the sender emits.
func TestSND_UpsertSenderRejectsInjectionFromEmail(t *testing.T) {
	database := openDB(t)
	d := New(Options{DB: database})
	ctx := context.Background()
	_, err := d.UpsertSender(ctx, env, map[string]any{
		"key": "bad", "type": "email",
		"spec": map[string]any{"from_email": "bot@acme.test\r\nBcc: evil@x"},
	})
	pe, ok := err.(*ports.Error)
	if !ok || pe.Code != "validation_failed" {
		t.Fatalf("err=%v want validation_failed", err)
	}
}

// A sender row written before validation existed (or by another writer) can
// still hold a malicious from_email; Accept re-checks it and refuses to persist
// the message (defense in depth, not just at the builder).
func TestSND_AcceptRejectsLegacyBadFromEmail(t *testing.T) {
	database := openDB(t)
	d := New(Options{DB: database, Transports: map[string]ports.SenderTransport{"email": &fakeTransport{}}})
	ctx := context.Background()
	up, err := d.UpsertSender(ctx, env, map[string]any{
		"key": "legacy", "type": "email", "spec": map[string]any{"from_email": "bot@acme.test"},
	})
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}
	// Bypass UpsertSender's check to simulate a legacy/corrupt row.
	if _, err := database.ExecContext(ctx, `UPDATE sender SET spec=? WHERE id=?`,
		`{"from_email":"bot@acme.test\r\nBcc: evil@x"}`, up["id"].(string)); err != nil {
		t.Fatalf("corrupt sender: %v", err)
	}
	_, err = d.Accept(ctx, env, SendRequest{
		SenderKey: "legacy", To: []string{"h@acme.test"}, Subject: "s", Body: "b", IdempotencyKey: "k1",
	})
	pe, ok := err.(*ports.Error)
	if !ok || pe.Code != "validation_failed" {
		t.Fatalf("err=%v want validation_failed", err)
	}
	var n int
	_ = database.QueryRowContext(ctx, `SELECT COUNT(*) FROM message`).Scan(&n)
	if n != 0 {
		t.Fatalf("rejected message persisted: %d rows", n)
	}
}

// #45: buildRFC5322 rejects every C0 control and DEL in header values (not just
// CR/LF), matching the Accept-time hasCtl check. The body stays exempt.
func TestSND_BuildRFC5322RejectsControlChars(t *testing.T) {
	base := func() ports.Message {
		return ports.Message{To: []string{"human@acme.test"}, Subject: "status", Body: "body"}
	}
	cases := []struct {
		name string
		mut  func(*ports.Message)
	}{
		{"header_nul", func(m *ports.Message) { m.Headers = map[string]string{"X-Tag": "a\x00b"} }},
		{"header_bel", func(m *ports.Message) { m.Headers = map[string]string{"X-Tag": "a\x07b"} }},
		{"header_del", func(m *ports.Message) { m.Headers = map[string]string{"X-Tag": "a\x7fb"} }},
		{"subject_del", func(m *ports.Message) { m.Subject = "a\x7fb" }},
		{"subject_tab", func(m *ports.Message) { m.Subject = "a\tb" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg := base()
			tc.mut(&msg)
			_, err := buildRFC5322("bot@acme.test", msg, "<id@acme.test>")
			var de *DeliverError
			if !errors.As(err, &de) || de.Code != "invalid_header" {
				t.Fatalf("%s: want invalid_header, got %v", tc.name, err)
			}
			if de.Retryable {
				t.Fatalf("%s: control char must be terminal", tc.name)
			}
		})
	}

	// Body control characters are exempt from header validation.
	msg := base()
	msg.Body = "line1\r\nline2\x00tail"
	raw, err := buildRFC5322("bot@acme.test", msg, "<id@acme.test>")
	if err != nil {
		t.Fatalf("body control chars must not fail header build: %v", err)
	}
	if !strings.Contains(string(raw), "\x00tail") {
		t.Fatal("body was not preserved verbatim")
	}
}
