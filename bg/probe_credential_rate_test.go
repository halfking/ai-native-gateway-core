package bg

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// ★ 2026-12-21（审计轮 · L448）★
//
// 钉测目标：凭据级探针速率闸必须在**提交点**咬住（211 实测：SQL 侧闸
// 对上千模型对的凭据没咬住 ⇒ 每 5 分钟窗口 278 次提交 vs 闸值 20）。

// TestProbeCredentialRateLimiter_CapsSubmissionsInWindow —— 窗口内提交不得超过 cap。
func TestProbeCredentialRateLimiter_CapsSubmissionsInWindow(t *testing.T) {
	l := newProbeCredentialRateLimiter()
	base := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	now := base
	l.now = func() time.Time { return now }

	for i := 0; i < 5; i++ {
		if !l.allow(42, 5, time.Minute) {
			t.Fatalf("第 %d 次提交应被放行（cap=5）", i+1)
		}
	}
	if l.allow(42, 5, time.Minute) {
		t.Fatalf("第 6 次提交应被拒（cap=5）")
	}
	if got := l.count(42, time.Minute); got != 5 {
		t.Fatalf("窗口内计数应仍为 5（被拒的不记笔），实测 %d", got)
	}
}

// TestProbeCredentialRateLimiter_WindowExpiry —— 窗口滑出后恢复放行。
func TestProbeCredentialRateLimiter_WindowExpiry(t *testing.T) {
	l := newProbeCredentialRateLimiter()
	base := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	now := base
	l.now = func() time.Time { return now }

	for i := 0; i < 3; i++ {
		l.allow(7, 3, 5*time.Minute)
	}
	if l.allow(7, 3, 5*time.Minute) {
		t.Fatalf("第 4 次应被拒（cap=3）")
	}
	// 窗口滑出：再过 5 分钟 + 1ns
	now = base.Add(5*time.Minute + time.Nanosecond)
	if !l.allow(7, 3, 5*time.Minute) {
		t.Fatalf("窗口滑出后应恢复放行")
	}
}

// TestProbeCredentialRateLimiter_PerCredentialIsolation —— 凭据之间互不影响。
func TestProbeCredentialRateLimiter_PerCredentialIsolation(t *testing.T) {
	l := newProbeCredentialRateLimiter()
	now := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }

	for i := 0; i < 2; i++ {
		l.allow(1, 2, time.Minute)
	}
	if l.allow(1, 2, time.Minute) {
		t.Fatalf("凭据 1 第 3 次应被拒（cap=2）")
	}
	if !l.allow(2, 2, time.Minute) {
		t.Fatalf("凭据 2 的配额不应受凭据 1 影响")
	}
}

// TestProbeSourceIsBulk —— 只有批量来源受闸；需求信号与人工动作不受闸。
func TestProbeSourceIsBulk(t *testing.T) {
	for _, src := range []string{"periodic", "credential_recovery", "selfcheck"} {
		if !probeSourceIsBulk(src) {
			t.Fatalf("来源 %q 应属批量来源（受速率闸）", src)
		}
	}
	for _, src := range []string{"request_failure", "admin", "manual", "", "sync_request"} {
		if probeSourceIsBulk(src) {
			t.Fatalf("来源 %q 不应属批量来源（需求信号/人工动作不受闸）", src)
		}
	}
}

// TestDeferCredentialRateGatedRowSQL_OnlyMovesDueRows —— 延后只碰已到期/临近到期的行。
//
// ★ 上界条件（next_retry_at <= now()+horizon）是 load-bearing ★：
// 它保证健康停泊（30 天）与阶梯中的未来排期不被推后。
func TestDeferCredentialRateGatedRowSQL_OnlyMovesDueRows(t *testing.T) {
	sql := deferCredentialRateGatedRowSQL()
	for _, want := range []string{
		"SET next_retry_at = now() + $3::interval",
		"WHERE credential_id = $1",
		"AND raw_model_name = $2",
		"AND paused = FALSE",
		"AND next_retry_at <= now() + $3::interval",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("延后 SQL 缺少片段 %q", want)
		}
	}
	// 只动排期面：不碰连续失败计数与错误码列。
	for _, forbidden := range []string{"consecutive_failures", "last_err_code"} {
		if strings.Contains(sql, forbidden) {
			t.Fatalf("延后 SQL 不得触碰执行面列 %q", forbidden)
		}
	}
}

// rateGateExecStub 记录被执行的排期 SQL 与参数。
type rateGateExecStub struct {
	calls int
	sql   string
	args  []any
}

func (s *rateGateExecStub) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	s.calls++
	s.sql = sql
	s.args = args
	return pgconn.CommandTag{}, nil
}

// TestDeferCredentialRateGatedRow_ExecutesScheduleOnlyUpdate —— 挡下后要写排期面。
//
// ★ 不写的话泵会在同一批行上空转（队头阻塞饿死其它凭据的探针）★。
func TestDeferCredentialRateGatedRow_ExecutesScheduleOnlyUpdate(t *testing.T) {
	stub := &rateGateExecStub{}
	w := &NodeProbeWorker{stateExecDB: stub}
	w.deferCredentialRateGatedRow(context.Background(), 42, "glm-5.3-flash")
	if stub.calls != 1 {
		t.Fatalf("应执行 1 次排期延后，实测 %d", stub.calls)
	}
	if stub.args[0] != 42 || stub.args[1] != "glm-5.3-flash" {
		t.Fatalf("排期延后参数错误：%v", stub.args)
	}
	if got, ok := stub.args[2].(string); !ok || got != "300 seconds" {
		t.Fatalf("延后窗口应为 300 秒（nodeProbeCredentialRateWindow），实测 %v", stub.args[2])
	}
}

// TestCredentialRateLimiter_LazyInitOnZeroValueWorker —— 零值 worker 也要能拿到闸。
func TestCredentialRateLimiter_LazyInitOnZeroValueWorker(t *testing.T) {
	w := &NodeProbeWorker{}
	l := w.credentialRateLimiter()
	if l == nil {
		t.Fatalf("零值 worker 应惰性初始化出速率闸")
	}
	if !l.allow(1, 1, time.Minute) {
		t.Fatalf("首次提交应放行")
	}
	if l.allow(1, 1, time.Minute) {
		t.Fatalf("第二次提交应被拒")
	}
	// 两次调用拿到同一个实例（否则计数会被重置）
	if w.credentialRateLimiter() != l {
		t.Fatalf("速率闸应为同一实例")
	}
}

// TestSubmitViaQueueSourceCredentialRateGateCapsBulkSubmissions —— 提交点必须咬住。
//
// ★ 这是本轮修复的**行为边界** ★：同一凭据在窗口内批量提交超过 cap 时，
// 第 cap+1 次**不得入队**（inserted=false、无错误）；
// 而人工来源（admin）不受闸影响。
func TestSubmitViaQueueSourceCredentialRateGateCapsBulkSubmissions(t *testing.T) {
	w, calls := newGateTestWorker(func(int) (int64, bool, error) { return 1, true, nil })

	for i := 0; i < nodeProbeCredentialRateCap; i++ {
		inserted, err := w.submitViaQueueSource(99, "glm-x", "", "", "periodic")
		if err != nil {
			t.Fatalf("第 %d 次批量提交不应报错：%v", i+1, err)
		}
		if !inserted {
			t.Fatalf("第 %d 次批量提交应入队（cap 内）", i+1)
		}
	}
	if *calls != nodeProbeCredentialRateCap {
		t.Fatalf("cap 内应恰好入队 %d 次，实测 %d", nodeProbeCredentialRateCap, *calls)
	}

	// 第 cap+1 次：被凭据级速率闸挡下（不入队、不报错）。
	inserted, err := w.submitViaQueueSource(99, "glm-x", "", "", "periodic")
	if err != nil {
		t.Fatalf("速率闸挡下应是业务跳过（无错误），实测 %v", err)
	}
	if inserted {
		t.Fatalf("超出 cap 的批量提交不得入队")
	}
	if *calls != nodeProbeCredentialRateCap {
		t.Fatalf("速率闸挡下时不得再入队，实测入队次数 %d", *calls)
	}

	// 人工来源不受闸。
	inserted, err = w.submitViaQueueSource(99, "glm-y", "", "", "admin")
	if err != nil {
		t.Fatalf("人工来源不应报错：%v", err)
	}
	if !inserted {
		t.Fatalf("人工来源不应被凭据级速率闸挡住")
	}
}

// TestSubmitViaQueueSourceCredentialRateGateIsPerCredential —— 闸按凭据隔离。
func TestSubmitViaQueueSourceCredentialRateGateIsPerCredential(t *testing.T) {
	w, calls := newGateTestWorker(func(int) (int64, bool, error) { return 1, true, nil })

	for i := 0; i < nodeProbeCredentialRateCap; i++ {
		w.submitViaQueueSource(1, "glm-x", "", "", "periodic")
	}
	inserted, err := w.submitViaQueueSource(2, "glm-x", "", "", "periodic")
	if err != nil || !inserted {
		t.Fatalf("其它凭据不应受影响：inserted=%v err=%v", inserted, err)
	}
	if *calls != nodeProbeCredentialRateCap+1 {
		t.Fatalf("实测入队次数 %d，期望 %d", *calls, nodeProbeCredentialRateCap+1)
	}
}
