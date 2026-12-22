package main

import (
	"os"
	"strings"
	"testing"
)

// TestQuotaRecoveryResetsQuarantinedBreaker guards the 2026-12-22
// routing-reliability fix (R-07 live failure): every authoritative quota
// recovery hook wired in main.go (credProbeV2, probeQueueWorker,
// credRecovery x2, balanceFloorGuard) must also release the credential's
// QUARANTINED in-process circuit breakers. Without this wiring, the DB and
// probe report the credential recovered (availability=ready/quota=ok) but
// routing keeps excluding it because StateQuarantined has no automatic
// release path — the original node can never be switched back to.
func TestQuotaRecoveryResetsQuarantinedBreaker(t *testing.T) {
	source, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(source)

	const call = "cm.ResetQuarantinedByCredential("
	// credProbeV2 + probeQueueWorker + credRecovery(2) + balanceFloorGuard(2).
	if got, want := strings.Count(text, call), 6; got < want {
		t.Fatalf("main.go: %s found %d time(s), want at least %d — a quota recovery hook lost the quarantine reset wiring", call, got, want)
	}
	for _, hook := range []string{
		"credProbeV2.SetOnQuotaRecovered(",
		"probeQueueWorker.SetOnQuotaRecovered(",
		"credRecovery.SetOnQuotaRecovered(",
		"balanceFloorGuard.SetOnCredentialRecovered(",
	} {
		idx := 0
		for {
			pos := strings.Index(text[idx:], hook)
			if pos < 0 {
				break
			}
			start := idx + pos
			// Look inside the closure body (bounded window).
			window := text[start : start+minInt(len(text)-start, 1600)]
			if !strings.Contains(window, call) {
				t.Fatalf("main.go: hook %q at offset %d does not call %s inside its closure", hook, start, call)
			}
			idx = start + len(hook)
		}
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
