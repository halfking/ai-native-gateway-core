package frontendcontractguard

// contract_universe_test.go —— ★ 「来源宇宙」口径的锚点与负控（★ L257 轮 ★）。
//
// ★★★ **★ 这轮改的是什么（★ 一句话 ★）★★★：
//
//	★ C11 的「真实归属」原本是在**本端点自己声明的 `GoSources`** 里算的 ⇒ ★
//	★ ⇒ ★ 若某条路由的真实来源**根本没登记进本端点的来源清单** ⇒ ★
//	★   ⇒ ★ 它**根本不出现在**「真实归属」里 ⇒ ★ ⇒ ★ **漏登记抓不到** ★
//	★ ⇒ ⇒ ★ 而漏登记 ⇒ 门侧形状**变窄** ⇒ ★ ⇒ ★ 前端字段判据出现**假阴** ★
//	★ ⇒ ⇒ ★ 本轮把「真实归属」改成按**全登记册的来源全集**（★ 「来源宇宙」 ★）算 ★
//	★ ⇒ ⇒ ★ 于是漏登记的来源**会进入**真实归属 ⇒ ★ ⇒ ★ 被**既有的配对判据**抓住 ★
//	★ ⇒ ⇒ ★ ⇒ ★ **不新增判据、★ 只改「真实归属」的取法** ★★

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// syntheticRepo 造一个「**一条路由被两个响应来源同时服务**」的临时仓（★ 负控素材 ★）。
//
// ★★★ **★ 为什么用**临时合成仓**而不是改真实仓（★ 关键设计 ★）★★★：
//
//	★ 真实仓的 95 条登记路由实测是**完美 1:1**（★ 每条路由恰好被一个登记来源服务 ★）★
//	★ ⇒ ★ 而「一条路由被两个来源服务」在真实仓里**根本造不出来** ★
//	★ ⇒ ★ 而改真实 Go 源码会**连带**弄坏 C9（★ 提取失败 ★）⇒ ★ 负控失灵 ★
//	★ ⇒ ⇒ ★ ⇒ ★ **合成一个最小仓**（★ 仓内已有先例：★ `tempRepo` ★）★
//	★ ⇒ ⇒ ★ ⇒ ★ 于是负控**与真实仓零耦合**、★ 且**可精确断言「恰好红一条」** ★★
func syntheticRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	const src = `package synthetic

import "net/http"

type handlers struct{}

func (h *handlers) handleProbe(w http.ResponseWriter, r *http.Request) {
	writeProbeA(w)
	writeProbeB(w)
}

func writeProbeA(w http.ResponseWriter) {}
func writeProbeB(w http.ResponseWriter) {}

func register(mux *http.ServeMux, h *handlers) {
	mux.HandleFunc("/api/synthetic/probe", h.handleProbe)
}
`
	p := filepath.Join(dir, "synthetic", "probe.go")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("建目录 %s：%v", p, err)
	}
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatalf("写 %s：%v", p, err)
	}
	return dir
}

// TestC11UnregisteredRealSourceIsRed —— ★ 负控：★ 漏登记真实来源 ⇒ 门红 ★。
//
// ★★★ **★ 它守的是哪一个洞（★ 本轮的核心 ★）★★★：
//
//	★ 「真实归属」只按本端点声明的来源算 ⇒ ★ ⇒ ★ **漏登记的来源根本不在候选池里** ★
//	★ ⇒ ⇒ ★ 所以负控必须能造出「**一个真的服务这条路由、★ 却没登记**」的来源 ★
//
// ★★★ **★ 造法（★ 为什么能**恰好红一条** ★）★★★：
//
//	★ 合成仓里 `handleProbe` **同时调用** `writeProbeA` 与 `writeProbeB` ⇒ ★
//	★ ⇒ ★ 两者**都真的服务**这条路由 ★
//	★ ⇒ ★ 登记只声明 `writeProbeA` ⇒ ★ ⇒ ★ `writeProbeB` 就是**漏登记的那个** ★
//	★ ⇒ ★ 而「**基线**」用「宇宙里只有 A」⇒ ★ 没有漏登记 ⇒ ★ **零违规** ★
//	★ ⇒ ★ 而「**变异**」把 B 加进宇宙 ⇒ ★ ⇒ ★ **恰好红一条** ★
//	★ ⇒ ⇒ ★ ⇒ ★ **两次读数的差异就是「漏登记」这一个变量** ★★（★ 变异自证 ★）
func TestC11UnregisteredRealSourceIsRed(t *testing.T) {
	root := syntheticRepo(t)
	r := NewRepo(root)

	route := routeRef{Path: "/api/synthetic/probe", Method: "GET"}
	srcA := goSource{File: "synthetic/probe.go", Func: "writeProbeA"}
	srcB := goSource{File: "synthetic/probe.go", Func: "writeProbeB"}

	cs := []endpointContract{{
		ID:         "synthetic-probe",
		FrontFile:  "web/src/api/synthetic.ts",
		FrontIface: "SyntheticProbe",
		Routes:     []routeRef{route},
		GoSources:  []goSource{srcA},
	}}

	// ★ 基线：★ 宇宙里**只有 A** ⇒ ★ 没有漏登记 ⇒ ★ 零违规 ★
	base, err := r.checkEndpointAttributionOfWith(cs, []goSource{srcA})
	if err != nil {
		t.Fatalf("基线判定：%v", err)
	}
	if len(base) != 0 {
		t.Fatalf("★ 基线就该**零违规**、却报出 %d 条：%v", len(base), base)
	}

	// ★ 变异：★ 把 B 加进宇宙（★ B 真的服务这条路由 ★）⇒ ★ **漏登记** ⇒ ★ 门必须红 ★
	vs, err := r.checkEndpointAttributionOfWith(cs, []goSource{srcA, srcB})
	if err != nil {
		t.Fatalf("变异判定：%v", err)
	}
	if len(vs) != 1 {
		t.Fatalf("★ 负控失灵：★ 期望**恰好红 1 条**、却报出 %d 条：%v", len(vs), vs)
	}
	v := vs[0]
	if v.CheckID != CheckEndpointAttribution {
		t.Errorf("★ 负控不精确：★ 期望检查 ID %s、却报出 %s", CheckEndpointAttribution, v.CheckID)
	}
	if !strings.Contains(v.Detail, "writeProbeB") {
		t.Errorf("★ 负控不精确：★ 消息里看不到漏登记的来源 writeProbeB：%s", v.Detail)
	}
	if !strings.Contains(v.Detail, "漏登记") {
		t.Errorf("★ 负控不精确：★ 消息里没有点明「漏登记」：%s", v.Detail)
	}
	t.Logf("★ 负控命中：%s", v)
}

// TestC11UniverseChangeIsZeroImpact —— ★ 零影响证明：★ 新口径与旧口径逐条相同 ★。
//
// ★★★ **★ 为什么要有这条量具（★ 本轮最要紧的一步 ★）★★★：
//
//	★ 本轮把「真实归属」的**取法**换了 ⇒ ★ ⇒ ★ 必须证明「**换完之后读数没变**」★
//	★ ⇒ ★ 而「读数没变」**不能靠门自己绿**来证明（★ 那是**同一份实现** ★）★
//	★ ⇒ ⇒ ★ 要**并排跑两份口径**、★ 逐条对拍 ★★（★ 沿 L256 轮那份「零影响对拍量具」的形状 ★）
//
// ★★★ **★ 两份口径分别是什么（★ 必须独立 ★）★★★：
//
//	★ **旧口径**：★ 在**本端点自己声明的 `GoSources`** 里筛「真服务这条路由的」★
//	★ **新口径**：★ 在**全登记册的来源全集**里筛「真服务这条路由的」★
//	★ ⇒ ★ 二者**只差一个候选池** ⇒ ★ ⇒ ★ 逐条相同 ⇒ ★ ⇒ ★ **本轮改造是零影响的** ★
func TestC11UniverseChangeIsZeroImpact(t *testing.T) {
	root := repoRootOf(t)
	r := NewRepo(root)
	idx, err := r.routeIdx()
	if err != nil {
		t.Fatalf("routeIdx：%v", err)
	}
	universe := sourceUniverse(endpointContracts)

	diff := 0
	for _, c := range endpointContracts {
		for _, route := range c.Routes {
			matches := idx.routesFor(route.Path)
			if len(matches) == 0 {
				continue
			}
			// ★ 旧口径：★ 只在本端点声明的来源里筛 ★
			var old []goSource
			for _, s := range c.GoSources {
				ok, err := r.sourceServesRouteScoped(idx, s, matches, route.Path)
				if err == nil && ok {
					old = append(old, s)
				}
			}
			// ★ 新口径：★ 在来源宇宙里筛 ★
			newActual := r.realSourcesFor(idx, universe, matches, route.Path)
			if !sameSourceSet(old, newActual) {
				diff++
				t.Logf("★ 端点 %s 路径 %s ⇒ 旧口径 %v ／ 新口径 %v",
					c.ID, route.Path, sourceLabelOf(old), sourceLabelOf(newActual))
			}
		}
	}
	if diff != 0 {
		t.Fatalf("★ 新口径**不是零影响**：★ 有 %d 条与旧口径不同 ⇒ ⇒ 本轮改造会改变读数 ★", diff)
	}
	t.Logf("★ 零影响证明：★ 全部 %d 条登记逐条路由、★ 新旧口径**逐条相同** ★", len(endpointContracts))
}

// TestSourceUniverseIsDedupedAndStable —— ★ 「来源宇宙」自身的性质（★ 去重 ＋ 稳定序 ★）。
func TestSourceUniverseIsDedupedAndStable(t *testing.T) {
	u := sourceUniverse(endpointContracts)
	if len(u) == 0 {
		t.Fatal("★ 来源宇宙为空 ⇒ 抽取器空转")
	}
	seen := map[string]bool{}
	for i, s := range u {
		k := s.File + "#" + s.Func
		if seen[k] {
			t.Fatalf("★ 来源宇宙里有**重复项**（★ 第 %d 个）：%s", i, k)
		}
		seen[k] = true
		if i > 0 {
			p := u[i-1]
			if p.File > s.File || (p.File == s.File && p.Func > s.Func) {
				t.Fatalf("★ 来源宇宙**没按 File／Func 排序**（★ 第 %d 个）：%s#%s 排在 %s#%s 之后",
					i, s.File, s.Func, p.File, p.Func)
			}
		}
	}
	// ★ 顺序稳定 ⇒ ★ 重复调用逐字相同 ★
	u2 := sourceUniverse(endpointContracts)
	if len(u2) != len(u) {
		t.Fatalf("★ 来源宇宙长度不稳定：%d vs %d", len(u), len(u2))
	}
	for i := range u {
		if u[i] != u2[i] {
			t.Fatalf("★ 来源宇宙**顺序不稳定**（★ 第 %d 个）：%s#%s vs %s#%s",
				i, u[i].File, u[i].Func, u2[i].File, u2[i].Func)
		}
	}
	t.Logf("★ 来源宇宙：★ %d 个来源、★ 去重 ＋ 稳定序 ＋ 可重复 ✓", len(u))
}
