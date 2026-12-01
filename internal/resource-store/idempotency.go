package resource

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"acpprod/internal/ports"
)

// idemTTL is the idempotency retention window from resource-store.md §3 (24h).
const idemTTL = 24 * time.Hour

// Begin reserves or matches an idempotency key.
//
//   - existing, unexpired, same body_hash   -> Hit=true (+ stored response if completed)
//   - existing, unexpired, different body   -> Conflict=true (access layer maps to 409)
//   - missing or expired                    -> reserved: INSERT placeholder, return zero result
//
// The reservation and lookup are one BEGIN IMMEDIATE transaction, so two
// callers with the same key serialize rather than both executing.
func (s *Store) Begin(ctx context.Context, scope ports.IdemScope, key, bodyHash string) (ports.IdemResult, error) {
	var res ports.IdemResult
	err := s.immediate(ctx, func(conn *sql.Conn) error {
		var (
			storedHash string
			response   sql.NullString
			expiresRaw string
		)
		err := conn.QueryRowContext(ctx,
			`SELECT body_hash, response, expires_at
			   FROM idempotency
			  WHERE workspace_id = ? AND environment_id = ?
			    AND method = ? AND path = ? AND key = ?`,
			scope.WorkspaceID, scope.EnvironmentID, scope.Method, scope.Path, key).
			Scan(&storedHash, &response, &expiresRaw)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return s.reserve(ctx, conn, scope, key, bodyHash)
		case err != nil:
			return err
		}
		if expired(expiresRaw) {
			if _, err := conn.ExecContext(ctx,
				`DELETE FROM idempotency
				  WHERE workspace_id = ? AND environment_id = ?
				    AND method = ? AND path = ? AND key = ?`,
				scope.WorkspaceID, scope.EnvironmentID, scope.Method, scope.Path, key); err != nil {
				return err
			}
			return s.reserve(ctx, conn, scope, key, bodyHash)
		}
		if storedHash != bodyHash {
			res.Conflict = true
			return nil
		}
		res.Hit = true
		if response.Valid {
			var sr ports.StoredResponse
			if err := json.Unmarshal([]byte(response.String), &sr); err != nil {
				return err
			}
			res.Stored = &sr
		}
		return nil
	})
	return res, err
}

func (s *Store) reserve(ctx context.Context, conn *sql.Conn, scope ports.IdemScope, key, bodyHash string) error {
	now := time.Now().UTC()
	_, err := conn.ExecContext(ctx,
		`INSERT INTO idempotency
		   (id, workspace_id, environment_id, method, path, key, body_hash,
		    response, created_at, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, NULL, ?, ?)`,
		newID("idem_"), scope.WorkspaceID, scope.EnvironmentID,
		scope.Method, scope.Path, key, bodyHash,
		now.Format(time.RFC3339), now.Add(idemTTL).Format(time.RFC3339))
	return err
}

// Complete stores the response for a reserved key. Missing key is ErrNotFound.
func (s *Store) Complete(ctx context.Context, scope ports.IdemScope, key string, resp ports.StoredResponse) error {
	raw, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	return s.immediate(ctx, func(conn *sql.Conn) error {
		res, err := conn.ExecContext(ctx,
			`UPDATE idempotency SET response = ?
			  WHERE workspace_id = ? AND environment_id = ?
			    AND method = ? AND path = ? AND key = ?`,
			string(raw), scope.WorkspaceID, scope.EnvironmentID,
			scope.Method, scope.Path, key)
		if err != nil {
			return err
		}
		return requireOneRow(res)
	})
}

// Abandon removes a reservation so a failed call does not occupy the key.
func (s *Store) Abandon(ctx context.Context, scope ports.IdemScope, key string) error {
	return s.immediate(ctx, func(conn *sql.Conn) error {
		res, err := conn.ExecContext(ctx,
			`DELETE FROM idempotency
			  WHERE workspace_id = ? AND environment_id = ?
			    AND method = ? AND path = ? AND key = ?`,
			scope.WorkspaceID, scope.EnvironmentID, scope.Method, scope.Path, key)
		if err != nil {
			return err
		}
		return requireOneRow(res)
	})
}

func requireOneRow(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ports.ErrNotFound
	}
	return nil
}

func expired(expiresRaw string) bool {
	t, err := time.Parse(time.RFC3339, expiresRaw)
	if err != nil {
		return true // unparseable expiry is treated as stale
	}
	return !time.Now().UTC().Before(t)
}
