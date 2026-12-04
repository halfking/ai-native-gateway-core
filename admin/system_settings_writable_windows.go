//go:build windows

package admin

import "os"

// pathWritable reports whether path looks writable, **without** touching it.
//
// ★ 2026-12-04 审计轮修复：见 system_settings_writable_unix.go 的说明——
// 旧实现会在被浏览目录里真实创建 .write_test 再删除（GET 的写副作用）。
//
// Windows 没有 access(2) 等价物，这里用 mode 位**近似**：
//   - 只读位（0o200）被清零 ⇒ 判不可写；
//   - 不覆盖 ACL / 只读卷 / 共享冲突等 Windows 特有语义 ⇒ 可能与真实可写性不一致。
//
// 该近似只用于 UI 的「可写」提示，不参与任何授权判定（授权走
// RequireSuperAdminForWrite + 路径白名单）。
func pathWritable(path string) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	return fi.Mode().Perm()&0o200 != 0
}
