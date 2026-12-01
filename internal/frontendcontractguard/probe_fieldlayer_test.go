package frontendcontractguard

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// feCallRE 匹配前端的 `req<T>('METHOD', 'path')` 与 `req<T>('path')` 调用点。
var feCallRE = regexp.MustCompile(`req<\s*([A-Za-z_$][\w$]*)\s*>\(\s*(?:'([A-Z]+)'\s*,\s*)?['` + "`" + `]([^'` + "`" + `]+)['` + "`" + `]`)

// feFileRE 匹配接口声明。
var feIfaceRE = regexp.MustCompile(`export\s+interface\s+([A-Za-z_$][\w$]*)`)

// TestZZMeasureFieldLayer —— ★ 字段层全量测量（★ L224 轮 L224-2 ★）。
func TestProbeFieldLayerCoverage(t *testing.T) {
	// ★★★ **★ 为什么它默认不跑（★ 一条量具纪律 ★）★★★ ★
	//
	//	★ 本文件是**量具**（★ 打印覆盖漏斗 ★）⇒ ★ **不是判据**（★ 它从不判红 ★）★
	//	★ ⇒ ★ 按仓内既有纪律（「量具不该进门」★）⇒ ★ **不进载体** ★
	//	★ ⇒ ★ 需要数字时显式打开：★ `FRONTEND_CONTRACT_PROBE=1 go test ./internal/frontendcontractguard/ -run ProbeFieldLayer -v` ★
	//	★
	//	★ **★ 为什么「默认 SKIP」在这道门里不是盲区（★ 沿 L221 轮的教训 ★）★★：
	//
	//	★ 那条教训是「**恒 SKIP 的判据**是盲区不是绿灯」⇒ ★ 说的是**判据** ★
	//	★ ⇒ ★ 本文件**从不判红** ⇒ ★ 它 SKIP 的时候**没有任何「绿灯」被发出去** ★
	//	★ ⇒ ★ **零误报风险** ★★（★ 而真判据 19 组负控**全部无条件跑** ★）★★
	if os.Getenv("FRONTEND_CONTRACT_PROBE") == "" {
		t.Skip("★ 量具：★ 设 FRONTEND_CONTRACT_PROBE=1 才跑（★ 它只打印覆盖漏斗、★ 从不判红 ★）")
	}
	root, _ := os.Getwd()
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
			break
		}
		root = filepath.Dir(root)
	}
	idx, err := buildGoRouteIndex(root)
	if err != nil {
		t.Fatalf("route index: %v", err)
	}

	type feSite struct {
		file   string
		iface  string
		method string
		path   string
	}
	var sites []feSite
	apiDirs := []string{"web/src/api", "web-mobile/src/api"}
	for _, dir := range apiDirs {
		filepath.Walk(filepath.Join(root, dir), func(p string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() || !strings.HasSuffix(p, ".ts") {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			rel = filepath.ToSlash(rel)
			src := string(b)
			for _, m := range feCallRE.FindAllStringSubmatch(src, -1) {
				sites = append(sites, feSite{
					file:   rel,
					iface:  m[1],
					method: m[2],
					path:   m[3],
				})
			}
			return nil
		})
	}
	t.Logf("★ 前端 API 调用点：%d", len(sites))

	type stat struct{ total, matched, shaped, comparable, mismatch int }
	var s stat
	var drift []string
	var cands []string
	var dispatch []string
	var multis []string
	var incomplete []string
	pkgCache := map[string]*goPkgIndex{}

	// ★★★ **★ 第一趟：★ 先把每个调用点解析到「哪个 handler」 ★★★（★ L227 轮 ★）★★
	//
	//	★ 为什么要有第一趟（★ 一个口径上的坑 ★）：★
	//	★ 「一个 handler 服务几条路径」**不能按注册路径数算** ★
	//	★ ⇒ ★ 前缀挂载的子路由（★ 如 `/api/admin/format-anomalies/` ★）**只注册了一条** ★
	//	★ ⇒ ★ 但它实际服务**多条前端调用路径**（★ `/…/count`、★ `/…/{id}/resolve` ★）★
	//	★ ⇒ ⇒ ★ 口径必须是「**前端实际打了几条不同的路径**」★ ★
	type resolved struct {
		site     feSite
		file     string
		handler  string
		exact    bool
		goPath   string
		goMethod string
	}
	var resolvedSites []resolved
	declCalls := map[string]int{}
	for _, site := range sites {
		s.total++
		matches := idx.routesFor(site.path)
		if len(matches) == 0 {
			continue
		}
		s.matched++
		file, ok := idx.declFileOf(matches[0].Handler, dirOf(matches[0].File))
		if !ok {
			continue
		}
		exact := normalizeRoutePath(matches[0].Path) == normalizeRoutePath(site.path)
		declCalls[site.file+" :: "+site.iface]++
		resolvedSites = append(resolvedSites, resolved{
			site: site, file: file, handler: matches[0].Handler, exact: exact,
			goPath: matches[0].Path, goMethod: matches[0].Method,
		})
	}

	// ★★★ **★ 第二趟：★ 按「★ 前端声明 ★」分组、★ 用**登记表的同一套口径**比对 ★★★（★ L227 轮 ★）★★
	//
	//	★ **为什么必须分组（★ 本轮实测撞到的口径差 ★）**：★
	//	★ 一份前端声明**可以服务多个端点**（★ 如 `ProxyHealthCheckResult` 服务 per-node／all／subscription ★）★
	//	★ ⇒ ★ 逐调用点比对 ⇒ ★ 每个调用点只看到**自己那个 handler** 的形状 ★
	//	★ ⇒ ★ 于是「all 端点」的形状去比「整份声明」⇒ ★ 把 per-node 专有的键判成死声明 ⇒ ★ **假阳** ★
	//	★ ⇒ ⇒ ★ 口径必须与登记表一致（★ `registry.go` ★）：★
	//	  ★ **必然返回 ＝ 各来源的交集**（★ 只有**每个**端点都有的键才算必然 ★）★
	//	  ★ **可能返回 ＝ 各来源的并集**（★ 任何端点有的键都算可能 ★）★★
	type member struct {
		file, handler, goPath, goMethod string
		shape                           goResponseShape
		exact                           bool
	}
	type group struct {
		file, iface string
		members     []member
		// calls 是该声明的**调用点总数**、★ resolved 是**解析出形状**的个数 ★
		// ★ 两者不等 ⇒ ★ 有一部分调用点我们**看不到**它真正的 handler ★
		calls, resolved int
	}
	groups := map[string]*group{}
	var groupOrder []string
	for _, rs := range resolvedSites {
		site := rs.site
		// ★ 包级提取（★ L227 轮：★ 跨文件的类型定义与委托都能解析 ★）。
		// ★ **包索引按目录缓存**（★ 否则每个调用点都重解析整个 admin 包 ⇒ ★ 探针慢 20 倍 ★）。
		pkg, ok := pkgCache[dirOf(rs.file)]
		if !ok {
			pkg, err = newGoPkgIndex(root, dirOf(rs.file))
			if err != nil {
				continue
			}
			pkgCache[dirOf(rs.file)] = pkg
		}
		// ★★★ **★ 路径分发器 ⇒ ★ 形状**不可按端点判定** ★★★（★ L227 轮 ★）★★
		//
		//	★ 一个 handler **按 URL 路径分派**到不同分支 ⇒ ★
		//	★ 从「路由 ⇒ handler」派生出的形状是**分发器自己**的形状 ★
		//	★ ⇒ ★ 拿它跟某个端点的声明比 ⇒ ★ **必然假阳** ★
		//	★ ⇒ ⇒ ★ 这类端点单列成「不可判定」、★ **不进差异清单、★ 也不进扩面候选** ★
		//	★ ⇒ ★ 否则下一轮扩面会把**分发器**当登记源 ⇒ ★ 门就拿错形状对拍了 ★
		//
		//	★ ★★ **口径：★ 只判「★ 是否按路径分派 ★」这一条（★ 刻意保守 ★）★★
		//	★ ⇒ ★ 宁可多剔几个**其实能判**的端点、★ 也不留一个**假阳** ★
		//	★ ⇒ ★ 「服务几条路径」这个口径**不用**（★ 前缀子路由在前端侧只显一条路径、★
		//	  ★ 数不出来、★ 而它恰恰是最典型的分发器 ★）★
		if isPathDispatcher(pkg.list(), rs.handler) {
			dispatch = append(dispatch, site.file+" :: "+site.iface+" :: "+site.method+" "+site.path+
				" ⇒ "+rs.file+"#"+rs.handler+"（★ 按路径分派 ⇒ ★ 形状不可按端点判定 ★）")
			continue
		}
		shape, err := goResponseShapeOfFiles(pkg.list(), rs.handler)
		if err != nil {
			t.Logf("★ ★提取失败★ %s ⇒ %s#%s：%v", site.path, rs.file, rs.handler, err)
			continue
		}
		s.shaped++
		key := site.file + " :: " + site.iface
		g := groups[key]
		if g == nil {
			g = &group{file: site.file, iface: site.iface}
			groups[key] = g
			groupOrder = append(groupOrder, key)
		}
		g.resolved++
		g.members = append(g.members, member{
			file: rs.file, handler: rs.handler, goPath: rs.goPath, goMethod: rs.goMethod,
			shape: shape, exact: rs.exact,
		})
	}

	for _, key := range groupOrder {
		g := groups[key]
		g.calls = declCalls[key]
		// ★ 前端声明的字段 ★
		fb, err := os.ReadFile(filepath.Join(root, g.file))
		if err != nil {
			continue
		}
		req, opt := tsFields(string(fb), g.iface)
		if len(req) == 0 && len(opt) == 0 {
			continue
		}
		// ★★★ **★ 「不完整」的声明 ⇒ ★ 不可判定 ★★★（★ L227 轮 ★）★★
		//
		//	★ 这个声明有**多个调用点**、★ 但只有一部分能解析出 Go 形状 ★
		//	  ★ 实测锚点：★ `web/src/api/proxy.ts::ProxyHealthCheckResult` ★
		//	    ★ per-node 与 subscription 两条端点走**前缀子路由**（★ `/api/proxy/nodes/` ★）★
		//	    ★ ⇒ ★ 路由表只能派生出**子路由根** handler ⇒ ★ 拿不到真正写响应的那一层 ★
		//	★ ⇒ ★ 我们**看不到**漏掉的那部分形状里有哪些键 ⇒ ★ 拿已知的部分去判 ⇒ ★ **必然假阳** ★
		//	★ ⇒ ⇒ ★ 这类声明单列成「不可判定」⇒ ★ 不进差异清单、★ 也不进扩面候选 ★★
		if g.resolved < g.calls {
			incomplete = append(incomplete, g.file+" :: "+g.iface+
				"（★ 调用点 "+strconv.Itoa(g.calls)+" 个、★ 只有 "+strconv.Itoa(g.resolved)+
				" 个解析出形状 ★⇒ ★ 其余的**形状不可判定**（★ 分发器／子路由 ★）★"+
				"⇒ ★ 并集不完整 ⇒ ★ 不可判定 ★）")
			continue
		}
		s.comparable++
		// ★ **必然返回 ＝ 各来源的交集**（★ 与登记表同一口径 ★）★★
		alwaysSet := map[string]bool{}
		for _, k := range g.members[0].shape.Always {
			alwaysSet[k] = true
		}
		for _, m := range g.members[1:] {
			for k := range alwaysSet {
				if !contains(m.shape.Always, k) {
					delete(alwaysSet, k)
				}
			}
		}
		always := sortedKeys(alwaysSet)
		// ★ **可能返回 ＝ 各来源的并集**（★ 与登记表同一口径 ★）★★
		allSet := map[string]bool{}
		for _, m := range g.members {
			for _, k := range m.shape.All() {
				allSet[k] = true
			}
		}
		all := sortedKeys(allSet)
		var over, missing []string
		// ★★★ **★ 多形状端点：★ 「必填越界」这条**不适用** ★★★（★ L227 轮 ★）★★
		//
		//	★ 一个 handler 有**互斥的多条成功分支**、★ 且**每条分支形状不同** ★
		//	  ★ 实测锚点：★ `admin/auth.go#handleLogin`（★ JWT ／ legacy admin-key ★）★
		//	★ ⇒ ★ 「必然返回」＝ 交集 ＝ **空集** ⇒ ★ 前端声明任何必填字段都**必被误判** ★
		//	★ ⇒ ★ 但前端声明的是「**我走的那条分支**上它必然有」⇒ ★ 那不是漂移 ★
		//	★ ⇒ ⇒ ★ 「死声明」**仍然要判**（★ 它用的是**并集**、★ 与形状无关 ★）★★
		multi := false
		for _, m := range g.members {
			if m.shape.MultiShape() {
				multi = true
				break
			}
		}
		if !multi {
			for _, f := range req {
				if !contains(always, f) {
					over = append(over, f)
				}
			}
		} else {
			multis = append(multis, g.file+" :: "+g.iface+
				" ⇒ 必填字段["+strings.Join(req, ",")+"] 各落在其中一种")
		}
		// ★ **死字段豁免**（★ 与门同一口径：★ 登记表里登记过的豁免不算漂移 ★）★★
		exempt := map[string]bool{}
		for _, dc := range endpointContracts {
			if dc.FrontFile == g.file && dc.FrontIface == g.iface {
				for _, df := range dc.DeadFields {
					exempt[df.Name] = true
				}
			}
		}
		for _, f := range append(append([]string{}, req...), opt...) {
			if exempt[f] {
				continue
			}
			if !contains(all, f) {
				missing = append(missing, f)
			}
		}
		label := g.file + " :: " + g.iface
		for _, m := range g.members {
			label += " ⇒ " + m.goPath
		}
		if len(over) > 0 || len(missing) > 0 {
			s.mismatch++
			drift = append(drift, label+
				" ⇒ 必填越界["+strings.Join(over, ",")+"] 死声明["+strings.Join(missing, ",")+"]")
		}
		// ★ 扩面候选：★ **每条路由都是精确匹配**（★ handler 自己 owns 响应 ★）
		//   ＋ 形状与声明都提取得出 ＋ **零差异** ＋ **不是多形状端点** ★
		// ★ **多形状端点不能进候选**（★ 登记它 ⇒ ★ 门会用「空交集」对它判必填 ⇒ ★ 必假红 ★）★
		allExact := true
		for _, m := range g.members {
			if !m.exact {
				allExact = false
				break
			}
		}
		if allExact && !multi && len(over) == 0 && len(missing) == 0 {
			c := label + " ⇒ "
			for i, m := range g.members {
				if i > 0 {
					c += " ＋ "
				}
				c += m.file + "#" + m.handler
			}
			c += " ★ 必然[" + strings.Join(always, " ") + "] ★"
			cands = append(cands, c)
		}
	}
	sort.Strings(drift)
	t.Logf("★ 调用点 %d ⇒ 命中路由 %d ⇒ 形状可提取 %d ⇒ 前端声明可提取 %d ⇒ **有差异 %d**",
		s.total, s.matched, s.shaped, s.comparable, s.mismatch)
	sort.Strings(cands)
	t.Logf("★ 扩面候选（精确路由 ＋ 零差异 ＋ **非路径分发器**）：%d", len(cands))
	for i, c := range cands {
		if i >= 80 {
			t.Logf("★ …（还有 %d 条）", len(cands)-i)
			break
		}
		t.Logf("★ %s", c)
	}
	sort.Strings(dispatch)
	t.Logf("★ 路径分发器（★ 形状**不可按端点判定** ⇒ ★ 不进差异清单、★ 也不进扩面候选 ★）：%d", len(dispatch))
	for i, d := range dispatch {
		if i >= 40 {
			t.Logf("★ …（还有 %d 条）", len(dispatch)-i)
			break
		}
		t.Logf("★ %s", d)
	}
	sort.Strings(multis)
	t.Logf("★ 多形状端点（★ 一个 handler 有**互斥的多种成功形状** ⇒ ★ 「必填越界」不适用 ★）：%d", len(multis))
	for i, m := range multis {
		if i >= 40 {
			t.Logf("★ …（还有 %d 条）", len(multis)-i)
			break
		}
		t.Logf("★ %s", m)
	}
	sort.Strings(incomplete)
	t.Logf("★ 不可判定（★ 调用点没解析全 ⇒ ★ 看不到的形状未知 ★）：%d", len(incomplete))
	for i, m := range incomplete {
		if i >= 40 {
			t.Logf("★ …（还有 %d 条）", len(incomplete)-i)
			break
		}
		t.Logf("★ %s", m)
	}
	for i, d := range drift {
		if i >= 60 {
			t.Logf("★ …（还有 %d 条）", len(drift)-i)
			break
		}
		t.Logf("★ %s", d)
	}
}
