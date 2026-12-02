// ledger_deliverable_path_guard_presence_test.go —— 【对偶门】：★ 核「上一门还在、★ 而且有断言」（★ 2026-12-02 L307 轮新增 ★）
//
// ★★★ **★★ 为什么需要这道【对偶门】 ★★★ ★★
//
// ★ **仓里已经踩过的坑**：★ `magpie_action_item_coverage_test.go` 自己在头注释里写着——
// ★   「⚠ ★★ **抓不到它自己被删**：★ 判据④ **住在本文件里** ⇒ ★ 删掉本文件 ⇒ ★ 判据④
//   ★   也不存在 ⇒ ★ 那个测试根本不跑 ⇒ ★ **无人抓** ★★」
// ⇒ ★ ⇒ ★ **⇒ 而【本轮新加的那道门有【同一个毛病】】**：★ 它住在
//   ★ `ledger_deliverable_path_gate_test.go` 里 ⇒ ★ 那个文件被删 ⇒ ★ **没人抓** ★
//
// ★★ **★ 而【本门住在【另一个文件】里】★★：★ 它核「那道门还在、★ 且**有断言**」★
//   ⇒ ★ ⇒ ★ **⇒ 两侧互为对偶 ⇒ ★ 删掉任意一个 ⇒ ★ 另一个会红** ★★
//
// ★★★ **★★ 而【核的是【AST 事实】、不是字面子串】★★ ★★★：
//
// ★ 判据② 用 `go/parser` 解析那个门文件、★ 查它**真的声明了 `func TestXxx`**
//   ⇒ ★ **一行注释骗不过它**（★ 注释里写 `func TestFake(` 没用 ★）★
//   ⇒ ★ ⇒ **⇒ 而「文件还在但被掏空」这种打法也会被抓住** ★★

package ursm_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	// ★ ★★ **而【这三个路径必须在【本文件】里自己写一遍】★★ ★★：
	// ★ 若它们住在主门那个文件里、★ 而本门又引用它们 ⇒ ★ **删掉主门 ⇒ ★ 本门编译不过**
	// ★ ⇒ ★ ⇒ **「删掉一个 ⇒ 另一个红」这条链就断了**（★ 本轮 M4 变异当场抓到的 ★）★
	ldpDualMainGateRel = "scripts/ursmcheck/ledger_deliverable_path_gate_test.go"
	ldpDualManifestRel = "scripts/ursmcheck/ledger_deliverable_paths.tsv"
	ldpDualSelfRel     = "scripts/ursmcheck/ledger_deliverable_path_guard_presence_test.go"
)

// ldpHasTestFuncAndAssertions 判一个 Go 文件里**真的**声明了测试函数、★ 且里面**真的**有断言调用。
//
// ★ ★★ **而【为什么用 AST 而不用 strings.Contains】★★**：★
// ★ 一行注释 `// func TestFake(t *testing.T) {}` 就能骗过子串匹配 ★
// ⇒ ★ ⇒ **⇒ 所以这里解析语法树、★ 只认真实的声明与调用** ★★
func ldpHasTestFuncAndAssertions(path string) (hasTest bool, hasAssert bool, err error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return false, false, err
	}
	for _, decl := range f.Decls {
		fd, ok := decl.(*ast.FuncDecl)
		if !ok || fd.Recv != nil {
			continue
		}
		name := fd.Name.Name
		if !strings.HasPrefix(name, "Test") {
			continue
		}
		hasTest = true
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			switch sel.Sel.Name {
			case "Errorf", "Fatalf", "Error", "Fatal":
				hasAssert = true
			}
			return true
		})
	}
	return hasTest, hasAssert, nil
}

// TestLedgerDeliverablePathGuardPresence 是【对偶门本体】：★ 核「主门还在、★ 有断言、★ 清单还在」 ★。
func TestLedgerDeliverablePathGuardPresence(t *testing.T) {
	root := hollowRepoRoot(t)

	// ① 主门文件必须存在、★ 且**真的**声明了带断言的测试函数。
	mainPath := filepath.Join(root, filepath.FromSlash(ldpDualMainGateRel))
	if _, err := os.Stat(mainPath); err != nil {
		t.Fatalf("★★ 主门 %s 在仓内**不存在** ⇒\n"+
			"★★ ⇒ 「台账点名的交付物、★ 树上必须存在」这道门**消失了** ⇒ ★★ "+
			"★ ⇒ 而【它的对偶门住在这个文件里】⇒ ⇒ 删掉它 ⇒ **再也没人抓** ★★\n"+
			"★★ ⇒ 修法：恢复该门文件（★ `git log -- %s` 可查历史 ★）", ldpDualMainGateRel, ldpDualMainGateRel)
	}
	hasTest, hasAssert, err := ldpHasTestFuncAndAssertions(mainPath)
	if err != nil {
		t.Fatalf("★★ 解析主门 %s 失败：%v", ldpDualMainGateRel, err)
	}
	if !hasTest {
		t.Errorf("★★ 主门 %s 里**一个 `func TestXxx` 声明都没有** ⇒ ⇒ 它**不会跑任何用例** ⇒ ⇒ 判据恒绿 ★★", ldpDualMainGateRel)
	}
	if !hasAssert {
		t.Errorf("★★ 主门 %s 里**没有一处断言调用**（★ Errorf／Fatalf ★）⇒ ⇒ 它只会「跑过」⇒ ⇒ 判据恒绿 ★★", ldpDualMainGateRel)
	}

	// ② 清单必须存在、★ 且**非空**（★ 空清单 ⇒ 主门的第一条判据就恒绿 ★）。
	manPath := filepath.Join(root, filepath.FromSlash(ldpDualManifestRel))
	raw, err := os.ReadFile(manPath)
	if err != nil {
		t.Fatalf("★★ 清单 %s 在仓内**不存在** ⇒ ⇒ 「台账点名的交付物」这件事没被登记 ⇒ ⇒ 主门恒绿 ★★", ldpDualManifestRel)
	}
	rows := 0
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(l) == "" || strings.HasPrefix(l, "#") {
			continue
		}
		rows++
	}
	if rows == 0 {
		t.Errorf("★★ 清单 %s **一条数据行都没有** ⇒ ⇒ 主门的清单侧判据恒绿 ★★", ldpDualManifestRel)
	}

	// ③ 而【本门自己】也不能被掏空（★ 自检臂 ★）。
	selfPath := filepath.Join(root, filepath.FromSlash(ldpDualSelfRel))
	hasTest, hasAssert, err = ldpHasTestFuncAndAssertions(selfPath)
	if err != nil {
		t.Fatalf("★★ 解析本门 %s 失败：%v", ldpDualSelfRel, err)
	}
	if !hasTest || !hasAssert {
		t.Errorf("★★ 本门 %s 自己**没有带断言的测试函数** ⇒ ⇒ 对偶链断了（★ 本门被掏空 ⇒ 没人抓主门 ★）★★", ldpDualSelfRel)
	}
}
