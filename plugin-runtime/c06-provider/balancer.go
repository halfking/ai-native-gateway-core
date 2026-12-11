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
type RoundRobinBalancer struct {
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
	if len(r.upstreams) == 0 {
		return nil
	}
	idx := atomic.AddUint64(&r.index, 1) - 1
	return &r.upstreams[idx%uint64(len(r.upstreams))]
}

// UpdateUpstreams updates the upstream list
func (r *RoundRobinBalancer) UpdateUpstreams(upstreams []Upstream) error {
	if len(upstreams) == 0 {
		return fmt.Errorf("no upstreams provided")
	}
	r.upstreams = upstreams
	return nil
}

// WeightedBalancer implements weighted round-robin
type WeightedBalancer struct {
	upstreams []Upstream
	weights   []int
	total     int
	index     uint64
	mu        sync.RWMutex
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
	target := int(idx % uint64(w.total))

	cumulative := 0
	for i, weight := range w.weights {
		cumulative += weight
		if target < cumulative {
			return &w.upstreams[i]
		}
	}

	return &w.upstreams[0]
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
	upstreams []Upstream
	conns     map[string]*int64
	mu        sync.RWMutex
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

// Select returns the upstream with fewest connections
func (l *LeastConnBalancer) Select() *Upstream {
	l.mu.RLock()
	defer l.mu.RUnlock()

	if len(l.upstreams) == 0 {
		return nil
	}

	minIdx := 0
	minConns := atomic.LoadInt64(l.conns[l.upstreams[0].Name])

	for i := 1; i < len(l.upstreams); i++ {
		conns := atomic.LoadInt64(l.conns[l.upstreams[i].Name])
		if conns < minConns {
			minConns = conns
			minIdx = i
		}
	}

	selected := &l.upstreams[minIdx]
	atomic.AddInt64(l.conns[selected.Name], 1)

	return selected
}

// ReleaseConnection decrements the connection count
func (l *LeastConnBalancer) ReleaseConnection(name string) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	if counter, ok := l.conns[name]; ok {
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

	conns := make(map[string]*int64)
	for _, u := range upstreams {
		var count int64 = 0
		conns[u.Name] = &count
	}

	l.upstreams = upstreams
	l.conns = conns

	return nil
}
