package autocombo

import (
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/kaixuan/llm-gateway-go/settings"
)

type routingState struct {
	override atomic.Value // string
	mu       sync.Mutex
	rounds   map[[2]string]uint64
}

// SetRoutingMode overrides the platform setting for this factory. Empty clears the override.
func (vf *VirtualFactory) SetRoutingMode(mode string) { vf.routing.override.Store(mode) }

func (vf *VirtualFactory) RoutingMode() string {
	mode, _ := vf.routing.override.Load().(string)
	if mode == "" {
		mode = settings.GetPlatformString("omnifree.routing_mode", "standard")
	}
	if !IsRoutingMode(mode) {
		return "standard"
	}
	return mode
}

func IsRoutingMode(mode string) bool { _, ok := routingPlugins[mode]; return ok }

// Plugins receive a private slice sorted by composite score. Stable ties retain that order.
type routingPool struct {
	candidates []provider.Candidate
	quota      map[int]fetchedQuota
	state      *routingState
	key        [2]string
}

var routingPlugins = map[string]func(routingPool){
	"standard":    nil,
	"latency":     routingPool.latency,
	"quota":       routingPool.remaining,
	"round-robin": routingPool.rotate,
}

func (p routingPool) latency() {
	sort.SliceStable(p.candidates, func(i, j int) bool {
		a, b := p.candidates[i].P95LatencyMs, p.candidates[j].P95LatencyMs
		// The provider projection uses 9999 for a missing P95.
		return a > 0 && a != 9999 && (b <= 0 || b == 9999 || a < b)
	})
}

func (p routingPool) remaining() {
	used := func(i int) float64 {
		q := p.quota[p.candidates[i].CredentialID]
		if (q.Known || q.Total > 0 || q.PercentUsed > 0) && finitePercent(q.PercentUsed) {
			return clampPercent(q.PercentUsed)
		}
		return math.Inf(1)
	}
	sort.SliceStable(p.candidates, func(i, j int) bool { return used(i) < used(j) })
}

func (p routingPool) rotate() {
	if len(p.candidates) < 2 {
		return
	}
	s := p.state
	s.mu.Lock()
	if s.rounds == nil {
		s.rounds = make(map[[2]string]uint64)
	}
	n := s.rounds[p.key]
	s.rounds[p.key] = n + 1
	s.mu.Unlock()
	k := int(n % uint64(len(p.candidates)))
	if k > 0 {
		head := append([]provider.Candidate(nil), p.candidates[:k]...)
		copy(p.candidates, p.candidates[k:])
		copy(p.candidates[len(p.candidates)-k:], head)
	}
}

func freeOnly(spec *AutoComboSpec) bool {
	for _, tier := range spec.TierFilter {
		switch strings.ToLower(strings.TrimSpace(tier)) {
		case "free", "keyless":
		default:
			return false
		}
	}
	return len(spec.TierFilter) > 0
}
