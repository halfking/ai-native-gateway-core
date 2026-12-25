package sessionv2mirror

import (
	"fmt"
	"testing"
)

// TestBacklog_RequeueKeepsRescuedEntries pins the 12h audit round FIX-3
// contract: when the durable outbox is unavailable and the drainer puts
// entries back at the head of the backlog, those entries must NOT be
// dropped by the capacity trim.
//
// ★ 修复前的缺陷 ★：回队条目位于**队首**（最旧），而超 cap 时按
// 「保留最新」裁剪（`combined[len(combined)-mirrorBacklogCap:]`）
// ⇒ **恰好把刚失败、正要重试的条目全部裁掉** ⇒ 静默丢失、无计数、无日志。
//
// ★ 负控 ★：把 FIX-3 的裁剪改回 `combined = combined[len(combined)-mirrorBacklogCap:]`
// ⇒ 本用例断言「待救条目仍在」变红。
func TestBacklog_RequeueKeepsRescuedEntries(t *testing.T) {
	resetBacklogForTest()
	defer resetBacklogForTest()

	// Fill the backlog to its capacity so the next requeue overflows.
	for i := 0; i < mirrorBacklogCap; i++ {
		appendBacklog(BacklogItem{RequestID: fmt.Sprintf("old-%d", i)})
	}
	pending, capacity := BacklogStats()
	if pending != capacity {
		t.Fatalf("backlog not filled: pending=%d capacity=%d", pending, capacity)
	}

	// Two entries that the drainer just failed to persist.
	rescued := []BacklogItem{
		{RequestID: "rescued-A"},
		{RequestID: "rescued-B"},
	}
	requeueBacklogFront(rescued)

	pending, _ = BacklogStats()
	if pending != capacity {
		t.Fatalf("backlog overflowed its cap: pending=%d capacity=%d", pending, capacity)
	}

	// The rescued entries must still be present — and at the head, so the
	// next drain pass retries them first.
	backlogMu.Lock()
	head := make([]string, 0, 2)
	for i := 0; i < 2 && i < len(backlog); i++ {
		head = append(head, backlog[i].RequestID)
	}
	backlogMu.Unlock()

	if len(head) != 2 || head[0] != "rescued-A" || head[1] != "rescued-B" {
		t.Fatalf("rescued entries were dropped or not at the head: head=%v", head)
	}
}

// TestBacklog_RequeueTrimsTailNotRescued pins that the capacity trim drops
// from the **tail** (the newest, not-yet-attempted entries) rather than
// from the head (the entries being rescued).
//
// ★ 负控 ★：把裁剪改回「保留最新」（丢队首）⇒ 本用例变红。
func TestBacklog_RequeueTrimsTailNotRescued(t *testing.T) {
	resetBacklogForTest()
	defer resetBacklogForTest()

	for i := 0; i < mirrorBacklogCap; i++ {
		appendBacklog(BacklogItem{RequestID: fmt.Sprintf("old-%d", i)})
	}

	requeueBacklogFront([]BacklogItem{{RequestID: "rescued-A"}})

	// The trimmed entry must be the tail one, not the rescued one.
	backlogMu.Lock()
	last := ""
	if len(backlog) > 0 {
		last = backlog[len(backlog)-1].RequestID
	}
	first := ""
	if len(backlog) > 0 {
		first = backlog[0].RequestID
	}
	backlogMu.Unlock()

	if first != "rescued-A" {
		t.Fatalf("rescued entry was trimmed: first=%q", first)
	}
	if last == "rescued-A" {
		t.Fatalf("trim must drop from the tail, not the head")
	}
}
