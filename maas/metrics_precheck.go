package maas

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// metrics_precheck.go —— 余额预检决策指标（2026-12-16 多级额度核实修复，缺口 #10）。
//
// 原先租户级（PreCheckBalance*）与组织/用户级（PreCheckWalletBalance）预检
// 只写 slog / billing_precheck_log，没有任何 Prometheus 指标 ⇒ 预检拦截率、
// fail-open 频率、block/warn 分布都不可观测。
//
// 基数控制：标签只用固定枚举（scope = tenant|org|user；policy =
// allow|warn|block|skipped；decision = allow|reject），**不带 tenant_id**
// ⇒ 序列数有界，不触碰 tenant series cap 问题。
var (
	precheckDecisionsTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "maas_precheck_decisions_total",
			Help: "Total number of balance precheck decisions by scope, policy and decision",
		},
		[]string{"scope", "policy", "decision"},
	)
	precheckFailOpenTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "maas_precheck_fail_open_total",
			Help: "Total number of balance precheck fail-open outcomes (query failed / layer absent) by scope",
		},
		[]string{"scope", "reason"},
	)
)

// recordPrecheckDecision 记录一次预检判定结果（allow/reject 双值 + policy）。
func recordPrecheckDecision(scope string, d *BillingDecision) {
	if d == nil {
		return
	}
	decision := "allow"
	if !d.Allow {
		decision = "reject"
	}
	policy := d.Policy
	if policy == "" {
		policy = "unknown"
	}
	precheckDecisionsTotal.WithLabelValues(scope, policy, decision).Inc()
}

// recordPrecheckFailOpen 记录一次 fail-open（查询失败 / 钱包行缺失）。
// reason 只允许固定短词（query_failed / wallet_absent / layer_absent）。
func recordPrecheckFailOpen(scope, reason string) {
	precheckFailOpenTotal.WithLabelValues(scope, reason).Inc()
}
