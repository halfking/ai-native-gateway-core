// Package vitestfastguard 计算「前端 vitest 快门子集」的**可机械判定**规则。
//
// ★★ **这道包解决的是什么（★ 2026-12-01 L229 轮立项 ★）★★
//
//	★ 审计档 `docs/audit/2026-11-30-codeup-载体前端门可行性取证.md` §6.3
//	  给出了「载体前端门」的落地形态（三件套）：
//	  ① **生成**：★ 由脚本从**规则**（★ 不是人手 ★）生成清单文件 ★
//	  ② **守清单**：★ 一道门断言「该清单 == 规则当前算出的集合」★
//	  ③ **跑**：★ 载体用**独立 vitest config** 跑这个子集 ★
//
//	★ 本包就是 ① 的**规则实现** ⇒ ★ 它是「清单从哪来」的唯一事实源 ★
//	  ⇒ 清单不再由人手挑 ⇒ ⇒ 清单不会腐化 ⇒ ⇒ ② 那道门才有意义 ★
//
// ★★ **为什么用 Go 实现（★ 而不是写成 .mjs 脚本 ★）★★
//
//	★ 仓内远端是 codeup ⇒ ★ **唯一在跑的载体** `.workflow/main-verify.yml`
//	  里**没有 node** ⇒ ⇒ TS 侧脚本在 CI 上**一次都没跑过** ★
//	★ ⇒ 若规则实现在 .mjs 里 ⇒ 「清单 == 规则算出的集合」这道守清单门
//	  **在 CI 上是空转的** ⇒ ⇒ 清单照样会腐化 ★
//	★ ⇒ ⇒ **规则必须落在 Go 侧**（★ 载体有 Go ★）★
//
// ★★ **规则的口径（★ 本轮实测把 §6.2 的数字复算了一遍 ★）★★：
//
//	★ 审计档 §6.2 用**朴素文本搜索**算出「A = 333 文件 / B = 272 文件」。
//	★ 本轮复算（★ 剥掉注释再算 ★）发现：
//	  - 规则 A：**333**（★ 一致 ★）⇒ ★ 因为 `@vue/test-utils` 只出现在
//	    **import 语句**里（★ 全仓实测 316 处引用**全是 import** ★）
//	    ⇒ ★ 剥不剥注释都不影响 ★
//	  - 规则 B：**272 → 281**（★ **不一致** ★）⇒ ★ 因为朴素文本搜索把
//	    「**只在注释里**提到 document/window/navigator」的文件也算成命中
//	    ⇒ ⇒ **朴素口径误排除了 9 个文件**（★ 逐条列在门测试的负控里 ★）
//
//	★ ⇒ ⇒ **本包的口径 = 剥注释后的代码口径** ⇒ ★ 与仓内既有纪律一致
//	  （★ `internal/tssource` 的包说明：「判源码形态的门，一律先剥注释再看」★）★
//
// ★★ **一条必须说清的边界（★ 不许夸大 ★）★★：
//
//	★ 本包判的是**「这个文件有没有 import mount 型工具」**与
//	  「**这个文件有没有碰 DOM 全局**」⇒ ★ 这是**代理指标**，不是**实耗** ★
//	★ ⇒ ⇒ 「规则 A 的文件一定快」**不成立** ⇒ ★ 真值只有一条：
//	  ★ **在目标环境实测的墙钟** ★（★ 本轮在 4 核容器里实测 ★）★
//	★ ⇒ ⇒ §3.2 那个「隔离单跑要 175–200s」的重文件族，
//	  若其中有文件**不 import mount**（★ 实测有 ★）⇒ ⇒ 它**仍在规则 A 里** ★
//	  ⇒ ⇒ **墙钟必须实测、不可外推** ★
package vitestfastguard

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/kaixuan/llm-gateway-go/internal/tssource"
)

// ★★★ 本包的两个「规则」★★★

// RuleA 是规则 A：**该文件不 import `@vue/test-utils`**。
//
// ★ 语义：★ 不做 Vue 组件挂载 ⇒ ⇒ 不需要 jsdom 组件树 ⇒ ⇒ 通常是纯逻辑层 ★
// ★ 实测依据（★ 全仓 316 处 `@vue/test-utils` 引用**全是 import 语句** ★）
// ⇒ ★ 剥不剥注释都不改变结果 ⇒ ★ 规则 A 的数字稳定（★ 333 ★）★
const RuleA = "A"

// RuleB 是规则 B：**规则 A ＋ 不出现 `document` / `window` / `navigator`**。
//
// ★ 语义：★ 连 DOM 全局都不碰 ⇒ ⇒ 连 jsdom 环境都不需要 ★
// ★ ★ **本包的实现比审计档 §6.2 的朴素口径更宽 9 个文件** ★
// ⇒ ★ 原因：★ 朴素口径把「**只在注释里**提到这三个词」也算成命中 ★
// ⇒ ⇒ **那 9 个文件其实不碰 DOM** ⇒ ⇒ 朴素口径**误排除了它们** ★
const RuleB = "B"

// PackagePath 是本包（★ 规则实现 ★）的仓内路径（★ 清单头部引用它 ★）。
const PackagePath = "internal/vitestfastguard"

// ListFileName 是「快门子集 include 清单」的文件名（★ 相对**包根** ★）。
//
// ★ ★★ **为什么它必须是【本包的导出常量】（★ 而不是各处各写一份字面量 ★）★★ ★★
//
//	★ 这个文件名同时出现在**三个地方**：★
//	  ① 守清单门（★ `internal/vitestfastguard/gate_test.go` ★）——★ 它算清单在哪 ★
//	  ② 钩子名门（★ `internal/vitestfastguard/hookname_gate_test.go` ★）——★ 它断言
//	    「config 读的清单 == 门守的清单」★
//	  ③ 两份 `vitest.fast-gate.config.ts` 里（★ TS 侧 ★）——★ 快门真读它 ★
//	★ ⇒ ★ ⇒ ★ **若三处各写一份字面量 ⇒ 它们会漂 ★** ⇒ ★ ⇒ ★
//	  **⇒ 就会出现「config 读的是 A、★ 而门守的是 B」⇒ ★ 两道门都绿、★ 而快门跑的不是子集** ★
//	★ ⇒ ★ ⇒ ★ ⇒ **所以：★ 抽成本包的常量、★ Go 侧两处共用 ★** ★
//	★ ⇒ ★ ⇒ ★ ⇒ ★ **（★ TS 侧那两处由钩子名门负责盯住、★ 见 `hookname_gate_test.go` ★）** ★
const ListFileName = "vitest.fast-gate.include.txt"

// GenerateCommand 是「重新生成清单」的标准命令。
//
// ★ ★ **为什么它是常量而不是各写一份（★ 本轮实测踩出来的 ★）★★：
//
//	★ 清单头部写着这条命令（★ 给人看的出处 ★）
//	★ ⇒ ★ 若门里另写一份、★ 两者就会漂 ★
//	★ ⇒ ★ **本轮真的漂过**：★ 清单头部一度写着
//	  `go test ./scripts/ursmcheck/ -run …`（★ 门搬家前的旧路径 ★）
//	  ⇒ ★ **那条命令当时已经不存在** ⇒ ★ 「照着头部执行」的人会直接失败 ★
//	★ ⇒ ⇒ ★ **所以：头部与门【共用同一个常量】** ★
//	★ ⇒ ⇒ ★ 且门会断言「清单头部确实写着这条命令」（★ 见门测试 ★）
//	★ ⇒ ⇒ ★ ⇒ ★ **「出处失效」与「清单漂移」一样会被当场抓住** ★★
const GenerateCommand = "go test ./internal/vitestfastguard/ -run TestVitestFastGateIncludeListMatchesRule -vitest-fast-gate-update"

// vueTestUtilsMarker 是规则 A 的判据标记。
const vueTestUtilsMarker = "@vue/test-utils"

// domGlobalRe 是规则 B 的判据：**DOM 全局标识符**（★ 词边界匹配 ★）。
//
// ★ 为什么用词边界：★ `document.body` 命中、★ `documente` 不命中 ★
// ★ 为什么排除 `windowLength` 这类：★ 词边界天然排除 ★
var domGlobalRe = regexp.MustCompile(`\b(document|window|navigator)\b`)

// vueTestUtilsRe 是规则 A 的判据：**import 语句里**引用了 `@vue/test-utils`。
//
// ★ 为什么不用朴素子串：★ 子串会把「**注释里**写了 `@vue/test-utils`」也算命中 ★
// ★ ⇒ ★ 本判据要求它出现在 **import/from** 的**模块说明符位置** ★
// ★ ⇒ ★ 这才是「这个文件真的 mount 组件」的真实语义 ★
var vueTestUtilsRe = regexp.MustCompile(`(?m)^\s*import\s+[^\n]*from\s*['"]` + regexp.QuoteMeta(vueTestUtilsMarker) + `['"]`)

// caseRe 数用例数（★ `it(` / `test(` ★）。
//
// ★ 口径：★ 与审计档 §6.2 一致（★ 词边界 + 可选空白 + 左括号 ★）。
var caseRe = regexp.MustCompile(`\b(?:it|test)\s*\(`)

// File 是子集里的一个测试文件。
type File struct {
	// Path 是**相对仓根**的路径（★ 斜杠分隔 ★）。
	Path string
	// Cases 是该文件里的用例数（★ 按 `it(`/`test(` 计数 ★）。
	Cases int
}

// Result 是一次子集计算的结果。
type Result struct {
	// Rule 是本次用的规则（★ RuleA 或 RuleB ★）。
	Rule string
	// Files 是命中的文件（★ 按 Path 升序 ★）。
	Files []File
	// TotalCases 是全部命中文件的用例数之和。
	TotalCases int
	// Scanned 是扫描到的测试文件总数（★ 不分规则 ★）。
	Scanned int
}

// Compute 按规则计算子集。
//
// ★ root 是仓根；★ pkgDirs 是要扫描的**相对目录**（★ 如 `web` / `web-mobile` ★）。
// ★ 只扫 `src/` 下的 `*.test.ts` / `*.spec.ts`（★ 与两套 vite.config.ts 的
// ★ `include` 口径一致 ★）⇒ ⇒ 算出来的集合与 vitest 真正会跑的集合同源 ★
func Compute(root string, pkgDirs []string, rule string) (*Result, error) {
	res := &Result{Rule: rule}
	for _, dir := range pkgDirs {
		srcDir := filepath.Join(root, filepath.FromSlash(dir), "src")
		err := filepath.Walk(srcDir, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if info.IsDir() {
				return nil
			}
			name := info.Name()
			if !strings.HasSuffix(name, ".test.ts") && !strings.HasSuffix(name, ".spec.ts") {
				return nil
			}
			res.Scanned++
			raw, rerr := os.ReadFile(path)
			if rerr != nil {
				return rerr
			}
			src := string(raw)
			if !matchesRule(src, rule) {
				return nil
			}
			rel, rerr := filepath.Rel(root, path)
			if rerr != nil {
				return rerr
			}
			res.Files = append(res.Files, File{
				Path:  filepath.ToSlash(rel),
				Cases: len(caseRe.FindAllString(src, -1)),
			})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(res.Files, func(i, j int) bool { return res.Files[i].Path < res.Files[j].Path })
	for _, f := range res.Files {
		res.TotalCases += f.Cases
	}
	return res, nil
}

// matchesRule 判单个文件是否命中规则。
func matchesRule(src, rule string) bool {
	switch rule {
	case RuleA:
		return !importsVueTestUtils(src)
	case RuleB:
		if importsVueTestUtils(src) {
			return false
		}
		return !touchesDOMGlobals(src)
	default:
		// ★ 未知规则 ⇒ **不命中**（★ fail-closed ★）
		// ⇒ ★ 这样「规则名写错」会表现为「子集为空」⇒ ⇒ 门会红（★ 不静默放行 ★）
		return false
	}
}

// MatchesRule 是 matchesRule 的导出版（★ 供门测试做负控 ★）。
//
// ★ 口径与 Compute 内部**完全同源**（★ 同一份实现 ★）
// ⇒ ★ 负控测的就是真判据 ★
func MatchesRule(src, rule string) bool {
	return matchesRule(src, rule)
}

// importsVueTestUtils 判该文件是否 **import 了** `@vue/test-utils`。
//
// ★ 实现：★ 先剥注释（★ 沿 `internal/tssource` 的纪律 ★）★
// ⇒ ⇒ 注释里提到它**不算**命中 ★
// ⇒ ⇒ 再用 import 正则匹配**模块说明符位置** ★
func importsVueTestUtils(src string) bool {
	stripped := tssource.StripComments(src)
	return vueTestUtilsRe.MatchString(stripped)
}

// touchesDOMGlobals 判该文件是否碰 DOM 全局。
//
// ★ 实现：★ 先剥注释 ★
// ⇒ ⇒ 注释里提到 `window` **不算**命中 ★
// ★ ★ **注意：本判据不做「剥字符串字面量」★**
// ★ ⇒ ⇒ 文件里写 `expect(x).toBe('window')`（★ 字符串字面量 ★）
// ★ ⇒ ⇒ **会被判成命中**（★ 排除该文件 ★）
// ★ ⇒ ⇒ 这让规则 B **偏保守**（★ 排除得多 ⇒ 覆盖得少 ★）
// ★ ⇒ ⇒ 而「少覆盖」是**安全方向**（★ 宁可漏、不可假绿 ★）★
// ★ ⇒ ⇒ 全仓实测：★ 有 **57** 个文件命中此形态（★ 见门测试的登记 ★）
func touchesDOMGlobals(src string) bool {
	stripped := tssource.StripComments(src)
	return domGlobalRe.MatchString(stripped)
}

// RenderIncludeList 渲染 vitest include 清单文件的内容。
//
// ★ 格式：★ 每行一个**相对 `src/`** 的路径（★ 供 vitest 的 `include` 用 ★）
// ★ ★ **头部注释里写死规则与统计数字 ★**
// ★ ⇒ ★ 清单文件**自带出处** ⇒ ★ 人打开就知道它是按哪条规则算出来的 ★
// ★ ⇒ ★ ★ **但统计数字会漂**（★ 仓库一变就过期 ★）★
// ⇒ ⇒ **门必须断言「清单 == 规则当前算出的集合」**（★ 见门测试 ★）★
// ⇒ ⇒ **数字只是给人看的，门才是真判据** ★
func RenderIncludeList(res *Result) string {
	var b strings.Builder
	b.WriteString("# 前端 vitest 快门子集 include 清单（★ **由规则生成、禁止手改** ★）\n")
	b.WriteString("#\n")
	b.WriteString("# ★ 生成方式：★\n")
	b.WriteString("#   `" + GenerateCommand + "`\n")
	b.WriteString("#   （★ 规则实现在 `" + PackagePath + "`（★ Go 侧 ⇒ 载体上能跑 ★）★）\n")
	b.WriteString("#\n")
	b.WriteString("# ★ 规则口径：★ **先剥注释、再判代码**（★ 沿 `internal/tssource` 纪律 ★）\n")
	b.WriteString("#   - 规则 A：★ 不 import `@vue/test-utils`（★ 不做 Vue 组件挂载 ★）\n")
	b.WriteString("#   - 规则 B：★ 规则 A ＋ 不碰 `document`/`window`/`navigator`\n")
	b.WriteString("#\n")
	b.WriteString("# ★ 扫描面：★ `web/src` ＋ `web-mobile/src` 下的 `*.test.ts` / `*.spec.ts`\n")
	b.WriteString("#   （★ 与两套 vite.config.ts 的 `include` 口径同源 ★）\n")
	b.WriteString("#\n")
	b.WriteString("# ★ 路径口径：★ **相对本包根目录**（★ `src/...` ★）\n")
	b.WriteString("#   ⇒ ★ 与 vitest 的 `include` 同基准（★ vitest 以 config 所在目录为 root ★）★\n")
	b.WriteString("#\n")
	b.WriteString("# ★ 本清单**只是产物**；★ 真判据是门\n")
	b.WriteString("#   `internal/vitestfastguard/gate_test.go`\n")
	b.WriteString("#   ⇒ ★ 清单与规则算出的集合不一致 ⇒ **门红** ★\n")
	b.WriteString("#\n")
	b.WriteString(fmt.Sprintf("# ★ 规则 %s ｜ 命中 %d 文件 ｜ 用例 %d ｜ 扫描 %d 文件\n",
		res.Rule, len(res.Files), res.TotalCases, res.Scanned))
	b.WriteString("# ★ ★ **数字会漂**（★ 仓库一变就过期 ★）⇒ ★ **别拿它当事实源** ★\n")
	b.WriteString("# ★ ★ 事实源 = 规则当前算出的集合 ★（★ 由门断言 ★）★\n")
	for _, f := range res.Files {
		// ★ 清单里写**相对包根的路径**（★ `src/...` ★）
		// ⇒ ★ 与 vitest 的 `include` 同基准 ★
		b.WriteString(stripPkg(f.Path) + "\n")
	}
	return b.String()
}

// stripPkg 把 `web/src/a/b.test.ts` 变成 `src/a/b.test.ts`（★ 相对包根 ★）。
func stripPkg(p string) string {
	idx := strings.Index(p, "/src/")
	if idx < 0 {
		return p
	}
	return p[idx+1:]
}
