package reconciliation

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/storage/sqlite"
)

// requireAttemptJournal：日志型 outbox 的测试需要真的 SQLite ⇒ 只在 cgo 构建下跑。
// （日志的打开函数由 storage/sqlite 提供、测试里注入；本包自己不导入任何 SQLite 驱动。）
func requireAttemptJournal(t *testing.T) {
	t.Helper()
	db, err := sqlite.OpenJournal(context.Background(), filepath.Join(t.TempDir(), "probe.db"))
	if err != nil {
		if errors.Is(err, sqlite.ErrDriverUnavailable) {
			t.Skip("sqlite attempt journal needs a cgo build (CGO_ENABLED=1)")
		}
		t.Fatalf("probe journal: %v", err)
	}
	_ = db.Close()
}

// ★ 契约钉（两种构建模式都跑）：日志由注入的 opener 提供——
// cgo 构建下能打开；!cgo 构建下**不静默**：以 opener 的显式错误失败，调用方才会退回直写。
func TestAttemptOutboxUsesInjectedJournalOpener(t *testing.T) {
	ctx := context.Background()
	_, probeErr := sqlite.OpenJournal(ctx, filepath.Join(t.TempDir(), "probe.db"))
	_, err := openAttemptOutbox(ctx, filepath.Join(t.TempDir(), "journal.db"), sqlite.OpenJournal,
		func(context.Context, attemptEvent) error { return nil })
	switch {
	case errors.Is(probeErr, sqlite.ErrDriverUnavailable):
		if !errors.Is(err, sqlite.ErrDriverUnavailable) {
			t.Fatalf("!cgo build: journal must fail with the opener's explicit error, got %v", err)
		}
	case probeErr != nil:
		t.Fatalf("probe journal: %v", probeErr)
	case err != nil:
		t.Fatalf("cgo build: journal must open, got %v", err)
	}
}

// ★ 没有注入 opener 就不能打开：避免有人图省事在包里重新导入驱动来「补一个默认值」。
func TestAttemptOutboxRequiresJournalOpener(t *testing.T) {
	_, err := openAttemptOutbox(context.Background(), filepath.Join(t.TempDir(), "journal.db"), nil,
		func(context.Context, attemptEvent) error { return nil })
	if err == nil {
		t.Fatal("expected an error without an injected journal opener")
	}
}

func TestAttemptOutboxSurvivesRestartAndReplaysOnlyEvidence(t *testing.T) {
	requireAttemptJournal(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "attempts.db")
	failed := errors.New("projection unavailable")
	outbox, err := openAttemptOutbox(ctx, path, sqlite.OpenJournal, func(context.Context, attemptEvent) error { return failed })
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 10, 31, 15, 59, 59, 0, time.UTC)
	a := NewAttempt(Attempt{PreparedAt: start, AttemptNo: 1, TrafficClass: "business", TenantID: "tenant", RequestID: "request", Source: "fixture"})
	if err := outbox.Prepare(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := outbox.MarkDispatched(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	JournalTransportSend(outbox, a.ID, start.Add(time.Second))
	if _, err := outbox.drain(ctx); !errors.Is(err, failed) {
		t.Fatalf("projection failure = %v", err)
	}
	if err := outbox.Close(); err != nil {
		t.Fatal(err)
	}

	var events []attemptEvent
	recovered, err := openAttemptOutbox(ctx, path, sqlite.OpenJournal, func(_ context.Context, event attemptEvent) error {
		events = append(events, event)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer recovered.Close()
	if err := recovered.RecordHTTP(ctx, a.ID, 200, "provider-id", start.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	zero := int64(0)
	amount := "0.000000000000000123"
	if err := recovered.RecordUsage(ctx, a.ID, UsageEvidence{OutputTokens: &zero, ReportedAmount: &amount, ReportedSemantics: "settlement", ReportedCurrency: "USD"}); err != nil {
		t.Fatal(err)
	}
	if err := recovered.Finish(ctx, a.ID, "success"); err != nil {
		t.Fatal(err)
	}
	if _, err := recovered.drain(ctx); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, event := range events {
		got = append(got, event.Kind)
		if event.ID != a.ID {
			t.Fatalf("replay changed attempt ID: %+v", event)
		}
	}
	if want := []string{"prepare", "dispatch", "send", "http", "usage", "finish"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("projection order = %v, want %v", got, want)
	}
	if !events[2].At.Equal(start.Add(time.Second)) || *events[4].Usage.OutputTokens != 0 || *events[4].Usage.ReportedAmount != amount {
		t.Fatalf("send timestamp, observed zero or decimal changed: %+v", events)
	}
	if count, err := recovered.drain(ctx); count != 0 || err != nil {
		t.Fatalf("acknowledged events were retained: %d, %v", count, err)
	}
}

func TestAttemptOutboxSerializesProjectorsWithoutBlockingAppends(t *testing.T) {
	requireAttemptJournal(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "attempts.db")
	entered, release := make(chan struct{}), make(chan struct{})
	first, err := openAttemptOutbox(ctx, path, sqlite.OpenJournal, func(_ context.Context, _ attemptEvent) error {
		close(entered)
		<-release
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	var handled []string
	second, err := openAttemptOutbox(ctx, path, sqlite.OpenJournal, func(_ context.Context, event attemptEvent) error {
		handled = append(handled, event.ID)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err := first.MarkDispatched(ctx, "first"); err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { _, err := first.drain(ctx); finished <- err }()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("first projector never started")
	}
	if err := second.MarkDispatched(ctx, "second"); err != nil {
		t.Fatal(err)
	}
	if _, err := second.drain(ctx); err == nil || len(handled) != 0 {
		t.Fatalf("second projector acquired the held lock: %v, events=%v", err, handled)
	}
	close(release)
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if _, err := second.drain(ctx); err != nil || !reflect.DeepEqual(handled, []string{"second"}) {
		t.Fatalf("second projector did not resume remaining events: %v, events=%v", err, handled)
	}
}

func TestAttemptOutboxCoalescesContendedWrites(t *testing.T) {
	requireAttemptJournal(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	o, err := openAttemptOutbox(ctx, filepath.Join(t.TempDir(), "queue.db"), sqlite.OpenJournal, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	conn, err := o.journal.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	const n = 24
	results := make(chan error, n)
	for i := 0; i < n; i++ {
		go func() { results <- o.MarkDispatched(ctx, string(rune('a'+i))) }()
	}
	// Hold the only connection. No caller may acknowledge an uncommitted event.
	select {
	case err := <-results:
		t.Fatalf("early return: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if waits := o.journal.Stats().WaitCount; waits != 1 {
		t.Fatalf("want one writer waiting for SQLite, got %d", waits)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	for range n {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err := o.journal.QueryRowContext(ctx, "SELECT count(DISTINCT payload) FROM attempt_events").Scan(&count); err != nil || count != n {
		t.Fatalf("got %d distinct events: %v", count, err)
	}
}

func TestAttemptBatchAtomicFailureAndCancellation(t *testing.T) {
	requireAttemptJournal(t)
	ctx := context.Background()
	o, err := openAttemptOutbox(ctx, filepath.Join(t.TempDir(), "queue.db"), sqlite.OpenJournal, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	if _, err = o.journal.Exec("CREATE TRIGGER abort_write BEFORE INSERT ON attempt_events WHEN NEW.payload=x'02' BEGIN SELECT RAISE(ABORT,'test abort'); END"); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	var writes []*journalWrite
	for i, c := range []context.Context{ctx, canceled, ctx} {
		w := &journalWrite{ctx: c, payload: []byte{byte(i)}, result: make(chan error, 1)}
		writes = append(writes, w)
		o.pending <- w
	}
	o.flushWrites()
	for i, w := range writes {
		err := <-w.result
		if err == nil || errors.Is(err, context.Canceled) != (i == 1) {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	var n int
	if err = o.journal.QueryRow("SELECT count(*) FROM attempt_events").Scan(&n); err != nil || n != 0 {
		t.Fatalf("partial write %d: %v", n, err)
	}
	if err = o.MarkDispatched(ctx, "next"); err != nil {
		t.Fatal(err)
	}
}

func TestAttemptOutboxBatchAcknowledgesOnlyCommittedRows(t *testing.T) {
	requireAttemptJournal(t)
	ctx := context.Background()
	transient := errors.New("projection interrupted")
	o, err := openAttemptOutbox(ctx, filepath.Join(t.TempDir(), "queue.db"), sqlite.OpenJournal, func(context.Context, attemptEvent) error { return transient })
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	for _, id := range []string{"a", "b"} {
		if err := o.MarkDispatched(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	o.applyBatch = func(_ context.Context, events []attemptEvent) error {
		if len(events) != 2 || events[0].ID != "a" || events[1].ID != "b" {
			t.Fatalf("order or replay changed: %v", events)
		}
		return transient
	}
	// ★ 2026-12-30（12h 审计 F-02）：批量失败后**回落逐条**；逐条也失败时，
	//   仍必须「不确认任何行」⇒ 行留在 pending 等重放。
	if _, err = o.drain(ctx); err == nil {
		t.Fatal("batch+per-row failure must surface an error")
	}
	var pending int
	if err = o.journal.QueryRow("SELECT count(*) FROM attempt_events WHERE rejected_reason IS NULL").Scan(&pending); err != nil || pending != 2 {
		t.Fatalf("failed projection must not acknowledge rows: pending=%d err=%v", pending, err)
	}
	first := o.applyBatch
	o.applyBatch = func(ctx context.Context, events []attemptEvent) error {
		_ = first(ctx, events)
		return o.MarkDispatched(ctx, "c")
	}
	if n, err := o.drain(ctx); n != 2 || err != nil {
		t.Fatalf("drain=%d err=%v", n, err)
	}
	var n int
	if err = o.journal.QueryRow("SELECT count(*) FROM attempt_events").Scan(&n); err != nil || n != 1 {
		t.Fatalf("concurrent append lost: n=%d err=%v", n, err)
	}
}

// ★ 2026-12-30（12h 审计 F-02）：**批量整体失败 ⇒ 必须回落逐条**，否则 outbox 卡死。
//
// 场景：批量路径拿的是「整批一个预算」⇒ 只要「整批落不完、但每条都落得完」成立
// （PG 抖动 / 批量偏大 / 并发投影），批量**永远**失败 ⇒ drain 每秒重试同一批、
// **零推进** ⇒ attempt_events 队列表无界增长、供应商证据永不投影。
//
// 负控（这条用例有牙）：把回落去掉 ⇒ drain 返回批量错误 ⇒ 本用例红。
func TestAttemptOutboxBatchFailureFallsBackToPerRow(t *testing.T) {
	requireAttemptJournal(t)
	ctx := context.Background()
	transient := errors.New("batch projection interrupted")
	var perRowCalls int
	o, err := openAttemptOutbox(ctx, filepath.Join(t.TempDir(), "queue.db"), sqlite.OpenJournal, func(context.Context, attemptEvent) error {
		perRowCalls++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	for _, id := range []string{"a", "b"} {
		if err := o.MarkDispatched(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	o.applyBatch = func(context.Context, []attemptEvent) error { return transient }

	n, err := o.drain(ctx)
	if err != nil {
		t.Fatalf("batch failure must fall back to the per-row path, got err=%v", err)
	}
	if n != 2 {
		t.Fatalf("fallback must make progress: drained=%d want=2", n)
	}
	if perRowCalls != 2 {
		t.Fatalf("fallback must project row by row: calls=%d want=2", perRowCalls)
	}
	var pending int
	if err = o.journal.QueryRow("SELECT count(*) FROM attempt_events WHERE rejected_reason IS NULL").Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("fallback succeeded ⇒ rows must be acknowledged: pending=%d err=%v", pending, err)
	}
}

// 批量投影的预算必须随条数线性增长（否则同等工作量的预算被砍到 1/N）。
func TestBatchProjectionBudgetScalesWithBatchSize(t *testing.T) {
	if got := batchProjectionBudget(1); got != 3*time.Second {
		t.Fatalf("single-event budget = %v want 3s", got)
	}
	if got := batchProjectionBudget(8); got != 24*time.Second {
		t.Fatalf("8-event budget = %v want 24s", got)
	}
	if got := batchProjectionBudget(64); got != 30*time.Second {
		t.Fatalf("64-event budget = %v want the 30s ceiling", got)
	}
}
