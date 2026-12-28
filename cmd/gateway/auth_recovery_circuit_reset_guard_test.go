package main

import (
	"os"
	"strings"
	"testing"
)

// TestAuthProbeRecoveryResetsAuthOpenedBreaker guards the 2026-12-28 R-08 fix
// wiring: every credential-probe success hook in main.go must call
// cm.ResetAuthOpenedByCredential so an auth-opened OPEN breaker is released
// once the probe confirms the key works again. The balance-floor recovery
// hooks (quota plane, no auth probe evidence) must NOT call it.
func TestAuthProbeRecoveryResetsAuthOpenedBreaker(t *testing.T) {
	source, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(source)

	const call = "cm.ResetAuthOpenedByCredential("
	if got := strings.Count(text, call); got < 4 {
		t.Fatalf("main.go: %s found %d time(s), want at least 4 (credProbeV2 + probeQueueWorker + credRecovery x2)", call, got)
	}
	for _, hook := range []string{
		"credProbeV2.SetOnQuotaRecovered(",
		"probeQueueWorker.SetOnQuotaRecovered(",
		"credRecovery.SetOnQuotaRecovered(",
	} {
		idx := 0
		seen := 0
		for {
			pos := strings.Index(text[idx:], hook)
			if pos < 0 {
				break
			}
			start := idx + pos
			window := text[start : start+minInt(len(text)-start, 1600)]
			if !strings.Contains(window, call) {
				t.Fatalf("main.go: probe hook %q at offset %d does not call %s inside its closure", hook, start, call)
			}
			seen++
			idx = start + len(hook)
		}
		if seen == 0 {
			t.Fatalf("main.go: probe hook %q not found", hook)
		}
	}
	for _, hook := range []string{
		"balanceFloorGuard.SetOnCredentialRecovered(",
	} {
		idx := 0
		for {
			pos := strings.Index(text[idx:], hook)
			if pos < 0 {
				break
			}
			start := idx + pos
			window := text[start : start+minInt(len(text)-start, 1600)]
			if strings.Contains(window, call) {
				t.Fatalf("main.go: quota-only hook %q at offset %d must not call %s (no auth probe evidence)", hook, start, call)
			}
			idx = start + len(hook)
		}
	}
}
