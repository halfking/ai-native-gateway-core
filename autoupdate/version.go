package autoupdate

import (
	"fmt"
	"strconv"
	"strings"
)

// PreReleaseSuffixes P2 修复：预发布版本标签优先级（数值越大优先级越低）
// alpha < beta < rc < （正式版）
var PreReleaseSuffixes = map[string]int{
	"alpha": 1,
	"beta":  2,
	"rc":    3,
	"":      100, // 正式版
}

// CompareVersions 比较两个语义化版本号（P2 修复：支持 alpha/beta/rc 预发布标签）
// 返回: -1 (v1 < v2), 0 (v1 == v2), 1 (v1 > v2)
// 支持格式: 2.4.2, 2.4.2-alpha, 2.4.2-alpha.1, 2.4.2-beta.2, 2.4.2-rc.1
func CompareVersions(v1, v2 string) int {
	parts1, pre1 := parseVersionWithPreRelease(v1)
	parts2, pre2 := parseVersionWithPreRelease(v2)

	// 比较主版本号
	for i := 0; i < 3; i++ {
		if parts1[i] < parts2[i] {
			return -1
		}
		if parts1[i] > parts2[i] {
			return 1
		}
	}

	// 主版本号相同，比较预发布标签
	return comparePreRelease(pre1, pre2)
}

// parseVersion 解析版本号为 [major, minor, patch]
func parseVersion(v string) [3]int {
	parts, _ := parseVersionWithPreRelease(v)
	return parts
}

// parseVersionWithPreRelease 解析版本号和预发布标签
// 返回: [major, minor, patch], 预发布标签字符串（如 "alpha.1", "beta.2", ""）
func parseVersionWithPreRelease(v string) ([3]int, string) {
	v = strings.TrimPrefix(v, "v")

	// 分离预发布标签（用 - 分隔）
	var preRelease string
	if idx := strings.Index(v, "-"); idx != -1 {
		preRelease = v[idx+1:]
		v = v[:idx]
	}

	parts := strings.Split(v, ".")
	result := [3]int{0, 0, 0}

	for i := 0; i < len(parts) && i < 3; i++ {
		num, err := strconv.Atoi(strings.TrimSpace(parts[i]))
		if err == nil {
			result[i] = num
		}
	}
	return result, preRelease
}

// comparePreRelease 比较预发布标签
// 规则：
//   - 没有预发布标签的版本 > 有预发布标签的版本（如 2.4.2 > 2.4.2-rc.1）
//   - alpha < beta < rc（按字母/优先级排序）
//   - 数字后缀大的更新（如 alpha.2 > alpha.1）
func comparePreRelease(pre1, pre2 string) int {
	// 两者都没有预发布标签
	if pre1 == "" && pre2 == "" {
		return 0
	}
	// 有预发布标签的小于没有预发布标签的（正式版 > 所有预发布版）
	if pre1 == "" {
		return 1
	}
	if pre2 == "" {
		return -1
	}

	// 解析预发布标签：<name>[.<number>]
	name1, num1 := parsePreReleasePart(pre1)
	name2, num2 := parsePreReleasePart(pre2)

	// 比较预发布阶段（alpha < beta < rc）
	priority1, ok1 := PreReleaseSuffixes[name1]
	if !ok1 {
		priority1 = 0 // 未知阶段视为最低优先级
	}
	priority2, ok2 := PreReleaseSuffixes[name2]
	if !ok2 {
		priority2 = 0
	}

	if priority1 != priority2 {
		if priority1 < priority2 {
			return -1
		}
		return 1
	}

	// 同一阶段，比较数字后缀
	if num1 < num2 {
		return -1
	}
	if num1 > num2 {
		return 1
	}
	return 0
}

// parsePreReleasePart 解析预发布部分，如 "alpha.2" → ("alpha", 2)
func parsePreReleasePart(pre string) (string, int) {
	parts := strings.SplitN(pre, ".", 2)
	name := parts[0]
	num := 0
	if len(parts) > 1 {
		n, err := strconv.Atoi(parts[1])
		if err == nil {
			num = n
		}
	}
	return name, num
}

// IsNewer 判断 newer 是否比 current 新
func IsNewer(current, newer string) bool {
	return CompareVersions(current, newer) < 0
}

// IsCompatible 判断当前版本是否满足最低版本要求
func IsCompatible(current, minRequired string) bool {
	if minRequired == "" {
		return true
	}
	return CompareVersions(current, minRequired) >= 0
}

// IsPreRelease 判断是否为预发布版本
func IsPreRelease(v string) bool {
	_, pre := parseVersionWithPreRelease(v)
	return pre != ""
}

// ValidateVersion 验证版本号格式（P2 修复：支持预发布标签）
// 支持格式: 2.4.2, 2.4.2-alpha, 2.4.2-alpha.1, 2.4.2-beta.2, 2.4.2-rc.1
func ValidateVersion(v string) error {
	v = strings.TrimPrefix(v, "v")

	// 分离预发布标签
	coreVersion := v
	if idx := strings.Index(v, "-"); idx != -1 {
		coreVersion = v[:idx]
		preRelease := v[idx+1:]
		if err := validatePreRelease(preRelease); err != nil {
			return err
		}
	}

	parts := strings.Split(coreVersion, ".")
	if len(parts) != 3 {
		return fmt.Errorf("invalid version format: %s (expected major.minor.patch[-preRelease])", v)
	}

	for i, part := range parts {
		if _, err := strconv.Atoi(strings.TrimSpace(part)); err != nil {
			return fmt.Errorf("invalid version part[%d]: %s", i, part)
		}
	}
	return nil
}

// validatePreRelease 验证预发布标签格式
func validatePreRelease(pre string) error {
	if pre == "" {
		return nil
	}
	parts := strings.SplitN(pre, ".", 2)
	validNames := map[string]bool{"alpha": true, "beta": true, "rc": true}
	if !validNames[parts[0]] {
		return fmt.Errorf("invalid pre-release name: %s (expected alpha/beta/rc)", parts[0])
	}
	if len(parts) > 1 {
		if _, err := strconv.Atoi(parts[1]); err != nil {
			return fmt.Errorf("invalid pre-release number: %s", parts[1])
		}
	}
	return nil
}

// FormatVersion 规范化版本号（去除 v 前缀）
func FormatVersion(v string) string {
	return strings.TrimPrefix(v, "v")
}

// ── 构建元数据版本（2026-12-06 自更新审计轮）────────────────────────────
//
// 部署产物的版本串形态是 "<semver>-<git>-<YYYYMMDD>-<seq>"
// （cmd/gateway/version.go#FullVersion），例如 "2.6.20-3d8fcb9f-20261205-3244"。
//
// ★ 这类后缀是**构建元数据**、不是 semver 的预发布标签：
//
//	把它当预发布标签 ⇒ "2.6.20"（正式版，pre 为空 ⇒ priority 100）
//	会被判成比 "2.6.20-3d8fcb9f-20261205-3244"（pre 非空且名字未知 ⇒ priority 0）**更新**
//	⇒ 升级面把「同一条版本线的更早构建」当成新版 ⇒ 点安装就是**降级**。
//	★ 真机读数（2026-12-06）：154 跑 build_seq 3244，
//	  maintain 发布源最新只有 2.6.20/3220 ⇒ 检索面每小时报一次「有新版」⇒ 装下去即降级。
//
// 判别形态（不靠猜）：**末段是纯数字** ⇒ 该后缀是构建序号 ⇒ 剥掉即得版本线核心。
//
//	"2.6.20-rc.1"     ⇒ 末段 "rc.1" 非纯数字 ⇒ 保留预发布语义（core = 原串）
//	"2.6.20"          ⇒ 无后缀 ⇒ core = 原串
//	"1.13.0-770"      ⇒ 末段纯数字 ⇒ core = "1.13.0"、seq = 770
//	"247-gaa92c0a0"   ⇒ 末段非纯数字 ⇒ core = 原串（git-describe 兜底形态）
func splitBuildTag(v string) (core string, seq int) {
	core = strings.TrimSpace(strings.TrimPrefix(v, "v"))
	if core == "" {
		return "", 0
	}
	parts := strings.Split(core, "-")
	if len(parts) < 2 {
		return core, 0
	}
	last := parts[len(parts)-1]
	if last == "" {
		return core, 0
	}
	for _, r := range last {
		if r < '0' || r > '9' {
			return core, 0
		}
	}
	n, err := strconv.Atoi(last)
	if err != nil {
		return core, 0
	}
	return parts[0], n
}

// VersionCore 返回版本串的**版本线核心**（剥掉构建元数据后缀）。
//
//	"2.6.20-3d8fcb9f-20261205-3244" ⇒ "2.6.20"
//	"2.6.20-rc.1"                   ⇒ "2.6.20-rc.1"（预发布语义保留）
func VersionCore(v string) string {
	core, _ := splitBuildTag(v)
	return core
}

// ExtractBuildSeq 从版本串的构建元数据里取发布序号（取不到 ⇒ 0）。
//
//	"2.6.20-3d8fcb9f-20261205-3244" ⇒ 3244
//	"2.6.20"                        ⇒ 0
func ExtractBuildSeq(v string) int {
	_, seq := splitBuildTag(v)
	return seq
}

// CompareRelease 比较「本机」与「远端候选发布」的新旧关系。
//
// 返回: -1（本机更旧 ⇒ 候选是更新）、0（无法区分/同一条）、1（本机更新 ⇒ 候选是降级）。
//
// ★ 判定尺子（两段，顺序不可换）：
//
//	① **版本线优先**：版本线核心（semver）不同 ⇒ 由 semver 决定。
//	   ⇒ 候选的版本线比本机旧 ⇒ 永远是「降级」，无论 build_seq 多大。
//	② **同一条版本线 ⇒ 比 build_seq**：发布序号在同一条版本线内单调 ⇒ 大的更新。
//	   两侧 seq 缺失（0）⇒ 判 0（无法区分），不猜。
//
// ★ 为什么不用纯 semver：见本文件上方「构建元数据版本」的真机读数。
// ★ 为什么**不**直接用 build_seq 单独比较：build_seq 是**机器级**计数器
//
//	（scripts/bump-version.sh 头注：211 的 docker 蓝绿路径在目标机上自增、
//	245/154 在部署机上自增 ⇒ 两套计数器互不可见、跨环境序号不可比）
//	⇒ 只在**同一条版本线内**用它做 tie-break，跨版本线一律以 semver 为准。
func CompareRelease(currentVersion string, currentSeq int, relVersion string, relSeq int) int {
	if c := CompareVersions(VersionCore(currentVersion), VersionCore(relVersion)); c != 0 {
		return c
	}
	if currentSeq > 0 && relSeq > 0 {
		switch {
		case currentSeq < relSeq:
			return -1
		case currentSeq > relSeq:
			return 1
		}
	}
	return 0
}

// IsReleaseNewer 判断远端候选 rel 是否真的比本机新（= 可以作为升级目标）。
func IsReleaseNewer(currentVersion string, currentSeq int, relVersion string, relSeq int) bool {
	return CompareRelease(currentVersion, currentSeq, relVersion, relSeq) < 0
}
