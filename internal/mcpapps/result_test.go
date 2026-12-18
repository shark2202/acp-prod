package mcpapps

import (
	"strings"
	"testing"

	"acpprod/internal/genui"
)

func incidentResult(sig string) genui.Result {
	return genui.Result{
		CallID:        "call_1",
		ResultVersion: 2,
		Structured: map[string]any{
			"title":  "Incident metrics",
			"unit":   "次",
			"items":  []any{map[string]any{"label": "errors", "value": float64(7)}},
			"script": "<script>alert(1)</script>",
		},
		AppRef: &genui.AppRef{
			AppID: IncidentAppID, Version: IncidentAppVersion,
			ResourceURI: "ui://incident/app.html", MimeType: "text/html;profile=mcp-app", Signature: sig,
		},
	}
}

func TestResolveL3RegisteredAdapter(t *testing.T) {
	v := Resolve(incidentResult(ExpectedIncidentSignature()), NewRegistry(), genui.Caps{Interactive: true, TrustedBridge: true})
	if v.Level != "L3" || v.Mode != "adapter" {
		t.Fatalf("want L3 adapter view, got %+v", v)
	}
	found := false
	for _, c := range v.Components {
		if c.Kind == "metric" && c.Label == "errors" && c.Value == "7" && c.Unit == "次" {
			found = true
		}
	}
	if !found {
		t.Fatalf("adapter must preserve values and units: %+v", v.Components)
	}
	if strings.Contains(v.Text+v.Message, "<script>") {
		t.Fatal("adapter must not execute or pass through app scripts")
	}
	for _, c := range v.Components {
		for _, ln := range c.Lines {
			if strings.Contains(ln, "script") {
				t.Fatalf("adapter leaked non-whitelisted field: %q", ln)
			}
		}
	}
}

func TestResolveUnknownVersionOrBadSignatureFallsBackToL1(t *testing.T) {
	reg := NewRegistry()
	unknown := incidentResult(ExpectedIncidentSignature())
	unknown.AppRef.Version = "99"
	v := Resolve(unknown, reg, genui.Caps{TrustedBridge: true})
	if v.Level != "L1" || v.Mode != "structured" {
		t.Fatalf("unknown version must fall back to L1 structured, got %+v", v)
	}
	bad := incidentResult("deadbeef")
	v = Resolve(bad, reg, genui.Caps{TrustedBridge: true})
	if v.Level != "L1" || v.Mode != "structured" {
		t.Fatalf("bad signature must fall back to L1 structured, got %+v", v)
	}
}

func TestResolveL1Fallbacks(t *testing.T) {
	reg := NewRegistry()
	text := Resolve(genui.Result{CallID: "c", ResultVersion: 1, SafeText: "summary only"}, reg, genui.Caps{})
	if text.Level != "L1" || text.Mode != "text" || text.Text != "summary only" {
		t.Fatalf("want L1 text, got %+v", text)
	}
	appOnly := Resolve(genui.Result{CallID: "c", ResultVersion: 1, AppRef: &genui.AppRef{AppID: "x.y", Version: "1"}}, reg, genui.Caps{})
	if appOnly.Mode != "unavailable" || !strings.Contains(appOnly.Message, "无法显示") || appOnly.HandoffAvailable {
		t.Fatalf("app-only without bridge must be unavailable L1: %+v", appOnly)
	}
	appWithBridge := Resolve(genui.Result{CallID: "c", ResultVersion: 1, AppRef: &genui.AppRef{AppID: "x.y", Version: "1"}}, reg, genui.Caps{TrustedBridge: true})
	if !appWithBridge.HandoffAvailable || appWithBridge.HandoffHint["host"] != "webui" {
		t.Fatalf("explicit bridge must offer handoff hint: %+v", appWithBridge)
	}
	empty := Resolve(genui.Result{CallID: "c", ResultVersion: 1}, reg, genui.Caps{})
	if empty.Mode != "unavailable" {
		t.Fatalf("empty result must be explicit: %+v", empty)
	}
}
