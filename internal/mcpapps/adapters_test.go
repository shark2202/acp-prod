package mcpapps

import (
	"os"
	"path/filepath"
	"testing"

	"acpprod/internal/genui"
)

func writeAdapterFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "adapters.json")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadAdaptersFromConfigWithoutRecompile(t *testing.T) {
	path := writeAdapterFile(t, `{"adapters":[
	  {"app_id":"thirdparty.widgets","version":"3","schema":"widgets-v1","kind":"metrics","title_field":"name","unit_field":"u","items_field":"rows","label_field":"k","value_field":"v"},
	  {"app_id":"thirdparty.kv","version":"1","schema":"kv-v1","kind":"keyvalue","text_field":"note"},
	  {"app_id":"thirdparty.list","version":"1","schema":"list-v1","kind":"list","items_field":"entries","label_field":"name"}
	]}`)
	reg, warnings := LoadAdapters([]string{path})
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	sig := SignatureOf("thirdparty.widgets", "3", "widgets-v1")
	res := genui.Result{
		CallID: "call_w", ResultVersion: 1,
		Structured: map[string]any{
			"name": "Widgets", "u": "件",
			"rows": []any{map[string]any{"k": "open", "v": float64(4)}},
		},
		AppRef: &genui.AppRef{AppID: "thirdparty.widgets", Version: "3", Signature: sig},
	}
	v := Resolve(res, reg, genui.Caps{TrustedBridge: true})
	if v.Level != "L3" || v.Mode != "adapter" {
		t.Fatalf("configured adapter must resolve at L3: %+v", v)
	}
	found := false
	for _, c := range v.Components {
		if c.Kind == "metric" && c.Label == "open" && c.Value == "4" && c.Unit == "件" {
			found = true
		}
	}
	if !found {
		t.Fatalf("configured field mapping not applied: %+v", v.Components)
	}

	kvSig := SignatureOf("thirdparty.kv", "1", "kv-v1")
	kv := Resolve(genui.Result{CallID: "c", ResultVersion: 1,
		Structured: map[string]any{"note": "hello", "count": float64(2)},
		AppRef:     &genui.AppRef{AppID: "thirdparty.kv", Version: "1", Signature: kvSig}}, reg, genui.Caps{})
	if kv.Level != "L3" || len(kv.Components) == 0 {
		t.Fatalf("keyvalue adapter must resolve: %+v", kv)
	}
	listSig := SignatureOf("thirdparty.list", "1", "list-v1")
	lv := Resolve(genui.Result{CallID: "c", ResultVersion: 1,
		Structured: map[string]any{"entries": []any{map[string]any{"name": "a"}, map[string]any{"name": "b"}}},
		AppRef:     &genui.AppRef{AppID: "thirdparty.list", Version: "1", Signature: listSig}}, reg, genui.Caps{})
	if lv.Level != "L3" || lv.Components[0].Kind != "list" || len(lv.Components[0].Lines) != 2 {
		t.Fatalf("list adapter must resolve: %+v", lv)
	}
	// Unknown version and bad signature still fall back to L1.
	badVer := res
	badVer.AppRef = &genui.AppRef{AppID: "thirdparty.widgets", Version: "4", Signature: sig}
	if got := Resolve(badVer, reg, genui.Caps{}); got.Level != "L1" || got.Mode != "structured" {
		t.Fatalf("unknown version must fall back to L1: %+v", got)
	}
	badSig := res
	badSig.AppRef = &genui.AppRef{AppID: "thirdparty.widgets", Version: "3", Signature: "deadbeef"}
	if got := Resolve(badSig, reg, genui.Caps{}); got.Level != "L1" {
		t.Fatalf("bad signature must fall back to L1: %+v", got)
	}
}

func TestLoadAdaptersReportsInvalidConfigAndKeepsGoing(t *testing.T) {
	path := writeAdapterFile(t, `{"adapters":[
	  {"app_id":"x","version":"1","signature":"nothex","kind":"metrics"},
	  {"app_id":"y","version":"1","schema":"s","kind":"unknown-kind"},
	  {"app_id":"z","version":"1","schema":"s","kind":"metrics"}
	]}`)
	reg, warnings := LoadAdapters([]string{path, filepath.Join(t.TempDir(), "missing.json")})
	if len(warnings) != 3 {
		t.Fatalf("want 3 warnings (bad sig, bad kind, missing file), got %v", warnings)
	}
	sig := SignatureOf("z", "1", "s")
	v := Resolve(genui.Result{CallID: "c", ResultVersion: 1,
		Structured: map[string]any{"title": "z", "items": []any{map[string]any{"label": "n", "value": float64(1)}}},
		AppRef:     &genui.AppRef{AppID: "z", Version: "1", Signature: sig}}, reg, genui.Caps{})
	if v.Level != "L3" {
		t.Fatalf("valid entry after invalid ones must still register: %+v", v)
	}
}

func TestAdaptersFromEnv(t *testing.T) {
	path := writeAdapterFile(t, `{"adapters":[{"app_id":"env.app","version":"1","schema":"s","kind":"list"}]}`)
	t.Setenv("ACP_PROD_GENUI_ADAPTERS", path)
	reg, warnings := AdaptersFromEnv()
	if len(warnings) != 0 {
		t.Fatalf("warnings: %v", warnings)
	}
	sig := SignatureOf("env.app", "1", "s")
	v := Resolve(genui.Result{CallID: "c", ResultVersion: 1,
		Structured: map[string]any{"items": []any{map[string]any{"label": "row"}}},
		AppRef:     &genui.AppRef{AppID: "env.app", Version: "1", Signature: sig}}, reg, genui.Caps{})
	if v.Level != "L3" {
		t.Fatalf("env adapter not loaded: %+v", v)
	}
	t.Setenv("ACP_PROD_GENUI_ADAPTERS", "")
	if _, w := AdaptersFromEnv(); len(w) != 0 {
		t.Fatalf("empty env must not warn: %v", w)
	}
}
