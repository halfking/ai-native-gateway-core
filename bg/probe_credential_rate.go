package bg

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// ★★ 2026-12-21（审计轮 · L448）：**凭据级探针速率闸在提交点做实** ★★
//
// ★ 为什么需要这一层（★ 211 生产只读实测 ★）★
//
//	L445 轮加的「凭据级速率闸」（nodeProbeCredentialRateCap=20 / 5min，
//	recoveryCredentialRateCap=20 / 5min）判据是「node_probe_runs 里该凭据
//	最近窗口内**真发过几轮**」⇒ 它以**每行相关子查询**的形式写在
//	pumpDueStatesSQL 里 ⇒ **同一轮里正在被选中的行不计入已发轮数**
//	⇒ 对「上千个模型对」的凭据，闸在生产**根本没咬住**。
//
//	★ 211 实测（2026-12-21 04:5x–05:2x CST，只读）★
//	· 凭据 99023：1279 个模型对；node_probe_runs 近 3 小时 **3360 轮**
//	  ⇒ 折合 **每 5 分钟窗口约 98 轮**（闸值 20 ⇒ 超 4.9 倍）；
//	· 提交日志（node_probe_worker: submit via queue）近 1 小时 **6448 次**，
//	  其中该凭据 **3334 次** ⇒ 折合 **每 5 分钟窗口约 278 次**（超 14 倍）；
//	· 归因：放大主源是**泵路径**（提交 6448）而非恢复路径（116）。
//	· 后果：探针自己把该凭据的上游打成 429 ⇒ 该凭据 **340 个绑定**进入
//	  probe_http_429 冷却 ⇒ 请求侧**半开兜底** 2 小时触发 **377 次**、
//	  其中 **75%** 仍落到这个凭据 ⇒ **429 自我放大闭环**（上游限额按
//	  API key 计，冷却→半开→再打同一上游）。
//
// ★ 这一层做什么 ★
//
//	把速率闸落到**提交点**（所有自动探针入队的唯一收口
//	`NodeProbeWorker.submitViaQueueSource`）：
//	进程内滑动窗口**按凭据**计数 ⇒ 闸在「本轮之内」就能咬住，
//	不再依赖 DB 里**滞后**的执行面计数。
//
// ★ 只挡批量来源（periodic / selfcheck）★
//
//	★ request_failure（真实业务失败触发）与 admin（人工）**不挡** ★
//	  —— 前者是需求信号、后者是显式动作；两者都已由**对级**闸
//	    （request_failure_min_gap_seconds）节流。
//	  挡掉它们会把「业务失败要尽快复检」的语义换成本轮的批量节流，
//	  属于用批量策略覆盖需求信号 ⇒ 不做。
//
// ★ 挡下时把该对的 next_retry_at 往后推一个窗口 ★
//
//	⇒ 泵不会在同一批行上空转（否则队头阻塞会饿死其它凭据的探针）；
//	⇒ 该对**仍留在库里**、下个窗口自然到期 ⇒ **恢复语义不变**
//	  （与 deferScopeSkippedRow 的处理形状一致：只动排期面，
//	  不碰 consecutive_failures / last_err_code / paused）。

// probeCredentialRateLimiter 是按凭据计数的进程内滑动窗口闸。
//
// ★ 为什么用进程内计数而不是 SQL 侧计数 ★
//
//	SQL 侧计数的天然缺陷是「本轮已选中的行不计入」⇒ 闸在单轮内不咬合；
//	而放大恰恰发生在**一轮之内**（一台泵一次就能挑出上千个到期对）。
//	进程内计数在**决定要不要提交的那一刻**记一笔 ⇒ 同一轮里第 N+1 次
//	提交立刻被拒 ⇒ 闸真正生效。
type probeCredentialRateLimiter struct {
	mu     sync.Mutex
	events map[int][]time.Time
	// now 是时间源（测试可注入）。
	now func() time.Time
}

func newProbeCredentialRateLimiter() *probeCredentialRateLimiter {
	return &probeCredentialRateLimiter{
		events: map[int][]time.Time{},
		now:    time.Now,
	}
}

// allow 判断该凭据在最近一个窗口内是否还有配额。
//
// ★ 语义 ★：有配额 ⇒ 记一笔并放行；无配额 ⇒ 拒绝（不记笔）。
func (l *probeCredentialRateLimiter) allow(credID int, cap int, window time.Duration) bool {
	if l == nil || cap <= 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	cutoff := now.Add(-window)

	kept := make([]time.Time, 0, len(l.events[credID]))
	for _, ts := range l.events[credID] {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= cap {
		l.events[credID] = kept
		return false
	}
	l.events[credID] = append(kept, now)
	return true
}

// count 返回该凭据最近窗口内的已提交次数（测试与观测用）。
func (l *probeCredentialRateLimiter) count(credID int, window time.Duration) int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	cutoff := l.now().Add(-window)
	n := 0
	for _, ts := range l.events[credID] {
		if ts.After(cutoff) {
			n++
		}
	}
	return n
}

// reset 清空计数（测试用）。
func (l *probeCredentialRateLimiter) reset() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = map[int][]time.Time{}
}

// probeSourceIsBulk 判断该来源是否属于「批量自动探针」。
//
// ★ 批量来源 = 泵路径（periodic）、恢复路径（credential_recovery）
//
//	  与自检批处理（selfcheck）★
//		—— 它们的扇出量与「有多少个到期对」成正比 ⇒ 正是放大源。
//		★ request_failure / admin 不是批量来源 ★（见文件头注释）。
func probeSourceIsBulk(source string) bool {
	switch source {
	case "periodic", "credential_recovery", "selfcheck":
		return true
	default:
		return false
	}
}

// nodeProbeCredentialRateGateTotal 统计被凭据级速率闸挡下的提交。
var nodeProbeCredentialRateGateTotal = promauto.NewCounterVec(
	prometheus.CounterOpts{
		Name: "llmgw_node_probe_credential_rate_gate_total",
		Help: "Probe submissions skipped by the per-credential probe rate gate, by source and reason.",
	},
	[]string{"source", "reason"},
)

// deferCredentialRateGatedRowSQL 是速率闸挡下后的**排期面**延后。
//
// ★ 与 deferScopeSkippedRowSQL 同形 ★：只推 next_retry_at，
// 不碰 consecutive_failures / last_err_code / paused（那是探针执行层的语义）。
// ★ 上界条件（next_retry_at <= now()+horizon）load-bearing ★：
// 只推「已到期或即将到期」的行 ⇒ 绝不碰健康停泊（30 天）与阶梯中的未来排期。
func deferCredentialRateGatedRowSQL() string {
	return `
		UPDATE node_probe_state
		SET next_retry_at = now() + $3::interval,
		    updated_at = now()
		WHERE credential_id = $1
		  AND raw_model_name = $2
		  AND paused = FALSE
		  AND next_retry_at <= now() + $3::interval
	`
}

// deferCredentialRateGatedRow 把被速率闸挡下的对推后一个窗口。
//
// ★ best-effort ★：失败不升级成提交错误（调用方已按 (false, nil) 语义返回），
// 最坏是下一轮泵再挑中它、再被挡一次（一次窗口的churn）。
func (w *NodeProbeWorker) deferCredentialRateGatedRow(ctx context.Context, credID int, model string) {
	exec := w.scheduleExec()
	if exec == nil {
		return
	}
	if ctx == nil || ctx.Err() != nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	tag, err := exec.Exec(runCtx, deferCredentialRateGatedRowSQL(),
		credID, model, fmt.Sprintf("%d seconds", int(nodeProbeCredentialRateWindow.Seconds())))
	if err != nil {
		slog.Warn("node_probe_worker: credential-rate schedule defer failed",
			"credential_id", credID, "model", model, "error", err)
		return
	}
	if tag.RowsAffected() > 0 {
		slog.Info("node_probe_worker: credential-level rate gate deferred row",
			"credential_id", credID, "model", model,
			"defer_seconds", int(nodeProbeCredentialRateWindow.Seconds()),
			"cap", nodeProbeCredentialRateCap)
	}
}

// credentialRateLimiter 返回该 worker 的凭据级速率闸（惰性初始化 ⇒ 零值 worker 也安全）。
func (w *NodeProbeWorker) credentialRateLimiter() *probeCredentialRateLimiter {
	if w == nil {
		return nil
	}
	w.credRateMu.Lock()
	defer w.credRateMu.Unlock()
	if w.credRate == nil {
		w.credRate = newProbeCredentialRateLimiter()
	}
	return w.credRate
}
