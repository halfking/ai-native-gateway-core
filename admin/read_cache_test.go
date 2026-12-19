package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pashagolub/pgxmock/v4"
)

func TestReadCache_CacheHitAndTTL(t *testing.T) {
	c := newReadCache(8)
	var calls int32
	compute := func(context.Context) (string, error) {
		atomic.AddInt32(&calls, 1)
		return "v1", nil
	}
	got, err := computeCached(context.Background(), c, "k", time.Minute, compute)
	if err != nil || got != "v1" {
		t.Fatalf("first call = %q, %v", got, err)
	}
	got, err = computeCached(context.Background(), c, "k", time.Minute, compute)
	if err != nil || got != "v1" {
		t.Fatalf("second call = %q, %v", got, err)
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("compute calls = %d, want 1 (second hit must be cached)", calls)
	}
	// 不同 key 各自计算。
	if _, err := computeCached(context.Background(), c, "other", time.Minute, compute); err != nil {
		t.Fatal(err)
	}
	if atomic.LoadInt32(&calls) != 2 {
		t.Fatalf("compute calls = %d, want 2 for different key", calls)
	}
}

func TestReadCache_TTLExpiry(t *testing.T) {
	c := newReadCache(8)
	c.set("k", "old", 20*time.Millisecond)
	if v, ok := c.get("k"); !ok || v != "old" {
		t.Fatalf("expected fresh entry, got %v %v", v, ok)
	}
	time.Sleep(35 * time.Millisecond)
	if _, ok := c.get("k"); ok {
		t.Fatalf("entry must expire after TTL")
	}
}

func TestReadCache_SingleFlightMergesConcurrent(t *testing.T) {
	c := newReadCache(8)
	var calls int32
	started := make(chan struct{})
	release := make(chan struct{})
	compute := func(context.Context) (int, error) {
		n := atomic.AddInt32(&calls, 1)
		if n == 1 {
			close(started)
			<-release
		}
		return 42, nil
	}
	var wg sync.WaitGroup
	results := make([]int, 6)
	errs := make([]error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = computeCached(context.Background(), c, "same", time.Minute, compute)
		}(i)
	}
	<-started
	time.Sleep(10 * time.Millisecond)
	close(release)
	wg.Wait()
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("compute calls = %d, want 1 (singleflight)", calls)
	}
	for i := range results {
		if errs[i] != nil || results[i] != 42 {
			t.Fatalf("waiter %d got %v, %v", i, results[i], errs[i])
		}
	}
}

func TestReadCache_ErrorAndUncacheableAreNotStored(t *testing.T) {
	c := newReadCache(8)
	var calls int32
	_, err := computeCached(context.Background(), c, "err", time.Minute, func(context.Context) (int, error) {
		atomic.AddInt32(&calls, 1)
		return 0, errors.New("boom")
	})
	if err == nil {
		t.Fatal("expected error")
	}
	if _, err := computeCached(context.Background(), c, "err", time.Minute, func(context.Context) (int, error) {
		atomic.AddInt32(&calls, 1)
		return 7, nil
	}); err != nil {
		t.Fatal(err)
	}
	if atomic.LoadInt32(&calls) != 2 {
		t.Fatalf("error result must not be cached; calls=%d", calls)
	}

	raw, err := c.getOrCompute(context.Background(), "skip", time.Minute, func(context.Context) (any, error) {
		return uncacheable{Value: "transient"}, nil
	})
	if err != nil || raw != "transient" {
		t.Fatalf("uncacheable result = %v, %v", raw, err)
	}
	if _, ok := c.get("skip"); ok {
		t.Fatal("uncacheable value must not be stored")
	}
}

func TestReadCache_BoundedEvictionAndDeletePrefix(t *testing.T) {
	c := newReadCache(2)
	c.set("a", 1, time.Minute)
	c.set("b", 2, time.Minute)
	c.set("c", 3, time.Minute)
	if c.ll.Len() != 2 {
		t.Fatalf("len = %d, want max 2", c.ll.Len())
	}
	if _, ok := c.get("a"); ok {
		t.Fatal("oldest entry must be evicted")
	}
	c.set("p:1", 1, time.Minute)
	c.set("p:2", 2, time.Minute)
	c.deletePrefix("p:")
	if _, ok := c.get("p:1"); ok {
		t.Fatal("p:1 must be deleted")
	}
	if _, ok := c.get("p:2"); ok {
		t.Fatal("p:2 must be deleted")
	}
}

func TestUsageStats_SecondCallServedFromCache(t *testing.T) {
	h, mock, _ := newOrgsTestFixture(t)
	mock.ExpectQuery("FROM usage_facts").
		WithArgs(pgxmock.AnyArg(), pgxmock.AnyArg(), "acme").
		WillReturnRows(pgxmock.NewRows([]string{
			"model_count", "total_requests", "total_tokens", "input_tokens",
			"output_tokens", "cache_tokens", "consumed_credits", "success_requests",
		}).AddRow(int64(1), int64(5), int64(100), int64(60), int64(40), int64(10), int64(7), int64(5)))

	req := httptest.NewRequest(http.MethodGet, "/api/admin/billing/usage-stats?scope=tenant&tenant_id=acme&start=2026-12-01&end=2026-12-10", nil)
	rec1 := httptest.NewRecorder()
	h.handleUsageStats(rec1, req)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	rec2 := httptest.NewRecorder()
	h.handleUsageStats(rec2, req)
	if rec2.Code != http.StatusOK {
		t.Fatalf("second status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	if rec1.Body.String() != rec2.Body.String() {
		t.Fatalf("cached body mismatch:\n%s\n%s", rec1.Body.String(), rec2.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("second call must not hit SQL: %v", err)
	}
}

func TestServeDashboardAPI_CachesSuccessfulGET(t *testing.T) {
	h := &Handler{}
	var calls int32
	next := func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]int{"n": int(atomic.LoadInt32(&calls))})
	}
	makeReq := func() *http.Request {
		req := httptest.NewRequest(http.MethodGet, "/api/admin/dashboard/v2/session-overview?days=7", nil)
		return SetAuthContext(req, &AuthContext{UserID: 1, TenantID: "default", Role: "super_admin"})
	}
	rec1 := httptest.NewRecorder()
	h.serveDashboardAPI(rec1, makeReq(), next)
	if rec1.Code != http.StatusOK || rec1.Header().Get("Content-Type") == "" {
		t.Fatalf("first response status=%d headers=%v", rec1.Code, rec1.Header())
	}
	rec2 := httptest.NewRecorder()
	h.serveDashboardAPI(rec2, makeReq(), next)
	if rec2.Code != http.StatusOK {
		t.Fatalf("second status=%d", rec2.Code)
	}
	if rec1.Body.String() != rec2.Body.String() {
		t.Fatalf("cached response mismatch: %q vs %q", rec1.Body.String(), rec2.Body.String())
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("handler calls = %d, want 1 (second GET served from cache)", calls)
	}
	// 不同租户作用域不得命中同一缓存条目。
	otherReq := httptest.NewRequest(http.MethodGet, "/api/admin/dashboard/v2/session-overview?days=7", nil)
	otherReq = SetAuthContext(otherReq, &AuthContext{UserID: 2, TenantID: "acme", Role: "tenant_admin"})
	rec3 := httptest.NewRecorder()
	h.serveDashboardAPI(rec3, otherReq, next)
	if atomic.LoadInt32(&calls) != 2 {
		t.Fatalf("tenant-scoped request must not share cached response; calls=%d", calls)
	}
}

func TestServeDashboardAPI_DoesNotCacheErrors(t *testing.T) {
	h := &Handler{}
	var calls int32
	next := func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"boom"}`))
	}
	makeReq := func() *http.Request {
		req := httptest.NewRequest(http.MethodGet, "/api/admin/dashboard/errors?days=7", nil)
		return SetAuthContext(req, &AuthContext{UserID: 1, TenantID: "default", Role: "super_admin"})
	}
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		h.serveDashboardAPI(rec, makeReq(), next)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status=%d, want 500", rec.Code)
		}
	}
	if atomic.LoadInt32(&calls) != 2 {
		t.Fatalf("error responses must not be cached; calls=%d", calls)
	}
}
