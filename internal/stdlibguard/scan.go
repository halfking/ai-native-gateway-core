// Package stdlibguard forbids hand-rolled reimplementations of Go standard
// library functions and language builtins.
//
// Background (2026-12-04 Canonical Implementation 治理轮):
//
// The repository had accumulated 33 hand-rolled duplicates of trivial stdlib
// functionality:
//
//	func itoa(n int) string      ×13  → strconv.Itoa
//	func itoa(n int64) string    ×1   → strconv.FormatInt(n, 10)
//	func itoa64(i int64) string  ×2   → strconv.FormatInt(i, 10)
//	func min(a, b T) T           ×8   → builtin min (Go 1.21+)
//	func max(a, b T) T           ×4   → builtin max (Go 1.21+)
//
// Beyond the duplication itself, the hand-rolled itoa family carried a real
// defect: they compute the absolute value as `n = -n`, which overflows for
// MinInt64 and leaves n negative, so the digit loop never runs and the
// function returns "-" instead of "-9223372036854775808". strconv does not
// have this problem.
//
// This package keeps those duplicates from coming back. It is registered in
// the Makefile's GUARD_PACKAGES, so `make guards` and the audit-guards CI
// workflow both execute it.
//
// Scope: package-level functions in non-test files, repo-wide, excluding
// vendor/ and directories that are their own Go module (those are built and
// tested separately; scanning them here would couple this gate to modules it
// does not own).
//
// Deliberately NOT forbidden: `abs`. Go has no builtin abs for integers, so
// `abs(int)` / `abs(int64)` have no standard-library equivalent. Only
// `abs(float64)` could use math.Abs; forbidding the integer variants would
// force a new shared helper package, which costs more than the duplication.
package stdlibguard

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Forbidden maps a package-level function name to the canonical replacement.
// A matching declaration is a violation.
var Forbidden = map[string]string{
	"itoa":   "strconv.Itoa(n)",
	"itoa64": "strconv.FormatInt(n, 10)",
	"min":    "builtin min (Go 1.21+, variadic, works for any ordered type)",
	"max":    "builtin max (Go 1.21+, variadic, works for any ordered type)",
}

// Violation is one forbidden declaration found in the repository.
type Violation struct {
	Path string // repo-relative path
	Line int
	Name string // forbidden function name
}

// String renders a violation as an actionable message.
func (v Violation) String() string {
	return fmt.Sprintf("%s:%d: hand-rolled %s() duplicates %s — delete it and use the canonical form",
		v.Path, v.Line, v.Name, Forbidden[v.Name])
}

// Options controls the scan.
type Options struct {
	// Root is the repository root to scan.
	Root string
	// SkipTests excludes *_test.go files. Test-local helpers are acceptable:
	// they never ship in the production binary and keep tests self-contained.
	SkipTests bool
}

// Scan walks the repository and returns every forbidden declaration, sorted by
// path then line so the output is stable across runs.
func Scan(opts Options) ([]Violation, error) {
	var out []Violation
	fset := token.NewFileSet()

	err := filepath.WalkDir(opts.Root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()

		if d.IsDir() {
			// Skip vendor trees and nested Go modules.
			if name == "vendor" || name == ".git" || name == "node_modules" {
				return filepath.SkipDir
			}
			if path != opts.Root {
				if _, statErr := os.Stat(filepath.Join(path, "go.mod")); statErr == nil {
					return filepath.SkipDir
				}
			}
			return nil
		}

		if !strings.HasSuffix(name, ".go") {
			return nil
		}
		if opts.SkipTests && strings.HasSuffix(name, "_test.go") {
			return nil
		}

		file, parseErr := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if parseErr != nil {
			// A file that does not parse is not this gate's problem; the
			// compiler will reject it. Skip rather than masking it here.
			return nil
		}

		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil {
				continue // methods are a different thing entirely
			}
			if _, forbidden := Forbidden[fn.Name.Name]; !forbidden {
				continue
			}
			rel, relErr := filepath.Rel(opts.Root, path)
			if relErr != nil {
				rel = path
			}
			out = append(out, Violation{
				Path: filepath.ToSlash(rel),
				Line: fset.Position(fn.Pos()).Line,
				Name: fn.Name.Name,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Line < out[j].Line
	})
	return out, nil
}
