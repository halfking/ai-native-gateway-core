package telemetry

import (
	"strconv"
	"testing"
	"time"
)

func TestFailureBurst(t *testing.T) {
	var b failureBursts
	now := time.Now()
	kind := "empty_response"
	e := &RequestLogEntry{ErrorKind: &kind}
	for i := 0; i < 5; i++ {
		e.RequestID = strconv.Itoa(i)
		if got := b.observe(e, now); got != (i == 4) {
			t.Fatalf("event %d alert=%t", i, got)
		}
		if b.observe(e, now) {
			t.Fatal("duplicate alert")
		}
	}
	now = now.Add(6 * time.Minute)
	for i := 0; i < 5; i++ {
		if b.observe(e, now) {
			t.Fatal("repeated request counted twice")
		}
	}
	e.Success = true
	for i := 0; i < 6; i++ {
		e.RequestID = strconv.Itoa(i)
		if b.observe(e, now) {
			t.Fatal("success counted")
		}
	}
	e.Success = false
	kind = "user-controlled"
	for i := 0; i < 6; i++ {
		e.RequestID = strconv.Itoa(i)
		if b.observe(e, now) {
			t.Fatal("unbounded error label")
		}
	}
	if len(b.windows) != 1 {
		t.Fatal("unexpected series")
	}
}
