package supervisor_test

import (
	"context"
	"os"
	"testing"
	"time"

	agent "acpprod/internal/agent-adapter"
	"acpprod/internal/ports"
	"acpprod/internal/supervisor"
	turn "acpprod/internal/turn-queue"
)

// newPolicySupervisor builds a real supervisor (fake agent subprocess) whose
// default permission policy is the only setting under test.
func newPolicySupervisor(t *testing.T, defaultPolicy string) (*supervisor.Supervisor, *supervisor.Store) {
	t.Helper()
	store := supervisor.NewStore()
	q := turn.New(turn.Options{Gate: store, RetryAfter: 100 * time.Millisecond})
	argv := []string{os.Args[0], "-test.run=^TestHelperProcess$", "--", helperArg}
	opts := supervisor.Options{
		DefaultPermissionPolicy: defaultPolicy,
		AgentSpec: func(spec ports.SessionSpec) ports.AgentSpec {
			return ports.AgentSpec{Adapter: "fake", Argv: argv, CWD: spec.Workdir, AccessMode: spec.Mode}
		},
		TurnTimeout: 10 * time.Second,
		CancelGrace: 200 * time.Millisecond,
		OpTimeout:   10 * time.Second,
		LeaseTTL:    time.Minute,
	}
	sup := supervisor.New(agent.NewAdapter("fake", nil), q, store, opts)
	t.Cleanup(sup.Shutdown)
	return sup, store
}

// TestEnsureFillsEmptyPermissionPolicy pins FR-ENV5's supervisor half: a spec
// without a policy inherits the supervisor default, an explicit spec value
// wins, and a zero Options (no default configured) keeps the documented
// approve-reads behavior.
func TestEnsureFillsEmptyPermissionPolicy(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	t.Run("zero options default to approve-reads", func(t *testing.T) {
		sup, store := newPolicySupervisor(t, "")
		h, err := sup.Ensure(ctx, ports.SessionSpec{
			AgentKey: "fake", Workdir: t.TempDir(), Mode: "managed",
		})
		if err != nil {
			t.Fatalf("Ensure: %v", err)
		}
		if got := mustGet(t, store, h.SessionID).PermissionPolicy; got != "approve-reads" {
			t.Fatalf("empty spec policy=%q want approve-reads (zero-value default)", got)
		}
	})

	t.Run("production default fills an empty spec", func(t *testing.T) {
		sup, store := newPolicySupervisor(t, "deny-all")
		h, err := sup.Ensure(ctx, ports.SessionSpec{
			AgentKey: "fake", Workdir: t.TempDir(), Mode: "managed",
		})
		if err != nil {
			t.Fatalf("Ensure: %v", err)
		}
		if got := mustGet(t, store, h.SessionID).PermissionPolicy; got != "deny-all" {
			t.Fatalf("empty spec policy=%q want deny-all (supervisor default)", got)
		}
	})

	t.Run("explicit spec policy wins", func(t *testing.T) {
		sup, store := newPolicySupervisor(t, "deny-all")
		h, err := sup.Ensure(ctx, ports.SessionSpec{
			AgentKey: "fake", Workdir: t.TempDir(), Mode: "managed",
			PermissionPolicy: "approve-all",
		})
		if err != nil {
			t.Fatalf("Ensure: %v", err)
		}
		if got := mustGet(t, store, h.SessionID).PermissionPolicy; got != "approve-all" {
			t.Fatalf("explicit spec policy=%q want approve-all (must not be overwritten)", got)
		}
	})
}
