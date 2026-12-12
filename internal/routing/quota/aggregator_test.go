package quota

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pashagolub/pgxmock/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGetQuotaStatuses_Success 验证成功查询多个供应商的配额状态。
// 场景：租户有 3 个供应商（2 个 tokenplan + 1 个 PAYG）。
func TestGetQuotaStatuses_Success(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	agg := NewDefaultSupplierQuotaAggregator(mock)
	ctx := context.Background()
	tenantID := "tenant-001"

	// Mock 数据库查询结果
	rows := pgxmock.NewRows([]string{
		"tenant_id", "supplier_id", "billing_mode", "monthly_quota",
		"used_quota", "overage_rate", "last_updated",
	}).
		AddRow("tenant-001", "openai", "tokenplan", int64(1000000), int64(500000), 1.5, time.Now()).
		AddRow("tenant-001", "anthropic", "tokenplan", int64(500000), int64(600000), 2.0, time.Now()).
		AddRow("tenant-001", "deepseek", "payg", int64(0), int64(0), 0.0, time.Now())

	mock.ExpectQuery("SELECT (.+) FROM supplier_billing_aggregates WHERE tenant_id").
		WithArgs(tenantID).
		WillReturnRows(rows)

	// 执行查询
	statuses, err := agg.GetQuotaStatuses(ctx, tenantID)

	// 验证结果
	require.NoError(t, err)
	assert.Len(t, statuses, 3)

	// 验证 openai（tokenplan，有剩余额度）
	openai := statuses[0]
	assert.Equal(t, "openai", openai.SupplierID)
	assert.Equal(t, "tenant-001", openai.TenantID)
	assert.Equal(t, BillingModeTokenPlan, openai.BillingMode)
	assert.Equal(t, int64(1000000), openai.MonthlyQuota)
	assert.Equal(t, int64(500000), openai.UsedQuota)
	assert.Equal(t, int64(500000), openai.RemainingQuota) // 计算正确
	assert.Equal(t, 1.5, openai.OverageRate)
	assert.False(t, openai.IsOverQuota)

	// 验证 anthropic（tokenplan，超额）
	anthropic := statuses[1]
	assert.Equal(t, "anthropic", anthropic.SupplierID)
	assert.Equal(t, BillingModeTokenPlan, anthropic.BillingMode)
	assert.Equal(t, int64(500000), anthropic.MonthlyQuota)
	assert.Equal(t, int64(600000), anthropic.UsedQuota)
	assert.Equal(t, int64(0), anthropic.RemainingQuota) // 超额后剩余为 0
	assert.True(t, anthropic.IsOverQuota)               // 超额标记

	// 验证 deepseek（PAYG）
	deepseek := statuses[2]
	assert.Equal(t, "deepseek", deepseek.SupplierID)
	assert.Equal(t, BillingModePAYG, deepseek.BillingMode)
	assert.Equal(t, int64(0), deepseek.MonthlyQuota)
	assert.Equal(t, int64(0), deepseek.UsedQuota)
	assert.Equal(t, int64(0), deepseek.RemainingQuota)
	assert.False(t, deepseek.IsOverQuota) // PAYG 不会超额

	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestGetQuotaStatuses_EmptyResult 验证租户没有供应商时返回空切片。
func TestGetQuotaStatuses_EmptyResult(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	agg := NewDefaultSupplierQuotaAggregator(mock)
	ctx := context.Background()
	tenantID := "tenant-no-suppliers"

	// Mock 空结果
	rows := pgxmock.NewRows([]string{
		"tenant_id", "supplier_id", "billing_mode", "monthly_quota",
		"used_quota", "overage_rate", "last_updated",
	})

	mock.ExpectQuery("SELECT (.+) FROM supplier_billing_aggregates WHERE tenant_id").
		WithArgs(tenantID).
		WillReturnRows(rows)

	// 执行查询
	statuses, err := agg.GetQuotaStatuses(ctx, tenantID)

	// 验证结果
	require.NoError(t, err)
	assert.Empty(t, statuses) // 空切片，不是 nil

	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestGetQuotaStatuses_DatabaseError 验证数据库查询失败时返回错误。
func TestGetQuotaStatuses_DatabaseError(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	agg := NewDefaultSupplierQuotaAggregator(mock)
	ctx := context.Background()
	tenantID := "tenant-001"

	// Mock 数据库错误
	dbErr := errors.New("database connection failed")
	mock.ExpectQuery("SELECT (.+) FROM supplier_billing_aggregates WHERE tenant_id").
		WithArgs(tenantID).
		WillReturnError(dbErr)

	// 执行查询
	statuses, err := agg.GetQuotaStatuses(ctx, tenantID)

	// 验证结果
	require.Error(t, err)
	assert.Contains(t, err.Error(), "query quota statuses")
	assert.Nil(t, statuses)

	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestGetQuotaStatuses_ScanError 验证行扫描失败时返回错误。
func TestGetQuotaStatuses_ScanError(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	agg := NewDefaultSupplierQuotaAggregator(mock)
	ctx := context.Background()
	tenantID := "tenant-001"

	// Mock 返回错误的列数（触发 Scan 失败）
	rows := pgxmock.NewRows([]string{"tenant_id", "supplier_id"}).
		AddRow("tenant-001", "openai")

	mock.ExpectQuery("SELECT (.+) FROM supplier_billing_aggregates WHERE tenant_id").
		WithArgs(tenantID).
		WillReturnRows(rows)

	// 执行查询
	statuses, err := agg.GetQuotaStatuses(ctx, tenantID)

	// 验证结果
	require.Error(t, err)
	assert.Contains(t, err.Error(), "scan quota row")
	assert.Nil(t, statuses)

	assert.NoError(t, mock.ExpectationsWereMet())
}

