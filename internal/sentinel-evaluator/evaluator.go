package sentinolevaluator

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

// Action names carried on ports.EvaluationResult.Action.
const (
	ActionNone     = "none"
	ActionNudge    = "nudge"
	ActionEscalate = "escalate"
)

// Classifier verdicts (docs/15 §5). A verdict outside this set — including a
// "done" the doc forbids — is treated as errored (no action).
const (
	verdictContinue   = "continue"
	verdictNeedsHuman = "needs_human"
	verdictErrored    = "errored"
)

// Observable park reasons (docs/15 §6).
const (
	waitAskUser      = "ask_user"
	waitPermission   = "permission"
	waitChannelReply = "channel_reply"
	waitError        = "error"
	waitBlocker      = "blocker"
)

// Escalation kinds (contracts/openapi.yaml Escalation.kind).
const (
	kindBlocker    = "blocker"
	kindHeartbeat  = "heartbeat"
	kindLoop       = "loop"
	kindQuestion   = "question"
	kindPermission = "permission"
)

const (
	defaultClassifyTimeout = 5 * time.Second
	defaultNudgeText       = "Please continue and report your progress."
	maxNudgeTextBytes      = 2 * 1024
	defaultClassifyAfter   = 300
	defaultMaxNudges       = 5
)

// Options wires the evaluator to its collaborators. Every collaborator is a
// port or a plain function so this package imports nothing but ports and the
// shared platform DB (layering-and-modules §2).
type Options struct {
	// Events records supervision.*/escalation.* timeline entries. Emitted AFTER
	// the business transaction commits (never inside it), so the single-writer
	// connection cannot self-block.
	Events ports.EventLog
	// Notifier fans an opened escalation out to its channels. Nil = inbox only.
	Notifier ports.Notifier
	// Classify is the injectable, fail-safe classifier. A nil or disabled
	// classifier never nudges and never escalates.
	Classify ports.ClassifyFn
	// ClassifyTimeout bounds one classifier call. Classifier failure of any kind
	// (error, timeout, unknown verdict) is a NOOP.
	ClassifyTimeout time.Duration
	// Wake injects a reply turn back into the same session. It is called after
	// the escalation state is committed; agent I/O never runs in a DB tx.
	Wake func(ctx context.Context, sessionID, text string) error
	// WakeReply, when set, injects a human escalation reply with a distinct
	// source (supervision_reply) so it remains distinguishable from a Kernel
	// nudge (FR-SEN15). A nil value falls back to Wake for compatibility.
	WakeReply func(ctx context.Context, sessionID, text string) error
	// NotifierKeys returns the registered kind=notifier plugin keys visible to
	// env. It is consulted when a policy names a notifier outside the built-in
	// set; nil means only built-ins are known. An error fails the write closed.
	NotifierKeys func(ctx context.Context, env ports.EnvScope) ([]string, error)
	// TokenSecret seeds the HMAC reply token. Empty uses a per-process random
	// secret (tokens then do not survive a restart, which is acceptable: the
	// /v1 reply path addresses an escalation by id).
	TokenSecret []byte
	// Now overrides the clock in tests.
	Now func() time.Time
}

// Evaluator implements ports.SentinelEvaluator and the admin surface the access
// plane needs (policy, escalations, completion). It is the single writer of
// supervision_policy/supervision_state/escalation/escalation_event.
//
// Completion is NEVER inferred: decide() has no DONE branch; only Complete()
// writes completed_at (docs/15 §1/§10).
type Evaluator struct {
	db      *db.DB
	opt     Options
	tokenKe []byte
}

// New builds an evaluator over the shared, already-migrated database handle.
func New(database *db.DB, opt Options) *Evaluator {
	if opt.Now == nil {
		opt.Now = func() time.Time { return time.Now().UTC() }
	}
	if opt.ClassifyTimeout <= 0 {
		opt.ClassifyTimeout = defaultClassifyTimeout
	}
	secret := opt.TokenSecret
	if len(secret) == 0 {
		var b [32]byte
		if _, err := rand.Read(b[:]); err == nil {
			secret = b[:]
		}
	}
	return &Evaluator{db: database, opt: opt, tokenKe: secret}
}

// Tick evaluates every waiting session past its policy threshold and returns one
// result per evaluated session (including NOOPs, for observability).
func (e *Evaluator) Tick(ctx context.Context, now time.Time) ([]ports.EvaluationResult, error) {
	cands, err := e.loadCandidates(ctx)
	if err != nil {
		return nil, err
	}
	results := make([]ports.EvaluationResult, 0, len(cands))
	for _, c := range cands {
		if err := ctx.Err(); err != nil {
			return results, err
		}
		res, _ := e.evaluateCandidate(ctx, c, now)
		results = append(results, res)
	}
	return results, nil
}

// Evaluate evaluates one session. A session that is not a park candidate (not
// waiting, disabled, below threshold, or completed) returns ActionNone.
func (e *Evaluator) Evaluate(ctx context.Context, sessionID string, now time.Time) (ports.EvaluationResult, error) {
	c, ok, err := e.loadOneCandidate(ctx, sessionID)
	if err != nil {
		return ports.EvaluationResult{}, err
	}
	if !ok {
		return ports.EvaluationResult{SessionID: sessionID, Action: ActionNone, Reason: "not_a_park"}, nil
	}
	return e.evaluateCandidate(ctx, c, now)
}

// evaluateCandidate runs the deterministic decision and applies its action.
func (e *Evaluator) evaluateCandidate(ctx context.Context, c candidate, now time.Time) (ports.EvaluationResult, error) {
	if !parkedPastThreshold(c, now) {
		return ports.EvaluationResult{SessionID: c.SessionID, Action: ActionNone, Reason: "below_threshold"}, nil
	}
	st, err := e.ensureState(ctx, c)
	if err != nil {
		return ports.EvaluationResult{SessionID: c.SessionID}, err
	}
	if st.CompletedAt != nil {
		return ports.EvaluationResult{SessionID: c.SessionID, Action: ActionNone, Reason: "episode_completed"}, nil
	}

	d := e.decide(ctx, c, st)
	sig := reportSignature(c, st.EpisodeID)

	var (
		res    ports.EvaluationResult
		actErr error
	)
	switch d.action {
	case ActionNudge:
		res, actErr = e.actNudge(ctx, c, sig, d)
	case ActionEscalate:
		res, actErr = e.actEscalate(ctx, c, st, sig, d)
	default:
		e.recordEvaluated(ctx, c, st, d)
		res = ports.EvaluationResult{SessionID: c.SessionID, Action: ActionNone, Reason: d.reason}
	}
	if d.anomaly {
		e.emitAnomaly(ctx, c, d)
	} else if d.dupEvaluated {
		e.resolveAnomaly(ctx, c)
	}
	return res, actErr
}

// decision is the pure verdict of the deterministic evaluator.
type decision struct {
	action         string
	kind           string
	question       string
	reason         string
	verdict        string // classifier verdict when the classifier was consulted
	classifierUsed bool

	// response_duplicate detector facts (FR-SEN10). anomaly marks a hit; the
	// fields below feed anomaly.detected. dupEvaluated records that the
	// detector ran and did not hit, so a prior anomaly can be resolved.
	anomaly            bool
	dupEvaluated       bool
	anomalyMode        string
	anomalyTurns       int
	anomalyRepeats     int
	anomalySimilarity  float64
	anomalyThreshold   float64
	anomalyConsecutive int
	anomalyMaxRepeats  int
	anomalyTurnID      string
	anomalyToolSeq     []string
}

// decide applies the fixed order from docs/05 §5.3: hard blocker → nudge budget
// → response_duplicate loop breaker → explicit wait_reason map → classifier. It
// never returns a DONE verdict.
func (e *Evaluator) decide(ctx context.Context, c candidate, st stateRow) decision {
	if isHardBlocker(c.WaitReason) {
		if c.EscalateOnHardBlocker {
			return decision{action: ActionEscalate, kind: kindBlocker, reason: "hard_blocker",
				question: "Session is blocked on a fatal error and needs a human."}
		}
		return decision{action: ActionNone, reason: "hard_blocker_suppressed"}
	}
	if st.NudgeCount >= c.MaxNudges {
		return decision{action: ActionEscalate, kind: kindHeartbeat, reason: "nudge_budget_exhausted",
			question: "Session has not progressed after the maximum nudges; needs attention."}
	}
	dup, dupActive := e.decideDuplicate(ctx, c)
	if dupActive && dup.anomaly {
		return dup
	}
	var d decision
	switch c.WaitReason {
	case waitAskUser:
		d = decision{action: ActionEscalate, kind: kindQuestion, reason: "waiting_for_user",
			question: "The agent is waiting for a user answer."}
	case waitPermission:
		d = decision{action: ActionEscalate, kind: kindPermission, reason: "waiting_for_permission",
			question: "The agent is waiting for a permission decision."}
	case waitChannelReply:
		d = decision{action: ActionNone, reason: "waiting_for_channel"}
	default:
		d = e.classify(ctx, c, st)
	}
	d.dupEvaluated = dupActive
	return d
}

// decideDuplicate runs the deterministic loop breaker. evaluated=false means
// the detector is disabled/not selected; evaluated=true with hit=false means it
// ran and saw no duplicate, which lets the caller emit anomaly.resolved when a
// previous hit has cleared.
func (e *Evaluator) decideDuplicate(ctx context.Context, c candidate) (decision, bool) {
	if !c.DuplicateDetectorEnabled() {
		return decision{}, false
	}
	spec := normalizedResponseDuplicate(c.ResponseDuplicate)
	sig := e.detectDuplicate(ctx, c)
	if !sig.hit {
		return decision{dupEvaluated: true}, true
	}
	d := decision{
		dupEvaluated:       true,
		anomaly:            true,
		anomalyMode:        sig.mode,
		anomalyTurns:       sig.repeatTurns,
		anomalyRepeats:     sig.repeatCount,
		anomalySimilarity:  sig.similarity,
		anomalyThreshold:   spec.SimilarityThreshold,
		anomalyConsecutive: spec.Consecutive,
		anomalyMaxRepeats:  spec.MaxRepeats,
		anomalyTurnID:      sig.turnID,
		anomalyToolSeq:     sig.toolSeq,
	}
	if sig.repeatCount > spec.MaxRepeats {
		d.action = ActionEscalate
		d.kind = kindLoop
		d.reason = "duplicate_loop"
		d.question = "The agent is repeating the same response or tool sequence; the loop breaker escalated."
		return d, true
	}
	if c.NudgeEnabled() {
		d.action = ActionNudge
		d.reason = "duplicate_detected"
		return d, true
	}
	// nudge is optional (FR-SEN15): record the detected fact, inject nothing.
	d.action = ActionNone
	d.reason = "duplicate_nudge_disabled"
	return d, true
}

// classify consults the injectable ClassifyFn under a bounded deadline. Any
// failure — nil/disabled classifier, error, timeout, or an unknown verdict
// (including "done") — is a NOOP: never nudge, never escalate.
func (e *Evaluator) classify(ctx context.Context, c candidate, st stateRow) decision {
	if !c.ClassifierEnabled || e.opt.Classify == nil {
		return decision{action: ActionNone, reason: "classifier_unavailable", verdict: verdictErrored}
	}
	cctx, cancel := context.WithTimeout(ctx, e.opt.ClassifyTimeout)
	defer cancel()
	res, err := e.opt.Classify(cctx, ports.ClassifyInput{
		SessionID:      c.SessionID,
		WaitingSeconds: int(e.opt.Now().Sub(c.WaitSince).Seconds()),
	})
	if err != nil {
		return decision{action: ActionNone, reason: "classifier_failed", verdict: verdictErrored, classifierUsed: true}
	}
	switch res.Kind {
	case verdictContinue:
		if c.NudgeEnabled() {
			return decision{action: ActionNudge, reason: "classifier_continue", verdict: verdictContinue, classifierUsed: true}
		}
		return decision{action: ActionNone, reason: "classifier_continue_nudge_disabled", verdict: verdictContinue, classifierUsed: true}
	case verdictNeedsHuman:
		return decision{action: ActionEscalate, kind: kindBlocker, reason: "classifier_needs_human",
			question: "The agent appears to need a human.", verdict: verdictNeedsHuman, classifierUsed: true}
	default:
		// errored or any unknown verdict (e.g. "done"): no action.
		return decision{action: ActionNone, reason: "classifier_errored", verdict: verdictErrored, classifierUsed: true}
	}
}

// isHardBlocker reports whether the park reason is a fatal, deterministic
// blocker (a fatal tool failure parks with wait_reason=error/blocker).
func isHardBlocker(reason string) bool {
	return reason == waitError || reason == waitBlocker
}

// parkedPastThreshold is the candidate gate: enabled and waiting at least
// classify_after_seconds. Completion is checked separately after the episode
// state is loaded.
func parkedPastThreshold(c candidate, now time.Time) bool {
	if !c.Enabled {
		return false
	}
	if c.WaitSince.IsZero() {
		return c.ClassifyAfter <= 0
	}
	return now.Sub(c.WaitSince) >= time.Duration(c.ClassifyAfter)*time.Second
}

// reportSignature dedups repeated evaluations of the same park within an
// episode (docs/15 §8).
func reportSignature(c candidate, episodeID string) string {
	sum := sha256.Sum256([]byte(episodeID + "|" + c.WaitReason))
	return hex.EncodeToString(sum[:8])
}

// tokenFor derives the opaque HMAC reply token for one escalation.
func (e *Evaluator) tokenFor(escalationID, sessionID string) string {
	mac := hmac.New(sha256.New, e.tokenKe)
	mac.Write([]byte(escalationID + "|" + sessionID))
	return hex.EncodeToString(mac.Sum(nil)[:12])
}

// tokenDigest is the at-rest form of a reply token: SHA-256 hex. The token is
// already an HMAC, so this digest never needs the HMAC key to verify a
// presented token; it only prevents the bearer value itself from sitting in the
// database.
func tokenDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// tokenPrefix is a short, non-secret digest prefix for lookup/diagnostics.
func tokenPrefix(digest string) string {
	if len(digest) < 8 {
		return digest
	}
	return digest[:8]
}

// emit appends events AFTER the caller's transaction has committed.
func (e *Evaluator) emit(ctx context.Context, events []ports.Event) {
	if e.opt.Events == nil || len(events) == 0 {
		return
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_, _ = e.opt.Events.Append(cctx, events)
}
