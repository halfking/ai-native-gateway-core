//go:build !windows

package localservice

import (
	"os/exec"
	"syscall"
)

// configureDetachedProcess 把子进程放进**独立进程组**。
//
// ★ 为什么要脱离网关自己的进程组：网关收到 SIGTERM/SIGINT 时会整组被杀 ⇒
//
//	子进程会被一起带走 ⇒ 「拉起来的本地推理服务跟着网关一起死」⇒
//	独立进程组 ⇒ 网关退出不影响它（这正是「拉起服务」该有的语义）。
func configureDetachedProcess(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}
