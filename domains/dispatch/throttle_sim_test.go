package dispatch

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// ───────────────────────────────────────────────────────────────────────────
// throttle_sim_test.go —— 限速准入闸的**离散事件仿真**（★ 先仿真、后接线 ★）。
//
// ★ 为什么要有这份仿真（★ owner 指令「模拟整个流程，确认可用可行，然后再
//   执行」★）★：★ 本轮要往请求主路径里塞一个**共享排队层**，★ 而这个层一旦
//   接错，★ 后果是「请求永久挂起」或「限流被放大」★ —— ★ 这两类故障靠单测
//   很难看出来，★ 但在离散事件时间轴上**一眼可见** ★。
//
// ★ 仿真用的是什么（★ 关键：不是「另写一份模型」★）★：
//
//	· **节流状态机**：★ 真实组件 ThrottleRegistry（★ 只读它的状态 API：
//	  IsThrottled / HoldUntil / EffectiveCap / ConsecutiveHits ★）★；
//	· **候选排序**：★ 真实组件 ApplySoftPenalty + 真实闭集 SnapshotState ★
//	  （★ rate_limited 由节流状态派生 ★）★；
//	· **时间**：★ 虚拟时钟（★ simClock ★）⇒ ★ 全程无真实 sleep、★ 无网络、
//	  无 DB、无 Redis ⇒ ★ 零生产写、★ 结果完全确定 ★。
//
// ★ 仿真**不**覆盖什么（★ 如实登记 ★）★：
//
//	· 不跑真实 goroutine 调度 ⇒ **不**证明并发下的锁序正确性（★ 那由
//	  -race 的并发腿负责 ★）；
//	· 不复刻既有 failover 退避阶梯（★ ≥5s、×2、钳 [5s,120s]、±20% 抖动 ★）
//	  ⇒ ★ 这里的「重试」只建模**准入排队与切兄弟**这两个本轮新增语义 ★；
//	· 不建模指纹槽（★ 审计 F-1：★ 槽位是身份池、★ 不是并发闸 ★）★。
// ───────────────────────────────────────────────────────────────────────────

// simClock 是虚拟时钟（实现 RetryClock）。
type simClock struct{ now time.Time }

func (c *simClock) Now() time.Time  { return c.now }
func (c *simClock) set(t time.Time) { c.now = t }

// simCred 是仿真里的一个上游节点（凭据）。
type simCred struct {
	id       int
	cap      int         // 配置的并发上限
	limt     time.Time   // 上游在该时刻之前一律返回 429
	queue    []*simReq   // 等待准入的请求
	inFlight int         // 当前在飞
	maxSeen  int         // 历史峰值在飞（★ 用于断言并发上限不被突破 ★）
	calls    []time.Time // 出站调用时刻（★ 用于断言惊群 ★）
}

// simReq 是仿真里的一个请求。
type simReq struct {
	id     int
	cred   *simCred
	result string // "ok" / "429" / "timeout"
}

// sim 是离散事件仿真器。
type sim struct {
	now        time.Time
	clock      *simClock
	reg        *ThrottleRegistry
	creds      []*simCred
	inflight   map[*simReq]time.Time
	done       []*simReq
	latency    time.Duration
	retryAfter time.Duration
	// deadline 是准入截止期（绝对时刻）。零值 ⇒ 无上界。
	deadline time.Time
	events   []string
}

func newSim(t0 time.Time, latency, retryAfter time.Duration) *sim {
	clock := &simClock{now: t0}
	return &sim{
		now:        t0,
		clock:      clock,
		reg:        NewThrottleRegistry(DefaultThrottleConfig(), clock, nil),
		inflight:   map[*simReq]time.Time{},
		latency:    latency,
		retryAfter: retryAfter,
	}
}

func (s *sim) addCred(id, cap int) *simCred {
	c := &simCred{id: id, cap: cap}
	s.creds = append(s.creds, c)
	return c
}

func (s *sim) credByID(id int) *simCred {
	for _, c := range s.creds {
		if c.id == id {
			return c
		}
	}
	return nil
}

func (s *sim) enqueue(c *simCred, n int) {
	for i := 0; i < n; i++ {
		c.queue = append(c.queue, &simReq{id: len(s.done) + len(s.inflight) + len(c.queue) + 1, cred: c})
	}
}

// snapFn 是「节流状态 ⇒ 候选快照状态」的映射（★ 与生产接线同形 ★）。
//
// ★ 生产侧对应 domains/dispatch/pipeline.go 的
//
//	snapshotForCredForwarderLocked —— ★ 那里在拼快照时先问节流闸 ★。
func (s *sim) snapFn(credID int) (SnapshotState, bool) {
	c := s.credByID(credID)
	if c == nil {
		return SnapshotStateUnknown, false
	}
	if s.reg.IsThrottled(credID) {
		return SnapshotStateRateLimited, true
	}
	return SnapshotStateReady, true
}

// route 在一次上游失败后重新选路（★ 用真实的 ApplySoftPenalty 排序 ★）。
//
// ★ 口径：★ ① 有**健康**兄弟 ⇒ 切兄弟；★ ② 没有 ⇒ 回到原节点排队
//
//	（★ 等节流窗过去再试 ★）★。
func (s *sim) route(req *simReq, from *simCred) {
	cands := make([]CredentialRef, 0, len(s.creds))
	for _, c := range s.creds {
		cands = append(cands, CredentialRef{CredentialID: c.id, ConcurrencyLimit: c.cap})
	}
	ordered := ApplySoftPenalty(cands, s.snapFn)
	for _, ref := range ordered {
		if ref.CredentialID == from.id {
			continue
		}
		target := s.credByID(ref.CredentialID)
		if target == nil || s.reg.IsThrottled(target.id) {
			continue
		}
		target.queue = append(target.queue, req)
		req.cred = target
		s.logf("route #%d %d->%d", req.id, from.id, target.id)
		return
	}
	// 没有可用兄弟 ⇒ 回原节点排队。
	from.queue = append(from.queue, req)
	s.logf("requeue #%d on %d", req.id, from.id)
}

// complete 结算所有已到达完成时刻的在飞请求。
func (s *sim) complete() {
	for req, end := range s.inflight {
		if end.After(s.now) {
			continue
		}
		delete(s.inflight, req)
		c := req.cred
		c.inFlight--
		if s.now.Before(c.limt) {
			req.result = "429"
			s.reg.Throttle(c.id, c.cap, s.retryAfter)
			s.logf("429 from %d", c.id)
			s.route(req, c)
			continue
		}
		req.result = "ok"
		s.reg.NoteSuccess(c.id, c.cap)
		s.done = append(s.done, req)
		s.logf("ok from %d", c.id)
	}
}

// admit 放行满足「无节流窗 ＋ 有并发额度」的排队请求。
func (s *sim) admit() {
	for _, c := range s.creds {
		for len(c.queue) > 0 {
			if s.reg.IsThrottled(c.id) {
				// ★ 准入截止期到了 ⇒ 终态超时（★ 绝不无限挂起 ★）。
				if !s.deadline.IsZero() && !s.now.Before(s.deadline) {
					req := c.queue[0]
					c.queue = c.queue[1:]
					req.result = "timeout"
					s.done = append(s.done, req)
					s.logf("timeout #%d on %d", req.id, c.id)
					continue
				}
				break
			}
			eff := s.reg.EffectiveCap(c.id, c.cap)
			if eff > 0 && c.inFlight >= eff {
				break
			}
			req := c.queue[0]
			c.queue = c.queue[1:]
			c.inFlight++
			if c.inFlight > c.maxSeen {
				c.maxSeen = c.inFlight
			}
			c.calls = append(c.calls, s.now)
			s.inflight[req] = s.now.Add(s.latency)
			s.logf("call %d -> %d", req.id, c.id)
		}
	}
}

// advance 把仿真时间推进到下一个事件时刻。
func (s *sim) advance() bool {
	var next time.Time
	consider := func(t time.Time) {
		if t.IsZero() || !t.After(s.now) {
			return
		}
		if next.IsZero() || t.Before(next) {
			next = t
		}
	}
	for _, end := range s.inflight {
		consider(end)
	}
	for _, c := range s.creds {
		if len(c.queue) == 0 {
			continue
		}
		if hu := s.reg.HoldUntil(c.id); hu.After(s.now) {
			consider(hu)
		}
		consider(c.limt)
		// ★ 准入截止期必须是一个事件时刻 ★ —— ★ 否则仿真会「跳过」截止期、
		//   直接跳到节流窗结束（★ 真实的 Wait 用 min(窗口, 剩余) 把两者取早 ★）。
		if s.reg.IsThrottled(c.id) {
			consider(s.deadline)
		}
	}
	if next.IsZero() {
		return false
	}
	s.now = next
	s.clock.set(next)
	return true
}

func (s *sim) pending() int {
	n := len(s.inflight)
	for _, c := range s.creds {
		n += len(c.queue)
	}
	return n
}

func (s *sim) run(maxSteps int) error {
	for i := 0; i < maxSteps; i++ {
		s.complete()
		s.admit()
		if s.pending() == 0 {
			return nil
		}
		if !s.advance() {
			return fmt.Errorf("simulation deadlocked at %s: pending=%d", s.now.Format(time.RFC3339Nano), s.pending())
		}
	}
	return fmt.Errorf("simulation exceeded %d steps", maxSteps)
}

func (s *sim) logf(format string, args ...any) {
	s.events = append(s.events, fmt.Sprintf("%s "+format,
		append([]any{s.now.Format("15:04:05.000")}, args...)...))
}

// countCallsInWindow 统计落在 (after, until] 区间内的出站调用数。
func (c *simCred) countCallsInWindow(after, until time.Time) int {
	n := 0
	for _, t := range c.calls {
		if t.After(after) && !t.After(until) {
			n++
		}
	}
	return n
}

func (c *simCred) queued() int { return len(c.queue) }

// ── S-1..S-4：单节点限流 ⇒ 队列排空、并发不破、无惊群、预算可恢复 ────────

func TestThrottleSimSingleNodeQueueDrain(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	s := newSim(t0, 50*time.Millisecond, 2*time.Second)
	a := s.addCred(1, 4)
	// 上游在 t0+100ms 之前一律 429。
	a.limt = t0.Add(100 * time.Millisecond)
	s.enqueue(a, 12)

	if err := s.run(1000); err != nil {
		t.Fatalf("simulation failed: %v\ntimeline:\n%s", err, strings.Join(s.events, "\n"))
	}

	// S-3：队列必须排空，一个请求都不能丢。
	if got := len(s.done); got != 12 {
		t.Fatalf("done requests = %d, want 12\ntimeline:\n%s", got, strings.Join(s.events, "\n"))
	}
	if a.queued() != 0 {
		t.Fatalf("credential queue not drained: %d left", a.queued())
	}
	for _, req := range s.done {
		if req.result != "ok" {
			t.Fatalf("request #%d finished with %q, want ok\ntimeline:\n%s", req.id, req.result, strings.Join(s.events, "\n"))
		}
	}

	// S-1：并发上限不被突破（有效上限只会更低，不会更高）。
	if a.maxSeen > a.cap {
		t.Fatalf("max in-flight at credential = %d, want <= cap %d", a.maxSeen, a.cap)
	}
	if a.maxSeen != a.cap {
		t.Fatalf("max in-flight at credential = %d, want the configured cap %d to be reachable", a.maxSeen, a.cap)
	}

	// S-2：限流窗口内不得再有出站调用（惊群防护）。
	first429 := a.calls[0].Add(s.latency)
	holdUntil := s.reg.HoldUntil(a.id)
	if n := a.countCallsInWindow(first429, holdUntil.Add(-time.Millisecond)); n != 0 {
		t.Fatalf("upstream calls inside the throttle window = %d, want 0\ntimeline:\n%s", n, strings.Join(s.events, "\n"))
	}
	if holdUntil.Sub(first429) != 2*time.Second {
		t.Fatalf("throttle window = %v, want 2s (a burst of 4 concurrent 429s must NOT inflate the window)", holdUntil.Sub(first429))
	}

	// S-4：预算先收缩、后随成功回补到配置值。
	if got := s.reg.EffectiveCap(a.id, a.cap); got != a.cap {
		t.Fatalf("effective cap after recovery = %d, want %d", got, a.cap)
	}
}

// ── S-5：有健康兄弟 ⇒ 优先路由到兄弟，不在限流节点上排队 ────────────────

func TestThrottleSimPrefersHealthySibling(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	s := newSim(t0, 50*time.Millisecond, 2*time.Second)
	a := s.addCred(1, 4)
	b := s.addCred(2, 4)
	a.limt = t0.Add(100 * time.Millisecond)
	s.enqueue(a, 12)

	if err := s.run(1000); err != nil {
		t.Fatalf("simulation failed: %v\ntimeline:\n%s", err, strings.Join(s.events, "\n"))
	}
	if len(s.done) != 12 {
		t.Fatalf("done requests = %d, want 12", len(s.done))
	}

	// 被 429 打掉的 4 个请求必须切到健康兄弟 B。
	atB := 0
	for _, req := range s.done {
		if req.cred.id == b.id {
			atB++
		}
	}
	if atB != 4 {
		t.Fatalf("requests finally served by the healthy sibling = %d, want 4\ntimeline:\n%s", atB, strings.Join(s.events, "\n"))
	}
	if len(b.calls) == 0 {
		t.Fatalf("healthy sibling received no traffic\ntimeline:\n%s", strings.Join(s.events, "\n"))
	}
	// 限流窗口内 A 不得再被打。
	first429 := a.calls[0].Add(s.latency)
	holdUntil := s.reg.HoldUntil(a.id)
	if n := a.countCallsInWindow(first429, holdUntil.Add(-time.Millisecond)); n != 0 {
		t.Fatalf("upstream calls to the throttled node inside the window = %d, want 0", n)
	}
	if b.maxSeen > b.cap {
		t.Fatalf("sibling max in-flight = %d, want <= %d", b.maxSeen, b.cap)
	}
}

// ── S-6：没有可用节点 ⇒ 排队等待，且排队有上界（不会无限挂起） ───────────

func TestThrottleSimQueueHasUpperBound(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	s := newSim(t0, 50*time.Millisecond, 60*time.Second)
	a := s.addCred(1, 2)
	a.limt = t0.Add(100 * time.Millisecond)
	// 准入截止期 = t0+10s（对应 failover 整轮预算）。
	s.deadline = t0.Add(10 * time.Second)
	s.enqueue(a, 3)

	if err := s.run(2000); err != nil {
		t.Fatalf("simulation failed: %v\ntimeline:\n%s", err, strings.Join(s.events, "\n"))
	}
	if len(s.done) != 3 {
		t.Fatalf("done requests = %d, want 3 (none may be lost)", len(s.done))
	}
	timeouts := 0
	for _, req := range s.done {
		if req.result == "timeout" {
			timeouts++
		}
	}
	if timeouts == 0 {
		t.Fatalf("expected the parked request to hit the admission deadline\ntimeline:\n%s", strings.Join(s.events, "\n"))
	}
	// 超时必须发生在截止期之后、而不是之前。
	for _, req := range s.done {
		if req.result != "timeout" {
			continue
		}
		if s.now.Before(s.deadline) {
			t.Fatalf("timeout fired at %s, before the deadline %s", s.now, s.deadline)
		}
	}
}
