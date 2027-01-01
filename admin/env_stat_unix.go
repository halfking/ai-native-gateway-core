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
