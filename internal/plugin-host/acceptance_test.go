package pluginhost

import (
	"context"
	"testing"

	"acpprod/internal/ports"
)

// a1Implemented is true now that PluginHost has real behavior.
const a1Implemented = true

// TestAcceptance_PL2 asserts manifest + min_runtime_version validation rejects
// installation when unsatisfied (详细设计 PL2).
func TestAcceptance_PL2(t *testing.T) {
	if !a1Implemented {
		t.Skip("A0-6 deferred: PL2")
	}
	h := New(Options{RuntimeVersion: "1.0.0", Env: testEnv})
	ctx := context.Background()

	// Runtime 1.0.0 cannot satisfy min_runtime_version 2.0.0.
	_, err := h.Install(ctx, ports.PluginSpec{
		Key: "p", Kind: "channel", Integration: "builtin",
		Config: map[string]any{"min_runtime_version": "2.0.0"},
	})
	if pe, ok := err.(*ports.Error); !ok || pe.Code != "version_mismatch" {
		t.Fatalf("PL2: expected version_mismatch, got %v", err)
	}

	// A manifest without key/kind is rejected.
	_, err = h.Install(ctx, ports.PluginSpec{Kind: "channel", Integration: "builtin"})
	if pe, ok := err.(*ports.Error); !ok || pe.Code != "plugin_invalid" {
		t.Fatalf("PL2: expected plugin_invalid, got %v", err)
	}

	// Satisfied min_runtime_version passes validation (then fails later only
	// because no builtin module is registered, not on version grounds).
	_, err = h.Install(ctx, ports.PluginSpec{
		Key: "q", Kind: "channel", Integration: "builtin",
		Config: map[string]any{"min_runtime_version": "1.0.0"},
	})
	if pe, ok := err.(*ports.Error); ok && pe.Code == "version_mismatch" {
		t.Fatalf("PL2: satisfied version wrongly rejected: %v", err)
	}
}
