package bg

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/observability/alertrouter"
)

// TestStalenessLastRequestSurfaceIsSessionFamilyWithProbeExclusion 是
// 2026-10-18 24h 审计轮那道门的 **890 后继**。
//
// 原门钉的是「staleness 的 lastRequest 源不得含 session_turns」——前提是
// **存在一条非 session 的请求面**（v1-only 视图
// request_logs_with_current_month_without_request_class_due_at），靠它把
// 停写期探针写的那批行挡在外面（实测假阳性 22h+）。
//
// ★ 2026-10-20（迁移 890，v1 族退役）：那个 v1-only 视图随 890 一起被 DROP
// ⇒ **只剩一个请求面** ⇒ 「换一个族」这条路不存在了 ⇒ 挡探针必须**显式**做。
// ⇒ 本门改成钉那条**等价纪律的新形态**：源是会话族热腿，**且** 查询带会话族
// 探针排除谓词（origin_stage / task_type / origin_actor 三臂）。
func TestStalenessLastRequestSurfaceIsSessionFamilyWithProbeExclusion(t *testing.T) {
	src := checkStalenessLastRequestSurface
	// 源必须是会话族**热腿**：窗口只有 5 分钟，而会话族热腿保留期 7 天
	// ⇒ 窗内的行必然还在热表里，冷腿不可能持有更新的行。
	if !strings.Contains(src, "public.session_turns_hot") {
		t.Fatalf("checkStalenessLastRequestSurface 必须读会话族热腿；got:\n%s", src)
	}
	// 只读冷父表会漏掉**最新** 5 分钟的活动（写方只写 hot，冷行由 promote
	// 异步搬走，边界随 promote 节奏移动）。
	// ⚠ 边界匹配："public.session_turns t" 与 "public.session_turns_hot t"
	// 不是同一条（hot 腿里 "session_turns" 后面跟的是 "_hot"）⇒ 不会误判。
	if strings.Contains(src, "public.session_turns t") {
		t.Fatalf("checkStalenessLastRequestSurface 只读会话族冷父表会漏掉最新 5 分钟的活动；got:\n%s", src)
	}
	// 不得引用已退役的 v1 族（890 已 DROP ⇒ 整条语句 42P01）。
	if strings.Contains(src, "_request_logs") {
		t.Fatalf("checkStalenessLastRequestSurface 不得引用退役的 v1 族；got:\n%s", src)
	}

	// 探针排除谓词是**必需**的，不是锦上添花：v1-only 腿原来顺带把探针流量
	// 挡在了外面（停写期会话族照写的那批行是探针写的 ⇒ 假阳性），890 之后
	// 只有一个请求面，必须显式排探针才能保住同一条纪律。
	monSrc := mustReadSourceBg(t, "candidate_failure_monitor.go")
	const anchor = "func (m *CandidateFailureMonitor) checkStaleness("
	i := strings.Index(monSrc, anchor)
	if i < 0 {
		t.Fatal("checkStaleness not found in candidate_failure_monitor.go")
	}
	body := monSrc[i:]
	if j := strings.Index(body, "\nfunc "); j >= 0 {
		body = body[:j]
	}
	if !strings.Contains(body, `fmt.Sprintf(probeTrafficExclusionPredicateSession, "rl", "rl", "rl")`) {
		t.Errorf("checkStaleness 必须带会话族探针排除谓词（否则探针流量会让 staleness 假阳性）：\n%s", body)
	}
	// 正向对照：这条谓词真的在排除探针（三条臂都在），而不是恒真。
	// ⚠ 没有这一条，上面那句「必须带谓词」会被「带了个空壳」骗过去。
	rendered := fmt.Sprintf(probeTrafficExclusionPredicateSession, "rl", "rl", "rl")
	for _, arm := range []string{"rl.origin_stage", "rl.task_type", "rl.origin_actor"} {
		if !strings.Contains(rendered, arm) {
			t.Errorf("会话族探针排除谓词缺 %s 臂：%s", arm, rendered)
		}
	}
}

func TestFailureLogIsStale(t *testing.T) {
	now := time.Date(2026, time.July, 14, 1, 0, 0, 0, time.UTC)
	fresh := now.Add(-5 * time.Minute)
	old := now.Add(-time.Hour)

	tests := []struct {
		name        string
		lastFailure *time.Time
		lastRequest *time.Time
		want        bool
	}{
		{name: "quiet gateway does not alert", lastFailure: &old, lastRequest: nil, want: false},
		{name: "recent failure log is healthy", lastFailure: &fresh, lastRequest: &fresh, want: false},
		{name: "old failure log is stale", lastFailure: &old, lastRequest: &fresh, want: true},
		{name: "missing failure log is stale during traffic", lastFailure: nil, lastRequest: &fresh, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := failureLogIsStale(tt.lastFailure, tt.lastRequest, now, 30*time.Minute); got != tt.want {
				t.Fatalf("failureLogIsStale() = %v, want %v", got, tt.want)
			}
		})
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// 回归测试（2026-12-20 12h 审计轮）：失败告警必须能到达外部告警通道
// ─────────────────────────────────────────────────────────────────────────────

// TestCandidateFailureMonitorDeliversToAlertRouter —— ★ 失败告警必须真的投出去 ★
//
// ★ 原缺陷（登记项 F-3）：★ 外部告警路由整条链在生产上是死代码——
// ★ notifyRuntimeAlert 与 SetAlertRouter 均无 caller ⇒ ★ 凭据级失败尖峰
// ★ 只进日志与单一 webhook ⇒ ★ 值班同学收不到外部通知。
func TestCandidateFailureMonitorDeliversToAlertRouter(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	router := alertrouter.New(alertrouter.Config{
		Enabled: true,
		Channels: []alertrouter.ChannelConfig{
			{Name: "wh", Type: alertrouter.ChannelWebhook, Enabled: true, WebhookURL: srv.URL},
		},
	})
	m := &CandidateFailureMonitor{alertRouter: router}
	m.fireAlert(CandidateFailureAlert{
		CredentialID: 7, ProviderID: 3, RawModelName: "gpt-x", ErrorKind: "upstream_5xx",
		Count: 42, DistinctCodes: 2, WindowSec: 300,
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if hits.Load() > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if hits.Load() == 0 {
		t.Fatal("failure alert was not delivered to the external alert router")
	}
}

// TestCandidateFailureMonitorNilRouterStaysNoOp —— ★ 未接 router 时行为不变 ★
func TestCandidateFailureMonitorNilRouterStaysNoOp(t *testing.T) {
	m := &CandidateFailureMonitor{}
	m.fireAlert(CandidateFailureAlert{CredentialID: 1, RawModelName: "m", ErrorKind: "e", Count: 5})
	if len(m.RecentAlerts()) != 1 {
		t.Fatalf("the in-memory alert ring buffer must still be filled: %+v", m.RecentAlerts())
	}
}
