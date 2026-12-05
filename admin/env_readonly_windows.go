//go:build windows

package admin

// mountIsReadOnly —— 非 unix 平台的兜底实现：**恒 false（不判只读）**。
//
// 理由：Windows 没有 unix 的 statfs/ST_RDONLY 这套挂载只读标志；
// 而「检测不出来」与「确实是只读」不能混为一谈（见 unix 版注释），
// ⇒ 这里选择**不阻断**，让真正的落笔失败去暴露问题。
//
// 注：admin 包因 env_source.go / system_config_env.go 使用 syscall.Stat_t
// **本就不可在 Windows 编译**（实测 GOOS=windows go build ./admin/ 报
// undefined: syscall.Stat_t）；本文件是为保持平台分派结构完整而存在。
func mountIsReadOnly(path string) bool {
	return false
}

// envStatfsProbe —— 与 unix 版同名同型的**可测缝**（保持跨平台结构一致）。
//
// Windows 版恒不判只读 ⇒ 缝在这里也恒返回「非只读」。
var envStatfsProbe func(path string) (uint64, error)
