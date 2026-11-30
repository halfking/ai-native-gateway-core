// Package frontendcontractguard 实现「前端声明的契约闭集必须与 Go 真源一致」判据。
//
// ★★ 这道门补的是哪块缺口（★ 2026-12-01 架构降熵轮立项）★★
//
//	★ 前端有一批**「把后端的枚举/类型抄成一份 TS 声明」**的地方 ⇒ ★ 抄本会漂 ★
//	★★ 实测四类漂移（★ 全部造成**用户可见故障**、★ 且类型系统抓不到 ★★）：
//	  ① **执行状态闭集漂移**（★ `web-mobile/src/api/errorPlaybook.ts` ★）：
//	     前端写 `running/success/failed/skipped`，后端 `domains/errorplaybook/playbook.go`
//	     的常量是 `succeeded/failed/skipped/awaiting_approval/no_action`
//	     ⇒ 前端多出两个后端**从不产出**的值（running/success）、
//	       漏掉三个后端**真会产出**的值 ⇒ ⇒ 真实状态**裸英文标识符上屏**。
//	  ② **字段类型漂移**（★ `pending_unknown` ★）：后端 `PendingCount()` 返回
//	     `map[string]int`（★ 按错误类型**分桶** ★），前端声明 `number`
//	     ⇒ ⇒ 模板插值对象 ⇒ 页面渲染出 **`[object Object]`**。
//	  ③ **闭集漂移**（★ `group_by` ★）：后端合法维度是
//	     `model|provider|intent|work_type|api_key`（★ 非法 ⇒ **400** ★），
//	     前端 `usage.ts` 的闭集是 `model|provider|key|application|tenant`
//	     ⇒ ⇒ 三个值后端不认 ⇒ ⇒ **用户点一下就 400**。
//	  ④ **数值型枚举当字符串**（★ `danger_level` ★）：后端 `settings.DangerLevel`
//	     是 **int**（★ 0..3 ★），前端声明 `string` ⇒ ⇒ 色调判定**恒为 muted**。
//
// ★★ **为什么要有这道门（★ 「抄本」是这类债的温床）★★
//
//	★ 类型系统**抓不到**这些：★ 值是网络来的，TS 联合只是一份**声明** ★
//	⇒ ⇒ 必须有一道**读后端源码**的门去对拍（★ 沿 `web/src/api/source-contract.test.ts`
//	  已有范式 ★）⇒ ★★ 但那道范式是 **TS 侧** ⇒ ★★ 在没有 node 的载体上零覆盖 ★★
//	⇒ ⇒ ⇒ **本门必须是 Go 侧** ⇒ ★ 登记进 `GUARD_PACKAGES` ⇒ ★ ⇒ 进 codeup 载体 ★★
//
// ★★ **判据的稳定键（★ 本仓 L206 轮「行号锚」教训的直接应用 ★★）★★
//
//	★ 判据的标识 = **检查 ID**（★ 如 `C1-execution-statuses` ★）★
//	★ **不含行号** ⇒ ★ 文件增删行不会让任何判据失效 ★
//	★ ⇒ ★ 只有「契约真的变了」才会红 ⇒ ★★ 而那正是**应该被看见**的变化 ★★
//
// ★★ **诚实边界（★ 不许把「不判」读成「对」）★★
//
//	★ ① 本门用**行级正则**提取常量与类型（★ 非 AST ★）⇒ ★ 只能覆盖
//	  「字面量数组常量」与「简单字段类型」两种形态 ⇒ ★ 复杂表达式不在视野内。
//	★ ② 本门判的是「**集合/类型是否一致**」⇒ ★ 判不了「语义是否被正确使用」
//	  （★ 例如前端把 `danger_level` 声明对了、但渲染时仍拿它当字符串比较 ★
//	  ⇒ ★★ 那类要靠前端判据与人工核对 ★★）。
//	★ ③ 本门只覆盖**已在本轮登记并修复**的契约点 ⇒ ★ 不是全仓契约的完备性证明。
package frontendcontractguard

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Repo 指向仓根（★ 判据全部按相对路径读文件 ★）。
type Repo struct {
	Root string
}

// NewRepo 返回以 root 为仓根的门实例。
func NewRepo(root string) *Repo { return &Repo{Root: root} }

// Violation 是一条判据失败记录（★ 稳定键 = 检查 ID ★）。
type Violation struct {
	// CheckID 是判据的稳定标识（★ 不含行号 ★）。
	CheckID string
	// FrontendFile 是前端侧文件（★ 相对仓根 ★）。
	FrontendFile string
	// Detail 说明差在哪（★ 人可读 ★）。
	Detail string
}

func (v Violation) String() string {
	return fmt.Sprintf("%s: %s —— %s", v.CheckID, v.FrontendFile, v.Detail)
}

// CheckID 取值（★ 稳定键 ★）。
const (
	CheckExecutionStatuses  = "C1-execution-statuses"
	CheckPendingUnknownType = "C2-pending-unknown-type"
	CheckCostTrendGroupBys  = "C3-cost-trend-group-bys"
	CheckDangerLevelType    = "C4-danger-level-type"
	CheckKeyWriteMethod     = "C5-key-write-method"
)

// 判据涉及的文件（★ 相对仓根 ★）。
const (
	FileMobileErrorPlaybook = "web-mobile/src/api/errorPlaybook.ts"
	FileMobileUsageEnhanced = "web-mobile/src/api/usageEnhanced.ts"
	FileMobileModules       = "web-mobile/src/api/modules.ts"
	FileMobileKeys          = "web-mobile/src/api/keys.ts"
	FileDesktopKeys         = "web/src/api/keys.ts"
	FileGoErrorPlaybook     = "domains/errorplaybook/playbook.go"
	FileGoErrorEngine       = "domains/errorplaybook/engine.go"
	FileGoUsageEnhanced     = "admin/usage_enhanced.go"
	FileGoSettingsSpec      = "settings/spec.go"
)

var (
	// tsArrayConstRE 匹配 TS 的字面量数组常量（★ 支持跨行 ★）。
	tsArrayConstRE = regexp.MustCompile(`(?s)export\s+const\s+([A-Za-z_$][\w$]*)\s*=\s*\[(.*?)\]\s*as\s+const`)
	// tsQuotedRE 提取单引号/双引号字符串字面量。
	tsQuotedRE = regexp.MustCompile(`'([^']*)'|"([^"]*)"`)
	// tsFieldTypeRE 匹配 TS 接口字段的���型（★ 取到行尾 ★）。
	tsFieldTypeRE = regexp.MustCompile(`(?m)^\s*([A-Za-z_$][\w$]*)\??:\s*([^\n]+)$`)
	// goConstStringRE 匹配 Go 的字符串常量声明（★ `Name = "value" ★）。
	goConstStringRE = regexp.MustCompile(`(?m)^\s*([A-Za-z_]\w*)\s*=\s*"([^"]*)"`)
	// goMapKeyRE 匹配 Go map 字面量里的字符串键（★ `"key": {` 形态 ★）。
	goMapKeyRE = regexp.MustCompile(`"([A-Za-z_]\w*)"\s*:\s*\{`)
	// goFuncReturnRE 匹配 Go 方法的返回类型。
	goFuncReturnRE = regexp.MustCompile(`func\s+\(\s*\w+\s+\*?\w+\s*\)\s+([A-Za-z_]\w*)\s*\(\s*\)\s*([^\s{]+)`)
	// goTypeIntRE 匹配 Go 的 int 型声明。
	goTypeIntRE = regexp.MustCompile(`(?m)^\s*type\s+([A-Za-z_]\w*)\s+int\b`)
	// tsReqCallRE 匹配 TS 里 `req<T>('METHOD',` 形态的调用点。
	tsReqCallRE = regexp.MustCompile(`req<[^>]*>\(\s*'([A-Z]+)'`)
)

// ── 提取工具 ────────────────────────────────────────────────────────────────

func (r *Repo) read(rel string) (string, error) {
	b, err := os.ReadFile(filepath.Join(r.Root, rel))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// tsStringArray 提取 TS 字面量数组常量的全部字符串成员。
func tsStringArray(src, name string) ([]string, bool) {
	for _, m := range tsArrayConstRE.FindAllStringSubmatch(src, -1) {
		if m[1] != name {
			continue
		}
		var out []string
		for _, q := range tsQuotedRE.FindAllStringSubmatch(m[2], -1) {
			if q[1] != "" {
				out = append(out, q[1])
			} else if q[2] != "" {
				out = append(out, q[2])
			}
		}
		return out, true
	}
	return nil, false
}

// tsFieldType 提取 TS 接口里某个字段的类型文本。
func tsFieldType(src, field string) (string, bool) {
	for _, m := range tsFieldTypeRE.FindAllStringSubmatch(src, -1) {
		if m[1] == field {
			return strings.TrimSpace(m[2]), true
		}
	}
	return "", false
}

// goConstStrings 提取 Go 里名字以 prefix 开头、值为字符串的常量。
func goConstStrings(src, prefix string) []string {
	var out []string
	for _, m := range goConstStringRE.FindAllStringSubmatch(src, -1) {
		if strings.HasPrefix(m[1], prefix) {
			out = append(out, m[2])
		}
	}
	return out
}

// goFuncBody 取 Go 里某个具名函数的函数体文本（★ 按下一个顶层 `func ` 截断 ★）。
func goFuncBody(src, funcName string) string {
	idx := strings.Index(src, "func "+funcName+"(")
	if idx < 0 {
		return ""
	}
	rest := src[idx:]
	if next := strings.Index(rest[1:], "\nfunc "); next >= 0 {
		return rest[:next+1]
	}
	return rest
}

// goMethodReturnType 取 Go 方法的返回类型文本。
func goMethodReturnType(src, method string) (string, bool) {
	for _, m := range goFuncReturnRE.FindAllStringSubmatch(src, -1) {
		if m[1] == method {
			return m[2], true
		}
	}
	return "", false
}

// setEqual 双向比较两个字符串集合（★ 顺序无关 ★）。
func setEqual(a, b []string) (missing, extra []string) {
	ma := map[string]bool{}
	for _, v := range a {
		ma[v] = true
	}
	mb := map[string]bool{}
	for _, v := range b {
		mb[v] = true
	}
	for _, v := range a {
		if !mb[v] {
			missing = append(missing, v)
		}
	}
	for _, v := range b {
		if !ma[v] {
			extra = append(extra, v)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	return missing, extra
}

func joinList(v []string) string {
	if len(v) == 0 {
		return "（空）"
	}
	return strings.Join(v, ", ")
}

// ── 判据 ────────────────────────────────────────────────────────────────────

// Check 跑全部判据，返回全部违规（★ 空切片 ⇒ 全绿 ★）。
func (r *Repo) Check() ([]Violation, error) {
	var out []Violation
	for _, fn := range []func() ([]Violation, error){
		r.checkExecutionStatuses,
		r.checkPendingUnknownType,
		r.checkCostTrendGroupBys,
		r.checkDangerLevelType,
		r.checkKeyWriteMethod,
	} {
		vs, err := fn()
		if err != nil {
			return nil, err
		}
		out = append(out, vs...)
	}
	return out, nil
}

// C1：执行状态闭集（★ 前端常量 vs Go 常量 ★）。
func (r *Repo) checkExecutionStatuses() ([]Violation, error) {
	fe, err := r.read(FileMobileErrorPlaybook)
	if err != nil {
		return nil, err
	}
	goSrc, err := r.read(FileGoErrorPlaybook)
	if err != nil {
		return nil, err
	}
	front, ok := tsStringArray(fe, "EXECUTION_STATUSES")
	if !ok {
		return []Violation{{CheckExecutionStatuses, FileMobileErrorPlaybook, "找不到 EXECUTION_STATUSES 字面量数组常量"}}, nil
	}
	back := goConstStrings(goSrc, "Status")
	if len(back) == 0 {
		return []Violation{{CheckExecutionStatuses, FileGoErrorPlaybook, "提取不到 Status* 字符串常量"}}, nil
	}
	missing, extra := setEqual(front, back)
	if len(missing) == 0 && len(extra) == 0 {
		return nil, nil
	}
	return []Violation{{CheckExecutionStatuses, FileMobileErrorPlaybook,
		fmt.Sprintf("前端集合与 Go 常量集不一致：前端多出 %s（★ 后端从不产出 ★）；前端缺少 %s（后端常量集：%s）",
			joinList(missing), joinList(extra), joinList(back))}}, nil
}

// C2：pending_unknown 字段类型（★ 前端声明 vs Go 返回类型 ★）。
func (r *Repo) checkPendingUnknownType() ([]Violation, error) {
	fe, err := r.read(FileMobileErrorPlaybook)
	if err != nil {
		return nil, err
	}
	goSrc, err := r.read(FileGoErrorEngine)
	if err != nil {
		return nil, err
	}
	declared, ok := tsFieldType(fe, "pending_unknown")
	if !ok {
		return []Violation{{CheckPendingUnknownType, FileMobileErrorPlaybook, "找不到 pending_unknown 字段声明"}}, nil
	}
	ret, ok := goMethodReturnType(goSrc, "PendingCount")
	if !ok {
		return []Violation{{CheckPendingUnknownType, FileGoErrorEngine, "提取不到 PendingCount 的返回类型"}}, nil
	}
	if declared == "Record<string, number>" && ret == "map[string]int" {
		return nil, nil
	}
	return []Violation{{CheckPendingUnknownType, FileMobileErrorPlaybook,
		fmt.Sprintf("前端声明 %q 与后端返回类型 %q 不一致（★ 后端是按错误类型分桶的对象，★ 前端当数字用会把对象插值成 [object Object] ★）",
			declared, ret)}}, nil
}

// C3：group_by 闭集（★ 前端常量 vs planCostTrend 的两张表 ★）。
func (r *Repo) checkCostTrendGroupBys() ([]Violation, error) {
	fe, err := r.read(FileMobileUsageEnhanced)
	if err != nil {
		return nil, err
	}
	goSrc, err := r.read(FileGoUsageEnhanced)
	if err != nil {
		return nil, err
	}
	front, ok := tsStringArray(fe, "COST_TREND_GROUP_BYS")
	if !ok {
		return []Violation{{CheckCostTrendGroupBys, FileMobileUsageEnhanced, "找不到 COST_TREND_GROUP_BYS 字面量数组常量"}}, nil
	}
	body := goFuncBody(goSrc, "planCostTrend")
	if body == "" {
		return []Violation{{CheckCostTrendGroupBys, FileGoUsageEnhanced, "找不到 planCostTrend 函数体"}}, nil
	}
	var back []string
	for _, m := range goMapKeyRE.FindAllStringSubmatch(body, -1) {
		back = append(back, m[1])
	}
	if len(back) == 0 {
		return []Violation{{CheckCostTrendGroupBys, FileGoUsageEnhanced, "planCostTrend 里提取不到维度表键"}}, nil
	}
	missing, extra := setEqual(front, back)
	if len(missing) == 0 && len(extra) == 0 {
		return nil, nil
	}
	return []Violation{{CheckCostTrendGroupBys, FileMobileUsageEnhanced,
		fmt.Sprintf("前端集合与后端维度表不一致：前端多出 %s（★ 后端非法值 ⇒ 400 ★）；前端缺少 %s（后端维度表：%s）",
			joinList(missing), joinList(extra), joinList(back))}}, nil
}

// C4：danger_level 的类型（★ 前端声明 vs Go 的 DangerLevel ★）。
func (r *Repo) checkDangerLevelType() ([]Violation, error) {
	fe, err := r.read(FileMobileModules)
	if err != nil {
		return nil, err
	}
	goSrc, err := r.read(FileGoSettingsSpec)
	if err != nil {
		return nil, err
	}
	declared, ok := tsFieldType(fe, "danger_level")
	if !ok {
		return []Violation{{CheckDangerLevelType, FileMobileModules, "找不到 danger_level 字段声明"}}, nil
	}
	isInt := false
	for _, m := range goTypeIntRE.FindAllStringSubmatch(goSrc, -1) {
		if m[1] == "DangerLevel" {
			isInt = true
		}
	}
	if !isInt {
		return []Violation{{CheckDangerLevelType, FileGoSettingsSpec, "提取不到 type DangerLevel int"}}, nil
	}
	if declared == "number" {
		return nil, nil
	}
	return []Violation{{CheckDangerLevelType, FileMobileModules,
		fmt.Sprintf("前端声明 %q，但后端 settings.DangerLevel 是 int（★ 声明成 string ⇒ 色调判定恒为 muted ★）", declared)}}, nil
}

// C5：密钥启停的写方法（★ 双前端一致 + 与同族 PATCH 约定一致 ★）。
func (r *Repo) checkKeyWriteMethod() ([]Violation, error) {
	var out []Violation
	for _, rel := range []string{FileMobileKeys, FileDesktopKeys} {
		src, err := r.read(rel)
		if err != nil {
			return nil, err
		}
		for _, action := range []string{"disable", "enable"} {
			method, ok := tsReqMethodForPath(src, action)
			if !ok {
				out = append(out, Violation{CheckKeyWriteMethod, rel, fmt.Sprintf("提取不到 %s 调用的 HTTP 方法", action)})
				continue
			}
			if method != "PATCH" {
				out = append(out, Violation{CheckKeyWriteMethod, rel,
					fmt.Sprintf("%s 用的是 %s，同族写端点约定是 PATCH（★ 双前端必须一致 ★）", action, method)})
			}
		}
	}
	return out, nil
}

// tsReqMethodForPath 取调用某个子路径（如 `/disable`）的 HTTP 方法。
//
// ★ 实现口径：★ 逐个 `req<...>('METHOD',` 调用点，★ 看它后面的尾串里有没有
//
//	「/动作名」⇒ ★ 为什么不用一条大正则串起来：★ 路径是**模板字符串**
//	（★ 含反引号与 `${...}` ★）⇒ ★ 单条正则的字符类处理极易失配（★ 本门第一版就栽在这 ★）
//	⇒ ⇒ 退到「定位调用点 ＋ 扫尾串」⇒ ⇒ **不依赖路径的具体写法** ★。
//
// ★ 动作名带前导斜杠：★ 否则 `disable` 会命中 `enable`（★ 前者含后者 ★）。
func tsReqMethodForPath(src, action string) (string, bool) {
	idxs := tsReqCallRE.FindAllStringSubmatchIndex(src, -1)
	for i, m := range idxs {
		// ★ 段边界＝「本次调用起点 → 下一次调用起点」⇒ ★ 路径只取本次调用的那段
		//   ⇒ ★ 否则「GET /api/keys」的尾段会**吞掉**后面的 `/disable` 调用点 ★。
		end := len(src)
		if i+1 < len(idxs) {
			end = idxs[i+1][0]
		}
		segment := src[m[0]:end]
		if strings.Contains(segment, "/"+action) {
			return src[m[2]:m[3]], true
		}
	}
	return "", false
}
