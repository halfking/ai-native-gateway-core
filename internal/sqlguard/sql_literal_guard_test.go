// Package sqlguard holds a repo-wide guard against a defect class that no
// existing tool catches: a Go-style `//` comment written inside a raw-string
// SQL literal.
//
// Why this guard exists (2026-08-08 production incident):
//
// A code-review note was added to the SQL of loadCandidatesByModalityDB using
// Go comment syntax, inside the backtick literal:
//
//	AND COALESCE(c_sibling.manual_disabled, FALSE) = FALSE
//	// 2026-08-08 audit note: c_sibling.quota_state predicate
//	AND COALESCE(c_sibling.quota_state, 'ok') NOT IN (...)
//
// PostgreSQL has no `//` comment form, so the statement stopped parsing:
//
//	ERROR:  syntax error at or near "audit"
//
// The candidate query then failed for every request, the router received zero
// candidates, and the streaming handler returned HTTP 500
// `routing_database_error` — the whole failover machine was unreachable.
//
// `go build` and `go vet` both passed the entire time, because to Go this is
// just a string. That is the gap this guard closes.
package sqlguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// stmtStart matches a literal whose first meaningful line begins a SQL
// statement. Requiring a statement keyword at the start (rather than anywhere
// in the text) keeps ordinary Go strings that merely mention SELECT out of
// scope.
//
// ★ 2026-12-08（12h 审计轮）修一处**判据缺陷**：★ 原式写的是
//
//		UPDATE\s+\w   与   WITH\s+\w
//
//	  而整条正则末尾还有**一个** `\b` ⇒ ★ `\w` 只吃**一个**字符、且它后面
//	  紧跟的必须是**非词字符**才算边界 ⇒ ⇒
//
//		"UPDATE subscription_plans"   ⇒ 不匹配（"s" 后面紧跟 "u" ⇒ 无边界）
//		"WITH recurring AS (...)"     ⇒ 不匹配（同上）
//
//	  ⇒ ★★ **UPDATE / WITH 语句只要第一个标识符是【多字符】就整个不被认成 SQL**
//	     ⇒ ★★ 本门**一直漏扫**这一族 ⇒ ★★ 门是绿的，但覆盖面上有个洞。
//
//	  ★ 实测影响（★ 同一棵树、只改这一处 ★）：★ 被扫的 SQL 字面量
//	    **7420 → 8864 条（+1444 条，+19.5%）** ⇒ ★ 新纳入的 1444 条里
//	    **零条含 `//`** ⇒ ★ 修它**不引入任何新红**、纯扩大覆盖。
//	  ★ 修法：`\w` → `\w+`（★ 吃完整标识符，末尾的 `\b` 才有意义 ★）。
var stmtStart = regexp.MustCompile(
	`(?i)^\s*(SELECT|INSERT\s+INTO|UPDATE\s+\w+|DELETE\s+FROM|WITH\s+\w+|` +
		`CREATE|ALTER|DROP|TRUNCATE|PREPARE|REFRESH|COMMENT\s+ON|GRANT|REVOKE)\b`,
)

// TestStmtStartRecognizesMultiCharIdentifiers —— 把上面那处判据缺陷钉住。
//
// ★ 为什么单独写一条：★ 判据一旦被改回 `\w`（★ 那是个**看起来更严谨**
//
//	的写法 ★）⇒ 本门会**静默**退回漏扫 ⇒ ★ 必须有一条断言把它钉住。
func TestStmtStartRecognizesMultiCharIdentifiers(t *testing.T) {
	cases := []struct {
		name string
		line string
		want bool
	}{
		{"UPDATE 多字符表名", "UPDATE subscription_plans", true},
		{"UPDATE 单字符表名", "UPDATE t SET a = 1", true},
		{"WITH 多字符别名", "WITH recurring AS (SELECT 1) SELECT * FROM recurring", true},
		{"WITH 单字符别名", "WITH x AS (SELECT 1) SELECT * FROM x", true},
		{"SELECT", "SELECT id FROM t", true},
		{"INSERT INTO", "INSERT INTO t VALUES (1)", true},
		{"DELETE FROM", "DELETE FROM t WHERE id = $1", true},
		{"非语句", "the row was SELECTed", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := stmtStart.MatchString(tc.line); got != tc.want {
				t.Errorf("stmtStart 对 %q 的判定=%v，期望=%v", tc.line, got, tc.want)
			}
		})
	}
}

// skipDirs are trees we do not own or that intentionally hold SQL fragments
// in non-executable form.
//
// ★ 2026-12-08（12h 审计轮）：补 `binaries` 与 `.build-test` ——
//
//	两者是**本仓的构建产物目录**（★ 实测 `binaries/` 约 7.2G、`.build-test/`
//	约 746M ★）⇒ 里面**零个被 git 跟踪的 .go 文件**（★ 实测 ★）
//	⇒ 扫它们纯属浪费 ⇒ 本表由**两道 SQL 门共用**（★ 同一条规定只写一份 ★）。
var skipDirs = map[string]bool{
	"vendor":       true,
	"testdata":     true,
	"node_modules": true,
	".git":         true,
	"binaries":     true,
	".build-test":  true,
}

// TestNoGoCommentsInSQLLiterals walks every .go file in the repository, finds
// raw-string literals that hold SQL, and fails if any line inside one starts
// with `//`.
//
// The check uses the Go AST rather than a regex over the file text: brace and
// backtick pairing done by eye (or by regex) misattributes ordinary doc
// comments to nearby literals, which is exactly how the original defect
// survived review.
func TestNoGoCommentsInSQLLiterals(t *testing.T) {
	root := repoRoot(t)

	findings, sqlLiterals, err := findGoCommentsInSQLLiterals(root)
	if err != nil {
		t.Fatalf("walk repo: %v", err)
	}

	if sqlLiterals == 0 {
		t.Fatal("scanned 0 SQL literals — the detector is broken, not the code")
	}
	t.Logf("scanned %d SQL literals", sqlLiterals)

	for _, f := range findings {
		t.Errorf("%s:%d: Go // comment inside SQL literal (PostgreSQL cannot "+
			"parse it; use -- or /* */ instead):\n\t%s", f.file, f.line, f.text)
	}
}

// sqlLiteralFinding 是一条「SQL 字面量里出现了 // 开头行」的发现。
type sqlLiteralFinding struct {
	file string
	line int
	text string
}

// findGoCommentsInSQLLiterals 是本门的**唯一一份**检测实现（门与自证共用）。
//
// ★ 2026-10-29：检测逻辑从门里抽出来，因为要加**自证**（量具自己也要被量）：
//
//	· 自证要证明门对「拼接形态」有牙；
//	· 自证要**登记覆盖边界**（本门只认 SQL **语句**形态的字面量 ⇒
//	  「SQL 表达式片段」（例如 2026-10-29 抽出来的模态接受臂唯一片段）
//	  **不在本门的覆盖范围内** ⇒ 它的覆盖由 provider 侧那道**词法**门
//	  （扫整个包的所有 raw string）承担 ⇒ 两道门必须同时存在。
func findGoCommentsInSQLLiterals(root string) ([]sqlLiteralFinding, int, error) {
	var findings []sqlLiteralFinding
	sqlLiterals := 0

	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if skipDirs[info.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}

		fset := token.NewFileSet()
		file, perr := parser.ParseFile(fset, path, nil, 0)
		if perr != nil {
			// A file that does not parse is not this guard's problem; the
			// compiler will report it.
			return nil
		}

		// covered 记下「已经被当作拼接常量的一部分扫过」的 raw string 字面量，
		// 避免同一个字面量被扫两次。
		covered := map[*ast.BasicLit]bool{}

		scanLiteral := func(lit *ast.BasicLit) {
			body := strings.Trim(lit.Value, "`")
			sqlLiterals++
			startLine := fset.Position(lit.Pos()).Line
			for i, line := range strings.Split(body, "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "//") {
					rel, _ := filepath.Rel(root, path)
					findings = append(findings, sqlLiteralFinding{
						file: rel,
						line: startLine + i,
						text: strings.TrimSpace(line),
					})
				}
			}
		}

		ast.Inspect(file, func(n ast.Node) bool {
			// ★★ 拼接常量（`...` + `...`）：整个表达式的常量值才是「这段 SQL」
			//   ⇒ 判 SQL 形态要按**拼接后的整体**判 ⇒ 否则被拆开的后半段
			//   （自己的第一个有效行不是语句关键字）会被当成「不是 SQL」⇒
			//   ★★ 后半段里的 `//` 注释对门完全隐形（2026-10-29 实测）。
			//   ⇒ 整体像 SQL ⇒ 逐个字面量都按 SQL 扫（行号取各字面量自己的位置）。
			if bin, ok := n.(*ast.BinaryExpr); ok && bin.Op == token.ADD {
				var parts []*ast.BasicLit
				alreadyCovered := false
				ast.Inspect(bin, func(m ast.Node) bool {
					lit, ok := m.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING || !strings.HasPrefix(lit.Value, "`") {
						return true
					}
					parts = append(parts, lit)
					if covered[lit] {
						alreadyCovered = true
					}
					return true
				})
				if alreadyCovered || len(parts) == 0 {
					// 外层拼接已经扫过这几片 ⇒ 不重复扫。
					return true
				}
				// ★ 判定口径：**这一组拼接的【第一片】像 SQL，整组都按 SQL 扫。**
				//   ⇒ 为什么不用「拼接后的整体」判定：拼接里常夹着**非常量**
				//   的片段（仓内实例：provider/client.go 的
				//   `+ brokenPairExcludeSQL(...) +`、domains/streaming 的
				//   `+ db.SessionFamilyTurnsSourceSQL() +`）⇒ AST 求不出
				//   整体的值 ⇒ 只能按「片段自己像不像 SQL」判。
				//   ⇒ 为什么是「**第一片**」而不是「任意一片」：拼接组里可能
				//   整段都不是 SQL（仓内实例：internal/dbx 的测试夹具把**一整个
				//   Go 源文件**当字符串塞进 raw string，那里面嵌着 SQL 片段）
				//   ⇒ 用「任意一片」会把夹具里的 Go 注释误判成 SQL 注释
				//   （★ 实测过一次假阳性）。
				//   ⇒ 而 SQL 语句的文本**从第一片开始** ⇒ 第一片不像 SQL ⇒
				//   这一组就不是一条 SQL ⇒ 不扫（其中的 SQL 片段仍由单片扫描
				//   单独覆盖）。
				if !isSQL(strings.Trim(parts[0].Value, "`")) {
					return true
				}
				for _, lit := range parts {
					covered[lit] = true
					scanLiteral(lit)
				}
				return true
			}

			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			if covered[lit] {
				return true
			}
			// Raw strings only — SQL is never written with escaped newlines.
			if !strings.HasPrefix(lit.Value, "`") {
				return true
			}
			body := strings.Trim(lit.Value, "`")
			if !isSQL(body) {
				return true
			}
			scanLiteral(lit)
			return true
		})
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return findings, sqlLiterals, nil
}

// isSQL reports whether a raw-string literal body looks like a SQL statement,
// judged by its first line that is neither blank nor already a SQL comment.
func isSQL(body string) bool {
	for _, line := range strings.Split(body, "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "--") || strings.HasPrefix(s, "/*") {
			continue
		}
		return stmtStart.MatchString(s)
	}
	return false
}

// repoRoot walks up from the test's working directory until it finds go.mod.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found walking up from working directory")
		}
		dir = parent
	}
}
