package billing

// redis_cache_miss_test.go —— 「缓存 miss」与「真故障」必须可分（12h 审计轮
// 2026-11-30，A-9）。
//
// ★ 缺陷：旧实现对「键不存在」返回 fmt.Errorf("not found")（**无 sentinel**）
//   ⇒ Resilient 层把它当**错误**上报 ⇒ setup.go 的回调无条件 fmt.Printf
//   ⇒ **每次 L2 miss 打一行 stdout**，且与真正的 Redis 故障**不可区分**。
//   ⇒ 真故障被说成「not found」⇒ 运维读到的信息是错的。
//
// ★ 修法：① 内层用 sentinel ErrBillingCacheMiss 表达 miss；② 容错层对 miss
//   **不触发错误回调**；③ 真故障**保留原始原因**。
//
// ★ 判据纪律：每条断言都必须能在被测对象坏掉时变红 —— 把 miss 重新当错误
//   上报 ⇒ 第 2 条立即红。

import (
	"context"
	"errors"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestResilientRedisCache_MissIsNotAFault —— miss 不触发错误回调，且带 sentinel。
func TestResilientRedisCache_MissIsNotAFault(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer client.Close()

	callbackCount := 0
	cache := NewResilientRedisCache(client, "billing:", func(op string, err error) {
		callbackCount++
	})

	// 键不存在 ⇒ miss。
	_, err := cache.Get(context.Background(), "tenant:absent")
	require.Error(t, err, "miss 仍要让调用方知道「没取到」（上层据此降级到 L3）")
	assert.ErrorIs(t, err, ErrBillingCacheMiss, "miss 必须用 sentinel 表达（可与真故障区分）")
	assert.Equal(t, 0, callbackCount, "miss 不是故障 ⇒ 不得触发错误回调（旧行为每 miss 打一行 stdout）")
}

// TestResilientRedisCache_FaultKeepsCause —— 真故障保留原始原因并触发回调。
func TestResilientRedisCache_FaultKeepsCause(t *testing.T) {
	// 拨号必败端口 ⇒ 真故障。
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:0", DB: 15})
	defer client.Close()

	called := 0
	cache := NewResilientRedisCache(client, "billing:", func(op string, err error) {
		called++
	})

	_, err := cache.Get(context.Background(), "k")
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrBillingCacheMiss, "真故障不得被当成 miss")
	assert.Contains(t, err.Error(), "redis get", "真故障必须保留原始原因（不得说成 not found）")
	assert.Equal(t, 1, called, "真故障必须触发错误回调（观测面不能静默）")
}

// TestRedisBillingCache_MissUsesSentinel —— 内层缓存用 sentinel 表达 miss。
func TestRedisBillingCache_MissUsesSentinel(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer client.Close()

	inner := NewRedisBillingCache(client, "billing:")
	_, err := inner.Get(context.Background(), "absent")
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrBillingCacheMiss), "内层 miss 必须返回 ErrBillingCacheMiss（实际得到 %v）", err)
}
