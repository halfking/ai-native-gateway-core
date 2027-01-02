package main

import (
	"strings"
	"testing"
)

// r8_redis_carrier_wiring_test.go — R8（2027-W01）多实例载体的接线合同门。
//
// 只写 Redis 适配器库而不在 main 装配，生产就仍然是进程内实现（多实例各记
// 各的）——本门用 main.go 源码结构断言两处注入点都在 ursmV2Redis 守卫内。

func TestRateBackoffRedisCarrierWiredInMain(t *testing.T) {
	src := mainGoSource(t)

	const wiring = "credential.SetDefaultRateBackoff(credential.NewRedisRateBackoffTracker(ursmV2Redis))"
	pos := strings.Index(src, wiring)
	if pos < 0 {
		t.Fatal("main.go: missing credential.SetDefaultRateBackoff(credential.NewRedisRateBackoffTracker(ursmV2Redis)) — RateBackoff Redis carrier not wired")
	}
	// 必须在 ursmV2Redis 赋值之后、ursmV2Mgr 构造之前（同一 ursmV2Redis 可用分支）。
	assign := strings.Index(src, "ursmV2Redis = ursmRedis.Client()")
	if assign < 0 || assign > pos {
		t.Fatal("main.go: RateBackoff Redis wiring must come after ursmV2Redis is assigned")
	}
	if mgr := strings.Index(src, "ursmV2Mgr = ursmv2.New("); mgr < 0 || pos > mgr {
		t.Fatal("main.go: RateBackoff Redis wiring must stay in the ursmV2Redis branch before ursmV2Mgr construction")
	}
}

func TestRateSinkRedisCarrierWiredInMain(t *testing.T) {
	src := mainGoSource(t)

	const anchor = "router.StickyLoad = stickyLoadTracker"
	a := strings.Index(src, anchor)
	if a < 0 {
		t.Fatal("main.go: router.StickyLoad anchor not found")
	}
	const wiring = "router.RateSink = executors.NewRateSink(executors.NewRedisRateSink(ursmV2Redis))"
	rel := strings.Index(src[a:], wiring)
	if rel < 0 {
		t.Fatal("main.go: missing router.RateSink = executors.NewRateSink(executors.NewRedisRateSink(ursmV2Redis)) after router.StickyLoad")
	}
	pos := a + rel
	// 注入点必须在同一个 ursmV2Redis != nil 守卫块内（守卫与注入之间没有闭合花括号）。
	prefix := src[:pos]
	guard := strings.LastIndex(prefix, "if ursmV2Redis != nil {")
	if guard < 0 || pos-guard > 500 {
		t.Fatal("main.go: RateSink Redis wiring must sit inside an if ursmV2Redis != nil guard")
	}
	if strings.Contains(src[guard:pos], "}") {
		t.Fatal("main.go: RateSink Redis wiring escaped the if ursmV2Redis != nil guard block")
	}
}
