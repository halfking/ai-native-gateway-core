package admin

// env_stat.go — 属主判定的**平台无关内核**（2027-01-02 审计 F-05）。
//
// ★ 为什么单独抽一层：★ F-05 的缺陷形态是「进程 uid 与文件属主 uid 在
//   无 POSIX UID 语义的平台上同为 -1 ⇒ 判定恒真」，★ 它在 Unix 上**永远
//   不显形**（Unix 的 uid 恒 ≥ 0）⇒ ★ 若把判定写死在平台文件里，
//   回归门就只能在 Windows 上跑、macOS/Linux 上恒绿 ⇒ 门没有牙 ★
//   ⇒ ★ 这里把判定抽成纯函数（两个 int 入参），★ 任一平台都能测 ★。

// envFileOwnedByUID 判断"文件属主 uid == 进程 uid"。
//
// ★ 任一 uid < 0 ⇒ 判为"非属主"：★ 无 POSIX UID 语义的平台
//
//	（Windows：os.Geteuid() 恒 -1、envFileOwnerUID 恒 -1）若直接比大小，
//	-1 == -1 会让"非属主"分支永远进不去 ⇒ fileWritableByProcess 的
//	权限位检查被跳过、"可写"判定恒真 ★。
func envFileOwnedByUID(ownerUID, procUID int) bool {
	if ownerUID < 0 || procUID < 0 {
		return false
	}
	return ownerUID == procUID
}
