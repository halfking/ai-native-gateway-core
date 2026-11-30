// Package frontendinflightguard 实现「前端在途请求必须有代次守卫」判据的扫描与判定核心。
//
// ★★ **这道门补的是哪块缺口（★ 2026-12-01 12h 审计轮 F2 ★）★★
//
//	★ 形态：★ 前端有一批**模块级**的「在途请求表」（★ `Map<key, Promise>` ★）。
//	  ★ 它们的**上界**依赖一个前提：★ **每个在途 promise 必定 settle** ★
//	  （★ settle ⇒ `.finally` 把条目删掉 ⇒ 条目数上界＝并发请求数 ★）。
//
//	★ 缺陷形态（★ F2 的具体实例 ★）：★
//	  `web/src/composables/useTurnTitleSummary.ts` 的 `pending` 表在 2026-12-01
//	  之前存的是**裸 promise** ⇒ ★ 两个洞 ★：
//	  ① **写回复活**：★ `clearTurnTitleSummaryCache(sessionId)` 删了缓存项，
//	    但在途请求落地时仍会 `cache.set(...)` ⇒ **被清掉的数据复活** ★；
//	  ② **误删新一代条目**：★ `.finally(() => pending.delete(sessionId))`
//	    **不区分请求代次** ⇒ 旧请求的 finally 会把**新请求**的条目一起删掉
//	    ⇒ **在途去重语义被破坏** ★
//
//	★ 兄弟文件 `web/src/composables/useCredentialLabels.ts` 对①有守卫
//	  （★ `if (tenantCaches.get(tenantId) !== cache) return` ★）——★ F2 就是
//	  「同一个治理轮里，两个姊妹文件的同族缺陷只修了一个」 ★
//
// ★★ **为什么门在 Go 侧（★ 而不是只写 TS 侧 vitest）★★：
//
//	★ 本仓远端是 codeup ⇒ ★ 唯一在跑的载体 `.workflow/main-verify.yml` 里
//	  **没有 node** ⇒ ⇒ TS 侧 vitest 门在 CI 上**一次都没跑过** ⇒ ⇒
//	  「门是绿的」在 CI 上是**空转**（★ 同 L202/L206 轮纪律 ★）。
//	★ ⇒ 本包登记进 `GUARD_PACKAGES`（★ 快门族 ★）⇒ ⇒ 每次 push 真跑它 ★
package frontendinflightguard

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/kaixuan/llm-gateway-go/internal/tssource"
)

const (
	// TurnTitleSummaryRelPath 是被扫描的源文件（★ 被 F2 点名的那个 ★）。
	TurnTitleSummaryRelPath = "web/src/composables/useTurnTitleSummary.ts"

	// WriteBackMarker 是「写回缓存」的锚点（★ 在途请求落地处 ★）。
	WriteBackMarker = "cache.set("

	// InflightDeleteMarker 是「删除在途条目」的锚点（★ `.finally` 里 ★）。
	InflightDeleteMarker = "pending.delete("
)

// tokenNotEqRE 匹配「代次令牌**不相等**⇒ 丢弃」的守卫形态。
//
// ★ 形态：★ `<表>.get(<键>)?.token !== <变量>` ★
// ⇒ ★ 只要写回点**之前**出现过它 ⇒ ★ 旧请求的写回被丢弃 ⇒ **清除是权威的** ★
var tokenNotEqRE = regexp.MustCompile(`\.token\s*!==\s*[A-Za-z_$][\w$]*`)

// tokenEqRE 匹配「代次令牌**相等**⇒ 才删」的守卫形态。
//
// ★ 形态：★ `<表>.get(<键>)?.token === <变量>` ★
// ⇒ ★ 只要删除点**之前**出现过它 ⇒ ★ 旧请求不得误删新请求的条目 ★
var tokenEqRE = regexp.MustCompile(`\.token\s*===\s*[A-Za-z_$][\w$]*`)

// Violation 是一条违规记录。
type Violation struct {
	// Target 是违规所在的位置。
	Target string
	// Reason 是人类可读的归因。
	Reason string
}

// String 渲染一条违规。
func (v Violation) String() string {
	return fmt.Sprintf("%s：%s", v.Target, v.Reason)
}

// ScanTurnTitleSummary 扫描一份 `useTurnTitleSummary.ts` 源码，返回全部违规。
func ScanTurnTitleSummary(src string) []Violation {
	var out []Violation

	// ★ ★★ **先剥注释再看（★ 2026-12-01 首跑假红的直接修法 ★）★★：
	//	★ 本仓前端源码的注释密度极高（★ 大量 `★` 开头的说明段 ★）⇒ ★★ 注释里
	//	  出现的锚点字符串会骗过「按文本找锚点」的判据 ★★
	//	★ 真实踩坑：★ `useTurnTitleSummary.ts` 的**注释里**就有一句
	//	  「落地时仍会 `cache.set(sessionId, map)`」⇒ ★ 而它在**真正的代码之前**
	//	  ⇒ ★ 「`cache.set(` 的第一次出现」落在注释里 ⇒ ★ **假红** ★
	//	★ 反向风险同样真实：★ 注释里写了「该调用应写成 `withRequestDeadline(`」
	//	  而代码里没写 ⇒ ★ 「按文本找调用」**假绿** ⇒ ★ 门形同虚设 ★
	//	★ ⇒ ⇒ 所以一律先剥注释 ★
	src = tssource.StripComments(src)

	writeIdx := strings.Index(src, WriteBackMarker)
	if writeIdx < 0 {
		out = append(out, Violation{
			Target: "write-back",
			Reason: fmt.Sprintf("找不到写回锚点 %q（★ 扫描面失配 ⇒ 门恒绿 ★）", WriteBackMarker),
		})
	} else if !tokenNotEqRE.MatchString(src[:writeIdx]) {
		out = append(out, Violation{
			Target: "write-back",
			Reason: "★ 写回缓存前**没有代次令牌比对** ⇒ ★ 清除后在途请求仍会把旧数据写回 ⇒ **被清的数据复活** ★",
		})
	}

	delIdx := strings.Index(src, InflightDeleteMarker)
	if delIdx < 0 {
		out = append(out, Violation{
			Target: "inflight-delete",
			Reason: fmt.Sprintf("找不到在途删除锚点 %q（★ 扫描面失配 ⇒ 门恒绿 ★）", InflightDeleteMarker),
		})
	} else if !tokenEqRE.MatchString(src[:delIdx]) {
		out = append(out, Violation{
			Target: "inflight-delete",
			Reason: "★ 删除在途条目前**没有代次令牌比对** ⇒ ★ 旧请求的 finally 会误删新请求的条目 ⇒ **在途去重语义被破坏** ★",
		})
	}

	return out
}

// LoadTurnTitleSummary 从仓根读出被扫描的源文件。
func LoadTurnTitleSummary(root string) (string, error) {
	path := filepath.Join(root, TurnTitleSummaryRelPath)
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("frontendinflightguard: 读 %s 失败：%w", TurnTitleSummaryRelPath, err)
	}
	return string(raw), nil
}
