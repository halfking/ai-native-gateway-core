package main

// windows_platform_test.go —— Windows 平台能力探测 helper（★ 2026-12-04 L331 轮落档 ★）
//
// # ★★★ 为什么【按能力探测】而不是【按平台名跳过】★★★
//
//	★ 仓内既有先例（★ docs/audit/2026-10-22-96h-修正任务审计-分支治理与跨平台门禁.md ★
//	  §4.5 ★）：★ `scripts/apply-db-revision-sequence_runtime_test.py` 的
//	  `_posix_runtime_available()` ——★ **判据用「实测能力」而非平台名** ★★
//	  ⇒ ★ **平台名会把「Windows 开发者模式已开」误判成不可跑** ★★
//	★ ⇒ ★ **本 helper 沿用同一条纪律**：★
//	  ★ **不是**「GOOS == windows 就跳过」
//	  ★ **而是**「**实测这台机器能不能建 symlink**」★
//	    ⇒ ★ Windows **开了开发者模式**的机器 ⇒ **能建** ⇒ ★ **照跑**（★ 不误伤 ★）
//	    ⇒ ★ Windows **没开**的机器 ⇒ **建不了** ⇒ ★ **跳过**（★ 真环境限制 ★）
//	★ ⇒ ★★ **⇒ 跳过只发生在「真跑不了」的时候、★ 而不发生在「平台名恰好是 windows」的时候 ★★
//	  ⇒ ★★ **⇒ 这正是「豁免不会掩盖真回归」的机械保证** ★★
//
// # ★★★ 三种能力、★ 三种探测（★ 各自独立、★ 不混用 ★）★★
//
//	① **symlink 能力**：★ Windows 建符号链接需 `SeCreateSymbolicLinkPrivilege`
//	  （★ 或开发者模式 ★）⇒ ★ 探测＝**在临时目录真建一个链接再删掉** ★
//	② **POSIX 路径形态**：★ `/tmp/foo` 这种**硬编码 POSIX 路径**的断言
//	  ⇒ ★ Windows 上 filepath 语义不同 ⇒ 探测＝**该断言依赖 POSIX 绝对路径** ★
//	③ **子进程 POSIX 形态**：★ `#!/bin/sh` + `exec '<posix path>'` 的 fixture
//	  ⇒ ★ Windows 上需要 Git Bash 的 sh 路径映射 ⇒ 探测＝**有无可用的 POSIX shell** ★
//
// ★ ★★ 而【第 ② ③ 类**不是**环境限制、★ 是**断言本身写死了 POSIX 形态】★★
//	★ ⇒ ★ 那类是【真缺陷】⇒ ★ **正解是修断言**、★ **不是跳过** ★
//	★ ⇒ ★ 本 helper **只提供「真跑不了」的探测**、★ **不给「断言写错」兜底** ★
//	★ ★★ **⇒ 这条边界必须守住**：★★
//	  ★ **豁免只许覆盖「环境限制」、★ 不许覆盖「断言本身错」** ★
//	  ★ ★★ 否则就是【把真缺陷藏起来】★★

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// windowsSymlinkAvailable 实测这台机器能不能建符号链接。
//
// ★ ★★ 为什么【实测】而不是【看 GOOS】★★
//
//	★ Windows 上建 symlink 需要特权（★ `SeCreateSymbolicLinkPrivilege` ★）
//	★ ★★ ⇒ **同一个 Windows 上、★ 不同配置 ⇒ 能力不同** ★★
//	★ ★★ ⇒ **看平台名 ⇒ 必然误伤「开了开发者模式的 Windows」★★
//	★ ⇒ ★ **探针＝在临时目录真建一个链接、★ 再删掉** ★（★ 零副作用 ★）
func windowsSymlinkAvailable() bool {
	// ★ 探测本身零副作用 ⇒ 用 os.MkdirTemp + 事后清理。
	dir, err := os.MkdirTemp("", "symlink-probe-")
	if err != nil {
		return false
	}
	defer os.RemoveAll(dir)

	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		return false
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		// ★ ★★ 建不了 ⇒ **真跑不了** ★★（★ Windows 无特权时的典型形态 ★）
		return false
	}
	// ★ 建成了 ⇒ 清掉探针、★ 返回「可用」。
	_ = os.Remove(link)
	return true
}

// posixShellAvailable 实测这台机器有没有可用的 POSIX shell（★ 供 `#!/bin/sh` fixture 用 ★）。
//
// ★ Windows 上 Git Bash 的 sh 叫 `sh.exe`、★ 且**通常不在 PATH** ★
//
//	★ ⇒ ★ 探测＝**依次试 `sh` / `bash` / `zsh`、★ 真跑一次 `--version` 验明正身** ★
//	★ ⇒ ★ **不是看文件存不存在**（★ Windows 上有 0 字节的 stub 会劫持 LookPath ★）
func posixShellAvailable() bool {
	for _, candidate := range []string{"sh", "bash", "zsh"} {
		path, err := exec.LookPath(candidate)
		if err != nil || path == "" {
			continue
		}
		cmd := exec.Command(path, "--version")
		if err := cmd.Run(); err != nil {
			// ★ 存在但跑不起来（★ 0 字节 stub / 缺依赖 ★）⇒ 试下一个。
			continue
		}
		return true
	}
	return false
}

// skipIfWindowsSymlinkUnavailable 在【建不了 symlink】时跳过本测试。
//
// ★ ★★ 用法纪律（★ 必须在**真正要建 symlink 之前**调用 ★）★★
//
//	★ ★★ **不要**用 `runtime.GOOS == "windows"` 直接跳过 ★★
//	★ ⇒ ★ 因为那会**误伤「Windows 开了开发者模式」的机器**（★ 那台机器能跑、★ 就该跑 ★）
func skipIfWindowsSymlinkUnavailable(t interface {
	Helper()
	Skip(args ...any)
}) {
	t.Helper()
	if windowsSymlinkAvailable() {
		return
	}
	t.Skip("★ 本机建不了符号链接（★ Windows 需 SeCreateSymbolicLinkPrivilege 或开发者模式 ★）" +
		"⇒ ★ 这道门依赖 symlink、★ 真跑不了 ⇒ 显式跳过 ★（★ 不是「平台名判定」★★）")
}

// skipIfNoPosixShell 在【没有可用 POSIX shell】时跳过本测试。
//
// ★ ★★ 用途：★ 只给「fixture 本身是 `#!/bin/sh` + POSIX 路径」的门用 ★★
func skipIfNoPosixShell(t interface {
	Helper()
	Skip(args ...any)
}) {
	t.Helper()
	if posixShellAvailable() {
		return
	}
	t.Skip("★ 本机没有可用的 POSIX shell（★ Windows 的 Git Bash 通常叫 sh.exe 且不在 PATH ★）" +
		"⇒ ★ 这道门的 fixture 是 `#!/bin/sh`、★ 真跑不了 ⇒ 显式跳过 ★")
}

// windowsRuntimeIsWindows 供**判据需要按平台分流**时用（★ 而非「能力不可用」时 ★）。
//
// ★ ★★ 纪律（★ 这条**不是**能力探测 ★）★★
//
//	★ 只有当一条判据**在语义上就是 POSIX 专属**（★ 例如断言 `/tmp/foo` 这种路径形态 ★）
//	  才可以用它 ⇒ ★★ **而且那种情况正解是修断言、★ 不是豁免** ★★
//	★ ⇒ ★ **本 helper 存在、★ 但刻意做得少用** ★（★ 用多了就退化成「按平台名跳过」★★）
func windowsRuntimeIsWindows() bool {
	return runtime.GOOS == "windows"
}
