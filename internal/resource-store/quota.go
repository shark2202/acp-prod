package resource

import (
	"context"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

// quotaSessionRetryAfter is the suggested wait after a max-session denial.
// There is no scheduled release event, so a short positive delay is the
// deterministic hint: capacity frees when another session closes.
const quotaSessionRetryAfter = 60 * time.Second

// QuotaStore implements ports.WorkspaceQuota over the shared, already-migrated
// SQLite database (FR-OPS3). It derives usage from the durable session/turn
// tables rather than maintaining a second counter, so it cannot drift from the
// records the rest of the runtime writes:
//
//   - sessions: agent_session rows that are not in a terminal status
//     (closed/failed)
//   - turns: turn rows queued since the current UTC midnight
//
// The check is read-only and runs at the public API boundary before the side
// effect. It is the v1 single-node hard-limit check; it never mutates state.
type QuotaStore struct {
	db     *db.DB
	limits ports.QuotaLimits
	now    func() time.Time
}

var _ ports.WorkspaceQuota = (*QuotaStore)(nil)

// NewQuota builds a quota checker. A zero limit disables that dimension.
func NewQuota(database *db.DB, limits ports.QuotaLimits) *QuotaStore {
	return &QuotaStore{db: database, limits: limits, now: time.Now}
}

// Check reports whether one more unit of scope fits under the workspace limit.
// It fails closed: a cancelled context or storage error returns an error, which
// the access plane maps to 503 instead of admitting the request.
func (q *QuotaStore) Check(ctx context.Context, env ports.EnvScope, scope ports.QuotaScope) (ports.Decision, error) {
	if err := ctx.Err(); err != nil {
		return ports.Decision{}, err
	}
	switch scope {
	case ports.QuotaSessions:
		return q.checkSessions(ctx, env)
	case ports.QuotaDailyTurns:
		return q.checkDailyTurns(ctx, env)
	default:
		return ports.Decision{}, &ports.Error{
			Code:       "internal_error",
			Message:    "unknown quota scope",
			HTTPStatus: 500,
		}
	}
}

func (q *QuotaStore) checkSessions(ctx context.Context, env ports.EnvScope) (ports.Decision, error) {
	limit := q.limits.MaxSessions
	if limit <= 0 {
		return ports.Decision{Allowed: true, Remaining: -1}, nil
	}
	var used int
	err := q.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM agent_session
		 WHERE workspace_id = ? AND environment_id = ?
		   AND status NOT IN ('closed', 'failed')`,
		env.WorkspaceID, env.EnvironmentID).Scan(&used)
	if err != nil {
		return ports.Decision{}, err
	}
	if used >= limit {
		return ports.Decision{Allowed: false, RetryAfter: quotaSessionRetryAfter}, nil
	}
	return ports.Decision{Allowed: true, Remaining: limit - used - 1}, nil
}

func (q *QuotaStore) checkDailyTurns(ctx context.Context, env ports.EnvScope) (ports.Decision, error) {
	limit := q.limits.DailyTurns
	if limit <= 0 {
		return ports.Decision{Allowed: true, Remaining: -1}, nil
	}
	now := q.now().UTC()
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	var used int
	err := q.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM turn
		 WHERE workspace_id = ? AND environment_id = ? AND queued_at >= ?`,
		env.WorkspaceID, env.EnvironmentID, dayStart.Format(time.RFC3339)).Scan(&used)
	if err != nil {
		return ports.Decision{}, err
	}
	if used >= limit {
		retry := dayStart.AddDate(0, 0, 1).Sub(now)
		if retry <= 0 {
			retry = time.Second
		}
		return ports.Decision{Allowed: false, RetryAfter: retry}, nil
	}
	return ports.Decision{Allowed: true, Remaining: limit - used - 1}, nil
}
