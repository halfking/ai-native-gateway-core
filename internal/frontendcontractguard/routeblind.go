package frontendcontractguard

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
)

// ★★★★ **★ C14：★ 路由索引的「★ 盲区 ★」★★
//
// ★★★ **★ 这道门守的是哪一个洞（★ 本轮的核心 ★）★★★：
//
//	★ 路由索引（★ `buildGoRouteIndex` ★）是 **C11 归属核对**的输入 ★
//	★ ⇒ ★ **索引里没有的路由 ⇒ ★ 归属核对不到它** ⇒ ★ **它的响应形状从来没被核对过** ★
//	★ ⇒ ⇒ ★ 这就是「★ 假绿 ★」：★ 门绿着、★ 而那条端点**根本没人看过** ★
//
// ★★★★ **★ 实测（★ L292 轮、★ 逐条实测 ★）★★★：
//
//	★ 全仓 **1064** 个路由注册调用点 ⇒ ★ 其中 **115 个**解析不出 handler ★
//	★ ⇒ ★ **21 个文件**、★ **115 条**注册对 C11 **完全不可见** ★
//	★ ⇒ ★ 其中 **5 条是前端真实在调的 `/api/admin/dispatch/*`** ★
//	★   （★ `web/src/api/dispatch.ts` ★／★ `web-mobile/src/api/dispatchWaterfall.ts` ★）★★
//	★ ⇒ ⇒ ★ 那些端点的响应契约**从来没被核对过** ⇒ ★ **假绿** ★★
const CheckRouteIndexBlindSpots = "C14-route-index-blind-spots"

// FileRouteBlindBaseline 是「★ 路由索引盲区登记册 ★」的路径（★ 相对仓根 ★）。
//
// ★★★ **★ 为什么登记册**不用行号**（★ L177 纪律 ★）★★★：
//
//	★ 盲区的数量与位置会随**别的路由**增删而漂（★ 尤其 `cmd/gateway/main.go` ★）★
//	★ ⇒ ★ 用行号当键 ⇒ ★ 每动一次别的路由、★ 登记册就过期 ⇒ ★ 门常红 ⇒ ★ 门被无视 ★
//	★ ⇒ ⇒ ★ 键取「★ 路径 ＋ 形态 ★」⇒ ★ 只有**这条路由本身**变了才需要改登记册 ★★
const FileRouteBlindBaseline = "internal/frontendcontractguard/routeblind_baseline.tsv"

// routeBlindKey 是盲区登记册的**稳定键**（★ 路径 ＋ 形态 ★）。
type routeBlindKey struct {
	// Path 是注册路径（★ 常量已解析 ★）。
	Path string
	// Shape 是 handler 表达式的形态类别。
	Shape string
}

// blindCounts 把盲区清单压成「★ 键 ⇒ 条数 ★」的映射。
func blindCounts(blind []routeBlind) map[routeBlindKey]int {
	out := map[routeBlindKey]int{}
	for _, b := range blind {
		out[routeBlindKey{Path: b.Path, Shape: b.Shape}]++
	}
	return out
}

// formatBlindCounts 把「★ 键 ⇒ 条数 ★」渲染成登记册文本（★ 稳定排序 ★）。
func formatBlindCounts(counts map[routeBlindKey]int) string {
	keys := make([]routeBlindKey, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Path != keys[j].Path {
			return keys[i].Path < keys[j].Path
		}
		return keys[i].Shape < keys[j].Shape
	})
	var b strings.Builder
	b.WriteString("# ★ 路由索引盲区登记册（★ C14 ★）★★\n")
	b.WriteString("# ★ 格式：★ path<TAB>shape<TAB>count ★（★ count ＝ 同一「路径＋形态」出现几次 ★）★★\n")
	b.WriteString("# ★ 键**不含行号**（★ L177 纪律 ★）⇒ ★ 别的路由增删**不会**让本表过期 ★★\n")
	b.WriteString("# ★ ★ 新增一条盲区 ⇒ 门红（★ 请登记它、★ 或修掉它 ★）★\n")
	b.WriteString("# ★ ★ 少了一条盲区 ⇒ 门红（★ 请更新本表 ★）★\n")
	for _, k := range keys {
		b.WriteString(k.Path + "\t" + k.Shape + "\t" + strconv.Itoa(counts[k]) + "\n")
	}
	return b.String()
}

// parseBlindBaseline 解析盲区登记册（★ 跳过注释行与空行 ★）。
func parseBlindBaseline(src string) (map[routeBlindKey]int, error) {
	out := map[routeBlindKey]int{}
	for i, line := range strings.Split(src, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		parts := strings.Split(t, "\t")
		if len(parts) != 3 {
			return nil, fmt.Errorf("盲区登记册第 %d 行格式不对（★ 期望 path<TAB>shape<TAB>count ★）：%q", i+1, t)
		}
		n, err := strconv.Atoi(parts[2])
		if err != nil {
			return nil, fmt.Errorf("盲区登记册第 %d 行的条数不是数字：%q", i+1, parts[2])
		}
		out[routeBlindKey{Path: parts[0], Shape: parts[1]}] = n
	}
	return out, nil
}

// checkRouteIndexBlindSpots 是 C14 的判据（★ 两条子判据 ★）。
//
// ★★★ **★ 两条子判据各管一件事 ★★★★：
//
//	★ **C14-1（★ 绝对判据 ★）**：★ 不得存在「★ 具名 handler 被包装器包着、★ 却没进索引 ★」的盲区 ★
//	  ⇒ ★ 这一条**不依赖基线** ⇒ ★ 它是**修法本身**的牙齿（★ 去掉修法 ⇒ 当场红 ★）★★
//	★ **C14-2（★ 逐条棘轮 ★）**：★ 盲区集合必须与登记册**逐条一致**（★ 两个方向都查 ★）★
//	  ⇒ ★ 新增盲区 ⇒ 红（★ 逼人看见 ★）★；★ 盲区被修掉 ⇒ 红（★ 逼人更新登记册 ★）★★
func (r *Repo) checkRouteIndexBlindSpots() ([]Violation, error) {
	idx, err := r.routeIdx()
	if err != nil {
		return nil, err
	}
	var out []Violation
	// ★★★ **★ C14-1：★ 「★ 应可见却不可见 ★」★★
	out = append(out, blindSpotViolations(idx, idx.blind)...)
	// ★★★ **★ C14-2：★ 盲区集合与登记册逐条一致 ★★★
	//
	// ★ ★★ **★ 登记册文件**缺席**时**为什么**跳过**这一条（★ 而不是报错 ★）★★：
	//
	//	★ 门侧有一批**迷你仓**负控（★ `gate_test.go` 的 `TestEachCheckDetectsDrift` ★）
	//	★ ⇒ ★ 它们只往临时仓里放**被测的那几个文件** ⇒ ★ **没有**本登记册 ★
	//	★ ⇒ ★ 若这里报错 ⇒ ★ **那批负控全部当红**（★ 它们的断言是「★ 恰好红那几条 ★」 ★）★★
	//	★ ⇒ ⇒ ★ 所以：**缺席 ⇒ 跳过 C14-2**（★ C14-1 仍然跑 ★）★★
	//	★ ⇒ ⇒ ★ 「登记册被删了 ⇒ 判据静默失效」这个洞 ⇒ ★ 由**另一条常驻测试**
	//	★   （★ `TestC14RealRepoBaselineMatches` ★）**当场抓住** ⇒ ★ **不会静默** ★★
	baseSrc, err := r.read(FileRouteBlindBaseline)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, err
	}
	base, err := parseBlindBaseline(baseSrc)
	if err != nil {
		return nil, err
	}
	got := blindCounts(idx.blind)
	keys := make([]routeBlindKey, 0, len(got))
	for k := range got {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Path != keys[j].Path {
			return keys[i].Path < keys[j].Path
		}
		return keys[i].Shape < keys[j].Shape
	})
	for _, k := range keys {
		want := base[k]
		if want == got[k] {
			continue
		}
		out = append(out, Violation{CheckRouteIndexBlindSpots, FileRouteBlindBaseline,
			fmt.Sprintf("盲区「%s」（%s 形态）：★ 实测 %d 条、★ 登记册 %d 条 ★"+
				"⇒ ⇒ ★ 请修掉这条盲区、★ 或更新登记册（★ %s ★）★",
				k.Path, k.Shape, got[k], want, FileRouteBlindBaseline)})
	}
	for k, want := range base {
		if _, ok := got[k]; ok {
			continue
		}
		out = append(out, Violation{CheckRouteIndexBlindSpots, FileRouteBlindBaseline,
			fmt.Sprintf("盲区「%s」（%s 形态）：★ 登记册有 %d 条、★ 实测**没有** ★"+
				"⇒ ⇒ ★ 这条盲区已被修掉 ⇒ ★ 请更新登记册（★ %s ★）★",
				k.Path, k.Shape, want, FileRouteBlindBaseline)})
	}
	return out, nil
}

// blindSpotViolations 是 C14-1 的**纯函数**实现（★ 「★ 应可见却不可见 ★」★★）。
//
// ★★★★ **★ 为什么抽成纯函数（★ 接收盲区清单 ★）★★★：
//
//	★ 若它直接读 `idx.blind` ⇒ ★ 测试**没法喂它一份构造出来的盲区** ★
//	★ ⇒ ★ 那这条判据就只能靠「★ 真实仓恰好有那条盲区 ★」来测 ⇒ ★ **测不到它自己** ★
//	★ ⇒ ⇒ ★ 抽成纯函数 ⇒ ★ 测试能**直接喂一条具名盲区** ⇒ ★ 判据**自己**也被测到 ★★
func blindSpotViolations(idx *goRouteIndex, blind []routeBlind) []Violation {
	var out []Violation
	//	★ 口径：**独立**算出「★ 这个 handler 表达式里有没有具名的实参位置裸标识符 ★」
	//	★ ⇒ ★ 再看那条路由**在不在索引里** ★
	//	★ ⇒ ★ 不在 ⇒ ★ 它**本该看得见**、★ 却没被看见 ⇒ ★ **绝对不允许** ★
	//
	//	★ ★★ **★ 为什么口径放在判据侧、★ 而不是读盲区记录里那个 `Named` 布尔值（★ L292 轮 ★）★★★：
	//
	//	★ 布尔值是**记录时**算的 ⇒ ★ 若记录那一侧被改坏 ⇒ ★ 判据就跟着一起坏 ⇒ ★ **假绿** ★
	//	★ ⇒ ⇒ ★ 判据**自己**算一遍（★ 用独立走法 `namedBareIdents` ★）⇒ ★ **互不依赖** ★
	for _, b := range blind {
		for _, n := range b.BareNames {
			if !idx.isPackageFunc(n) {
				continue
			}
			out = append(out, Violation{CheckRouteIndexBlindSpots, b.File,
				fmt.Sprintf("路径 %s（%s 形态）：★ handler 表达式里有**实参位置的裸标识符** %q、★ 且它是**仓内声明的包级函数** ★"+
					"⇒ ⇒ 这条路由**本该进索引**、★ 却没进 ⇒ ★ C11 归属核对**看不到它** ⇒ ★ 假绿 ★"+
					"⇒ ⇒ 请把 handler 改成索引能解析的形态（★ 形如 `wrapAdmin(handleX)` ★）",
					b.Path, b.Shape, n)})
		}
	}
	return out
}

// WriteBlindBaseline 把当前盲区清单渲染成登记册文本（★ 供人工更新基线 ★）。
//
// ★★★ **★ 为什么它是**导出的**（★ 而不是脚本 ★）★★★：
//
//	★ 登记册是**判据的输入** ⇒ ★ 若用另一套实现生成 ⇒ ★ 两边口径迟早分叉（★ L242 纪律 ★）★
//	★ ⇒ ⇒ ★ 生成与核对**必须走同一份实现** ⇒ ★ 这里导出渲染函数、★ 门侧用它解析 ★★
func WriteBlindBaseline(root string) (string, error) {
	idx, err := buildGoRouteIndex(root)
	if err != nil {
		return "", err
	}
	return formatBlindCounts(blindCounts(idx.blind)), nil
}
