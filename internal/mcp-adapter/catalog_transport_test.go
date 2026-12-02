package mcpadapter

import (
	"os"
	"testing"
)

// TestToolsFromSpecCarriesMethodAndPath pins the transport metadata: every
// generated tool must know its backing HTTP method and path template so a
// stdio/HTTP transport can bridge it without a second hand-written catalog.
func TestToolsFromSpecCarriesMethodAndPath(t *testing.T) {
	raw, err := os.ReadFile(openapiPath)
	if err != nil {
		t.Fatalf("read spec: %v", err)
	}
	tools, err := ToolsFromSpec(raw)
	if err != nil {
		t.Fatalf("ToolsFromSpec: %v", err)
	}
	if len(tools) != 24 {
		t.Fatalf("tools=%d want 24", len(tools))
	}
	var got *Tool
	for i := range tools {
		if tools[i].Method == "" || tools[i].Path == "" {
			t.Fatalf("tool %s has no backing method/path: %+v", tools[i].Name, tools[i])
		}
		if tools[i].Name == "acp_session_get" {
			got = &tools[i]
		}
	}
	if got == nil {
		t.Fatal("acp_session_get not generated")
	}
	if got.Method != "get" || got.Path != "/v1/sessions/{session_id}" {
		t.Fatalf("acp_session_get method=%q path=%q", got.Method, got.Path)
	}
}
