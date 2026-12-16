package main

// stop_func_never_nil_gate_test.go —— 「承接型 stop 函数永不为 nil」的门
// （2026-12-17，211 停机期 nil panic 的根因）。
//
// # 这道门拦的是什么
//
// 生产实测（211 蓝绿切换，容器 llm-gateway-211-b）：优雅关闭过程中
//
//	panic: runtime error: invalid memory address or nil pointer dereference
//	[signal SIGSEGV: segmentation violation code=0x1 addr=0x0 pc=0x456aac]
//	goroutine 1 [running]:
//	main.main()
//	    /app/cmd/gateway/main.go:9559 +0x2a550
//
// 退出码 2、非 OOM；`gateway stopped` 已打印之后约 200ms 才 panic。
//
// 根因：`main.go:649` 的 `defer stopTokenRefreshDaemon()` 是**无条件**的，
// 而 `stopTokenRefreshDaemon` 是 `setupLicenseAndCoreDeps` 的**具名返回值**
// （默认 nil），只有 `LICENSE_AUTHORITY_URL` 非空时才被赋值。211 实测
// `LICENSE_*` 环境变量键数 0、启动日志 `token refresh daemon disabled
// (LICENSE_AUTHORITY_URL not set)` ⇒ 该值是 nil ⇒ main 返回时**调用 nil
// 函数值**。
//
// 调用 nil 函数值不会进入任何被调者 ⇒ 栈里只剩调用方 `main.main()`，
// 且 PC 落在 main 收尾 `}` 的 defer 处理区 —— 与实测栈形态逐项吻合
// （本机最小复现 `var f func(); defer f()`：先打印主体完成、再 panic、
// addr=0x0、单帧 main.main()@收尾行、退出码 2）。
//
// ★ 同一形态在生产已复发多次（`panic_phase.go` 记录 2026-12-05 的 211 旧槽 a
//
//	与 245 旧槽 8781 两起），所以这不是偶发竞态，而是**确定性缺陷**：
//	任何未设 LICENSE_AUTHORITY_URL 的部署，每次优雅停机都会走到这里。
//
// # 判据为什么是「行为」而不是「字符串在不在」
//
// 字符串断言证明不了「那个值不是 nil」。本门**真调 helper、真调用返回的
// stop 函数**：nil 会当场 panic，与生产同形态。静态腿只用来钉住
// 「no-op 默认值必须在任何条件分支之前」这一结构约束（否则后人把默认值
// 挪进分支里，等于没修）。
//
// ★ 修法刻意落在两个 helper 里、**不动 main.go**：main.go 有一批按行号钉死的
//
//	权威坐标（见 main.go:8914-8922 自陈），在那些坐标之前插行要重钉四面文档。
import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"testing"
	"time"
)

// ── 腿 1（行为）：未设 LICENSE_AUTHORITY_URL 时 stop 必须可调用 ──────────
//
// ★ 这是 211 的真实形态。负控：若把 no-op 默认值删掉，本腿必须红。
func TestSetupLicenseAndCoreDepsStopFuncIsCallableWhenAuthorityURLUnset(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // 避免 token 目录落到真实 home
	t.Setenv("LICENSE_MODE", "online")
	t.Setenv("LICENSE_AUTHORITY_URL", "")

	_, _, _, _, _, _, _, _, stop := setupLicenseAndCoreDeps(nil, time.Now())

	if stop == nil {
		t.Fatal("★ setupLicenseAndCoreDeps 在未设 LICENSE_AUTHORITY_URL 时返回 nil stop 函数 —— " +
			"main.go 的无条件 `defer stopTokenRefreshDaemon()` 会在 main 返回时调用 nil 函数值 " +
			"⇒ SIGSEGV addr=0x0、栈只剩 main.main()、退出码 2（211 实测根因）")
	}
	// 真调用：nil 会在这里当场 panic（与生产同形态），不是只做非 nil 断言。
	stop()
}

// ── 腿 2（行为）：设了 LICENSE_AUTHORITY_URL 时同样必须可调用 ──────────────
//
// ★ 正控另一侧：两条路径都必须非 nil，防止「只把某一条分支写死」也能绿。
func TestSetupLicenseAndCoreDepsStopFuncIsCallableWhenAuthorityURLSet(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("LICENSE_MODE", "online")
	t.Setenv("LICENSE_AUTHORITY_URL", "https://license.invalid")

	_, _, _, _, _, _, _, _, stop := setupLicenseAndCoreDeps(nil, time.Now())

	if stop == nil {
		t.Fatal("★ 设了 LICENSE_AUTHORITY_URL 时 stop 仍是 nil —— 守护进程分支没有把 cancel 带出")
	}
	stop()
}

// ── 腿 3（结构）：no-op 默认值必须在任何分支之前 ──────────────────────────
//
// ★ 为什么要钉结构：把 `stopX = func() {}` 挪进某个 if 分支里，行为门在
//
//	「该分支命中」时照样绿，但未命中时又回到 nil。⇒ 必须钉「第一条语句」。
func TestStopFuncNoopDefaultPrecedesEveryBranch(t *testing.T) {
	cases := []struct {
		file  string
		fn    string
		ident string
	}{
		{"main_license_deps.go", "setupLicenseAndCoreDeps", "stopTokenRefreshDaemon"},
		{"main_auth_media.go", "setupAuthAndMediaHandlers", "stopKeyStoreSync"},
	}
	for _, tc := range cases {
		t.Run(tc.fn, func(t *testing.T) {
			src, err := os.ReadFile(tc.file)
			if err != nil {
				t.Fatalf("读 %s: %v", tc.file, err)
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, tc.file, src, 0)
			if err != nil {
				t.Fatalf("解析 %s: %v", tc.file, err)
			}
			var fn *ast.FuncDecl
			for _, d := range f.Decls {
				if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == tc.fn {
					fn = fd
					break
				}
			}
			if fn == nil || fn.Body == nil || len(fn.Body.List) == 0 {
				t.Fatalf("★ 找不到 %s 的函数体（形态变了，请同步本门）", tc.fn)
			}

			// ① 第一条语句必须就是给该变量赋一个函数字面量。
			first, ok := fn.Body.List[0].(*ast.AssignStmt)
			if !ok || len(first.Lhs) != 1 || len(first.Rhs) != 1 {
				t.Fatalf("★ %s 的第一条语句不是赋值 —— no-op 默认值必须排在任何分支之前（实际第一条：%T @%s）",
					tc.fn, fn.Body.List[0], fset.Position(fn.Body.List[0].Pos()))
			}
			lhs, ok := first.Lhs[0].(*ast.Ident)
			if !ok || lhs.Name != tc.ident {
				t.Fatalf("★ %s 的第一条语句赋的不是 %s（实际 @%s）—— 默认值被挪走了",
					tc.fn, tc.ident, fset.Position(first.Pos()))
			}
			if _, ok := first.Rhs[0].(*ast.FuncLit); !ok {
				t.Fatalf("★ %s 的默认值不是函数字面量（@%s）—— 换成别的表达式可能又是 nil",
					tc.fn, fset.Position(first.Rhs[0].Pos()))
			}

			// ② 负控：真正的条件赋值必须**仍然存在** —— 否则「把守护进程/同步
			//    整段删掉」也能满足①，而那不是修复。
			conditional := 0
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				as, ok := n.(*ast.AssignStmt)
				if !ok {
					return true
				}
				if len(as.Rhs) != 1 {
					return true
				}
				for _, l := range as.Lhs {
					if id, ok := l.(*ast.Ident); ok && id.Name == tc.ident && as != first {
						if _, isLit := as.Rhs[0].(*ast.FuncLit); !isLit {
							conditional++
						}
					}
				}
				return true
			})
			if conditional == 0 {
				t.Fatalf("★ %s 里找不到对 %s 的条件赋值（非字面量）—— "+
					"真正的 stop/cancel 没有带出来，本门在给一个空壳兜底", tc.fn, tc.ident)
			}
		})
	}
}
