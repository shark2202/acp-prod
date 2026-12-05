package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"acpprod/internal/platform/migrate"

	_ "modernc.org/sqlite" // driver registration for the read-only shell connection
)

// Backup writes a consistent copy of the database at src to dst using SQLite's
// VACUUM INTO (CLI6). It opens its own connection rather than touching any live
// handle, so it is safe to run alongside the server under WAL.
func Backup(ctx context.Context, src, dst string) error {
	if strings.TrimSpace(dst) == "" {
		return errors.New("db: backup destination is required")
	}
	// The destination is inlined into the VACUUM statement (SQLite does not bind
	// it), so reject control characters and escape single quotes.
	if strings.ContainsAny(dst, "\x00\n\r") {
		return errors.New("db: invalid backup path")
	}
	d, err := migrate.Open(src)
	if err != nil {
		return err
	}
	defer d.Close()
	if err := d.PingContext(ctx); err != nil {
		return err
	}
	stmt := "VACUUM INTO '" + strings.ReplaceAll(dst, "'", "''") + "'"
	_, err = d.ExecContext(ctx, stmt)
	return err
}

// IntegrityCheck runs PRAGMA integrity_check and requires an "ok" result (CLI6).
func IntegrityCheck(ctx context.Context, src string) error {
	d, err := migrate.Open(src)
	if err != nil {
		return err
	}
	defer d.Close()
	var result string
	if err := d.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("db: integrity_check failed: %s", result)
	}
	return nil
}

// MigratePath opens the database at src and applies every pending migration
// (CLI6). Re-running is idempotent.
func MigratePath(ctx context.Context, src string) error {
	d, err := Open(src)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Migrate(ctx)
}

// QueryResult is the deterministic columnar shape of one read-only query.
// Rows is allocated even for zero rows so JSON output is [] rather than null.
type QueryResult struct {
	Columns []string `json:"columns"`
	Rows    [][]any  `json:"rows"`
}

// VacuumPath compacts and defragments the database at src in place (CLI6).
// VACUUM rewrites the file, so it uses the normal read-write connection; the
// statement is fixed and never caller-supplied.
func VacuumPath(ctx context.Context, src string) error {
	d, err := Open(src)
	if err != nil {
		return err
	}
	defer d.Close()
	_, err = d.ExecContext(ctx, "VACUUM")
	return err
}

// QueryReadOnlyPath executes exactly one read-only SELECT, PRAGMA or EXPLAIN
// against the database at src (CLI6). The connection is opened with SQLite's
// mode=ro plus PRAGMA query_only, so even a statement that slips past the
// syntactic check fails closed at the storage layer instead of mutating.
func QueryReadOnlyPath(ctx context.Context, src, query string) (QueryResult, error) {
	stmt, err := singleReadOnlyStatement(query)
	if err != nil {
		return QueryResult{}, err
	}
	d, err := openReadOnly(ctx, src)
	if err != nil {
		return QueryResult{}, err
	}
	defer d.Close()

	rows, err := d.QueryContext(ctx, stmt)
	if err != nil {
		return QueryResult{}, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return QueryResult{}, err
	}
	out := QueryResult{Columns: cols, Rows: [][]any{}}
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return QueryResult{}, err
		}
		row := make([]any, len(cols))
		for i, v := range vals {
			row[i] = normalizeValue(v)
		}
		out.Rows = append(out.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return QueryResult{}, err
	}
	return out, nil
}

// openReadOnly opens src through a file: URI with mode=ro. query_only is an
// additional connection-level guard: SQLite refuses every write before it can
// touch the file. The file path is percent-encoded by url.URL, so spaces and
// other reserved characters in an operator path stay valid.
func openReadOnly(ctx context.Context, src string) (*sql.DB, error) {
	abs, err := filepath.Abs(src)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: abs}
	u.RawQuery = url.Values{
		"mode":    {"ro"},
		"_pragma": {"query_only(1)", "busy_timeout(5000)"},
	}.Encode()
	d, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	if err := d.PingContext(ctx); err != nil {
		_ = d.Close()
		return nil, err
	}
	return d, nil
}

// normalizeValue converts driver-native values to deterministic JSON values.
// BLOBs become text and TIMESTAMP values become RFC3339Nano UTC strings; the
// JSON encoder emits everything else as-is.
func normalizeValue(v any) any {
	switch x := v.(type) {
	case []byte:
		return string(x)
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano)
	default:
		return x
	}
}

var errShellReadOnly = errors.New("db: shell accepts exactly one read-only SELECT, PRAGMA or EXPLAIN statement")

// singleReadOnlyStatement validates and returns the statement to execute. The
// CLI performs the same check for a clean exit 2; this copy is the storage
// boundary and must not be bypassed by another caller.
func singleReadOnlyStatement(query string) (string, error) {
	stmt := strings.TrimSpace(query)
	if stmt == "" {
		return "", errors.New("db: shell requires a SQL statement on stdin")
	}
	for {
		if strings.HasPrefix(stmt, "--") {
			nl := strings.IndexByte(stmt, '\n')
			if nl < 0 {
				return "", errShellReadOnly
			}
			stmt = strings.TrimSpace(stmt[nl+1:])
			continue
		}
		if strings.HasPrefix(stmt, "/*") {
			end := strings.Index(stmt[2:], "*/")
			if end < 0 {
				return "", errShellReadOnly
			}
			stmt = strings.TrimSpace(stmt[2+end+2:])
			continue
		}
		break
	}
	if stmt == "" {
		return "", errShellReadOnly
	}
	// A single trailing semicolon is allowed; any other separator means the
	// caller is trying to smuggle a second statement past the first keyword.
	trimmed := strings.TrimRight(stmt, " 	\r\n")
	terminated := strings.HasSuffix(trimmed, ";")
	if terminated {
		trimmed = strings.TrimRight(trimmed[:len(trimmed)-1], " 	\r\n")
	}
	if containsStatementSeparator(trimmed) {
		return "", errShellReadOnly
	}
	keyword := firstKeyword(trimmed)
	switch keyword {
	case "SELECT", "EXPLAIN":
	case "PRAGMA":
		// Reads use PRAGMA name(...) syntax. An assignment is a write/config
		// mutation even though it may be refused by mode=ro; reject it early.
		if strings.Contains(trimmed, "=") {
			return "", errors.New("db: shell PRAGMA must be a read-only probe, not an assignment")
		}
	default:
		return "", errShellReadOnly
	}
	return trimmed, nil
}

// firstKeyword returns the first alphabetic token, skipping leading
// whitespace/punctuation such as an opening parenthesis.
func firstKeyword(s string) string {
	i := 0
	for i < len(s) && !isSQLAlpha(s[i]) {
		i++
	}
	j := i
	for j < len(s) && isSQLAlpha(s[j]) {
		j++
	}
	return strings.ToUpper(s[i:j])
}

func isSQLAlpha(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// containsStatementSeparator reports whether a ; appears outside quoted text
// and comments. Unterminated quotes/comments are treated as unsafe.
func containsStatementSeparator(s string) bool {
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				if i+1 < len(s) && s[i+1] == quote {
					i++ // doubled quote escape
					continue
				}
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"', '`':
			quote = c
		case '[':
			quote = ']'
		case '-':
			if i+1 < len(s) && s[i+1] == '-' {
				for i < len(s) && s[i] != '\n' {
					i++
				}
			}
		case '/':
			if i+1 < len(s) && s[i+1] == '*' {
				end := strings.Index(s[i+2:], "*/")
				if end < 0 {
					return true
				}
				i += end + 3
			}
		case ';':
			return true
		}
	}
	return quote != 0
}
