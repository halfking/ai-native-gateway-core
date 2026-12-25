package admin

// auto_title_background_recover_test.go —— auto_title 的后台 goroutine
// **panic 不得打挂网关进程**（★ 2026-12-25 12h 审计 F-21 的守护用例 ★）
//
// # ★★ 这道用例守的是什么 ★★
//
// ★ `admin/auto_title_generator.go` 里有**三处每请求一条**的 goroutine：
//   `:119` 的 title 生成（★ 走 DB 往返 ＋ 上游 LLM 调用 ★）、`:196` 的 provisional 落地、
//   `:214` 的 memora 推送（★ 嵌套在外层里 ★）。
// ★ 未带 recover 时，其中任何一次 panic（★ 例如 nil 解引用 ★）都会
//   **打挂整个网关进程** —— Go 的 panic 跨 goroutine 无人能接 ⇒
//   **单次 DB/LLM 侧偶发 ⇒ 全网关不可用**。
//
// ★ 本轮修法：三处都经 `runAutoTitleBackground` 起 ⇒ panic 被隔离并落日志。
//
// # ★★ 负控口径 ★★
//
// ★ 这道用例的**红**不是断言失败，而是**进程被 panic 打死**
//   ⇒ 回退 recover ⇒ `go test` 非零退出 ⇒ **判红成立**。

import (
	"testing"
	"time"
)

// TestRunAutoTitleBackground_PanicDoesNotKillProcess 后台执行体的 panic
// 必须被隔离：进程存活，且 panic 已经展开结束。
func TestRunAutoTitleBackground_PanicDoesNotKillProcess(t *testing.T) {
	finished := make(chan struct{})
	runAutoTitleBackground("test", func() {
		// ★ defer 在 panic 展开时**照样执行** ⇒ finished 一定被关掉
		defer close(finished)
		panic("auto_title boom")
	})
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("后台执行体未结束：panic 展开未完成")
	}
	// ★ 走到这里说明**进程没被 panic 打死** ⇒ recover 生效。
}

// TestRunAutoTitleBackground_NormalPathUnaffected 正常路径必须**原样跑完**
// （★ 防过度修正：不能把正常执行也吞掉 ★）。
func TestRunAutoTitleBackground_NormalPathUnaffected(t *testing.T) {
	called := false
	runAutoTitleBackground("test", func() {
		called = true
	})
	if !called {
		t.Fatal("正常路径没有被执行")
	}
}
