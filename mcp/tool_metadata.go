package mcp

// 本文件把「上游 MCP 工具注解」翻译成网关治理链认识的元数据。
//
// ★ 2026-12-24（批判式审计轮 F-5）★：**背景**
//
//	自动登记（`autoRegister`）此前把每个上游发现的工具一律写成
//	`VisibilityPublic` ＋ `SensitivityRead` ＋ `ClassRead`（既有审计 M-04）。
//	⇒ ① 审批闸的触发条件（RequireApproval 或 Sensitivity==high）对**自动登记
//	  工具永不成立** ⇒ 高危写类工具可被无审批直接调用；
//	⇒ ② 写类工具按读档限流（RPM 档位错配）；
//	⇒ ③ 敏感度分析维度对这类工具**恒报 read** ⇒ 审计结论失真。
//
//	上游 MCP 协议本身带注解（`readOnlyHint` / `destructiveHint` /
//	`idempotentHint`），它们是**上游自己声明的**语义 ⇒ 可以作为推导依据。
//	但注解是**不可信输入**（上游可谎报），所以推导必须**保守**：
//	· 声明只读 ⇒ 仍按 read 档，但**不降低**到比 read 更宽松的处置；
//	· 声明可写/破坏性 ⇒ 升到 write 档（审批闸按 write 的既有口径不自动触发，
//	  但敏感度与限流档位会正确归位）；
//	· 声明破坏性 ⇒ 升到 high 档 ⇒ **审批闸触发**（fail-closed 方向）；
//	· 没有任何注解 ⇒ 保守按 write 档（未知 ⇒ 不假设只读）。

// toolAnnotationMeta 是从上游注解推导出的治理元数据。
type toolAnnotationMeta struct {
	Sensitivity     Sensitivity
	Class           ToolClass
	RequireApproval bool
	// Derived 标记该元数据是否来自注解推导（false ⇒ 兜底默认）。
	Derived bool
}

// annotationBool 读取注解里的布尔标志。
//
// 上游可能把标志写成布尔、也可能写成字符串（"true"/"false"）⇒ 两种都认。
func annotationBool(annotations map[string]any, key string) (bool, bool) {
	if annotations == nil {
		return false, false
	}
	raw, ok := annotations[key]
	if !ok {
		return false, false
	}
	switch v := raw.(type) {
	case bool:
		return v, true
	case string:
		switch v {
		case "true":
			return true, true
		case "false":
			return false, true
		}
	}
	return false, false
}

// deriveToolMetadataFromAnnotations 把上游 MCP 注解翻译成治理元数据。
//
// 保守规则（fail-closed 方向）：
//
//	destructiveHint=true        ⇒ high  ＋ 需审批
//	readOnlyHint=false          ⇒ write（显式声明可写）
//	readOnlyHint=true           ⇒ read（上游声明只读）
//	无注解 / 注解不可解析        ⇒ write（未知不假设只读）
func deriveToolMetadataFromAnnotations(annotations map[string]any, adapterSensitivity Sensitivity) toolAnnotationMeta {
	destructive, hasDestructive := annotationBool(annotations, "destructiveHint")
	readOnly, hasReadOnly := annotationBool(annotations, "readOnlyHint")

	switch {
	case hasDestructive && destructive:
		// 上游声明该工具会破坏性修改 ⇒ 按高敏处理并触发审批闸。
		return toolAnnotationMeta{
			Sensitivity:     SensitivityHigh,
			Class:           ClassWrite,
			RequireApproval: true,
			Derived:         true,
		}
	case hasReadOnly && readOnly:
		// 上游声明只读 ⇒ 读档（限流走读档、敏感度报 read）。
		return toolAnnotationMeta{
			Sensitivity: SensitivityRead,
			Class:       ClassRead,
			Derived:     true,
		}
	case hasReadOnly && !readOnly:
		// 上游显式声明「不是只读」⇒ 写档。
		return toolAnnotationMeta{
			Sensitivity: SensitivityWrite,
			Class:       ClassWrite,
			Derived:     true,
		}
	default:
		// ★ 兜底：上游没给注解 ⇒ **继承适配器声明的敏感度**；适配器也没声明
		//   ⇒ 按 write 档（保守）。
		//
		// ★ 这里**刻意不**按 read 兜底：旧行为（写死 read）正是 M-04 的根因
		//   —— 未知工具被当成只读 ⇒ 写类工具落在读档限流上、审批闸永不触发。
		//   改保守后，管理员可在注册面显式登记该工具并把它调成 read。
		return fallbackToolMetadata(adapterSensitivity)
	}
}

// fallbackToolMetadata 是「未登记上游工具」回退分支的治理元数据。
//
// ★ 2026-12-24（批判式审计轮 F-6）★：既有审计 M-06 指出该分支合成的是
// 「最宽松」Tool 投影（public ＋ read）⇒ 工具级三闸（可见性 / 审批 /
// 参数校验）被整体绕过。收紧口径：
//
//	· 可见性 ⇒ 仍按 public（**不改**：服务级 ACL 与 key×工具允许表已在此
//	  分支之外生效；改 private 会破坏「未登记工具由上游裁定」的既有契约，
//	  见 mcp/legacy_contract_test.go）；
//	· 敏感度/类别 ⇒ **继承适配器声明的 Sensitivity**（不再一律 read），
//	  适配器未声明时按 write 档（保守 ⇒ 不假设只读）。
//	  ★ 关键点：Adapter 结构体**本来就有** `Sensitivity` 字段（适配器级
//	  敏感度，注释明写「工具可单独覆盖」），但该回退分支此前**从未读取它**
//	  ⇒ 管理员在适配器上声明的敏感度对未登记工具**完全无效**。
//	  修好后：适配器声明 read ⇒ 读档；声明 write/high ⇒ 写档/高敏档
//	  ⇒ 审批闸对 high 真正触发、限流档位不再错配。
//	· 参数校验 ⇒ 无 schema 可校验（上游未登记工具没有 InputSchema），
//	  这一点**无法在网关侧补齐** ⇒ 如实登记为遗留边界。
func fallbackToolMetadata(adapterSensitivity Sensitivity) toolAnnotationMeta {
	switch adapterSensitivity {
	case SensitivityRead:
		return toolAnnotationMeta{Sensitivity: SensitivityRead, Class: ClassRead, Derived: true}
	case SensitivityWrite:
		return toolAnnotationMeta{Sensitivity: SensitivityWrite, Class: ClassWrite, Derived: true}
	case SensitivityHigh:
		// 高敏 ⇒ 审批闸触发（与显式登记的高敏工具同口径）。
		return toolAnnotationMeta{Sensitivity: SensitivityHigh, Class: ClassWrite, RequireApproval: true, Derived: true}
	default:
		// ★ 兜底：适配器未声明敏感度 ⇒ 保守按 write 档（不假设只读）。
		//
		// ★ 这里**刻意不**按 read 兜底：旧行为（写死 read）正是 M-04 的根因
		//   —— 未知工具被当成只读 ⇒ 写类工具落在读档限流上、审批闸永不触发。
		//   改保守后，管理员可在注册面显式登记该工具并把它调成 read。
		return toolAnnotationMeta{Sensitivity: SensitivityWrite, Class: ClassWrite, Derived: false}
	}
}
