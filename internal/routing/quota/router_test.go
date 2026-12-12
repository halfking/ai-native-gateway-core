package quota

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestScoreSuppliers_SingleTokenPlan 验证单一 tokenplan 供应商的评分。
func TestScoreSuppliers_SingleTokenPlan(t *testing.T) {
	mock := NewMockSupplierQuotaAggregator()
	// 只保留 openai（tokenplan 有 50% 剩余额度）
	mock.Statuses = []SupplierQuotaStatus{mock.Statuses[0]}

	router := NewDefaultQuotaAwareRouter(mock)
	ctx := context.Background()
	tenantID := "test-tenant-001"
	candidates := []string{"openai"}

	scored, err := router.ScoreSuppliers(ctx, tenantID, candidates)

	require.NoError(t, err)
	assert.Len(t, scored, 1)

	// openai 应该有高分（tokenplan 有剩余额度）
	assert.Equal(t, "openai", scored[0].SupplierID)
	assert.Greater(t, scored[0].Score, 0.8, "tokenplan with quota should score > 0.8")
	assert.Contains(t, scored[0].Reason, "quota remaining")
	assert.NotNil(t, scored[0].QuotaStatus)
}

// TestScoreSuppliers_MultipleTokenPlans 验证多个 tokenplan 供应商按剩余额度排序。
func TestScoreSuppliers_MultipleTokenPlans(t *testing.T) {
	mock := NewMockSupplierQuotaAggregator()
	// openai: 50% 剩余，anthropic: 超额（120%）
	mock.Statuses = []SupplierQuotaStatus{mock.Statuses[0], mock.Statuses[1]}

	router := NewDefaultQuotaAwareRouter(mock)
	ctx := context.Background()
	tenantID := "test-tenant-001"
	candidates := []string{"openai", "anthropic"}

	scored, err := router.ScoreSuppliers(ctx, tenantID, candidates)

	require.NoError(t, err)
	assert.Len(t, scored, 2)

	// 排序：openai（有剩余）> anthropic（超额）
	assert.Equal(t, "openai", scored[0].SupplierID)
	assert.Equal(t, "anthropic", scored[1].SupplierID)
	assert.Greater(t, scored[0].Score, scored[1].Score)

	// openai 应该高分（> 0.8）
	assert.Greater(t, scored[0].Score, 0.8)
	assert.Contains(t, scored[0].Reason, "quota remaining")

	// anthropic 应该中等分（0.4-0.6）
	assert.InDelta(t, 0.5, scored[1].Score, 0.15)
	assert.Contains(t, scored[1].Reason, "over quota")
}

// TestScoreSuppliers_MixedMode 验证混合模式（tokenplan + PAYG）优先级。
func TestScoreSuppliers_MixedMode(t *testing.T) {
	mock := NewMockSupplierQuotaAggregator()
	// 包含所有 3 个供应商：openai（有额度）、anthropic（超额）、deepseek（PAYG）

	router := NewDefaultQuotaAwareRouter(mock)
	ctx := context.Background()
	tenantID := "test-tenant-001"
	candidates := []string{"openai", "anthropic", "deepseek"}

	scored, err := router.ScoreSuppliers(ctx, tenantID, candidates)

	require.NoError(t, err)
	assert.Len(t, scored, 3)

	// 优先级：openai（有剩余）> anthropic（超额）> deepseek（PAYG）
	assert.Equal(t, "openai", scored[0].SupplierID)
	assert.Equal(t, "anthropic", scored[1].SupplierID)
	assert.Equal(t, "deepseek", scored[2].SupplierID)

	// 验证评分递减
	assert.Greater(t, scored[0].Score, scored[1].Score)
	assert.Greater(t, scored[1].Score, scored[2].Score)

	// 验证评分范围
	assert.Greater(t, scored[0].Score, 0.8, "tokenplan with quota")
	assert.InDelta(t, 0.5, scored[1].Score, 0.15, "tokenplan over quota")
	assert.Less(t, scored[2].Score, 0.3, "PAYG")
}

// TestScoreSuppliers_NoQuotaInfo 验证候选供应商没有配额信息时的处理。
func TestScoreSuppliers_NoQuotaInfo(t *testing.T) {
	mock := NewMockSupplierQuotaAggregator()
	mock.Statuses = []SupplierQuotaStatus{mock.Statuses[0]} // 只有 openai

	router := NewDefaultQuotaAwareRouter(mock)
	ctx := context.Background()
	tenantID := "test-tenant-001"
	candidates := []string{"openai", "unknown-supplier"}

	scored, err := router.ScoreSuppliers(ctx, tenantID, candidates)

	require.NoError(t, err)
	assert.Len(t, scored, 2)

	// openai 有配额信息，应该排第一
	assert.Equal(t, "openai", scored[0].SupplierID)
	assert.Greater(t, scored[0].Score, 0.8)

	// unknown-supplier 没有配额信息，视为 PAYG，低分
	assert.Equal(t, "unknown-supplier", scored[1].SupplierID)
	assert.Less(t, scored[1].Score, 0.3)
	assert.Contains(t, scored[1].Reason, "no quota info")
}

// TestScoreSuppliers_AggregatorError 验证 aggregator 返回错误时的处理。
func TestScoreSuppliers_AggregatorError(t *testing.T) {
	mock := NewMockSupplierQuotaAggregator()
	mock.Err = assert.AnError

	router := NewDefaultQuotaAwareRouter(mock)
	ctx := context.Background()
	tenantID := "test-tenant-001"
	candidates := []string{"openai"}

	scored, err := router.ScoreSuppliers(ctx, tenantID, candidates)

	require.Error(t, err)
	assert.Nil(t, scored)
	assert.Contains(t, err.Error(), "get quota statuses")
}

// TestScoreSuppliers_EmptyCandidates 验证候选列表为空时返回空结果。
func TestScoreSuppliers_EmptyCandidates(t *testing.T) {
	mock := NewMockSupplierQuotaAggregator()
	router := NewDefaultQuotaAwareRouter(mock)
	ctx := context.Background()
	tenantID := "test-tenant-001"
	candidates := []string{}

	scored, err := router.ScoreSuppliers(ctx, tenantID, candidates)

	require.NoError(t, err)
	assert.Empty(t, scored)
}
