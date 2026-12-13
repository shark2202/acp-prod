package tui

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
)

// fakeRunner answers the four CLI calls the dashboard makes and records them.
type fakeRunner struct {
	calls [][]string
}

func (f *fakeRunner) Run(_ context.Context, args []string, _ io.Reader, stdout, _ io.Writer) (int, error) {
	f.calls = append(f.calls, append([]string(nil), args...))
	switch {
	case args[0] == "sessions":
		io.WriteString(stdout, `{"data":[{"id":"sess_1","status":"idle","agent_id":"fake"}]}`)
	case args[0] == "approvals":
		io.WriteString(stdout, `{"data":[{"id":"ap_1","status":"pending","kind":"permission","expires_at":"2026-12-13T00:05:00Z"},{"id":"ap_2","status":"approved","kind":"permission"}]}`)
	case args[0] == "escalations":
		io.WriteString(stdout, `{"data":[{"id":"esc_1","status":"open","reason":"blocker"}]}`)
	case args[0] == "turns":
		io.WriteString(stdout, `{"data":[{"id":"turn_1","status":"succeeded"},{"id":"turn_2","status":"succeeded"}]}`)
	default:
		return 2, nil
	}
	return 0, nil
}

func TestOnceRendersSessionsAndTurns(t *testing.T) {
	f := &fakeRunner{}
	var out bytes.Buffer
	if err := Run(context.Background(), f, strings.NewReader(""), &out, Options{Once: true}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := out.String()
	for _, want := range []string{"Sessions", "sess_1", "idle", "该会话的回合", "turn_1", "acp approvals decide"} {
		if !strings.Contains(got, want) {
			t.Fatalf("frame missing %q:\n%s", want, got)
		}
	}
	if len(f.calls) < 2 || strings.Join(f.calls[0], " ") != "sessions list --output json" {
		t.Fatalf("unexpected CLI calls: %v", f.calls)
	}
	if strings.Join(f.calls[1], " ") != "turns list --session sess_1 --output json" {
		t.Fatalf("turn fetch should target the selected session: %v", f.calls[1])
	}
}

func TestStatusFilterHidesSettledApprovals(t *testing.T) {
	f := &fakeRunner{}
	var out bytes.Buffer
	// Screen 2 = approvals; drive the key sequence "2" then quit is interactive,
	// so assert the filter through the fetch path directly.
	items, err := fetch(context.Background(), f, []string{"approvals", "list", "--output", "json"}, "pending")
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(items) != 1 || items[0]["id"] != "ap_1" {
		t.Fatalf("want only the pending approval, got %v", items)
	}
	_ = out
}

func TestFetchSurfacesExitCode(t *testing.T) {
	_, err := fetch(context.Background(), &fakeRunner{}, []string{"bogus"}, "")
	if err == nil {
		t.Fatal("expected an error for a failing CLI call")
	}
}
