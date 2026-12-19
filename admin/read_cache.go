package admin

// read_cache.go — 热点读接口的有界 TTL 结果缓存 + singleflight 防击穿。
//
// 目标（2026-12-17 前端性能优化轮 P0-6）：
//   · 桌面/移动两端共享的后端聚合接口（usage-stats / tenant stats v2 /
//     dashboard v2 会话看板 / 日志统计）在 TTL 内直接返回结果，不再每次请求
//     重扫 usage_facts 或遍历日志目录；
//   · 并发同键请求由 singleflight 合并为一次计算（击穿保护）；
//   · 只缓存成功结果（错误/降级/非 200 不落缓存），缓存键包含查询参数与
//     请求身份作用域（租户/用户/角色），避免跨租户串用；
//   · 容器有界（LRU 条数上限 + TTL），避免高基数 key 让内存单调增长。

import (
	"container/list"
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const defaultReadCacheMaxEntries = 512

type readCacheEntry struct {
	key     string
	value   any
	expires time.Time
}

// uncacheable 包装「本次不落缓存」的结果：singleflight 仍把同一结果返回给
// 并发等待者，但缓存层不写入（例如 5xx / 空响应 / 非 JSON）。
type uncacheable struct {
	Value any
}

type readCache struct {
	mu    sync.Mutex
	max   int
	ll    *list.List
	items map[string]*list.Element
	sf    singleflight.Group
}

func newReadCache(maxEntries int) *readCache {
	if maxEntries <= 0 {
		maxEntries = defaultReadCacheMaxEntries
	}
	return &readCache{
		max:   maxEntries,
		ll:    list.New(),
		items: make(map[string]*list.Element),
	}
}

func (c *readCache) get(key string) (any, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return nil, false
	}
	ent := el.Value.(*readCacheEntry)
	if !ent.expires.IsZero() && time.Now().After(ent.expires) {
		c.removeLocked(el)
		return nil, false
	}
	c.ll.MoveToFront(el)
	return ent.value, true
}

func (c *readCache) set(key string, value any, ttl time.Duration) {
	if c == nil || ttl <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var expires time.Time
	if ttl > 0 {
		expires = time.Now().Add(ttl)
	}
	if el, ok := c.items[key]; ok {
		ent := el.Value.(*readCacheEntry)
		ent.value = value
		ent.expires = expires
		c.ll.MoveToFront(el)
		return
	}
	el := c.ll.PushFront(&readCacheEntry{key: key, value: value, expires: expires})
	c.items[key] = el
	for c.ll.Len() > c.max {
		oldest := c.ll.Back()
		if oldest == nil {
			break
		}
		c.removeLocked(oldest)
	}
}

func (c *readCache) removeLocked(el *list.Element) {
	ent := el.Value.(*readCacheEntry)
	delete(c.items, ent.key)
	c.ll.Remove(el)
}

// deletePrefix 使指定前缀的缓存条目失效（写操作后即时一致）。
func (c *readCache) deletePrefix(prefix string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for el := c.ll.Front(); el != nil; {
		next := el.Next()
		ent := el.Value.(*readCacheEntry)
		if strings.HasPrefix(ent.key, prefix) {
			c.removeLocked(el)
		}
		el = next
	}
}

// flush 清空全部条目（测试/全量失效用）。
func (c *readCache) flush() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items = make(map[string]*list.Element)
	c.ll.Init()
}

// getOrCompute 返回缓存值；未命中则通过 singleflight 合并同键计算。
//
// compute 收到的 ctx 去掉了调用方取消（context.WithoutCancel，保留 values）：
// 单个调用方断开不会中断其它等待者共享的计算；compute 内部必须自行加超时。
// 计算返回错或 nil 不进入缓存；返回 uncacheable{...} 时向调用方返回其 Value
// 但不缓存。
func (c *readCache) getOrCompute(ctx context.Context, key string, ttl time.Duration, compute func(context.Context) (any, error)) (any, error) {
	if c == nil {
		return compute(context.WithoutCancel(ctx))
	}
	if v, ok := c.get(key); ok {
		return v, nil
	}
	ch := c.sf.DoChan(key, func() (any, error) {
		if v, ok := c.get(key); ok {
			return v, nil
		}
		base := context.WithoutCancel(ctx)
		v, err := compute(base)
		if err != nil {
			return nil, err
		}
		if v == nil {
			return nil, nil
		}
		if u, ok := v.(uncacheable); ok {
			return u.Value, nil
		}
		c.set(key, v, ttl)
		return v, nil
	})
	select {
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Val, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// computeCached 是 getOrCompute 的泛型包装（值类型断言失败时返回错误，
// 不会把错类型当成功结果返回）。
func computeCached[T any](ctx context.Context, c *readCache, key string, ttl time.Duration, compute func(context.Context) (T, error)) (T, error) {
	var zero T
	raw, err := c.getOrCompute(ctx, key, ttl, func(cc context.Context) (any, error) {
		v, err := compute(cc)
		if err != nil {
			return nil, err
		}
		return v, nil
	})
	if err != nil {
		return zero, err
	}
	v, ok := raw.(T)
	if !ok {
		return zero, fmt.Errorf("read cache: unexpected value type for key %s", key)
	}
	return v, nil
}

// responseReadCache 是 Handler 级的结果缓存（惰性、并发安全）。
func (h *Handler) responseReadCache() *readCache {
	h.readCacheOnce.Do(func() {
		h.readCache = newReadCache(defaultReadCacheMaxEntries)
	})
	return h.readCache
}

// requestAuthScopeKey 把请求身份作用域编码进缓存键（租户/用户/角色/多角色集）。
func requestAuthScopeKey(r *http.Request) string {
	auth := GetAuthContext(r)
	if auth == nil {
		return "anon"
	}
	return fmt.Sprintf("%s|%d|%s|%s", auth.TenantID, auth.UserID, auth.Role, strings.Join(auth.Roles, ","))
}
