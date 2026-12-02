//go:build !windows

package localservice

import (
	"context"
	"syscall"
	"testing"
	"time"
)

// TestStartReclaimsProcessWhenNeverReady —— **拉起失败 ⇒ 进程真的被回收**。
//
// ★ 为什么这条门不可省（★ 本轮审计实测 ★）：★ 既有门
// `TestStartLaunchesButNeverReady` 只断言了「报错」＋「Ready=false」，
//
//	**并没有断言「那个被拉起来的进程真的死了」** ★ ⇒ ⇒ ★ 而「回收」这条语义
//	恰恰是【进程/句柄泄漏】与【两个实例抢同一份模型目录】的根因所在
//	（★ 见 start.go ⑥ 的注释：★ 进程被 detach、★ 下一轮探不到 ⇒ 又拉第二个 ★）★
//	⇒ ⇒ ★ ⇒ 「没就绪 ⇒ 杀掉刚拉起的进程组」这条承诺**必须被钉住** ★
//
// ★ 手段：★ 用 `syscall.Kill(pid, 0)` 探测进程是否还活着（★ Unix 语义：
//
//	信号 0 只做存在性检查、★ 不真的发信号 ★）⇒ ⇒ ★ 判据是【真的没了】★★
//
// ★ 为何 Unix 专用：★ `syscall.Kill` 在 Windows 上不存在（★ 而仓内的
//
//	`start_windows.go` 本就只杀主进程、★ 没有进程组语义 ★ ⇒ 语义本就不同 ★）★★
func TestStartReclaimsProcessWhenNeverReady(t *testing.T) {
	res, err := Start(context.Background(), Runtime{
		Kind:         "test-runtime",
		DisplayName:  "Test Runtime",
		DefaultPort:  45998,
		StartCommand: []string{"/bin/sh", "-c", "sleep 300"},
	}, StartOptions{
		Host:        "127.0.0.1",
		Port:        45998,
		WaitTimeout: 800 * time.Millisecond,
	})
	if err == nil {
		t.Fatal("服务没就绪，必须报错")
	}
	if !res.Started {
		t.Fatal("Started = false，want true（★ 进程确实被拉起过 ★）")
	}
	if res.Ready {
		t.Fatal("Ready = true，want false")
	}
	if res.PID <= 0 {
		t.Fatalf("PID = %d，want > 0（★ 没有 PID 就无从断言回收 ★）", res.PID)
	}

	// ★ 判决性断言：★ **进程组真的死了**（★ 不只是「函数返回了错误」 ★）。
	dead := false
	for i := 0; i < 40; i++ {
		// ★ 信号 0 ＝ 存在性检查：★ 返回 nil ⇒ 进程还活着 ★
		if kerr := syscall.Kill(res.PID, 0); kerr != nil {
			dead = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !dead {
		t.Errorf("★ 拉起失败后进程 %d **还活着** ⇒ ★ 「没就绪就杀掉进程组」这条承诺没兑现 ⇒ ★ ⇒ 下一轮 worker 会【又拉一个】、★ 两个实例抢同一份模型目录 ★", res.PID)
		// ★ 收尾：★ 别把泄漏留给这台机器 ★
		_ = syscall.Kill(-res.PID, syscall.SIGKILL)
		_ = syscall.Kill(res.PID, syscall.SIGKILL)
	}
}
