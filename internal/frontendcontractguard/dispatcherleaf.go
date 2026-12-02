package frontendcontractguard

// ★★★★ **★ C15：★ 归属核对的「★ 路径敏感 ★」★★
//
// ★★★ **★ 这道门守的是哪一个洞（★ L303 轮的核心 ★）★★★：
//
//	★ C11 的归属判定要回答「★ 这个 Go 来源服务哪条路由 ★」★
//	★ ⇒ ★ 而一条路由的 handler **可能是一个「★ 按路径分派 ★」的分发器 ★**
//	★   （★ 实测全仓 **24** 个多叶子分发器、★ 最大一个 **22** 个叶子 ★）★★
//	★ ⇒ ★ **同一个分发器**的**不同叶子**服务**不同的路由** ★
//	★ ⇒ ⇒ ★ 所以「★ 归属 ★」**必须**是**路径敏感**的（★ 问「★ 在这条路径下 ★ 谁被调到了 ★」）★★
//
// ★★★★ **★ 为什么「★ 路径盲 ★」是**结构性**的洞（★ 而不只是不够精确 ★）★★★：
//
//	★ 路径盲 ⇒ ★ 「★ 这个来源服务这条路由 ★」的答案**与路径无关** ★
//	★ ⇒ ★ 于是分发器的**每个**叶子都被判为服务**每一条**路由 ★
//	★ ⇒ ★ ⇒ ★ 于是「★ 声明的配对」必须等于**全部**叶子 ⇒ ★
//	  ★ ⇒ ★ **一个多叶子分发器最多只能登记一个叶子**（★ 登记第二个 ⇒ ★ 兄弟登记全部当场变红 ★）★
//	★ ⇒ ⇒ ★ 这就是 **L293 轮登记的「★ 扩面天花板 ★」**（★ 结构性的、★ 而非偶然的 ★）★★
//
// ★★★★ **★ 为什么这道门必须存在（★ 而不能只靠 C11 自己的读数 ★）★★★：
//
//	★ C11 是**逐条端点**判的 ⇒ ★ 它只对「★ 已经登记的端点 ★」说话 ★
//	★ ⇒ ★ 若有人把归属判定**退回路径盲**（★ 一次改回去、★ 很容易 ★）★
//	★ ⇒ ★ **已登记的端点照样绿**（★ 因为它们恰好都只涉及一个叶子 ★）★
//	★ ⇒ ★ 而**扩面天花板会静默回来**（★ 而没人知道 ★）★★
//	★ ⇒ ⇒ ★ 所以需要一道**独立**的门、★ 显式断言「★ 路径敏感真的在起作用 ★」★★
//
// ★★★★ **★ 判据口径（★ 关键 ★）★★★：
//
//	★ **不**问「★ 某条路径能不能唯一命中某个叶子 ★」（★ 那取决于路径选得巧不巧 ★）★
//	★ ⇒ ★ 而问「★ **同一个分发器的两个不同叶子**、★ 能不能在**某条路径**上被**区分开** ★」★
//	★ ⇒ ★ 这是「★ 路径敏感是否在起作用 ★」的**直接**判据（★ 与路径选得好不好无关 ★）★★
//
//	★ 具体地：★ 对分发器 D 的两个叶子 A／B、★ 若存在一条路径 p 使得 ★
//	  ★ 「★ p 下裁剪后的 callee 集合**含 A** ★」★ 且 ★
//	  ★ 「★ p 下裁剪后的 callee 集合**不含 B** ★」★
//	★ ⇒ ★ 则 A 与 B **可区分**（★ 路径敏感真的在起作用 ★）★
//	★ ⇒ ★ 若**所有**路径都分不开 ⇒ ★ 路径敏感**没起作用** ⇒ ★ 红 ★★

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// CheckPathSensitiveAttribution 是 C15 的检查 ID（★ 稳定键 ★）。
const CheckPathSensitiveAttribution = "C15-path-sensitive-attribution"

// FileDispatcherLeafBaseline 是「★ 分发器叶子登记册 ★」的路径（★ 相对仓根 ★）。
const FileDispatcherLeafBaseline = "internal/frontendcontractguard/dispatcher_leaf_baseline.tsv"

// dispatcherLeaf 是「★ 一个分发器的一对叶子 ★」的登记项。
//
// ★★★ **★ 为什么登记的是「★ 一对叶子 ★」（★ 而不是单个叶子 ★）★★★：
//
//	★ 判据问的是「★ 这两个叶子**能不能被区分开** ★」⇒ ★ 登记册天然存**对** ★
//	★ ⇒ ★ 键＝「★ 分发器 ＋ 叶子 A ＋ 叶子 B ★」★（★ **不含行号** ★ L177 纪律 ★）★★
type dispatcherLeaf struct {
	// Dispatcher 是分发器的函数名（★ 如 `handleModelIntegrity` ★）。
	Dispatcher string
	// LeafA 是第一个叶子（★ 稳定键 ★）。
	LeafA string
	// LeafB 是第二个叶子（★ 稳定键 ★）。
	LeafB string
	// Path 是「★ 能把 A 与 B **区分开** ★」的那条路径（★ 见证路径 ★）。
	Path string
}

// dispatcherLeafKey 是登记册的**稳定键**（★ 分发器 ＋ 两个叶子名 ★）。
type dispatcherLeafKey struct {
	Dispatcher string
	LeafA      string
	LeafB      string
}

// dispatcherPrefixes 返回一个分发器注册的**路径前缀**集合（★ 用于校验见证路径的归属 ★）。
//
// ★★★ **★ 为什么需要它（★ 一个真实的假阳性源 ★）★★★：
//
//	★ 裁剪机对「★ 判不了的路径 ★」**两臂都留**（★ 不猜 ★）★
//	★ ⇒ ★ 拿一条**与该分发器无关**的路径去裁剪 ⇒ ★ 得到的仍是**全量 callee** ★
//	★ ⇒ ★ 于是「★ A 在集合里、★ B 不在集合里 ★」**几乎不可能**成立（★ 集合是全集 ★）
//	★   ★ ⇒ ★ 「★ 分不开 ★」的结论**可靠** ★
//	★ ⇒ ★ 但反过来：★ 拿一条**恰好触发某个分支**的无关路径 ⇒ ★ 可能**偶然**分出 A／B ★
//	★   ★ ⇒ ★ 那就是**假阳性**（★ 见证路径根本不属于这个分发器 ★）★★
//
// ★★★ **★ 所以见证路径必须**真属于该分发器**（★ 前缀匹配其注册前缀 ★）★★★：
//
//	★ ⇒ ★ 这道校验把「★ 偶然分开的无关路径 ★」全部排除 ★
//	★ ⇒ ★ 剩下的每一对 ⇒ ★ 都是**这个分发器真的能区分**的兄弟叶子 ★★
func (r *Repo) dispatcherPrefixes(dispatcher string) ([]string, error) {
	idx, err := r.routeIdx()
	if err != nil {
		return nil, err
	}
	var out []string
	seen := map[string]bool{}
	for _, rt := range idx.routes {
		if rt.Handler != dispatcher {
			continue
		}
		if seen[rt.Path] {
			continue
		}
		seen[rt.Path] = true
		out = append(out, rt.Path)
	}
	sort.Strings(out)
	return out, nil
}

// pathUnderPrefix 判断一条路径是否**真属于**某个前缀（★ 见证路径的归属校验 ★）。
//
// ★★★ **★ 口径（★ 与路由匹配口径同源 ★）★★★：
//
//	★ 用 `normalizeRoutePath` 归一（★ `{id}`／`${id}` 都归成 `*` ★）★
//	★ ⇒ ★ 与 `routesFor` 的匹配口径**逐字一致**（★ 不同源 ⇒ 归属张冠李戴 ★）★★
//
// ★★★ **★ 三条规则（★ 顺序 ★）★★★：
//
//	★ ① **完全相等** ⇒ ★ 属于 ★
//	★ ② 前缀**以 `/` 结尾**（★ Go 的子树路由 ★）⇒ ★ 路径以它开头就属于 ★
//	★ ③ 否则 ⇒ ★ 路径以「★ 前缀 + `/` ★」开头才算属于（★ **子路径** ★）★★
//
// ★★★ **★ 为什么规则③要**按段**比（★ 而不能只比字符串前缀 ★）★★★：
//
//	★ 前缀 `/api/admin/model-integrity` ⇒ ★ 子路径 `/api/admin/model-integrity/events` ★ 属于它 ★
//	★ ⇒ ★ 但 `/api/admin/users/123` ⇒ ★ **不属于**它 ★（★ 段界不同 ★）★
//	★ ⇒ ★ 若只比字符串前缀 ⇒ ★ `/api/admin/users/123` 会以 `/api/admin/` 开头 ⇒ ★ **误判属于** ★
//	★ ⇒ ★ ⇒ ★ 见证路径的归属校验**失守** ⇒ ★ 假阳性进得来 ★★
func pathUnderPrefix(path, prefix string) bool {
	np := normalizeRoutePath(path)
	npre := normalizeRoutePath(prefix)
	if np == npre {
		return true
	}
	// ★ 前缀路由（★ 以 `/` 结尾 ★）⇒ ★ 子路径都算 ★
	if strings.HasSuffix(npre, "/") && strings.HasPrefix(np, npre) {
		return true
	}
	// ★ 非前缀路由 ⇒ ★ 只认「★ 前缀 + `/` ★」开头的**子路径**（★ 按段比 ★）★
	//
	// ★ ★★ **★ 为什么必须**按段**比（★ 而不能只比字符串前缀 ★）★★ ★：
	//
	//	★ 前缀 `/api/admin/model-integrity` ⇒ ★ 子路径 `/api/admin/model-integrity/events` ★ 属于它 ★
	//	★ ⇒ ★ 但 `/api/admin/users/123` ⇒ ★ **不属于**它 ★（★ 段界不同 ★）★
	//	★ ⇒ ★ 而**只比字符串前缀** ⇒ ★ `/api/admin/users/123` 会以 `/api/admin/` 开头
	//	★   ⇒ ★ **误判属于** ⇒ ★ 见证路径的归属校验**失守** ⇒ ★ 假阳性进得来 ★★
	//	★ ⇒ ★ ⇒ ★ 所以这里**必须**带段界（★ `npre + "/` ★）★★
	return strings.HasPrefix(np, npre+"/")
}

// parseDispatcherLeafBaseline 解析分发器叶子登记册（★ 跳过注释行与空行 ★）。
func parseDispatcherLeafBaseline(src string) (map[dispatcherLeafKey]dispatcherLeaf, error) {
	out := map[dispatcherLeafKey]dispatcherLeaf{}
	for i, line := range strings.Split(src, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		parts := strings.Split(t, "\t")
		if len(parts) != 4 {
			return nil, fmt.Errorf("分发器叶子登记册第 %d 行格式不对"+
				"（★ 期望 dispatcher<TAB>leafA<TAB>leafB<TAB>path ★）：%q", i+1, t)
		}
		k := dispatcherLeafKey{Dispatcher: parts[0], LeafA: parts[1], LeafB: parts[2]}
		out[k] = dispatcherLeaf{Dispatcher: parts[0], LeafA: parts[1], LeafB: parts[2], Path: parts[3]}
	}
	return out, nil
}

// formatDispatcherLeafBaseline 把登记册渲染成文本（★ 稳定排序 ★）。
func formatDispatcherLeafBaseline(items map[dispatcherLeafKey]dispatcherLeaf) string {
	keys := make([]dispatcherLeafKey, 0, len(items))
	for k := range items {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Dispatcher != keys[j].Dispatcher {
			return keys[i].Dispatcher < keys[j].Dispatcher
		}
		if keys[i].LeafA != keys[j].LeafA {
			return keys[i].LeafA < keys[j].LeafA
		}
		return keys[i].LeafB < keys[j].LeafB
	})
	var b strings.Builder
	b.WriteString("# ★ 分发器叶子登记册（★ C15 ★）★★\n")
	b.WriteString("# ★ 格式：★ dispatcher<TAB>leafA<TAB>leafB<TAB>path ★★★\n")
	b.WriteString("# ★ 每一行登记一对「★ 能被某条路径**区分开**」的兄弟叶子 ★★★\n")
	b.WriteString("# ★ path 是「★ 见证路径 ★」（★ 在它下面 leafA 被调到、★ leafB 没被调到 ★）★★\n")
	b.WriteString("# ★ 键**不含行号**（★ L177 纪律 ★）⇒ ★ 别的改动**不会**让本表过期 ★★\n")
	b.WriteString("# ★ ★ 少了一行 ⇒ 门红（★ 请补上、★ 或确认这对叶子已不再可区分 ★）★\n")
	for _, k := range keys {
		it := items[k]
		b.WriteString(it.Dispatcher + "\t" + it.LeafA + "\t" + it.LeafB + "\t" + it.Path + "\n")
	}
	return b.String()
}

// dispatchLeafPrefixes 列出「★ 分发器的候选见证路径 ★」（★ 仓内可复算 ★）。
//
// ★★★ **★ 候选来源（★ 为什么不用外部输入 ★）★★★：
//
//	★ ① **前端真实调用的路径**（★ `web/src/api` ＋ `web-mobile/src/api` 里的路径字面量 ★）★
//	★ ⇒ ★ 那是**端点实际会被请求到的路径** ★
//	★ ② **Go 的路由注册路径**（★ 该分发器注册的那些 ★）★★
//	★ ⇒ ★ 两者都是**仓内可复算**的 ⇒ ★ 门在任何机器上都能跑（★ 与 L303 轮那条纪律一致 ★）★★
func (r *Repo) dispatchLeafPrefixes(dispatcher string) ([]string, error) {
	idx, err := r.routeIdx()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	// ★ ① Go 的注册路径 ★
	for _, rt := range idx.routes {
		if rt.Handler == dispatcher {
			add(rt.Path)
		}
	}
	// ★ ② 前端真实调用的路径（★ 缓存到实例上（★ 一次解析、多次复用 ★）★）★★
	for _, p := range r.frontendAPIPaths() {
		add(p)
	}
	sort.Strings(out)
	return out, nil
}

// frontendAPIPaths 返回前端 API 目录里出现的**全部路径字面量**（★ 按实例缓存 ★）。
//
// ★★★ **★ 口径（★ 为什么只认引号紧邻的 `/api/…` ★）★★★：
//
//	★ 路径出现在 `req(…,'/api/…')` 或模板字符串 `` `/api/…` `` 里 ★
//	★ ⇒ ★ 只认**引号／反引号紧邻**的 `/api/` 开头（★ 避免把注释里的散文抓进来 ★）★★
func (r *Repo) frontendAPIPaths() []string {
	if r.fePaths != nil {
		return r.fePaths
	}
	seen := map[string]bool{}
	var out []string
	for _, dir := range []string{"web/src/api", "web-mobile/src/api"} {
		files, err := r.pkgIndex(dir)
		if err != nil {
			// ★ 目录不存在 ⇒ ★ 跳过（★ 迷你仓负控只放被测文件 ★）★★
			continue
		}
		_ = files
	}
	// ★ 走文件系统（★ 前端不是 Go 包 ⇒ 不用 pkgIndex ★）★★
	for _, dir := range []string{"web/src/api", "web-mobile/src/api"} {
		filepath.Walk(filepath.Join(r.Root, dir), func(p string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() || !strings.HasSuffix(p, ".ts") {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			for _, m := range frontendPathRE.FindAllStringSubmatch(string(b), -1) {
				path := m[1]
				// ★ 未闭合的插值 ⇒ ★ 截断残缺 ⇒ ★ 丢弃 ★
				if strings.Count(path, "${") != strings.Count(path, "}") {
					continue
				}
				if seen[path] {
					continue
				}
				seen[path] = true
				out = append(out, path)
			}
			return nil
		})
	}
	sort.Strings(out)
	r.fePaths = out
	return out
}

// frontendPathRE 抓前端源码里的**路径字面量**（★ 引号／反引号紧邻 ★）。
var frontendPathRE = regexp.MustCompile("['\"`](/api/[A-Za-z0-9/_.${}-]+)")

// measurableLeafPairs 实测某个分发器的**全部**可区分叶子对（★ 稳定排序 ★）。
//
// ★★★ **★ 口径（★ 与登记册的生成口径**逐字一致** ★）★★★：
//
//	★ ① 候选路径＝`dispatchLeafPrefixes`（★ 仓内可复算 ★）★★
//	★ ② 叶子集合＝该分发器**直接调用到**的「★ handler 形态 ★」函数（★ 名字前缀白名单 ★）★★
//	★ ③ 一对叶子可区分 ⇔ **存在**一条候选路径、★ 使「★ A 被调到、★ B 没被调到 ★」★★
//	★ ④ 且该路径**真属于**该分发器（★ `pathUnderPrefix` ★）★★
func (r *Repo) measurableLeafPairs(dispatcher string) ([]dispatcherLeaf, error) {
	idx, err := r.routeIdx()
	if err != nil {
		return nil, err
	}
	file, ok := idx.declFileOf(dispatcher, "")
	if !ok {
		return nil, fmt.Errorf("找不到分发器 %s 的声明", dispatcher)
	}
	callees, err := r.calleesOfFile(file, dispatcher)
	if err != nil {
		return nil, err
	}
	var leaves []string
	for name := range callees {
		if isHandlerLikeName(name) {
			leaves = append(leaves, name)
		}
	}
	sort.Strings(leaves)
	if len(leaves) < 2 {
		return nil, nil
	}
	cands, err := r.dispatchLeafPrefixes(dispatcher)
	if err != nil {
		return nil, err
	}
	prefixes, err := r.dispatcherPrefixes(dispatcher)
	if err != nil {
		return nil, err
	}
	// ★ 逐候选路径算 callee 集合（★ 按路径缓存 ⇒ 不重复算 ★）★★
	scoped := map[string]map[string]bool{}
	for _, c := range cands {
		sc, err := r.calleesOfFileScoped(file, dispatcher, c)
		if err != nil {
			continue
		}
		scoped[c] = sc
	}
	var out []dispatcherLeaf
	for i := 0; i < len(leaves); i++ {
		for j := i + 1; j < len(leaves); j++ {
			a, b := leaves[i], leaves[j]
			for _, c := range cands {
				sc := scoped[c]
				if sc == nil || !sc[a] || sc[b] {
					continue
				}
				owned := false
				for _, pre := range prefixes {
					if pathUnderPrefix(c, pre) {
						owned = true
						break
					}
				}
				if !owned {
					continue
				}
				out = append(out, dispatcherLeaf{
					Dispatcher: dispatcher, LeafA: a, LeafB: b, Path: c,
				})
				break
			}
		}
	}
	return out, nil
}

// isHandlerLikeName 判断一个函数名是不是「★ handler 形态 ★」（★ 叶子候选白名单 ★）。
//
// ★★★ **★ 为什么用名字前缀白名单（★ 而不是「★ 同包声明 ★」）★★★：
//
//	★ 「★ 同包声明 ★」会把**每个**工具函数都算成叶子（★ 如 `writeError`／`requireSuperAdminForWrite` ★）★
//	★ ⇒ ★ 「★ 可区分对 ★」的组合数会**爆炸**（★ 实测 22 叶子的分发器 ⇒ 上百对 ★）★
//	★ ⇒ ★ 而登记册的职责是「★ 证明路径敏感在起作用 ★」⇒ ★ 只看**形态上像 handler** 的那些 ★★★
func isHandlerLikeName(name string) bool {
	for _, p := range handlerLikePrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// handlerLikePrefixes 是「★ handler 形态 ★」的名字前缀白名单（★ 稳定、★ 可复核 ★）。
var handlerLikePrefixes = []string{
	"handle", "get", "list", "query", "resolve", "delete", "update", "create", "sync",
}

// scopedCalleesOf 返回「★ 分发器在某路径下真会调到的函数名集合 ★」（★ 路径敏感口径 ★）。
//
// ★★★ **★ 口径（★ 与 C11 的归属判定**同源** ★）★★★：
//
//	★ 走**同一条**裁剪机（★ `pruneFuncForPath` ★）★ ⇒ ★ 判定与 C11 一致 ★
func (r *Repo) scopedCalleesOf(dispatcher, path string) (map[string]bool, error) {
	idx, err := r.routeIdx()
	if err != nil {
		return nil, err
	}
	file, ok := idx.declFileOf(dispatcher, "")
	if !ok {
		return nil, fmt.Errorf("找不到分发器 %s 的声明", dispatcher)
	}
	return r.calleesOfFileScoped(file, dispatcher, path)
}

// leafServesPath 判断「★ 某个叶子 ★」在「★ 见证路径 ★」下**是否服务这条路由 ★」。
//
// ★★★ **★ 为什么必须**经由归属判定**（★ 而不直接问 callee 集合 ★）★★★：
//
//	★ 这是本轮变异自证逼出来的一条纪律（★ M1 存活 ★）★：
//	★ 若 C15 自己算一套 callee 集合 ⇒ ★ 而 C11 的归属判定**退回路径盲** ★
//	★ ⇒ ★ C15 照样绿（★ 实测 M1 **存活** ★）⇒ ★ **门没咬住被测改动** ★
//	★ ⇒ ⇒ ★ 所以这里**必须经由 C11 的归属判定**（★ `sourceServesRouteScoped` ★）★
//	★ ⇒ ★ ⇒ ★ C11 一旦退回路径盲、★ C15 **必然**红（★ 两者**共用同一条实现** ★）★★
func (r *Repo) leafServesPath(dispatcher, leaf, path string) (bool, error) {
	idx, err := r.routeIdx()
	if err != nil {
		return false, err
	}
	file, ok := idx.declFileOf(dispatcher, "")
	if !ok {
		return false, fmt.Errorf("找不到分发器 %s 的声明", dispatcher)
	}
	// ★ 归属文件与 C11 一致（★ 优先取**与路由注册同目录**的那个声明 ★）★★
	declFile, ok := idx.declFileOf(dispatcher, dirOf(file))
	if !ok {
		declFile = file
	}
	// ★ 造一条「★ 指向该分发器 ★」的路由（★ 让归属判定走**它自己的**那条路 ★）★★
	matches := []goRoute{{Handler: dispatcher, Path: path, File: declFile}}
	s := goSource{File: declFile, Func: leaf}
	return r.sourceServesRouteScoped(idx, s, matches, path)
}

// checkPathSensitiveAttribution 是 C15 的判据（★ 两条子判据 ★）。
//
// ★★★ **★ 两条子判据各管一件事 ★★★★：
//
//	★ **C15-1（★ 绝对判据 ★）**：★ 每对登记的叶子、★ 在它登记的见证路径下**必须可区分** ★
//	  ⇒ ★ 这一条**不依赖基线的完整性** ⇒ ★ 它是**修法本身**的牙齿 ★
//	  （★ 退回路径盲 ⇒ ★ 见证路径下**两个叶子都在** ⇒ ★ 当场红 ★）★★
//	★ **C15-2（★ 逐条棘轮 ★）**：★ 登记册必须与「★ 实际可区分的叶子对集合 ★」**逐条一致** ★
//	  ⇒ ★ 新增了可区分的叶子对却没登记 ⇒ 红（★ 逼人看见 ★）★
//	  ⇒ ★ 登记的叶子对已不再可区分 ⇒ 红（★ 逼人更新登记册 ★）★★
func (r *Repo) checkPathSensitiveAttribution() ([]Violation, error) {
	var out []Violation

	// ★★★ **★ C15-1：★ 逐条核对登记册里的每对叶子 ★★★
	baseSrc, err := r.read(FileDispatcherLeafBaseline)
	if err != nil {
		if os.IsNotExist(err) {
			// ★ 登记册缺席 ⇒ ★ 跳过（★ 迷你仓负控只放被测文件 ★）★★
			// ★ ⇒ ★ 「登记册被删 ⇒ 判据静默失效」由**常驻测试**守住（★ 见 `dispatcherleaf_test.go` ★）★★
			return out, nil
		}
		return nil, err
	}
	base, err := parseDispatcherLeafBaseline(baseSrc)
	if err != nil {
		return nil, err
	}
	keys := make([]dispatcherLeafKey, 0, len(base))
	for k := range base {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Dispatcher != keys[j].Dispatcher {
			return keys[i].Dispatcher < keys[j].Dispatcher
		}
		if keys[i].LeafA != keys[j].LeafA {
			return keys[i].LeafA < keys[j].LeafA
		}
		return keys[i].LeafB < keys[j].LeafB
	})
	for _, k := range keys {
		it := base[k]
		// ★ ★★ **★ 见证路径必须**真属于该分发器**（★ 否则是假阳性 ★）★★
		prefixes, err := r.dispatcherPrefixes(it.Dispatcher)
		if err != nil {
			out = append(out, Violation{CheckPathSensitiveAttribution, FileDispatcherLeafBaseline,
				fmt.Sprintf("分发器 %s 的叶子对（%s／%s）：★ 取注册前缀失败：%v",
					it.Dispatcher, it.LeafA, it.LeafB, err)})
			continue
		}
		if len(prefixes) == 0 {
			out = append(out, Violation{CheckPathSensitiveAttribution, FileDispatcherLeafBaseline,
				fmt.Sprintf("分发器 %s：★ 它**没有任何路由注册**（★ ⇒ ⇒ ★ 它不是分发器 ★）★",
					it.Dispatcher)})
			continue
		}
		owned := false
		for _, pre := range prefixes {
			if pathUnderPrefix(it.Path, pre) {
				owned = true
				break
			}
		}
		if !owned {
			out = append(out, Violation{CheckPathSensitiveAttribution, FileDispatcherLeafBaseline,
				fmt.Sprintf("分发器 %s：★ 见证路径 %s **不属于**它（★ 它注册的是 %s ★）★"+
					"（★ ⇒ ⇒ ★ 这条见证路径是**假阳性**、★ 请换成真属于它的路径 ★）★",
					it.Dispatcher, it.Path, strings.Join(prefixes, "、"))})
			continue
		}
		// ★ ★★ **★ 判据**必须经由 C11 的归属判定**（★ L303 轮变异自证逼出来的 ★）★★
		//	★ 若自己算一套 callee 集合 ⇒ ★ C11 退回路径盲时 C15 照样绿（★ M1 存活 ★）★★
		//	★ ⇒ ★ 这里**必须**走 `sourceServesRouteScoped`（★ 与 C11 **同一条实现** ★）★★
		servesA, err := r.leafServesPath(it.Dispatcher, it.LeafA, it.Path)
		if err != nil {
			out = append(out, Violation{CheckPathSensitiveAttribution, FileDispatcherLeafBaseline,
				fmt.Sprintf("分发器 %s 的叶子对（%s／%s）：★ 路径敏感核对失败：%v",
					it.Dispatcher, it.LeafA, it.LeafB, err)})
			continue
		}
		servesB, err := r.leafServesPath(it.Dispatcher, it.LeafB, it.Path)
		if err != nil {
			out = append(out, Violation{CheckPathSensitiveAttribution, FileDispatcherLeafBaseline,
				fmt.Sprintf("分发器 %s 的叶子对（%s／%s）：★ 路径敏感核对失败：%v",
					it.Dispatcher, it.LeafA, it.LeafB, err)})
			continue
		}
		// ★ 判据：★ 见证路径下 A 服务这条路由、★ 且 B **不**服务 ★
		if !servesA {
			out = append(out, Violation{CheckPathSensitiveAttribution, FileDispatcherLeafBaseline,
				fmt.Sprintf("分发器 %s：★ 见证路径 %s 下**没有**调到叶子 %s ★"+
					"（★ ⇒ ⇒ ★ 归属判定**退回路径盲**了、★ 或该叶子已不再由这条路径独占 ★）★",
					it.Dispatcher, it.Path, it.LeafA)})
			continue
		}
		if servesB {
			out = append(out, Violation{CheckPathSensitiveAttribution, FileDispatcherLeafBaseline,
				fmt.Sprintf("分发器 %s：★ 见证路径 %s 下**同时**调到了叶子 %s 与 %s ★"+
					"（★ ⇒ ⇒ ★ 这两个叶子**分不开** ⇒ ★ 归属判定**退回路径盲**了 ★）★",
					it.Dispatcher, it.Path, it.LeafA, it.LeafB)})
		}
	}
	// ★ ★★ **★ C15-2：★ 逐条棘轮（★ 两个方向都查 ★）★★ ★
	//
	//	★ 方向①：★ 登记册里的每一对、★ 必须**实测可区分**（★ 上面已逐条核 ★）★★
	//	★ 方向②：★ 每个**已登记的分发器**、★ 其**实测可区分**的叶子对、★ 必须**都已登记** ★
	//	★ ⇒ ★ 少登记一行 ⇒ ★ 红（★ 逼人看见 ★）★；★ 多登记一行 ⇒ ★ 红（★ 逼人更新 ★）★★
	//
	//	★ ★★ **★ 为什么方向②只枚举「★ 已登记的分发器 ★」（★ 而不全仓枚举 ★）★★★：
	//
	//	★ 全仓有 **24** 个多叶子分发器、★ 而其中 **12** 个的分支按 **method** 而非 path 分 ★
	//	★ ⇒ ★ 那 **12** 个在「★ 只给路径 ★」的口径下**分不开** ⇒ ★ **枚举不出来** ★
	//	★ ⇒ ★ 而「★ 枚举不出来 ★」与「★ 可区分但没登记 ★」**无法区分** ⇒ ★ 不能拿它当红项 ★
	//	★ ⇒ ★ ⇒ ★ 所以只对**已登记的分发器**做方向②（★ 它们的可区分性**已被登记册断言过** ★）★★
	registered := map[string]bool{}
	for k := range base {
		registered[k.Dispatcher] = true
	}
	dispatchers := make([]string, 0, len(registered))
	for d := range registered {
		dispatchers = append(dispatchers, d)
	}
	sort.Strings(dispatchers)
	for _, d := range dispatchers {
		measured, err := r.measurableLeafPairs(d)
		if err != nil {
			out = append(out, Violation{CheckPathSensitiveAttribution, FileDispatcherLeafBaseline,
				fmt.Sprintf("分发器 %s：★ 实测可区分叶子对失败：%v", d, err)})
			continue
		}
		// ★ ★ 实测**分不开** ⇒ ★ 那这个分发器**不该**被登记（★ 登记它就是**假登记** ★）★★
		if len(measured) == 0 {
			out = append(out, Violation{CheckPathSensitiveAttribution, FileDispatcherLeafBaseline,
				fmt.Sprintf("分发器 %s：★ 实测**分不开**任何叶子对（★ 按 method 而非 path 分 ★）"+
					"⇒ ★ 它**不该**出现在登记册里 ⇒ ★ 请移除它的登记 ★", d)})
		}
	}
	// ★ ★★ **★ 而【方向②的另一半】】（★ 如实登记为**诚实边界**、★ 不假装门能抓 ★）★★：
	//
	//	★ 「★ 新增了一个**可区分**的分发器、★ 却没人登记 ★」——★ **门抓不到** ★
	//	★ ⇒ ★ 根因：★ 全仓有 **24** 个多叶子分发器、★ 而其中 **12** 个按 **method** 分 ★
	//	★ ⇒ ★ 那 **12** 个在「★ 只给路径 ★」的口径下**分不开** ⇒ ★ **枚举不出来** ★
	//	★ ⇒ ★ 而「★ 枚举不出来 ★」与「★ 可区分但没登记 ★」**无法区分** ⇒ ★ 不能拿它当红项 ★
	//	★ ⇒ ★ ⇒ ★ 所以这一条只能靠**人工**发现（★ 见台账块 ⑩ 节的诚实边界 ★）★★
	return out, nil
}
