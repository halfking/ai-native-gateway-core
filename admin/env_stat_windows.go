//go:build windows

package admin

import "os"

// envFileOwnerUID Windows 无 POSIX UID 语义，返回 -1（由 os.Chown 忽略；
// fileWritableByProcess 仅退化到权限位检查）。
func envFileOwnerUID(_ os.FileInfo) int {
	return -1
}

// envFileOwnerGID Windows 无 POSIX GID 语义，返回 -1（由 os.Chown 忽略）。
func envFileOwnerGID(_ os.FileInfo) int {
	return -1
}
