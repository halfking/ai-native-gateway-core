//go:build !windows

package admin

import (
	"os"
	"syscall"
)

// envFileOwnerUID 取文件的属主 UID（取不到就返回 -1＝交给 os.Chown 忽略）。
func envFileOwnerUID(st os.FileInfo) int {
	if st == nil {
		return -1
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		return int(sys.Uid)
	}
	return -1
}

// envFileOwnerGID 取文件的属组 GID（取不到就返回 -1＝交给 os.Chown 忽略）。
func envFileOwnerGID(st os.FileInfo) int {
	if st == nil {
		return -1
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		return int(sys.Gid)
	}
	return -1
}

// envFileOwnedByProcess 判断文件是否属于本进程用户。
//
// ★ 2027-01-02 审计 F-05：uid<0 表示当前平台没有 POSIX UID 语义
// （Windows 的 os.Geteuid() 恒为 -1）⇒ 此时**不得**把 -1 与 -1
// 当成"同属主"，否则属主判定恒真、权限位检查被跳过。
func envFileOwnedByProcess(st os.FileInfo) bool {
	if st == nil {
		return false
	}
	return envFileOwnedByUID(envFileOwnerUID(st), os.Geteuid())
}
