package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// TestCLI_AgentsCatalog: `agents catalog` is a read of GET /v1/agent-catalog
// and prints the returned catalog JSON (docs/04 §2.1).
func TestCLI_AgentsCatalog(t *testing.T) {
	const body = `{"data":[{"adapter":"claude-code","available":true},{"adapter":"custom","available":false}],"count":2}`

	var mu sync.Mutex
	var method, path, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		method, path, auth = r.Method, r.URL.Path, r.Header.Get("Authorization")
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	code, out, errOut := runCLI(New(srv.URL, "tok"), "agents", "catalog")
	if code != ExitOK {
		t.Fatalf("exit=%d stderr=%s", code, errOut)
	}

	mu.Lock()
	gotMethod, gotPath, gotAuth := method, path, auth
	mu.Unlock()
	if gotMethod != http.MethodGet {
		t.Fatalf("method=%q want GET", gotMethod)
	}
	if gotPath != "/v1/agent-catalog" {
		t.Fatalf("path=%q want /v1/agent-catalog", gotPath)
	}
	if gotAuth != "Bearer tok" {
		t.Fatalf("authorization=%q want Bearer tok", gotAuth)
	}

	var got struct {
		Data []struct {
			Adapter   string `json:"adapter"`
			Available bool   `json:"available"`
		} `json:"data"`
		Count int `json:"count"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("stdout is not the catalog JSON: %v (%q)", err, out)
	}
	if got.Count != 2 || len(got.Data) != 2 {
		t.Fatalf("catalog output=%q", out)
	}
	if got.Data[0].Adapter != "claude-code" || !got.Data[0].Available {
		t.Fatalf("first catalog entry=%+v", got.Data[0])
	}
}
