// Package sentinolevaluator implements the ACP SentinelEvaluator port
// (detailed-design/sentinel-evaluator.md, docs/15-pause-vs-done.md).
//
// It polls waiting sessions past their policy threshold, decides with a fixed
// deterministic order (hard blocker -> nudge budget -> wait_reason map ->
// fail-safe classifier), and acts with one of nudge / escalate / noop. It is the
// single writer of supervision_policy, supervision_state, escalation and
// escalation_event.
//
// Completion is never inferred: decide() has no DONE branch; only Complete()
// (agent declarations via acp_session_complete, or a human via the API) writes
// supervision_state.completed_at. Events are emitted only after the business
// transaction commits.
package sentinolevaluator
