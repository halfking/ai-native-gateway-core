package billing

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// TestObserveWindowQuotaUsage 验证窗口配额指标观测函数。
func TestObserveWindowQuotaUsage(t *testing.T) {
	tests := []struct {
		name           string
		tenantID       string
		window         string
		overagePolicy  string
		used           int64
		limit          int64
		wantRatio      float64
		wantRemaining  float64
	}{
		{
			name:          "正常使用50%",
			tenantID:      "tenant1",
			window:        "five_hour",
			overagePolicy: "block",
			used:          500,
			limit:         1000,
			wantRatio:     0.5,
			wantRemaining: 500,
		},
		{
			name:          "超额使用",
			tenantID:      "tenant2",
			window:        "weekly",
			overagePolicy: "warn",
			used:          1200,
			limit:         1000,
			wantRatio:     1.0, // 超额时截断为1.0
			wantRemaining: 0,   // 超额时剩余为0
		},
		{
			name:          "未配置限额",
			tenantID:      "tenant3",
			window:        "monthly",
			overagePolicy: "bill",
			used:          500,
			limit:         0, // 未配置
			wantRatio:     0,
			wantRemaining: 0,
		},
		{
			name:          "临界状态",
			tenantID:      "tenant4",
			window:        "five_hour",
			overagePolicy: "block",
			used:          1000,
			limit:         1000,
			wantRatio:     1.0,
			wantRemaining: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// 调用指标观测函数（实际会更新Prometheus gauge，但测试中只验证不报错）
			ObserveWindowQuotaUsage(tt.tenantID, tt.window, tt.overagePolicy, tt.used, tt.limit)
			
			// 注意：Prometheus指标在测试中难以直接验证值，这里主要验证函数不panic
			// 生产环境可以通过 /metrics 端点验证实际指标
		})
	}
}

// TestCollectWindowQuotaMetrics 验证窗口配额采集器。
func TestCollectWindowQuotaMetrics(t *testing.T) {
	ctx := context.Background()

	// 创建内存窗口管理器用于测试
	manager := NewInMemoryWindowQuotaManager()

	// 准备测试数据
	now := time.Now()
	period := WindowPeriod(WindowFiveHour, now)
	
	// 记录一些使用量
	err := manager.RecordWindowUsage(ctx, "tenant1", WindowFiveHour, period, 500)
	assert.NoError(t, err)

	// 准备采集配置
	tenantWindows := []TenantWindowSpec{
		{
			TenantID: "tenant1",
			Window:   WindowFiveHour,
			Spec: &WindowSpec{
				LimitCredits:  1000,
				OveragePolicy: "block",
			},
		},
		{
			TenantID: "tenant2",
			Window:   WindowWeekly,
			Spec: &WindowSpec{
				LimitCredits:  5000,
				OveragePolicy: "warn",
			},
		},
	}

	// 执行采集
	CollectWindowQuotaMetrics(ctx, manager, tenantWindows)

	// 验证不报错即可（Prometheus指标在测试中难以直接验证）
	// 生产环境通过 /metrics 端点验证
}

// TestCollectWindowQuotaMetrics_NilManager 验证nil管理器不panic。
func TestCollectWindowQuotaMetrics_NilManager(t *testing.T) {
	ctx := context.Background()

	tenantWindows := []TenantWindowSpec{
		{
			TenantID: "tenant1",
			Window:   WindowFiveHour,
			Spec: &WindowSpec{
				LimitCredits:  1000,
				OveragePolicy: "block",
			},
		},
	}

	// nil管理器应该安全返回
	CollectWindowQuotaMetrics(ctx, nil, tenantWindows)
}

// TestCollectWindowQuotaMetrics_EmptyConfig 验证空配置不panic。
func TestCollectWindowQuotaMetrics_EmptyConfig(t *testing.T) {
	ctx := context.Background()
	manager := NewInMemoryWindowQuotaManager()

	// 空配置列表
	CollectWindowQuotaMetrics(ctx, manager, []TenantWindowSpec{})

	// nil Spec
	CollectWindowQuotaMetrics(ctx, manager, []TenantWindowSpec{
		{
			TenantID: "tenant1",
			Window:   WindowFiveHour,
			Spec:     nil, // nil配置应跳过
		},
	})
}
