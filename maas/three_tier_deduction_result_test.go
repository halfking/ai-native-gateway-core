package maas

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestThreeTierDeductionResult_DistinguishesFullFromDegraded —— R-L463-4（2026-12-23 L466）。
//
// 旧口径：事务提交即记 `maas_three_tier_deduction_total{result="success"}` ⇒
// 「三层齐全」与「降级后只扣租户层/两层」在指标上不可区分（211 实测 success=2 中
// 有 1 次是 resolve_failed 的降级提交）。新口径：
//   - 三层（tenant + org + user）全扣 ⇒ success
//   - 提交但缺任一层 ⇒ degraded（缺失原因仍计入 degradation_total 的 reason）
func TestThreeTierDeductionResult_DistinguishesFullFromDegraded(t *testing.T) {
	cases := []struct {
		name string
		rec  *threeTierCreditsRecorder
		want string
	}{
		{"三层齐全", &threeTierCreditsRecorder{tenant: true, org: true, user: true}, "success"},
		{"缺用户层（用户钱包不存在）", &threeTierCreditsRecorder{tenant: true, org: true}, "degraded"},
		{"缺组织层（组织钱包不存在或 resolve 失败）", &threeTierCreditsRecorder{tenant: true, org: false, user: true}, "degraded"},
		{"用户不存在（只扣租户层）", &threeTierCreditsRecorder{tenant: true}, "degraded"},
		{"一层都没记", &threeTierCreditsRecorder{}, "degraded"},
		{"rec 为空", nil, "degraded"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, threeTierDeductionResult(tc.rec))
		})
	}
}

// TestThreeTierDeductionResult_SourceGate —— 源码门：扣减完成处必须走
// threeTierDeductionResult(rec)，不得退回硬编码 "success"（否则 R-L463-4 静默回退）。
func TestThreeTierDeductionResult_SourceGate(t *testing.T) {
	src, err := os.ReadFile("deduct_three_tier.go")
	if err != nil {
		t.Fatalf("读取 deduct_three_tier.go 失败：%v", err)
	}
	body := string(src)
	if !strings.Contains(body, `threeTierDeductionResult(rec)`) {
		t.Error(`扣减完成处必须用 threeTierDeductionResult(rec) 计算 result 标签` +
			`（旧写法直接记 "success" 会把降级提交记成 success）`)
	}
	if !strings.Contains(body, `recordThreeTierDeduction(tenantID, result)`) {
		t.Error(`扣减完成处必须把 threeTierDeductionResult 的结果传给 recordThreeTierDeduction`)
	}
	if strings.Contains(body, `recordThreeTierDeduction(tenantID, "success")`) {
		t.Error(`不得再出现硬编码 recordThreeTierDeduction(tenantID, "success")` +
			`⇒ 三层齐全与降级提交将不可区分`)
	}
}
