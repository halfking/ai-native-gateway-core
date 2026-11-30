// Package frontendrequestguard 实现「前端请求必须有超时上限」判据的扫描与判定核心。
//
// ★★ **这道门补的是哪块缺口（★ 2026-12-01 12h 审计轮 F1 ★）★★
//
//	★ 现象：★ `web/src/api/_core.ts` 的 `req()` **不装任何请求超时**——
//	  它只把调用方给的 `options.signal` 透传给 `fetch`，★ 而绝大多数调用点
//	  **不传 signal** ⇒ ⇒ **一个停滞的连接（半开 TCP / 代理收下不答）会让
//	  fetch 永不 settle** ★
//
//	★ 后果一（★ 并发槽泄漏 ⇒ 前端 API 层彻底卡死 ★）：
//	  `req()` 的并发槽是 `await acquireSlot()` 借的，归还在 `finally` 里的
//	  `releaseSlot()` ⇒ ★ **fetch 永不 settle ⇒ finally 永不执行 ⇒ 槽永不归还** ★
//	  ⇒ ★ `MAX_SAME_ORIGIN_CONCURRENCY = 4` ⇒ ★★ **4 个停滞请求即令整个前端
//	    的 API 层永久卡死**（后续请求全排在 `waiters` 里永不释放）★★
//
//	★ 后果二（★ 模块级缓存的「有界」承诺失效 ★）：
//	  `web/src/composables/useTurnTitleSummary.ts` 的模块级 `pending` Map
//	  靠 `.finally(() => pending.delete(sessionId))` 清理 ⇒ ★ 永不 settle ⇒
//	  ★ 条目永不删除 ⇒ ★ **L209 豁免账本写下的「上界＝并发请求数」不成立** ★
//
// ★★ **为什么门在 Go 侧（★ 而不是只写 TS 侧 vitest）★★：
//
//	★ 本仓远端是 codeup ⇒ ★ 唯一在跑的载体 `.workflow/main-verify.yml` 里
//	  **没有 node** ⇒ ⇒ TS 侧 vitest 门在 CI 上**一次都没跑过** ⇒ ⇒
//	  「门是绿的」在 CI 上是**空转**（★ 同 L202/L206 轮纪律 ★）。
//	★ ⇒ 本包登记进 `GUARD_PACKAGES`（★ 快门族 ★）⇒ ⇒ 每次 push 真跑它 ★
//
// ★★ **★ 负控是本门的牙齿 ★★：★
//
//	★ 若判据恒绿（★ 例如扫描面写错、★ 正则失配 ★）⇒ ⇒ 门形同虚设
//	  ⇒ ⇒ **比没有门更坏**（★ 它会给出「已覆盖」的假信号 ★）。
//	★ ⇒ 本包用**变异夹具**证明：★ 把截止装置摘掉 ⇒ 红；★ 还原 ⇒ 绿。
package frontendrequestguard

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/kaixuan/llm-gateway-go/internal/tssource"
)

const (
	// CoreTSRelPath 是被扫描的源文件（★ 桌面端 API 核心 ★）。
	CoreTSRelPath = "web/src/api/_core.ts"

	// ReqFuncHeader 是 `req` 的函数头特征（★ 用它定位函数体 ★）。
	ReqFuncHeader = "export async function req<T>("

	// ThrottledFetchFuncHeader 是 `throttledFetch` 的函数头特征。
	ThrottledFetchFuncHeader = "export function throttledFetch("

	// DefaultTimeoutConst 是「默认请求超时」常量的名字。
	DefaultTimeoutConst = "DEFAULT_REQUEST_TIMEOUT_MS"

	// TimeoutMsOptionField 是 `RequestOptions` 里超时字段的名字。
	TimeoutMsOptionField = "timeoutMs"
)

// 受检的两个函数必须同时具备的三件事（★ 缺一件即违规 ★）：
//
//	① `withRequestDeadline(` —— 装上「外部取消 ＋ 超时」的合并信号；
//	② `releaseSlot(`      —— 归还并发闸门的槽（★ 这是 F1 的直接后果面 ★）；
//	③ `.dispose()`        —— 清掉超时定时器 ＋ 摘掉挂在外部信号上的监听器
//	                          （★ 不清 ⇒ 每个请求留一个悬挂定时器 ★）。
var requiredTokens = []string{
	"withRequestDeadline(",
	"releaseSlot(",
	".dispose()",
}

// defaultTimeoutRE 匹配默认超时常量的声明（★ 取其数值 ★）。
var defaultTimeoutRE = regexp.MustCompile(
	`(?m)^\s*(?:export\s+)?const\s+` + DefaultTimeoutConst + `\s*=\s*([0-9_]+)`)

// timeoutMsOptionRE 匹配 `RequestOptions` 的超时字段声明。
var timeoutMsOptionRE = regexp.MustCompile(`(?m)^\s*timeoutMs\??\s*:`)

// Violation 是一条违规记录。
type Violation struct {
	// Target 是违规所在的位置（★ 函数名或文件级条目名 ★）。
	Target string
	// Reason 是人类可读的归因。
	Reason string
}

// String 渲染一条违规。
func (v Violation) String() string {
	return fmt.Sprintf("%s：%s", v.Target, v.Reason)
}

// ScanCoreTS 扫描一份 `_core.ts` 源码，返回全部违规。
//
// ★ 口径说明（★ 为什么用「行块」而不是括号配平 ★）：
//
//	★ 括号配平会被**字符串/模板字面量里的花括号**破坏（★ 本文件就有
//	  `${...}` 模板串 ★）⇒ ⇒ 改用「函数头行 → 下一个顶格 `}`」的行块切分
//	  ⇒ ★ 该文件里所有顶层函数都是**顶格起、顶格 `}` 收**（★ TS 仓库通例 ★）
//	  ⇒ ★ 口径确定、与字面量无关 ★
func ScanCoreTS(src string) []Violation {
	var out []Violation

	// ★ 先剥注释再看（★ 理由见 internal/tssource 的包说明 ★）：
	//	★ 注释里出现的「看起来像调用」的文本会**假绿**（★ 代码里其实没调用 ★）。
	src = tssource.StripComments(src)

	// ① 文件级：默认超时常量必须存在且为正。
	m := defaultTimeoutRE.FindStringSubmatch(src)
	if m == nil {
		out = append(out, Violation{
			Target: "file",
			Reason: fmt.Sprintf("找不到默认超时常量 %s（★ 没有它 ⇒ 请求无上限 ★）", DefaultTimeoutConst),
		})
	} else if v := parseDurationMs(m[1]); v <= 0 {
		out = append(out, Violation{
			Target: DefaultTimeoutConst,
			Reason: fmt.Sprintf("默认超时必须为正（实得 %d ms）", v),
		})
	}

	// ② 文件级：`RequestOptions` 必须暴露逐调用点的超时覆盖字段。
	if !timeoutMsOptionRE.MatchString(src) {
		out = append(out, Violation{
			Target: "RequestOptions",
			Reason: fmt.Sprintf("必须声明逐调用点的超时覆盖字段 `%s`（★ 否则个别长请求无法豁免 ★）", TimeoutMsOptionField),
		})
	}

	// ③ 函数级：两个「走并发闸门」的函数都必须装上可清理的截止装置。
	for _, fn := range []struct {
		name   string
		header string
	}{
		{"req", ReqFuncHeader},
		{"throttledFetch", ThrottledFetchFuncHeader},
	} {
		body, ok := funcBlock(src, fn.header)
		if !ok {
			out = append(out, Violation{
				Target: fn.name,
				Reason: fmt.Sprintf("找不到函数体（特征 %q）⇒ 扫描面失配（★ 量具坏了 ★）", fn.header),
			})
			continue
		}
		for _, tok := range requiredTokens {
			if !strings.Contains(body, tok) {
				out = append(out, Violation{
					Target: fn.name,
					Reason: fmt.Sprintf("函数体内缺少 %q（★ ⇒ 请求可能永不 settle ⇒ 并发槽泄漏 ＋ 在途条目不清 ★）", tok),
				})
			}
		}
	}

	return out
}

// LoadCoreTS 从仓根读出被扫描的源文件。
func LoadCoreTS(root string) (string, error) {
	path := filepath.Join(root, CoreTSRelPath)
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("frontendrequestguard: 读 %s 失败：%w", CoreTSRelPath, err)
	}
	return string(raw), nil
}

// funcBlock 按「函数头行 → 下一个顶格 `}`」切出函数体。
func funcBlock(src, header string) (string, bool) {
	lines := strings.Split(src, "\n")
	for i, line := range lines {
		if !strings.Contains(line, header) {
			continue
		}
		var b strings.Builder
		for j := i; j < len(lines); j++ {
			b.WriteString(lines[j])
			b.WriteString("\n")
			if strings.TrimRight(lines[j], " \t") == "}" {
				return b.String(), true
			}
		}
		return b.String(), true
	}
	return "", false
}

// parseDurationMs 解析「下划线分隔的毫秒数」（★ 如 `300_000` ★）。
func parseDurationMs(s string) int64 {
	s = strings.ReplaceAll(s, "_", "")
	var v int64
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}
		v = v*10 + int64(r-'0')
	}
	return v
}
