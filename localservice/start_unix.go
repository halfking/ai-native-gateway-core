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

// killProcessGroup 杀掉子进程**所在的整个进程组**。
//
// ★ 为什么要杀组而不是只杀主进程（★ 2026-12-02 审计轮真缺陷 ★）：
//   configureDetachedProcess 把子进程放进**独立进程组** ⇒
//   而「拉起来但没就绪」的运行时（例：ollama serve 起来但端口被占/模型加载失败）
//   ⇒ 若只杀主进程 ⇒ ★ 它 fork 出来的子孙进程会**留下** ⇒
//   ⇒ 那些子孙**继续占着端口、抢着同一份模型目录** ⇒ ★★ 下一轮 worker
//   ⇒ 又探不到「在不在跑」⇒ **又拉起第二个** ⇒ ★★ 实例越拉越多 ★★
//   ⇒ ⇒ 故：**杀整个进程组**（负 pid ⇒ 整组）★
//
// ★ 注意：**不**在这里 Wait（回收由 start.go 里既有的 Wait goroutine 负责）★
func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	// ★ 先温和地终止整组（让运行时有机会自己收尾）★，再强杀主进程兜底。
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	_ = cmd.Process.Kill()
}
