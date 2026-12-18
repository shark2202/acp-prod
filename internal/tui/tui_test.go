package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"acpprod/internal/genui"
	"acpprod/internal/mcpapps"
)

type wbRunner struct {
	calls     [][]string
	snapshots map[string]map[string]any
	workbench map[string]any
}

func (f *wbRunner) Run(_ context.Context, args []string, _ io.Reader, stdout, _ io.Writer) (int, error) {
	f.calls = append(f.calls, append([]string(nil), args...))
	switch {
	case len(args) >= 2 && args[0] == "genui" && args[1] == "templates":
		raw, _ := json.Marshal(map[string]any{"templates": genui.Templates()})
		_, _ = stdout.Write(raw)
		return 0, nil
	case len(args) >= 2 && args[0] == "genui" && args[1] == "workbench":
		raw, _ := json.Marshal(f.workbench)
		_, _ = stdout.Write(raw)
		return 0, nil
	case len(args) >= 2 && args[0] == "genui" && args[1] == "query":
		q := ""
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "--query" {
				q = args[i+1]
			}
		}
		snap := f.snapshots[q]
		if snap == nil {
			snap = map[string]any{"structured": map[string]any{"items": []any{}, "count": 0}}
		}
		raw, _ := json.Marshal(snap)
		_, _ = stdout.Write(raw)
		return 0, nil
	}
	return 2, nil
}

func (f *wbRunner) count(prefix ...string) int {
	n := 0
	for _, c := range f.calls {
		if len(c) >= len(prefix) {
			ok := true
			for i, p := range prefix {
				if c[i] != p {
					ok = false
				}
			}
			if ok {
				n++
			}
		}
	}
	return n
}

func defaultSnapshots() map[string]map[string]any {
	return map[string]map[string]any{
		"approvals.pendingCount": {"structured": map[string]any{"value": float64(1), "unit": "条"}},
		"approvals.pending": {"structured": map[string]any{"items": []any{
			map[string]any{"id": "apr_1", "session_id": "sess_1", "kind": "permission", "status": "pending", "version": float64(0), "expires_at": "2026-12-19T00:00:00Z"},
		}, "count": float64(1)}},
		"escalations.open": {"structured": map[string]any{"items": []any{
			map[string]any{"id": "esc_1", "session_id": "sess_1", "kind": "blocker", "status": "open", "reason": "blocker"},
		}, "count": float64(1)}},
		"escalations.openCount": {"structured": map[string]any{"value": float64(1), "unit": "条"}},
		"turns.failed": {"structured": map[string]any{"items": []any{
			map[string]any{"id": "turn_bad", "session_id": "sess_1", "status": "failed", "error": "boom"},
		}, "count": float64(1)}},
		"turns.failedCount": {"structured": map[string]any{"value": float64(1), "unit": "条"}},
		"sessions.page": {"structured": map[string]any{"items": []any{
			map[string]any{"id": "sess_1", "status": "idle", "agent_id": "fake", "name": "one"},
		}, "count": float64(1)}},
		"turns.recent": {"structured": map[string]any{"items": []any{
			map[string]any{"id": "turn_1", "session_id": "sess_1", "status": "succeeded"},
		}, "count": float64(1)}},
	}
}

func newRunner() *wbRunner { return &wbRunner{snapshots: defaultSnapshots()} }

func TestOnceRendersSessionsApprovalsTemplate(t *testing.T) {
	f := newRunner()
	var out bytes.Buffer
	opts := Options{Once: true, Template: "sessions-approvals", Color: "never", Unicode: "never"}
	if err := Run(context.Background(), f, strings.NewReader(""), &out, opts); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := out.String()
	for _, want := range []string{"会话与审批", "[1] sessions", "sess_1", "动作走可信 CLI", "acp approvals decide"} {
		if !strings.Contains(got, want) {
			t.Fatalf("frame missing %q:\n%s", want, got)
		}
	}
	if strings.ContainsRune(got, 0x1b) {
		t.Fatalf("non-interactive frame must not contain raw ESC:\n%q", got)
	}
	if f.count("genui", "query") == 0 {
		t.Fatalf("workbench must read snapshots through genui query: %v", f.calls)
	}
}

func TestTemplatesSwitchWholeWorkbench(t *testing.T) {
	a := newRunner()
	var outA bytes.Buffer
	if err := Run(context.Background(), a, strings.NewReader(""), &outA, Options{Once: true, Template: "sessions-approvals", Color: "never"}); err != nil {
		t.Fatalf("Run A: %v", err)
	}
	b := newRunner()
	var outB bytes.Buffer
	if err := Run(context.Background(), b, strings.NewReader(""), &outB, Options{Once: true, Template: "incident-triage", Color: "never"}); err != nil {
		t.Fatalf("Run B: %v", err)
	}
	frameA, frameB := outA.String(), outB.String()
	if frameA == frameB {
		t.Fatal("two templates must render differently")
	}
	for _, want := range []string{"异常排查", "[1] attention", "需要关注", "待决审批: 1 条", "失败回合: 1 条", "nav(top)"} {
		if !strings.Contains(frameB, want) {
			t.Fatalf("incident template missing %q:\n%s", want, frameB)
		}
	}
	c := newRunner()
	var outC bytes.Buffer
	if err := Run(context.Background(), c, strings.NewReader(""), &outC, Options{Once: true, Template: "incident-triage", Page: "failed", Color: "never"}); err != nil {
		t.Fatalf("Run C: %v", err)
	}
	frameC := outC.String()
	for _, want := range []string{"失败回合", "排障建议", "boom", "turn_bad"} {
		if !strings.Contains(frameC, want) {
			t.Fatalf("failed page missing %q:\n%s", want, frameC)
		}
	}
	if strings.Contains(frameB, "会话与审批") || strings.Contains(frameA, "异常排查") {
		t.Fatal("templates must not leak each other's home/nav")
	}
	if strings.Contains(frameA, "排障建议") {
		t.Fatal("OpenUI content belongs to the incident template only")
	}
}

func TestTerminalAdaptationNarrowNoColorAscii(t *testing.T) {
	f := newRunner()
	var narrow bytes.Buffer
	if err := Run(context.Background(), f, strings.NewReader(""), &narrow, Options{Once: true, Template: "sessions-approvals", Width: 40, Color: "never", Unicode: "never"}); err != nil {
		t.Fatalf("narrow: %v", err)
	}
	got := narrow.String()
	if strings.ContainsRune(got, 0x1b) {
		t.Fatal("no-color mode must not emit ANSI")
	}
	if strings.Contains(got, "❯") || strings.Contains(got, "▸") || strings.Contains(got, "█") {
		t.Fatalf("unicode=never must not emit unicode glyphs:\n%s", got)
	}
	for _, ln := range strings.Split(got, "\n") {
		if DisplayWidth(ln) > 40 {
			t.Fatalf("narrow frame exceeds 40 columns (%d): %q", DisplayWidth(ln), ln)
		}
	}
	var wide bytes.Buffer
	if err := Run(context.Background(), f, strings.NewReader(""), &wide, Options{Once: true, Template: "incident-triage", Page: "escalations", Width: 120, Color: "never", Unicode: "always"}); err != nil {
		t.Fatalf("wide: %v", err)
	}
	wgot := wide.String()
	if !strings.Contains(wgot, "1 个") {
		t.Fatalf("chart must keep value and unit:\n%s", wgot)
	}
	if !strings.Contains(wgot, "█") {
		t.Fatalf("unicode chart should draw bars:\n%s", wgot)
	}
}

func TestSanitizeEscapesControlSequences(t *testing.T) {
	f := newRunner()
	f.snapshots["approvals.pending"] = map[string]any{"structured": map[string]any{"items": []any{
		map[string]any{"id": "apr_\x1b[2J", "session_id": "s", "kind": "\x1b]0;title\x07", "status": "pending",
			"version": float64(0), "expires_at": "\u202e2026"},
	}, "count": float64(1)}}
	var out bytes.Buffer
	if err := Run(context.Background(), f, strings.NewReader(""), &out, Options{Once: true, Template: "sessions-approvals", Page: "approvals", Width: 120, Color: "never", Unicode: "always"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := out.String()
	if strings.ContainsRune(got, 0x1b) {
		t.Fatalf("untrusted control bytes must not reach the terminal:\n%q", got)
	}
	if strings.ContainsRune(got, 0x07) || strings.ContainsRune(got, 0x202e) {
		t.Fatal("OSC terminator and bidi control must be escaped")
	}
	for _, want := range []string{`\x1b[2J`, `\x1b]0;title\x07`, `\u202e`} {
		if !strings.Contains(got, want) {
			t.Fatalf("frame missing visible escape %q:\n%s", want, got)
		}
	}
}

func TestInvalidOpenUIAndUnknownComponentDegradeSafely(t *testing.T) {
	reg := genui.NewRegistry()
	tpl, _ := genui.TemplateByID("incident-triage")
	def := tpl.Definition
	raw, _ := json.Marshal(def)
	plan, errs := genui.Compile(raw, reg, reg.Limits)
	if errs != nil {
		t.Fatalf("compile: %+v", errs)
	}
	plan.Generation = 2
	// A tampered plan that bypassed the compiler must still render safely.
	n := plan.Nodes["failed-openui"]
	n.Content = "Card(title: \"x\") { Unknown(\x1b[2J"
	plan.Nodes["failed-openui"] = n
	f := newRunner()
	f.workbench = map[string]any{"revision": 2, "plan": plan}
	var out bytes.Buffer
	if err := Run(context.Background(), f, strings.NewReader(""), &out, Options{Once: true, Workbench: "ops", Page: "failed", Color: "never"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "OpenUI 内容无法解析") {
		t.Fatalf("invalid openui must degrade safely:\n%s", got)
	}
	if strings.ContainsRune(got, 0x1b) {
		t.Fatal("degraded frame must not emit raw ESC")
	}
}

func TestProjectionIsSharedAndRestricted(t *testing.T) {
	f := newRunner()
	var out bytes.Buffer
	if err := Run(context.Background(), f, strings.NewReader(""), &out, Options{Once: true, Template: "sessions-approvals", ForceInteractive: true, Project: true, ScopeKey: "client"}); err != nil {
		t.Fatalf("project: %v", err)
	}
	var proj []genui.RegisteredIntent
	if err := json.Unmarshal(out.Bytes(), &proj); err != nil {
		t.Fatalf("decode projection: %v\n%s", err, out.String())
	}
	if len(proj) != 2 {
		t.Fatalf("want approve+deny intents for apr_1, got %+v", proj)
	}
	seen := map[string]bool{}
	for _, it := range proj {
		if it.Operation != "approval.decide" || it.ResourceID != "apr_1" || it.ExpectedVersion != 0 || !it.Risky {
			t.Fatalf("unexpected intent: %+v", it)
		}
		seen[it.CanonicalArgs] = true
	}
	if !seen[`{"approval_id":"apr_1","decision":"approve"}`] || !seen[`{"approval_id":"apr_1","decision":"deny"}`] {
		t.Fatalf("canonical args must match the shared contract: %+v", proj)
	}
	var restricted bytes.Buffer
	if err := Run(context.Background(), f, strings.NewReader(""), &restricted, Options{Once: true, Template: "sessions-approvals", Project: true}); err != nil {
		t.Fatalf("project restricted: %v", err)
	}
	var none []genui.RegisteredIntent
	if err := json.Unmarshal(restricted.Bytes(), &none); err != nil || len(none) != 0 {
		t.Fatalf("non-interactive projection must drop business intents, got %v %v", none, err)
	}
}

func TestKeyboardSwitchesPageAndSelectionByStableID(t *testing.T) {
	f := newRunner()
	var out bytes.Buffer
	opts := Options{Template: "sessions-approvals", ForceInteractive: true, Color: "never", Unicode: "never", Width: 100, Interval: time.Hour}
	in := strings.NewReader("2jq")
	if err := Run(context.Background(), f, in, &out, opts); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "[2] approvals") || !strings.Contains(got, "> apr_1") {
		t.Fatalf("keyboard navigation did not switch to approvals:\n%s", got)
	}
	if f.count("approvals", "decide") != 0 || f.count("genui", "act") != 0 {
		t.Fatalf("navigation must never execute a business action: %v", f.calls)
	}
}

func TestReadOnlyReflowMakesNoWrites(t *testing.T) {
	f := newRunner()
	for _, width := range []int{40, 80, 120} {
		var out bytes.Buffer
		if err := Run(context.Background(), f, strings.NewReader(""), &out, Options{Once: true, Template: "incident-triage", Width: width, Color: "never"}); err != nil {
			t.Fatalf("width %d: %v", width, err)
		}
	}
	for _, c := range f.calls {
		if len(c) >= 2 && c[0] == "genui" && (c[1] == "act" || c[1] == "confirm" || c[1] == "publish") {
			t.Fatalf("reflow must not write: %v", c)
		}
		if len(c) >= 2 && c[0] == "approvals" && c[1] == "decide" {
			t.Fatalf("reflow must not decide approvals: %v", c)
		}
	}
}

type chatRunner struct {
	sent  []string
	calls int
}

func (c *chatRunner) Run(_ context.Context, args []string, _ io.Reader, stdout, _ io.Writer) (int, error) {
	c.calls++
	switch args[0] {
	case "turns":
		if args[1] == "create" {
			for i := 0; i+1 < len(args); i++ {
				if args[i] == "--text" {
					c.sent = append(c.sent, args[i+1])
				}
			}
			io.WriteString(stdout, `{"turn_id":"turn_1"}`)
			return 0, nil
		}
		io.WriteString(stdout, `{"id":"turn_1","status":"succeeded","output":"pong from agent"}`)
		return 0, nil
	}
	return 2, nil
}

func TestChatSendsMessageAndPrintsReply(t *testing.T) {
	c := &chatRunner{}
	var out bytes.Buffer
	if err := Chat(context.Background(), c, "sess_1", "ping", &out, time.Millisecond); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if len(c.sent) != 1 || c.sent[0] != "ping" {
		t.Fatalf("message not sent: %v", c.sent)
	}
	got := out.String()
	if !strings.Contains(got, "you › ping") || !strings.Contains(got, "agent › pong from agent") {
		t.Fatalf("transcript incomplete:\n%s", got)
	}
}

func TestChatLoopSendsEachLineUntilBlank(t *testing.T) {
	c := &chatRunner{}
	var out bytes.Buffer
	in := strings.NewReader("first\nsecond\n\n")
	if err := ChatLoop(context.Background(), c, "sess_1", in, &out); err != nil {
		t.Fatalf("ChatLoop: %v", err)
	}
	if len(c.sent) != 2 || c.sent[0] != "first" || c.sent[1] != "second" {
		t.Fatalf("want two messages, got %v", c.sent)
	}
}

type resultRunner struct {
	payload map[string]any
	calls   [][]string
}

func (r *resultRunner) Run(_ context.Context, args []string, _ io.Reader, stdout, _ io.Writer) (int, error) {
	r.calls = append(r.calls, append([]string(nil), args...))
	raw, _ := json.Marshal(r.payload)
	_, _ = stdout.Write(raw)
	return 0, nil
}

func TestResultModeL1AndUnavailable(t *testing.T) {
	r := &resultRunner{payload: map[string]any{"call_id": "call_1", "result_version": 3, "structured": map[string]any{"value": float64(2), "unit": "条"}}}
	var out bytes.Buffer
	if err := Run(context.Background(), r, strings.NewReader(""), &out, Options{Result: "call_1", Color: "never", Width: 80}); err != nil {
		t.Fatalf("result: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "L1/structured") || !strings.Contains(got, "value: 2") {
		t.Fatalf("L1 structured view missing:\n%s", got)
	}
	r2 := &resultRunner{payload: map[string]any{"call_id": "call_1", "result_version": 1, "app_ref": map[string]any{"app_id": "x.y", "version": "1"}}}
	var out2 bytes.Buffer
	if err := Run(context.Background(), r2, strings.NewReader(""), &out2, Options{Result: "call_1", Color: "never", Width: 80}); err != nil {
		t.Fatalf("result2: %v", err)
	}
	got2 := out2.String()
	if !strings.Contains(got2, "无法显示") || strings.Contains(got2, "handoff issue") {
		t.Fatalf("app-only without bridge must be explicit L1:\n%s", got2)
	}
	var out3 bytes.Buffer
	if err := Run(context.Background(), r2, strings.NewReader(""), &out3, Options{Result: "call_1", Color: "never", Width: 80, TrustedBridge: "webui", ResultSession: "sess_1"}); err != nil {
		t.Fatalf("result3: %v", err)
	}
	got3 := out3.String()
	if !strings.Contains(got3, "acp genui handoff issue") || !strings.Contains(got3, `"host":"webui"`) || !strings.Contains(got3, `"session_id":"sess_1"`) {
		t.Fatalf("explicit bridge must print the handoff command only:\n%s", got3)
	}
	if strings.Contains(strings.Join([]string{got3}, ""), "open ") {
		t.Fatal("must never auto-open a browser")
	}
}

func TestResultModeL3AdapterAndSafeText(t *testing.T) {
	sig := "bad"
	r := &resultRunner{payload: map[string]any{
		"call_id": "call_2", "result_version": 1,
		"structured": map[string]any{"title": "Incident", "unit": "次", "items": []any{map[string]any{"label": "errors", "value": float64(7)}}},
		"app_ref":    map[string]any{"app_id": "acme.incident", "version": "2", "signature": sig},
	}}
	var out bytes.Buffer
	if err := Run(context.Background(), r, strings.NewReader(""), &out, Options{Result: "call_2", Color: "never", Width: 100}); err != nil {
		t.Fatalf("result: %v", err)
	}
	if !strings.Contains(out.String(), "L1/structured") {
		t.Fatalf("bad signature must fall back to L1:\n%s", out.String())
	}
	good := &resultRunner{payload: map[string]any{
		"call_id": "call_2", "result_version": 1,
		"structured": map[string]any{"title": "Incident", "unit": "次", "items": []any{map[string]any{"label": "errors", "value": float64(7)}}},
		"app_ref":    map[string]any{"app_id": mcpapps.IncidentAppID, "version": mcpapps.IncidentAppVersion, "signature": mcpapps.ExpectedIncidentSignature()},
	}}
	var outGood bytes.Buffer
	if err := Run(context.Background(), good, strings.NewReader(""), &outGood, Options{Result: "call_2", Color: "never", Width: 100}); err != nil {
		t.Fatalf("good result: %v", err)
	}
	if !strings.Contains(outGood.String(), "L3/adapter") || !strings.Contains(outGood.String(), "errors: 7 次") {
		t.Fatalf("registered adapter must map to terminal components:\n%s", outGood.String())
	}
	textRunner := &resultRunner{payload: map[string]any{"call_id": "call_3", "result_version": 1, "safe_text": "ok\x1b[2J\u202e"}}
	var outText bytes.Buffer
	if err := Run(context.Background(), textRunner, strings.NewReader(""), &outText, Options{Result: "call_3", Color: "never", Width: 100}); err != nil {
		t.Fatalf("text result: %v", err)
	}
	got := outText.String()
	if strings.ContainsRune(got, 0x1b) || strings.ContainsRune(got, 0x202e) {
		t.Fatalf("result text must be escaped:\n%q", got)
	}
	if !strings.Contains(got, `\x1b[2J`) {
		t.Fatalf("visible escape missing:\n%s", got)
	}
}

func TestResultModeUsesConfiguredAdapterFile(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "adapters.json")
	sig := mcpapps.SignatureOf("thirdparty.widgets", "3", "widgets-v1")
	content := `{"adapters":[{"app_id":"thirdparty.widgets","version":"3","schema":"widgets-v1","kind":"metrics"}]}`
	if err := os.WriteFile(cfg, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &resultRunner{payload: map[string]any{
		"call_id": "call_cfg", "result_version": 1,
		"structured": map[string]any{"title": "Widgets", "unit": "件", "items": []any{map[string]any{"label": "open", "value": float64(4)}}},
		"app_ref":    map[string]any{"app_id": "thirdparty.widgets", "version": "3", "signature": sig},
	}}
	var out bytes.Buffer
	if err := Run(context.Background(), r, strings.NewReader(""), &out, Options{Result: "call_cfg", Color: "never", Width: 100, Adapters: []string{cfg}}); err != nil {
		t.Fatalf("result: %v", err)
	}
	if !strings.Contains(out.String(), "L3/adapter") || !strings.Contains(out.String(), "open: 4 件") {
		t.Fatalf("configured adapter file must drive L3 without recompiling:\n%s", out.String())
	}
	// An invalid config warns and falls back to L1 instead of crashing.
	bad := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(bad, []byte(`{"adapters":[{"app_id":"x"}]}`), 0o600)
	var out2 bytes.Buffer
	if err := Run(context.Background(), r, strings.NewReader(""), &out2, Options{Result: "call_cfg", Color: "never", Width: 100, Adapters: []string{bad}}); err != nil {
		t.Fatalf("bad config must not crash: %v", err)
	}
	if !strings.Contains(out2.String(), "适配器配置警告") || !strings.Contains(out2.String(), "L1/structured") {
		t.Fatalf("invalid config must warn and fall back to L1:\n%s", out2.String())
	}
}

func TestPaginationIsLocalReadOnly(t *testing.T) {
	f := newRunner()
	items := make([]any, 0, 7)
	for i := 1; i <= 7; i++ {
		items = append(items, map[string]any{"id": fmt.Sprintf("sess_%d", i), "status": "idle", "agent_id": "fake", "name": fmt.Sprintf("s%d", i)})
	}
	f.snapshots["sessions.page"] = map[string]any{"structured": map[string]any{"items": items, "count": len(items)}}
	var out bytes.Buffer
	opts := Options{Template: "sessions-approvals", ForceInteractive: true, Color: "never", Unicode: "never", Width: 100, Interval: time.Hour}
	if err := Run(context.Background(), f, strings.NewReader("npq"), &out, opts); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "第 1/2 页") || !strings.Contains(got, "第 2/2 页") {
		t.Fatalf("pagination indicators missing:\n%s", got)
	}
	if !strings.Contains(got, "sess_6") || !strings.Contains(got, "sess_7") {
		t.Fatalf("second page rows missing:\n%s", got)
	}
	// Paging is purely local: same number of read-only queries as a single frame,
	// and never any business write or model-triggering action.
	if got := f.count("genui", "query"); got != 4 {
		t.Fatalf("paging must not add queries: got %d query calls (want 4)", got)
	}
	for _, c := range f.calls {
		if len(c) >= 2 && c[0] == "genui" && (c[1] == "act" || c[1] == "confirm" || c[1] == "publish" || c[1] == "rollback") {
			t.Fatalf("paging must not write: %v", c)
		}
		if len(c) >= 2 && c[0] == "approvals" && c[1] == "decide" {
			t.Fatalf("paging must not decide approvals: %v", c)
		}
	}
	// Narrow width also paginates read-only.
	var narrow bytes.Buffer
	if err := Run(context.Background(), f, strings.NewReader("nq"), &narrow, Options{Template: "sessions-approvals", ForceInteractive: true, Color: "never", Unicode: "never", Width: 40, Interval: time.Hour}); err != nil {
		t.Fatalf("narrow Run: %v", err)
	}
	if !strings.Contains(narrow.String(), "第 2/2 页") {
		t.Fatalf("narrow pagination missing:\n%s", narrow.String())
	}
}

func TestRunCLIErrorPrefixUsesProgramName(t *testing.T) {
	var out, errb bytes.Buffer
	t.Setenv("ACP_PROD_API_URL", "http://127.0.0.1:1")
	t.Setenv("ACP_PROD_TOKEN", "tok")
	code := RunCLIAs("app tui", []string{"--once", "--template", "no-such-template"}, strings.NewReader(""), &out, &errb)
	if code == 0 {
		t.Fatal("unknown template must fail")
	}
	if !strings.Contains(errb.String(), "app tui: ") || strings.Contains(errb.String(), "acp-tui: ") {
		t.Fatalf("error prefix must match the invoking program: %q", errb.String())
	}
}
