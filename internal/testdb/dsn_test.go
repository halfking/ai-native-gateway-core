package testdb

import (
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestScratchDSNRoundTrip(t *testing.T) {
	for _, host := range []string{"/tmp/pg + test", "127.0.0.1", "::1"} {
		want := &pgconn.Config{Host: host, Port: 55934, User: "tester", Database: "scratch_db"}
		got, err := pgconn.ParseConfig(dsnFor(want))
		if err != nil {
			t.Fatalf("parse scratch DSN for %q: %v", host, err)
		}
		if got.Host != host || got.Port != want.Port || got.Database != want.Database || got.User != want.User {
			t.Errorf("expected host %q, got %q port %d database %q user %q", host, got.Host, got.Port, got.Database, got.User)
		}
	}
}
