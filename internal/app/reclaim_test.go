package app_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"acpprod/internal/app"
	"acpprod/internal/ports"
)

// FR-S4 wiring: RuntimeConfig enables the supervisor janitor, which reclaims an
// idle session after the configured TTL and leaves it resumable.
func TestFR_S4_RuntimeIdleReclaim(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	rt, err := app.NewRuntime(ctx, app.RuntimeConfig{
		DBPath:          filepath.Join(t.TempDir(), "acp.db"),
		AgentKey:        "fake",
		AgentArgv:       helperArgv("resume=1"),
		IdleTTL:         80 * time.Millisecond,
		ReclaimInterval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	t.Cleanup(rt.Close)

	h, err := rt.Supervisor.Ensure(ctx, ports.SessionSpec{
		WorkspaceID:   "default",
		EnvironmentID: "dev",
		AgentKey:      "fake",
		Workdir:       t.TempDir(),
		Mode:          "managed",
	})
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	sid := h.SessionID
	acpBefore := ""
	if rec, ok := rt.Core.Store().Get(sid); ok {
		acpBefore = rec.AcpSessionID
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		rec, ok := rt.Core.Store().Get(sid)
		if ok && rec.Status == "suspended" {
			if rec.AcpSessionID != acpBefore || acpBefore == "" {
				t.Fatalf("reclaim lost acp_session_id: before=%q after=%q", acpBefore, rec.AcpSessionID)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("session %s was not reclaimed (status=%q)", sid, rec.Status)
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := rt.Supervisor.Resume(ctx, sid); err != nil {
		t.Fatalf("Resume after runtime reclaim: %v", err)
	}
	tid, err := rt.Supervisor.Prompt(ctx, sid, ports.TurnInput{Text: "after reclaim", Source: "api"})
	if err != nil {
		t.Fatalf("Prompt after reclaim: %v", err)
	}
	if err := rt.Core.AwaitIdle(ctx, sid); err != nil {
		t.Fatalf("AwaitIdle: %v", err)
	}
	if st, _ := rt.Queue.Status(string(tid)); st != "succeeded" {
		t.Fatalf("turn after reclaim status=%q want succeeded", st)
	}
}
