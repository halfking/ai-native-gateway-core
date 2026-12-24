package sessionv2mirror

import (
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/observability/telemetry"
	v2 "github.com/kaixuan/llm-gateway-go/domains/session/v2"
)

func seedBacklogForTest(n int) {
	resetBacklogForTest()
	for i := 0; i < n; i++ {
		rid := string(rune('a' + i))
		appendBacklog(BacklogItem{
			RequestID: rid,
			Req:       &v2.ProcessedRequest{RequestID: rid, SessionID: "sess-" + rid},
			Entry:     &telemetry.RequestLogEntry{RequestID: rid},
		})
	}
}

// TestDrainBacklogWithMovesEntriesIntoDurableSink: the 2026-12-25 fix for
// missing_request_log. Entries that failed outbox registration used to sit in
// the in-process backlog forever (no production drainer) and were lost on
// restart. The drainer must hand them to the durable enqueue seam and clear
// the gauge.
func TestDrainBacklogWithMovesEntriesIntoDurableSink(t *testing.T) {
	t.Cleanup(resetBacklogForTest)
	seedBacklogForTest(3)

	var seen []string
	moved := drainBacklogWith(func(item BacklogItem) bool {
		seen = append(seen, item.RequestID)
		return true
	}, 10)
	if moved != 3 {
		t.Fatalf("drainBacklogWith() = %d, want 3", moved)
	}
	if len(seen) != 3 || seen[0] != "a" || seen[1] != "b" || seen[2] != "c" {
		t.Fatalf("FIFO order violated: %v", seen)
	}
	if pending, _ := BacklogStats(); pending != 0 {
		t.Fatalf("backlog pending = %d, want 0 after full drain", pending)
	}
}

// TestDrainBacklogWithRetainsTailOnFailure: a failed durable registration
// must put the failing entry AND everything behind it back at the head of the
// backlog (no loss, no reordering), and the next pass resumes from there.
func TestDrainBacklogWithRetainsTailOnFailure(t *testing.T) {
	t.Cleanup(resetBacklogForTest)
	seedBacklogForTest(4)

	calls := 0
	moved := drainBacklogWith(func(item BacklogItem) bool {
		calls++
		if calls == 2 {
			return false // durable sink unavailable on the 2nd entry
		}
		return true
	}, 10)
	if moved != 1 {
		t.Fatalf("drainBacklogWith() = %d, want 1 (only the first entry moved)", moved)
	}
	if pending, _ := BacklogStats(); pending != 3 {
		t.Fatalf("backlog pending = %d, want 3 retained", pending)
	}

	// The retained tail must start with the failing entry ("b"), in order.
	var got []string
	moved = drainBacklogWith(func(item BacklogItem) bool {
		got = append(got, item.RequestID)
		return true
	}, 10)
	if moved != 3 {
		t.Fatalf("resume drain = %d, want 3", moved)
	}
	if len(got) != 3 || got[0] != "b" || got[1] != "c" || got[2] != "d" {
		t.Fatalf("retained order = %v, want [b c d]", got)
	}
}

// TestDrainBacklogToOutboxNoPoolIsNoop: without a wired outbox pool the
// drainer must leave the backlog untouched (degraded boot / unit tests).
func TestDrainBacklogToOutboxNoPoolIsNoop(t *testing.T) {
	t.Cleanup(resetBacklogForTest)
	seedBacklogForTest(2)

	prev := mirrorOutbox.Load()
	InitMirrorOutbox(nil)
	t.Cleanup(func() { mirrorOutbox.Store(prev) })

	if moved := drainBacklogToOutbox(10); moved != 0 {
		t.Fatalf("drainBacklogToOutbox() with nil pool = %d, want 0", moved)
	}
	if pending, _ := BacklogStats(); pending != 2 {
		t.Fatalf("backlog pending = %d, want 2 untouched", pending)
	}
}
