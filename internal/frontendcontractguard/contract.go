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
// ★★ **C9／C11：★ 「按端点」的通用契约门（★ L222 轮新增 C9、★ L224 轮新增 C11 ★）★★
//
//	★ C1–C8 是**逐个手写**的具体契约点（★ 执行状态集／pending_unknown 类型／… ★）
//	★ C9／C11 是**按端点**登记的通用形态：
//	  ★ **C9（字段层）**：★ 前端声明的字段必须落在 Go 的响应形状里 ★
//	    ★ ① 必填字段 ⊆ Go 的**必然返回**键集（★ 否则运行时恒 undefined ★）
//	    ★ ② （必填 ＋ 可选）\ 死字段豁免 ⊆ Go 的**可能返回**键集（★ 死声明 ★）
//	  ★ **C11（归属层）**：★ 登记的端点路径必须真的由登记的 Go 函数响应 ★
//	    ★ ① 路径必须在 Go 的路由注册表里（★ AST 级提取 ★）
//	    ★ ② 登记的 Go 函数必须是该路由的 handler、★ 或被它直接调用 ★
//
// ★★ **★ 为什么「真源只能有一份」（★ L224 轮的核心决定 ★）★★：
//
//	★ 旧形态（★ L222–L223 轮 ★）：★ 登记里有一份**手写的 Go 顶层键集** ★
//	★ ⇒ ★ 那份键集与 Go 源码**是两份真源** ⇒ ★ 必然漂 ★
//	★ ⇒ ⇒ ★ L222 轮实测抓到：★ 那份手写键集**照抄了自动提取的错误**（★ 嵌套键当顶层键 ★）
//	★ ⇒ ⇒ ★ **把一处真漂移包庇成了「契约一致」** ★
//	★ ⇒ ⇒ ★ L224 轮**删掉手写键集** ⇒ ★ Go 源码**自己**就是唯一真源 ★
//	★ ⇒ ⇒ ★ 同时 C10（★ 「登记的键集 vs 源码」★）**随之删除** ——
//	  ★ 它要靠**第二份真源**才能工作、★ 与真源归一**互斥** ★
//	★ ⇒ ⇒ ★ 删掉它的**唯一净损失**是「Go 新增一个键 ⇒ 红」★
//	  ★ ⇒ ★ 那是**无害方向**（★ 前端没声明它、★ 运行时也不受影响 ★）★
//	★ ⇒ ⇒ ★ **危险方向一个没丢**（★ 全部由 C9 抓住 ★）：
//	  ★ Go 删掉／改名一个前端声明了的键 ⇒ ★ C9 规则②红（★ 死声明 ★）★
//	  ★ Go 把某键从「必然」改成「条件」⇒ ★ C9 规则①红（★ 前端把它声明成必填 ★）★★
//
// ★★ **诚实边界（★ 不许把「不判」读成「对」）★★
//
//	★ ① 本门用**行级正则**提取常量与类型（★ 非 AST ★）⇒ ★ 只能覆盖
//	  「字面量数组常量」与「简单字段类型」两种形态 ⇒ ★ 复杂表达式不在视野内。
//	★ ② 本门判的是「**集合/类型是否一致**」⇒ ★ 判不了「语义是否被正确使用」
//	  （★ 例如前端把 `danger_level` 声明对了、但渲染时仍拿它当字符串比较 ★
//	  ⇒ ★★ 那类要靠前端判据与人工核对 ★★）。
//	★ ③ 本门只覆盖**已在本轮登记并修复**的契约点 ⇒ ★ 不是全仓契约的完备性证明。
//	★ ④ C9／C11 只登记了**十一个端点**（★ 逐条人工核对过 ★）⇒ ★★ 其余端点**未覆盖** ★★
//	  ⇒ ★ 「已登记的十一条一致」**不等于**「全仓一致」★★（★ 别把局部绿灯当全绿 ★）
//	★ ⑤ C11 的路由表只认 net/http `ServeMux` 与 Echo 两种注册形态（★ 其它框架不在视野内 ★）
//	  ⇒ ★ 动态路径（★ 前缀是函数入参 ★）**不入表** ⇒ ★ 「不在表里」**不等于**「端点不存在」 ★
package frontendcontractguard

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Repo 指向仓根（★ 判据全部按相对路径读文件 ★）。
type Repo struct {
	Root string
	// routes 是**全仓路由注册表**（★ 每个 Repo 实例构建一次、★ 缓存在实例上 ★）。
	//
	// ★ **为什么缓存在实例上而不是全局**（★ L224 轮的设计决定 ★）：
	//
	//	★ 全局缓存会让**负控的临时仓**读到**上一个仓的路由表** ⇒ ★ 变异看不见 ⇒ ★ 负控失灵 ★
	//	★ ⇒ ⇒ ★ 缓存在实例上：★ 不同仓根互不干扰、★ 同一实例内只建一次 ★
	routes *goRouteIndex
	// pkgs 是**包级源码索引**缓存（★ 目录 ⇒ 索引 ★）。
	//
	// ★ **按目录缓存的理由**：★ 同一个包的多个端点共用一份索引 ⇒ ★
	//   ★ 避免每个端点都重读全包（★ admin 包有几十个文件 ★）★
	pkgs map[string]*goPkgIndex
	// files 是**文件内容缓存**（★ 相对路径 ⇒ 源码 ★）。
	//
	// ★ **为什么需要它（★ L257 轮 ★）**：★ 「来源宇宙」判定要把**每条路由**
	//   × **每个来源**问一遍「你服务这条路由吗」⇒ ★ 而每次问都要读一次 handler 的文件 ⇒ ★
	//   ★ ⇒ ★ 实测 95 条路由 × 91 个来源 ＝ 8,645 次**重复读同一批文件** ⇒ ★
	//   ★ ⇒ ★ 缓存到实例上 ⇒ ★ 实测从 13s 降到亚秒级 ★
	//
	// ★ **为什么缓存在实例上、★ 而不是全局**（★ 沿 L224 轮那条设计决定 ★）：
	//	★ 全局缓存会让**负控的临时仓**读到**上一个仓的文件** ⇒ ★ 变异看不见 ⇒ ★ 负控失灵 ★
	//	★ ⇒ ⇒ ★ 每条负控都用 `NewRepo(root)` 新建实例 ⇒ ★ 实例内缓存**互不干扰** ★
	files map[string]string
	// callees 是「**文件 × 被调函数** ⇒ 它直接调用到的函数名集合」缓存。
	//
	// ★ **为什么要缓存这一层（★ L257 轮 ★）**：★ 光缓存文件内容**不够** ⇒ ★
	//   ★ 因为每次问都要**重新解析一遍 AST** ⇒ ★ 8,645 次解析 ⇒ ★ 还是慢 ★
	//   ★ ⇒ ★ 把「一次解析、多次复用」的结果缓存下来 ⇒ ★ 才有亚秒级 ★
	callees map[string]map[string]bool
	// calleesScoped 是「**文件 × 被调函数 × 请求路径** ⇒ 该路径下真会执行的直接调用」缓存。
	//
	// ★ **为什么要这一层（★ L303 轮 ★）**：★ 路径敏感的归属判定（★ `sourceServesRouteScoped` ★）
	//   ★ 要问「★ handler 在**这条路径下**调了谁 ★」⇒ ★ 而这问的是「★ 裁剪后的函数体 ★」
	//   ★ ⇒ ★ 每次问都要**重新解析一遍 AST ＋ 重新裁剪一遍** ⇒ ★ **慢** ★
	//   ★ ⇒ ★ 把「一次解析 ＋ 一次裁剪、多次复用」的结果缓存下来 ★
	//
	// ★ **为什么键里要带路径（★ 不能只按「文件 × 函数」★）**：★
	//	★ 同一个 handler 在**不同路径**下裁剪出的 callee 集合**不同** ★
	//	★ ⇒ ★ 只按「文件 × 函数」缓存 ⇒ ★ 后一条路径会读到**前一条路径**的结果 ★
	//	★ ⇒ ★ ⇒ ★ **归属判定会用错分支** ⇒ ★ ⇒ ★ **假绿／假红** ★
	//	★ ⇒ ⇒ ★ 键＝**文件 × 函数 × 路径** ★
	//
	// ★ **为什么空路径要另设键（★ 不复用原键 ★）**：★
	//	★ 空路径＝**路径盲**口径（★ 全函数体 ★）★ 它与任何**具体路径**的口径**都不同** ★
	//	★ ⇒ ★ 若复用同一个键 ⇒ ★ 会互相覆盖 ⇒ ★ ⇒ ★ **口径串味** ★
	calleesScoped map[string]map[string]bool
	// fePaths 是「★ 前端 API 目录里出现的全部路径字面量 ★」缓存（★ 按实例 ★）。
	//
	// ★ **为什么要缓存这一层（★ L303 轮 ★）**：★ C15 的棘轮子判据要**枚举候选见证路径** ★
	//   ★ ⇒ ★ 而候选来自前端源码 ⇒ ★ 每次都重扫目录就是**重复 IO** ★
	//   ★ ⇒ ★ 缓存到实例上 ⇒ ★ 一次扫描、多次复用 ★
	fePaths []string
	// serving 是「**来源宇宙签名 × 路径** ⇒ 真服务这条路径的全部来源」缓存。
	//
	// ★ **为什么要缓存这一层（★ L257 轮实测 ★）**：★ 一次 C11 判定要问
	//   「**95 条路径 × 91 个来源**」＝ 8,645 次归属核对 ⇒ ★ 而负控常常连着判定两次
	//   （★ 基线 ＋ 变异 ★）⇒ ★ ⇒ ★ **同一实例内重复算一遍** ⇒ ★ 实测 CPU +11% ★
	//   ★ ⇒ ★ ⇒ ★ 缓存到实例上 ⇒ ★ 第二次判定几乎免费 ★
	//
	// ★ **为什么键里要带「宇宙签名」（★ 不能只按路径 ★）**：★ 宇宙一变、★ 归属集合就可能变 ★
	//   ★ ⇒ ★ 只按路径缓存 ⇒ ★ 换宇宙后读到**旧宇宙**的结果 ⇒ ★ ⇒ ★ **负控会失灵** ★
	//   ★ ⇒ ⇒ ★ 键＝**宇宙签名 ＋ 路径** ★
	serving map[string][]goSource
}

// NewRepo 返回以 root 为仓根的门实例。
func NewRepo(root string) *Repo { return &Repo{Root: root} }

// pkgIndex 取一个包的源码索引（★ 按目录缓存、★ 每个 Repo 实例内只建一次 ★）。
func (r *Repo) pkgIndex(dir string) (*goPkgIndex, error) {
	if r.pkgs == nil {
		r.pkgs = map[string]*goPkgIndex{}
	}
	if idx, ok := r.pkgs[dir]; ok {
		return idx, nil
	}
	idx, err := newGoPkgIndex(r.Root, dir)
	if err != nil {
		return nil, err
	}
	r.pkgs[dir] = idx
	return idx, nil
}

// routeIdx 取全仓的路由注册表（★ 每个 Repo 实例只构建一次 ★）。
func (r *Repo) routeIdx() (*goRouteIndex, error) {
	if r.routes != nil {
		return r.routes, nil
	}
	idx, err := buildGoRouteIndex(r.Root)
	if err != nil {
		return nil, err
	}
	r.routes = idx
	return idx, nil
}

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
	CheckExecutionStatuses   = "C1-execution-statuses"
	CheckPendingUnknownType  = "C2-pending-unknown-type"
	CheckCostTrendGroupBys   = "C3-cost-trend-group-bys"
	CheckDangerLevelType     = "C4-danger-level-type"
	CheckKeyWriteMethod      = "C5-key-write-method"
	CheckPayloadKeysParity   = "C6-ops-overview-payload-keys"
	CheckDataPlaneKeys       = "C7-ops-overview-data-plane-keys"
	CheckStatSubShapes       = "C8-ops-overview-stat-shapes"
	CheckEndpointContracts   = "C9-endpoint-contracts"
	CheckEndpointAttribution = "C11-endpoint-attribution"
	CheckContractCoverage    = "C12-contract-coverage-ratchet"
	// ★ C13 是「★ Go 侧形状判不出来 ★」的**覆盖缺口告警**（★ L231 轮 ★）★★
	//
	//	★ Go 侧存在**键名动态写入**（★ `fields[key] = v`／★ `resp["p_"+x] = v` ★）★
	//	★ ⇒ ★ 形状的键集**不完整** ⇒ ★ C9 的两条规则**都不适用** ★
	//	★ ⇒ ⇒ ★ 所以这类端点**必须在登记册里被看见** ⇒ ★ 单独一条判据告警 ★
	//	★ ⇒ ★ **不是「端点有漂移」**、★ 而是「★ 这条端点机器判不了 ★」★★
	CheckEndpointShapeUndecidable = "C13-endpoint-shape-undecidable"
)

// 判据涉及的文件（★ 相对仓根 ★）。
const (
	FileMobileErrorPlaybook = "web-mobile/src/api/errorPlaybook.ts"
	// 桌面端与移动端的 opsOverview 契约文件（★ 同一端点的两端声明 ★）。
	FileDesktopOpsOverview  = "web/src/api/opsOverview.ts"
	FileMobileOpsOverview   = "web-mobile/src/api/opsOverview.ts"
	FileMobileUsageEnhanced = "web-mobile/src/api/usageEnhanced.ts"
	FileMobileModules       = "web-mobile/src/api/modules.ts"
	FileMobileKeys          = "web-mobile/src/api/keys.ts"
	FileDesktopKeys         = "web/src/api/keys.ts"
	FileGoErrorPlaybook     = "domains/errorplaybook/playbook.go"
	FileGoErrorEngine       = "domains/errorplaybook/engine.go"
	FileGoUsageEnhanced     = "admin/usage_enhanced.go"
	FileGoSettingsSpec      = "settings/spec.go"
	FileGoOpsOverview       = "admin/ops_overview.go"
	// ★ C9「端点契约登记表」涉及的前端声明文件（★ 相对仓根 ★）★
	FileDesktopMemora   = "web/src/api/memora.ts"
	FileDesktopProxy    = "web/src/api/proxy.ts"
	FileDesktopTurns    = "web/src/api/turns.ts"
	FileDesktopLogs     = "web/src/api/logs.ts"
	FileDesktopRouting  = "web/src/api/routing.ts"
	FileDesktopTopology = "web/src/api/topology.ts"
	// ★ 移动端共用信封（★ 三个 topology today 端点共用一份声明 ★）★
	FileMobileLiveTopology = "web-mobile/src/api/liveTopology.ts"
	// ★ 移动端自己的 /api/logs 声明（★ 与桌面端**各写一份** ★）
	FileMobileRequestLogs = "web-mobile/src/api/requestLogs.ts"
	// ★ C9/C11 涉及的 Go 真源文件（★ 相对仓根 ★）★
	FileGoMemoraHandlers     = "admin/memora_handlers.go"
	FileGoProxy              = "admin/proxy.go"
	FileGoTurnsFilterOptions = "admin/turns_filter_options.go"
	FileGoLogs               = "admin/logs.go"
	FileGoRouting            = "admin/routing.go"
	FileGoTopologyProviders  = "admin/topology_providers_today.go"
	FileGoTopologyModels     = "admin/topology_models_today.go"
	FileGoTopologyClients    = "admin/topology_clients_today.go"
	// ★ C11 需要的**路由注册文件**（★ C11 的路由表从这里提取 ★）★
	FileGoAdminHandler = "admin/handler.go"
	// ★ L224 轮扩面涉及的前端声明文件（★ 相对仓根 ★）★
	FileDesktopCredentialMonitor = "web/src/api/credential-monitor.ts"
	FileDesktopFormatAnomalies   = "web/src/api/format-anomalies.ts"
	FileDesktopDataInit          = "web/src/api/dataInit.ts"
	FileDesktopSystem            = "web/src/api/system.ts"
	FileDesktopSettings          = "web/src/api/settings.ts"
	FileDesktopRequestAnomalies  = "web/src/api/request-anomalies.ts"
	FileDesktopFreePool          = "web/src/api/free-pool.ts"
	FileDesktopPromptInjection   = "web/src/api/promptInjection.ts"
	// ★ L224 轮扩面涉及的 Go 真源文件（★ 相对仓根 ★）★
	FileGoCredentialMonitor     = "admin/credential_monitor.go"
	FileGoCredentialRoutingLog  = "admin/credential_routing_log.go"
	FileGoFormatAnomalies       = "admin/format_anomalies.go"
	FileGoDataLifecycleDataInit = "admin/data_lifecycle_data_init.go"
	FileGoTopologyPlugins       = "admin/topology_plugins.go"
	FileGoTopologyProviderKinds = "admin/topology_provider_kinds.go"
	FileGoMisc                  = "admin/misc.go"
	FileGoBasicConfig           = "admin/basic_config.go"
	FileGoRequestAnomalies      = "admin/request_anomalies.go"
	FileGoPromptInjection       = "admin/prompt_injection_handler.go"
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
	if s, ok := r.files[rel]; ok {
		return s, nil
	}
	b, err := os.ReadFile(filepath.Join(r.Root, rel))
	if err != nil {
		return "", err
	}
	if r.files == nil {
		r.files = map[string]string{}
	}
	r.files[rel] = string(b)
	return string(b), nil
}

// calleesOfFile 返回「某个文件里、★ 某个函数**直接调用到**的函数名集合」（★ 按实例缓存 ★）。
//
// ★★★ **★ 为什么缓存这一层（★ L257 轮实测 ★）★★★：
//
//	★ 「来源宇宙」判定要问「**你服务这条路由吗**」⇒ ★ 而这问的是「handler 有没有直接调用你」★
//	★ ⇒ ★ 同一份文件、★ 同一个 handler、★ 会被问成百上千次 ⇒ ★
//	★ ⇒ ★ 不缓存 ⇒ ★ 8,645 次**重复解析** ⇒ ★ 实测 13s ⇒ ★
//	★ ⇒ ★ 缓存 ⇒ ★ 每对（文件 × 函数）只解析一次 ⇒ ★ ⇒ ★ **亚秒级** ★
//
// ★ **缓存键为什么要带 caller（★ 一个文件里有很多函数 ★）**：★ 同一文件里不同函数调的 callee 不同 ★
func (r *Repo) calleesOfFile(file, caller string) (map[string]bool, error) {
	key := file + "\x00" + caller
	if m, ok := r.callees[key]; ok {
		return m, nil
	}
	src, err := r.read(file)
	if err != nil {
		return nil, err
	}
	m := calleesOf(src, caller)
	if r.callees == nil {
		r.callees = map[string]map[string]bool{}
	}
	r.callees[key] = m
	return m, nil
}

// calleesOfFileScoped 是「**路径敏感**」的直接调用集合（★ L303 轮 ★）。
//
// ★★★ **★ 口径（★ 与 `calleesOfFile` 的关系 ★）★★★：
//
//	★ `reqPath` 为**空串** ⇒ ★ 走**路径盲**口径（★ 全函数体 ★）★
//	★ `reqPath` **非空** ⇒ ★ 走**路径敏感**口径（★ 按路径裁剪函数体 ★）★
//	★ ⇒ ★ 两者**共用同一个缓存**、★ 但**键不同**（★ 口径不串味 ★）★★
func (r *Repo) calleesOfFileScoped(file, caller, reqPath string) (map[string]bool, error) {
	if reqPath == "" {
		return r.calleesOfFile(file, caller)
	}
	key := file + "\x00" + caller + "\x00" + reqPath
	if m, ok := r.calleesScoped[key]; ok {
		return m, nil
	}
	src, err := r.read(file)
	if err != nil {
		return nil, err
	}
	m := calleesOfScoped(src, caller, pathRequest{path: stripQueryTemplate(reqPath)})
	if r.calleesScoped == nil {
		r.calleesScoped = map[string]map[string]bool{}
	}
	r.calleesScoped[key] = m
	return m, nil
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

// goFuncBody 取 Go 里某个具名函数的函数体文本。
//
// ★★★ **口径（★ 本轮撞出来的坑 ★）★★★：
//
//	★ 只按「`func ` + 名字」找会**漏掉带接收者的函数**（★ 如
//	  `func (h *Handler) queryOpsDataPlaneTables(...)` ★）⇒ ⇒ ★ 第一版就是这么写的
//	  ⇒ ★★ 恰好 `planCostTrend`（★ 无接收者 ★）能用、★ 而带接收者的那个提取不到
//	  ⇒ ★★ **判据「时灵时不灵」比「判据恒红」更危险** ⇒ ★★ 这里改成
//	  ★「正则匹配函数头（★ 接收者可选 ★）＋ **按花括号深度**找体尾（★ 不靠下一个 `func ` ★）」★★。
func goFuncBody(src, funcName string) string {
	re := regexp.MustCompile(`func\s+(?:\([^)]*\)\s*)?` + regexp.QuoteMeta(funcName) + `\s*\(`)
	loc := re.FindStringIndex(src)
	if loc == nil {
		return ""
	}
	open := strings.Index(src[loc[1]:], "{")
	if open < 0 {
		return ""
	}
	open += loc[1]
	depth := 0
	for i := open; i < len(src); i++ {
		switch src[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return src[loc[0] : i+1]
			}
		}
	}
	return ""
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

// stripComments 去掉块注释与行注释（★ 注释里的花括号会干扰 interface 块深度计数 ★）。
func stripComments(src string) string {
	src = regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(src, " ")
	var out []string
	for _, line := range strings.Split(src, "\n") {
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// tsInterfaceFields 取 TS interface 的字段名集合（★ 按花括号深度找块尾 ★）。
func tsInterfaceFields(src, name string) []string {
	clean := stripComments(src)
	re := regexp.MustCompile(`export\s+interface\s+` + regexp.QuoteMeta(name) + `\s*\{`)
	loc := re.FindStringIndex(clean)
	if loc == nil {
		return nil
	}
	depth := 1
	for i := loc[1]; i < len(clean); i++ {
		switch clean[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				var out []string
				for _, m := range tsFieldTypeRE.FindAllStringSubmatch(clean[loc[1]:i], -1) {
					out = append(out, m[1])
				}
				return out
			}
		}
	}
	return nil
}

// goPositionalStructKeys 取 Go 函数体里**结构体位置写法**的第一个字符串字面量。
//
// ★★★ **这个函数的名字与它的真实语义（★ L215 轮实测出来的 ★）★★★：
//
//	★ 旧名是 `goMapLiteralKeys`（★ 「取 map 字面量键」 ★）⇒ ⇒ **那是个误称**：
//	  它的正则 `\{\s*"([A-Za-z_]\w*)"\s*,` 匹配的是「`{` 后面紧跟一个字符串字面量」，
//	  而在 Go 里 `map[string]any{"k": v}` 的键后面是**冒号** ⇒ ★ **压根匹配不到** ★
//	  ⇒ ★ 它真正匹配到的是 `[]tableSpec{{"k", q}, ...}` 这种
//	    **slice-of-struct 的位置写法**（★ 首字段就是键 ★）。
//	★★ **后果（★ 本轮用变异实验坐实 ★）**：★ 真值提取**依赖一个纯偶然的书写形态** ★
//	  ⇒ ★★ 有人把 `{"gateway_instances", q}` 改成**语义完全等价**的
//	    `{key: "gateway_instances", query: q}` ⇒ ⇒ ★★ **C7 当场红**（★ 假红 ★★）
//	    ⇒ ★★ 而且因为负控有「还原后必须复绿」断言 ⇒ ★★ **污染其它所有负控** ★★
//	★★ ⇒ ⇒ **判据「时灵时不灵」比「判据恒红」更危险**（★ L214 轮已记过同族教训 ★）
//	  ⇒ ⇒ **本轮修法**：★ 真值改用**双来源交叉**（★ SQL 表名 ＋ 本函数的结构体位置写法 ★）
//	    ⇒ ★★ 书写形态变了 ⇒ 一个来源失效、另一个仍工作 ⇒ **不再假红** ★★
//	    ⇒ ★★ 而两个来源**不一致** ⇒ ★★ **那本身就是真信号**（★ Go 侧真值改了一处 ★）★★
func goPositionalStructKeys(body string) []string {
	re := regexp.MustCompile(`\{\s*"([A-Za-z_]\w*)"\s*,`)
	var out []string
	for _, m := range re.FindAllStringSubmatch(body, -1) {
		out = append(out, m[1])
	}
	return out
}

// goSQLFromTables 取 Go 函数体里 SQL 的 **FROM 表名**（★ 排除 JOIN 后的表 ★）。
//
// ★★ **为什么要有这个来源（★ 书写形态无关的锚点 ★）★★
//
//	★ 上一条提取器吃的是「结构体位置写法」⇒ ★ 换写法就失效
//	★ 而**表名一定出现在 SQL 的 FROM 里** ⇒ ⇒ ★★ **SQL 是语义锚点、不是书写形态锚点** ★★
//	★ ⇒ ★★ Go 侧无论把 spec 写成位置写法还是具名字段写法、★
//	  无论把 map 写成字面量还是 make+赋值 ⇒ ⇒ ★★ **表名都还在 SQL 里** ★★
//	★ ⇒ ⇒ **这才是「真源」该有的稳定性**。
//
// ★★ **JOIN 的表要排除（★ 否则一对多 JOIN 会多出键 ⇒ 假红 ★）★★：
//
//	★ 只取「FROM 后面紧跟的标识符」⇒ ★ JOIN 后面写的是 JOIN、不是 FROM ⇒ 自然不取
//	★ 但 `FROM a JOIN b` 里 `b` 前是 JOIN ⇒ ★ 本函数靠「FROM 前 24 字节内有无 JOIN」排除它 ★
//
// ★★★ **为什么必须用 AST 而不是纯正则（★ L215 轮用全量预演实测出来的 ★）★★★：
//
//	★ 纯正则扫**整个函数体文本**⇒ ⇒ **英文注释里的散文也被当成 SQL** ★
//	★ 实测（★ 扫 `admin/` 全量 ★）：★ 861 个函数被提取出 358 个「表名」★
//	  ⇒ ★★ 其中 `the` 出现 **102 次**、`a` **22 次**、`public` **49 次**
//	    （★ 全是注释里的 "from the …" ★）★★
//	★ ⇒ ★★ **散文词被当成表名 ⇒ 真值不可用** ★★
//	★ ⇒ ⇒ ★★ **AST 天然区分「代码」与「注释」** ⇒ ★★ 只在**字符串字面量**里找 FROM ★★
//	★ ⇒ ⇒ ★★ 这也是仓内既有范式（★ `scripts/ursmcheck/` 多个门已用 `go/parser` ★）★★
//	★ ⇒ ⇒ **纯标准库、零新依赖** ★。
func goSQLFromTables(src, funcName string) []string {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "", src, 0)
	if err != nil {
		return nil
	}
	var fn *ast.FuncDecl
	for _, decl := range file.Decls {
		if d, ok := decl.(*ast.FuncDecl); ok && d.Name.Name == funcName && d.Body != nil {
			fn = d
			break
		}
	}
	if fn == nil {
		return nil
	}
	re := regexp.MustCompile(`(?i)\bFROM\s+([a-z_][a-z0-9_]*)`)
	var out []string
	seen := map[string]bool{}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		sql, err := strconv.Unquote(lit.Value)
		if err != nil {
			return true
		}
		for _, m := range re.FindAllStringSubmatchIndex(sql, -1) {
			before := m[0] - 24
			if before < 0 {
				before = 0
			}
			if strings.Contains(strings.ToUpper(sql[before:m[0]]), "JOIN") {
				continue
			}
			t := sql[m[2]:m[3]]
			if !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
		return true
	})
	return out
}

// reconcileGoKeySources 对齐两个 Go 侧真值来源。
//
// ★ 返回 (键集, 来源说明, 冲突说明) ★
// ★ 冲突说明非空 ⇒ **两个来源不一致 ⇒ 那本身就是要看见的信号** ⇒ 必须红。
func reconcileGoKeySources(sqlTables, posKeys []string) (keys []string, source, conflict string) {
	switch {
	case len(sqlTables) > 0 && len(posKeys) > 0:
		missing, extra := setEqual(sqlTables, posKeys)
		if len(missing) > 0 || len(extra) > 0 {
			return nil, "双来源交叉", fmt.Sprintf(
				"Go 侧两个真值来源不一致：SQL 表名来源多出 %s；缺少 %s（★ SQL 来源 %v；结构体位置写法来源 %v ★）",
				joinList(extra), joinList(missing), sqlTables, posKeys)
		}
		return sqlTables, "SQL 表名 ＋ 结构体位置写法（双来源一致）", ""
	case len(sqlTables) > 0:
		return sqlTables, "SQL 表名（结构体位置写法来源不可用）", ""
	case len(posKeys) > 0:
		return posKeys, "结构体位置写法（SQL 表名来源不可用）", ""
	default:
		return nil, "", "两个来源都取不到键集"
	}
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
		r.checkPayloadKeysParity,
		r.checkDataPlaneKeys,
		r.checkStatSubShapes,
		r.checkEndpointContracts,
		r.checkEndpointAttribution,
		r.checkContractCoverageRatchet,
		r.checkRouteIndexBlindSpots,
		r.checkPathSensitiveAttribution,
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

// C6：双端 opsOverview 的 payload 键集必须一致。
//
// ★★ 为什么这条判据成立（★ 而不是因为「两端该一样」这句话 ★）：
//
//	★ 同一端点 `/api/admin/ops/overview`、★ 两个独立部署的前端 ⇒ ⇒ 两端各有一份声明
//	★ ⇒ 历史上桌面端那份**12 路里 8 路与 Go 不符**、★ 而移动端那份逐路吻合
//	  ⇒ ⇒ ★★ **两端声明会分叉** ⇒ ⇒ ★★ 唯一能防分叉的办法是**让它们互相对拍** ★★
//	★ ⇒ ★ 键集一致只是**下限**：★ 键名一致但类型不同仍会错 ⇒ ★ 那要靠 C8 与各端自己的判据 ★。
func (r *Repo) checkPayloadKeysParity() ([]Violation, error) {
	desk, err := r.read(FileDesktopOpsOverview)
	if err != nil {
		return nil, err
	}
	mob, err := r.read(FileMobileOpsOverview)
	if err != nil {
		return nil, err
	}
	d := tsInterfaceFields(desk, "OpsOverviewResponse")
	m := tsInterfaceFields(mob, "OpsOverviewResponse")
	if len(d) == 0 || len(m) == 0 {
		return []Violation{{CheckPayloadKeysParity, FileDesktopOpsOverview,
			fmt.Sprintf("提取不到两端的 OpsOverviewResponse 字段集（★ 桌面端 %d 条、移动端 %d 条 ★）", len(d), len(m))}}, nil
	}
	missing, extra := setEqual(d, m)
	if len(missing) == 0 && len(extra) == 0 {
		return nil, nil
	}
	return []Violation{{CheckPayloadKeysParity, FileDesktopOpsOverview,
		fmt.Sprintf("双端 payload 键集不一致：桌面端多出 %s；桌面端缺少 %s（★ 移动端是逐路核对过 Go 的那一份 ★）",
			joinList(missing), joinList(extra))}}, nil
}

// C7：双端的数据面表键集必须一致，★ 且必须等于 Go 的那 6 个表名。
func (r *Repo) checkDataPlaneKeys() ([]Violation, error) {
	desk, err := r.read(FileDesktopOpsOverview)
	if err != nil {
		return nil, err
	}
	mob, err := r.read(FileMobileOpsOverview)
	if err != nil {
		return nil, err
	}
	goSrc, err := r.read(FileGoOpsOverview)
	if err != nil {
		return nil, err
	}
	d, okD := tsStringArray(desk, "OPS_DATA_PLANE_KEYS")
	m, okM := tsStringArray(mob, "OPS_DATA_PLANE_KEYS")
	if !okD || !okM {
		return []Violation{{CheckDataPlaneKeys, FileDesktopOpsOverview,
			fmt.Sprintf("提取不到双端 OPS_DATA_PLANE_KEYS（★ 桌面端 %v、移动端 %v ★）", okD, okM)}}, nil
	}
	body := goFuncBody(goSrc, "queryOpsDataPlaneTables")
	if body == "" {
		return []Violation{{CheckDataPlaneKeys, FileGoOpsOverview,
			"提取不到 Go 的 queryOpsDataPlaneTables 函数体"}}, nil
	}
	// ★★ 双来源交叉（★ L215 轮修 ★）：★★
	//	★ 来源 A：SQL 的 FROM 表名（★ 语义锚点、★ **与书写形态无关** ★）
	//	★ 来源 B：结构体位置写法的首字段（★ 旧行为、★ 吃书写形态 ★）
	//	★ 两来源都在 ⇒ **必须一致**（★ 不一致 ⇒ Go 侧真值改了一处 ⇒ 红 ★）
	//	★ 只有一来源 ⇒ 用它（★ 并在详情里登记来源降级 ★）
	back, source, conflict := reconcileGoKeySources(goSQLFromTables(goSrc, "queryOpsDataPlaneTables"), goPositionalStructKeys(body))
	if conflict != "" {
		return []Violation{{CheckDataPlaneKeys, FileGoOpsOverview, conflict}}, nil
	}
	if len(back) == 0 {
		return []Violation{{CheckDataPlaneKeys, FileGoOpsOverview, "提取不到 Go 的数据面表清单"}}, nil
	}
	var out []Violation
	if missing, extra := setEqual(d, back); len(missing) > 0 || len(extra) > 0 {
		out = append(out, Violation{CheckDataPlaneKeys, FileDesktopOpsOverview,
			fmt.Sprintf("桌面端的数据面表键集与 Go 不一致：多出 %s；缺少 %s（Go 清单：%s；★ Go 侧真值来源：%s ★）",
				joinList(missing), joinList(extra), joinList(back), source)})
	}
	if missing, extra := setEqual(m, back); len(missing) > 0 || len(extra) > 0 {
		out = append(out, Violation{CheckDataPlaneKeys, FileMobileOpsOverview,
			fmt.Sprintf("移动端的数据面表键集与 Go 不一致：多出 %s；缺少 %s（Go 清单：%s；★ Go 侧真值来源：%s ★）",
				joinList(missing), joinList(extra), joinList(back), source)})
	}
	return out, nil
}

// C8：双端的统计子结构键集必须一致（★ fault_stats / download_stats ★）。
func (r *Repo) checkStatSubShapes() ([]Violation, error) {
	desk, err := r.read(FileDesktopOpsOverview)
	if err != nil {
		return nil, err
	}
	mob, err := r.read(FileMobileOpsOverview)
	if err != nil {
		return nil, err
	}
	var out []Violation
	for _, name := range []string{"OpsFaultStats", "OpsDownloadStats"} {
		d := tsInterfaceFields(desk, name)
		m := tsInterfaceFields(mob, name)
		if len(d) == 0 || len(m) == 0 {
			out = append(out, Violation{CheckStatSubShapes, FileDesktopOpsOverview,
				fmt.Sprintf("提取不到双端的 %s 字段集（★ 桌面端 %d 条、移动端 %d 条 ★）", name, len(d), len(m))})
			continue
		}
		if missing, extra := setEqual(d, m); len(missing) > 0 || len(extra) > 0 {
			out = append(out, Violation{CheckStatSubShapes, FileDesktopOpsOverview,
				fmt.Sprintf("%s 双端键集不一致：桌面端多出 %s；缺少 %s", name, joinList(missing), joinList(extra))})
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
