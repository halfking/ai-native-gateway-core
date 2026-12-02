//go:build windows

package localservice

import (
	"os/exec"
	"syscall"
)

// configureDetachedProcess 在 Windows 上隐藏控制台窗口。
//
// ★ 与 Unix 的 Setpgid 语义不同：Windows 没有「进程组」这一层，
//
//	且 CREATE_NEW_PROCESS_GROUP / DETACHED_PROCESS 需要 golang.org/x/sys/windows
//	的常量（此处不引额外依赖）⇒ 只做「不弹控制台窗口」。
//	后果（**如实记录，不假装等价**）：Windows 上网关退出时子进程可能被连带终止。
func configureDetachedProcess(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
}

// killProcessGroup 在 Windows 上杀主进程。
//
// ★ **与 Unix 语义不同、如实记录**（★ 不假装等价 ★）：
//   Windows 没有 POSIX 意义上的「进程组」⇒ 杀整组需要 job object
//   （需要 golang.org/x/sys/windows 的额外依赖 ⇒ 此处不引）
//   ⇒ ⇒ 故：只杀主进程 ⇒ ★ 其 fork 出来的子孙**可能留下** ★
//   ⇒ ⇒ 后果（与 Unix 版的差距）如实记在此处，不隐藏。
func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}
