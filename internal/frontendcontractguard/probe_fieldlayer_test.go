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
//
// ★★★ **★ L238 轮修的口径（★ 量具的一处**隐藏耦合** ★）★★★：
//
//	★ 旧写法把路径字面量写成「**引号开头、引号结尾**」★
//	  ★ 而中段的字符集**排除了单引号**（★ `[^'`]+` ★）★
//	★ ⇒ ★ 而前端**最常见**的路径模板是 ★
//	  ★ `` `/api/logs${s ? '?' + s : ''}` `` ★（★ **查询串整段包在插值里** ★）★
//	★ ⇒ ★ 旧正则把这类路径**截断**在第一个单引号处（★ `/api/logs${s ? ` ★）★★
//
// ★★★ **★ 实测结论（★ 四组合对照、★ 逐条测过 ★）★★★：
//
//	★ ① **调用点数量不变**（★ 605 ⇒ 605 ★）——★ 旧正则**并没有漏数**调用点 ★
//	★ ② **读数也完全不变**（★ 命中 433／形状 185／声明 105／差异 0／候选 86 ★）★
//	★   ⇒ ★ 原因：★ 截断出来的路径被 `stripQueryTemplate` 的「**未闭合插值兜底分支**」★
//	★     **掩盖**了（★ 它把尾部那段没闭合的 `${…}` 整段切掉 ★）★
//	★   ⇒ ⇒ ★ 所以这一处**不是「漏测」、★ 而是「**读数对、★ 但靠运气**」★★
//
// ★★★ **★ 为什么还是要修（★ 那个「运气」有多贵 ★）★★★：
//
//	★ 把兜底分支拿掉做对照（★ 四组合之一 ★）⇒ ★ **旧口径**立刻：★
//	  ★ 命中路由 **433 ⇒ 390**（★ 掉 43 条 ★）★
//	  ★ 且**冒出 2 条假阳**（★ `web-mobile/src/api/sessions.ts::OnlineSessionsResponse` ★
//	    ★ 与 `::SessionListResponse` ⇒ ★ 「必填越界 ＋ 死声明」★）★
//	★ ⇒ ⇒ ★ 旧口径的「对」是**建立在一个不相关分支恰好存在**之上 ★
//	★ ⇒ ⇒ ★ 改成完整匹配后、★ 同样的对照只掉 **6** 条匹配、★ **零假阳** ★
//	★ ⇒ ⇒ ★ 新口径**不再依赖**那个兜底分支（★ 依赖从 43 条降到 6 条 ★）★★
var feCallRE = regexp.MustCompile("req<\\s*([A-Za-z_$][\\w$]*)\\s*>\\(\\s*(?:'([A-Z]+)'\\s*,\\s*)?(`[^`]*`|'[^']*')")

// fePathOf 取匹配到的**路径字面量**的内容（★ 去掉外层引号 ★）。
func fePathOf(lit string) string {
	if len(lit) < 2 {
		return ""
	}
	return lit[1 : len(lit)-1]
}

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
					path:   fePathOf(m[3]),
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
	// ★ dynUndecidable 是「★ Go 侧键名动态写入 ⇒ ★ 形状键集不完整 ★」的声明（★ L231 轮 ★）★
	var dynUndecidable []string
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
		file, ok := idx.declFileOfRoute(matches[0], dirOf(matches[0].File))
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
		// dynUnknown 是「★ 至少有一个调用点的 Go 形状**键集不完整** ★」。
		//
		// ★ ★★ **★ 为什么单列（★ 而不是混进「不可判定」★）★★**：★
		//	★ 「调用点没解析全」与「形状解析出来了但**键集不完整**」是**两种病** ★
		//	★ ⇒ ★ 前者要**修提取器**、★ 后者要**改 Go 代码或人工登记** ★
		//	★ ⇒ ⇒ ★ 必须**分开报**、★ 否则会误导下一步动作 ★★
		dynUnknown bool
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
		// ★★★ **★ 路径分发器 ⇒ ★ **按路径裁剪**后取形状（★ L231 轮 ★）★★
		//
		//	★ 一个 handler **按 URL 路径分派**到不同分支 ⇒ ★
		//	★ 从「路由 ⇒ handler」派生出的形状是**分发器自己**的形状 ★
		//	★ ⇒ ★ 拿它跟某个端点的声明比 ⇒ ★ **必然假阳** ★
		//
		//	★ ★★ **L227 轮的口径：★ 整批剔出判域（★ 宁可漏判、★ 不可假红 ★）** ★★
		//	★ ★★ **L231 轮的口径：★ 先按路径裁剪、★ 再取形状（★ 把能判的收进判域 ★）** ★★
		//	★ ⇒ ★ 裁剪后若**仍是多形状** ⇒ ★ 说明这条路径**判不了** ⇒ ★ 归「多形状」桶 ★
		//	★   （★ 沿 L227 轮口径：★ 「必填越界」**不适用** ★）★
		//	★ ⇒ ★ 裁剪后若**提取失败** ⇒ ★ 归「不可判定」桶 ★
		var shape goResponseShape
		// ★ **声明文件优先**（★ L231 轮：★ `ServeHTTP` 在 `admin` 包里重名 12+ 处 ★）
		// ★ ⇒ ★ 只按名字找 ⇒ ★ 取到别的端点的函数 ⇒ ★ 形状张冠李戴 ⇒ ★ **假阳** ★
		home := pkg.fileOf(rs.file)
		if isPathDispatcher(pkg.list(), rs.handler) {
			// ★ **按具体路径裁剪**（★ 前端路径模板 ⇒ 通配段 ★）★★
			scoped, err := goResponseShapeOfPathIn(pkg.list(), home, rs.handler, pathRequest{
				path:   stripQueryTemplate(site.path),
				method: site.method,
			})
			if err != nil {
				t.Logf("★ ★裁剪后仍提取失败★ %s ⇒ %s#%s：%v", site.path, rs.file, rs.handler, err)
				continue
			}
			shape = scoped
			if shape.MultiShape() {
				dispatch = append(dispatch, site.file+" :: "+site.iface+" :: "+site.method+" "+site.path+
					" ⇒ "+rs.file+"#"+rs.handler+"（★ 按路径裁剪后**仍是多形状** ⇒ ★ 该路径判不了 ★）")
				continue
			}
		} else {
			var err error
			shape, err = goResponseShapeOfFilesIn(pkg.list(), home, rs.handler)
			if err != nil {
				t.Logf("★ ★提取失败★ %s ⇒ %s#%s：%v", site.path, rs.file, rs.handler, err)
				continue
			}
		}
		// ★★★ **★ Go 侧「键名动态写入」⇒ ★ 形状**不完整** ⇒ ★ 不可判定 ★★★
		//
		//	★ `fields[key] = v`（★ key 来自数据 ★）／★ `resp["p_"+x] = v`（★ 键名拼接 ★）★
		//	★ ⇒ ★ 前端声明的字段**可能正在那堆未知键里** ★
		//	★ ⇒ ⇒ ★ 「必填越界」与「死声明」**两条都会假红** ⇒ ★ **不判** ★
		if shape.DynamicUnknown {
			key := site.file + " :: " + site.iface
			g := groups[key]
			if g == nil {
				g = &group{file: site.file, iface: site.iface}
				groups[key] = g
				groupOrder = append(groupOrder, key)
			}
			g.dynUnknown = true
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
		// ★★★ **★ Go 侧「键名动态写入」⇒ ★ 形状**不完整** ⇒ ★ 不可判定 ★★★
		//
		//	★ 实测锚点：★ `web/src/api/maas.ts::MaasUsageSummary` ★
		//	  ★ Go 侧 `admin/maas_usage_v2.go` 把 **SQL 聚合结果**整个搬进响应 map ★
		//	  ★ ⇒ ★ 键集合由**数据**决定 ⇒ ★ 静态分析列不出来 ★
		//	★ ⇒ ⇒ ★ 这类声明单列成「键集不完整」⇒ ★ 不进差异清单、★ 也不进扩面候选 ★★
		if g.dynUnknown {
			dynUndecidable = append(dynUndecidable, g.file+" :: "+g.iface+
				"（★ Go 侧存在**键名动态写入**（★ `fields[key]=v`／★ `resp[\"p_\"+x]=v` ★）★"+
				"⇒ ★ 形状**键集不完整** ★⇒ ★ 「必填越界」与「死声明」**都不适用** ★）")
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
		// ★★★ **★ 打印上限从 80 抬到 200（★ L238 轮 ★）★★★：
		//
		//	★ 实测：★ 候选共 **86** 条、★ 而上限是 80 ⇒ ★ **最后 6 条看不见** ★
		//	★ ⇒ ★ 本轮的扩面登记（★ 桌面端 `TuningProposalsResponse` ★）**就藏在里面** ★
		//	★ ⇒ ★ 而「看不见」会让人**误判成「不在候选里」**（★ 本轮就误判了 ★）★
		//	★ ⇒ ⇒ ★ 量具的**尾巴不许藏**（★ 计数照样打印、★ 但明细必须全露 ★）★
		if i >= 200 {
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
	sort.Strings(dynUndecidable)
	t.Logf("★ 不可判定（★ Go 侧**键名动态写入** ⇒ ★ 形状键集不完整 ★）：%d", len(dynUndecidable))
	for i, m := range dynUndecidable {
		if i >= 40 {
			t.Logf("★ …（还有 %d 条）", len(dynUndecidable)-i)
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
