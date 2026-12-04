package supervisor_test

import (
	"context"
	"errors"
	"testing"

	"acpprod/internal/ports"
)

func configOptionValue(t *testing.T, res ports.ConfigOptionResult, configID string) any {
	t.Helper()
	for _, opt := range res.ConfigOptions {
		if opt["configId"] == configID {
			return opt["currentValue"]
		}
	}
	t.Fatalf("configOptions missing %q: %+v", configID, res.ConfigOptions)
	return nil
}

func requirePortsError(t *testing.T, err error, code string, status int) {
	t.Helper()
	var pe *ports.Error
	if !errors.As(err, &pe) {
		t.Fatalf("err=%v, want *ports.Error", err)
	}
	if pe.Code != code || pe.HTTPStatus != status {
		t.Fatalf("err=%s status=%d, want %s/%d", pe.Code, pe.HTTPStatus, code, status)
	}
}

// FR-S8: a supporting agent advertises configOptions, applies the option, and
// the session remains usable afterwards.
func TestSetConfigOptionSupported(t *testing.T) {
	ctx, _ := testCtx(t)
	h := newHarness(t, "resume=1", "config=1")
	sid := ensure(t, h, ctx)
	defer func() { _ = h.sup.Close(context.Background(), sid) }()

	res, err := h.sup.SetConfigOption(ctx, sid, "model", "fake-large")
	if err != nil {
		t.Fatalf("SetConfigOption: %v", err)
	}
	if got := configOptionValue(t, res, "model"); got != "fake-large" {
		t.Fatalf("model currentValue=%v, want fake-large", got)
	}
	runTurn(t, h, ctx, sid, "after config")
}

// FR-S8: an agent without the configOptions capability yields a structured 422
// and is not damaged by the rejected request.
func TestSetConfigOptionCapabilityMissing(t *testing.T) {
	ctx, _ := testCtx(t)
	h := newHarness(t, "resume=1") // no config=1
	sid := ensure(t, h, ctx)
	defer func() { _ = h.sup.Close(context.Background(), sid) }()

	_, err := h.sup.SetConfigOption(ctx, sid, "model", "fake-large")
	requirePortsError(t, err, "agent_capability_missing", 422)

	if rec := mustGet(t, h.store, sid); rec.Status == "failed" || rec.Closed {
		t.Fatalf("rejected capability changed session: status=%s closed=%v", rec.Status, rec.Closed)
	}
	runTurn(t, h, ctx, sid, "still usable")
}

// FR-S8: an unknown option is rejected by the agent as -32602, mapped to a
// structured 422, and the same session accepts both a supported option and a
// later turn.
func TestSetConfigOptionUnsupportedOptionKeepsSessionUsable(t *testing.T) {
	ctx, _ := testCtx(t)
	h := newHarness(t, "resume=1", "config=1")
	sid := ensure(t, h, ctx)
	defer func() { _ = h.sup.Close(context.Background(), sid) }()

	_, err := h.sup.SetConfigOption(ctx, sid, "no_such_option", "x")
	requirePortsError(t, err, "config_option_unsupported", 422)

	res, err := h.sup.SetConfigOption(ctx, sid, "thought_level", "high")
	if err != nil {
		t.Fatalf("supported option after rejection: %v", err)
	}
	if got := configOptionValue(t, res, "thought_level"); got != "high" {
		t.Fatalf("thought_level currentValue=%v, want high", got)
	}
	runTurn(t, h, ctx, sid, "usable after rejection")
}
