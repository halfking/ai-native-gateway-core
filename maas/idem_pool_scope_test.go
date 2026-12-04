package maas

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// A request can have separate tenant, organization, and user postings.
// Billing entry points must share the tenant-only replay lookup so a replay
// returns the original charge without summing across wallet levels.
func TestIdempotencyQueryPoolScopeIsAligned(t *testing.T) {
	const lookupCall = "lookupChargedRequest(ctx, tx, tenantID, requestID)"
	for _, file := range []string{"deduct_credits.go", "deduct_three_tier.go", "service.go"} {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		if !strings.Contains(string(source), lookupCall) {
			t.Errorf("%s does not use the shared request replay lookup", file)
		}
	}

	source, err := os.ReadFile("deduct_credits.go")
	if err != nil {
		t.Fatal(err)
	}
	_, lookup, found := strings.Cut(string(source), "func lookupChargedRequest(")
	if !found {
		t.Fatal("missing shared request replay lookup")
	}
	query, _, found := strings.Cut(lookup, "ORDER BY id, created_at DESC")
	if !found {
		t.Fatal("missing replay query")
	}
	if !strings.Contains(query, "AND (pool IS NULL OR pool NOT IN ('org_wallet','user_wallet'))") {
		t.Error("replay must include current and historical tenant postings and exclude organization and user postings")
	}
}

// requestConsumeWrite is one ledger posting that a request debit leaves behind.
type requestConsumeWrite struct {
	pool   string // resolved pool tag
	tenant bool   // written through a CreditPool constant (tenant wallet level)
	pos    string
}

var replayExclusion = regexp.MustCompile(`\(pool IS NULL OR pool NOT IN \(([^)]*)\)\)`)

// The test above pins the replay predicate as text. This one derives both
// sides from the source and compares them, because the predicate recognizes
// tenant postings by exclusion:
//
//   - a CreditPool tag that drifts into the exclusion hides new tenant postings
//     from the replay count, and a retried request is charged twice;
//   - a wallet-level tag missing from the exclusion brings back the
//     cross-level overcount.
//
// The real-database replay tests cover neither without a database.
func TestIdempotencyReplayPoolExclusionMatchesRequestConsumeWrites(t *testing.T) {
	sources := map[string]string{}
	parsed := map[string]*ast.File{}
	fset := token.NewFileSet()
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(fset, path, source, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		sources[path] = string(source)
		parsed[path] = file
	}

	excluded := replayExcludedPoolTags(t, sources, parsed, fset)
	tenantPools := creditPoolConstants(t, parsed)
	if len(excluded) == 0 || len(tenantPools) == 0 {
		t.Fatalf("nothing to compare: excluded wallet tags=%v, tenant pool tags=%v", excluded, tenantPools)
	}

	writes := requestConsumeWrites(t, parsed, fset, tenantPools)
	if len(writes) == 0 {
		t.Fatal("no request consume ledger writes found")
	}
	for _, write := range writes {
		switch {
		case write.tenant && excluded[write.pool]:
			t.Errorf("%s: tenant pool tag %q is excluded by the replay lookup; new tenant postings would be invisible to the replay count and a retried request would be charged twice", write.pos, write.pool)
		case !write.tenant && !excluded[write.pool]:
			t.Errorf("%s: wallet-level tag %q is not excluded by the replay lookup; the replay would sum across wallet levels", write.pos, write.pool)
		}
	}

	// CreditPool is the tenant wallet pool type. None of its values may be
	// excluded, including values not written for a request yet.
	for name, tag := range tenantPools {
		if excluded[tag] {
			t.Errorf("CreditPool constant %s=%q is excluded by the replay lookup", name, tag)
		}
	}
}

func replayExcludedPoolTags(t *testing.T, sources map[string]string, parsed map[string]*ast.File, fset *token.FileSet) map[string]bool {
	t.Helper()
	const path = "deduct_credits.go"
	fn := lookupFunc(t, path, parsed[path], "lookupChargedRequest")
	body := sources[path][fset.Position(fn.Pos()).Offset:fset.Position(fn.End()).Offset]
	match := replayExclusion.FindStringSubmatch(body)
	if match == nil {
		t.Fatalf("%s: the replay lookup no longer recognizes tenant postings by exclusion (pool IS NULL OR pool NOT IN (...))", path)
	}
	excluded := map[string]bool{}
	// The exclusion lists SQL string literals: 'org_wallet','user_wallet'.
	for _, item := range strings.Split(match[1], ",") {
		item = strings.TrimSpace(item)
		if len(item) < 3 || !strings.HasPrefix(item, "'") || !strings.HasSuffix(item, "'") || strings.Contains(item[1:len(item)-1], "'") {
			t.Fatalf("%s: replay exclusion item %q is not a single-quoted tag", path, item)
		}
		excluded[item[1:len(item)-1]] = true
	}
	return excluded
}

// creditPoolConstants returns every CreditPool constant with its value.
func creditPoolConstants(t *testing.T, parsed map[string]*ast.File) map[string]string {
	t.Helper()
	pools := map[string]string{}
	for path, file := range parsed {
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			typed := false
			for _, spec := range gen.Specs {
				value, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				if value.Type != nil {
					ident, _ := value.Type.(*ast.Ident)
					typed = ident != nil && ident.Name == "CreditPool"
				}
				if !typed {
					continue
				}
				for i, name := range value.Names {
					if i >= len(value.Values) {
						continue
					}
					lit, ok := value.Values[i].(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						t.Errorf("%s: CreditPool constant %s is not a string literal", path, name.Name)
						continue
					}
					tag, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Errorf("%s: CreditPool constant %s: %v", path, name.Name, err)
						continue
					}
					pools[name.Name] = tag
				}
			}
		}
	}
	return pools
}

// requestConsumeWrites resolves the pool tag of every ledger write that a
// request consume leaves behind. A pool passed in a form it cannot resolve is
// an error, so a new write cannot slip past unresolved.
func requestConsumeWrites(t *testing.T, parsed map[string]*ast.File, fset *token.FileSet, tenantPools map[string]string) []requestConsumeWrite {
	t.Helper()
	var writes []requestConsumeWrite
	for _, file := range parsed {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) < 8 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "writeLedgerWithBalanceDetail" {
				return true
			}
			if stringLit(call.Args[3]) != "consume" || stringLit(call.Args[7]) != "request" {
				return true
			}
			pos := fset.Position(call.Pos()).String()
			switch pool := call.Args[6].(type) {
			case *ast.BasicLit:
				if tag, err := strconv.Unquote(pool.Value); pool.Kind == token.STRING && err == nil {
					writes = append(writes, requestConsumeWrite{pool: tag, pos: pos})
					return true
				}
			case *ast.CallExpr:
				ident, isConversion := pool.Fun.(*ast.Ident)
				if isConversion && ident.Name == "string" && len(pool.Args) == 1 {
					if name, ok := pool.Args[0].(*ast.Ident); ok {
						tag, known := tenantPools[name.Name]
						if !known {
							t.Errorf("%s: request consume write uses %s, which is not a CreditPool constant", pos, name.Name)
						}
						writes = append(writes, requestConsumeWrite{pool: tag, tenant: true, pos: pos})
						return true
					}
				}
			}
			t.Errorf("%s: request consume write passes its pool in a form this test cannot resolve", pos)
			return true
		})
	}
	return writes
}

func lookupFunc(t *testing.T, path string, file *ast.File, name string) *ast.FuncDecl {
	t.Helper()
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == name {
			return fn
		}
	}
	t.Fatalf("%s: missing func %s", path, name)
	return nil
}

func stringLit(expr ast.Expr) string {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return ""
	}
	value, err := strconv.Unquote(lit.Value)
	if err != nil {
		return ""
	}
	return value
}
