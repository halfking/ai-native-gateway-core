package admin

import (
	"testing"
)

// TestValidConcurrencyModesIncludesComposite pins the accepted
// concurrency_mode value set. The composite mode "rpm_and_concurrent"
// (strict sliding-window RPM AND in-flight cap, both enforced) was added
// 2026-12-28; it must stay in the whitelist together with the four legacy
// single-dimension modes.
//
// The list is duplicated in the database as the CHECK constraint
// chk_credentials_concurrency_mode (migration V373), so the two must agree.
func TestValidConcurrencyModesIncludesComposite(t *testing.T) {
	legacy := []string{"concurrency", "rpm", "tpm", "disabled"}
	for _, mode := range legacy {
		if !isValidConcurrencyMode(mode) {
			t.Errorf("legacy mode %q must stay valid", mode)
		}
	}

	if !isValidConcurrencyMode("rpm_and_concurrent") {
		t.Error("composite mode rpm_and_concurrent must be valid")
	}

	// Unknown modes stay rejected.
	for _, mode := range []string{"", "rpm_and_tpm", "RPM", "concurrent", "limit"} {
		if isValidConcurrencyMode(mode) {
			t.Errorf("mode %q must be rejected", mode)
		}
	}
}

// TestValidConcurrencyModesMatchesDatabaseConstraint keeps the Go whitelist
// and the SQL CHECK constraint in sync. The SQL side is the source of truth
// for what the database accepts; a divergence means either the API rejects
// a value the DB would accept, or the API accepts a value the DB rejects.
func TestValidConcurrencyModesMatchesDatabaseConstraint(t *testing.T) {
	// The exact set the V373 CHECK constraint allows.
	dbAllowed := map[string]bool{
		"concurrency": true, "rpm": true, "tpm": true,
		"rpm_and_concurrent": true, "disabled": true,
	}

	for mode := range validConcurrencyModes {
		if !dbAllowed[mode] {
			t.Errorf("mode %q accepted by API but rejected by DB CHECK constraint", mode)
		}
	}
	for mode := range dbAllowed {
		if !validConcurrencyModes[mode] {
			t.Errorf("mode %q accepted by DB CHECK constraint but rejected by API", mode)
		}
	}
}
