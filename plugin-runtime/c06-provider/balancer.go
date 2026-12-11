package c06provider

import (
	"fmt"
	"sync"
	"sync/atomic"
)

// LoadBalancer interface for different strategies
type LoadBalancer interface {
	Select() *Upstream
	UpdateUpstreams(upstreams []Upstream) error
}

// RoundRobinBalancer implements round-robin load balancing
//
// ★ 2026-12-12 12h 审计轮 D-12（并发锁控制 / data race）：
// ★ 原实现**完全没有锁**（Weighted / LeastConn 都有）⇒
// ★   Select() 读 r.upstreams 与 UpdateUpstreams() 写 r.upstreams 并发
// ★   ⇒ data race（-race 下必红）。
// ★ 更糟的一处：Select() 里 `&r.upstreams[idx%uint64(len(r.upstreams))]` ——
// ★ Go 先求值下标 `idx % len(r.upstreams)`（**旧**切片长度），
// ★ 再求值操作数 `r.upstreams`（**新**切片）⇒ 切片被换短时
// ★ 下标可能越界 ⇒ **index out of range panic**（网关进程挂）。
type RoundRobinBalancer struct {
	mu        sync.RWMutex
	upstreams []Upstream
	index     uint64
}

// NewRoundRobinBalancer creates a new round-robin balancer
func NewRoundRobinBalancer(upstreams []Upstream) *RoundRobinBalancer {
	return &RoundRobinBalancer{
		upstreams: upstreams,
		index:     0,
	}
}

// Select returns the next upstream in round-robin order
func (r *RoundRobinBalancer) Select() *Upstream {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if len(r.upstreams) == 0 {
		return nil
	}
	idx := atomic.AddUint64(&r.index, 1) - 1
	// ★ 返回**值拷贝**而不是切片元素的地址 ⇒ 调用方在锁外读
	//   Name/URL 时不会踩到并发替换的切片（D-13：指针逃逸出锁）。
	u := r.upstreams[idx%uint64(len(r.upstreams))]
	return &u
}

// UpdateUpstreams updates the upstream list
func (r *RoundRobinBalancer) UpdateUpstreams(upstreams []Upstream) error {
	if len(upstreams) == 0 {
		return fmt.Errorf("no upstreams provided")
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	r.upstreams = upstreams
	return nil
}

// WeightedBalancer implements weighted round-robin
type WeightedBalancer struct {
	mu        sync.RWMutex
	upstreams []Upstream
	weights   []int
	total     int
	index     uint64
}

// NewWeightedBalancer creates a new weighted balancer
func NewWeightedBalancer(upstreams []Upstream) *WeightedBalancer {
	weights := make([]int, len(upstreams))
	total := 0
	for i, u := range upstreams {
		weight := u.Weight
		if weight <= 0 {
			weight = 1
		}
		weights[i] = weight
		total += weight
	}

	return &WeightedBalancer{
		upstreams: upstreams,
		weights:   weights,
		total:     total,
		index:     0,
	}
}

// Select returns an upstream based on weighted distribution
func (w *WeightedBalancer) Select() *Upstream {
	w.mu.RLock()
	defer w.mu.RUnlock()

	if len(w.upstreams) == 0 {
		return nil
	}

	idx := atomic.AddUint64(&w.index, 1) - 1
	// ★ D-14（除零 / 越界）：total 理论上 ≥ len(upstreams)（权重最小 1），
	//   但若上游列表被外部构造成空权重集合，这里会除零 panic ⇒ 加护栏。
	if w.total <= 0 {
		u := w.upstreams[0]
		return &u
	}
	target := int(idx % uint64(w.total))

	cumulative := 0
	for i, weight := range w.weights {
		cumulative += weight
		if target < cumulative {
			// ★ 返回值拷贝（D-13）。
			u := w.upstreams[i]
			return &u
		}
	}

	u := w.upstreams[0]
	return &u
}

// UpdateUpstreams updates the upstream list and recalculates weights
func (w *WeightedBalancer) UpdateUpstreams(upstreams []Upstream) error {
	if len(upstreams) == 0 {
		return fmt.Errorf("no upstreams provided")
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	weights := make([]int, len(upstreams))
	total := 0
	for i, u := range upstreams {
		weight := u.Weight
		if weight <= 0 {
			weight = 1
		}
		weights[i] = weight
		total += weight
	}

	w.upstreams = upstreams
	w.weights = weights
	w.total = total

	return nil
}

// LeastConnBalancer implements least-connection load balancing
type LeastConnBalancer struct {
	mu        sync.RWMutex
	upstreams []Upstream
	conns     map[string]*int64
}

// NewLeastConnBalancer creates a new least-connection balancer
func NewLeastConnBalancer(upstreams []Upstream) *LeastConnBalancer {
	conns := make(map[string]*int64)
	for _, u := range upstreams {
		var count int64 = 0
		conns[u.Name] = &count
	}

	return &LeastConnBalancer{
		upstreams: upstreams,
		conns:     conns,
	}
}

// loadConnCountLocked 读某上游的连接数；上游不在表里时返回 0（不 panic）。
//
// ★ D-15（nil 解引用护栏）：原实现直接 `atomic.LoadInt64(l.conns[name])`
//
//	⇒ name 不在 map 里时拿到 nil 指针 ⇒ **panic**。
//
// 要求调用方已持有 l.mu。
func (l *LeastConnBalancer) loadConnCountLocked(name string) int64 {
	c, ok := l.conns[name]
	if !ok || c == nil {
		return 0
	}
	return atomic.LoadInt64(c)
}

// Select returns the upstream with fewest connections
func (l *LeastConnBalancer) Select() *Upstream {
	l.mu.RLock()
	if len(l.upstreams) == 0 {
		l.mu.RUnlock()
		return nil
	}

	minIdx := 0
	minConns := l.loadConnCountLocked(l.upstreams[0].Name)

	for i := 1; i < len(l.upstreams); i++ {
		conns := l.loadConnCountLocked(l.upstreams[i].Name)
		if conns < minConns {
			minConns = conns
			minIdx = i
		}
	}

	selected := l.upstreams[minIdx]
	if c, ok := l.conns[selected.Name]; ok && c != nil {
		atomic.AddInt64(c, 1)
	}
	l.mu.RUnlock()

	// ★ 返回值拷贝（D-13）。
	return &selected
}

// ReleaseConnection decrements the connection count
func (l *LeastConnBalancer) ReleaseConnection(name string) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	if counter, ok := l.conns[name]; ok && counter != nil {
		atomic.AddInt64(counter, -1)
	}
}

// UpdateUpstreams updates the upstream list
func (l *LeastConnBalancer) UpdateUpstreams(upstreams []Upstream) error {
	if len(upstreams) == 0 {
		return fmt.Errorf("no upstreams provided")
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	// ★ D-16（计数失真 / 流量偏置）：原实现**整张表重建**，
	//   新表的计数器全从 0 起 ⇒ 切换上游列表时**在途连接的计数被抹掉**
	//   ⇒ 随后到达的 ReleaseConnection 会把**从未加过**的计数器减到负数
	//   ⇒ 负数恒 < 其它上游 ⇒ Select 永远选中它 ⇒ **全部流量打到单一上游**。
	//   现保留仍然存在的上游的计数器（同一指针 ⇒ 在途计数继续有效）。
	conns := make(map[string]*int64, len(upstreams))
	for _, u := range upstreams {
		if c, ok := l.conns[u.Name]; ok && c != nil {
			conns[u.Name] = c
			continue
		}
		var count int64 = 0
		conns[u.Name] = &count
	}

	l.upstreams = upstreams
	l.conns = conns

	return nil
}
