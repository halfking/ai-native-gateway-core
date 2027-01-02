package credential

// ratebackoff_redis_test.go — A2 RateBackoffTracker Redis 载体的门（2027-W01 R8）。
//
// 守住的契约：
//   - 多实例共享同一连败计数（两 tracker 交替 429 连续升级 3→6→12min）；
//   - 遗忘窗/节奏校准/遗留 A2 三态与进程内实现逐点一致（对拍矩阵）；
//   - TTL = RateForget：过期键等价于首次；
//   - 原子性：并发观察不丢计数（Lua 单脚本，无 WATCH 冲突）；
//   - fail-open：Redis 不可达时退回进程内镜像，不 panic、不长时间阻塞；
//   - 脏值/缺失 ⇒ 当作首次观察。

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newRateBackoffRedisTestClient(t *testing.T) (*redis.Client, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	return rdb, mr
}

// newRedisBackoffTrackers 造两个共享同一 Redis 的退避器（模拟两个实例）。
func newRedisBackoffTrackers(t *testing.T, rdb *redis.Client, clock *time.Time) (*RateBackoffTracker, *RateBackoffTracker) {
	t.Helper()
	nowFn := func() time.Time { return *clock }
	a := NewRedisRateBackoffTracker(rdb)
	a.SetClock(nowFn)
	b := NewRedisRateBackoffTracker(rdb)
	b.SetClock(nowFn)
	return a, b
}

// 多实例共享：A 实例第 1 次、B 实例第 2 次、A 实例第 3 次 ⇒ 3→6→12min。
func TestRedisRateBackoffSharedAcrossInstances(t *testing.T) {
	rdb, _ := newRateBackoffRedisTestClient(t)
	clock := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	a, b := newRedisBackoffTrackers(t, rdb, &clock)
	key := RateBackoffKey(9, "m")

	d := a.Observe(key)
	if d.Duration != RateBackoffBase || d.Count != 1 || d.Escalated {
		t.Fatalf("hit1 = %+v want 3min count1 not escalated", d)
	}
	clock = clock.Add(10 * time.Second)
	d = b.Observe(key)
	if d.Duration != 6*time.Minute || d.Count != 2 || !d.Escalated {
		t.Fatalf("hit2 (other instance) = %+v want 6min count2 escalated", d)
	}
	clock = clock.Add(10 * time.Second)
	d = a.Observe(key)
	if d.Duration != 12*time.Minute || d.Count != 3 {
		t.Fatalf("hit3 = %+v want 12min count3", d)
	}
	if got := b.Count(key); got != 3 {
		t.Fatalf("b.Count = %d want 3", got)
	}
	// 键空间隔离：同凭据其它模型是首次。
	if d := b.Observe(RateBackoffKey(9, "other")); d.Duration != RateBackoffBase || d.Count != 1 {
		t.Fatalf("other model = %+v want first hit", d)
	}
}

// 遗忘窗（判据③）：距上次 429 ≥ RateForget 归零；29min 内仍升级。
func TestRedisRateBackoffForgetWindow(t *testing.T) {
	rdb, _ := newRateBackoffRedisTestClient(t)
	clock := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	a, _ := newRedisBackoffTrackers(t, rdb, &clock)

	kWithin := RateBackoffKey(1, "m")
	a.Observe(kWithin)
	clock = clock.Add(29 * time.Minute) // < 30min 遗忘窗
	if d := a.Observe(kWithin); d.Count != 2 || d.Duration != 6*time.Minute {
		t.Fatalf("within forget window = %+v want count2 6min", d)
	}

	kPast := RateBackoffKey(2, "m")
	clock = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	a.Observe(kPast)
	clock = clock.Add(31 * time.Minute) // ≥ 30min 遗忘窗
	if d := a.Observe(kPast); d.Count != 1 || d.Duration != RateBackoffBase {
		t.Fatalf("past forget window = %+v want reset to 3min count1", d)
	}
}

// TTL = RateForget：键过期后等价于首次观察。
func TestRedisRateBackoffTTLExpiresKey(t *testing.T) {
	rdb, mr := newRateBackoffRedisTestClient(t)
	clock := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	a, _ := newRedisBackoffTrackers(t, rdb, &clock)
	key := RateBackoffKey(3, "m")
	a.Observe(key)
	if ttl := mr.TTL(RateBackoffRedisKey(key)); ttl != RateForget {
		t.Fatalf("TTL = %s want %s", ttl, RateForget)
	}
	mr.FastForward(RateForget + time.Second)
	if got := a.Count(key); got != 0 {
		t.Fatalf("Count after TTL expiry = %d want 0", got)
	}
	if d := a.Observe(key); d.Count != 1 || d.Duration != RateBackoffBase {
		t.Fatalf("after TTL expiry = %+v want first hit", d)
	}
}

// 节奏校准（W1）经 Redis 载体与进程内同口径。
func TestRedisRateBackoffPaceCalibration(t *testing.T) {
	rdb, _ := newRateBackoffRedisTestClient(t)
	clock := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	a, b := newRedisBackoffTrackers(t, rdb, &clock)
	key := RateBackoffKey(4, "m")
	refill, thr := 60*time.Second, 3

	d := a.ObserveWithPace(key, refill, thr)
	if d.Duration != refill || d.Count != 1 || d.Escalated {
		t.Fatalf("hit1 = %+v want refill count1", d)
	}
	clock = clock.Add(10 * time.Second)
	d = b.ObserveWithPace(key, refill, thr)
	if d.Duration != refill || d.Count != 2 || d.Escalated {
		t.Fatalf("hit2 = %+v want refill count2", d)
	}
	clock = clock.Add(10 * time.Second)
	d = a.ObserveWithPace(key, refill, thr)
	if d.Duration != RateBackoffBase || d.Count != 3 || !d.Escalated {
		t.Fatalf("hit3 = %+v want escalated 3min count3", d)
	}
	// 间隔 ≥ refill ⇒ 节奏正常归零。
	clock = clock.Add(70 * time.Second)
	d = b.ObserveWithPace(key, refill, thr)
	if d.Duration != refill || d.Count != 1 || d.Escalated {
		t.Fatalf("after pace gap = %+v want reset refill count1", d)
	}
}

// 对拍矩阵：进程内实现与 Redis 载体在 legacy / pace / forget 序列上逐点一致。
func TestRedisRateBackoffMatchesMemoryMatrix(t *testing.T) {
	rdb, _ := newRateBackoffRedisTestClient(t)
	type step struct {
		advance   time.Duration
		refill    time.Duration
		threshold int
	}
	legacySteps := []step{
		{0, 0, 0}, {10 * time.Second, 0, 0}, {10 * time.Second, 0, 0},
		{10 * time.Second, 0, 0}, {10 * time.Second, 0, 0}, {10 * time.Second, 0, 0},
		{31 * time.Minute, 0, 0}, {10 * time.Second, 0, 0},
	}
	paceSteps := []step{
		{0, 60 * time.Second, 3}, {10 * time.Second, 60 * time.Second, 3},
		{10 * time.Second, 60 * time.Second, 3}, {10 * time.Second, 60 * time.Second, 3},
		{70 * time.Second, 60 * time.Second, 3},
	}
	for _, tc := range []struct {
		name  string
		steps []step
	}{{"legacy", legacySteps}, {"pace", paceSteps}} {
		t.Run(tc.name, func(t *testing.T) {
			clock := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
			nowFn := func() time.Time { return clock }
			mem := NewRateBackoffTracker()
			mem.SetClock(nowFn)
			red := NewRedisRateBackoffTracker(rdb)
			red.SetClock(nowFn)
			key := RateBackoffKey(77, tc.name)
			for i, st := range tc.steps {
				clock = clock.Add(st.advance)
				want := mem.ObserveWithPace(key, st.refill, st.threshold)
				got := red.ObserveWithPace(key, st.refill, st.threshold)
				if got != want {
					t.Fatalf("step %d: redis = %+v want memory = %+v", i, got, want)
				}
			}
		})
	}
}

// 原子性：并发观察同一键不丢计数（Lua 单脚本）。
func TestRedisRateBackoffConcurrentObserveAtomic(t *testing.T) {
	rdb, _ := newRateBackoffRedisTestClient(t)
	clock := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	a, b := newRedisBackoffTrackers(t, rdb, &clock)
	key := RateBackoffKey(8, "m")
	const n = 16
	done := make(chan struct{}, n)
	for i := 0; i < n; i++ {
		tr := a
		if i%2 == 1 {
			tr = b
		}
		go func(tr *RateBackoffTracker) {
			tr.Observe(key)
			done <- struct{}{}
		}(tr)
	}
	for i := 0; i < n; i++ {
		<-done
	}
	if got := a.Count(key); got != n {
		t.Fatalf("concurrent Count = %d want %d (atomic increments must not be lost)", got, n)
	}
}

// fail-open：Redis 不可达时退回进程内镜像（不 panic、有界耗时、仍给冷却）。
func TestRedisRateBackoffFailOpenFallback(t *testing.T) {
	rdb, mr := newRateBackoffRedisTestClient(t)
	clock := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	tracker := NewRedisRateBackoffTracker(rdb)
	tracker.SetClock(func() time.Time { return clock })
	key := RateBackoffKey(5, "m")

	if d := tracker.Observe(key); d.Count != 1 || d.Duration != RateBackoffBase {
		t.Fatalf("initial redis hit = %+v want count1 3min", d)
	}
	mr.Close()

	start := time.Now()
	d := tracker.Observe(key)
	elapsed := time.Since(start)
	if elapsed > 2*time.Second {
		t.Fatalf("fail-open observe took %s, want bounded by carrier timeout", elapsed)
	}
	// 退回进程内镜像：本地该键为空 ⇒ 首次 3min；再观察一次升级 6min。
	if d.Duration != RateBackoffBase || d.Count != 1 {
		t.Fatalf("fail-open hit1 = %+v want local first hit 3min count1", d)
	}
	clock = clock.Add(10 * time.Second)
	if d := tracker.Observe(key); d.Duration != 6*time.Minute || d.Count != 2 {
		t.Fatalf("fail-open hit2 = %+v want local 6min count2", d)
	}
	if got := tracker.Count(key); got != 2 {
		t.Fatalf("fail-open Count = %d want local 2", got)
	}
}

// rdb 为 nil ⇒ 退回纯进程内实现；脏值 ⇒ 当作首次观察。
func TestRedisRateBackoffNilAndCorrupt(t *testing.T) {
	clock := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	memOnly := NewRedisRateBackoffTracker(nil)
	memOnly.SetClock(func() time.Time { return clock })
	if memOnly.store != nil {
		t.Fatal("nil rdb must keep in-process store")
	}
	if d := memOnly.Observe(RateBackoffKey(1, "m")); d.Duration != RateBackoffBase || d.Count != 1 {
		t.Fatalf("mem-only hit = %+v want first hit", d)
	}

	rdb, _ := newRateBackoffRedisTestClient(t)
	red := NewRedisRateBackoffTracker(rdb)
	red.SetClock(func() time.Time { return clock })
	key := RateBackoffKey(2, "m")
	if err := rdb.Set(context.Background(), RateBackoffRedisKey(key), "garbage", RateForget).Err(); err != nil {
		t.Fatal(err)
	}
	if d := red.Observe(key); d.Count != 1 || d.Duration != RateBackoffBase {
		t.Fatalf("corrupt value = %+v want treated as first hit", d)
	}
}
