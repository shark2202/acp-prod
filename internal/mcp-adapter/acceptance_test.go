package mcpadapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"acpprod/internal/ports"
)

const (
	catalogPath = "../../contracts/mcp-tool-catalog.md"
	openapiPath = "../../contracts/openapi.yaml"
)

func loadFixtures(t *testing.T) (catalog, spec []byte) {
	t.Helper()
	catalog, err := os.ReadFile(catalogPath)
	if err != nil {
		t.Fatalf("read catalog: %v", err)
	}
	spec, err = os.ReadFile(openapiPath)
	if err != nil {
		t.Fatalf("read openapi: %v", err)
	}
	return catalog, spec
}

// toolsAndSpec returns the OpenAPI-generated tool set (the single generation
// source) and the raw spec both derived from the same document.
func toolsAndSpec(t *testing.T) ([]Tool, []byte) {
	t.Helper()
	_, spec := loadFixtures(t)
	tools, err := ToolsFromSpec(spec)
	if err != nil {
		t.Fatalf("ToolsFromSpec over real openapi.yaml: %v", err)
	}
	return tools, spec
}

func newAdapter(t *testing.T, opt Options) *Adapter {
	t.Helper()
	tools, _ := toolsAndSpec(t)
	return New(tools, opt)
}

func generate(t *testing.T, spec []byte) []ports.ToolDescriptor {
	t.Helper()
	descs, err := New(nil, Options{}).Generate(context.Background(), ports.ToolSpec{Source: "openapi", Raw: spec})
	if err != nil {
		t.Fatalf("Generate over spec: %v", err)
	}
	return descs
}

func principal(scopes ...string) ports.Principal {
	return ports.Principal{Kind: "agent", Scopes: scopes, SessionID: "sess-1"}
}

func codeOf(t *testing.T, err error) string {
	t.Helper()
	var pe *ports.Error
	if !errors.As(err, &pe) {
		t.Fatalf("want *ports.Error, got %T: %v", err, err)
	}
	return pe.Code
}

// MCP2：以 openapi.yaml 的 x-acp-* operation 为唯一生成源；生成集必须与
// mcp-tool-catalog.md §2.1–2.6 恰好对上（missing/extra 皆空即 FR-MCP2 成立）。
func TestAcceptance_MCP2_CatalogOpenAPIReconcile(t *testing.T) {
	catalog, spec := loadFixtures(t)
	described := ParseCatalog(catalog)
	if len(described) == 0 {
		t.Fatal("ParseCatalog returned no tools; catalog table parsing is broken")
	}
	tools, _ := toolsAndSpec(t)
	for _, tl := range tools {
		if tl.Operation == "" {
			t.Fatalf("generated tool %q has no backing operation (must be rejected)", tl.Name)
		}
	}
	descs := generate(t, spec)
	if len(descs) != len(described) {
		t.Fatalf("descriptor count %d != catalog tool count %d (catalog=%v)", len(descs), len(described), names(described))
	}
	rep := Reconcile(catalog, descs)
	if len(rep.Missing) != 0 || len(rep.Extra) != 0 {
		t.Fatalf("catalog/openapi mismatch: missing=%v extra=%v", rep.Missing, rep.Extra)
	}
	for _, d := range descs {
		if !strings.HasPrefix(d.Name, "acp_") {
			t.Errorf("tool %q lacks acp_ prefix", d.Name)
		}
		if d.RequiredScope == "" {
			t.Errorf("tool %q has empty required scope", d.Name)
		}
		if d.Risk == "" {
			t.Errorf("tool %q has empty risk", d.Name)
		}
	}
}

// MCP2 drift(missing)：从真实 spec 拷贝中移除某个 operation 的 x-acp-tool，
// 该工具就不再被生成；对账必须把它报为 catalog-only（Missing），而不是静默吞掉。
func TestMCP2_DriftMissingWhenOperationDropped(t *testing.T) {
	catalog, spec := loadFixtures(t)
	const drop = "      x-acp-tool: acp_trigger_delete\n"
	mutated := strings.Replace(string(spec), drop, "", 1)
	if mutated == string(spec) {
		t.Fatal("fixture mutation did not apply (anchor not found)")
	}
	rep := Reconcile(catalog, generate(t, []byte(mutated)))
	if !contains(rep.Missing, "acp_trigger_delete") {
		t.Fatalf("expected acp_trigger_delete in Missing, got missing=%v extra=%v", rep.Missing, rep.Extra)
	}
	if len(rep.Extra) != 0 {
		t.Fatalf("unexpected Extra: %v", rep.Extra)
	}
}

// MCP2 drift(extra)：向真实 spec 拷贝中追加一个仅在 OpenAPI 出现的 x-acp 工具，
// 对账必须把它报为 openapi-only（Extra），证明对账反映真实跨源差异。
func TestMCP2_DriftExtraWhenOpenAPIOnlyToolAdded(t *testing.T) {
	catalog, spec := loadFixtures(t)
	const add = `
  /v1/extra_probe:
    get:
      operationId: extraProbe
      x-acp-tool: acp_extra_probe
      x-acp-scope: self
      x-acp-risk: read
      responses:
        '200':
          description: probe
`
	mutated := append(append([]byte{}, spec...), []byte(add)...)
	rep := Reconcile(catalog, generate(t, mutated))
	if !contains(rep.Extra, "acp_extra_probe") {
		t.Fatalf("expected acp_extra_probe in Extra, got missing=%v extra=%v", rep.Missing, rep.Extra)
	}
	if len(rep.Missing) != 0 {
		t.Fatalf("unexpected Missing: %v", rep.Missing)
	}
}

// MCP2 负向：x-acp 元数据不全（缺 scope/risk）或工具重名必须 fail-closed，
// 绝不生成半成品工具。
func TestMCP2_IncompleteOrDuplicateMetadataFailsClosed(t *testing.T) {
	incomplete := []byte("operationId: badOp\n      x-acp-tool: acp_bad\n")
	if _, err := ToolsFromSpec(incomplete); err == nil {
		t.Fatal("ToolsFromSpec accepted a tool with no scope/risk")
	} else if got := codeOf(t, err); got != "mcp_catalog_mismatch" {
		t.Fatalf("incomplete metadata code = %q, want mcp_catalog_mismatch", got)
	}

	dup := []byte("operationId: a\nx-acp-tool: acp_dup\nx-acp-scope: self\nx-acp-risk: read\n" +
		"operationId: b\nx-acp-tool: acp_dup\nx-acp-scope: self\nx-acp-risk: read\n")
	if _, err := ToolsFromSpec(dup); err == nil {
		t.Fatal("ToolsFromSpec accepted a duplicate tool name")
	} else if got := codeOf(t, err); got != "mcp_catalog_mismatch" {
		t.Fatalf("duplicate tool code = %q, want mcp_catalog_mismatch", got)
	}
}

// MCP2 fail-closed: an empty/missing OpenAPI document is a misconfiguration, not
// "zero tools". Generate must error instead of returning a silent empty set (the
// verifier probe generated with Raw:nil and got descriptors with nil error).
func TestMCP2_EmptySpecFailsClosed(t *testing.T) {
	_, err := New(nil, Options{}).Generate(context.Background(), ports.ToolSpec{Source: "openapi"})
	if err == nil {
		t.Fatal("Generate accepted an empty OpenAPI document")
	}
	if got := codeOf(t, err); got != "mcp_catalog_mismatch" {
		t.Fatalf("empty spec code = %q, want mcp_catalog_mismatch", got)
	}
}

// MCP3：工具可见性严格随 mcp:self / operator / admin scope。
func TestAcceptance_MCP3_VisibilityStrictlyByScope(t *testing.T) {
	a := newAdapter(t, Options{})
	self := a.Visible(principal("mcp:self"))
	op := a.Visible(principal("mcp:operator"))
	admin := a.Visible(principal("mcp:admin"))

	if !contains(op, "acp_message_send") {
		t.Fatal("operator must see acp_message_send")
	}
	if contains(self, "acp_message_send") {
		t.Fatal("self must NOT see operator tool acp_message_send")
	}
	if !contains(self, "acp_session_complete") {
		t.Fatal("self must see acp_session_complete")
	}
	// 单调性：self ⊆ operator ⊆ admin。
	assertSubset(t, "self", self, "operator", op)
	assertSubset(t, "operator", op, "admin", admin)
	if len(self) >= len(op) || len(op) > len(admin) {
		t.Fatalf("scope monotonicity broken: self=%d operator=%d admin=%d", len(self), len(op), len(admin))
	}

	// Invoke 层面同样按 scope 拒绝。
	if _, err := a.Invoke(context.Background(), principal("mcp:self"), "acp_message_send", nil); codeOf(t, err) != "insufficient_scope" {
		t.Fatalf("self invoking operator tool: want insufficient_scope, got %v", err)
	}
}

func contains(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

func names(tools []Tool) []string {
	out := make([]string, len(tools))
	for i, t := range tools {
		out[i] = t.Name
	}
	return out
}

func assertSubset(t *testing.T, smallName string, small []string, bigName string, big []string) {
	t.Helper()
	set := map[string]bool{}
	for _, b := range big {
		set[b] = true
	}
	for _, s := range small {
		if !set[s] {
			t.Fatalf("%s tool %q not visible to %s", smallName, s, bigName)
		}
	}
}

// MCP5：不暴露「明确不提供」清单中的工具；即使 admin 调用也 forbidden。
func TestAcceptance_MCP5_ForbiddenToolsNotExposed(t *testing.T) {
	tools, spec := toolsAndSpec(t)
	a := New(tools, Options{
		Handler: func(context.Context, ports.Principal, string, map[string]any) (any, error) {
			return map[string]any{"ok": true}, nil
		},
	})
	descs := generate(t, spec)
	forbidden := []string{"acp_approval_decide", "acp_escalation_reply"}
	for _, d := range descs {
		for _, f := range forbidden {
			if d.Name == f {
				t.Fatalf("forbidden tool %q was exposed as a descriptor", f)
			}
		}
	}
	for _, f := range forbidden {
		if _, err := a.Invoke(context.Background(), principal("mcp:admin"), f, nil); codeOf(t, err) != "forbidden" {
			t.Fatalf("admin calling forbidden %q: want forbidden, got %v", f, err)
		}
	}
	// 未知工具与禁止工具对外不可区分（都 forbidden，不泄露存在性）。
	if _, err := a.Invoke(context.Background(), principal("mcp:admin"), "acp_does_not_exist", nil); codeOf(t, err) != "forbidden" {
		t.Fatalf("unknown tool: want forbidden, got %v", err)
	}
}

// MCP6 + A4：结果有界、脱敏；超限置 truncated；内部错误不外泄；无审批 decide 工具。
func TestAcceptance_MCP6_BoundedRedactedSanitized(t *testing.T) {
	tools, spec := toolsAndSpec(t)
	big := strings.Repeat("x", 2048)
	a := New(tools, Options{
		MaxResultBytes: 256,
		Handler: func(_ context.Context, _ ports.Principal, tool string, _ map[string]any) (any, error) {
			switch tool {
			case "acp_session_list":
				return map[string]any{
					"api_key": "sk_live_should_not_leak",
					"nested":  map[string]any{"authorization": "Bearer abc123"},
					"blob":    big,
					"keep":    "visible",
				}, nil
			case "acp_trigger_list":
				return nil, &ports.Error{Code: "quota_exceeded", HTTPStatus: 429, Message: "quota"}
			case "acp_events_tail":
				return nil, fmt.Errorf("secret db dsn user=root password=hunter2")
			default:
				return map[string]any{}, nil
			}
		},
	})
	op := principal("mcp:admin")
	ctx := context.Background()

	// 脱敏 + 截断。
	res, err := a.Invoke(ctx, op, "acp_session_list", nil)
	if err != nil {
		t.Fatalf("invoke session_list: %v", err)
	}
	if bytesContains(res.Content, "sk_live_should_not_leak") || bytesContains(res.Content, "Bearer abc123") {
		t.Fatalf("secret leaked in result: %s", res.Content)
	}
	if !bytesContains(res.Content, "[REDACTED]") {
		t.Fatalf("expected redaction marker, got: %s", res.Content)
	}
	var env map[string]any
	if err := json.Unmarshal(res.Content, &env); err != nil {
		t.Fatalf("truncation envelope is not JSON: %v (%s)", err, res.Content)
	}
	if env["truncated"] != true {
		t.Fatalf("expected truncated=true, got: %s", res.Content)
	}

	// 已映射错误码透传，IsError 置位。
	res, err = a.Invoke(ctx, op, "acp_trigger_list", nil)
	if err != nil {
		t.Fatalf("invoke trigger_list returned transport error: %v", err)
	}
	if !res.IsError || !bytesContains(res.Content, "quota_exceeded") {
		t.Fatalf("want IsError quota_exceeded, got IsError=%v content=%s", res.IsError, res.Content)
	}

	// 内部错误脱敏：不含原始文本，只有 internal_error。
	res, err = a.Invoke(ctx, op, "acp_events_tail", nil)
	if err != nil {
		t.Fatalf("invoke events_tail returned transport error: %v", err)
	}
	if !res.IsError || !bytesContains(res.Content, "internal_error") {
		t.Fatalf("want internal_error, got IsError=%v content=%s", res.IsError, res.Content)
	}
	if bytesContains(res.Content, "hunter2") || bytesContains(res.Content, "password") {
		t.Fatalf("internal error detail leaked: %s", res.Content)
	}

	// 入参非对象 → validation_failed，且不调用 handler（无可观察副作用）。
	if _, err := a.Invoke(ctx, op, "acp_session_list", []byte{1, 2, 3}); codeOf(t, err) != "validation_failed" {
		t.Fatalf("non-object args: want validation_failed, got %v", err)
	}

	// A4：工具集中不存在任何审批决定类工具。
	if contains(a.Visible(principal("mcp:admin")), "acp_approval_decide") {
		t.Fatal("acp_approval_decide must never be visible")
	}
	for _, d := range generate(t, spec) {
		if strings.Contains(d.Name, "decide") {
			t.Fatalf("approval-decide-like tool exposed: %s", d.Name)
		}
	}
}

func bytesContains(b []byte, sub string) bool { return strings.Contains(string(b), sub) }
