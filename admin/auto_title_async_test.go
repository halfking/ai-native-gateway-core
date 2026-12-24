package admin

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// TestMaybeGenerateTitleDoesNotBlockOnFirstTurnCheck pins the 2026-12-25
// fix: MaybeGenerateTitle is documented as fire-and-forget, but it used to
// run isFirstSuccessfulUserTurn (a DB query against
// request_logs_with_current_month, up to 2s) synchronously on the request
// goroutine. It must return immediately even while that check is in flight.
func TestMaybeGenerateTitleDoesNotBlockOnFirstTurnCheck(t *testing.T) {
	// pgxpool.New parses config without opening a connection.
	pool, err := pgxpool.New(context.Background(), "postgres://user@127.0.0.1:1/db?sslmode=disable")
	if err != nil {
		t.Fatalf("pgxpool.New: %v", err)
	}
	t.Cleanup(pool.Close)

	started := make(chan struct{})
	release := make(chan struct{})
	gen := &AutoTitleGenerator{
		enabled: true,
		handler: &Handler{db: pool},
		firstTurnCheck: func(_, _, _ string) bool {
			close(started)
			<-release
			return false
		},
	}

	returned := make(chan struct{})
	go func() {
		gen.MaybeGenerateTitle("gw_session", "tenant-a", "default", `{"messages":[{"role":"user","content":"hello"}]}`, "hello", "parent-1", "req-1")
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("MaybeGenerateTitle blocked on first-turn check")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first-turn check never ran off the caller goroutine")
	}
	close(release)
}
