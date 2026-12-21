package bg

import (
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// ★★ 2026-12-21（审计轮 · L456）：**恢复路径的入队面凭据级预算** ★★
//
// ★ 为什么需要这一层（★ 211 生产只读实测，build 3516/3517 ★）★
//
//	两条恢复路径每 30s 一次地把**候选对**交给探针队列：
//	  · recoverFreshDegradedBindings   —— LIMIT 30
//	  · reconcileStaleNodeProbeStates  —— LIMIT 50
//	对「上千个失败对」的凭据（211 实测凭据 99023：1184 个对 cf≥4、
//	其中 last_err_code=http_429 占 782、http_502 145、http_503 137）
//	⇒ ★ 单凭据每 tick 交 50 对、每 30s 一次 ⇒ **2000 次提交/小时** ★。
//
//	★ 这 2000 次提交里只有 ~240 次/小时能被入队面闸放行 ★
//	（nodeProbeCredentialRateCap=20 / 5min ⇒ 240/h）⇒ ★ **约 96% 被闸拒** ★
//	⇒ 每一次拒绝都要付一次 **node_probe_state 的 UPDATE**
//	（deferCredentialRateGatedRow 把该对推后一个窗口）
//	⇒ ★ 实测入队面闸挡下 960 次/小时（source=credential_recovery）★
//	⇒ ⇒ **闸成了唯一防线，而它每次拒绝都写一次库** ★
//	⇒ ⇒ 恢复路径在**上游已经饱和**的情况下仍在以 2000 次/小时的速度
//	      制造提交 ⇒ 闸只是把「探针放大」换成了「提交放大 ＋ 写放大」★。
//
// ★ 这一层做什么 ★
//
//	在**恢复路径自己这一层**加一把**同值同窗口**的凭据级预算：
//	· 预算内 ⇒ 照常提交（下游入队面闸会放行）；
//	· 预算外 ⇒ **不提交、也不写库**（该对留在表里，下个 tick 自然轮转到它）。
//
// ★ 口径不许裂 ★
//
//	★ 本层**直接复用** nodeProbeCredentialRateCap / nodeProbeCredentialRateWindow
//	  （20 / 5min）⇒ **不新造常量** ⇒ 三层（入队面 / 执行面 / 本层）
//	  永远是同一把锁的同一口径 ★
//	（执行面用 probeExecutionRateCap / probeExecutionRateWindow，
//	  值同为 20 / 5min —— 见 bg/probe_execution_rate.go）。
//
// ★ 为什么「跳过 + 不写库」不会饿死尾部的对（★ 轮转语义已核 ★）★
//
//	· reconcileStaleNodeProbeStates：ORDER BY nps.updated_at ASC NULLS FIRST
//	  ⇒ **最久没动过的先来**；被探过的对 updated_at 前移 ⇒ 退到队尾
//	  ⇒ ★ 被预算跳过的对留在队头 ⇒ 下一 tick 它们仍在最前面
//	  ⇒ ⇒ **不会饿死尾部的对**（被提交的退队尾，跳过的留在队头）。
//	· recoverFreshDegradedBindings：ORDER BY cmb.unavailable_at ASC
//	  ⇒ 同理：被探过的对会离开候选集（NOT EXISTS nps 未来排程）⇒ 轮转成立。
//
// ★ 与入队面闸的关系（★ 不是重复设闸 ★）★
//
//	入队面闸（bg/probe_credential_rate.go）在**提交点**判「本进程最近窗口
//	提交过几轮」；本层在**恢复路径的扇出源**判「本进程最近窗口准备交几对」。
//	★ 本层是入队面闸的**前置整形**：它把闸的拒绝率从 ~96% 降到 ~0，
//	  从而**消掉每次拒绝一次 UPDATE** 的写放大 ★
//	⇒ 最终的硬上限仍然是执行面闸（读共享 DB ⇒ 跨副本成立）★。

// recoverySubmitBudget 是恢复路径自己的**凭据级入队预算**（进程内滑动窗口）。
//
// ★ 与 probeCredentialRateLimiter 的区别 ★
//
//	probeCredentialRateLimiter 记的是「**已提交**」（闸在提交点判）；
//	recoverySubmitBudget 记的是「**准备提交**」（预算在扇出源判）。
//	两者值/窗口相同，但作用点不同：后者能把被拒的那部分**挡在写库之前**。
type recoverySubmitBudget struct {
	mu     sync.Mutex
	events map[int][]time.Time
	// now 是时间源（测试可注入）。
	now func() time.Time
}

func newRecoverySubmitBudget() *recoverySubmitBudget {
	return &recoverySubmitBudget{
		events: map[int][]time.Time{},
		now:    time.Now,
	}
}

// allow 判断该凭据在最近一个窗口内是否还有入队预算。
//
// ★ 语义 ★：有预算 ⇒ 记一笔并放行；无预算 ⇒ 拒绝（不记笔）。
//
// ★ nil ⇒ 放行（fail-open）★：预算读不到不该阻塞恢复。
func (b *recoverySubmitBudget) allow(credID int) bool {
	if b == nil {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.events == nil {
		b.events = map[int][]time.Time{}
	}
	now := b.now()
	cutoff := now.Add(-nodeProbeCredentialRateWindow)

	kept := make([]time.Time, 0, len(b.events[credID]))
	for _, ts := range b.events[credID] {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= nodeProbeCredentialRateCap {
		b.events[credID] = kept
		return false
	}
	b.events[credID] = append(kept, now)
	return true
}

// count 返回该凭据最近窗口内的已放行次数（测试与观测用）。
func (b *recoverySubmitBudget) count(credID int) int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	cutoff := b.now().Add(-nodeProbeCredentialRateWindow)
	n := 0
	for _, ts := range b.events[credID] {
		if ts.After(cutoff) {
			n++
		}
	}
	return n
}

// credentialRecoveryProbeBudgetTotal 统计恢复路径的入队预算裁决。
var credentialRecoveryProbeBudgetTotal = promauto.NewCounterVec(
	prometheus.CounterOpts{
		Name: "llmgw_credential_recovery_probe_budget_total",
		Help: "Recovery-path probe submissions admitted or skipped by the per-credential enqueue budget.",
	},
	[]string{"path", "outcome"},
)
