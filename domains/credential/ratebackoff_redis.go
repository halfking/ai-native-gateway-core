package credential

// ratebackoff_redis.go — A2 RateBackoffTracker 的 Redis 多实例载体（2027-W01 R8）。
//
// 进程内 RateBackoffTracker 的已知局限：多实例部署时同一 (credential, model)
// 的 429 连败计数各实例各算一份（退避起点偏保守）；蓝绿切换后新槽也丢历史。
// RedisRateBackoffStore 把连败状态放进共享 Redis：
//
//	键   gw:ratebackoff:{credentialID}/{model}（= RateBackoffKey 加统一前缀）
//	值   "{n}|{atUnixMicro}"（连败次数 + 最近一次 429 时刻，微秒）
//	TTL  RateForget（30min）：遗忘窗后键自毁 ⇒ 下次 429 等价于首次
//
// 原子性：单条 Lua 脚本完成读-改-写（一次往返）：Lua 5.1 的数字是双精度，
// 纳秒 epoch 超出 2^53 整数精确范围，所以 Redis 侧时刻用 UnixMicro
//（1.7e15 < 2^53，精确）。推进口径与进程内路径的 advanceRateRun 等价
//（遗忘窗归零 → 节奏校准归零 → 计数+1）；ratebackoff_redis_test.go 的
// 对拍矩阵（legacy/节奏/遗忘窗）守住两份实现不漂移。
//
// 已知局限：比较用的 now 来自调用实例本地时钟；跨实例时钟偏差 δ 只影响
// 遗忘窗/节奏窗边界附近的归零判定（偏差量级通常远小于窗口），不改变递增语义。

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const rateBackoffRedisKeyPrefix = "gw:ratebackoff:"

// RateBackoffRedisKey 构造退避计数键：gw:ratebackoff:{credentialID}/{model}
// （key 即 RateBackoffKey 的输出）。
func RateBackoffRedisKey(key string) string {
	return rateBackoffRedisKeyPrefix + key
}

// RedisRateBackoffStore 是 rateBackoffStore 的 Redis 实现。
type RedisRateBackoffStore struct {
	rdb *redis.Client
}

// NewRedisRateBackoffStore 构造 Redis 退避存储；rdb 为 nil 返回 nil。
func NewRedisRateBackoffStore(rdb *redis.Client) *RedisRateBackoffStore {
	if rdb == nil {
		return nil
	}
	return &RedisRateBackoffStore{rdb: rdb}
}

// NewRedisRateBackoffTracker 构造以 Redis 为载体的 429 退避器
// （rdb 为 nil 时退回进程内实现，不 panic）。
func NewRedisRateBackoffTracker(rdb *redis.Client) *RateBackoffTracker {
	t := NewRateBackoffTracker()
	if rdb != nil {
		t.store = NewRedisRateBackoffStore(rdb)
	}
	return t
}

// rateBackoffObserveScript 原子推进一次 429 连败计数。
//
//	KEYS[1] 键
//	ARGV[1] now（UnixMicro）
//	ARGV[2] refill（微秒；0 = 遗留 A2 无条件升级）
//	ARGV[3] ttl（毫秒，= RateForget）
//	ARGV[4] forget（微秒，= RateForget）
//
// 返回推进后的计数 n（at 由 Go 侧用同一 now 构造）。
var rateBackoffObserveScript = redis.NewScript(`
local raw = redis.call('GET', KEYS[1])
local n = 0
local at = 0
if raw then
  local sep = string.find(raw, '|', 1, true)
  if sep then
    n = tonumber(string.sub(raw, 1, sep - 1)) or 0
    at = tonumber(string.sub(raw, sep + 1)) or 0
  end
end
local now = tonumber(ARGV[1])
local refill = tonumber(ARGV[2])
local ttlms = tonumber(ARGV[3])
local forget = tonumber(ARGV[4])
if at > 0 and (now - at) >= forget then
  n = 0
end
if refill > 0 and at > 0 and (now - at) >= refill then
  n = 0
end
n = n + 1
redis.call('SET', KEYS[1], tostring(n) .. '|' .. string.format('%.0f', now), 'PX', ttlms)
return n
`)

func decodeRateRun(raw string) RateRun {
	parts := strings.SplitN(strings.TrimSpace(raw), "|", 2)
	if len(parts) != 2 {
		return RateRun{}
	}
	n, err := strconv.Atoi(parts[0])
	if err != nil || n < 0 {
		return RateRun{}
	}
	micros, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return RateRun{}
	}
	run := RateRun{n: n}
	if micros != 0 {
		run.at = time.UnixMicro(micros).UTC()
	}
	return run
}

// Observe 原子推进 key 的连败状态并返回更新后的 RateRun（at = now）。
func (s *RedisRateBackoffStore) Observe(ctx context.Context, key string, now time.Time, refill time.Duration) (RateRun, error) {
	if s == nil || s.rdb == nil {
		return RateRun{}, errors.New("redis ratebackoff store not configured")
	}
	refillMicros := int64(0)
	if refill > 0 {
		refillMicros = refill.Microseconds()
	}
	n, err := rateBackoffObserveScript.Run(ctx, s.rdb,
		[]string{RateBackoffRedisKey(key)},
		now.UnixMicro(),
		refillMicros,
		RateForget.Milliseconds(),
		RateForget.Microseconds(),
	).Int64()
	if err != nil {
		return RateRun{}, err
	}
	return RateRun{n: int(n), at: time.UnixMicro(now.UnixMicro()).UTC()}, nil
}

// Load 读取 key 当前状态；miss ⇒ zero RateRun（nil error）。
func (s *RedisRateBackoffStore) Load(ctx context.Context, key string) (RateRun, error) {
	if s == nil || s.rdb == nil {
		return RateRun{}, errors.New("redis ratebackoff store not configured")
	}
	raw, err := s.rdb.Get(ctx, RateBackoffRedisKey(key)).Result()
	if err == redis.Nil {
		return RateRun{}, nil
	}
	if err != nil {
		return RateRun{}, err
	}
	return decodeRateRun(raw), nil
}
