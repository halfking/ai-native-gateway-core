// Package frontendcontractguard 的 C9/C11 判据：★ 「端点契约」 ★。
//
// ★★★ **C9 与 C11 的分工（★ 两个方向各管一件事 ★）★★：
//
//	★ **C9（字段层）**：★ 前端声明的字段 ⇒ 必须落在 Go 的响应形状里 ★
//	★ **C11（归属层）**：★ 登记的端点路径 ⇒ 必须真的由登记的 Go 函数响应 ★
//	★ ⇒ ⇒ **合起来才是闭环**：★
//	  ★ 前端多声明 ⇒ C9 红（★ 承诺了后端没有的能力 ★）
//	  ★ 登记与真实路由脱节 ⇒ C11 红（★ 门在核对一份**没人用的登记** ★）
//
// ★★★ **★ 为什么 C11 不可省（★ L224 轮立项的根因 ★）★★：
//
//	★ 登记里的 Go 真值是「手写的 `文件#函数`」⇒ ★ **没有任何机器判据证明**
//	  ★ 「那个函数真的是这个端点的响应来源」★
//	★ ⇒ ★ 登记可以指向**错误的函数** ⇒ ⇒ ★ 而 C9 照样绿 ⇒ ★★ **假绿** ★★
//	★ ⇒ ⇒ ★ 本文件建出**路由注册表**（★ AST 级 ★）⇒ ★ 端点路径 ⇒ ★ handler ★
//	★ ⇒ ⇒ ★ 「路径 ⇄ 函数」这一对**从此可被机器核对** ★
//
// ★★★ **★ 为什么要把 Go 响应拆成「必然返回」与「条件返回」两段 ★★★：
//
//	★ Go 的响应构造有**两种键来源**（★ AST 天然区分 ★）：
//	  ★ **必然返回**（★ map 字面量／struct tag ⇒ 写出去就有 ★）
//	  ★ **条件返回**（★ `resp["k"] = v` 动态追加 ⇒ 跑到才有 ★）
//	★ ⇒ ⇒ 前端的**必填**字段只能承诺「必然返回」的那部分 ★
//	★ ⇒ ⇒ 而「可能返回」的那部分（★ 必然 ＋ 条件 ★）才允许前端声明成可选 ★
//	★ ⇒ ⇒ **「可选」不等于「豁免」**：★
//	  ★ 可选字段**仍然必须在 Go 的可能键集里**（★ 否则它就是死声明 ★）
//	  ★ **死声明照样要红**（★ 只是要先登记豁免、★ 并在豁免时写清原因 ★）
//
// ★★★ **★ 本轮实测抓到的真漂移（★ 全部靠「顶层语义」才抓到 ★）★★★：
//
//	★ `MemoraStatus.last_error_at`（★ 顶层、★ 必填 ★）：★
//	  ★ Go 侧 `handleMemoraStatus` 的**顶层**根本不返回它 ★
//	  ★ 它只存在于**嵌套**的 `sink` map 与 `security_pattern_sync` block 里 ★
//	  ★ ⇒ ⇒ 上一轮自动提取器**没做深度区分** ⇒ ★ 把它当顶层键收进登记 ★
//	  ★ ⇒ ⇒ ★★ **把一处真漂移包庇成了「契约一致」** ★★
//	★ ⇒ ⇒ **这正是「登记必须被源码验证」（C10）的理由** ★
//
// ★★★ **判据的稳定键（★ 沿 L206 纪律 ★）★★★：
//
//	★ 端点 ID（★ 如 `memora-status` ★）＋ **端点路径**（★ 如 `/api/proxy/status` ★）
//	  ＋ Go 侧 `文件#函数名` ★
//	★ ⇒ ★ 文件增删行不会让任何判据失效 ★⇒ ★ 只有「契约真的变了」才会红 ★
package frontendcontractguard

import (
	"fmt"
	"hash/fnv"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// goSource 是一个 Go 侧的响应来源（★ `文件#函数名` 作稳定键 ★）。
type goSource struct {
	// File 是 Go 文件（★ 相对仓根 ★）。
	File string
	// Func 是响应构造函数名（★ 稳定键 ★）。
	Func string
	// Note 记录形态说明（★ 供人工复核 ★）。
	Note string
}

// routeRef 是「端点路径 ＋ 方法」（★ 稳定键 ★）。
//
// ★★★ **★ 为什么端点路径是稳定键（★ 而「文件#函数」不是 ★）★★★：
//
//	★ 函数改名、★ 文件搬家 ⇒ ★ 「文件#函数」就变了 ⇒ ★ 判据会红 ⇒ ★ 但**契约没变** ★
//	★ ⇒ ⇒ ★ **端点路径**才是「对外契约」本身的标识 ★
//	★ ⇒ ⇒ ★ 路径进登记、★ 函数进登记、★ **两者之间的关系由 C11 核对** ★
type routeRef struct {
	// Path 是端点路径（★ 前端实际请求的路径形态 ★）。
	Path string
	// Method 是 HTTP 方法（★ 空串＝不限方法 ★）。
	Method string
}

// routeSource 是「**一条路由 ⇒ 服务它的来源集合**」的显式配对（★ L256 轮 ★）。
//
// ★★★ **★ 为什么配对要显式写出来（★ 而不能靠「路由 × 来源」笛卡尔积 ★）★★★：
//
//	★ **笛卡尔积**（★ 旧口径 ★）⇒ ★ 每条路由都拿**每个来源**算一遍形状 ★
//	★ ⇒ ⇒ ★ 「**这个来源并不服务这条路由**」的形状**也混了进来** ★
//	★ ⇒ ⇒ ★ 而实测「现状 98 条登记逐条相同」（★ L256 轮 98 条对拍 0 DIFF ★）★
//	★   **不是因为笛卡尔积是对的、★ 而是因为现状恰好是「每个来源都服务至少一条路由」** ★
//	★ ⇒ ⇒ ★ 那是**碰巧对**、★ 不是**结构性对** ★
//	★ ⇒ ⇒ ★ 一旦出现「来源 A 服务 R1／★ 来源 B 只服务 R2」的登记 ⇒ ★
//	★   R1 的形状会混进 B 的键 ⇒ ★ **死声明抓不到**（★ 假阴 ★）★
//
// ★★★ **★ 配对是「声明」、★ 归属是「真源」、★ 机器核对两者（★ 本轮的核心 ★）★★★：
//
//	★ 配对手写（★ 登记层 ★）⇒ ★ 但**不新增第二份真源** ★
//	★ ⇒ ★ 因为它**必须被机器核对**（★ C11 新子判据：★ 声明的配对 ＝ 真实归属 ★）★
//	★ ⇒ ⇒ ★ 「配对写错」当场红、★ 「Go 侧归属变了」当场红 ★
//	★ ⇒ ⇒ ★ 而「**漏配**」的后果也**从静默变显性**（★ 见下 ★）★★
//
// ★★★ **★ 漏配为什么从「静默污染」变成「显性假红」（★ 重要 ★）★★★：
//
//	★ 笛卡尔积下 ⇒ ★ 漏配一个来源 ⇒ ★ 别的来源**顶替**它算形状 ⇒ ★ 形状**看着正常** ★
//	★ ⇒ ⇒ ★ 漏配**静默**（★ 可能假红、★ 也可能假绿 ★）★
//	★ 配对口径下 ⇒ ★ 漏配 ⇒ ★ 那条路由只由**已配对**的来源算形状 ⇒ ★ 形状**变窄** ★
//	★ ⇒ ⇒ ★ 前端的必填字段若只由漏掉的那个来源保证 ⇒ ★ **C9 当场红** ★★
//	★ ⇒ ⇒ ★ 漏配不再静默、★ 而是被**显性暴露**（★ 假红方向、★ 宁可漏判不可假绿 ★）★★
type routeSource struct {
	// Route 是这条配对对应的端点路由（★ 必须出现在同一登记的 Routes 里 ★）。
	Route routeRef
	// Sources 是服务这条路由的 Go 来源（★ 集合必须与真实归属**完全相等** ★）。
	Sources []goSource
}

// deadField 是**已登记的死字段**（★ 前端声明了、★ 但 Go 从不返回 ★）。
//
// ★★★ **为什么要留这个口子（★ 而不是让门直接红 ★）★★★：
//
//	★ `TurnsFilterOptions.api_keys`（★ 后端**不提供**该维度 ★）★
//	★ ⇒ ★ 前端声明它 ⇒ ★ 但**改不改是产品决策**（★ 补后端维度？★ 还是移除两处恒空 UI？★）★
//	★ ⇒ ⇒ **本轮不代 owner 裁决** ⇒ ★ 登记豁免 ＋ 写清原因 ＋ 关联决策项 ★
//
// ★★★ **★ 豁免是单向棘轮（★ 重要 ★）★★★：
//
//	★ 若某天 Go 侧**开始返回**这个字段 ⇒ ★ **豁免立刻失效** ⇒ ★ 门当场红 ★
//	★ ⇒ ★ 「后端补上了」这件事**必须**伴随前端启用 ⇒ ★ 不会被静默遗忘 ★
type deadField struct {
	// Name 是字段名。
	Name string
	// Reason 是豁免原因（★ 必填、★ 供人工复核 ★）。
	Reason string
}

// endpointContract 是一条「前端声明 ⇄ Go 真源」的登记（★ 端点 ID 作稳定键 ★）。
type endpointContract struct {
	// ID 是端点标识（★ 稳定键 ★，★ 不含行号 ★）。
	ID string
	// FrontFile 是前端声明文件（★ 相对仓根 ★）。
	FrontFile string
	// FrontIface 是前端 interface 名。
	FrontIface string
	// Routes 是这条声明服务的端点（★ 路径 ＋ 方法 ★）。
	//
	// ★ ★★ **多个端点的含义（★ 重要 ★）★★：
	//
	//	★ 一个前端 interface **可能服务多个端点**（★ 各自形状不同 ★）★
	//	★ ⇒ ★ 「必然返回」取**交集**（★ 每个端点都保证的才算必然 ★）
	//	★ ⇒ ★ 「可能返回」取**并集**（★ 任一端点会给就算可能 ★）
	Routes []routeRef
	// GoSources 是该端点的 Go 侧响应来源（★ 可有多个 ★）。
	//
	// ★ ★★ **★ 为什么这一项是「手写」而不是「派生」（★ 重要 ★）★★：
	//
	//	★ **子路由分发形态**（★ L224 轮实测撞到 ★）：
	//	  ★ `/api/proxy/nodes/{id}/health-check` 的路由 handler 是 `handleProxyNodes` ★
	//	  ★ 而它是个**分发器**（★ 按 URL 后缀分派 ★）⇒ ★ 真正写响应的是
	//	  ★ `healthCheckProxyNode` ⇒ ★ **从路由表派生出的是错的那个** ★
	//	★ ⇒ ⇒ ★ 所以「哪个函数写真源」**只能人工指定** ★
	//	★ ⇒ ⇒ ★ 但「它是不是这个端点的真源」**由 C11 机器核对** ★
	//	  （★ 要求它是路由 handler 本身、★ 或被它**直接调用** ★）★★
	GoSources []goSource
	// RouteSources 是「路由 ↔ 来源」的**显式配对**（★ L256 轮 ★）。
	//
	// ★ ★★ **缺省规则（★ 只有一条路由 ⇒ 免填 ★）★★：
	//
	//	★ `len(Routes) == 1` ⇒ ★ 缺省＝该路由 ⇒ ★ 全部 `GoSources` ★
	//	★ `len(Routes) >  1` ⇒ ★ **必须**显式列出（★ 由 C11 新子判据核对 ★）
	//	  ⇒ ★ 否则门当场红（★ 提示补配对 ★）
	//
	// ★ ★★ **为什么多路由必须显式（★ 而不能默认笛卡尔积 ★）★★：
	//
	//	★ 笛卡尔积在现状下**碰巧**与配对口径逐字相同（★ 98 条对拍 0 DIFF ★）★
	//	★ ⇒ ⇒ ★ 但那是「每个来源都服务至少一条路由」这个**偶然事实**撑着的 ★
	//	★ ⇒ ⇒ ★ 一旦漏配／错配 ⇒ ★ 笛卡尔积会**静默**用别的来源顶替 ★
	//	★ ⇒ ⇒ ★ 显式配对把这件事变成**机器可核对**的 ★★
	RouteSources []routeSource
	// DeadFields 是已登记的死字段豁免（★ 棘轮：Go 一旦返回它、★ 豁免即失效 ★）。
	DeadFields []deadField
	// Note 是这条契约的说明（★ 供人工复核 ★）。
	Note string
}

// endpointContracts 是本门登记的全部端点（★ 逐条都有来源 ★）。
//
// ★★★ **这批登记的来历（★ L222 轮逐条核实 11 条 MISMATCH_EXTRA 的结果 ★）★★★：
//
//	★ 11 条自动提取的「MISMATCH_EXTRA」⇒ ★ **逐条回读 Go 源码后** ★
//	★ ⇒ **7 条是假阳**（★ Go 侧确实返回、★ 自动提取漏了「动态追加」与「struct 返回」 ★）
//	★ ⇒ **真漂移 5 处**（★ 已在前端侧修掉 ★）：
//	  · `MemoraStatus.ping_latency_ms`（★ 必填、Go 无、★ 全仓零消费 ⇒ 已删 ★）
//	  · `MemoraStatus.last_error_at`（★ 必填、★ **Go 顶层无**（★ 嵌套里有 ★）⇒ 已删 ★）
//	  · `SessionMessagesResponse.hour_start/api_key_prefix/title`（★ 可选、Go 无、★ 零消费 ⇒ 已删 ★）
//	  · `ProxyHealthCheckResult.status_code`（★ 可选、★ **三个端点皆无** ⇒ 已删 ★）
//	  · `TurnsFilterOptions.api_keys`（★ **必填**、Go 无 ⇒ ★ 改可选 ＋ **登记死字段豁免** ★
//	    ⇒ ★★ 「补后端维度 / 移除那两处恒空 UI」⇒ ★★ **owner 决策项、★ 本轮不代裁决** ★★）
//
// ★★★ **★ L224 轮：★ 删掉「手写 Go 键集」这一步（★ 真源归一 ★）★★★：
//
//	★ 旧形态：★ 登记里有一份**手写的 Go 顶层键集**（★ `Expect` ★）★
//	★ ⇒ ★ 那份键集与 Go 源码**是两份真源** ⇒ ★ 必然漂 ⇒ ★ 上一轮还因此**包庇过一处真漂移** ★
//	★ ⇒ ⇒ ★ L224 轮**删掉它** ⇒ ★ Go 源码**自己**就是唯一真源 ★
//	★ ⇒ ⇒ ★ 代价与收益（★ 诚实边界 ★）：
//	  ★ **删掉的能力**：★ 「Go 新增一个键 ⇒ 登记落后 ⇒ 红」★
//	  ★   ⇒ ★ 这是**无害方向**（★ 前端没声明它、★ 运行时也不受影响 ★）★
//	  ★   ⇒ ★ 且它只能靠**第二份真源**（★ 手写基线 ★）才能实现 ⇒ ★ 与真源归一**互斥** ★
//	  ★ **保留下来的能力**：★ 「Go 删掉／改名一个键 ⇒ 红」★（★ 由 C9 抓住 ★）
//	    ★ ★ 以及「Go 把某键从必然改成条件 ⇒ 红」★（★ 由 C9 规则①抓住 ★）
var endpointContracts = []endpointContract{
	{
		ID:         "memora-status",
		FrontFile:  "web/src/api/memora.ts",
		FrontIface: "MemoraStatus",
		Routes: []routeRef{
			{Path: "/api/system/memora-status", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/memora_handlers.go",
			Func: "handleMemoraStatus",
			Note: "map 字面量（必然：enabled/base_url/connected）＋ `resp[\"k\"] = v` 动态追加" +
				"（条件：last_error/sink/sink_paused/security_event_sink/security_pattern_sync）",
		}},
		Note: "★ 嵌套在 sink 里的 last_error_at **不是顶层键** ⇒ ★ 前端顶层同名声明是纯漂移 ★",
	},
	{
		ID:         "session-messages",
		FrontFile:  "web/src/api/memora.ts",
		FrontIface: "SessionMessagesResponse",
		Routes: []routeRef{
			{Path: "/api/system/session-messages/{taskId}", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/memora_handlers.go",
			Func: "handleSessionMessages",
			Note: "单个 map 字面量（★ 十个键全部必然返回 ★）",
		}},
		Note: "★ 原声明的 hour_start／api_key_prefix/title **来自另一个端点**（★ 会话列表 ★）★",
	},
	{
		ID:         "proxy-health-check",
		FrontFile:  "web/src/api/proxy.ts",
		FrontIface: "ProxyHealthCheckResult",
		Routes: []routeRef{
			{Path: "/api/proxy/nodes/{id}/health-check", Method: "POST"},
			{Path: "/api/proxy/health-check-all", Method: "POST"},
			{Path: "/api/proxy/subscriptions/{id}/health-check", Method: "POST"},
		},
		GoSources: []goSource{
			{
				File: "admin/proxy.go",
				Func: "healthCheckProxyNode",
				Note: "两个分支（★ 不可拨号早退 ＋ 正常探测 ★）；error 是动态追加（★ 条件 ★）",
			},
			{
				File: "admin/proxy.go",
				Func: "healthCheckProxySubscription",
				Note: "单个 map 字面量",
			},
			{
				File: "admin/proxy.go",
				Func: "handleProxyHealthCheckAll",
				Note: "单个 map 字面量",
			},
		},
		RouteSources: []routeSource{
			{
				Route:   routeRef{Path: "/api/proxy/nodes/{id}/health-check", Method: "POST"},
				Sources: []goSource{{File: "admin/proxy.go", Func: "healthCheckProxyNode"}},
			},
			{
				Route:   routeRef{Path: "/api/proxy/health-check-all", Method: "POST"},
				Sources: []goSource{{File: "admin/proxy.go", Func: "handleProxyHealthCheckAll"}},
			},
			{
				Route:   routeRef{Path: "/api/proxy/subscriptions/{id}/health-check", Method: "POST"},
				Sources: []goSource{{File: "admin/proxy.go", Func: "healthCheckProxySubscription"}},
			},
		},
		Note: "★ **一份前端声明服务三个端点** ⇒ ★ 「必然」取交集（★ 只有 ok ★）★",
	},
	{
		ID:         "turns-filter-options",
		FrontFile:  "web/src/api/turns.ts",
		FrontIface: "TurnsFilterOptions",
		Routes: []routeRef{
			{Path: "/api/admin/turns/sessions/filter-options", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/turns_filter_options.go",
			Func: "handleTurnsFilterOptions",
			Note: "struct 形态（★ TurnsFilterOptionsResponse 的 json tag ★）",
		}},
		DeadFields: []deadField{{
			Name: "api_keys",
			Reason: "★ 后端不提供该维度（★ TurnsFilterOptionsResponse 只有八个字段 ★）★" +
				" ⇒ ★ 前端两处消费恒空 ⇒ ★ 「补后端维度 / 移除恒空 UI」是 **owner 决策项** ★",
		}},
		Note: "★ 本轮把它从「必填」改成可选 ＋ 登记死字段豁免（★ 豁免是棘轮 ★）★",
	},
	{
		ID:         "logs-root",
		FrontFile:  "web/src/api/logs.ts",
		FrontIface: "RequestLogsResponse",
		Routes: []routeRef{
			{Path: "/api/logs", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/logs.go",
			Func: "handleLogsRoot",
			Note: "★ 路由 handler **自己不写响应**、★ 委托给 listLogs ⇒ ★ 提取器跟随一跳 ★" +
				"；必然：items/count/aggregate/query_window_*/traffic_lane；条件：source/lane",
		}},
		Note: "★ Go 还多返回 query_window_start／query_window_end（★ 前端没声明 ⇒ ★ 不疼 ★）★",
	},
	{
		ID:         "logs-root-mobile",
		FrontFile:  "web-mobile/src/api/requestLogs.ts",
		FrontIface: "RequestLogsResponse",
		Routes: []routeRef{
			{Path: "/api/logs", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/logs.go",
			Func: "handleLogsRoot",
			Note: "★ 与桌面端**同一个 Go 端点**、★ 但**各写一份**声明（★ 移动端是子集 ★）★",
		}},
		Note: "★ 移动端没声明 source／lane／traffic_lane ⇒ ★ 那三个是「条件返回」⇒ ★ 不判 ★",
	},
	{
		ID:         "memora-context",
		FrontFile:  "web/src/api/memora.ts",
		FrontIface: "MemoraContextResponse",
		Routes: []routeRef{
			{Path: "/api/system/memora-context/{taskId}", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/memora_handlers.go",
			Func: "handleMemoraContext",
			Note: "map 字面量（必然 10 个）＋ `resp[\"k\"] = v` 动态追加（条件：extracted_at/facts_search_error/latest_model）",
		}},
		Note: "★ 条件返回的三个字段前端都声明成可选 ⇒ ★ 口径自洽 ★",
	},
	{
		ID:         "proxy-status",
		FrontFile:  "web/src/api/proxy.ts",
		FrontIface: "ProxyStatus",
		Routes: []routeRef{
			{Path: "/api/proxy/status", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/proxy.go",
			Func: "handleProxyStatus",
			Note: "map 字面量（必然 7 个）＋ 动态追加；★ **selected_node／regions 是 if/else 两臂都写**" +
				"⇒ ★ 必然 ★；条件：selection_error／regions_error／warning",
		}},
		Note: "★ selection_error／warning ★ **条件返回** ⇒ ★ 前端曾声明成必填 ⇒ ★ 本轮改为可选 ★",
	},
	{
		ID:         "routing-candidate-binding-reorder",
		FrontFile:  "web/src/api/routing.ts",
		FrontIface: "CandidateBindingReorderResponse",
		Routes: []routeRef{
			{Path: "/api/routing/candidate-bindings/reorder", Method: "PATCH"},
		},
		GoSources: []goSource{{
			File: "admin/routing.go",
			Func: "handleRoutingCandidateBindingReorder",
			Note: "map 字面量（必然：expected_revision/items/message/scope）＋ 条件：canonical_id/raw_model",
		}},
		Note: "★ 条件返回的两个字段前端声明成可选 ⇒ ★ 口径自洽 ★",
	},
	{
		ID:         "topology-providers-today",
		FrontFile:  "web/src/api/topology.ts",
		FrontIface: "TopologyProvidersToday",
		Routes: []routeRef{
			{Path: "/api/admin/topology/providers-today", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/topology_providers_today.go",
			Func: "handleTopologyProvidersToday",
			Note: "★ struct 形态（★ json tag ★）＋ **三条响应路径**（★ 503 降级 ＋ 200 未迁移 ＋ 200 正常 ★）⇒ ★ " +
				"**必然 ＝ 三条路径的交集**（★ day_utc/generated_at/items/rollup_cadence 四个 ★）；★ " +
				"其余七个是**条件返回**（★ degraded/error_code 只在降级路径、★ source_high_watermark/window 带 omitempty、★ " +
				"totals/tenant_scope/window_start_utc 只在正常路径 ★）★",
		}},
		Note: "★ 前端把这十一个键**全声明成可选** ⇒ ★ 前端比后端保守（★ 不疼、★ 但记在案 ★）★",
	},
	{
		ID:         "topology-today-mobile",
		FrontFile:  "web-mobile/src/api/liveTopology.ts",
		FrontIface: "LiveStatsEnvelope",
		Routes: []routeRef{
			{Path: "/api/admin/topology/providers-today", Method: "GET"},
			{Path: "/api/admin/topology/models-today", Method: "GET"},
			{Path: "/api/admin/topology/clients-today", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "admin/topology_providers_today.go",
				Func: "handleTopologyProvidersToday",
				Note: "★ providers-today：**必然只有 4 个**（★ 三条响应路径取交集 ★）、★ 可能 11 个 ★",
			},
			{
				File: "admin/topology_models_today.go",
				Func: "handleTopologyModelsToday",
				Note: "★ models-today：**没有 window_start_utc**、★ 多 total_requests/truncated；★ 必然 6 个 ★",
			},
			{
				File: "admin/topology_clients_today.go",
				Func: "handleTopologyClientsToday",
				Note: "★ clients-today：与 models-today 相同、★ 多 window_start_utc；★ 必然 6 个 ★",
			},
		},
		RouteSources: []routeSource{
			{
				Route:   routeRef{Path: "/api/admin/topology/providers-today", Method: "GET"},
				Sources: []goSource{{File: "admin/topology_providers_today.go", Func: "handleTopologyProvidersToday"}},
			},
			{
				Route:   routeRef{Path: "/api/admin/topology/models-today", Method: "GET"},
				Sources: []goSource{{File: "admin/topology_models_today.go", Func: "handleTopologyModelsToday"}},
			},
			{
				Route:   routeRef{Path: "/api/admin/topology/clients-today", Method: "GET"},
				Sources: []goSource{{File: "admin/topology_clients_today.go", Func: "handleTopologyClientsToday"}},
			},
		},
		Note: "★ **一份前端声明服务三个端点** ⇒ ★ 必然取交集（**三个**：day_utc/generated_at/items ★）、★ " +
			"可能取并集（**十三个** ★）；★ 消费方读 totals 时取的是 providers-today ⇒ ★ 无真 bug ★",
	},
	// ── ★★★ L224 轮扩面：★ 15 条「机器测得零差异」的端点 ★★★ ──
	//
	// ★★★ **★ 这批登记是怎么来的（★ 与前 11 条**不同** ★）★★★：
	//
	//	★ 前 11 条是**逐条人工读 Go 源码**挑出来的 ★
	//	★ ⇒ ★ 本批 15 条是**机器挑出来的**（★ 字段层全量测量 ★）
	//	  ★ 条件：★ **精确路由匹配**（★ handler 自己 owns 响应、★ 不是子路由分发器 ★）
	//	         ＋ Go 形状可提取 ＋ 前端声明可提取 ＋ **零差异** ★
	//	★ ⇒ ★ 人工核对的是**提取器**（★ L223 轮已在 15 个来源上逐字对拍 ★）
	//	  ★ 且本轮新增**黄金对拍测试**（★ 派生形状 vs 手写基线 ★）把提取器钉住 ★
	//	★ ⇒ ⇒ ★ **登记的覆盖面从 11 条扩到 26 条**（★ 而人工核对量**没增加** ★）★★
	{
		ID:         "credential-decisions",
		FrontFile:  "web/src/api/credential-monitor.ts",
		FrontIface: "CredentialDecisionsResponse",
		Routes: []routeRef{
			{Path: "/api/credentials/decisions", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/credential_monitor.go",
			Func: "handleCredentialDecisions",
			Note: "★ 机器挑的候选（★ 精确路由 ＋ 零差异 ★）",
		}},
	},
	{
		ID:         "credential-model-history",
		FrontFile:  "web/src/api/credential-monitor.ts",
		FrontIface: "ModelHistoryResponse",
		Routes: []routeRef{
			{Path: "/api/credentials/model-history", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/credential_monitor.go",
			Func: "handleModelHistory",
			Note: "★ 机器挑的候选（★ 精确路由 ＋ 零差异 ★）",
		}},
	},
	{
		ID:         "credential-routing-log",
		FrontFile:  "web/src/api/credential-monitor.ts",
		FrontIface: "RoutingLogResponse",
		Routes: []routeRef{
			{Path: "/api/credentials/routing-log", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/credential_routing_log.go",
			Func: "handleCredentialRoutingLog",
			Note: "★ 机器挑的候选（★ 精确路由 ＋ 零差异 ★）",
		}},
	},
	{
		ID:         "format-anomalies",
		FrontFile:  "web/src/api/format-anomalies.ts",
		FrontIface: "GetFormatAnomaliesResponse",
		Routes: []routeRef{
			{Path: "/api/admin/format-anomalies", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/format_anomalies.go",
			Func: "handleFormatAnomalies",
			Note: "★ 机器挑的候选（★ 精确路由 ＋ 零差异 ★）",
		}},
	},
	{
		ID:         "format-anomaly-summary",
		FrontFile:  "web/src/api/format-anomalies.ts",
		FrontIface: "GetFormatAnomalySummaryResponse",
		Routes: []routeRef{
			{Path: "/api/admin/format-anomaly-summary", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/format_anomalies.go",
			Func: "handleFormatAnomalySummary",
			Note: "★ 机器挑的候选（★ 精确路由 ＋ 零差异 ★）",
		}},
	},
	{
		ID:         "data-init-catalog",
		FrontFile:  "web/src/api/dataInit.ts",
		FrontIface: "DataInitCatalogResponse",
		Routes: []routeRef{
			{Path: "/api/admin/data-lifecycle/data-init/catalog", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/data_lifecycle_data_init.go",
			Func: "handleDataInitCatalog",
			Note: "★ 机器挑的候选（★ 精确路由 ＋ 零差异 ★）",
		}},
	},
	{
		ID:         "data-init-execute",
		FrontFile:  "web/src/api/dataInit.ts",
		FrontIface: "DataInitExecuteResponse",
		Routes: []routeRef{
			{Path: "/api/admin/data-lifecycle/data-init/execute", Method: "POST"},
		},
		GoSources: []goSource{{
			File: "admin/data_lifecycle_data_init.go",
			Func: "handleDataInitExecute",
			Note: "★ 机器挑的候选（★ 精确路由 ＋ 零差异 ★）",
		}},
	},
	{
		ID:         "data-init-preview",
		FrontFile:  "web/src/api/dataInit.ts",
		FrontIface: "DataInitPreviewResponse",
		Routes: []routeRef{
			{Path: "/api/admin/data-lifecycle/data-init/preview", Method: "POST"},
		},
		GoSources: []goSource{{
			File: "admin/data_lifecycle_data_init.go",
			Func: "handleDataInitPreview",
			Note: "★ 机器挑的候选（★ 精确路由 ＋ 零差异 ★）",
		}},
	},
	{
		ID:         "topology-plugins",
		FrontFile:  "web/src/api/topology.ts",
		FrontIface: "TopologyPlugins",
		Routes: []routeRef{
			{Path: "/api/admin/topology/plugins", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/topology_plugins.go",
			Func: "handleTopologyPlugins",
			Note: "★ 机器挑的候选（★ 精确路由 ＋ 零差异 ★）",
		}},
	},
	{
		ID:         "topology-provider-kinds",
		FrontFile:  "web/src/api/topology.ts",
		FrontIface: "TopologyProviderKinds",
		Routes: []routeRef{
			{Path: "/api/admin/topology/provider-kinds", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/topology_provider_kinds.go",
			Func: "handleTopologyProviderKinds",
			Note: "★ 机器挑的候选（★ 精确路由 ＋ 零差异 ★）",
		}},
	},
	{
		ID:         "background-tasks-status",
		FrontFile:  "web/src/api/system.ts",
		FrontIface: "BackgroundTasksStatus",
		Routes: []routeRef{
			{Path: "/api/system/background-tasks", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/misc.go",
			Func: "handleSystemTasks",
			Note: "★ 机器挑的候选（★ 精确路由 ＋ 零差异 ★）",
		}},
	},
	{
		ID:         "basic-config",
		FrontFile:  "web/src/api/settings.ts",
		FrontIface: "BasicConfigResp",
		Routes: []routeRef{
			{Path: "/api/admin/basic-config", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/basic_config.go",
			Func: "basicConfigGet",
			Note: "★ 机器挑的候选（★ 精确路由 ＋ 零差异 ★）★ 罕见：★ handler 是**包级函数** ★",
		}},
	},
	{
		ID:         "request-anomalies",
		FrontFile:  "web/src/api/request-anomalies.ts",
		FrontIface: "GetRequestAnomaliesResponse",
		Routes: []routeRef{
			{Path: "/api/admin/request-anomalies", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/request_anomalies.go",
			Func: "handleRequestAnomalies",
			Note: "★ 机器挑的候选（★ 精确路由 ＋ 零差异 ★）",
		}},
	},
	{
		ID:         "free-pool-status",
		FrontFile:  "web/src/api/free-pool.ts",
		FrontIface: "FreePoolStatusResponse",
		Routes: []routeRef{
			{Path: "/api/free-pool/status", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/routing.go",
			Func: "handleFreePoolStatus",
			Note: "★ 机器挑的候选（★ 精确路由 ＋ 零差异 ★）",
		}},
	},
	{
		ID:         "prompt-injection-detections",
		FrontFile:  "web/src/api/promptInjection.ts",
		FrontIface: "DetectionListResponse",
		Routes: []routeRef{
			{Path: "/api/admin/prompt-injection/detections", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/prompt_injection_handler.go",
			Func: "handleDetections",
			Note: "★ 机器挑的候选（★ 精确路由 ＋ 零差异 ★）",
		}},
	},

	// ★★★★ **L227 轮扩面：★ 机器挑的 47 条（★ 精确路由 ＋ 零差异 ＋ 非分发器 ＋ 非多形状 ★）** ★★★★
	//
	//	★ **筛选条件全在量具里**（★ `probe_fieldlayer_test.go` ★）：★
	//	★   ① **精确路由匹配**（★ 前端路径 ＝ Go 注册路径、★ 不是前缀挂载 ★）★
	//	★   ② **Go 形状可提取 ＋ 前端声明可提取**（★ 两边都有键集才可比 ★）★
	//	★   ③ **零差异**（★ 必填 ⊆ 必然、★ 必填∪可选 ⊆ 可能 ★）★
	//	★   ④ **不是路径分发器**（★ `dispatch.go` 判据 ★）★
	//	★   ⑤ **不是多形状端点**（★ 一个 handler 有互斥的多种成功形状 ★）★
	//
	//	★ **为什么「零差异」就能直接登记（★ 门自证 ★）**：★
	//	★ 登记之后、★ 门会拿 **Go 真源** 与 **前端声明** 再比一遍 ★
	//	★ ⇒ ★ 登记得对 ⇒ ★ 门绿；★ 登记错了 ⇒ ★ **当场红** ★
	//	★ ⇒ ⇒ ★ 这批登记**不需要逐条人工核对形状**（★ 门自己会核对 ★）★
	//	★ ⇒ ⇒ ★ 人工只需核对「★ 这个 handler 是不是这个端点的真源 ★」（★ 已由④⑤兜住 ★）★★
	{
		ID:         "mobile-candidate-failures-alerts",
		FrontFile:  "web-mobile/src/api/alerts.ts",
		FrontIface: "AlertsResponse",
		Routes: []routeRef{
			{Path: "/api/candidate-failures/alerts"},
		},
		GoSources: []goSource{{
			File: "admin/candidate_failure_handlers.go",
			Func: "listRecentAlerts",
			Note: "★ 必然[count data] ★",
		}},
	},
	{
		ID:         "mobile-auth-captcha",
		FrontFile:  "web-mobile/src/api/auth.ts",
		FrontIface: "CaptchaResponse",
		Routes: []routeRef{
			{Path: "/api/auth/captcha"},
		},
		GoSources: []goSource{{
			File: "admin/auth_captcha.go",
			Func: "handleCaptcha",
			Note: "★ 必然[captcha_id expires_at image required ttl_seconds] ★",
		}},
	},
	{
		ID:         "mobile-credentials-heatmap",
		FrontFile:  "web-mobile/src/api/credentialHeatmap.ts",
		FrontIface: "HeatmapResponse",
		Routes: []routeRef{
			{Path: "/api/credentials/heatmap"},
		},
		GoSources: []goSource{{
			File: "admin/credential_monitor_heatmap.go",
			Func: "handleCredentialHeatmap",
			Note: "★ 必然[credentials meta] ★",
		}},
	},
	{
		ID:         "mobile-credentials-model-toggle",
		FrontFile:  "web-mobile/src/api/credentialWriteOps.ts",
		FrontIface: "ModelToggleResult",
		Routes: []routeRef{
			{Path: "/api/credentials/model-toggle"},
		},
		GoSources: []goSource{{
			File: "admin/credential_monitor.go",
			Func: "handleModelToggle",
			Note: "★ 必然[action available prev_available success]；条件[prev_reason unavailable_reason] ★",
		}},
	},
	{
		ID:         "mobile-credentials-demote",
		FrontFile:  "web-mobile/src/api/credentialWriteOps.ts",
		FrontIface: "SimpleWriteResult",
		Routes: []routeRef{
			{Path: "/api/credentials/demote"},
		},
		GoSources: []goSource{{
			File: "admin/credential_monitor.go",
			Func: "handleDemote",
			Note: "★ 必然[message recover_at success] ★",
		}},
	},
	{
		ID:         "mobile-credentials-promote",
		FrontFile:  "web-mobile/src/api/credentialWriteOps.ts",
		FrontIface: "SimpleWriteResult",
		Routes: []routeRef{
			{Path: "/api/credentials/promote"},
		},
		GoSources: []goSource{{
			File: "admin/credential_monitor.go",
			Func: "handlePromote",
			Note: "★ 必然[message success] ★",
		}},
	},
	{
		ID:         "mobile-credentials-set-concurrency-auto",
		FrontFile:  "web-mobile/src/api/credentialWriteOps.ts",
		FrontIface: "SimpleWriteResult",
		Routes: []routeRef{
			{Path: "/api/credentials/set-concurrency-auto"},
		},
		GoSources: []goSource{{
			File: "admin/credential_monitor.go",
			Func: "handleSetConcurrencyAuto",
			Note: "★ 必然[message success] ★",
		}},
	},
	{
		ID:         "mobile-admin-diagnostics-credential-force-recover",
		FrontFile:  "web-mobile/src/api/credentialsOps.ts",
		FrontIface: "ForceRecoverResult",
		Routes: []routeRef{
			{Path: "/api/admin/diagnostics/credential/force-recover"},
		},
		GoSources: []goSource{{
			File: "admin/diagnostics_credential.go",
			Func: "handleForceRecoverSingle",
			Note: "★ 必然[credential_id key_cache_invalidated key_rotator_reset message steps timestamp triggered] ★",
		}},
	},
	{
		ID:         "mobile-routing-resolve",
		FrontFile:  "web-mobile/src/api/credentialsOps.ts",
		FrontIface: "RoutingResolveResponse",
		Routes: []routeRef{
			{Path: "/api/routing/resolve"},
		},
		GoSources: []goSource{{
			File: "admin/routing.go",
			Func: "handleRoutingResolve",
			Note: "★ 必然[candidates canonical_id canonical_name client_model plan_order raw_models resolution_path]；条件[order_debug plan_order_source reorder_canonical_id reorder_raw_model reorder_revision] ★",
		}},
	},
	{
		ID:         "mobile-credentials-clear-manual-disabled",
		FrontFile:  "web-mobile/src/api/credentialsOps.ts",
		FrontIface: "SetManualDisabledResult",
		Routes: []routeRef{
			{Path: "/api/credentials/clear-manual-disabled"},
		},
		GoSources: []goSource{{
			File: "admin/credential_monitor.go",
			Func: "handleClearManualDisabled",
			Note: "★ 必然[message success] ★",
		}},
	},
	{
		ID:         "mobile-credentials-set-manual-disabled",
		FrontFile:  "web-mobile/src/api/credentialsOps.ts",
		FrontIface: "SetManualDisabledResult",
		Routes: []routeRef{
			{Path: "/api/credentials/set-manual-disabled"},
		},
		GoSources: []goSource{{
			File: "admin/credential_monitor.go",
			Func: "handleSetManualDisabled",
			Note: "★ 必然[message success] ★",
		}},
	},
	{
		ID:         "mobile-admin-system-monitor-stats",
		FrontFile:  "web-mobile/src/api/systemMonitor.ts",
		FrontIface: "SystemMonitorStats",
		Routes: []routeRef{
			{Path: "/api/admin/system-monitor/stats"},
		},
		GoSources: []goSource{{
			File: "admin/systemmonitor_handlers.go",
			Func: "handleSystemMonitorStats",
			Note: "★ 必然[completed_total_1h failed_total_1h in_fallback monitor_concurrency queue_size running_size skipped_total_1h snapshot_at total_tokens_1h] ★",
		}},
	},
	{
		ID:         "admin-users-v2-stats",
		FrontFile:  "web/src/api/admin.ts",
		FrontIface: "UserStats",
		Routes: []routeRef{
			{Path: "/api/admin/users/v2/{id}/stats"},
		},
		GoSources: []goSource{{
			File: "admin/user_usage_stats_v2.go",
			Func: "handleUserStatsV2",
			Note: "★ 必然[daily days degraded key_count kpi pending_since recent_requests source tenant_id top_apps top_keys top_models updated_at user_id username window_end window_start] ★",
		}},
	},
	{
		ID:         "admin-users-v2-usage-summary",
		FrontFile:  "web/src/api/admin.ts",
		FrontIface: "UserUsageSummary",
		Routes: []routeRef{
			{Path: "/api/admin/users/v2/usage-summary"},
		},
		GoSources: []goSource{{
			File: "admin/user_usage_stats_v2.go",
			Func: "handleUserUsageSummaryV2",
			Note: "★ 必然[days degraded items pending_since source updated_at window_end window_start] ★",
		}},
	},
	{
		ID:         "auth-captcha",
		FrontFile:  "web/src/api/auth.ts",
		FrontIface: "CaptchaResponse",
		Routes: []routeRef{
			{Path: "/api/auth/captcha"},
		},
		GoSources: []goSource{{
			File: "admin/auth_captcha.go",
			Func: "handleCaptcha",
			Note: "★ 必然[captcha_id expires_at image required ttl_seconds] ★",
		}},
	},
	{
		ID:         "admin-connection-registry",
		FrontFile:  "web/src/api/connection-registry.ts",
		FrontIface: "ConnectionRegistryListResponse",
		Routes: []routeRef{
			{Path: "/api/admin/connection-registry"},
		},
		GoSources: []goSource{{
			File: "admin/connection_registry.go",
			Func: "handleConnectionRegistryList",
			Note: "★ 必然[capacity closed live live_count] ★",
		}},
	},
	{
		ID:         "credentials-heatmap",
		FrontFile:  "web/src/api/credential-monitor.ts",
		FrontIface: "HeatmapResponse",
		Routes: []routeRef{
			{Path: "/api/credentials/heatmap"},
		},
		GoSources: []goSource{{
			File: "admin/credential_monitor_heatmap.go",
			Func: "handleCredentialHeatmap",
			Note: "★ 必然[credentials meta] ★",
		}},
	},
	{
		ID:         "credentials-model-toggle",
		FrontFile:  "web/src/api/credential-monitor.ts",
		FrontIface: "ModelToggleResponse",
		Routes: []routeRef{
			{Path: "/api/credentials/model-toggle"},
		},
		GoSources: []goSource{{
			File: "admin/credential_monitor.go",
			Func: "handleModelToggle",
			Note: "★ 必然[action available prev_available success]；条件[prev_reason unavailable_reason] ★",
		}},
	},
	{
		ID:         "admin-data-horizon",
		FrontFile:  "web/src/api/dataHorizon.ts",
		FrontIface: "DataHorizonResponse",
		Routes: []routeRef{
			{Path: "/api/admin/data-horizon"},
		},
		GoSources: []goSource{{
			File: "admin/data_horizon.go",
			Func: "handleDataHorizon",
			Note: "★ 必然[// data_horizon] ★",
		}},
	},
	{
		ID:         "free-pool-signup-hub",
		FrontFile:  "web/src/api/free-pool.ts",
		FrontIface: "SignupHubResponse",
		Routes: []routeRef{
			{Path: "/api/free-pool/signup-hub"},
		},
		GoSources: []goSource{{
			File: "admin/free_pool_extra.go",
			Func: "handleFreePoolSignupHub",
			Note: "★ 必然[categories platforms tools workflow] ★",
		}},
	},
	{
		ID:         "admin-logs-body-cache-stats",
		FrontFile:  "web/src/api/logs.ts",
		FrontIface: "BodyCacheStats",
		Routes: []routeRef{
			{Path: "/api/admin/logs/body-cache-stats"},
		},
		GoSources: []goSource{{
			File: "admin/logs_body_cache.go",
			Func: "handleBodyFetchCacheStats",
			Note: "★ 必然[cap evictions hit_rate hits misses size] ★",
		}},
	},
	{
		ID:         "admin-market-compare",
		FrontFile:  "web/src/api/market.ts",
		FrontIface: "MarketCompareResp",
		Routes: []routeRef{
			{Path: "/api/admin/market/compare", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/market_compare.go",
			Func: "handleMarketCompare",
			Note: "★ 必然[available]；条件[error items reason summary] ★",
		}},
	},
	{
		ID:         "admin-market-model-platforms",
		FrontFile:  "web/src/api/market.ts",
		FrontIface: "MarketModelPlatformsResp",
		Routes: []routeRef{
			{Path: "/api/admin/market/model-platforms", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/market_model_platforms.go",
			Func: "handleMarketModelPlatforms",
			Note: "★ 必然[available items]；条件[dimension directory is_dir model reason scope] ★",
		}},
	},
	{
		ID:         "admin-requests-actions",
		FrontFile:  "web/src/api/requestActions.ts",
		FrontIface: "RequestActionsResponse",
		Routes: []routeRef{
			{Path: "/api/admin/requests/{id}/actions"},
		},
		GoSources: []goSource{{
			File: "admin/request_actions.go",
			Func: "handleRequestActions",
			Note: "★ 必然[actions count request_id] ★",
		}},
	},
	{
		ID:         "routing-emergency-repair",
		FrontFile:  "web/src/api/routing.ts",
		FrontIface: "EmergencyRepairResponse",
		Routes: []routeRef{
			{Path: "/api/routing/emergency-repair"},
		},
		GoSources: []goSource{{
			File: "admin/routing.go",
			Func: "handleEmergencyRepair",
			Note: "★ 必然[action actor cmb_available cmb_rows_updated credential_id message node_probe_rows_updated ursm_v2_admin_applied ursm_v2_cleared] ★",
		}},
	},
	{
		ID:         "routing-resolve",
		FrontFile:  "web/src/api/routing.ts",
		FrontIface: "RoutingResolveResponse",
		Routes: []routeRef{
			{Path: "/api/routing/resolve"},
		},
		GoSources: []goSource{{
			File: "admin/routing.go",
			Func: "handleRoutingResolve",
			Note: "★ 必然[candidates canonical_id canonical_name client_model plan_order raw_models resolution_path]；条件[order_debug plan_order_source reorder_canonical_id reorder_raw_model reorder_revision] ★",
		}},
	},
	{
		ID:         "admin-attachments-cleanup-execute",
		FrontFile:  "web/src/api/tuning.ts",
		FrontIface: "AttachmentCleanupExecuteResponse",
		Routes: []routeRef{
			{Path: "/api/admin/attachments/cleanup/execute"},
		},
		GoSources: []goSource{{
			File: "admin/data_lifecycle_attachments.go",
			Func: "handleDataLifecycleAttachmentCleanupExecute",
			Note: "★ 必然[action cleanup_run_id duration_ms filesystem_files older_than_days rows_affected skipped_count triggered_by] ★",
		}},
	},
	{
		ID:         "admin-attachments-cleanup-preview",
		FrontFile:  "web/src/api/tuning.ts",
		FrontIface: "AttachmentCleanupPreviewResponse",
		Routes: []routeRef{
			{Path: "/api/admin/attachments/cleanup/preview"},
		},
		GoSources: []goSource{{
			File: "admin/data_lifecycle_attachments.go",
			Func: "handleDataLifecycleAttachmentCleanupPreview",
			Note: "★ 必然[action affected_records dry_run older_than_days total_bytes] ★",
		}},
	},
	{
		ID:         "admin-attachments-filesystem-cleanup",
		FrontFile:  "web/src/api/tuning.ts",
		FrontIface: "AttachmentFilesystemCleanupResponse",
		Routes: []routeRef{
			{Path: "/api/admin/attachments/filesystem/cleanup"},
		},
		GoSources: []goSource{{
			File: "admin/data_lifecycle_attachments_filesystem.go",
			Func: "handleAttachmentFilesystemCleanup",
			Note: "★ 必然[audit_rows bytes_freed bytes_freed_human cleanup_run_id dry_run files_deleted]；条件[deleted_paths error] ★",
		}},
	},
	{
		ID:         "admin-attachments-filesystem-stats",
		FrontFile:  "web/src/api/tuning.ts",
		FrontIface: "AttachmentFilesystemStats",
		Routes: []routeRef{
			{Path: "/api/admin/attachments/filesystem/stats"},
		},
		GoSources: []goSource{{
			File: "admin/data_lifecycle_attachments_filesystem.go",
			Func: "handleAttachmentFilesystemStats",
			Note: "★ 必然[attachment_dir disk_avail_bytes disk_total_bytes disk_usage_percent disk_used_bytes disk_warning_level oldest_file_time total_files total_size_bytes total_size_human] ★",
		}},
	},
	{
		ID:         "admin-attachments-policy",
		FrontFile:  "web/src/api/tuning.ts",
		FrontIface: "AttachmentPolicyResponse",
		Routes: []routeRef{
			{Path: "/api/admin/attachments/policy"},
		},
		GoSources: []goSource{{
			File: "admin/data_lifecycle_attachments.go",
			Func: "handleDataLifecycleAttachmentPolicy",
			Note: "★ 必然[note policy] ★",
		}},
	},
	{
		ID:         "admin-attachments-stats",
		FrontFile:  "web/src/api/tuning.ts",
		FrontIface: "AttachmentStatsResponse",
		Routes: []routeRef{
			{Path: "/api/admin/attachments/stats"},
		},
		GoSources: []goSource{{
			File: "admin/data_lifecycle_attachments.go",
			Func: "handleDataLifecycleAttachmentStats",
			Note: "★ 必然[breakdown total_bytes total_count] ★",
		}},
	},
	{
		ID:         "admin-data-lifecycle-blobs-cleanup-execute",
		FrontFile:  "web/src/api/tuning.ts",
		FrontIface: "BlobCleanupResponse",
		Routes: []routeRef{
			{Path: "/api/admin/data-lifecycle/blobs/cleanup/execute"},
		},
		GoSources: []goSource{{
			File: "admin/data_lifecycle_blobs.go",
			Func: "handleDataLifecycleBlobCleanupExecute",
			Note: "★ 必然[affected_rows estimated_freed_bytes estimated_freed_human executed outbound_affected request_body_affected started_at]；条件[finished_at warning_message] ★",
		}},
	},
	{
		ID:         "admin-data-lifecycle-blobs-cleanup-preview",
		FrontFile:  "web/src/api/tuning.ts",
		FrontIface: "BlobCleanupResponse",
		Routes: []routeRef{
			{Path: "/api/admin/data-lifecycle/blobs/cleanup/preview"},
		},
		GoSources: []goSource{{
			File: "admin/data_lifecycle_blobs.go",
			Func: "handleDataLifecycleBlobCleanupPreview",
			Note: "★ 必然[affected_rows estimated_freed_bytes estimated_freed_human executed outbound_affected request_body_affected started_at]；条件[finished_at warning_message] ★",
		}},
	},
	{
		ID:         "admin-data-lifecycle-blobs-top",
		FrontFile:  "web/src/api/tuning.ts",
		FrontIface: "BlobTopResponse",
		Routes: []routeRef{
			{Path: "/api/admin/data-lifecycle/blobs/top"},
		},
		GoSources: []goSource{{
			File: "admin/data_lifecycle_blobs.go",
			Func: "handleDataLifecycleBlobTop",
			Note: "★ 必然[collected_at rows total_bytes total_human] ★",
		}},
	},
	{
		ID:         "admin-auto-route-tuning-proposals-generate",
		FrontFile:  "web/src/api/tuning.ts",
		FrontIface: "GenerateProposalsResponse",
		Routes: []routeRef{
			{Path: "/api/admin/auto-route/tuning/proposals/generate", Method: "POST"},
		},
		GoSources: []goSource{{
			File: "admin/auto_route_tuning.go",
			Func: "handleProposalsGenerate",
			Note: "★ 必然[days generated proposals] ★",
		}},
	},
	{
		ID:         "admin-logs-files",
		FrontFile:  "web/src/api/tuning.ts",
		FrontIface: "LogFilesList",
		Routes: []routeRef{
			{Path: "/api/admin/logs/files"},
		},
		GoSources: []goSource{{
			File: "admin/log_management.go",
			Func: "handleLogFiles",
			Note: "★ 必然[dir files total] ★",
		}},
	},
	{
		ID:         "admin-logs-archive",
		FrontFile:  "web/src/api/tuning.ts",
		FrontIface: "LogOpResult",
		Routes: []routeRef{
			{Path: "/api/admin/logs/archive"},
		},
		GoSources: []goSource{{
			File: "admin/log_management.go",
			Func: "handleLogArchive",
			Note: "★ 必然[bytes_freed bytes_freed_human dry_run files_affected]；条件[affected_paths archive_file error] ★",
		}},
	},
	{
		ID:         "admin-logs-cleanup",
		FrontFile:  "web/src/api/tuning.ts",
		FrontIface: "LogOpResult",
		Routes: []routeRef{
			{Path: "/api/admin/logs/cleanup"},
		},
		GoSources: []goSource{{
			File: "admin/log_management.go",
			Func: "handleLogCleanup",
			Note: "★ 必然[bytes_freed bytes_freed_human dry_run files_affected]；条件[affected_paths archive_file error] ★",
		}},
	},
	{
		ID:         "admin-logs-stats",
		FrontFile:  "web/src/api/tuning.ts",
		FrontIface: "LogStats",
		Routes: []routeRef{
			{Path: "/api/admin/logs/stats"},
		},
		GoSources: []goSource{{
			File: "admin/log_management.go",
			Func: "handleLogStats",
			Note: "★ 必然[archive_files archive_size disk_usage_pct exists log_dir newest_mtime oldest_mtime total_files total_size_bytes total_size_human] ★",
		}},
	},
	{
		ID:         "admin-storage-migration-state",
		FrontFile:  "web/src/api/tuning.ts",
		FrontIface: "MigrationStateResponse",
		Routes: []routeRef{
			{Path: "/api/admin/storage/migration-state"},
		},
		GoSources: []goSource{{
			File: "admin/storage_migration.go",
			Func: "handleMigrationState",
			Note: "★ 必然[latest running] ★",
		}},
	},
	{
		ID:         "admin-storage-config-test-path",
		FrontFile:  "web/src/api/tuning.ts",
		FrontIface: "StorageTestPathResult",
		Routes: []routeRef{
			{Path: "/api/admin/storage/config/test-path"},
		},
		GoSources: []goSource{{
			File: "admin/storage_config.go",
			Func: "handleStorageTestPath",
			Note: "★ 必然[abs_path can_create disk_free_bytes disk_total_bytes disk_usage_pct exists message ok path writable] ★",
		}},
	},
	{
		ID:         "admin-data-lifecycle-storage-tables-reindex",
		FrontFile:  "web/src/api/tuning.ts",
		FrontIface: "TableMaintenanceResponse",
		Routes: []routeRef{
			{Path: "/api/admin/data-lifecycle/storage/tables/reindex"},
			{Path: "/api/admin/data-lifecycle/storage/tables/reindex-async"},
		},
		GoSources: []goSource{{
			File: "admin/data_lifecycle_storage.go",
			Func: "handleDataLifecycleTableReindex",
			Note: "★ 必然[duration_ms finished_at message operation reclaimed_pct schema size_after_bytes size_before_bytes size_saved_bytes started_at success table]；条件[async polling_url run_id] ★" +
				"；★ **同步路由与异步路由指向同一个 handler**（★ `admin/handler.go` ★）⇒ ★ 同一份声明服务两条路由 ★",
		}},
		RouteSources: []routeSource{
			{
				Route:   routeRef{Path: "/api/admin/data-lifecycle/storage/tables/reindex"},
				Sources: []goSource{{File: "admin/data_lifecycle_storage.go", Func: "handleDataLifecycleTableReindex"}},
			},
			{
				Route:   routeRef{Path: "/api/admin/data-lifecycle/storage/tables/reindex-async"},
				Sources: []goSource{{File: "admin/data_lifecycle_storage.go", Func: "handleDataLifecycleTableReindex"}},
			},
		},
	},
	{
		ID:         "admin-data-lifecycle-storage-tables-vacuum",
		FrontFile:  "web/src/api/tuning.ts",
		FrontIface: "TableMaintenanceResponse",
		Routes: []routeRef{
			{Path: "/api/admin/data-lifecycle/storage/tables/vacuum"},
			{Path: "/api/admin/data-lifecycle/storage/tables/vacuum-async"},
		},
		GoSources: []goSource{{
			File: "admin/data_lifecycle_storage.go",
			Func: "handleDataLifecycleTableVacuum",
			Note: "★ 必然[duration_ms finished_at message operation reclaimed_pct schema size_after_bytes size_before_bytes size_saved_bytes started_at success table]；条件[async polling_url run_id] ★",
		}},
		RouteSources: []routeSource{
			{
				Route:   routeRef{Path: "/api/admin/data-lifecycle/storage/tables/vacuum"},
				Sources: []goSource{{File: "admin/data_lifecycle_storage.go", Func: "handleDataLifecycleTableVacuum"}},
			},
			{
				Route:   routeRef{Path: "/api/admin/data-lifecycle/storage/tables/vacuum-async"},
				Sources: []goSource{{File: "admin/data_lifecycle_storage.go", Func: "handleDataLifecycleTableVacuum"}},
			},
		},
	},
	{
		ID:         "admin-data-lifecycle-storage-tables-vacuum-full",
		FrontFile:  "web/src/api/tuning.ts",
		FrontIface: "TableMaintenanceResponse",
		Routes: []routeRef{
			{Path: "/api/admin/data-lifecycle/storage/tables/vacuum-full"},
			{Path: "/api/admin/data-lifecycle/storage/tables/vacuum-full-async"},
		},
		GoSources: []goSource{{
			File: "admin/data_lifecycle_storage.go",
			Func: "handleDataLifecycleTableVacuumFull",
			Note: "★ 必然[duration_ms finished_at message operation reclaimed_pct schema size_after_bytes size_before_bytes size_saved_bytes started_at success table]；条件[async polling_url run_id] ★",
		}},
		RouteSources: []routeSource{
			{
				Route:   routeRef{Path: "/api/admin/data-lifecycle/storage/tables/vacuum-full"},
				Sources: []goSource{{File: "admin/data_lifecycle_storage.go", Func: "handleDataLifecycleTableVacuumFull"}},
			},
			{
				Route:   routeRef{Path: "/api/admin/data-lifecycle/storage/tables/vacuum-full-async"},
				Sources: []goSource{{File: "admin/data_lifecycle_storage.go", Func: "handleDataLifecycleTableVacuumFull"}},
			},
		},
	},
	{
		ID:         "admin-auto-route-tuning-accuracy",
		FrontFile:  "web/src/api/tuning.ts",
		FrontIface: "TuningAccuracyResponse",
		Routes: []routeRef{
			{Path: "/api/admin/auto-route/tuning/accuracy"},
		},
		GoSources: []goSource{{
			File: "admin/auto_route_tuning.go",
			Func: "handleAccuracy",
			Note: "★ 必然[breakdown generated_at window_days] ★",
		}},
	},
	{
		ID:         "mobile-auto-route-tuning-proposals",
		FrontFile:  "web-mobile/src/api/autoRouteInsights.ts",
		FrontIface: "TuningProposalsResponse",
		Routes: []routeRef{
			{Path: "/api/admin/auto-route/tuning/proposals", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "admin/auto_route_tuning.go",
				Func: "handleProposals",
				Note: "★ 必然[count filter proposals] ★",
			},
		},
		Note: "★ L231 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★",
	},
	{
		ID:         "mobile-probe-cache-state",
		FrontFile:  "web-mobile/src/api/probeTimelineCache.ts",
		FrontIface: "CacheStateResponse",
		Routes: []routeRef{
			{Path: "/api/admin/probe/cache-state", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "admin/probe_dashboard.go",
				Func: "handleProbeCacheState",
				Note: "★ 必然[count credential_id entries key_prefix model reader] ★",
			},
		},
		Note: "★ L231 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★",
	},
	{
		ID:         "mobile-credentials-routing-log",
		FrontFile:  "web-mobile/src/api/routingLog.ts",
		FrontIface: "RoutingLogResponse",
		Routes: []routeRef{
			{Path: "/api/credentials/routing-log", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "admin/credential_routing_log.go",
				Func: "handleCredentialRoutingLog",
				Note: "★ 必然[entries meta total] ★",
			},
		},
		Note: "★ L231 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★",
	},
	{
		ID:         "mobile-sessions-online",
		FrontFile:  "web-mobile/src/api/sessions.ts",
		FrontIface: "OnlineSessionsResponse",
		Routes: []routeRef{
			{Path: "/api/admin/sessions/online", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "admin/session_online.go",
				Func: "handleSessionsOnline",
				Note: "★ 必然[count has_more next_cursor sessions] ★",
			},
		},
		Note: "★ L231 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★",
	},
	{
		ID:         "mobile-system-monitor-recent-runs",
		FrontFile:  "web-mobile/src/api/systemMonitor.ts",
		FrontIface: "RecentRunsResponse",
		Routes: []routeRef{
			{Path: "/api/admin/system-monitor/recent-runs", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "admin/systemmonitor_handlers.go",
				Func: "handleSystemMonitorRecentRuns",
				Note: "★ 必然[limit runs total] ★",
			},
		},
		Note: "★ L231 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★",
	},
	{
		ID:         "mobile-turns-sessions",
		FrontFile:  "web-mobile/src/api/turnsSessions.ts",
		FrontIface: "TurnsSessionsResponse",
		Routes: []routeRef{
			{Path: "/api/admin/turns/sessions", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "admin/turns_sessions.go",
				Func: "handleTurnsSessions",
				Note: "★ 必然[has_more items next_cursor] ★",
			},
		},
		Note: "★ L231 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★",
	},
	{
		ID:         "admin-approvals-list",
		FrontFile:  "web/src/api/approval.ts",
		FrontIface: "ApprovalListResponse",
		Routes: []routeRef{
			{Path: "/api/admin/approvals", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "api/approval_handler.go",
				Func: "ListApprovals",
				Note: "★ 必然[items page page_size total total_pages] ★",
			},
		},
		Note: "★ L231 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★",
	},
	{
		ID:         "admin-compression-sessions",
		FrontFile:  "web/src/api/compression.ts",
		FrontIface: "CompressionSessionsResponse",
		Routes: []routeRef{
			{Path: "/api/admin/compression/sessions", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "admin/compression_sessions.go",
				Func: "handleCompressionSessions",
				Note: "★ 必然[count items] ★",
			},
		},
		Note: "★ L231 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★",
	},
	{
		ID:         "admin-compression-stats",
		FrontFile:  "web/src/api/compression.ts",
		FrontIface: "CompressionStats",
		Routes: []routeRef{
			{Path: "/api/admin/compression/stats", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "admin/compression_stats.go",
				Func: "handleCompressionStats",
				Note: "★ 必然[compressed_total compression_rate degraded hourly_series strategy_distribution total_requests] ★",
			},
		},
		Note: "★ L231 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★",
	},
	{
		ID:         "maas-public-settings",
		FrontFile:  "web/src/api/maas.ts",
		FrontIface: "MaasPublicSettings",
		Routes: []routeRef{
			{Path: "/api/maas/settings", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "admin/maas_handlers.go",
				Func: "handleMaasPublicSettings",
				Note: "★ 必然[base_credits_per_1m cents_per_credit currency_display] ★",
			},
		},
		Note: "★ L231 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★",
	},
	{
		ID:         "memora-sessions",
		FrontFile:  "web/src/api/memora.ts",
		FrontIface: "MemoraSessionsResponse",
		Routes: []routeRef{
			{Path: "/api/system/memora-sessions", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "admin/memora_handlers.go",
				Func: "handleMemoraSessions",
				Note: "★ 必然[hours no_topic_count no_topic_window sessions topic_count] ★",
			},
		},
		Note: "★ L231 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★",
	},
	{
		ID:         "models-name-mapping-list",
		FrontFile:  "web/src/api/models.ts",
		FrontIface: "ModelNameMappingListResponse",
		Routes: []routeRef{
			{Path: "/api/models/name-mapping", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "admin/model_name_mapping.go",
				Func: "listModelNameMappings",
				Note: "★ 必然[items page page_count page_size total] ★\n★ ★★ **登记的是**叶子**（★ `listModelNameMappings` ★）而不是分发器 ★★：★\n★ 路由 handler 是 `handleModelNameMapping`（★ **路径分发器** ★）⇒ ★ 它自己不写响应 ★\n★ ⇒ ★ 若登记它 ⇒ ★ 门侧取形状**取不到**（★ 「函数体内没有 writeJSON」★）⇒ ★ 假红 ★\n★ ⇒ ★ 登记**真正写响应的那一层** ⇒ ★ C11 的「被直接调用」子判据正好覆盖 ★\n★ ★★ **本条同时验证了「失败信封不参与必然集」这条新判据 ★★：★\n★ 该叶子另有**两处 200 ＋ `error` 键**的失败信封（★ count／list 查询失败 ★）★\n★ ⇒ ★ 若把它们算进「必然返回」的交集 ⇒ ★ 必然集被拉成 `[items total]` ★\n★ ⇒ ★ 前端声明的 `page`／`page_size`／`page_count` 全被误判成「必填越界」⇒ ★ **假阳** ★",
			},
		},
		Note: "★ L231 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★",
	},
	{
		ID:         "admin-node-health-timeline",
		FrontFile:  "web/src/api/node-health.ts",
		FrontIface: "NodeRecoveryTimelineResponse",
		Routes: []routeRef{
			{Path: "/api/admin/node-health/{credential_id}/timeline", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "admin/node_health.go",
				Func: "handleNodeHealthTimeline",
				Note: "★ 必然[credential_id events observation_status] ★",
			},
		},
		Note: "★ L231 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★",
	},
	{
		ID:         "routing-decisions",
		FrontFile:  "web/src/api/routing.ts",
		FrontIface: "DecisionsResponse",
		Routes: []routeRef{
			{Path: "/api/routing/decisions", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "admin/routing.go",
				Func: "handleRoutingDecisions",
				Note: "★ 必然[decisions limit offset total] ★",
			},
		},
		Note: "★ L231 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★",
	},
	{
		ID:         "routing-model-tree",
		FrontFile:  "web/src/api/routing.ts",
		FrontIface: "RoutingModelTreeResponse",
		Routes: []routeRef{
			{Path: "/api/routing/model-tree", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "admin/routing.go",
				Func: "handleRoutingModelTree",
				Note: "★ 必然[featured series unmapped] ★",
			},
		},
		Note: "★ L231 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★",
	},
	{
		ID:         "routing-overview",
		FrontFile:  "web/src/api/routing.ts",
		FrontIface: "RoutingOverviewResponse",
		Routes: []routeRef{
			{Path: "/api/routing/overview", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "admin/routing.go",
				Func: "handleRoutingOverview",
				Note: "★ 必然[featured rows] ★",
			},
		},
		Note: "★ L231 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★",
	},
	{
		ID:         "admin-sessions-catalog",
		FrontFile:  "web/src/api/session.ts",
		FrontIface: "CatalogSessionsResponse",
		Routes: []routeRef{
			{Path: "/api/admin/sessions", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "admin/session_state_handlers.go",
				Func: "handleListSessions",
				Note: "★ 必然[sessions total] ★",
			},
		},
		Note: "★ L231 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★",
	},
	{
		ID:         "topology-clients-today",
		FrontFile:  "web/src/api/topology.ts",
		FrontIface: "TopologyClientsToday",
		Routes: []routeRef{
			{Path: "/api/admin/topology/clients-today", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "admin/topology_clients_today.go",
				Func: "handleTopologyClientsToday",
				Note: "★ 必然[day_utc degraded generated_at items total_requests truncated] ★",
			},
		},
		Note: "★ L231 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★",
	},
	{
		ID:         "topology-models-today",
		FrontFile:  "web/src/api/topology.ts",
		FrontIface: "TopologyModelsToday",
		Routes: []routeRef{
			{Path: "/api/admin/topology/models-today", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "admin/topology_models_today.go",
				Func: "handleTopologyModelsToday",
				Note: "★ 必然[day_utc degraded generated_at items total_requests truncated] ★",
			},
		},
		Note: "★ L231 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★",
	},
	{
		ID:         "attachments-list",
		FrontFile:  "web/src/api/tuning.ts",
		FrontIface: "AttachmentListResponse",
		Routes: []routeRef{
			{Path: "/api/admin/attachments", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "admin/data_lifecycle_attachments.go",
				Func: "handleDataLifecycleAttachments",
				Note: "★ 必然[count items limit offset] ★",
			},
		},
		Note: "★ L231 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★",
	},
	{
		ID:         "usage-by-tenant",
		FrontFile:  "web/src/api/tenants.ts",
		FrontIface: "TenantUsage",
		Routes: []routeRef{
			{Path: "/api/usage/by-tenant", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "admin/usage.go",
				Func: "usageByTenant",
				Note: "★ 必然[tenant_id total_completion_tokens total_cost_usd total_prompt_tokens total_requests unique_applications unique_keys unique_models] ★\n★ ★★ **本条是「局部 struct 类型」那条修复的产物（★ L231 轮 ★）★★：★\n★ Go 侧的响应类型是**函数体内声明**的 `type tenantUsage struct{…}` ★\n★ ⇒ ★ 既有提取器只在**包里**找类型 ⇒ ★ **取不到** ⇒ ★ 形状空 ★\n★ ⇒ ★ 前端 8 个必填字段全被误判成「必填越界 ＋ 死声明」⇒ ★ **假阳** ★",
			},
		},
		Note: "★ L231 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★",
	},
	{
		ID:         "model-integrity-resolve",
		FrontFile:  "web-mobile/src/api/modelIntegrity.ts",
		FrontIface: "ResolveResult",
		Routes: []routeRef{
			{Path: "/api/admin/model-integrity/events/{id}/resolve", Method: "POST"},
		},
		GoSources: []goSource{
			{
				File: "admin/model_integrity.go",
				Func: "handleModelIntegrityResolve",
				Note: "★ 必然[message success] ★\n★ ★★ **本条是**真漂移**（★ 不是假阳 ★）★★：★\n★ Go 侧 `handleModelIntegrityResolve` 返回 `{success, message}` ★\n★ 而前端声明了 `ok?`／`id?`／`resolved?` 三个**永不返回**的键 ★\n★ ⇒ ★ 登记**死字段豁免**（★ 棘轮：★ Go 一旦返回它、★ 豁免即失效 ★）★",
			},
		},
		DeadFields: []deadField{
			{Name: "ok", Reason: "★ 后端只返回 `success`／`message`（★ 不返回 `ok` ★）★ ⇒ ★ 前端**全仓零消费**（★ `IntegrityView.vue` 只 await ★）★ ⇒ ★ 「后端补字段 / 前端删声明」是 **owner 决策项** ★"},
			{Name: "id", Reason: "★ 后端不返回 `id`（★ 端点路径里已有 ★）★ ⇒ ★ 前端**零消费** ★ ⇒ ★ 「后端补字段 / 前端删声明」是 **owner 决策项** ★"},
			{Name: "resolved", Reason: "★ 后端不返回 `resolved`（★ 只返回 `success` ★）★ ⇒ ★ 前端**零消费** ★ ⇒ ★ 「后端补字段 / 前端删声明」是 **owner 决策项** ★"},
		},
		Note: "★ L231 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★",
	},
	// ★★★★ **★ L303 轮扩面登记（★ 3 条 · ★ 同一分发器下的三个兄弟叶子 ★）★★★★：
	//
	//	★ 这三条的来历：★ L292 轮把「★ C11 的归属核对是路径盲的 ★」登记为**扩面天花板** ★
	//	  ★ ⇒ ★ 「★ 一个多叶子分发器、★ 最多只能登记一个叶子 ★」★
	//	  ★ ⇒ ★ 而 `handleModelIntegrity` 恰好是**四叶子**分发器 ★
	//	  ★ ⇒ ★ 桌面端 `web/src/api/integrity.ts` 的**三条**声明因此**一直没人登记** ★
	//
	//	★ ★★ **★ 为什么这三条是「★ 天花板解除的实测证明 ★」★★★：
	//
	//	★ 这三条的 Go 来源**全部是 `handleModelIntegrity` 的兄弟叶子** ★
	//	  ★ ⇒ ★ 而它们的路由**同属一个前缀**（★ `/api/admin/model-integrity/` ★）★
	//	  ★ ⇒ ★ **路径盲口径**下、★ 每个叶子都被判为「★ 服务该分发器的每一条路由 ★」★
	//	  ★ ⇒ ★ ⇒ ★ 三条**互相把对方打成假红** ⇒ ★ **实测必红** ★
	//	  ★ ⇒ ★ ⇒ ★ 而【路径敏感口径】下、★ 每条只在自己的那条路径上被调到 ⇒ ★ 0 违规 ★★
	//
	//	★ ⇒ ★ **这就是「★ 扩面天花板被解除 ★」的机器读数**（★ 而不只是「★ 门还绿 ★」 ★）★★
	//
	//	★ ★★ **零漂移核对（★ 逐条回读 Go 源码 ★）★★：
	//
	//	★ **①** `handleModelIntegrityList` → `{events, count, limit, offset}`
	//	  ★ ↔ 前端 `GetModelIntegrityResponse` ＝ `{events, count, limit, offset}` ⇒ ★ **逐字一致** ★
	//	★ **②** `handleModelIntegritySummary` → `{summaries, count, hours}`
	//	  ★ ↔ 前端 `GetModelIntegritySummaryResponse` ＝ `{summaries, count, hours}` ⇒ ★ **逐字一致** ★
	//	★ **③** `handleModelIntegrityFingerprintDrift` → `{events, count, days}`
	//	  ★ ↔ 前端 `GetModelIntegrityDriftResponse` ＝ `{events, count, days}` ⇒ ★ **逐字一致** ★
	//
	//	★ ⇒ ★ 而**嵌套层**（★ `ModelIntegrityRecord`／★ `ModelIntegritySummary` ★）的 json tag
	//	  ★ 也与前端 interface **逐字一致**（★ 本轮**逐字段**核过 ★）★★
	//
	//	★ ★★ **★ 诚实边界（★ 三条 ★）★★：
	//
	//	★ **①** C9 只判**顶层键** ⇒ ★ 嵌套结构的字段漂移**门抓不到**（★ 既有局限、★ 本轮未改 ★）
	//	★ **②** 路由是**前缀注册**（★ `mux.HandleFunc("/api/admin/model-integrity/", …)` ★）
	//	  ★ ⇒ ★ 路由表里**没有**这三条的精确条目 ⇒ ★ C11 靠**前缀匹配**找到分发器 ★
	//	★ **③** 桌面端第 **4** 个调用点（★ `resolveModelIntegrity` ★）用**内联类型**
	//	  ★ `{ success: boolean; message: string }` ⇒ ★ 现有 TS 提取器只认 `export interface` ⇒ ★ **不可判定** ★
	//	  ★ ⇒ ★ **不登记**（★ 登记它就得先把提取器扩到内联类型 ⇒ ★ 那是另一件事 ★）★★
	{
		ID:         "desktop-model-integrity-events",
		FrontFile:  "web/src/api/integrity.ts",
		FrontIface: "GetModelIntegrityResponse",
		Routes: []routeRef{
			{Path: "/api/admin/model-integrity/events", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/model_integrity.go",
			Func: "handleModelIntegrityList",
			Note: "★ 必然[count events limit offset] ★\n" +
				"★ ★★ **★ 本条是「★ 扩面天花板被解除 ★」的实测之一 ★★★★：★\n" +
				"★ Go 侧它是 `handleModelIntegrity`（★ **四叶子分发器** ★）的一个叶子 ★\n" +
				"★ ⇒ ★ 而同一分发器下的**另两个叶子**（★ summary／★ fingerprint-drift ★）也各自登记了一条 ★\n" +
				"★ ⇒ ★ **三条同属一个分发器** ⇒ ★ 路径盲口径下**必然互相打成假红** ★\n" +
				"★ ⇒ ★ ⇒ ★ 而路径敏感口径下**实测 0 违规** ⇒ ★ **天花板确已解除** ★★",
		}},
		Note: "★ L303 轮扩面登记（★ 逐条回读 Go 源码核对 ⇒ ★ **零漂移** ★）★",
	},
	{
		ID:         "desktop-model-integrity-summary",
		FrontFile:  "web/src/api/integrity.ts",
		FrontIface: "GetModelIntegritySummaryResponse",
		Routes: []routeRef{
			{Path: "/api/admin/model-integrity/summary", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/model_integrity.go",
			Func: "handleModelIntegritySummary",
			Note: "★ 必然[count hours summaries] ★\n" +
				"★ ★★ **★ 本条是「★ 扩面天花板被解除 ★」的实测之二 ★★★★：★\n" +
				"★ Go 侧它是 `handleModelIntegrity`（★ **四叶子分发器** ★）的另一个叶子 ★\n" +
				"★ ⇒ ★ 与上一条**同属一个分发器** ⇒ ★ 路径盲口径下**必然互相打成假红** ★\n" +
				"★ ⇒ ★ ⇒ ★ 而路径敏感口径下**实测 0 违规** ⇒ ★ **天花板确已解除** ★★",
		}},
		Note: "★ L303 轮扩面登记（★ 逐条回读 Go 源码核对 ⇒ ★ **零漂移** ★）★",
	},
	{
		ID:         "desktop-model-integrity-drift",
		FrontFile:  "web/src/api/integrity.ts",
		FrontIface: "GetModelIntegrityDriftResponse",
		Routes: []routeRef{
			{Path: "/api/admin/model-integrity/fingerprint-drift", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/model_integrity.go",
			Func: "handleModelIntegrityFingerprintDrift",
			Note: "★ 必然[count days events] ★\n" +
				"★ ★★ **★ 本条是「★ 扩面天花板被解除 ★」的实测之三 ★★★★：★\n" +
				"★ Go 侧它是 `handleModelIntegrity`（★ **四叶子分发器** ★）的第三个叶子 ★\n" +
				"★ ⇒ ★ 与前两条**同属一个分发器** ⇒ ★ 路径盲口径下**必然互相打成假红** ★\n" +
				"★ ⇒ ★ ⇒ ★ 而路径敏感口径下**实测 0 违规** ⇒ ★ **天花板确已解除** ★★",
		}},
		Note: "★ L303 轮扩面登记（★ 逐条回读 Go 源码核对 ⇒ ★ **零漂移** ★）★",
	},
	{
		ID:         "vendors-credentials-error-detail",
		FrontFile:  "web/src/api/vendor-credential-error.ts",
		FrontIface: "VendorCredentialErrorDetail",
		Routes: []routeRef{
			{Path: "/api/vendors/credentials/{id}/error-detail"},
		},
		GoSources: []goSource{{
			File: "admin/vendor_credential_error_handlers.go",
			Func: "getVendorCredentialErrorDetail",
			Note: "★ 必然[credential credential_id credential_label error_summary hours quality_scores_7d recent_failures since] ★",
		}},
	},
	{
		ID:         "desktop-auto-route-tuning-proposals",
		FrontFile:  "web/src/api/tuning.ts",
		FrontIface: "TuningProposalsResponse",
		Routes: []routeRef{
			{Path: "/api/admin/auto-route/tuning/proposals", Method: "GET"},
		},
		GoSources: []goSource{
			{
				File: "admin/auto_route_tuning.go",
				Func: "handleProposals",
				Note: "★ 必然[count filter proposals] ★",
			},
		},
		Note: "★ L238 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★\n" +
			"★ ★★ **与移动端那份同名声明并存**（★ `web-mobile/src/api/autoRouteInsights.ts::TuningProposalsResponse` ★）★★：★\n" +
			"★ 两份声明的键集**逐字相同**（★ `[proposals, count, filter]` ★）、★ Go 真源**同一个**（★ `handleProposals` ★）★\n" +
			"★ ⇒ ★ 两个端点 ID、★ 两份登记（★ **不是重复登记**、★ 是**两份前端声明各自被覆盖** ★）★",
	},
	{
		ID:         "usage-trend-models",
		FrontFile:  "web/src/api/usage.ts",
		FrontIface: "UsageTrendModelsResponse",
		Routes: []routeRef{
			{Path: "/api/admin/usage/v2/trend-models", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/usage_trend_v2.go",
			Func: "handleUsageTrendV2",
			Note: "★ 按路径裁剪后 必然[degraded end models source start]；条件[degraded_reason hint missing_view] ★",
		}},
		Note: "★ L242 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★\n" +
			"★ ★★ **本条是「门侧按路径裁剪」的第一个**受益者** ★★：★\n" +
			"★ Go 侧 `handleUsageTrendV2` 是**路径分发器**（★ 按 URL 后缀分派 trend-models／trend-series ★）★\n" +
			"★ ⇒ ★ **全量函数体的形状是两条路径的并集** ⇒ ★ 用它判本端点 ⇒ ★ 形状**过宽** ★\n" +
			"★ ⇒ ★ ⇒ ★ 上一条端点（★ `usage-trend-series` ★）独有的键会被算成「Go 也返回」★\n" +
			"★ ⇒ ★ ⇒ ★ **「死声明」判不出来**（★ 假阴 ★）⇒ ★ **必须按路径裁剪** ★★",
	},
	{
		ID:         "usage-trend-series",
		FrontFile:  "web/src/api/usage.ts",
		FrontIface: "UsageTrendSeriesResponse",
		Routes: []routeRef{
			{Path: "/api/admin/usage/v2/trend-series", Method: "GET"},
		},
		GoSources: []goSource{{
			File: "admin/usage_trend_v2.go",
			Func: "handleUsageTrendV2",
			Note: "★ 按路径裁剪后 必然[bucket_minutes degraded end series source start top]；条件[degraded_reason hint missing_view summary] ★",
		}},
		Note: "★ L242 轮扩面登记（★ 探针零差异 ⇒ ★ 机器判据已过 ★）★\n" +
			"★ ★★ **与上一条**共用**同一个分发器**、★ 但**形状不同** ★★：★\n" +
			"★ ⇒ ★ 这正是「**按路径裁剪**」存在的理由（★ 全量口径下两条端点的形状**一样宽** ★）★\n" +
			"★ ⇒ ★ **C9 负控**就落在这一对端点上（★ 往 models 的声明里塞一个 series 才有的键 ★）★",
	},

	// ★★★★ **★ L292 轮扩面登记（★ 1 条 ★）★★★★：
	//
	//	★ 这条的来历：★ 路由索引的「**包装盲区**」修好之后（★ `routes.go` ★）★
	//	★ ⇒ ★ 仓库里那台覆盖量具（★ `probe_fieldlayer_test.go` ★）实测出
	//	★   「★ **机器判得了、★ 但没人登记** ★」的前端声明 ★
	//	★ ⇒ ★ 本轮**逐条回读 Go 源码**核对 ⇒ ★ **零漂移** ⇒ ★ 才登记进来 ★
	//	★ ⇒ ★ 登记它 ＝ 这份声明的字段**从此被 C9 盯着**（★ 之前**没人看** ★）★★
	//
	//	★ ★★ **★ 为什么只登记了 1 条、★ 而不是量具实测出的 16 条（★ 本轮最要紧的一条 ★）★★★：
	//
	//	★ ★★ **那 16 条里、★ 15 条的 Go 侧写法是「★ 路径分发器 → 叶子 ★」★★
	//	★   （★ `handleModelIntegrity`／★ `handleModulesRouter`／★ `handleSessionSubrouter` 等 ★）★★
	//	★ ⇒ ★ 而 **C11 的归属核对是「★ 路径盲 ★」的**（★ `sourceServesRoute` ★）：
	//	★   「★ 该来源是路由 handler、★ 或被 handler **直接调用** ★」⇒ ★ **不看调用发生在哪个分支** ★
	//	★ ⇒ ★ 于是「★ 登记一个叶子 ★」⇒ ★ 它**进入来源宇宙** ⇒ ★ 它被判定为
	//	★   **该分发器的每一条路由都归它** ⇒ ★ ⇒ ★ **同分发器的兄弟登记全部当场变红** ★
	//	★   （★ 实测：★ `models-name-mapping-list` 与 `model-integrity-resolve` **当场红** ★）★★
	//	★ ⇒ ⇒ ★ 也就是说：★ **一个多叶子分发器、★ 最多只能登记一个叶子** ★
	//	★ ⇒ ⇒ ★ 扩面的天花板是**结构性的**、★ 而**不是偶然的** ⇒ ★ 登记为下一轮入口（★ 路径敏感归属 ★）★★
	//
	//	★ ★★ **★ L303 轮：★ 那个「★ 下一轮入口 ★」已兑现（★ 本段保留为撞车实录 ★）★★★：
	//
	//	★ **①** 修法已做：★ C11 的归属判定改成**路径敏感**（★ `sourceServesRouteScoped` ★）
	//	  ★ ⇒ ★ 而它**复用** C9 形状层那条 `pruneFuncForPath` 裁剪机 ⇒ ★ 两条判据**同源** ★
	//	★ **②** 扩面已做：★ `handleModelIntegrity` 下的**三个兄弟叶子**已同时登记（★ 99 → 102 ★）
	//	  ★ ⇒ ★ 实测：★ 路径敏感口径下 **0 违规**、★ 而路径盲口径下**三条必互相打成假红** ★
	//	  ★ ⇒ ★ ⇒ ★ **扩面天花板确已解除**（★ 机器读数、★ 而不只是「★ 门还绿 ★」 ★）★★
	//	★ **③** 而【其余的候选】**仍未登记**（★ 如实登记为**诚实边界** ★）：
	//	  ★ 覆盖量具实测的 **86 条**候选**已全部登记**（★ 逐条差集 0 ★）
	//	  ★ ⇒ ★ 而剩下那些前端声明**全部**卡在**别的**结构性限制上 ★
	//	  ★   （★ 「★ 调用点没解析全 ★」5 条／★ 「★ Go 侧键名动态写入 ★」2 条／★ 移动端 `LoginResponse` 待裁决 1 条 ★）
	//	  ★ ⇒ ★ **它们不是「★ 路径盲 ★」造成的** ⇒ ★ **不属本轮入口** ⇒ ★ 登记为后续入口 ★★
	{
		ID:         "auth-login",
		FrontFile:  "web/src/api/auth.ts",
		FrontIface: "LoginResponse",
		Routes: []routeRef{
			{Path: "/api/auth/token", Method: "POST"},
		},
		GoSources: []goSource{{
			File: "admin/auth.go",
			Func: "handleLogin",
			Note: "★ **多形状端点**（★ JWT 分支／legacy admin-key 分支 ★）★★\n" +
				"★ ⇒ ★ 「必然返回」＝ 两分支的交集 ＝ **空集** ⇒ ★ 本条**只受「死声明」一条约束** ★",
		}},
		Note: "★ L292 轮扩面登记（★ 桌面端声明全部字段**可选** ⇒ ★ 零漂移 ★）★\n" +
			"★ ★★ **为什么桌面端能登记、★ 而移动端那份不能（★ 差别在「★ 必填 ★」）★★：★\n" +
			"★ 移动端 `web-mobile/src/api/auth.ts::LoginResponse` 把 access_token／token_type／expires_at／user\n" +
			"★   声明成**必填** ⇒ ★ 而本端点是**多形状**（★ 必然返回＝空集 ★）⇒ ★ 必填越界 ⇒ ★ **门会红** ★\n" +
			"★ ⇒ ⇒ ★ **多形状端点不能登记**（★ 沿 L227 轮的口径：★ 「一个端点两种形状」本身就该被拆成两个端点 ★）★\n" +
			"★ ⇒ ⇒ ★ 移动端那三份声明的**必填字段**是**真漂移还是分支正确性** ⇒ ★ **需人读一遍**（★ 登记为待裁决项 ★）★",
	},
}

// endpointContractFloor 是端点契约登记的**覆盖下限**（★ 棘轮 ★）。
//
// ★★★ **★ 为什么要有这条棘轮（★ L224 轮加的 ★）★★★：
//
//	★ 覆盖是**会被悄悄缩小**的：★ 有人为了让门变绿、★ 把一条登记删掉 ★
//	★ ⇒ ★ 而「少一条登记」**不会让任何现有判据红** ⇒ ★ 覆盖静默退化 ★
//	★ ⇒ ⇒ ★ 用一条**只增不减**的下限把它钉住 ★
//	★ ⇒ ⇒ ★ 加登记时**要顺手把下限抬上去**（★ 否则棘轮名存实亡 ★）★★
//
// ★ ★★ **L238 轮：★ 95 → 96 ★**（★ 桌面端 `web/src/api/tuning.ts::TuningProposalsResponse` ★）★★
//
// ★ ★★ **L242 轮：★ 96 → 98 ★**（★ 桌面端两条 usage-trend 端点 ★）★★
//
// ★ ★★ **L292 轮：★ 98 → 99 ★**（★ 1 条扩面 ★）★★
//
// ★ ★★ **L303 轮：★ 99 → 102 ★**（★ **3 条扩面** ★）★★
//
//	★ 这三条的来历：★ L292 轮把「★ C11 的归属核对是路径盲的 ★」登记为**扩面天花板** ★
//	  ★ ⇒ ★ 「★ 一个多叶子分发器、★ 最多只能登记一个叶子 ★」★
//	  ★ ⇒ ★ 而 `handleModelIntegrity` 是**四叶子**分发器 ⇒ ★ 桌面端 `integrity.ts` 的三条声明一直没人登记 ★
//	  ★ ⇒ ★ ⇒ ★ **路径敏感归属修好后**（★ 本轮 ★）⇒ ★ **三条同属一个分发器、★ 可同时登记** ★
//	  ★ ⇒ ★ ⇒ ★ 实测：★ 路径敏感口径下** 0 违规**、★ 而路径盲口径下**三条必互相打成假红** ★
//	★ ⇒ ★ **这就是「★ 扩面天花板被解除 ★」的机器读数**（★ 而不只是「★ 门还绿 ★」 ★）★★
//
//	★ 这条的来历：★ 路由索引的「**包装盲区**」修好之后 ★
//	★ ⇒ ★ 仓库里那台覆盖量具（★ `probe_fieldlayer_test.go` ★）实测出
//	★   「★ **机器判得了、★ 但没人登记** ★」的前端声明 ★
//	★ ⇒ ★ 逐条**回读 Go 源码**核对 ⇒ ★ **零漂移** ⇒ ★ 才登记进来 ★
//	★ ⇒ ★ **登记它 ＝ 这份声明的字段从此被 C9 盯着**（★ 之前**没人看** ★）★★
//
//	★ ★★ **为什么只 +1 而不是 +16（★ 诚实边界 ★）★★：
//
//	★ 其余 15 条**全部**卡在同一条**结构性限制**上（★ 详见上面那条登记的注释 ★）★
//	★ ⇒ ★ **C11 的归属核对是路径盲的** ⇒ ★ 一个多叶子分发器**最多只能登记一个叶子** ★
//	★ ⇒ ⇒ ★ 那 15 条**不登记**（★ 登记它们会把兄弟登记**打成假红** ★）★
//	★ ⇒ ⇒ ★ 修法（★ 路径敏感归属 ★）登记为**下一轮入口** ★
const endpointContractFloor = 102

// tsFieldRE 匹配 TS 接口字段（★ 捕获「是否可选」★）。
//
// ★ **为什么要单独一个正则（★ 而不是复用 tsFieldTypeRE ★）**：
//
//	★ `tsFieldTypeRE` 的捕获组 1 是**字段名**（★ `?` 被吞在名字后面 ★）
//	★ ⇒ ★ **看不出字段是必填还是可选** ★
//	★ ⇒ ★ 而 C9 的口径**恰恰要区分二者** ⇒ ★ **必须能区分** ★
var tsFieldRE = regexp.MustCompile(`(?m)^\s*([A-Za-z_$][\w$]*)(\?)?\s*:`)

// tsFields 取 TS interface 的**顶层**字段（★ 必填与可选分开 ★）。
//
// ★★★ **★ 为什么必须做深度感知（★ L223 轮实测撞到的同类坑 ★）★★★：
//
//	★ 嵌套对象类型的**内层字段**不是顶层字段 ★
//	  ★ 例：`totals?: { requests: number; success: number; … }` ★
//	★ ⇒ ★ 之前的实现**把内层字段当成了顶层字段** ⇒ ★
//	  ★ ① 它们被算进「前端必填」⇒ ★ **假红** ★
//	  ★ ② 它们被算进「可能返回」对照 ⇒ ★ **死声明假阳** ★
//	★ ⇒ ⇒ ★ 与 Go 侧「嵌套键 vs 顶层键」**是同一类错误**（★ 两套提取器、★ 同一个坑 ★）★★
//	★ ⇒ ⇒ 本实现按**花括号深度**取顶层字段、★ 并跳过字符串／模板串里的花括号 ★
func tsFields(src, name string) (required []string, optional []string) {
	clean := stripComments(src)
	re := regexp.MustCompile(`export\s+interface\s+` + regexp.QuoteMeta(name) + `\s*\{`)
	loc := re.FindStringIndex(clean)
	if loc == nil {
		return nil, nil
	}
	depth := 1
	for i := loc[1]; i < len(clean); i++ {
		switch clean[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				for _, line := range topLevelLines(clean[loc[1]:i]) {
					m := tsFieldRE.FindStringSubmatch(line)
					if m == nil {
						continue
					}
					if m[2] != "" {
						optional = append(optional, m[1])
					} else {
						required = append(required, m[1])
					}
				}
				return required, optional
			}
		}
	}
	return nil, nil
}

// topLevelLines 取一段接口体里**深度为 1** 的行（★ 嵌套对象的内层行被排除 ★）。
//
// ★ **为什么要逐字符扫（★ 而不是按行切 ★）**：
//
//	★ 嵌套对象类型可能**跨行**（★ `totals?: {` 换行 `  requests: number` ★）★
//	★ ⇒ ★ 按行切分**分不出深度** ⇒ ★ 必须跟踪花括号 ★
//
// ★ **为什么要跳过字符串里的花括号（★ 否则深度会算错 ★）**：
//
//	★ TS 声明里可能有 `'{'` 之类的字面量 ⇒ ★ 它会让深度凭空 +1 ⇒ ★ **顶层判定全错** ★
func topLevelLines(body string) []string {
	var out []string
	var cur strings.Builder
	depth := 0
	flush := func() {
		out = append(out, cur.String())
		cur.Reset()
	}
	for i := 0; i < len(body); i++ {
		c := body[i]
		switch c {
		case '\'', '"', '`':
			// ★ 跳过整个字符串字面量（★ 花括号不参与深度计数 ★）★★
			quote := c
			if depth == 0 {
				cur.WriteByte(c)
			}
			for i++; i < len(body); i++ {
				if depth == 0 {
					cur.WriteByte(body[i])
				}
				if body[i] == '\\' && i+1 < len(body) {
					i++
					if depth == 0 {
						cur.WriteByte(body[i])
					}
					continue
				}
				if body[i] == quote {
					break
				}
			}
			continue
		case '{':
			depth++
			if depth == 1 {
				// ★ 进入嵌套 ⇒ ★ **字段头行到此为止**（★ 如 `totals?: ` ★）★★
				flush()
			}
			// ★ 嵌套块的内容**一律丢弃**（★ 内层字段不是顶层字段 ★）★★
			continue
		case '}':
			depth--
			if depth == 0 {
				// ★ 嵌套块结束 ⇒ ★ 块内内容已被丢弃、★ 这里只收尾 ★
				flush()
			}
			continue
		case '\n':
			if depth == 0 {
				flush()
			}
			continue
		default:
			if depth == 0 {
				cur.WriteByte(c)
			}
		}
	}
	if cur.Len() > 0 {
		flush()
	}
	return out
}

// contractSourceShape 是「**一个来源 × 一条路由**」的响应形状（★ L242 轮 ★）。
type contractSourceShape struct {
	// Source 是这条形状对应的 Go 来源（★ `文件#函数名` ★）。
	Source goSource
	// Route 是这条形状对应的端点路由。
	Route routeRef
	// Shape 是按 Route 的路径**裁剪后**的形状。
	Shape goResponseShape
}

// routeSourcePairs 返回一条登记的「路由 → 来源」配对（★ L256 轮 ★）。
//
// ★ ★★ **缺省规则（★ 与登记字段的注释同源 ★）★★：
//
//	★ 单路由登记 ⇒ ★ 缺省＝该路由 ⇒ ★ 全部 `GoSources` ★
//	★ 多路由登记 ⇒ ★ **必须**显式（★ 没写 ⇒ 报错、★ 由门侧变成一条红 ★）★★
func (c endpointContract) routeSourcePairs() ([]routeSource, error) {
	if len(c.RouteSources) > 0 {
		return c.RouteSources, nil
	}
	if len(c.Routes) == 1 {
		return []routeSource{{Route: c.Routes[0], Sources: c.GoSources}}, nil
	}
	return nil, fmt.Errorf("端点 %s：★ %d 条路由却没有显式配对（★ RouteSources ★）★"+
		"⇒ ⇒ 请按「每条路由 ⇒ 服务它的来源」逐条列出（★ 笛卡尔积会静默顶替、★ 漏配会变假红 ★）",
		c.ID, len(c.Routes))
}

// contractSourceShapes 取一条契约在**各条路由**下、**每个来源**的形状（★ 逐（路由 × 来源）★）。
//
// ★★★ **★ 为什么把它单独抽出来（★ L242 轮 ★）★★★：
//
//	★ 门侧（C9）与**对拍测试**都需要「一个来源在某条路由下的形状」★
//	★ ⇒ ★ 若两边各写一份 ⇒ ★ **口径迟早分叉**（★ L233 轮那条教训 ★）★
//	★ ⇒ ⇒ ★ 这里是**唯一实现**：★ 门与测试都走它 ★★
func (r *Repo) contractSourceShapes(c endpointContract) ([]contractSourceShape, error) {
	pairs, err := c.routeSourcePairs()
	if err != nil {
		return nil, err
	}
	var out []contractSourceShape
	for _, p := range pairs {
		for _, s := range p.Sources {
			idx, err := r.pkgIndex(dirOf(s.File))
			if err != nil {
				return nil, err
			}
			// ★ **声明文件优先**（★ L231 轮：★ 同名方法必须落到登记的那个文件 ★）★
			// ★ ⇒ ★ 只按名字找 ⇒ ★ 取到别的文件的同名方法 ⇒ ★ 形状张冠李戴 ⇒ ★ **假红** ★
			// ★ **按路径裁剪**（★ L242 轮 ★）：★ 只留该路径下真会执行的语句 ★
			shape, err := goResponseShapeOfPathIn(idx.list(), idx.fileOf(s.File), s.Func, pathRequest{
				path:   stripQueryTemplate(p.Route.Path),
				method: p.Route.Method,
			})
			if err != nil {
				return nil, err
			}
			out = append(out, contractSourceShape{Source: s, Route: p.Route, Shape: shape})
		}
	}
	return out, nil
}

// contractShapes 取一个契约**各条路由**下的响应形状（★ 包级索引、★ 按目录缓存 ★）。
//
// ★★★ **★ 为什么改成「包级」（★ L227 轮 ★）★★★：
//
//	★ 之前是「读**一个文件**、★ 提一个函数」⇒ ★ **struct 定义在别的文件就取不到键** ★
//	★ ⇒ ★ 派生出**空形状** ⇒ ★ 前端声明的键全被算成「死声明」⇒ ★ **假阳** ★
//	★ ⇒ ⇒ ★ 现在按**包**建索引（★ `gopkg.go` ★）⇒ ★ 跨文件的类型与委托都能解析 ★
//
// ★★★ **★ 为什么改成「按路径裁剪」（★ L242 轮 ★）★★★：
//
//	★ 一个 handler **按 URL 路径分派** ⇒ ★ 不同路径**各有各的**响应形状 ★
//	★ ⇒ ★ 用「**全量函数体**」算出来的形状 ⇒ ★ 是**所有分支的并集** ★
//	★ ⇒ ★ 拿它比某个端点的声明 ⇒ ★ **别的端点独有的键**也被算成「Go 也返回」★
//	★ ⇒ ★ ⇒ ★ **「死声明」判不出来**（★ 假阴 ★）★★
//	★ ⇒ ⇒ ★ 而**路径裁剪**给出的形状**只含这条路径真会写的键** ⇒ ★ 死声明**抓得到** ★★
//
// ★★★ **★ 口径（★ 三条 ★）★★★：
//
//	★ ① **逐路由求形状**：★ 每条路由 ⇒ ★ 用它的路径裁剪 ⇒ ★ 每个来源一份形状 ★
//	★ ② **必然返回 ＝ 各（路由 × 来源）形状的交集** ★
//	★   （★ 交集**可重复** ⇒ ★ 所以「同一来源在多条路由下形状相同」时、★ 结论与旧口径**逐字相同** ★）★
//	★ ③ **可能返回 ＝ 各（路由 × 来源）形状的并集**（★ 并集同理 ★）★★
//
// ★★★ **★ 零影响性（★ 本轮的前置条件、★ 已实测 ★）★★★：
//
//	★ L240 轮逐条对拍过**全部登记 × 全部来源 × 全部路由**（★ **114 组合** ★）★
//	★ ⇒ ★ 实测「裁剪口径」与「全量口径」在这 114 组合上**逐条相同** ★
//	★ ⇒ ★ ⇒ ★ **所以这次改造对既有 96 条登记是**可证零影响**的**（★ 而非「实测看起来没变」 ★）★★
func (r *Repo) contractShapes(c endpointContract) ([]goResponseShape, error) {
	ss, err := r.contractSourceShapes(c)
	if err != nil {
		return nil, err
	}
	out := make([]goResponseShape, 0, len(ss))
	for _, s := range ss {
		out = append(out, s.Shape)
	}
	// ★ **没有任何路由** ⇒ ★ 无从裁剪 ⇒ ★ 退回「全量口径」（★ 不猜 ★）★★
	if len(out) == 0 {
		for _, s := range c.GoSources {
			idx, err := r.pkgIndex(dirOf(s.File))
			if err != nil {
				return nil, err
			}
			shape, err := goResponseShapeOfFilesIn(idx.list(), idx.fileOf(s.File), s.Func)
			if err != nil {
				return nil, err
			}
			out = append(out, shape)
		}
	}
	return out, nil
}

// alwaysKeys 取契约的「必然返回」键集（★ 各（路由 × 来源）形状取交集 ★）。
//
// ★ ★★ **★ 语义口径（★ L242 轮 ★）★★★：
//
//	★ 一条登记的「必然返回」＝ **它承诺的每个端点都保证的键** ★
//	★ ⇒ ★ 形状是**逐（路由 × 来源）**算出来的（★ 每条路由按自己的路径裁剪 ★）★
//	★ ⇒ ★ 交集**可重复** ⇒ ★ 同一来源在多条路由下形状相同时、★ 结论与旧口径**逐字相同** ★★
//
//	★ ★★ **为什么交集是**保守**方向（★ 不会假红 ★）★★★：
//
//	★ 交集**越小** ⇒ ★ 「必填 ⊆ 必然返回」这条**越容易红** ★
//	★ ⇒ ★ 所以「按路径裁剪」后**必须实测既有登记的交集没变**（★ L240 轮 114 组合实测 ★）★★
func alwaysKeys(shapes []goResponseShape) []string {
	if len(shapes) == 0 {
		return nil
	}
	set := map[string]bool{}
	for _, k := range shapes[0].Always {
		set[k] = true
	}
	for _, s := range shapes[1:] {
		next := map[string]bool{}
		for k := range set {
			if contains(s.Always, k) {
				next[k] = true
			}
		}
		set = next
	}
	return sortedKeys(set)
}

// allKeys 取契约的「可能返回」键集（★ 各（路由 × 来源）形状取并集 ★）。
//
// ★ ★★ **★ 语义口径（★ L242 轮 ★）★★★：
//
//	★ 「可能返回」＝ **任一端点会给的键** ⇒ ★ 并集 ★
//	★ ⇒ ★ 形状**逐（路由 × 来源）**算 ⇒ ★ 路径分发器**各分支独有的键不再混进来** ★
//	★ ⇒ ★ ⇒ ★ **「死声明」这条因此**抓得到**了**（★ 那是本轮改造的**全部价值** ★）★★
//
//	★ ★★ **★ 为什么并集是**宽松**方向（★ 不会假红 ★）★★★：
//
//	★ 并集**越大** ⇒ ★ 「声明 ⊆ 可能返回」这条**越不容易红** ★
//	★ ⇒ ★ 「按路径裁剪」让并集**变小** ⇒ ★ **可能**冒出新的「死声明」 ⇒ ★ **必须实测** ★
func allKeys(shapes []goResponseShape) []string {
	set := map[string]bool{}
	for _, s := range shapes {
		for _, k := range s.All() {
			set[k] = true
		}
	}
	return sortedKeys(set)
}

// C9：★ 前端声明的字段必须落在 Go 的响应形状里 ★。
//
// ★★★ **两条判据（★ 各自抓一类漂移 ★）★★★：
//
//	★ ① **必填 ⊆ 必然返回**：★ 前端承诺了后端不保证的字段 ⇒ ★ 运行时恒 undefined ★
//	★ ② **（必填 ＋ 可选）\ 死字段豁免 ⊆ 可能返回**：★ 前端声明了后端**从不**返回的字段 ★
//	  ⇒ ★ **死声明**（★ 「可选」不是豁免、★ 只是换了种承诺 ★）
func (r *Repo) checkEndpointContracts() ([]Violation, error) {
	var out []Violation
	for _, c := range endpointContracts {
		src, err := r.read(c.FrontFile)
		if err != nil {
			return nil, err
		}
		required, optional := tsFields(src, c.FrontIface)
		if len(required) == 0 && len(optional) == 0 {
			out = append(out, Violation{CheckEndpointContracts, c.FrontFile,
				fmt.Sprintf("端点 %s：提取不到前端 interface %s 的字段（★ 提取器或声明改名了 ★）",
					c.ID, c.FrontIface)})
			continue
		}
		shapes, err := r.contractShapes(c)
		if err != nil {
			out = append(out, Violation{CheckEndpointContracts, c.FrontFile,
				fmt.Sprintf("端点 %s：Go 侧响应形状提取失败：%v", c.ID, err)})
			continue
		}
		always := alwaysKeys(shapes)
		all := allKeys(shapes)

		// ① 必填 ⊆ 必然返回。
		var overAlways []string
		for _, f := range required {
			if !contains(always, f) {
				overAlways = append(overAlways, f)
			}
		}
		if len(overAlways) > 0 {
			out = append(out, Violation{CheckEndpointContracts, c.FrontFile,
				fmt.Sprintf("端点 %s：前端**必填**字段 %s 不在 Go 的**必然返回**键集里"+
					"（★ Go 侧：%s ★）⇒ ⇒ 这些字段运行时可能恒 undefined",
					c.ID, joinList(overAlways), c.sourceLabel())})
		}

		// ② （必填 ＋ 可选）\ 豁免 ⊆ 可能返回。
		dead := map[string]bool{}
		for _, d := range c.DeadFields {
			dead[d.Name] = true
		}
		var missing []string
		for _, f := range append(append([]string{}, required...), optional...) {
			if dead[f] {
				continue
			}
			if !contains(all, f) {
				missing = append(missing, f)
			}
		}
		if len(missing) > 0 {
			out = append(out, Violation{CheckEndpointContracts, c.FrontFile,
				fmt.Sprintf("端点 %s：前端声明的字段 %s 不在 Go 的**可能返回**键集里"+
					"（★ Go 侧：%s ★）⇒ ⇒ 它们是**死声明**（★ 「可选」不是豁免 ★）",
					c.ID, joinList(missing), c.sourceLabel())})
		}

		// ★ 豁免棘轮：★ Go 一旦开始返回某个死字段 ⇒ ★ 豁免失效 ⇒ ★ 当场红 ★
		for _, d := range c.DeadFields {
			if contains(all, d.Name) {
				out = append(out, Violation{CheckEndpointContracts, c.FrontFile,
					fmt.Sprintf("端点 %s：死字段豁免 %q 已失效（★ Go 侧现在返回它了 ★）⇒ "+
						"⇒ 请在前端启用它并移除豁免登记（★ 原豁免原因：%s ★）",
						c.ID, d.Name, d.Reason)})
			}
		}
	}
	return out, nil
}

// C11：★ 登记的端点路径必须真的由登记的 Go 函数响应（★ 归属核对 ★）。
//
// ★★★ **★ 这道判据补的是哪块缺口（★ L224 轮立项的根因 ★）★★★：
//
//	★ 登记里的 Go 真值是「手写的 `文件#函数`」⇒ ★ **没有任何机器判据证明**
//	  ★ 「那个函数真的是这个端点的响应来源」★
//	★ ⇒ ★ 登记可以指向**错误的函数** ⇒ ⇒ ★ C9 照样绿 ⇒ ★★ **假绿** ★★
//
// ★★★ **★ 核对什么（★ 三条 ★）★★★：
//
//	★ ① **路径存在**：★ 端点路径必须在 Go 的路由注册表里（★ 否则登记指向了一个**不存在的端点** ★）
//	★ ② **来源可达**：★ 登记的 Go 函数必须**是**该路由的 handler、★ **或被它直接调用** ★
//	  ★ （★ 「被直接调用」覆盖了**子路由分发形态**（★ `/api/proxy/nodes/{id}/health-check` ★）★）
//	★ ③ **双向不漏**：★ 每个端点至少有一个来源、★ 每个来源至少归属一个端点 ★
//	  ★ ⇒ ★ 防止「登记了一个谁也不用的来源」或「端点没有真源」★★
func (r *Repo) checkEndpointAttribution() ([]Violation, error) {
	return r.checkEndpointAttributionOf(endpointContracts)
}

// checkEndpointAttributionOf 是 C11 的可注入实现（★ 登记表仍是包级真源 ★）。
//
// ★★★ **★ 为什么把登记表做成参数（★ L227 轮 ★）★★★：
//
//	★ 新增的子判据「★ 登记的文件必须真的声明这个函数 ★」**没法用「改文件」来测** ★
//	★ ⇒ ★ 因为改 Go 源码会**连带**弄坏 C9（★ 提取失败 ★）与其它 C11 子判据 ★
//	★ ⇒ ★ 负控就**没法断言「恰好红这一条」** ⇒ ★ 负控失灵 ★
//	★ ⇒ ⇒ ★ 所以把「检查哪份登记」做成参数 ⇒ ★ 测试可以喂一份**故意写错文件的登记** ★
//	★   ⇒ ★ 只错在**文件**这一处 ⇒ ★ **恰好红新子判据这一条** ★★（★ 可精确断言 ★）
func (r *Repo) checkEndpointAttributionOf(cs []endpointContract) ([]Violation, error) {
	return r.checkEndpointAttributionOfWith(cs, sourceUniverse(cs))
}

// checkEndpointAttributionOfWith 是 C11 的**可注入来源宇宙**实现（★ L257 轮 ★）。
//
// ★★★ **★ 为什么「真实归属」要按**宇宙**算、★ 而不是按本端点声明的算（★ 本轮的核心 ★）★★★：
//
//	★ 旧口径：`actual` 是在**本端点自己声明的 `GoSources`** 里算出来的 ⇒ ★
//	★ ⇒ ★ 若某条路由的真实来源**根本没登记进本端点的来源清单** ⇒ ★
//	★   ⇒ ★ 它**根本不出现在** `actual` 里 ⇒ ★ ⇒ ★ **漏登记抓不到** ★
//	★ ⇒ ⇒ ★ 而漏登记的后果是**门侧形状变窄** ⇒ ★ ⇒ ★ **前端字段判据出现假阴** ★
//	★ ⇒ ⇒ ★ 所以 `actual` 必须按**全登记册的来源全集**算 ⇒ ★
//	★   ⇒ ★ 漏登记的来源会**进入** `actual` ⇒ ★ ⇒ ★ 于是被**既有的配对判据**抓住 ★
//	★   ⇒ ★ ⇒ ★ **不新增判据、★ 只改「真实归属」的取法** ★★（★ 沿「改动面最小」★）
func (r *Repo) checkEndpointAttributionOfWith(cs []endpointContract, universe []goSource) ([]Violation, error) {
	idx, err := r.routeIdx()
	if err != nil {
		return nil, err
	}
	var out []Violation
	for _, c := range cs {
		// ★ ★★ **C11 新子判据（★ L256 轮 ★）：★ 声明的配对 ＝ 真实归属（★ 完全相等 ★）★★
		//
		// ★ 旧口径只判「**至少一个**来源归属」（★ 子判据③ ★）⇒ ★ **错配抓不到** ★
		// ★ ⇒ ★ 「A 声明服务 R1、★ 实际服务 R2」这种错 ⇒ ★ 旧口径**照样绿** ★
		// ★ ⇒ ⇒ ★ 本子判据把「配对」变成**机器可核对的事实** ★
		pairs, pairErr := c.routeSourcePairs()
		if pairErr != nil {
			out = append(out, Violation{CheckEndpointAttribution, c.FrontFile,
				fmt.Sprintf("端点 %s：%v", c.ID, pairErr)})
		}
		for _, p := range pairs {
			if !c.hasRoute(p.Route) {
				out = append(out, Violation{CheckEndpointAttribution, c.FrontFile,
					fmt.Sprintf("端点 %s：配对里有一条**不在登记路由里**的路径 %s"+
						"（★ 配对与路由清单脱节 ★）", c.ID, p.Route.Path)})
			}
			for _, s := range p.Sources {
				if !c.hasSource(s) {
					out = append(out, Violation{CheckEndpointAttribution, s.File,
						fmt.Sprintf("端点 %s：配对里有一条**不在来源清单里**的来源 %s#%s"+
							"（★ 配对与来源清单脱节 ★）", c.ID, s.File, s.Func)})
				}
			}
		}
		// ★ 每个来源归属到哪些端点（★ 用于双向不漏 ★）
		attributed := map[string]bool{}
		for _, route := range c.Routes {
			matches := idx.routesFor(route.Path)
			if len(matches) == 0 {
				out = append(out, Violation{CheckEndpointAttribution, c.FrontFile,
					fmt.Sprintf("端点 %s：路径 %s 在 Go 的路由注册表里**不存在**"+
						"（★ 登记指向了一个不存在的端点 ★）⇒ ⇒ 请核对路径或补路由",
						c.ID, route.Path)})
				continue
			}
			hit := 0
			for _, s := range c.GoSources {
				ok, err := r.sourceServesRouteScoped(idx, s, matches, route.Path)
				if err != nil {
					out = append(out, Violation{CheckEndpointAttribution, s.File,
						fmt.Sprintf("端点 %s（%s#%s）：归属核对失败：%v", c.ID, s.File, s.Func, err)})
					continue
				}
				if ok {
					hit++
					attributed[s.File+"#"+s.Func] = true
				}
			}
			if hit == 0 {
				out = append(out, Violation{CheckEndpointAttribution, c.FrontFile,
					fmt.Sprintf("端点 %s：路径 %s 的路由 handler 是 %s、★ 但登记的 Go 来源"+
						"（%s）**没有一个归属**给它 ⇒ ⇒ 登记与真实路由脱节",
						c.ID, route.Path, idx.handlerNames(route.Path), c.sourceLabel())})
			}
			// ★ ★★ **真实归属 ＝ 来源宇宙里真服务这条路由的**全部**来源（★ L257 轮 ★）★★
			// ★ ★ ★ **★ 为什么改成按宇宙算（★ 本轮的核心 ★）★★★：
			//	★ 旧口径的 `actual` 是在**本端点自己声明的来源**里算的 ⇒ ★
			//	★ ⇒ ★ 漏登记的来源**根本不在候选池里** ⇒ ★ ⇒ ★ **漏登记抓不到** ★
			//	★ ⇒ ⇒ ★ 而漏登记 ⇒ 形状变窄 ⇒ 前端字段判据**假阴** ★
			//	★ ⇒ ⇒ ★ 现在按宇宙算 ⇒ ★ 漏登记的来源**会进入** `actual` ★
			//	★ ⇒ ⇒ ★ ⇒ ★ 于是被**下面那条既有的配对判据**抓住（★ 不新增判据 ★）★★
			actual := r.realSourcesFor(idx, universe, matches, route.Path)
			// ★ ★★ **配对必须与真实归属**完全相等**（★ L256 轮 ★）★★
			if len(pairs) > 0 {
				declared := declaredSourcesOf(pairs, route)
				if !sameSourceSet(declared, actual) {
					out = append(out, Violation{CheckEndpointAttribution, c.FrontFile,
						fmt.Sprintf("端点 %s：路径 %s 的**配对与真实归属不一致**"+
							"（★ 声明配对 %v ／ 真实归属 %v ★）⇒ ⇒ 配对写错、★ 或 Go 侧归属已变、★ **或本端点漏登记了真实来源** ★",
							c.ID, route.Path, sourceLabelOf(declared), sourceLabelOf(actual))})
				}
			}
		}
		for _, s := range c.GoSources {
			// ★★ **登记的文件必须真的声明这个函数**（★ L227 轮补上 ★）★★
			// ★ 不补这条 ⇒ ★ 登记把函数名写对、★ 文件写错 ⇒ ★ 没人发现 ★
			if idx, err := r.pkgIndex(dirOf(s.File)); err == nil {
				if !idx.declaresFunc(s.File, s.Func) {
					out = append(out, Violation{CheckEndpointAttribution, s.File,
						fmt.Sprintf("端点 %s：登记的 Go 来源 %s#%s **在 %s 里没有声明这个函数**"+
							"（★ 登记的文件写错了、★ 或函数搬了家 ★）", c.ID, s.File, s.Func, s.File)})
				}
			}
			if !attributed[s.File+"#"+s.Func] {
				out = append(out, Violation{CheckEndpointAttribution, s.File,
					fmt.Sprintf("端点 %s：登记的 Go 来源 %s#%s **没有归属到任何端点**"+
						"（★ 它不是任何路由的 handler、★ 也没被那些 handler 调用 ★）",
						c.ID, s.File, s.Func)})
			}
		}
	}
	return out, nil
}

// sourceUniverse 返回全登记册的 Go 来源全集（★ 按 file#func 去重、★ 按稳定序排 ★）。
//
// ★★★ **★ 它是什么、★ 为什么需要它（★ L257 轮 ★）★★★：
//
//	★ 「来源宇宙」＝ **全登记册声明过的全部来源**（★ 不是某一条登记自己的来源 ★）★
//	★ ⇒ ★ 「某条路由的真实归属」必须按这个全集算 ⇒ ★
//	★ ⇒ ★ 否则**漏登记**的来源根本不在候选池里 ⇒ ★ ⇒ ★ **漏登记抓不到** ★
//	★ ★★ **★ 去重与排序的理由（★ 读数稳定 ★）★★★：
//	★ 同一个来源常被多条登记引用 ⇒ ★ 不去重就会**重复判定** ★
//	★ ⇒ ★ 按 `file#func` 去重 ＋ 按 File／Func 排序 ⇒ ★ 读数与顺序**稳定** ★
func sourceUniverse(cs []endpointContract) []goSource {
	seen := map[string]bool{}
	var out []goSource
	for _, c := range cs {
		for _, s := range c.GoSources {
			k := s.File + "#" + s.Func
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		return out[i].Func < out[j].Func
	})
	return out
}

// universeSignature 给「来源宇宙」算一个**稳定签名**（★ 用作缓存键 ★）。
//
// ★ ★★ **★ 为什么签名要覆盖宇宙的**全部**来源（★ L257 轮 ★）★★：
//
//	★ 缓存键若只带路径 ⇒ ★ 换宇宙后命中**旧宇宙**的结果 ⇒ ★ ⇒ ★ **负控失灵** ★
//	★ ⇒ ⇒ ★ 签名必须随宇宙的**任一来源**变化而变化 ★
func universeSignature(universe []goSource) string {
	h := fnv.New64a()
	for _, s := range universe {
		_, _ = h.Write([]byte(s.File))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(s.Func))
		_, _ = h.Write([]byte{0})
	}
	return strconv.FormatUint(h.Sum64(), 16)
}

// realSourcesFor 返回「来源宇宙里真服务这组路由的全部来源」（★ 稳定序 ＋ 按实例缓存 ★）。
//
// ★ ★★ **★ 为什么它必须是「宇宙」的全量、★ 而不是本端点声明的那几行（★ L257 轮 ★）★★：
//
//	★ 漏登记的来源**不在本端点的清单里** ⇒ ★ 只按清单算 ⇒ ★ **看不见** ★
//	★ ⇒ ⇒ ★ 按宇宙全量算 ⇒ ★ 漏登记的来源**会出现在结果里** ⇒ ★ ⇒ ★ 才抓得到 ★
func (r *Repo) realSourcesFor(idx *goRouteIndex, universe []goSource, matches []goRoute,
	reqPath string) []goSource {
	if len(matches) == 0 {
		return nil
	}
	key := universeSignature(universe) + "\x00" + matches[0].Path + "\x00" + reqPath
	if out, ok := r.serving[key]; ok {
		return out
	}
	var out []goSource
	for _, s := range universe {
		ok, err := r.sourceServesRouteScoped(idx, s, matches, reqPath)
		if err != nil || !ok {
			continue
		}
		out = append(out, s)
	}
	if r.serving == nil {
		r.serving = map[string][]goSource{}
	}
	r.serving[key] = out
	return out
}

// sourceServesRoute 判断某个 Go 来源是否服务某条路由（★ 相等或被直接调用 ★）。
//
// ★★★ **★ L303 轮：★ 归属判定改为「★ 路径敏感 ★」★★★：
//
//	★ 旧口径只看「★ handler 的**整个函数体**里有没有调到你 ★」★
//	★ ⇒ ★ 一个按路径分派的 handler（★ 多叶子分发器 ★）★
//	  ★ 会把**所有分支**的 callee 都算成「服务这条路由」★
//	★ ⇒ ⇒ ★ 归属变成**路径盲**的 ★
//	★ ⇒ ⇒ ★ 而这正是「★ 一个多叶子分发器最多只能登记一个叶子 ★」的根因 ★
//	★   （★ 登记第二个叶子 ⇒ ★ 它进入来源宇宙 ⇒ ★ 被判为服务**每一条**路由 ★
//	★     ⇒ ★ 兄弟登记的「配对 ≠ 真实归属」当场变红 ★）★★
//
// ★★★ **★ 为什么用「★ 前端契约路径 ★」裁剪（★ 而不是 Go 的注册路径 ★）★★★：
//
//	★ Go 的注册路径对分发器而言是**子树前缀**（★ 如 `/api/admin/model-integrity/` ★）
//	★ ⇒ ★ 拿它裁剪**判不出分支**（★ 前缀覆盖全部子路径 ★）★
//	★ ⇒ ★ 而 C9 的形状层**已经**在用「★ 前端契约路径 ★」裁剪（★ `contractSourceShapes` ★）★
//	★ ⇒ ⇒ ★ 这里**必须**用**同一个**路径、★ **同一条**裁剪机 ★
//	★   ⇒ ★ 否则两条判据对同一个 handler 会给出**不同**的分支结论（★ 同源破口 ★）★★
//
// ★★★ **★ 保守方向（★ 不会假红 ★）★★★：
//
//	★ 裁剪机对「★ 判不了 ★」的条件**保留 if／switch 节点**（★ 两臂都留 ★）★
//	★ ⇒ ★ 路径敏感口径的 callee 集合**偏宽** ⇒ ★ 归属判定**偏保守** ★
//	★ ⇒ ★ 不会把真归属**判没** ⇒ ★ ⇒ ★ **不会假红** ★★
func (r *Repo) sourceServesRoute(idx *goRouteIndex, s goSource, matches []goRoute) (bool, error) {
	return r.sourceServesRouteScoped(idx, s, matches, "")
}

// sourceServesRouteScoped 是路径敏感的归属判定（★ L303 轮 ★）。
//
// ★★★ **★ `reqPath` 的语义（★ 关键 ★）★★★：
//
//	★ **空串** ⇒ ★ 退回**路径盲**口径（★ 全函数体 ★）★
//	  （★ 用于「★ 这条路由没有前端路径模板 ★」的情形 ★）★
//	★ **非空** ⇒ ★ 用它裁剪 handler 的函数体（★ 只看该路径下真会执行的分支 ★）★★
func (r *Repo) sourceServesRouteScoped(idx *goRouteIndex, s goSource, matches []goRoute,
	reqPath string) (bool, error) {
	for _, m := range matches {
		if m.Handler == s.Func {
			return true, nil
		}
		// ★ 归属文件：★ 优先取**与路由注册同目录**的那个声明（★ 同名方法不跨包 ★）★★
		file, ok := idx.declFileOf(m.Handler, dirOf(m.File))
		if !ok {
			continue
		}
		// ★ 解析结果按（文件 × 函数 × 路径）缓存（★ L257/L303 轮 ★）⇒ ★ 亚秒级 ★
		callees, err := r.calleesOfFileScoped(file, m.Handler, reqPath)
		if err != nil {
			return false, err
		}
		if callees[s.Func] {
			return true, nil
		}
	}
	return false, nil
}

// C12：★ 端点契约登记的**覆盖棘轮**（★ 防止覆盖被悄悄缩小 ★）。
func (r *Repo) checkContractCoverageRatchet() ([]Violation, error) {
	if len(endpointContracts) >= endpointContractFloor {
		return nil, nil
	}
	return []Violation{{CheckContractCoverage, "internal/frontendcontractguard/registry.go",
		fmt.Sprintf("端点契约登记只有 %d 条（★ 棘轮下限 %d 条 ★）⇒ ⇒ 覆盖被悄悄缩小了"+
			"（★ 请把删掉的登记补回来、★ 或显式下调下限并写明理由 ★）",
			len(endpointContracts), endpointContractFloor)}}, nil
}

// sourceLabel 列出契约的 Go 侧来源（★ 稳定键、★ 不含行号 ★）。
func (c endpointContract) sourceLabel() string {
	var parts []string
	for _, s := range c.GoSources {
		parts = append(parts, s.File+"#"+s.Func)
	}
	return strings.Join(parts, "、")
}

// hasRoute 判断登记的路由清单里有没有这条路由（★ L256 轮 ★）。
func (c endpointContract) hasRoute(r routeRef) bool {
	for _, x := range c.Routes {
		if x.Path == r.Path {
			return true
		}
	}
	return false
}

// hasSource 判断登记的来源清单里有没有这个来源（★ L256 轮 ★）。
func (c endpointContract) hasSource(s goSource) bool {
	for _, x := range c.GoSources {
		if x.File == s.File && x.Func == s.Func {
			return true
		}
	}
	return false
}

// declaredSourcesOf 取配对里声明给这条路由的来源（★ L256 轮 ★）。
func declaredSourcesOf(pairs []routeSource, r routeRef) []goSource {
	for _, p := range pairs {
		if p.Route.Path == r.Path {
			return p.Sources
		}
	}
	return nil
}

// sourceLabelOf 列出来源集合的稳定键（★ 供违规消息用 ★）。
func sourceLabelOf(ss []goSource) string {
	parts := make([]string, 0, len(ss))
	for _, s := range ss {
		parts = append(parts, s.File+"#"+s.Func)
	}
	sort.Strings(parts)
	if len(parts) == 0 {
		return "（无）"
	}
	return strings.Join(parts, "、")
}

// sameSourceSet 判断两个来源集合是否**完全相等**（★ L256 轮 ★）。
//
// ★ ★★ **为什么用「完全相等」而不是「包含」（★ 重要 ★）★★：
//
//	★ 「包含」只能抓「**多配了**」（★ 声明了不归属的来源 ★）★
//	★ ⇒ ★ 而「**少配了**」（★ 漏配 ⇒ ★ 那条路由的真实来源没被算进形状 ★）★
//	★   **恰恰是更危险的那个**（★ 漏配 ⇒ 形状变窄 ⇒ ★ 前端必填字段被误判 ⇒ ★ 假红 ★）★
//	★ ⇒ ⇒ ★ 所以必须**双向相等**：★ 少一个、多一个都红 ★★
func sameSourceSet(a, b []goSource) bool {
	ka := make([]string, 0, len(a))
	for _, s := range a {
		ka = append(ka, s.File+"#"+s.Func)
	}
	kb := make([]string, 0, len(b))
	for _, s := range b {
		kb = append(kb, s.File+"#"+s.Func)
	}
	sort.Strings(ka)
	sort.Strings(kb)
	if len(ka) != len(kb) {
		return false
	}
	for i := range ka {
		if ka[i] != kb[i] {
			return false
		}
	}
	return true
}

// contains 判断集合里有没有该元素。
func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// sortedKeys 把集合排序后转成切片（★ 稳定输出 ★）。
func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// endpointContractByID 按端点 ID 取登记（★ 供负控与复核用 ★）。
func endpointContractByID(id string) (endpointContract, bool) {
	for _, c := range endpointContracts {
		if c.ID == id {
			return c, true
		}
	}
	return endpointContract{}, false
}

// endpointContractIDList 列出全部登记的端点 ID（★ 稳定键 ★）。
func endpointContractIDList() []string {
	out := make([]string, 0, len(endpointContracts))
	for _, c := range endpointContracts {
		out = append(out, c.ID)
	}
	return out
}
