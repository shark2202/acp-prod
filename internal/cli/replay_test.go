package cli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// messages replay posts to the documented replay endpoint with the original
// message id; a server error is surfaced as a non-zero exit, never a fake
// success.
func TestCLI_MessagesReplay(t *testing.T) {
	var mu sync.Mutex
	var method, path string
	status := http.StatusAccepted
	body := `{"message_id":"msg_new","status":"accepted","kind":"email","replayed_from":"msg_1"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		method, path = r.Method, r.URL.Path
		mu.Unlock()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	r := New(srv.URL, "tok")

	code, out, errOut := runCLI(r, "messages", "replay", "--id", "msg_1")
	if code != ExitOK {
		t.Fatalf("replay exit=%d stderr=%s", code, errOut)
	}
	mu.Lock()
	gotMethod, gotPath := method, path
	mu.Unlock()
	if gotMethod != http.MethodPost || gotPath != "/v1/messages/msg_1/replay" {
		t.Fatalf("got %s %s want POST /v1/messages/msg_1/replay", gotMethod, gotPath)
	}
	if !strings.Contains(out, `"replayed_from":"msg_1"`) {
		t.Fatalf("replay output=%q", out)
	}

	status = http.StatusNotFound
	body = `{"code":"not_found"}`
	if code, _, _ := runCLI(r, "messages", "replay", "--id", "msg_missing"); code != ExitNotFound {
		t.Fatalf("replay missing exit=%d want %d", code, ExitNotFound)
	}
}
