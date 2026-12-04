package db

import (
	"os"
	"sort"
	"strings"
	"testing"
)

// dbProductionSourceFiles 返回 package db 下全部**生产**源文件（不含 _test.go）。
//
// # 为什么用【目录枚举】而不是硬编码文件清单
//
// db.go 被拆分过多次（Phase 1-4 之后陆续分出 routing_migrations.go /
// session_migrations.go / goal_client_signal_schema.go /
// request_logs_view_schema.go …）。**每一次拆分都会让「只读 db.go」的守卫门
// 静默空转** —— 门还是绿的，但它已经不再看真正住着那段代码的文件。
//
// 2026-12-05 实测（三个已被拆走的符号，三道已空转的门）：
//
//	ensureWorkTypeSchema            → db/routing_migrations.go
//	ensureGoalClientSignalSchema    → db/goal_client_signal_schema.go
//	SessionFamilyTurnsForSessionSQL → db/request_logs_view_schema.go
//
// ⇒ 旧 readDBSources 的硬编码清单只有 6 个文件，而 db/ 当时已有 27 个生产文件。
// ⇒ 目录枚举 ⇒ 下一次拆分**自动纳入**，不必回头改清单，也就不会再出现「假绿」。
//
// ★ 代价：读的文件变多，readDBSources 每次多读 ~21 个文件。
//
//	这换掉的是「门不咬合」——那才是真正贵的东西。
func dbProductionSourceFiles(t *testing.T) []string {
	t.Helper()

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("dbProductionSourceFiles: read db package dir: %v", err)
	}

	var files []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		files = append(files, name)
	}
	sort.Strings(files)
	return files
}

// readDBSources 读取 package db 全部生产源文件的拼接内容，
// 供「函数/常量是否还在」这类跨拆分的守卫判据使用。
//
// 口径 = 目录枚举（见 dbProductionSourceFiles 的说明），不要改回硬编码清单。
func readDBSources(t *testing.T) string {
	t.Helper()

	var combined strings.Builder
	for _, fname := range dbProductionSourceFiles(t) {
		source, err := os.ReadFile(fname)
		if err != nil {
			t.Fatalf("readDBSources: failed to read %s: %v", fname, err)
		}
		combined.WriteString(string(source))
		combined.WriteString("\n")
	}

	return combined.String()
}

// readDBGo 只读 db.go。
//
// ⚠ **不要用它在守卫门里** —— db.go 已经不再是 boot 迁移链的唯一所在地
//
//	（见 dbProductionSourceFiles 的说明）。守卫门请用 readDBSources；
//	需要按文件做 AST 扫描时用 v1WriteRefsInAnyDBSource。
//
//	保留它只为「确实只关心 db.go 本体」的用例（例如读一个常量块）。
func readDBGo(t *testing.T) string {
	t.Helper()
	source, err := os.ReadFile("db.go")
	if err != nil {
		t.Fatal(err)
	}
	return string(source)
}

// v1WriteRefsInAnyDBSource 在 package db 的**全部**生产源文件里找指定函数的
// 可执行体，汇总它对 v1 族的写/DDL 引用。
//
// ★ 为什么不能钉死一个文件名：函数会随拆分搬家
//
//	（ensureWorkTypeSchema 2026-12-05 实测已从 db.go 迁到
//	routing_migrations.go）⇒ 钉死文件名的门会在搬家那天起**静默空转**。
//
// ★ 判据方向不变：断的是**可执行部分**（字符串字面量），不是「这个词不许出现」
//
//	—— 函数体里保留着「这里原来有一条 v1 腿」的注释，那是承重证据。
func v1WriteRefsInAnyDBSource(t *testing.T, funcName string) []string {
	t.Helper()

	var out []string
	for _, fname := range dbProductionSourceFiles(t) {
		out = append(out, v1WriteRefsInFuncLiterals(t, fname, funcName)...)
	}
	return out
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
