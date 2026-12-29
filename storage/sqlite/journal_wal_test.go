//go:build cgo

package sqlite

import (
	"context"
	"path/filepath"
	"testing"
)

func TestJournalWALFull(t *testing.T) {
	db, err := OpenJournal(context.Background(), filepath.Join(t.TempDir(), "attempts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var mode string
	var sync int
	if err = db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow("PRAGMA synchronous").Scan(&sync); err != nil {
		t.Fatal(err)
	}
	if mode != "wal" || sync != 2 {
		t.Fatalf("journal=%s synchronous=%d", mode, sync)
	}
}
