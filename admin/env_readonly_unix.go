//go:build !windows

package admin

import (
	"syscall"
)

// mountIsReadOnly 判定 path 所在挂载点是否为**只读**。
//
// # 这道检查为什么必须有（2026-12-06 真机实测）
//
// 「文件属主是谁 / 权限位有没有写位」**不等于**「本进程能不能写」：
//
//	systemd 的 ProtectSystem=full 会把 **/etc 整棵树挂成只读**（bind mount + ro），
//	而 unit 里的文件权限位**完全没变**（还是 root:root 0600、进程也还是 root）。
//	⇒ 于是「属主 + 权限位」这套判据**全部通过**、判成「可写」，
//	  但真正落笔时第一步（建备份 / 建临时文件）就 **EROFS**（read-only file system）。
//
// 实测逐字（245，2026-12-06）：
//
//	backup failed: open /etc/llm-gateway-go/env.bak.20261205-213027: read-only file system
//
// ⇒ ⇒ 而**「可写」这个判据的消费者是 UI**：管理台据此显示「可直接改写」、
//	  并签发 confirm_token ⇒ **UI 承诺了一件做不到的事** ⇒
//	  这正是 admin/env_source.go 开头写的「假修复」家族。
//
// ⇒ 所以判据必须补上**第三道**：挂载点只读 ⇒ 判成不可写。
//
// # 口径
//
//   · 只看**路径所在挂载点**的 ST_RDONLY 标志（statfs）。
//   · statfs 失败（路径不存在 / 权限不足 / 平台不支持）⇒ **返回 false**（不判只读）：
//     理由是「检测不出来」与「确实是只读」不能混为一谈；判成不可写会把
//     真正可写的场景也堵死，而那属于**误伤**；只读的真实阻断仍会在
//     落笔时以 EROFS 暴露（且已由两段式落笔保证「一个字节都没落到目标路径」）。
//   · ST_RDONLY 的值在各 unix 平台一致为 0x1（Linux/Darwin 皆然），
//     故此处直接用常量，避免为它引入平台分派文件。
const mountFlagReadOnly = 0x1

// envStatfsProbe 是「读挂载标志」的**可测缝**（生产恒为 nil ⇒ 走真实 statfs）。
//
// ★ 为什么要有这个缝（不是为了让门好写，而是为了让门**能在普通机器上跑**）★
//	真造一个只读挂载需要 root（mount -o remount,ro）⇒
//	在普通开发者机器 / CI 上**造不出来** ⇒ 门要么恒红、要么被跳过 ⇒ 门就废了。
//	⇒ 而这道门真正要守的是**判据的接线**（只读 ⇒ 不可写），
//	  内核 statfs 的行为由内核保证、不需要我们重测。
var envStatfsProbe func(path string) (uint64, error)

func mountIsReadOnly(path string) bool {
	if envStatfsProbe != nil {
		flags, err := envStatfsProbe(path)
		if err != nil {
			return false
		}
		return flags&mountFlagReadOnly != 0
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return false
	}
	return st.Flags&mountFlagReadOnly != 0
}
