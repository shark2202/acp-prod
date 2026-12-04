package sentinolevaluator

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"time"

	"acpprod/internal/ports"
)

// candidate is one waiting session joined with its supervision policy snapshot.
type candidate struct {
	SessionID     string
	WorkspaceID   string
	EnvironmentID string
	WaitReason    string
	WaitSince     time.Time

	// Observable signals for nudge_append rendering (FR-SEN16), read from the
	// real session/turn/event columns. Values the runtime never exposes stay
	// empty; they are never inferred from agent-side state.
	StopReason    string // last completed turn's stop_reason (session.parked/turn.completed event)
	LastAssistant string // last persisted assistant text (turn.output), empty when never written
	RecentInput   string // text of the latest non-supervision turn (turn.input)
	LastError     string // most recent failed turn's error code (turn.error)

	Enabled               bool
	ClassifyAfter         int
	MaxNudges             int
	EscalateOnHardBlocker bool
	ClassifierEnabled     bool
	NudgeAppend           string
	ResponseDuplicate     ResponseDuplicateSpec
	modulesRaw            string
	notifyOrderRaw        string
}

// stateRow is the per-session episode state.
type stateRow struct {
	ID            string
	NudgeCount    int
	LastReportSig string
	EpisodeID     string
	CompletedAt   *time.Time
	Held          bool
}

// NudgeEnabled reports whether a nudge action is permitted by modules.actions.
// An empty actions list defaults to enabled; an explicit list must include
// "nudge" (FR-SEN15).
func (c candidate) NudgeEnabled() bool {
	mods := c.modules()
	if len(mods.Actions) == 0 {
		return true
	}
	for _, a := range mods.Actions {
		if a == "nudge" {
			return true
		}
	}
	return false
}

// channels resolves the notification routes: modules.notifiers, then
// notify_order, then the inbox+callback default. Only built-in routes are known
// in the A3 MVP; unknown plugin routes are reported unsupported by the notifier.
func (c candidate) channels() []string {
	mods := c.modules()
	if len(mods.Notifiers) > 0 {
		return dedupe(mods.Notifiers)
	}
	if raw := c.notifyOrderRaw; raw != "" {
		var order []string
		if json.Unmarshal([]byte(raw), &order) == nil && len(order) > 0 {
			return dedupe(order)
		}
	}
	return []string{"inbox", "callback"}
}

type modulesSpec struct {
	Detectors  []string `json:"detectors"`
	Classifier string   `json:"classifier"`
	Notifiers  []string `json:"notifiers"`
	Actions    []string `json:"actions"`
}

func (c candidate) modules() modulesSpec {
	var m modulesSpec
	if c.modulesRaw != "" {
		_ = json.Unmarshal([]byte(c.modulesRaw), &m)
	}
	return m
}

func dedupe(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// candidateSelect is shared by Tick and Evaluate so both read one snapshot shape.
// The trailing correlated subqueries source the FR-SEN16 nudge_append signals
// from the real turn/event rows; a missing row yields NULL and renders empty.
const candidateSelect = `
SELECT s.id, s.workspace_id, s.environment_id, COALESCE(s.wait_reason, ''), s.updated_at,
       p.enabled, p.classify_after_seconds, p.max_nudges, p.escalate_on_hard_blocker,
       COALESCE(p.modules, ''), COALESCE(p.notify_order, ''), COALESCE(p.nudge_append, ''),
       p.classifier_enabled, COALESCE(p.response_duplicate, ''),
       (SELECT e.data FROM event e
         WHERE e.session_id = s.id AND e.type IN ('session.parked', 'turn.completed')
         ORDER BY e.seq DESC LIMIT 1),
       (SELECT t.output FROM turn t
         WHERE t.session_id = s.id AND COALESCE(t.output, '') <> ''
         ORDER BY t.rowid DESC LIMIT 1),
       (SELECT t.input FROM turn t
         WHERE t.session_id = s.id AND t.source NOT LIKE 'supervision%' AND t.input IS NOT NULL
         ORDER BY t.rowid DESC LIMIT 1),
       (SELECT t.error FROM turn t
         WHERE t.session_id = s.id AND COALESCE(t.error, '') <> ''
         ORDER BY t.rowid DESC LIMIT 1)
  FROM agent_session s
  JOIN supervision_policy p ON p.session_id = s.id
 WHERE s.status = 'waiting'`

func (e *Evaluator) loadCandidates(ctx context.Context) ([]candidate, error) {
	rows, err := e.db.QueryContext(ctx, candidateSelect+` ORDER BY s.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []candidate
	for rows.Next() {
		c, err := scanCandidate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (e *Evaluator) loadOneCandidate(ctx context.Context, sessionID string) (candidate, bool, error) {
	row := e.db.QueryRowContext(ctx, candidateSelect+` AND s.id = ?`, sessionID)
	c, err := scanCandidate(row)
	if err == sql.ErrNoRows {
		return candidate{}, false, nil
	}
	if err != nil {
		return candidate{}, false, err
	}
	return c, true, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanCandidate(sc scanner) (candidate, error) {
	var (
		c           candidate
		updated     string
		enabled     int
		escBlock    int
		clfEnab     int
		stopData    sql.NullString
		lastAssist  sql.NullString
		recentInput sql.NullString
		lastError   sql.NullString
		dupRaw      sql.NullString
	)
	if err := sc.Scan(&c.SessionID, &c.WorkspaceID, &c.EnvironmentID, &c.WaitReason, &updated,
		&enabled, &c.ClassifyAfter, &c.MaxNudges, &escBlock,
		&c.modulesRaw, &c.notifyOrderRaw, &c.NudgeAppend, &clfEnab, &dupRaw,
		&stopData, &lastAssist, &recentInput, &lastError); err != nil {
		return candidate{}, err
	}
	c.Enabled = enabled != 0
	c.EscalateOnHardBlocker = escBlock != 0
	c.ClassifierEnabled = clfEnab != 0
	c.ResponseDuplicate = decodeResponseDuplicate(dupRaw.String)
	c.StopReason = stopReasonFromEvent(stopData.String)
	c.LastAssistant = lastAssist.String
	c.RecentInput = turnInputText(recentInput.String)
	c.LastError = lastError.String
	if t, err := time.Parse(time.RFC3339, updated); err == nil {
		c.WaitSince = t.UTC()
	}
	return c, nil
}

// stopReasonFromEvent extracts stop_reason from a session.parked/turn.completed
// event body. A malformed body (never written by this build) yields empty rather
// than a guessed value.
func stopReasonFromEvent(raw string) string {
	if raw == "" {
		return ""
	}
	var data struct {
		StopReason string `json:"stop_reason"`
	}
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return ""
	}
	return data.StopReason
}

// turnInputText extracts the prompt text from the persisted TurnInput JSON. A
// non-JSON legacy row is returned verbatim; an absent text field is empty.
func turnInputText(raw string) string {
	if raw == "" {
		return ""
	}
	var in struct {
		Text string
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return raw
	}
	return in.Text
}

// ensureState returns the session's episode state, creating it (with a fresh
// episode id) on first sight of a waiting session.
func (e *Evaluator) ensureState(ctx context.Context, c candidate) (stateRow, error) {
	now := nowRFC(e.opt.Now())
	_, err := e.db.ExecContext(ctx, `
		INSERT INTO supervision_state (id, session_id, workspace_id, environment_id, held, episode_id, nudge_count, updated_at)
		VALUES (?, ?, ?, ?, 0, ?, 0, ?)
		ON CONFLICT(session_id) DO NOTHING`,
		newID("sst_"), c.SessionID, c.WorkspaceID, c.EnvironmentID, newID("epi_"), now)
	if err != nil {
		return stateRow{}, err
	}
	st, err := e.readState(ctx, c.SessionID)
	if err != nil {
		return stateRow{}, err
	}
	if st.EpisodeID == "" {
		ep := newID("epi_")
		if _, uerr := e.db.ExecContext(ctx,
			`UPDATE supervision_state SET episode_id = ?, updated_at = ? WHERE session_id = ?`,
			ep, nowRFC(e.opt.Now()), c.SessionID); uerr != nil {
			return stateRow{}, uerr
		}
		st.EpisodeID = ep
	}
	return st, nil
}

func (e *Evaluator) readState(ctx context.Context, sessionID string) (stateRow, error) {
	var (
		st        stateRow
		held      int
		completed sql.NullString
	)
	err := e.db.QueryRowContext(ctx, `
		SELECT id, nudge_count, COALESCE(last_report_sig, ''), COALESCE(episode_id, ''),
		       held, completed_at
		  FROM supervision_state WHERE session_id = ?`, sessionID).
		Scan(&st.ID, &st.NudgeCount, &st.LastReportSig, &st.EpisodeID, &held, &completed)
	if err != nil {
		return stateRow{}, err
	}
	st.Held = held != 0
	st.CompletedAt = parseTimePtr(completed)
	return st, nil
}

// recordEvaluated stamps last_evaluated_at for a NOOP evaluation. It deliberately
// leaves last_report_sig untouched so an unresolved/errored park is retried in a
// later window (docs/15 §8).
func (e *Evaluator) recordEvaluated(ctx context.Context, c candidate, st stateRow, d decision) {
	if _, err := e.db.ExecContext(ctx,
		`UPDATE supervision_state SET last_evaluated_at = ?, updated_at = ? WHERE session_id = ?`,
		nowRFC(e.opt.Now()), nowRFC(e.opt.Now()), c.SessionID); err != nil {
		return
	}
	e.emit(ctx, []ports.Event{{
		WorkspaceID:   c.WorkspaceID,
		EnvironmentID: c.EnvironmentID,
		SessionID:     c.SessionID,
		Type:          "supervision.evaluated",
		Data: map[string]any{
			"verdict":         verdictOrNone(d.verdict),
			"reason":          d.reason,
			"classifier_used": d.classifierUsed,
			"errored":         d.verdict == verdictErrored,
		},
	}})
}

func verdictOrNone(v string) string {
	if v == "" {
		return ActionNone
	}
	return v
}

func newID(prefix string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("sentinel: entropy source failed: " + err.Error())
	}
	return prefix + hex.EncodeToString(b[:])
}

func nowRFC(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func parseTimePtr(v sql.NullString) *time.Time {
	if !v.Valid || v.String == "" {
		return nil
	}
	if t, err := time.Parse(time.RFC3339, v.String); err == nil {
		u := t.UTC()
		return &u
	}
	return nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
