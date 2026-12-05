package admin

import (
	"context"
	"database/sql"
	"fmt"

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
	// pgconn.CommandTag 是 []byte；构造一个最小的合法 tag。
	// ★ 2026-12-05（12h 修订审计轮 · P1-3）：旧形态有两处错 ——
	//   ① query[:6] 在 query 短于 6 字节时【越界 panic】；
	//   ② string(rune('0'+rows)) 在 rows >= 10 时得到 ':' 等非数字，
	//      而 pgconn.CommandTag.RowsAffected() 只解析尾部数字 ⇒ 返回 0（失真）。
	// ⇒ 现在直接构造 "UPDATE <n>"：RowsAffected() 解析得到真实行数，且不会 panic。
	return pgconn.NewCommandTag(fmt.Sprintf("UPDATE %d", rows)), nil
}

// sqliteRowAdapter wraps *sql.Row to implement pgx.Row.
type sqliteRowAdapter struct {
	row *sql.Row
}

// Scan delegates to *sql.Row.Scan, which has the same signature as pgx.Row.Scan.
func (r *sqliteRowAdapter) Scan(dest ...any) error {
	return r.row.Scan(dest...)
}
