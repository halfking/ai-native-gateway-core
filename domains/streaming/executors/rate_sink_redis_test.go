package executors

// rate_sink_redis_test.go — B2 RateSink Redis 多实例载体的门（2027-W01 R8）。
//
// 守住的契约：
//   - 键 gw:sink:{cred}:{model}、值 UnixNano、TTL=入参（判据①③的载体版）；
//   - 跨实例：A 实例 Mark 后 B 实例 plan 沉底（判据②的多实例版）；
//   - 批量读面 GetBatch（MGET）与先沉者在前排序；
//   - fail-open：Redis 不可达时写丢/读 zero/排序零变化；nil 边界不 panic。

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/redis/go-redis/v9"
)

func newRateSinkRedisTestClient(t *testing.T) (*RedisRateSink, *miniredis.Miniredis, *redis.Client) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	return NewRedisRateSink(rdb), mr, rdb
}

// 判据①+载体：Put 写 gw:sink:{cred}:{model}，Get 按纳秒还原，TTL=入参。
func TestRateSinkRedisPutGetTTL(t *testing.T) {
	store, mr, _ := newRateSinkRedisTestClient(t)
	ctx := context.Background()
	at := time.Now().Truncate(time.Microsecond)
	store.Put(ctx, 7, " gpt-x ", at, RateSinkTTL)
	if got := store.Get(ctx, 7, "gpt-x"); !got.Equal(at) {
		t.Fatalf("Get = %v want %v", got, at)
	}
	keys := mr.Keys()
	if len(keys) != 1 || keys[0] != "gw:sink:7:gpt-x" {
		t.Fatalf("keys = %v want [gw:sink:7:gpt-x]", keys)
	}
	if ttl := mr.TTL("gw:sink:7:gpt-x"); ttl <= 0 || ttl > RateSinkTTL {
		t.Fatalf("TTL = %s want within (0, %s]", ttl, RateSinkTTL)
	}
	// 未写入的键 ⇒ zero。
	if got := store.Get(ctx, 8, "gpt-x"); !got.IsZero() {
		t.Fatalf("missing key must be zero, got %v", got)
	}
	// ttl <= 0 ⇒ 不写入。
	store.Put(ctx, 9, "gpt-x", at, 0)
	if got := store.Get(ctx, 9, "gpt-x"); !got.IsZero() {
		t.Fatalf("ttl<=0 must not persist, got %v", got)
	}
	// zero at ⇒ 不写入（防止解码成非零时刻）。
	store.Put(ctx, 10, "gpt-x", time.Time{}, RateSinkTTL)
	if got := store.Get(ctx, 10, "gpt-x"); !got.IsZero() {
		t.Fatalf("zero at must not persist, got %v", got)
	}
}

// 判据③：TTL 过期后信号消失。
func TestRateSinkRedisTTLExpiry(t *testing.T) {
	store, mr, _ := newRateSinkRedisTestClient(t)
	ctx := context.Background()
	store.Put(ctx, 7, "m", time.Now(), RateSinkTTL)
	mr.FastForward(RateSinkTTL + time.Second)
	if got := store.Get(ctx, 7, "m"); !got.IsZero() {
		t.Fatalf("expired key must be zero, got %v", got)
	}
}

// 判据②跨实例：A 实例写键 ⇒ B 实例 plan 沉底该候选（GetBatch 批量读面），
// 且被沉段按先沉者在前排序。
func TestRateSinkRedisCrossInstanceSinks(t *testing.T) {
	storeA, _, rdb := newRateSinkRedisTestClient(t)
	storeB := NewRedisRateSink(rdb) // 同一 Redis、另一个实例的存储对象
	ctx := context.Background()

	// A 实例：cred 2 先沉（2min 前），cred 3 后沉（1min 前）。
	now := time.Now()
	storeA.Put(ctx, 2, "m", now.Add(-2*time.Minute), RateSinkTTL)
	storeA.Put(ctx, 3, "m", now.Add(-1*time.Minute), RateSinkTTL)

	routerB := &Router{RateSink: NewRateSink(storeB)}
	in := []provider.Candidate{
		{CredentialID: 3, RawModel: "m"},
		{CredentialID: 1, RawModel: "m"},
		{CredentialID: 2, RawModel: "m"},
	}
	out := routerB.applyRateSinkOrder(ctx, in)
	// 未沉段保持原序 [1]，被沉段按先沉者在前 [2,3] ⇒ 1,2,3。
	want := []int{1, 2, 3}
	for i, c := range out {
		if c.CredentialID != want[i] {
			t.Fatalf("out[%d] = cred %d want %d (got %v)", i, c.CredentialID, want[i], out)
		}
	}

	// 判据①/②：B 实例 MarkRateLimited ⇒ A 实例读取可见。
	routerA := &Router{RateSink: NewRateSink(storeA)}
	routerA.MarkRateLimited(ctx, 5, "m")
	if got := storeB.Get(ctx, 5, "m"); got.IsZero() {
		t.Fatal("mark written by A must be visible to B")
	}
}

// GetBatch：一次 MGET 取回整批；缺失/非法值 ⇒ zero；长度不匹配 ⇒ 全 zero。
func TestRateSinkRedisGetBatch(t *testing.T) {
	store, _, rdb := newRateSinkRedisTestClient(t)
	ctx := context.Background()
	at := time.Now().Truncate(time.Microsecond)
	store.Put(ctx, 1, "m", at, RateSinkTTL)
	// 写入非法值，模拟脏数据 ⇒ zero 而非 panic。
	if err := rdb.Set(ctx, RateSinkRedisKey(2, "m"), "not-a-number", RateSinkTTL).Err(); err != nil {
		t.Fatal(err)
	}
	got := store.GetBatch(ctx, []int{1, 2, 3}, []string{"m", "m", "m"})
	if len(got) != 3 || !got[0].Equal(at) || !got[1].IsZero() || !got[2].IsZero() {
		t.Fatalf("GetBatch = %v want [%v zero zero]", got, at)
	}
	bad := store.GetBatch(ctx, []int{1}, []string{"m", "extra"})
	if len(bad) != 1 || !bad[0].IsZero() {
		t.Fatalf("length-mismatch GetBatch = %v want [zero]", bad)
	}
}

// fail-open：Redis 不可达时写静默丢弃、读返回 zero、排序零变化。
func TestRateSinkRedisFailOpen(t *testing.T) {
	store, mr, _ := newRateSinkRedisTestClient(t)
	ctx := context.Background()
	store.Put(ctx, 7, "m", time.Now(), RateSinkTTL) // 先确认正常
	mr.Close()

	if got := store.Get(ctx, 7, "m"); !got.IsZero() {
		t.Fatalf("dead redis Get must be zero, got %v", got)
	}
	if got := store.GetBatch(ctx, []int{7}, []string{"m"}); len(got) != 1 || !got[0].IsZero() {
		t.Fatalf("dead redis GetBatch = %v want [zero]", got)
	}
	store.Put(ctx, 7, "m", time.Now(), RateSinkTTL) // 不 panic

	r := &Router{RateSink: NewRateSink(store)}
	in := []provider.Candidate{
		{CredentialID: 1, RawModel: "m"},
		{CredentialID: 2, RawModel: "m"},
	}
	out := r.applyRateSinkOrder(ctx, in)
	if out[0].CredentialID != 1 || out[1].CredentialID != 2 {
		t.Fatalf("dead redis must not reorder, got %d,%d", out[0].CredentialID, out[1].CredentialID)
	}
}

// nil 边界：NewRedisRateSink(nil) 返回 nil；typed-nil 接收者方法安全。
func TestRateSinkRedisNilSafe(t *testing.T) {
	if s := NewRedisRateSink(nil); s != nil {
		t.Fatalf("NewRedisRateSink(nil) = %v want nil", s)
	}
	var s *RedisRateSink
	s.Put(context.Background(), 1, "m", time.Now(), RateSinkTTL)
	if !s.Get(context.Background(), 1, "m").IsZero() {
		t.Fatal("nil receiver Get must be zero")
	}
	if got := s.GetBatch(context.Background(), []int{1}, []string{"m"}); len(got) != 1 || !got[0].IsZero() {
		t.Fatalf("nil receiver GetBatch = %v", got)
	}
}
