package dispatch

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestCancelWaitsForActiveNoticeAndDropsLateSwitch(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var writes atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	qr := NewQueuedRequest("cancel-during-notice", "t", "m", ctx, nil)
	qr.OnDispatchNotice = func(DispatchNotice) {
		if writes.Add(1) == 1 {
			close(entered)
			<-release
		}
	}
	qr.OnNodeSwitchSummary = func(string) { writes.Add(1) }
	f := &fakeDeps{
		refsByModel:  map[string][]CredentialRef{"m": {cred(1, ModeConcurrency, 1)}},
		forwardCalls: map[int]int{},
		forwardFn: func(context.Context, *QueuedRequest, CredentialRef) ForwardOutcome {
			qr.notifyDispatch(DispatchNotice{Kind: NoticeKindQueued})
			return ForwardOutcome{}
		},
	}
	p := f.pipeline()
	p.Start()
	defer p.Stop()
	done := make(chan error, 1)
	go func() {
		_, err := p.Submit(ctx, qr)
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("no dispatch notice")
	}
	cancel()
	select {
	case err := <-done:
		t.Error("Submit returned while the notice was still writing")
		done <- err
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Submit returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Submit hung after cancellation")
	}
	qr.notifySwitchSummary("after cancellation")
	qr.notifyDispatch(DispatchNotice{Kind: NoticeKindNodeSwitch})
	if writes.Load() != 1 {
		t.Errorf("late switch reached the released writer (%d total calls)", writes.Load())
	}
}

func TestCloseDuringRetryNotice(t *testing.T) {
	p := (&fakeDeps{}).pipeline()
	scheduler := p.NewDefaultRetryScheduler()
	p.SetRetryScheduler(scheduler)
	p.Start()
	defer p.Stop()
	defer scheduler.Close()
	qr := NewQueuedRequest("close-during-notice", "t", "m", context.Background(), nil)
	qr.setResolvedModel("m")
	qr.setSelectedCredential(cred(1, ModeConcurrency, 1))
	qr.CredRetryCount = 1
	entered, release := make(chan struct{}), make(chan struct{})
	qr.OnDispatchNotice = func(DispatchNotice) {
		close(entered)
		<-release
	}
	done := make(chan bool, 1)
	go func() {
		out := answerlessOutcome()
		done <- p.scheduleSameCredRetry(qr, out, out.Err)
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("missing retry notice")
	}
	closed := make(chan struct{})
	go func() {
		scheduler.Close()
		close(closed)
	}()
	select {
	case <-closed:
		if qr.completed.Load() {
			t.Error("completion preceded the in-progress notice")
		}
	case <-time.After(time.Second):
		t.Error("slow notice stalled shutdown")
	}
	close(release)
	select {
	case admitted := <-done:
		if !admitted || len(qr.ResultCh) != 1 || !errors.Is((<-qr.ResultCh).Err, ErrShutdown) {
			t.Error("expected one shutdown result for the parked retry")
		}
	case <-time.After(time.Second):
		t.Fatal("shutdown did not finish")
	}
}

// Both requests are parked before either timer fires. Unlike the waiting
// notice, a resume notice is written after the publisher has returned.
func TestRetryDueSlowResumeDoesNotBlockOtherRequests(t *testing.T) {
	ref := cred(1, ModeConcurrency, 2)
	f := &fakeDeps{
		refsByModel:  map[string][]CredentialRef{"m": {ref}},
		forwardCalls: map[int]int{},
	}
	p := f.pipeline()
	// Drive the real heap at one fixed instant, without a wall-clock sleeper.
	scheduler := &HeapRetryScheduler{pick: p.onRetryDue}
	p.SetRetryScheduler(scheduler)
	p.Start()
	defer p.Stop()
	entered, release := make(chan struct{}), make(chan struct{})
	blocked := true
	defer func() {
		if blocked {
			close(release)
		}
	}()
	park := func(id string) *QueuedRequest {
		qr := NewQueuedRequest(id, "t", "m", context.Background(), nil)
		qr.setResolvedModel("m")
		qr.setSelectedCredential(ref)
		qr.OnDispatchNotice = func(n DispatchNotice) {
			if id == "slow" && n.Kind == NoticeKindRetry && n.RetryAt.IsZero() {
				close(entered)
				<-release
			}
		}
		if !p.tryRateLimitQueue(qr, rateLimitOutcome()) {
			t.Fatal("rate-limit retry was not parked")
		}
		return qr
	}
	slow, fast := park("slow"), park("fast")
	picked := make(chan struct{})
	go func() {
		scheduler.fireDue(time.Now().Add(time.Hour))
		close(picked)
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("missing rate-limit resume notice")
	}
	select {
	case out := <-fast.ResultCh:
		if out.Err != nil {
			t.Errorf("unrelated retry failed: %v", out.Err)
		}
	case <-time.After(2 * time.Second):
		t.Error("a slow resume notice stalled another due retry")
	}
	if slow.completed.Load() {
		t.Error("slow retry completed before its notice")
	}
	select {
	case <-picked:
	case <-time.After(3 * time.Second):
		t.Fatal("retry picker did not return")
	}
	close(release)
	blocked = false
	select {
	case out := <-slow.ResultCh:
		if out.Err != nil {
			t.Errorf("slow retry failed: %v", out.Err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("slow retry did not resume")
	}
}

func TestRetryDueReservesCapacityBeforeParking(t *testing.T) {
	p := (&fakeDeps{}).pipeline()
	p.retrySlots = make(chan struct{}, 1)
	scheduler := p.NewDefaultRetryScheduler()
	p.SetRetryScheduler(scheduler)
	p.Start()
	defer p.Stop()
	defer scheduler.Close()

	newRequest := func(id string) *QueuedRequest {
		qr := NewQueuedRequest(id, "t", "m", context.Background(), nil)
		qr.setResolvedModel("m")
		qr.setSelectedCredential(cred(1, ModeConcurrency, 1))
		qr.OnDispatchNotice = func(DispatchNotice) {}
		return qr
	}
	first, next := newRequest("first"), newRequest("next")
	if !p.tryRateLimitQueue(first, rateLimitOutcome()) {
		t.Fatal("first retry refused")
	}
	if p.tryRateLimitQueue(next, rateLimitOutcome()) || next.RateLimitQueuePending || next.RateLimitQueueCount != 0 {
		t.Fatal("capacity must be reserved before parking a second retry")
	}
	scheduler.Close()
	if len(p.retrySlots) != 0 || len(first.ResultCh) != 1 || !errors.Is((<-first.ResultCh).Err, ErrShutdown) {
		t.Error("closing the scheduler did not drain the reservation")
	}
	if p.tryRateLimitQueue(next, rateLimitOutcome()) || len(p.retrySlots) != 0 {
		t.Error("scheduler refusal leaked a reservation")
	}
}

// Exercise the gap between picking a parked request and issuing the next
// attempt. Cancellation and shutdown must be rechecked after the slow write.
func TestRetryResumeTerminalDuringWrite(t *testing.T) {
	for _, kind := range []string{"cancel", "close", "panic", "abandoned", "stopped"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ref := cred(1, ModeConcurrency, 1)
			p := (&fakeDeps{}).pipeline()
			scheduler := &HeapRetryScheduler{pick: p.onRetryDue}
			p.SetRetryScheduler(scheduler)
			var routes atomic.Int32
			p.routeFunc = func(context.Context, *QueuedRequest) ([]CredentialRef, error) {
				routes.Add(1)
				panic("test routing failure")
			}
			t.Cleanup(func() {
				want := int32(0)
				if kind == "panic" {
					want = 1
				}
				if got := routes.Load(); got != want {
					t.Errorf("routes=%d want=%d", got, want)
				}
			})
			p.Start()
			defer p.Stop()
			qr := NewQueuedRequest(kind, "t", "m", ctx, nil)
			qr.setResolvedModel("m")
			qr.setSelectedCredential(ref)
			writing, release := make(chan struct{}), make(chan struct{})
			released := false
			defer func() {
				if !released {
					close(release)
				}
			}()
			qr.OnDispatchNotice = func(n DispatchNotice) {
				if n.Kind == NoticeKindRetry && n.RetryAt.IsZero() {
					close(writing)
					<-release
				}
			}
			if !p.tryRateLimitQueue(qr, rateLimitOutcome()) {
				t.Fatal("failed to park")
			}
			if kind == "abandoned" {
				qr.abandoned.Store(true)
			}
			if kind == "stopped" {
				p.Stop()
			}
			picked := make(chan struct{})
			go func() { scheduler.fireDue(time.Now().Add(time.Hour)); close(picked) }()
			select {
			case <-picked:
			case <-time.After(3 * time.Second):
				t.Fatal("picker blocked")
			}
			if kind == "abandoned" {
				p.Stop()
				if len(p.retrySlots) != 0 || len(qr.ResultCh) != 0 || qr.completed.Load() {
					t.Fatal("abandoned request not drained")
				}
				return
			}
			stopped := make(chan struct{})
			if kind != "stopped" {
				select {
				case <-writing:
				case <-time.After(3 * time.Second):
					t.Fatal("resume notice did not start")
				}
				switch kind {
				case "cancel":
					cancel()
				case "close":
					go func() { p.Stop(); close(stopped) }()
					select {
					case <-p.stopCh:
					case <-time.After(3 * time.Second):
						t.Fatal("shutdown did not start")
					}
					select {
					case <-stopped:
						t.Fatal("shutdown returned during active writer")
					case <-time.After(50 * time.Millisecond):
					}
				}
			}
			close(release)
			released = true
			select {
			case out := <-qr.ResultCh:
				if kind == "panic" {
					if out.ErrorKind != "dispatch_panic" {
						t.Fatalf("panic outcome %v", out.Err)
					}
				} else {
					want := ErrShutdown
					if kind == "cancel" {
						want = context.Canceled
					}
					if !errors.Is(out.Err, want) {
						t.Fatalf("result=%v want=%v", out.Err, want)
					}
				}
			case <-time.After(3 * time.Second):
				t.Fatal("terminal outcome not delivered")
			}
			if kind == "close" {
				select {
				case <-stopped:
				case <-time.After(3 * time.Second):
					t.Fatal("shutdown hung")
				}
			} else {
				p.Stop()
			}
			if len(p.retrySlots) != 0 || len(qr.ResultCh) != 0 {
				t.Fatal("terminal leaked capacity or produced a second outcome")
			}
		})
	}
}

// With only the node-switch writer wired, a retry can still write during
// failover. Refuse the handoff synchronously at each publishing site.
type rejectReservedRetry struct {
	refuseScheduler
	offered, reserved int
}

func (s *rejectReservedRetry) Schedule(qr *QueuedRequest, _ time.Time) bool {
	s.offered++
	if qr.retryNotice.slot != nil {
		s.reserved++
	}
	return false
}

func TestRetryRejectReleasesNoticeSlot(t *testing.T) {
	for _, path := range []string{"capacity", "same-credential", "rate-limit"} {
		t.Run(path, func(t *testing.T) {
			p := (&fakeDeps{}).pipeline()
			s := &rejectReservedRetry{}
			p.SetRetryScheduler(s)
			p.Start()
			defer p.Stop()
			qr := NewQueuedRequest(path, "t", "m", context.Background(), nil)
			qr.setResolvedModel("m")
			qr.setSelectedCredential(cred(1, ModeConcurrency, 1))
			qr.OnNodeSwitchSummary = func(string) {}
			switch path {
			case "capacity":
				p.scheduleCapacityRetry(qr)
				if len(qr.ResultCh) != 1 || !IsCapacitySaturated((<-qr.ResultCh).Err) {
					t.Fatal("capacity fallback did not terminate")
				}
			case "same-credential":
				qr.CredRetryCount = 1
				out := answerlessOutcome()
				if p.scheduleSameCredRetry(qr, out, out.Err) {
					t.Fatal("same-credential retry was accepted")
				}
			case "rate-limit":
				qr.RateLimitQueueCount = 1
				if p.tryRateLimitQueue(qr, rateLimitOutcome()) || qr.RateLimitQueuePending || qr.RateLimitQueueCount != 1 {
					t.Fatal("rate-limit retry was retained")
				}
			}
			if s.offered != 1 || s.reserved != 1 {
				t.Fatalf("expected one reservation before scheduling, got %d/%d", s.reserved, s.offered)
			}
			if len(p.retrySlots) != 0 || qr.retryNotice.slot != nil || qr.retryNotice.publishing {
				t.Fatal("refusal leaked slot or publisher state")
			}
		})
	}
}

func TestSlowSwitchDoesNotBlockCredentialQueue(t *testing.T) {
	ref := cred(1, ModeConcurrency, 2)
	p := (&fakeDeps{
		refsByModel:  map[string][]CredentialRef{"m": {ref}},
		forwardCalls: map[int]int{},
	}).pipeline()
	p.Start()
	defer p.Stop()
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	request := func(id string) *QueuedRequest {
		qr := NewQueuedRequest(id, "t", "m", context.Background(), nil)
		qr.setResolvedModel("m")
		qr.setSelectedCredential(ref)
		return qr
	}
	slow, fast := request("slow"), request("fast")
	slow.pendingSwitch = &DispatchNotice{Kind: NoticeKindNodeSwitch}
	slow.OnDispatchNotice = func(n DispatchNotice) {
		if n.Kind == NoticeKindNodeSwitch {
			close(entered)
			<-release
		}
	}
	if !p.tryEnqueueCred(ref, slow) {
		t.Fatal("slow request rejected")
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("switch notice never started")
	}
	if !p.tryEnqueueCred(ref, fast) {
		t.Fatal("fast request rejected")
	}
	select {
	case out := <-fast.ResultCh:
		if out.Err != nil {
			t.Fatal(out.Err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("blocked switch stalled the credential queue")
	}
	if slow.completed.Load() {
		t.Fatal("switched request finished before its notice")
	}
}
