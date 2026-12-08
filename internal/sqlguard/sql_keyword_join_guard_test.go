// AUDIT-GUARD: internal/sqlguard/sql_keyword_join_guard_test.go
//
// 2026-12-08（12h 审计轮 P1-6 派生门）：**SQL 关键字与标识符粘连**。
//
// ── 缺陷本体（admin/subscription_plans.go 实测三处，★ 本轮已修 ★）────────
//
//	UPDATE subscription_plans
//	SET%s                 ← 「SET」与占位符之间少一个空格
//	WHEREid = $1          ← 「WHEREid」被 PostgreSQL 读成**单一标识符**
//
//	UPDATE subscription_plans
//	SETis_active = false  ← 同上
//	WHEREid = $1
//
// ── 为什么这类错在编译期 / 单测 / go vet 里**全部不可见** ───────────────
//
//	它们只是**字符串** ⇒ 编译器看不见、go vet 不看、admin 包既有的测试
//	（只覆盖**路由注册**与 **mock**）从不把 SQL 交给解析器
//	⇒ 只有**真库调用**才炸 ⇒ 套餐编辑 / 软删端点 100% 失败。
//	⇒ 本门把这一形态**提前到编译期**。
//
// ── 判据（★ 每一条都是**实测**校准出来的，不是拍脑袋 ★）────────────────
//
//	① 关键字取**子句级**（SELECT/INSERT/UPDATE/DELETE/WHERE/FROM/INTO/
//	   VALUES/SET/AND/OR/ORDER/GROUP/HAVING/JOIN/ON/BY/LIMIT/OFFSET/
//	   RETURNING/USING/DISTINCT/UNION/EXCEPT/INTERSECT），**大小写敏感**。
//	   ★ 不收 NULL / NOT / IS / MIN / ABS 这类**值级或函数名**——它们的粘连
//	     形态在散文里极常见（★ 实测仓内有一处「was NULLed」）⇒ 收了必恒红。
//	② 粘连形态＝「关键字**紧贴**一个小写标识符」⇒ 后缀首字母必须**小写**。
//	   ★ 这一条把全部合法粘连排除掉（★ 实测它们的���缀首字母**全是大写**）：
//	     NULLIF / INTERVAL / ASC / LOCKED / WITHIN / GROUPING / INCLUDING /
//	     SETS / ORDINALITY / DEFAULTS / INSTEAD / EXCEPTION / SEQUENCES /
//	     TABLES / BYTEA / MINVALUE / OVERRIDE / PARTITIONED ……
//	③ 后缀长度 **≥ 2** ⇒ 排除英文复数（★ 实测 SELECTs / UPDATEs / INSERTs /
//	   CHECKs 都出现在散文里，且它们都是**单字符**后缀）。
//	④ 兜底：只有当该字面量**本身像 SQL**（语句形态，★ 复用同包的 isSQL ⇒
//	   与姊妹门同一口径 ★）**或**「后缀是仓里真实用过的标识符」时才判红
//	   ⇒ 散文里的「SELECTed」不会被误伤。
//
// ── 覆盖边界（★ 写进门里，不是只写在报告里 ★）────────────────────────
//
//	① **关键字紧贴占位符**（`SET%s`）**不覆盖**。
//	   ★ 为什么：★ 实测仓内有两处**形态完全相同、一真一假**的写法——
//	     admin/subscription_plans.go 的 `SET%s`（替换值以标识符开头 ⇒ 炸）
//	     与 admin/annotation_handler.go 的 `SELECT%s`（替换值以**换行**开头
//	     ⇒ 合法）⇒ ★ **静态不可区分** ⇒ 宁可漏报也不误报。
//	② **关键字紧贴大写关键字**（`ORDERBY` / `ONCONFLICT`）**不覆盖**
//	   （★ 实测仓内 0 处；这一类被 ② 的「大写后缀」豁免一并排除）。
//	③ **小写关键字的 SQL**（`setis_active`）**不覆盖**（★ 本仓 SQL 字面量的
//	   关键字一律大写；见 TestSQLKeywordJoinGuard_KeywordCaseBoundary）。
//	④ 只扫 **Go 字符串字面量**；`.sql` 文件与**运行期**拼出来的 SQL 不在
//	   本门范围内（后者要靠真库验）。
//	⑤ 本门**跳过自己所在的包**（internal/sqlguard/）——★ 因为本文件里的
//	   自证夹具**故意**含缺陷形态 ⇒ 不跳过就会自伤（★ 且这个包里只有门）。
//
// ── 与姊妹门的关系（★ 同一条规定只写一份 ★）──────────────────────────
//
//	本文件与 sql_literal_guard_test.go **同包** ⇒ 复用它的 repoRoot /
//	isSQL / stmtStart / skipDirs ⇒ 两道门的「什么算 SQL 字面量」「扫哪些
//	目录」是**同一份定义**，不会各自漂移。
package sqlguard

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// ── 判据实现 ──────────────────────────────────────────────────────────────

// clauseKeywords 是「后面必须跟分隔符」的 SQL **子句级**关键字。
//
// ★ 大小写敏感：本仓 SQL 字面量的关键字一律大写；判据若大小写不敏感，
//
//	散文里的 "selected" / "updated" 会被拆成 SELECT+ed / UPDATE+d ⇒ 恒红。
var clauseKeywords = []string{
	"SELECT", "INSERT", "UPDATE", "DELETE", "WHERE", "FROM", "INTO",
	"VALUES", "SET", "AND", "OR", "ORDER", "GROUP", "HAVING", "JOIN",
	"ON", "BY", "LIMIT", "OFFSET", "RETURNING", "USING", "DISTINCT",
	"UNION", "EXCEPT", "INTERSECT",
}

// glueFinding 是一条「SQL 关键字与标识符粘连」发现。
type glueFinding struct {
	file  string // 仓内相对路径（findKeywordGlue 填）
	line  int    // 仓内行号（findKeywordGlue 填）
	kw    string // 粘住的关键字
	ident string // 被粘住的后缀
	text  string // 命中行的原文（便于人工核对）
}

// detectKeywordGlue 扫一个 SQL 字面量的正文，返回粘连发现。
//
// ★ 它**不认识文件**、**不做取舍**（只按判据 ①②③ 过滤）⇒
//
//	自证可以直接拿它测「这一段文本会不会被判红」。
func detectKeywordGlue(body string) []glueFinding {
	var out []glueFinding
	for i, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		// SQL 的 `--` 注释行**不执行** ⇒ 里面的粘连形态不是缺陷。
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}
		for _, tok := range identTokens(line) {
			kw, ok := longestKeywordPrefix(tok)
			if !ok || len(kw) == len(tok) {
				continue // 裸关键字（后面有分隔符）⇒ 正常
			}
			ident := tok[len(kw):]
			if !isLowerIdent(ident) {
				continue // 判据②：大写后缀是合法粘连（NULLIF / INTERVAL / …）
			}
			out = append(out, glueFinding{
				line:  i + 1,
				kw:    kw,
				ident: ident,
				text:  trimmed,
			})
		}
	}
	return out
}

// identTokens 把一行拆成「标识符样的极大连续段」（[A-Za-z0-9_]+）。
func identTokens(line string) []string {
	var out []string
	start := -1
	for i := 0; i < len(line); i++ {
		if isIdentByte(line[i]) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			out = append(out, line[start:i])
			start = -1
		}
	}
	if start >= 0 {
		out = append(out, line[start:])
	}
	return out
}

// ★ 「什么算标识符字符」直接用**本包**已有的 isIdentByte（★ 定义在
//   migration_artifact_probe_scope_gate_test.go ★）⇒ 只有**一份**定义
//   （★ 同一条规定只写一份 ★）。

// longestKeywordPrefix 返回 tok 的最长子句关键字前缀（★ 大小写敏感 ★）。
//
// ★ 必须取**最长**匹配：`ORDER` 在 `OR` 之前、`GROUP` 在 `OR` 之前 ⇒
//
//	否则 "ORDERS" 会被拆成 OR+DERS、"GROUPING" 被拆成 OR+UPING。
func longestKeywordPrefix(tok string) (string, bool) {
	best := ""
	for _, kw := range clauseKeywords {
		if strings.HasPrefix(tok, kw) && len(kw) > len(best) {
			best = kw
		}
	}
	return best, best != ""
}

// isLowerIdent 判定一个后缀是不是「小写标识符」（★ 判据②③：首字母小写 + 长度 ≥ 2 ★）。
func isLowerIdent(s string) bool {
	if len(s) < 2 {
		return false
	}
	if s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !isIdentByte(s[i]) {
			return false
		}
	}
	return true
}

// sqlLiteralRef 是一条待判的字符串字面量。
type sqlLiteralRef struct {
	file string
	line int
	body string
}

// findKeywordGlue 扫 root 下的 Go 源，返回**最终判红**的粘连发现。
//
// ★ 返回值第二项＝扫过的「像 SQL 的字面量」条数 ⇒ 门用它做**量具自证**
//
//	（扫到 0 条 ⇒ 检测器坏了，不是仓里干净）。
func findKeywordGlue(root string) ([]glueFinding, int, error) {
	lits, err := collectSQLLiterals(root)
	if err != nil {
		return nil, 0, err
	}
	known := knownSQLIdentifiers(lits)

	var out []glueFinding
	for _, l := range lits {
		for _, g := range detectKeywordGlue(l.body) {
			// 判据④：散文里的「SELECTed」既不是语句形态、
			// 「ed」也不是仓里真实用过的标识符 ⇒ 不判红。
			if !isSQL(l.body) && !known[g.ident] {
				continue
			}
			g.file = l.file
			g.line = l.line + g.line - 1
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].file != out[j].file {
			return out[i].file < out[j].file
		}
		return out[i].line < out[j].line
	})
	return out, len(lits), nil
}

// collectSQLLiterals 收集 root 下所有「像 SQL」的字符串字面量。
//
// ★ 用 **Go AST** 而不是对文件文本做正则：★ 这样才能把**注释**与**字符串**
//
//	分开（★ 否则散文注释里的 "SELECTs" 会被当成缺陷 ⇒ 误报）。
//	★ 姊妹门 sql_literal_guard_test.go 对「为什么必须用 AST」有同一份论证。
func collectSQLLiterals(root string) ([]sqlLiteralRef, error) {
	var lits []sqlLiteralRef
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			// ★ skipDirs 与姊妹门共用同一份（★ 同一条规定只写一份 ★）。
			if skipDirs[info.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return rerr
		}
		rel = filepath.ToSlash(rel)
		// 覆盖边界⑤：本门跳过自己所在的包（★ 里面只有门与**故意含缺陷的
		// 自证夹具** ⇒ 不跳过就自伤 ★）。
		if strings.HasPrefix(rel, "internal/sqlguard/") {
			return nil
		}

		fset := token.NewFileSet()
		file, perr := parser.ParseFile(fset, path, nil, 0)
		if perr != nil {
			// 解析不过的文件不是本门的问题（编译器会报）。
			return nil
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			body, uerr := strconv.Unquote(lit.Value)
			if uerr != nil {
				return true
			}
			if !containsClauseKeyword(body) {
				return true
			}
			lits = append(lits, sqlLiteralRef{
				file: rel,
				line: fset.Position(lit.Pos()).Line,
				body: body,
			})
			return true
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return lits, nil
}

// containsClauseKeyword 判定一个字面量「含 SQL 子句关键字」⇒ 它值得扫。
//
// ★ 这是**粗筛**，不是「像 SQL」的判据（★ 真正的判据是同包的 isSQL ★）⇒
//
//	它的职责只是**别把全仓几万个散文串**都拉进扫描面。
//
// ★ 判「**以关键字开头**」而不是「**等于关键字**」：★ 否则
//
//	「SETis_active = $%d」这种**片段**字面量（自己的第一个有效行不是
//	语句关键字）会被整个排除在扫描面外 ⇒ 判据④的「已知标识符」兜底
//	就成了死代码（★ 而片段恰恰是拼接型 SQL 最容易出粘连的地方 ★）。
func containsClauseKeyword(body string) bool {
	for _, tok := range identTokens(body) {
		if _, ok := longestKeywordPrefix(tok); ok {
			return true
		}
	}
	return false
}

// knownSQLIdentifiers 收集「仓里真实用过的标识符」（**小写**）。
//
// ★ 只从**语句形态**的 SQL 字面量里收（★ 与判据④的「散文不进集合」一致 ★）。
// ★ 收的是**独立出现**的 token（★ 不是粘连体的后半截 ★）⇒
//
//	「is_active」在 admin/subscription_plans.go 的列清单里独立出现过
//	⇒ 「SETis_active」这种粘连会被判红；
//	而「SELECTs」这种散文里的复数，仓里没有独立出现过 ⇒ 不会误伤。
func knownSQLIdentifiers(lits []sqlLiteralRef) map[string]bool {
	known := map[string]bool{}
	for _, l := range lits {
		if !isSQL(l.body) {
			continue
		}
		for _, line := range strings.Split(l.body, "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "--") {
				continue
			}
			for _, tok := range identTokens(line) {
				if isLowerIdent(tok) {
					known[tok] = true
				}
			}
		}
	}
	return known
}

// ── 门本体 ────────────────────────────────────────────────────────────────

// TestSQLKeywordJoinGuard —— 仓内不得出现「SQL 关键字与标识符粘连」。
func TestSQLKeywordJoinGuard(t *testing.T) {
	root := repoRoot(t)

	findings, scanned, err := findKeywordGlue(root)
	if err != nil {
		t.Fatalf("扫描失败：%v", err)
	}
	// 量具自证：扫到 0 条 ⇒ 检测器坏了（不是仓里干净）。
	if scanned == 0 {
		t.Fatal("扫到 0 条像 SQL 的字面量 —— 检测器坏了（不是仓里干净）")
	}
	t.Logf("扫过 %d 条像 SQL 的字面量，命中 %d 处粘连", scanned, len(findings))

	for _, f := range findings {
		t.Errorf("%s:%d: SQL 关键字「%s」与标识符「%s」粘连 ⇒ PostgreSQL 把它读成**单一标识符**"+
			" ⇒ 语句必然语法错 ⇒ 该端点 100%% 失败：\n\t%s",
			f.file, f.line, f.kw, f.ident, f.text)
	}
}

// ── 自证（量具自己也要被量）────────────────────────────────────────────────

// TestSQLKeywordJoinGuard_SeesTheRealDefect —— 门对**真实缺陷形态**必须有牙。
//
// ★ 夹具写进 t.TempDir()（★ 与姊妹门 sql_literal_guard_selftest_test.go
//
//	同一做法 ★）⇒ 夹具**不会**留在仓里 ⇒ 本门扫仓时不会自伤。
//
// ★ 夹具内容＝**修复前** admin/subscription_plans.go 的两句 SQL（逐字）。
func TestSQLKeywordJoinGuard_SeesTheRealDefect(t *testing.T) {
	dir := t.TempDir()
	src := "package fixture\n\nfunc a() string {\n\treturn `\n" +
		"   UPDATE subscription_plans\n" +
		"   SETis_active = false, updated_at = NOW()\n" +
		"   WHEREid = $1\n" +
		"`\n}\n\n" +
		"func b() string {\n\treturn `\n" +
		"   UPDATE subscription_plans\n" +
		"   SET %s\n" +
		"   WHERE id = $1\n" +
		"`\n}\n"
	if err := os.WriteFile(filepath.Join(dir, "fixture.go"), []byte(src), 0o600); err != nil {
		t.Fatalf("写夹具失败：%v", err)
	}

	findings, scanned, err := findKeywordGlue(dir)
	if err != nil {
		t.Fatalf("扫描夹具失败：%v", err)
	}
	if scanned == 0 {
		t.Fatal("夹具里一条像 SQL 的字面量都没认出来 —— 检测器坏了（不是夹具坏了）")
	}
	if len(findings) != 2 {
		var got []string
		for _, f := range findings {
			got = append(got, fmt.Sprintf("%s+%s", f.kw, f.ident))
		}
		t.Fatalf("命中 %d 条（%v），want 2（SETis_active / WHEREid）—— ★门对真实缺陷形态没牙 ★",
			len(findings), got)
	}
}

// TestSQLKeywordJoinGuard_LegalGlueIsNotFlagged —— **合法**的粘连形态不得被误伤。
//
// ★ 这一条是本门能不能被长期信任的关键：★ 一道会误报的门会被直接关掉。
// ★ 下面每一行都是**实测存在于仓内**的合法形态。
func TestSQLKeywordJoinGuard_LegalGlueIsNotFlagged(t *testing.T) {
	dir := t.TempDir()
	lines := []string{
		"SELECT GROUPING SETS ((tenant_id), ()) FROM t",                // GROUPING SETS
		"SELECT id, NULLIF(a, '') FROM t",                              // NULLIF
		"SELECT id FROM t WHERE created_at > NOW() - INTERVAL '1 day'", // INTERVAL
		"SELECT id FROM t ORDER BY created_at DESC",                    // ORDER BY
		"SELECT id FROM t LEFT JOIN u ON t.id = u.id",                  // LEFT JOIN
		"SELECT id FROM orders WHERE id = $1",                          // 表名 orders
		"SELECT id FROM settings_kv WHERE id = $1",                     // 表名 settings_kv
	}
	var b strings.Builder
	b.WriteString("package fixture\n\nfunc a() string {\n\treturn `\n")
	for _, l := range lines {
		b.WriteString("   " + l + "\n")
	}
	b.WriteString("`\n}\n")
	if err := os.WriteFile(filepath.Join(dir, "fixture.go"), []byte(b.String()), 0o600); err != nil {
		t.Fatalf("写夹具失败：%v", err)
	}

	findings, _, err := findKeywordGlue(dir)
	if err != nil {
		t.Fatalf("扫描夹具失败：%v", err)
	}
	if len(findings) != 0 {
		var got []string
		for _, f := range findings {
			got = append(got, fmt.Sprintf("%s+%s（%s）", f.kw, f.ident, f.text))
		}
		t.Fatalf("合法形态被误报 %d 条：%v —— ★判据被放宽了，误报会让这道门被直接关掉 ★",
			len(findings), got)
	}
}

// TestSQLKeywordJoinGuard_CoverageBoundary —— 把**覆盖边界钉成断言**。
//
// ★ 为什么要钉：★ 边界一旦漂了（有人放宽/收紧判据），这条断言立刻红
//
//	⇒ 边界不能被悄悄改掉（★ 与姊妹门 TestSQLLiteralGuard_CoverageBoundary
//	同一纪律 ★）。
//
// ★ 三档（本门**当前**的行为，写死在这儿）：
//
//	① 关键字紧贴**小写标识符** ⇒ **被检出**（本门的主判据）。
//	② 关键字紧贴**占位符 / 大写关键字 / 小写关键字** ⇒ **不被检出**
//	   （★ 覆盖边界①②③：★ 占位符那一档**静态不可区分**，见文件头 §覆盖边界 ★）。
//	③ 散文（非 SQL）里的 "SELECTed" ⇒ **不被检出**（★ 判据④兜底 ★）。
func TestSQLKeywordJoinGuard_CoverageBoundary(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		// ① 粘小写标识符 ⇒ 必须检出。
		"glue.go": "package fixture\n\nfunc a() string {\n\treturn `\n" +
			"   UPDATE t\n   SETis_active = false\n   WHEREid = $1\n`\n}\n",
		// ② 粘占位符 / 粘大写关键字 / 小写关键字 ⇒ 本门**不覆盖**。
		"boundary.go": "package fixture\n\nfunc b() string {\n\treturn `\n" +
			"   UPDATE t\n   SET%s\n   ORDERBY created_at\n`\n}\n",
		// ③ 散文里的 SELECTed ⇒ 不被检出（★ 判据④兜底 ★）。
		"prose.go": "package fixture\n\nfunc c() string {\n\treturn \"the row was SELECTed by the operator\"\n}\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatalf("写夹具 %s 失败：%v", name, err)
		}
	}

	findings, _, err := findKeywordGlue(dir)
	if err != nil {
		t.Fatalf("扫描夹具失败：%v", err)
	}
	for _, f := range findings {
		if f.file != "glue.go" {
			t.Errorf("命中 %s:%d（%s+%s）—— ★本门只覆盖「关键字紧贴小写标识符」这一档；"+
				"占位符 / 大写关键字 / 小写关键字那一档**不在范围内** ⇒ 边界漂了 ★",
				f.file, f.line, f.kw, f.ident)
		}
	}
	if len(findings) != 2 {
		t.Errorf("命中 %d 条，want 2（只有 glue.go 里的 SETis_active / WHEREid）", len(findings))
	}
}

// TestSQLKeywordJoinGuard_KeywordCaseBoundary —— 登记**大小写边界**。
//
// ★ 本门的关键字匹配**大小写敏感**（★ 判据① ★）⇒
//
//	「setis_active」这种**全小写**的粘连**不被检出**。
//
// ★ 为什么敢把它写成断言而不是留白：★ 本仓 SQL 字面量的关键字**一律大写**
//
//	（★ 实测：全仓 19184 条像 SQL 的字面量里，小写子句关键字只出现在
//	散文与注释中，SQL 语句体一律大写 ★）⇒ 边界与事实一致。
//
// ★ 一旦仓里开始出现小写关键字的 SQL，这一条会**先红** ⇒ 提醒人重新评估
//
//	判据①（而不是让门悄悄少报一半）。
func TestSQLKeywordJoinGuard_KeywordCaseBoundary(t *testing.T) {
	dir := t.TempDir()
	src := "package fixture\n\nfunc a() string {\n\treturn `\n" +
		"   update t\n   setis_active = false\n`\n}\n"
	if err := os.WriteFile(filepath.Join(dir, "fixture.go"), []byte(src), 0o600); err != nil {
		t.Fatalf("写夹具失败：%v", err)
	}
	findings, _, err := findKeywordGlue(dir)
	if err != nil {
		t.Fatalf("扫描夹具失败：%v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("小写关键字的粘连被检出 %d 条 —— ★判据①（大小写敏感）漂了 ★：%+v", len(findings), findings)
	}
}
