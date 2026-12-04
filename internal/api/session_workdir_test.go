package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"acpprod/internal/ports"
)

type captureWorkdirSupervisor struct {
	ports.Supervisor
	workdir string
}

func (c *captureWorkdirSupervisor) Ensure(_ context.Context, spec ports.SessionSpec) (ports.SessionHandle, error) {
	c.workdir = spec.Workdir
	return ports.SessionHandle{SessionID: "sess_workdir", Status: "idle"}, nil
}

func TestCreateSessionDefaultsWorkdir(t *testing.T) {
	sup := &captureWorkdirSupervisor{}
	srv := httptest.NewServer(NewServer(Deps{
		Supervisor:    sup,
		Authenticator: staticAuth{tokens: map[string]ports.Principal{"tok": testPrincipal()}},
	}).Handler())
	defer srv.Close()
	req, err := http.NewRequest("POST", srv.URL+"/v1/sessions", strings.NewReader(`{"agent":"fake"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	if !filepath.IsAbs(sup.workdir) || sup.workdir == "" {
		t.Fatalf("default workdir=%q, want absolute non-empty", sup.workdir)
	}
}
