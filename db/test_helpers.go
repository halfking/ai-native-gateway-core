package db

import (
	"os"
	"strings"
	"testing"
)

// readDBSources reads db.go and all domain migration files for tests that
// need to verify function presence across the split codebase.
// After the db.go split (Phase 1-4), migration functions may be in:
//   - db.go (remaining functions)
//   - migration_helpers.go (helper functions used by migrations)
//   - credential_migrations.go
//   - provider_model_migrations.go
//   - session_migrations.go
//   - routing_migrations.go
func readDBSources(t *testing.T) string {
	t.Helper()

	files := []string{
		"db.go",
		"migration_helpers.go",
		"credential_migrations.go",
		"provider_model_migrations.go",
		"session_migrations.go",
		"routing_migrations.go",
	}

	var combined strings.Builder
	for _, fname := range files {
		source, err := os.ReadFile(fname)
		if err != nil {
			t.Fatalf("readDBSources: failed to read %s: %v", fname, err)
		}
		combined.WriteString(string(source))
		combined.WriteString("\n")
	}

	return combined.String()
}

// readDBGo reads only db.go. Deprecated: use readDBSources for tests that
// need to find functions after the db.go split.
func readDBGo(t *testing.T) string {
	t.Helper()
	source, err := os.ReadFile("db.go")
	if err != nil {
		t.Fatal(err)
	}
	return string(source)
}

// functionBody returns the body of the first function in text whose
// signature starts with sig, up to the next top-level func.
func functionBody(t *testing.T, text, sig string) string {
	t.Helper()
	start := strings.Index(text, sig)
	if start < 0 {
		t.Fatalf("function signature not found: %s", sig)
	}
	nextFn := strings.Index(text[start+1:], "\nfunc ")
	if nextFn < 0 {
		// Last function in file
		return text[start:]
	}
	return text[start : start+nextFn]
}
