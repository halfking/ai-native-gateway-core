package tssource_test

import (
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/tssource"
)

// TestStripCommentsRemovesComments —— ★ 基本面：★ 注释被剥掉、代码保留 ★
func TestStripCommentsRemovesComments(t *testing.T) {
	src := `const a = 1 // 行注释
/* 块注释
   多行 */
const b = 2
`
	out := tssource.StripComments(src)
	if strings.Contains(out, "行注释") || strings.Contains(out, "块注释") {
		t.Fatalf("注释没被剥掉：\n%s", out)
	}
	if !strings.Contains(out, "const a = 1") || !strings.Contains(out, "const b = 2") {
		t.Fatalf("代码被误伤：\n%s", out)
	}
}

// TestStripCommentsKeepsLineCount —— ★ 行号必须不变（★ 上游报的行列不错位 ★）
func TestStripCommentsKeepsLineCount(t *testing.T) {
	src := "a\n// x\nb\n/* y\nz */\nc\n"
	out := tssource.StripComments(src)
	if strings.Count(src, "\n") != strings.Count(out, "\n") {
		t.Fatalf("行数变了：src=%d out=%d", strings.Count(src, "\n"), strings.Count(out, "\n"))
	}
}

// TestStripCommentsKeepsLiterals —— ★ 字面量里的 `//` 与 `/*` 不得被当注释 ★
//
// ★ 这一条是本包存在的**主要理由**：★ 仓内前端大量使用 URL 字面量
// （★ 如 `'https://…'` ★）⇒ ★ 不区分字面量就会把 URL 截断 ★
func TestStripCommentsKeepsLiterals(t *testing.T) {
	src := "const u = 'https://example.com/a' // 注释\nconst t = `x /* y */ z`\n"
	out := tssource.StripComments(src)
	if !strings.Contains(out, "https://example.com/a") {
		t.Fatalf("URL 字面量被截断：\n%s", out)
	}
	if !strings.Contains(out, "x /* y */ z") {
		t.Fatalf("模板字面量被截断：\n%s", out)
	}
	if strings.Contains(out, "注释") {
		t.Fatalf("行注释没被剥掉：\n%s", out)
	}
}

// TestStripCommentsPreservesEscapedQuote —— ★ 转义引号不得破坏字面量边界 ★
func TestStripCommentsPreservesEscapedQuote(t *testing.T) {
	src := "const s = 'a\\'b // still literal' // real comment\nconst u = 1\n"
	out := tssource.StripComments(src)
	if !strings.Contains(out, "still literal") {
		t.Fatalf("转义引号后的字面量被截断：\n%s", out)
	}
	if strings.Contains(out, "real comment") {
		t.Fatalf("真注释没被剥掉：\n%s", out)
	}
	if !strings.Contains(out, "const u = 1") {
		t.Fatalf("后续代码被误伤：\n%s", out)
	}
}
