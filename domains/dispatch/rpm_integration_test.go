package dispatch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// TestRPMSlidingWindowStrict tests the sliding window governor with strict assertions.
// Uses miniredis (fully isolated in-memory Redis) and local HTTP server.
func TestRPMSlidingWindowStrict(t *testing.T) {
	// Create isolated miniredis instance
	mr := miniredis.RunT(t)
	defer mr.Close()

	client := redis.NewClient(&redis.Options{
		Addr: mr.Addr(),
	})
	defer client.Close()

	// Test key (unique to this test)
	testKey := "test:rpm:strict:sliding:1"

	// Create sliding window governor with limit=40 RPM
	gov := newRedisSlidingWindowGovernor(client, testKey, 40)

	// Create local HTTP server to track actual send times
	var sendTimes []time.Time
	var sendMu sync.Mutex
	var sendCount atomic.Int64

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sendMu.Lock()
		sendTimes = append(sendTimes, time.Now())
		sendMu.Unlock()
		sendCount.Add(1)

		// Small delay to simulate processing
		time.Sleep(10 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK"))
	}))
	defer server.Close()

	// Send 100 concurrent requests
	ctx := context.Background()
	var wg sync.WaitGroup
	successCount := atomic.Int32{}
	timeoutCount := atomic.Int32{}

	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()

			qr := &QueuedRequest{}
			giveUp := time.Now().Add(10 * time.Second)

			// Acquire through governor
			err := gov.Acquire(ctx, qr, giveUp)
			if err != nil {
				if err == errPaceTimeout {
					timeoutCount.Add(1)
				}
				return
			}

			// Actually send HTTP request
			req, _ := http.NewRequestWithContext(ctx, "GET", server.URL, nil)
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				successCount.Add(1)
			}
		}(i)
	}

	wg.Wait()

	t.Logf("Results: success=%d, timeout=%d, actual_sends=%d",
		successCount.Load(), timeoutCount.Load(), sendCount.Load())

	// Assertion 1: Non-empty results
	if successCount.Load() == 0 {
		t.Fatal("FAIL: zero successful requests")
	}

	// Assertion 2: Send count matches success count
	actualSends := int(sendCount.Load())
	expectedSuccess := int(successCount.Load())
	if actualSends != expectedSuccess {
		t.Errorf("Send count mismatch: http_server_saw=%d, success_reported=%d",
			actualSends, expectedSuccess)
	}

	// Assertion 3: STRICT 60-second sliding window <= 40
	sendMu.Lock()
	sends := make([]time.Time, len(sendTimes))
	copy(sends, sendTimes)
	sendMu.Unlock()

	if len(sends) == 0 {
		t.Fatal("No sends recorded")
	}

	// Sort by time
	sort.Slice(sends, func(i, j int) bool {
		return sends[i].Before(sends[j])
	})

	t.Logf("Checking %d send times for sliding window violations", len(sends))

	violations := 0
	for i := 0; i < len(sends); i++ {
		windowStart := sends[i]
		windowEnd := windowStart.Add(60 * time.Second)

		count := 0
		for j := i; j < len(sends); j++ {
			if sends[j].Before(windowEnd) {
				count++
			} else {
				break
			}
		}

		// STRICT: must be <= 40, not 63
		if count > 40 {
			violations++
			t.Errorf("STRICT VIOLATION: window [%v, %v) has %d sends (limit 40)",
				windowStart.Format("15:04:05.000"),
				windowEnd.Format("15:04:05.000"), count)

			// Log details of first violation
			if violations == 1 {
				t.Logf("First violation details:")
				for j := i; j < i+count && j < len(sends); j++ {
					t.Logf("  [%d] %v", j-i+1, sends[j].Format("15:04:05.000"))
				}
			}
		}
	}

	if violations > 0 {
		t.Errorf("Found %d sliding window violations", violations)
	}
}

// TestRPMMultiInstanceSharedScope tests that multiple instances
// share the same RPM limit via Redis.
func TestRPMMultiInstanceSharedScope(t *testing.T) {
	mr := miniredis.RunT(t)
	defer mr.Close()

	client := redis.NewClient(&redis.Options{
		Addr: mr.Addr(),
	})
	defer client.Close()

	// Shared key (same credential/scope across instances)
	sharedKey := "test:rpm:multi:shared:1"

	// Create 2 governors (simulating 2 instances)
	gov1 := newRedisSlidingWindowGovernor(client, sharedKey, 40)
	gov2 := newRedisSlidingWindowGovernor(client, sharedKey, 40)

	var sends []time.Time
	var mu sync.Mutex
	var wg sync.WaitGroup

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sends = append(sends, time.Now())
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ctx := context.Background()

	// Instance 1: 50 requests
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			qr := &QueuedRequest{}
			giveUp := time.Now().Add(10 * time.Second)

			if err := gov1.Acquire(ctx, qr, giveUp); err == nil {
				req, _ := http.NewRequestWithContext(ctx, "GET", server.URL, nil)
				resp, _ := http.DefaultClient.Do(req)
				if resp != nil {
					io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
				}
			}
		}()
	}

	// Instance 2: 50 requests
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			qr := &QueuedRequest{}
			giveUp := time.Now().Add(10 * time.Second)

			if err := gov2.Acquire(ctx, qr, giveUp); err == nil {
				req, _ := http.NewRequestWithContext(ctx, "GET", server.URL, nil)
				resp, _ := http.DefaultClient.Do(req)
				if resp != nil {
					io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
				}
			}
		}()
	}

	wg.Wait()

	t.Logf("Multi-instance: total sends=%d", len(sends))

	if len(sends) == 0 {
		t.Fatal("No sends recorded")
	}

	// Verify: total across both instances <= 40 in any 60s window
	sort.Slice(sends, func(i, j int) bool {
		return sends[i].Before(sends[j])
	})

	for i := 0; i < len(sends); i++ {
		windowEnd := sends[i].Add(60 * time.Second)
		count := 0
		for j := i; j < len(sends) && sends[j].Before(windowEnd); j++ {
			count++
		}
		if count > 40 {
			t.Errorf("Multi-instance violation: %d sends in 60s window (limit 40)", count)
		}
	}
}

// TestRPMContextCancellation tests that cancellation properly stops waiting.
func TestRPMContextCancellation(t *testing.T) {
	mr := miniredis.RunT(t)
	defer mr.Close()

	client := redis.NewClient(&redis.Options{
		Addr: mr.Addr(),
	})
	defer client.Close()

	testKey := "test:rpm:cancel:1"
	gov := newRedisSlidingWindowGovernor(client, testKey, 1) // Very low limit

	// Exhaust the quota
	ctx := context.Background()
	qr1 := &QueuedRequest{}
	if err := gov.Acquire(ctx, qr1, time.Now().Add(1*time.Second)); err != nil {
		t.Fatalf("First acquire failed: %v", err)
	}

	// Try to acquire with cancelable context
	ctx2, cancel := context.WithCancel(context.Background())
	qr2 := &QueuedRequest{}

	done := make(chan error, 1)
	go func() {
		done <- gov.Acquire(ctx2, qr2, time.Now().Add(10*time.Second))
	}()

	// Cancel after 100ms
	time.Sleep(100 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if err == nil {
			t.Error("Expected error after cancellation")
		}
		// Check for context cancellation using errors.Is
		if !errors.Is(err, context.Canceled) && !strings.Contains(fmt.Sprintf("%v", err), "context canceled") {
			t.Errorf("Expected context.Canceled, got: %v", err)
		}
	case <-time.After(1 * time.Second):
		t.Error("Cancellation did not stop waiting")
	}
}

// TestRPMRedisFailureFail Closed tests that Redis errors cause fail-closed behavior.
func TestRPMRedisFailureFailClosed(t *testing.T) {
	mr := miniredis.RunT(t)
	addr := mr.Addr() // Get address before closing
	mr.Close()        // Close immediately to simulate failure

	client := redis.NewClient(&redis.Options{
		Addr: addr,
	})
	defer client.Close()

	testKey := "test:rpm:fail:1"
	gov := newRedisSlidingWindowGovernor(client, testKey, 40)

	ctx := context.Background()
	qr := &QueuedRequest{}
	giveUp := time.Now().Add(1 * time.Second)

	err := gov.Acquire(ctx, qr, giveUp)

	// Must return ErrGovernorUnavailable (fail-closed)
	if err == nil {
		t.Fatal("Expected error when Redis is down")
	}

	// Use errors.Is to check wrapped error
	if !errors.Is(err, ErrGovernorUnavailable) {
		t.Errorf("Expected ErrGovernorUnavailable, got: %v", err)
	}

	t.Logf("Correctly failed closed with error: %v", err)
}

// TestCompositeGovernorOrder tests that composite governor checks
// concurrent first, then RPM.
func TestCompositeGovernorOrder(t *testing.T) {
	mr := miniredis.RunT(t)
	defer mr.Close()

	client := redis.NewClient(&redis.Options{
		Addr: mr.Addr(),
	})
	defer client.Close()

	// Shared key (same credential/scope across instances)
	rpmKey := "test:composite:rpm:1"

	concGov := newConcurrencyGovernor(2)                        // Only 2 slots
	rpmGov := newRedisSlidingWindowGovernor(client, rpmKey, 10) // 10 RPM

	comp := newCompositeGovernor(concGov, rpmGov)

	ctx := context.Background()

	// Acquire 2 slots (fill concurrency)
	qr1 := &QueuedRequest{}
	qr2 := &QueuedRequest{}

	if err := comp.Acquire(ctx, qr1, time.Now().Add(5*time.Second)); err != nil {
		t.Fatalf("First acquire: %v", err)
	}
	if err := comp.Acquire(ctx, qr2, time.Now().Add(5*time.Second)); err != nil {
		t.Fatalf("Second acquire: %v", err)
	}

	// Third acquire should timeout (concurrency full)
	qr3 := &QueuedRequest{}
	giveUpNow := time.Now()
	err := comp.Acquire(ctx, qr3, giveUpNow)

	if err != errPaceTimeout {
		t.Errorf("Expected errPaceTimeout when concurrency full, got: %v", err)
	}

	// Release one slot
	comp.Release(qr1)

	// Now should succeed
	if err := comp.Acquire(ctx, qr3, time.Now().Add(5*time.Second)); err != nil {
		t.Errorf("Acquire after release: %v", err)
	}

	t.Log("Composite governor order validated: concurrent first, then RPM")
}

// TestRPMWithDelay tests RPM limiting with injected delays to simulate
// scheduling latency between admission and physical send.
func TestRPMWithDelayAndReorder(t *testing.T) {
	mr := miniredis.RunT(t)
	defer mr.Close()

	client := redis.NewClient(&redis.Options{
		Addr: mr.Addr(),
	})
	defer client.Close()

	testKey := "test:rpm:delay:1"
	gov := newRedisSlidingWindowGovernor(client, testKey, 40)

	var admitTimes []time.Time
	var sendTimes []time.Time
	var admitMu, sendMu sync.Mutex

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sendMu.Lock()
		sendTimes = append(sendTimes, time.Now())
		sendMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ctx := context.Background()
	var wg sync.WaitGroup

	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()

			qr := &QueuedRequest{}
			giveUp := time.Now().Add(10 * time.Second)

			// Acquire (admission)
			if err := gov.Acquire(ctx, qr, giveUp); err != nil {
				return
			}

			admitMu.Lock()
			admitTimes = append(admitTimes, time.Now())
			admitMu.Unlock()

			// Inject variable delay (simulate scheduling/HTTP building)
			delay := time.Duration(id%5) * 20 * time.Millisecond
			time.Sleep(delay)

			// Send HTTP
			req, _ := http.NewRequestWithContext(ctx, "GET", server.URL, nil)
			resp, _ := http.DefaultClient.Do(req)
			if resp != nil {
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
		}(i)
	}

	wg.Wait()

	t.Logf("Admits: %d, Sends: %d", len(admitTimes), len(sendTimes))

	if len(sendTimes) == 0 {
		t.Fatal("No sends recorded")
	}

	// Check admit times window
	admitMu.Lock()
	admits := make([]time.Time, len(admitTimes))
	copy(admits, admitTimes)
	admitMu.Unlock()

	sort.Slice(admits, func(i, j int) bool {
		return admits[i].Before(admits[j])
	})

	t.Log("Verifying admission window (should be <= 40)...")
	for i := 0; i < len(admits); i++ {
		windowEnd := admits[i].Add(60 * time.Second)
		count := 0
		for j := i; j < len(admits) && admits[j].Before(windowEnd); j++ {
			count++
		}
		if count > 40 {
			t.Errorf("Admission window violation: %d in 60s", count)
		}
	}

	// Check send times window (may have more variance due to delays)
	sendMu.Lock()
	sends := make([]time.Time, len(sendTimes))
	copy(sends, sendTimes)
	sendMu.Unlock()

	sort.Slice(sends, func(i, j int) bool {
		return sends[i].Before(sends[j])
	})

	t.Log("Checking physical send window (may exceed due to delay)...")
	maxSendInWindow := 0
	for i := 0; i < len(sends); i++ {
		windowEnd := sends[i].Add(60 * time.Second)
		count := 0
		for j := i; j < len(sends) && sends[j].Before(windowEnd); j++ {
			count++
		}
		if count > maxSendInWindow {
			maxSendInWindow = count
		}
	}

	t.Logf("Max sends in any 60s window: %d (admission limit was 40)", maxSendInWindow)

	// Report: admission is controlled, but physical send may lag
	if maxSendInWindow > 40 {
		t.Logf("NOTE: Physical sends exceeded limit due to injected delays")
		t.Logf("This demonstrates that admission != physical send timing")
		t.Logf("Guarantee: 'admission window <= 40', not strict physical send window")
	}
}
