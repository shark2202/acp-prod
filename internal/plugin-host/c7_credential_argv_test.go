//go:build !windows

package pluginhost

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"acpprod/internal/ports"
)

const (
	c7TokenVar = "ACP_C7_PLUGIN_TOKEN"
	c7ProbeVar = "ACP_C7_PROBE_FILE"
	c7Secret   = "qa-c7-credential-4f1d8c2e"
)

// TestC7ArgvHelperProcess is the child used by the test below. It reports its
// own argv and the credential it received through the environment, then blocks
// until the parent kills it. It deliberately speaks no JSON-RPC: the assertion
// is about how the child was started, not about what it says afterwards.
func TestC7ArgvHelperProcess(t *testing.T) {
	probe := os.Getenv(c7ProbeVar)
	if probe == "" {
		return // ordinary test run, not the spawned child
	}
	rec := map[string]any{"argv": os.Args, "token": os.Getenv(c7TokenVar)}
	if f, err := os.Create(probe); err == nil {
		_ = json.NewEncoder(f).Encode(rec)
		_ = f.Close()
	}
	_, _ = io.Copy(io.Discard, os.Stdin) // wait for the parent to kill us
}

// TestC7_CredentialViaEnvNotArgv covers FR-C7 clause "凭据经 env/临时文件注入，
// 不进 argv".
//
// A leaked command line is readable by every local user through ps, so the
// promise is only worth anything if it is asserted at the process boundary: the
// child must actually receive the credential (otherwise the test proves
// nothing) and the credential must be absent from every argv element.
//
// The second half also pins the structural invariant that the host adds no
// arguments of its own: the child's argv length must equal the spec's entrypoint
// length.
func TestC7_CredentialViaEnvNotArgv(t *testing.T) {
	probe := filepath.Join(t.TempDir(), "probe.json")
	t.Setenv(c7ProbeVar, probe)
	t.Setenv(c7TokenVar, c7Secret)

	spec := ports.PluginSpec{
		Key:         "c7_argv",
		Kind:        "channel",
		Integration: "process",
		Version:     "1.0.0",
		Entrypoint:  []string{os.Args[0], "-test.run=^TestC7ArgvHelperProcess$"},
		Config: map[string]any{
			// The credential's variable name is allowlisted, exactly as a real
			// plugin manifest would declare it.
			"env_allow": []any{"PATH", "HOME", "TMPDIR", c7ProbeVar, c7TokenVar},
		},
	}

	p := newProcClient(spec, nil)
	if err := p.spawn(context.Background()); err != nil {
		t.Fatalf("spawn: %v", err)
	}
	defer func() {
		if p.cmd != nil && p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
	}()

	var rec struct {
		Argv  []string `json:"argv"`
		Token string   `json:"token"`
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		b, err := os.ReadFile(probe)
		if err == nil && json.Unmarshal(b, &rec) == nil && len(rec.Argv) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("child never wrote its probe file %s", probe)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Positive control. If the credential never reached the child, the negative
	// assertion below would pass for the wrong reason.
	if rec.Token != c7Secret {
		t.Fatalf("positive control failed: child did not receive the credential via env (got %q)", rec.Token)
	}

	// The assertion: no argument may carry the credential.
	for i, a := range rec.Argv {
		if strings.Contains(a, c7Secret) {
			t.Fatalf("credential leaked into argv[%d]=%q", i, a)
		}
	}

	// The host must not append arguments of its own; argv is the entrypoint.
	if len(rec.Argv) != len(spec.Entrypoint) {
		t.Fatalf("host altered argv: child saw %d args %q, entrypoint has %d %q",
			len(rec.Argv), rec.Argv, len(spec.Entrypoint), spec.Entrypoint)
	}
}
