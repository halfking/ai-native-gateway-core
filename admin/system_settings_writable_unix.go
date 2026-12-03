//go:build !windows

package admin

import "syscall"

// wOK is POSIX W_OK (write permission check for access(2)).
const wOK = 0x2

// pathWritable reports whether the current process may write to path.
//
// ★ 2026-12-04 审计轮修复：本函数此前叫 isWritable，实现方式是
// **在目标目录里真实创建一个 .write_test 文件再删掉**。那是 GET
// /api/admin/fs/browse 的副作用 —— 一次「浏览」会往被浏览的目录写文件：
//   - 违反 HTTP GET 的只读语义；
//   - 只读挂载/无权限目录会被污染或留下残留（Remove 失败时 .write_test 留在盘上）；
//   - 与并发写入方构成 TOCTOU。
//
// 现改为 access(2) 判定，**零副作用**。
//
// 语义差异（登记）：access(2) 按**真实 uid/gid** 判（容器内非 root 的 llmgw），
// 比看 mode 位准确；但它不覆盖 ACL/只读文件系统之外的特殊挂载语义。
func pathWritable(path string) bool {
	return syscall.Access(path, wOK) == nil
}
