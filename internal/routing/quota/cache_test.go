package quota

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestQuotaCache_BasicOperations 验证基本的 Set/Get 操作和缓存未命中。
func TestQuotaCache_BasicOperations(t *testing.T) {
	cache := NewQuotaCache(60 * time.Second)
	tenantID := "tenant-001"
	statuses := []SupplierQuotaStatus{
		{SupplierID: "openai", TenantID: tenantID, BillingMode: BillingModeTokenPlan},
	}

	// Get 未命中
	cached, ok := cache.Get("non-existent")
	assert.False(t, ok)
	assert.Nil(t, cached)

	// Set + Get 命中
	cache.Set(tenantID, statuses)
	cached, ok = cache.Get(tenantID)
	require.True(t, ok)
	assert.Len(t, cached, 1)
	assert.Equal(t, "openai", cached[0].SupplierID)
}

// TestQuotaCache_TTLExpiration 验证 TTL 过期后缓存失效。
func TestQuotaCache_TTLExpiration(t *testing.T) {
	cache := NewQuotaCache(100 * time.Millisecond) // 100ms TTL

	tenantID := "tenant-001"
	statuses := []SupplierQuotaStatus{
		{SupplierID: "openai", TenantID: tenantID},
	}

	// Set 缓存
	cache.Set(tenantID, statuses)

	// 立即 Get（应该命中）
	cached, ok := cache.Get(tenantID)
	require.True(t, ok, "缓存应该命中")
	assert.Len(t, cached, 1)

	// 等待 TTL 过期
	time.Sleep(150 * time.Millisecond)

	// Get 缓存（应该未命中，因为过期）
	cached, ok = cache.Get(tenantID)
	assert.False(t, ok, "缓存应该过期")
	assert.Nil(t, cached)
}

// TestQuotaCache_Invalidate 验证手动失效缓存。
func TestQuotaCache_Invalidate(t *testing.T) {
	cache := NewQuotaCache(60 * time.Second)

	tenantID := "tenant-001"
	statuses := []SupplierQuotaStatus{
		{SupplierID: "openai", TenantID: tenantID},
	}

	// Set 缓存
	cache.Set(tenantID, statuses)

	// 验证缓存存在
	_, ok := cache.Get(tenantID)
	require.True(t, ok)

	// Invalidate 缓存
	cache.Invalidate(tenantID)

	// 验证缓存已失效
	cached, ok := cache.Get(tenantID)
	assert.False(t, ok, "缓存应该已失效")
	assert.Nil(t, cached)
}

// TestQuotaCache_ConcurrentAccess 验证并发访问的安全性。
func TestQuotaCache_ConcurrentAccess(t *testing.T) {
	cache := NewQuotaCache(60 * time.Second)
	tenantID := "tenant-001"
	statuses := []SupplierQuotaStatus{{SupplierID: "openai", TenantID: tenantID}}

	var wg sync.WaitGroup
	ops := 50 // 每种操作的并发数

	// 并发 Set/Get/Invalidate
	for i := 0; i < ops; i++ {
		wg.Add(3)
		go func() { defer wg.Done(); cache.Set(tenantID, statuses) }()
		go func() { defer wg.Done(); cache.Get(tenantID) }()
		go func() { defer wg.Done(); cache.Invalidate(tenantID) }()
	}

	wg.Wait()
	t.Log("并发测试通过，无数据竞争")
}

// TestQuotaCache_MultipleTenantsIsolation 验证多租户隔离。
func TestQuotaCache_MultipleTenantsIsolation(t *testing.T) {
	cache := NewQuotaCache(60 * time.Second)

	tenant1 := "tenant-001"
	tenant2 := "tenant-002"

	statuses1 := []SupplierQuotaStatus{{SupplierID: "openai", TenantID: tenant1}}
	statuses2 := []SupplierQuotaStatus{{SupplierID: "anthropic", TenantID: tenant2}}

	// Set 两个租户的缓存
	cache.Set(tenant1, statuses1)
	cache.Set(tenant2, statuses2)

	// Get tenant1（应该只返回 tenant1 的数据）
	cached1, ok := cache.Get(tenant1)
	require.True(t, ok)
	assert.Equal(t, "openai", cached1[0].SupplierID)

	// Get tenant2（应该只返回 tenant2 的数据）
	cached2, ok := cache.Get(tenant2)
	require.True(t, ok)
	assert.Equal(t, "anthropic", cached2[0].SupplierID)

	// Invalidate tenant1 不应该影响 tenant2
	cache.Invalidate(tenant1)

	_, ok = cache.Get(tenant1)
	assert.False(t, ok, "tenant1 应该已失效")

	_, ok = cache.Get(tenant2)
	assert.True(t, ok, "tenant2 应该仍然有效")
}
