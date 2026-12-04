package sentinolevaluator

import (
	"context"
	"encoding/json"
	"strings"
	"unicode"

	"acpprod/internal/ports"
)

// duplicateLookback bounds how many recent turns/events the deterministic
// response_duplicate detector inspects. The window is per session and is
// deliberately independent from supervision_state.last_report_sig (FR-SEN10).
const duplicateLookback = 64

// duplicateSignal is the pure detector verdict. repeatCount counts repetitions
// after the original turn: two identical assistant texts are one repeat.
type duplicateSignal struct {
	hit         bool
	mode        string // text|tool|text+tool
	repeatTurns int    // trailing turns in the duplicate run
	repeatCount int    // repeatTurns-1
	similarity  float64
	turnID      string
	toolSeq     []string
}

// duplicateTurn is one newest-first turn projection used by the detector.
type duplicateTurn struct {
	ID     string
	Output string
}

// DuplicateDetectorEnabled reports whether the built-in response_duplicate
// detector is selected for this session. An empty modules.detectors means the
// built-in defaults (response_timeout + response_duplicate); an explicit list
// must name it. response_duplicate.enabled=false always wins.
func (c candidate) DuplicateDetectorEnabled() bool {
	if !normalizedResponseDuplicate(c.ResponseDuplicate).Enabled {
		return false
	}
	mods := c.modules()
	if len(mods.Detectors) == 0 {
		return true
	}
	for _, d := range mods.Detectors {
		if d == "response_duplicate" {
			return true
		}
	}
	return false
}

// detectDuplicate reads the session's real turn/event history and returns the
// trailing duplicate run. It never calls an LLM or the network. Two independent
// signals are supported (docs/05 §5.3.1):
//
//   - normalized final assistant text similarity >= threshold for at least
//     `consecutive` turns;
//   - at least `consecutive` identical non-empty tool-call sequences.
//
// A failure to read storage yields no hit: a detector must never invent one.
func (e *Evaluator) detectDuplicate(ctx context.Context, c candidate) duplicateSignal {
	spec := normalizedResponseDuplicate(c.ResponseDuplicate)
	limit := spec.Consecutive + spec.MaxRepeats + 2
	if limit < 8 {
		limit = 8
	}
	if limit > duplicateLookback {
		limit = duplicateLookback
	}

	texts, textIDs, err := e.recentTurnTexts(ctx, c.SessionID, limit)
	if err != nil {
		return duplicateSignal{}
	}
	toolSeqs, toolTurnIDs, err := e.recentToolSequences(ctx, c.SessionID, limit)
	if err != nil {
		return duplicateSignal{}
	}

	textTurns, textSim := trailingTextStreak(texts, spec.SimilarityThreshold)
	toolTurns := trailingToolStreak(toolSeqs)

	hitText := textTurns >= spec.Consecutive
	hitTool := toolTurns >= spec.Consecutive
	if !hitText && !hitTool {
		return duplicateSignal{}
	}

	best := textTurns
	mode := "text"
	sim := textSim
	turnID := ""
	if len(textIDs) > 0 {
		turnID = textIDs[0]
	}
	var toolSeq []string
	if len(toolSeqs) > 0 {
		toolSeq = toolSeqs[0]
	}
	if hitTool {
		if !hitText || toolTurns > best {
			best = toolTurns
			mode = "tool"
			sim = 1
			turnID = ""
			if len(toolTurnIDs) > 0 {
				turnID = toolTurnIDs[0]
			}
		} else if hitText {
			mode = "text+tool"
		}
	}
	return duplicateSignal{
		hit:         true,
		mode:        mode,
		repeatTurns: best,
		repeatCount: best - 1,
		similarity:  sim,
		turnID:      turnID,
		toolSeq:     toolSeq,
	}
}

// recentTurnTexts returns up to limit newest-first assistant outputs of
// succeeded turns. Empty outputs are skipped so a failed/blank turn cannot
// bridge a duplicate run.
func (e *Evaluator) recentTurnTexts(ctx context.Context, sessionID string, limit int) ([]string, []string, error) {
	rows, err := e.db.QueryContext(ctx, `
		SELECT id, output FROM turn
		 WHERE session_id = ? AND COALESCE(output, '') <> ''
		 ORDER BY rowid DESC LIMIT ?`, sessionID, limit)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var texts, ids []string
	for rows.Next() {
		var id, text string
		if err := rows.Scan(&id, &text); err != nil {
			return nil, nil, err
		}
		texts = append(texts, text)
		ids = append(ids, id)
	}
	return texts, ids, rows.Err()
}

// recentToolSequences returns up to limit newest-first tool-call sequences
// persisted on turn.completed events. An empty slice breaks a run.
func (e *Evaluator) recentToolSequences(ctx context.Context, sessionID string, limit int) ([][]string, []string, error) {
	rows, err := e.db.QueryContext(ctx, `
		SELECT COALESCE(turn_id, ''), COALESCE(data, '') FROM event
		 WHERE session_id = ? AND type = 'turn.completed'
		 ORDER BY seq DESC LIMIT ?`, sessionID, limit)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var seqs [][]string
	var ids []string
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, nil, err
		}
		var data struct {
			ToolSequence []string `json:"tool_sequence"`
		}
		_ = json.Unmarshal([]byte(raw), &data)
		seqs = append(seqs, data.ToolSequence)
		ids = append(ids, id)
	}
	return seqs, ids, rows.Err()
}

// trailingTextStreak counts the trailing run of adjacent texts whose normalized
// similarity clears the threshold. texts are newest first. It returns at least
// 1 when a turn exists so the caller can distinguish "no run" from "no turns".
func trailingTextStreak(texts []string, threshold float64) (int, float64) {
	if len(texts) == 0 {
		return 0, 0
	}
	if len(texts) == 1 {
		return 1, 0
	}
	pairs := 0
	last := 0.0
	for i := 1; i < len(texts); i++ {
		sim := textSimilarity(texts[i-1], texts[i])
		if sim+1e-9 < threshold {
			break
		}
		pairs++
		last = sim
	}
	return pairs + 1, last
}

// trailingToolStreak counts the trailing run of identical non-empty tool-call
// sequences. seqs are newest first; an empty sequence ends the run.
func trailingToolStreak(seqs [][]string) int {
	if len(seqs) == 0 || len(seqs[0]) == 0 {
		return 0
	}
	streak := 1
	for i := 1; i < len(seqs); i++ {
		if len(seqs[i]) == 0 || !sameStrings(seqs[i], seqs[0]) {
			break
		}
		streak++
	}
	return streak
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// normalizeAssistantText strips markdown noise and whitespace so cosmetically
// different renderings of the same answer compare equal (docs/05 §5.3.1).
func normalizeAssistantText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		if unicode.IsSpace(r) {
			continue
		}
		switch r {
		case '#', '*', '_', '`', '>', '~', '[', ']', '(', ')', '{', '}', '|',
			'.', ',', '!', '?', ':', ';', '"', '\'':
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// textSimilarity is the deterministic Dice coefficient over normalized
// character bigrams. Identical normalized texts score 1; unrelated texts score
// near 0. It is O(n) and bounded by the persisted turn-output cap.
func textSimilarity(a, b string) float64 {
	na, nb := normalizeAssistantText(a), normalizeAssistantText(b)
	if na == "" && nb == "" {
		return 1
	}
	if na == nb {
		return 1
	}
	ra, rb := []rune(na), []rune(nb)
	if len(ra) < 2 || len(rb) < 2 {
		return 0
	}
	counts := make(map[[2]rune]int, len(ra)-1)
	for i := 0; i < len(ra)-1; i++ {
		counts[[2]rune{ra[i], ra[i+1]}]++
	}
	inter := 0
	for i := 0; i < len(rb)-1; i++ {
		key := [2]rune{rb[i], rb[i+1]}
		if counts[key] > 0 {
			counts[key]--
			inter++
		}
	}
	return 2 * float64(inter) / float64(len(ra)-1+len(rb)-1)
}

// emitAnomaly records the deterministic detection fact after the action has
// committed. The detail carries only identifiers/metrics, never raw content.
func (e *Evaluator) emitAnomaly(ctx context.Context, c candidate, d decision) {
	data := map[string]any{
		"kind":       "response_duplicate",
		"session_id": c.SessionID,
		"turn_id":    d.anomalyTurnID,
		"action":     d.action,
		"reason":     d.reason,
		"detail": map[string]any{
			"mode":              d.anomalyMode,
			"repeat_turns":      d.anomalyTurns,
			"repeats":           d.anomalyRepeats,
			"similarity":        d.anomalySimilarity,
			"threshold":         d.anomalyThreshold,
			"consecutive":       d.anomalyConsecutive,
			"max_repeats":       d.anomalyMaxRepeats,
			"tool_sequence_len": len(d.anomalyToolSeq),
		},
	}
	e.emit(ctx, []ports.Event{{
		WorkspaceID:   c.WorkspaceID,
		EnvironmentID: c.EnvironmentID,
		SessionID:     c.SessionID,
		TurnID:        d.anomalyTurnID,
		Type:          "anomaly.detected",
		Data:          data,
	}})
}

// resolveAnomaly emits anomaly.resolved when the latest response_duplicate
// anomaly for this session was a detection and the current deterministic
// evaluation no longer sees one (docs/03 §7).
func (e *Evaluator) resolveAnomaly(ctx context.Context, c candidate) {
	var latest string
	err := e.db.QueryRowContext(ctx, `
		SELECT type FROM event
		 WHERE session_id = ? AND type IN ('anomaly.detected', 'anomaly.resolved')
		   AND data LIKE '%response_duplicate%'
		 ORDER BY seq DESC LIMIT 1`, c.SessionID).Scan(&latest)
	if err != nil || latest != "anomaly.detected" {
		return
	}
	e.emit(ctx, []ports.Event{{
		WorkspaceID:   c.WorkspaceID,
		EnvironmentID: c.EnvironmentID,
		SessionID:     c.SessionID,
		Type:          "anomaly.resolved",
		Data:          map[string]any{"kind": "response_duplicate", "session_id": c.SessionID},
	}})
}
