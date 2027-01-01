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

// envFileOwnedByProcess Windows 无 POSIX UID 语义 ⇒ 一律判为"非属主"。
//
// ★ 2027-01-02 审计 F-05：否则 os.Geteuid()=-1 与 envFileOwnerUID()=-1
// 相等 ⇒ 属主判定恒真 ⇒ fileWritableByProcess 跳过权限位检查 ⇒
// Windows 上"可写"恒真，与本文件注释声明的退化语义不符。
func envFileOwnedByProcess(st os.FileInfo) bool {
	if st == nil {
		return false
	}
	return envFileOwnedByUID(envFileOwnerUID(st), os.Geteuid())
}
