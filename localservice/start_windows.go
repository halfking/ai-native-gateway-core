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
