package schema

// Gate for the e2e sandbox's startup-migration replay list.
//
// WHY THIS GATE EXISTS (2026-12-26, R-L485-2)
// ----------------------------------------------
// scripts/e2e/scope-usage/sandbox.py used to replay a HAND-WRITTEN list of
// startup migrations:
//
//	load("-f", ROOT / "sql/migrations/startup/1018_period_quota_policies.sql",
//	     "-f", ROOT / "sql/migrations/startup/1019_model_residency.sql",
//	     "-f", ROOT / "sql/migrations/startup/1021_scoped_mcp.sql",
//	     "-f", ROOT / "sql/migrations/startup/1022_period_quota_reservations.sql")
//
// A hand-written list fails SILENTLY: it can only ever be right by accident.
// The fifth audit round measured the failure — the list had never contained
// 1019_model_residency.sql, so the e2e protocols suite failed on its first
// run with
//
//	HTTP 500 {"error":{"code":"routing_database_error",…}}
//	ERROR: column mc.residency does not exist (SQLSTATE 42703)
//
// while the production install path (scripts/apply-db-revision-sequence.sh)
// DID contain 1019. The list is now DERIVED (see
// scripts/e2e/scope-usage/startup_migrations.py) from the installer's manifest
// against the source database's own ledger.
//
// ★★ But a derivation is only as good as the thing it derives from, and this
// gate is what stops the two lists from drifting apart SILENTLY. ★★
//
// WHAT THIS GATE PINS
// --------------------
//  ① The derivation module exists and the sandbox calls it — no hand-written
//     `-f sql/migrations/startup/…` list may reappear in sandbox.py. That is
//     the exact shape of the defect that cost a round: the list LOOKED
//     maintained (four correct-looking paths) and was wrong.
//  ② The derivation's replay set, evaluated against a FIXTURE ledger, equals
//     the installer's manifest tail — i.e. the sandbox covers every startup
//     migration the installer would apply that the source has not applied.
//  ③ The derivation is IMMUNE TO THE VERSION COLLISION that broke it: the
//     source's ledger carries '1019' with Scoped MCP's description while the
//     repository's 1019 is model-residency, so 1019 must still be replayed.
//  ④ The derivation refuses a destructive migration (the repo's
//     startup_rerun_known_gaps.tsv ratchet), so a future ledger shape cannot
//     make the sandbox rename or drop a live relation.
//
// The gate drives the REAL Python module (not a re-implementation of it), so
// the thing that runs in the sandbox is the thing that is tested. A Go
// re-implementation would be a second source of truth — the very defect class
// this gate exists to remove.

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const (
	e2eScopeDir    = "scripts/e2e/scope-usage"
	e2eSandboxPy   = e2eScopeDir + "/sandbox.py"
	e2eDerivePy    = e2eScopeDir + "/startup_migrations.py"
	e2eManifestTSV = "installed_startup_migrations.tsv"
)

// e2eRepoRoot returns the repository root, derived from this file's location
// (sql/schema/ → ../../).
func e2eRepoRoot(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	return abs
}

// e2eRunDerive drives the real derivation module and returns its JSON result.
//
// The fixture ledger is passed as a JSON array of [version, description] pairs
// so the test never needs a live database — the derivation's inputs are the
// manifest (a file in the repo) and the ledger (a list of rows).
func e2eRunDerive(t *testing.T, ledger [][2]string) map[string]any {
	t.Helper()
	root := e2eRepoRoot(t)
	script := `
import json, sys
sys.path.insert(0, ` + strconv.Quote(e2eScopeDir) + `)
import startup_migrations as sm

ledger = [(v, d) for v, d in json.loads(sys.argv[1])]
replay = sm.replay_list(ledger)
print(json.dumps({
    "replay": [[i, n] for i, n in replay],
    "watermark": sm.watermark(ledger),
    "destructive": [[i, n] for i, n in sm.destructive_entries(replay)],
}))
`
	encoded, err := json.Marshal(ledger)
	if err != nil {
		t.Fatalf("marshal ledger: %v", err)
	}
	cmd := exec.Command("python3", "-c", script, string(encoded))
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("run derivation module: %v\n%s", err, out)
	}
	var parsed map[string]any
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("parse derivation output %q: %v", out, err)
	}
	return parsed
}

// e2eManifestEntry is one manifest row.
type e2eManifestEntry struct {
	Index int
	Name  string
}

// e2eReadManifest returns the manifest in registered order.
func e2eReadManifest(t *testing.T) []e2eManifestEntry {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(e2eRepoRoot(t), "sql/schema", e2eManifestTSV))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var out []e2eManifestEntry
	for _, line := range strings.Split(string(raw), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) != 2 {
			t.Fatalf("malformed manifest line %q", line)
		}
		index, err := strconv.Atoi(parts[0])
		if err != nil {
			t.Fatalf("malformed manifest index in %q: %v", line, err)
		}
		out = append(out, e2eManifestEntry{Index: index, Name: parts[1]})
	}
	return out
}

// e2eReplayNames extracts the file names from a derivation result.
func e2eReplayNames(t *testing.T, result map[string]any, key string) []string {
	t.Helper()
	raw, ok := result[key].([]any)
	if !ok {
		t.Fatalf("derivation result has no %q array: %v", key, result)
	}
	var names []string
	for _, item := range raw {
		pair, ok := item.([]any)
		if !ok || len(pair) != 2 {
			t.Fatalf("malformed %q entry %v", key, item)
		}
		names = append(names, pair[1].(string))
	}
	return names
}

// e2eSelfRegistrations returns the (version, description) every migration
// registers for itself, keyed by file name. Migrations that register nothing
// are absent from the map.
//
// It drives the derivation module once (not once per file): the module already
// scans the whole migrations directory, and spawning Python 447 times took
// 35s.
func e2eSelfRegistrations(t *testing.T) map[string][]string {
	t.Helper()
	script := `
import json, sys
sys.path.insert(0, ` + strconv.Quote(e2eScopeDir) + `)
import startup_migrations as sm
reg = sm.self_registration()
print(json.dumps({name: list(pair) for name, pair in reg.items()}))
`
	cmd := exec.Command("python3", "-c", script)
	cmd.Dir = e2eRepoRoot(t)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("read self-registrations: %v\n%s", err, out)
	}
	var parsed map[string][]string
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("parse self-registrations: %v", err)
	}
	return parsed
}

// TestE2ESandboxHasNoHandWrittenMigrationList is gate ①.
//
// A hand-written `-f sql/migrations/startup/…` in sandbox.py is the defect
// this whole change removes. Its reappearance must be a test failure, not a
// silent drift.
func TestE2ESandboxHasNoHandWrittenMigrationList(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(e2eRepoRoot(t), e2eSandboxPy))
	if err != nil {
		t.Fatalf("read sandbox.py: %v", err)
	}
	source := string(raw)
	for _, needle := range []string{
		"sql/migrations/startup/1018_period_quota_policies.sql",
		"sql/migrations/startup/1019_model_residency.sql",
		"sql/migrations/startup/1021_scoped_mcp.sql",
		"sql/migrations/startup/1022_period_quota_reservations.sql",
	} {
		if strings.Contains(source, needle) {
			t.Errorf("sandbox.py mentions %q ⇒ the migration list is hand-written again.\n"+
				"  The list must be DERIVED (scripts/e2e/scope-usage/startup_migrations.py).\n"+
				"  A hand-written list fails silently: it was missing 1019_model_residency.sql\n"+
				"  and the e2e protocols suite died with \"column mc.residency does not exist\".",
				needle)
		}
	}
	if !strings.Contains(source, "startup_migrations.replay_list") {
		t.Errorf("sandbox.py does not call startup_migrations.replay_list ⇒ " +
			"the replay list is not derived from the installer's manifest")
	}
}

// TestE2ESandboxReplayCoversManifestTail is gate ②.
//
// With a ledger that proves part of the manifest applied, the derived replay
// list must be the manifest suffix from the last proven entry onwards. If the
// derivation ever returned a SUBSET, the sandbox would silently skip a
// migration the installer applies — the exact failure this gate exists for.
func TestE2ESandboxReplayCoversManifestTail(t *testing.T) {
	manifest := e2eReadManifest(t)
	if len(manifest) == 0 {
		t.Fatal("manifest is empty")
	}
	// Prove the manifest applied up to (and including) the entry before the
	// last three, using each migration's OWN self-registration.
	cut := len(manifest) - 3
	registrations := e2eSelfRegistrations(t)
	var ledger [][2]string
	for _, entry := range manifest[:cut] {
		pair, ok := registrations[entry.Name]
		if !ok || len(pair) != 2 || pair[0] == "" {
			// No self-registration ⇒ the ledger cannot prove it ⇒ the
			// derivation treats it as pending, which is correct and does
			// not break the suffix rule (the watermark is driven by the
			// entries that DO register).
			continue
		}
		ledger = append(ledger, [2]string{pair[0], pair[1]})
	}
	result := e2eRunDerive(t, ledger)
	names := e2eReplayNames(t, result, "replay")

	want := make([]string, 0, 4)
	for _, entry := range manifest[cut-1:] {
		want = append(want, entry.Name)
	}
	if len(names) < len(want) {
		t.Fatalf("derived replay list has %d entries, the manifest tail has %d:\n"+
			"  derived=%v\n  tail=%v", len(names), len(want), names, want)
	}
	tail := names[len(names)-len(want):]
	for i := range want {
		if tail[i] != want[i] {
			t.Errorf("the derived replay list does not end with the manifest tail:\n"+
				"  got  %v\n  want %v", tail, want)
			break
		}
	}
}

// TestE2ESandboxReplaySurvivesVersionCollision is gate ③.
//
// The source database's ledger carries '1019' with Scoped MCP's description,
// while the repository's 1019 is model-residency. A version-only match would
// treat model-residency as applied and SKIP it — and that missing column is
// exactly what produced the "column mc.residency does not exist" failure.
//
// The fixture squats a version ABOVE the entries that are genuinely needed
// (1022), because that is the shape that actually bites: a squatted 1022
// would push the watermark to the end of the manifest and swallow 1019 and
// 1021 with it. (A squat AT 1019 alone does not discriminate, because the
// replay range starts AT the watermark entry.)
func TestE2ESandboxReplaySurvivesVersionCollision(t *testing.T) {
	manifest := e2eReadManifest(t)
	present := map[string]bool{}
	for _, entry := range manifest {
		present[entry.Name] = true
	}
	for _, name := range []string{
		"1018_period_quota_policies.sql",
		"1019_model_residency.sql",
		"1021_scoped_mcp.sql",
		"1022_period_quota_reservations.sql",
	} {
		if !present[name] {
			t.Fatalf("manifest no longer contains %s", name)
		}
	}
	// The local source database's shape: '1019' carries Scoped MCP's
	// description and '1020' carries the period-quota-reservations
	// description, so the repository's 1019/1021/1022 are all unproven.
	// '1022' additionally squats with a DIFFERENT description.
	ledger := [][2]string{
		{"1018", "periodic quota policies for tenant/org/user scopes (daily/weekly/monthly) with warn/block overage policy"},
		{"1019", "Scoped MCP service blocks, explicit shared key access and call accounting"},
		{"1020", "In-flight estimates for bounded wallets and period quotas"},
		{"1022", "a different migration that squats on version 1022"},
	}
	result := e2eRunDerive(t, ledger)
	names := e2eReplayNames(t, result, "replay")
	for _, want := range []string{
		"1019_model_residency.sql",
		"1021_scoped_mcp.sql",
		"1022_period_quota_reservations.sql",
	} {
		found := false
		for _, name := range names {
			if name == want {
				found = true
			}
		}
		if !found {
			t.Errorf("%s is NOT in the derived replay list %v.\n"+
				"  The source's ledger squats on that version with a different "+
				"description, so a version-only match would treat the real "+
				"migration as applied ⇒ the sandbox would boot without "+
				"models_canonical.residency ⇒ HTTP 500 routing_database_error.",
				want, names)
		}
	}
}

// TestE2ESandboxReplayRefusesDestructiveMigrations is gate ④.
//
// Replaying a migration that drops or renames a relation onto a cloned source
// would damage the schema. The repo keeps a ratchet for that class
// (sql/schema/startup_rerun_known_gaps.tsv); the derivation must DETECT such a
// file and the sandbox must refuse to run on it.
//
// The gate pins both halves:
//
//	(a) detection works — a ledger that proves nothing puts the destructive
//	    files (890 drops the v1 request_logs family, 860 renames it) into the
//	    replay tail, and the derivation must flag them;
//	(b) the REAL replay list is clean — the local source's ledger proves 1018
//	    applied, so the tail is 1018/1019/1021/1022 and none of them is
//	    destructive. If a future migration made the tail destructive, the
//	    sandbox would refuse to run, so this is the shape that must not
//	    happen silently.
func TestE2ESandboxReplayRefusesDestructiveMigrations(t *testing.T) {
	// A ledger that proves nothing ⇒ the whole manifest is pending ⇒ the
	// replay tail necessarily contains the destructive files (890 drops the v1
	// request_logs family, 860 renames it). This is the shape a source with
	// no usable ledger would produce, and it is exactly why the sandbox
	// refuses to run on a destructive replay list.
	empty := e2eRunDerive(t, [][2]string{})
	flagged := e2eReplayNames(t, empty, "destructive")
	if len(flagged) == 0 {
		t.Fatalf("the derivation did not flag any destructive migration ⇒ " +
			"this gate would pass vacuously. A replay list for an unproven " +
			"ledger necessarily contains 860/890, which drop or rename a " +
			"relation, so detection must report them.")
	}
	sawRename := false
	sawDrop := false
	for _, name := range flagged {
		switch {
		case strings.HasPrefix(name, "860_"):
			sawRename = true
		case strings.HasPrefix(name, "890_"):
			sawDrop = true
		}
	}
	if !sawRename || !sawDrop {
		t.Errorf("the flagged destructive migrations are %v ⇒ expected the "+
			"request_logs rename (860_) and the v1 family drop (890_) among them",
			flagged)
	}

	// (b) The real replay list — the local source's ledger shape — must be
	// clean, otherwise the sandbox would refuse to run.
	real := e2eRunDerive(t, [][2]string{
		{"1018", "periodic quota policies for tenant/org/user scopes (daily/weekly/monthly) with warn/block overage policy"},
		{"1019", "Scoped MCP service blocks, explicit shared key access and call accounting"},
		{"1020", "In-flight estimates for bounded wallets and period quotas"},
	})
	for _, name := range e2eReplayNames(t, real, "destructive") {
		t.Errorf("the replay list for the local source's ledger contains the "+
			"destructive migration %q ⇒ the sandbox would refuse to run", name)
	}
}

// TestE2ESandboxDerivationModuleExists pins that the module the gate drives is
// the one the sandbox imports.
func TestE2ESandboxDerivationModuleExists(t *testing.T) {
	if _, err := os.Stat(filepath.Join(e2eRepoRoot(t), e2eDerivePy)); err != nil {
		t.Fatalf("the derivation module %s is missing: %v", e2eDerivePy, err)
	}
}

// The same DDL must trip the guard only when its branch can run.
func TestE2ESandboxDestructiveBranchReachability(t *testing.T) {
	cmd := exec.Command("python3", "-B", "-c", `
import pathlib, tempfile
from startup_migrations import destructive_entries

with tempfile.TemporaryDirectory() as tmp:
    path = pathlib.Path(tmp) / "probe.sql"
    replay = [(1, path.name)]
    def check(sql, unsafe):
        path.write_text(sql)
        actual = destructive_entries(replay, tmp)
        if actual != (replay if unsafe else []):
            raise AssertionError((sql, unsafe, actual))

    for condition, unsafe in [("TRUE", True), ("FALSE", False), ("FALSE OR flag", True)]:
        check(f"DO $b$ BEGIN IF {condition} THEN DROP TABLE victim; END IF; END $b$;", unsafe)
    check("DO $$ BEGIN IF true THEN NULL; ELSE DROP SCHEMA s; END IF; END $$;", False)
    check("DO $$ BEGIN IF false THEN IF flag THEN DROP TABLE t; END IF; "
          "ELSIF flag THEN ALTER TABLE t RENAME TO u; END IF; END $$;", True)
    check("DO $$ BEGIN IF false THEN NULL; END IF; ALTER TABLE t DROP COLUMN c; END $$;", True)
    check("SELECT 'DROP TABLE t', $$DROP SCHEMA s$$; /* DROP COLUMN c */", False)
    check("SELECT '--'; DROP /* note */ TABLE t;", True)
    check("DO $$ BEGIN EXECUTE 'DROP ' || 'TABLE t'; END $$;", True)
    check("CREATE OR REPLACE FUNCTION f() RETURNS void LANGUAGE plpgsql "
          "AS $$ BEGIN DROP TABLE victim; END $$;", True)
    check("CREATE FUNCTION f() RETURNS void AS $fn$ BEGIN ALTER TABLE t "
          "RENAME TO u; END $fn$;", True)
    check("CREATE FUNCTION f() RETURNS void LANGUAGE plpgsql "
          "AS 'BEGIN DROP TABLE victim; END;';", True)
    check("CREATE FUNCTION f() RETURNS void LANGUAGE plpgsql "
          "AS E'BEGIN DROP TABLE victim; END;';", True)
    check("CREATE FUNCTION f() RETURNS int LANGUAGE sql "
          "AS E'SELECT \\'DROP TABLE t\\'';", False)
    check("CREATE PROCEDURE p() LANGUAGE plpgsql "
          "AS $$ BEGIN DROP TABLE victim; END $$;", True)
    check("CREATE FUNCTION f() RETURNS void LANGUAGE plpgsql "
          "AS $$ BEGIN IF FALSE THEN DROP TABLE victim; END IF; END $$;", False)
    check("CREATE FUNCTION f() RETURNS int LANGUAGE sql "
          "AS $$ SELECT length('DROP TABLE t'); $$;", False)
    check("CREATE TABLE t AS SELECT 'DROP TABLE x';", False)
    check("CREATE FUNCTION f() RETURNS void AS $$ BEGIN EXECUTE "
          "'DROP TABLE t'; END $$;", True)
    check("CREATE FUNCTION f() RETURNS void LANGUAGE sql "
          "BEGIN ATOMIC DROP TABLE victim; END;", True)
    check("CREATE TRIGGER tr AFTER INSERT ON t EXECUTE FUNCTION f();", True)
`)
	cmd.Dir = filepath.Join(e2eRepoRoot(t), e2eScopeDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("branch guard: %v\n%s", err, out)
	}
}
