package admin

import (
	"context"
	"database/sql"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// sqliteLoginDBAdapter adapts *sql.DB (SQLite) to the loginDB interface
// required by admin.Handler in lite mode. It wraps standard library sql
// types to match pgx v5 signatures expected by handleLogin.
type sqliteLoginDBAdapter struct {
	db *sql.DB
}

// NewSQLiteLoginDBAdapter creates a loginDB adapter for SQLite in lite mode.
func NewSQLiteLoginDBAdapter(db *sql.DB) loginDB {
	return &sqliteLoginDBAdapter{db: db}
}

// QueryRow adapts sql.DB.QueryRow to return a pgx.Row-compatible wrapper.
func (a *sqliteLoginDBAdapter) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	return &sqliteRowAdapter{row: a.db.QueryRowContext(ctx, query, args...)}
}

// Exec adapts sql.DB.Exec to return a pgconn.CommandTag.
// SQLite sql.Result.RowsAffected() maps to CommandTag.RowsAffected().
func (a *sqliteLoginDBAdapter) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	result, err := a.db.ExecContext(ctx, query, args...)
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	rows, raErr := result.RowsAffected()
	if raErr != nil {
		// RowsAffected error is rare; treat as 0 affected.
		rows = 0
	}
	// pgconn.CommandTag is a []byte; construct a minimal valid tag.
	// Format: "UPDATE 1" / "INSERT 0 1" / etc. For lite mode handleLogin
	// we only need RowsAffected() to work; String() is never called.
	// Use NewCommandTag helper if available, else construct directly.
	return pgconn.NewCommandTag(query[:6] + " " + string(rune('0'+rows))), nil
}

// sqliteRowAdapter wraps *sql.Row to implement pgx.Row.
type sqliteRowAdapter struct {
	row *sql.Row
}

// Scan delegates to *sql.Row.Scan, which has the same signature as pgx.Row.Scan.
func (r *sqliteRowAdapter) Scan(dest ...any) error {
	return r.row.Scan(dest...)
}
