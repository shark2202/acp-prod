// Package envelope renders the "trigger/webhook injected turn" message shared by
// the scheduler and webhook ingress (detailed-design/scheduler.md §4,
// detailed-design/webhook-matcher.md §4).
//
// The template language is deliberately a strict string substitution: only
// {{path}} tokens are replaced. There is no expression, function or code
// evaluation (FR-TR5).
package envelope

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Meta is the structured metadata included in every injected envelope.
type Meta struct {
	TriggerID    string
	RunID        string
	Type         string
	Name         string
	ScheduledFor time.Time
	CatchUp      bool
}

// maxPayloadBytes caps the inline payload block; the full body is expected to be
// stored by the caller when it is larger (design S5).
const maxPayloadBytes = 64 << 10

var tokenRe = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_.\[\]-]+)\s*\}\}`)

// Render builds the full injected message:
//
//	[<timestamp> UTC]
//	[TRIGGER: <type>/<name>]
//	Task: <rendered template>
//	{"trigger_id":...}
func Render(template, payloadMode string, payload map[string]any, meta Meta) string {
	var b strings.Builder
	if !meta.ScheduledFor.IsZero() {
		b.WriteString("[" + meta.ScheduledFor.UTC().Format("2006-01-02 15:04 UTC") + "]\n")
	}
	kind := meta.Type
	if kind == "" {
		kind = "trigger"
	}
	b.WriteString("[TRIGGER: " + kind + "/" + meta.Name + "]\n")

	task := substitute(template, payload, meta)
	switch payloadMode {
	case "raw":
		if raw := payloadJSON(payload); raw != "" {
			task = raw
		}
	case "json_block":
		if block := payloadJSON(payload); block != "" {
			task = strings.TrimRight(task, "\n") + "\n\n" + block
		}
	}
	b.WriteString("Task: " + task + "\n")

	metaDoc := map[string]any{
		"trigger_id":    meta.TriggerID,
		"run_id":        meta.RunID,
		"scheduled_for": rfc3339(meta.ScheduledFor),
		"catch_up":      meta.CatchUp,
	}
	raw, _ := json.Marshal(metaDoc)
	b.Write(raw)
	return b.String()
}

func substitute(template string, payload map[string]any, meta Meta) string {
	return tokenRe.ReplaceAllStringFunc(template, func(tok string) string {
		m := tokenRe.FindStringSubmatch(tok)
		if len(m) != 2 {
			return ""
		}
		if v, ok := lookup(m[1], payload, meta); ok {
			return v
		}
		// Unknown tokens render empty rather than leaking the token text.
		return ""
	})
}

func lookup(path string, payload map[string]any, meta Meta) (string, bool) {
	switch {
	case path == "trigger.id":
		return meta.TriggerID, true
	case path == "trigger.name":
		return meta.Name, true
	case path == "trigger.type":
		return meta.Type, true
	case path == "run.id":
		return meta.RunID, true
	case path == "run.scheduled_for":
		return rfc3339(meta.ScheduledFor), true
	case path == "run.catch_up":
		return fmt.Sprintf("%t", meta.CatchUp), true
	}
	if rest, ok := strings.CutPrefix(path, "payload"); ok {
		rest = strings.TrimPrefix(rest, ".")
		if rest == "" {
			raw := payloadJSON(payload)
			return raw, raw != ""
		}
		v, ok := walk(payload, strings.Split(rest, "."))
		if !ok {
			return "", false
		}
		return scalar(v), true
	}
	return "", false
}

func walk(v any, parts []string) (any, bool) {
	for _, p := range parts {
		if p == "" {
			continue
		}
		if idx, ok := index(p); ok {
			arr, ok := v.([]any)
			if !ok || idx < 0 || idx >= len(arr) {
				return nil, false
			}
			v = arr[idx]
			continue
		}
		obj, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		v, ok = obj[p]
		if !ok {
			return nil, false
		}
	}
	return v, true
}

func index(p string) (int, bool) {
	if len(p) < 3 || p[0] != '[' || p[len(p)-1] != ']' {
		return 0, false
	}
	n := 0
	for _, r := range p[1 : len(p)-1] {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*10 + int(r-'0')
	}
	return n, true
}

func scalar(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case nil:
		return ""
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprintf("%v", v)
		}
		return string(raw)
	}
}

func payloadJSON(payload map[string]any) string {
	if len(payload) == 0 {
		return ""
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	if len(raw) > maxPayloadBytes {
		// Truncation keeps the message bounded; operators can read the full
		// payload from the stored delivery (design S5).
		truncated, _ := json.Marshal(map[string]any{
			"payload_truncated":  true,
			"payload_sha256_len": len(raw),
		})
		return string(truncated)
	}
	return string(raw)
}

func rfc3339(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
