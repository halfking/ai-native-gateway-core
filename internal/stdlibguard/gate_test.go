package stdlibguard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// repoRoot resolves the repository root from this package's location
// (internal/stdlibguard → ../..).
func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("repo root not found at %s: %v", root, err)
	}
	return root
}

// TestNoHandRolledStdlibDuplicates is the gate: the repository must not
// declare package-level itoa / itoa64 / min / max in non-test files.
func TestNoHandRolledStdlibDuplicates(t *testing.T) {
	violations, err := Scan(Options{Root: repoRoot(t), SkipTests: true})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(violations) == 0 {
		return
	}
	var b strings.Builder
	b.WriteString("hand-rolled stdlib duplicates found (delete and use the canonical form):\n")
	for _, v := range violations {
		b.WriteString("  " + v.String() + "\n")
	}
	t.Error(b.String())
}

// TestScanDetectsViolations is the selftest: a gate that cannot fail is
// documentation, not a gate. This feeds synthetic sources to Scan and asserts
// it reports exactly the expected violations — and that it does NOT report
// methods, test files, or non-forbidden names.
func TestScanDetectsViolations(t *testing.T) {
	dir := t.TempDir()

	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	// Violations: package-level forbidden funcs in a non-test file.
	write("bad.go", `package sample

func itoa(n int) string { return "" }
func min(a, b int) int  { return a }
func max(a, b int) int  { return a }
func itoa64(i int64) string { return "" }
`)
	// Must NOT be reported: same names in a _test.go file.
	write("ok_test.go", `package sample

func itoa(n int) string { return "" }
func min(a, b int) int  { return a }
`)
	// Must NOT be reported: methods (receiver), and non-forbidden names.
	write("ok.go", `package sample

type T struct{}

func (T) min(a, b int) int { return a }
func abs(n int) int        { return n }
func minMax(a int) int     { return a }
`)

	got, err := Scan(Options{Root: dir, SkipTests: true})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}

	want := []Violation{
		{Path: "bad.go", Line: 3, Name: "itoa"},
		{Path: "bad.go", Line: 4, Name: "min"},
		{Path: "bad.go", Line: 5, Name: "max"},
		{Path: "bad.go", Line: 6, Name: "itoa64"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d violations, want %d:\n%v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("violation %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// TestScanSkipsVendorAndNestedModules proves the scope exclusions work: a
// forbidden func inside vendor/ or inside a nested go.mod must not be reported.
func TestScanSkipsVendorAndNestedModules(t *testing.T) {
	dir := t.TempDir()
	mkdir := func(p string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
	}
	write := func(p, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, p), []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	mkdir("vendor/example.com/dep")
	write("vendor/example.com/dep/dep.go", "package dep\n\nfunc min(a, b int) int { return a }\n")

	mkdir("submodule")
	write("submodule/go.mod", "module example.com/sub\n\ngo 1.27\n")
	write("submodule/sub.go", "package sub\n\nfunc max(a, b int) int { return a }\n")

	// A real violation at the root, to prove the scan is not simply finding nothing.
	write("root.go", "package root\n\nfunc itoa(n int) string { return \"\" }\n")

	got, err := Scan(Options{Root: dir, SkipTests: true})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d violations, want 1 (vendor and nested module must be skipped):\n%v", len(got), got)
	}
	if got[0].Path != "root.go" || got[0].Name != "itoa" {
		t.Errorf("got %+v, want root.go/itoa", got[0])
	}
}
