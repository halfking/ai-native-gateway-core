package executors

// rate_sink_redis.go — B2 RateSink 的 Redis 多实例载体（2027-W01 R8）。
//
// rate_sink.go 的判据①~④与载体无关；进程内 MemoryRateSink 的已知局限是
// 多实例部署下各实例各记各的（A 实例撞 429 沉底后，B 实例照旧首试同一凭据）。
// RedisRateSink 把同一份沉底信号放到共享 Redis：
//
//	键   gw:sink:{credID}:{model}（与 rate_sink.go 头注约定一致）
//	值   沉底时刻的 UnixNano 十进制（纳秒保序，多实例按时刻比较「先沉者在前」）
//	TTL  Put 的 ttl 参数（生产 = RateSinkTTL 5min），由 Redis 过期执行
//
// 失败取向：一律 fail-open。写失败/超时 ⇒ 信号缺失（等价于未沉底，排序零变化）；
// 读失败 ⇒ zero（不改变候选顺序）。沉底信号只是排序优化，不参与可用性判定，
// 绝不能让 Redis 抖动拖住规划热路径——每次往返都由 rateSinkRedisOpTimeout 封顶，
// 且不随请求 cancel 取消（context.WithoutCancel：429 写路径常发生在客户端
// 断开/超时之后，信号仍需落下）。
//
// 已知局限（如实登记）：at 取本实例本地时钟，多实例时钟偏差 δ 内可能把两条
// 信号的新旧顺序排反（只影响「先沉者在前」的内部次序；被沉底段整体仍在未沉
// 候选之后）；过期由 Redis 服务器时钟执行，不受偏差影响。

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// rateSinkRedisKeyPrefix 是沉底信号键前缀（见 rate_sink.go 头注）。
	rateSinkRedisKeyPrefix = "gw:sink:"

	// rateSinkRedisOpTimeout 封顶单次 Redis 往返。规划（读）与 429（写）都是
	// 热路径上的同步调用，慢而活着的 Redis 不能按默认客户端超时拖住请求：
	// 50ms 对回环 Redis 是约两个数量级余量，超时即 fail-open 退回无信号。
	rateSinkRedisOpTimeout = 50 * time.Millisecond
)

// RateSinkRedisKey 构造沉底信号的 Redis 键：gw:sink:{credID}:{model}。
// model 两端空白按与 MemoryRateSink 相同的规则裁掉。
func RateSinkRedisKey(credID int, model string) string {
	return rateSinkRedisKeyPrefix + strconv.Itoa(credID) + ":" + strings.TrimSpace(model)
}

// RedisRateSink 是 RateSinkStore 的 Redis 多实例实现。
type RedisRateSink struct {
	rdb *redis.Client
}

// NewRedisRateSink 构造 Redis 沉底存储；rdb 为 nil 返回 nil（调用方按无 Redis
// 部署处理，保留进程内实现——注意不要把它作为 typed-nil 接口传给 NewRateSink）。
func NewRedisRateSink(rdb *redis.Client) *RedisRateSink {
	if rdb == nil {
		return nil
	}
	return &RedisRateSink{rdb: rdb}
}

// rateSinkReadContext 派生读操作上下文：随调用方取消（请求已取消就不必再
// 等 Redis），并以 rateSinkRedisOpTimeout 封顶。
func rateSinkReadContext(ctx context.Context) (context.Context, context.CancelFunc) {
	base := context.Background()
	if ctx != nil {
		base = ctx
	}
	return context.WithTimeout(base, rateSinkRedisOpTimeout)
}

// rateSinkWriteContext 派生写操作上下文：脱离调用方取消（429 写路径常发生在
// 客户端断开/超时之后，信号仍需落下），同样以 rateSinkRedisOpTimeout 封顶。
func rateSinkWriteContext(ctx context.Context) (context.Context, context.CancelFunc) {
	base := context.Background()
	if ctx != nil {
		base = context.WithoutCancel(ctx)
	}
	return context.WithTimeout(base, rateSinkRedisOpTimeout)
}

// Put 写入沉底信号（SET 带 TTL）。失败/超时 fail-open（仅 Debug 日志）。
func (s *RedisRateSink) Put(ctx context.Context, credID int, model string, at time.Time, ttl time.Duration) {
	if s == nil || s.rdb == nil || ttl <= 0 || at.IsZero() {
		return
	}
	opCtx, cancel := rateSinkWriteContext(ctx)
	defer cancel()
	key := RateSinkRedisKey(credID, model)
	val := strconv.FormatInt(at.UnixNano(), 10)
	if err := s.rdb.Set(opCtx, key, val, ttl).Err(); err != nil {
		slog.Debug("rate sink redis put failed (fail-open)", "key", key, "error", err)
	}
}

// Get 读取沉底信号；miss/过期/失败 ⇒ zero。
func (s *RedisRateSink) Get(ctx context.Context, credID int, model string) time.Time {
	if s == nil || s.rdb == nil {
		return time.Time{}
	}
	opCtx, cancel := rateSinkReadContext(ctx)
	defer cancel()
	key := RateSinkRedisKey(credID, model)
	raw, err := s.rdb.Get(opCtx, key).Result()
	if err != nil {
		if err != redis.Nil {
			slog.Debug("rate sink redis get failed (fail-open)", "key", key, "error", err)
		}
		return time.Time{}
	}
	return parseRateSinkUnixNano(raw)
}

// GetBatch 用一次 MGET 取回整批候选的沉底时刻（规划热路径的批量读面）。
// 返回长度与入参一致；任一键缺失/解析失败/整体失败 ⇒ 对应元素 zero。
func (s *RedisRateSink) GetBatch(ctx context.Context, credIDs []int, models []string) []time.Time {
	out := make([]time.Time, len(credIDs))
	if s == nil || s.rdb == nil || len(credIDs) == 0 || len(models) != len(credIDs) {
		return out
	}
	keys := make([]string, len(credIDs))
	for i := range credIDs {
		keys[i] = RateSinkRedisKey(credIDs[i], models[i])
	}
	opCtx, cancel := rateSinkReadContext(ctx)
	defer cancel()
	vals, err := s.rdb.MGet(opCtx, keys...).Result()
	if err != nil {
		slog.Debug("rate sink redis mget failed (fail-open)", "keys", len(keys), "error", err)
		return out
	}
	for i, v := range vals {
		if i >= len(out) {
			break
		}
		raw, ok := v.(string)
		if !ok {
			continue
		}
		out[i] = parseRateSinkUnixNano(raw)
	}
	return out
}

// parseRateSinkUnixNano 解析 UnixNano 字符串；非法或零值 ⇒ zero time。
func parseRateSinkUnixNano(raw string) time.Time {
	ns, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns).UTC()
}
