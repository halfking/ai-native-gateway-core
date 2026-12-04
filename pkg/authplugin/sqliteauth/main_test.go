package sqliteauth

// sqliteauth 包单测：CGO 开启时真开内存 SQLite；CGO 关闭时整体跳过
// （driver_nocgo 下 OpenSQLite 不可用，环境限制而非断言错误）。

import (
	"database/sql"
	"path/filepath"
	"testing"

	sqlitestore "github.com/kaixuan/llm-gateway-go/storage/sqlite"
)

// newTestDB 打开一个临时 SQLite（带 SchemaSQL 建表）。
// 无 CGO 时 t.Skip（mattn/go-sqlite3 不可用是环境限制）。
func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sqlitestore.OpenSQLite(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Skipf("sqlite driver unavailable in this build: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}
