// Package frontendcontractguard 的 C9/C10 判据：★ 「端点契约」 ★。
//
// ★★★ **C9 与 C10 的分工（★ 两个方向各管一件事 ★）★★：
//
//	★ **C9（前端侧）**：★ 前端声明的字段 ⇒ 必须落在 Go 的响应形状里 ★
//	★ **C10（Go 侧）**：★ 登记的 Go 真值 ⇒ 必须与 Go 源码**逐字一致** ★
//	★ ⇒ ⇒ **合起来才是闭环**：★
//	  ★ 前端多声明 ⇒ C9 红（★ 承诺了后端没有的能力 ★）
//	  ★ Go 改了响应 ⇒ C10 红（★ 登记落后于源码、★ 前端也没跟上 ★）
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
//	★ 端点 ID（★ 如 `memora-status` ★）＋ Go 侧 `文件#函数名` ★
//	★ ⇒ ★ 文件增删行不会让任何判据失效 ★⇒ ★ 只有「契约真的变了」才会红 ★
package frontendcontractguard

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// goSource 是一个 Go 侧的响应来源（★ `文件#函数名` 作稳定键 ★）。
type goSource struct {
	// File 是 Go 文件（★ 相对仓根 ★）。
	File string
	// Func 是响应构造函数名（★ 稳定键 ★）。
	Func string
	// Expect 是该来源的**顶层键集**（★ 逐字、★ 排序无关 ★）。
	//
	// ★ ★★ **这份清单必须被源码验证（C10）★★ ★：
	//
	//	★ 它是「人工可复核的声明」、★ 同时是「机器可验证的对象」 ★
	//	★ ⇒ ★ 登记腐坏（★ Go 改了、★ 登记没改 ★）⇒ ★ 当场红 ★
	Expect []string
	// Note 记录形态说明（★ 供人工复核 ★）。
	Note string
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
	// GoSources 是该端点的 Go 侧响应来源（★ 可有多个 ★）。
	//
	// ★ ★★ **多个来源的含义（★ 重要 ★）★★：
	//
	//	★ 一个前端 interface **可能服务多个端点**（★ 各自形状不同 ★）★
	//	★ ⇒ ★ 「必然返回」取**交集**（★ 每个端点都保证的才算必然 ★）
	//	★ ⇒ ★ 「可能返回」取**并集**（★ 任一端点会给就算可能 ★）
	GoSources []goSource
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
var endpointContracts = []endpointContract{
	{
		ID:         "memora-status",
		FrontFile:  "web/src/api/memora.ts",
		FrontIface: "MemoraStatus",
		GoSources: []goSource{{
			File: "admin/memora_handlers.go",
			Func: "handleMemoraStatus",
			Expect: []string{
				"base_url", "connected", "enabled", "last_error",
				"security_event_sink", "security_pattern_sync", "sink", "sink_paused",
			},
			Note: "map 字面量（必然：enabled/base_url/connected）＋ `resp[\"k\"] = v` 动态追加" +
				"（条件：last_error/sink/sink_paused/security_event_sink/security_pattern_sync）",
		}},
		Note: "★ 嵌套在 sink 里的 last_error_at **不是顶层键** ⇒ ★ 前端顶层同名声明是纯漂移 ★",
	},
	{
		ID:         "session-messages",
		FrontFile:  "web/src/api/memora.ts",
		FrontIface: "SessionMessagesResponse",
		GoSources: []goSource{{
			File: "admin/memora_handlers.go",
			Func: "handleSessionMessages",
			Expect: []string{
				"hours", "message_count", "messages", "request_count",
				"scoped_session_id", "session_id", "task_id",
				"total_completion_tokens", "total_cost_usd", "total_prompt_tokens",
			},
			Note: "单个 map 字面量（★ 十个键全部必然返回 ★）",
		}},
		Note: "★ 原声明的 hour_start／api_key_prefix／title **来自另一个端点**（★ 会话列表 ★）★",
	},
	{
		ID:         "proxy-health-check",
		FrontFile:  "web/src/api/proxy.ts",
		FrontIface: "ProxyHealthCheckResult",
		GoSources: []goSource{
			{
				File: "admin/proxy.go",
				Func: "healthCheckProxyNode",
				Expect: []string{
					"detail", "dialable", "error", "health_status", "id",
					"ok", "reason", "response_time_ms", "status",
				},
				Note: "两个分支（★ 不可拨号早退 ＋ 正常探测 ★）；error 是动态追加（★ 条件 ★）",
			},
			{
				File: "admin/proxy.go",
				Func: "healthCheckProxySubscription",
				Expect: []string{
					"avg_latency_ms", "failed_count", "max_latency_ms", "ok",
					"ok_count", "skipped", "subscription_id", "total",
				},
				Note: "单个 map 字面量",
			},
			{
				File: "admin/proxy.go",
				Func: "handleProxyHealthCheckAll",
				Expect: []string{
					"avg_latency_ms", "failed_count", "max_latency_ms", "ok",
					"ok_count", "skipped", "total",
				},
				Note: "单个 map 字面量",
			},
		},
		Note: "★ **一份前端声明服务三个端点** ⇒ ★ 「必然」取交集（★ 只有 ok ★）★",
	},
	{
		ID:         "turns-filter-options",
		FrontFile:  "web/src/api/turns.ts",
		FrontIface: "TurnsFilterOptions",
		GoSources: []goSource{{
			File: "admin/turns_filter_options.go",
			Func: "handleTurnsFilterOptions",
			Expect: []string{
				"clients", "models", "owners", "projects",
				"providers", "status_codes", "tags", "tasks",
			},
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
		GoSources: []goSource{{
			File: "admin/logs.go",
			Func: "handleLogsRoot",
			Expect: []string{
				"aggregate", "count", "items", "lane",
				"query_window_end", "query_window_start", "source", "traffic_lane",
			},
			Note: "★ 路由 handler **自己不写响应**、★ 委托给 listLogs ⇒ ★ 提取器跟随一跳 ★" +
				"；必然：items/count/aggregate/query_window_*/traffic_lane；条件：source/lane",
		}},
		Note: "★ Go 还多返回 query_window_start／query_window_end（★ 前端没声明 ⇒ ★ 不疼 ★）★",
	},
	{
		ID:         "logs-root-mobile",
		FrontFile:  "web-mobile/src/api/requestLogs.ts",
		FrontIface: "RequestLogsResponse",
		GoSources: []goSource{{
			File: "admin/logs.go",
			Func: "handleLogsRoot",
			Expect: []string{
				"aggregate", "count", "items", "lane",
				"query_window_end", "query_window_start", "source", "traffic_lane",
			},
			Note: "★ 与桌面端**同一个 Go 端点**、★ 但**各写一份**声明（★ 移动端是子集 ★）★",
		}},
		Note: "★ 移动端没声明 source／lane／traffic_lane ⇒ ★ 那三个是「条件返回」⇒ ★ 不判 ★",
	},
	{
		ID:         "memora-context",
		FrontFile:  "web/src/api/memora.ts",
		FrontIface: "MemoraContextResponse",
		GoSources: []goSource{{
			File: "admin/memora_handlers.go",
			Func: "handleMemoraContext",
			Expect: []string{
				"extracted_at", "facts", "facts_search_error", "facts_visible",
				"facts_written", "hours", "latest_model", "readable_blocks",
				"request_count", "scoped_session_id", "task_id", "title", "user_id",
			},
			Note: "map 字面量（必然 10 个）＋ `resp[\"k\"] = v` 动态追加（条件：extracted_at/facts_search_error/latest_model）",
		}},
		Note: "★ 条件返回的三个字段前端都声明成可选 ⇒ ★ 口径自洽 ★",
	},
	{
		ID:         "proxy-status",
		FrontFile:  "web/src/api/proxy.ts",
		FrontIface: "ProxyStatus",
		GoSources: []goSource{{
			File: "admin/proxy.go",
			Func: "handleProxyStatus",
			Expect: []string{
				"active_subscriptions", "by_protocol", "dialable_count", "healthy_count",
				"node_count", "policy", "regions", "regions_error",
				"selected_node", "selection_error", "subscription_count",
				"swap_state", "unhealthy_count", "warning",
			},
			Note: "map 字面量（必然 7 个）＋ 动态追加；★ **selected_node／regions 是 if/else 两臂都写**" +
				"⇒ ★ 必然 ★；条件：selection_error／regions_error／warning",
		}},
		Note: "★ selection_error／warning ★ **条件返回** ⇒ ★ 前端曾声明成必填 ⇒ ★ 本轮改为可选 ★",
	},
	{
		ID:         "routing-candidate-binding-reorder",
		FrontFile:  "web/src/api/routing.ts",
		FrontIface: "CandidateBindingReorderResponse",
		GoSources: []goSource{{
			File: "admin/routing.go",
			Func: "handleRoutingCandidateBindingReorder",
			Expect: []string{
				"canonical_id", "expected_revision", "items", "message", "raw_model", "scope",
			},
			Note: "map 字面量（必然：expected_revision/items/message/scope）＋ 条件：canonical_id/raw_model",
		}},
		Note: "★ 条件返回的两个字段前端声明成可选 ⇒ ★ 口径自洽 ★",
	},
	{
		ID:         "topology-providers-today",
		FrontFile:  "web/src/api/topology.ts",
		FrontIface: "TopologyProvidersToday",
		GoSources: []goSource{{
			File: "admin/topology_providers_today.go",
			Func: "handleTopologyProvidersToday",
			Expect: []string{
				"day_utc", "degraded", "error_code", "generated_at", "items",
				"rollup_cadence", "source_high_watermark", "tenant_scope", "totals",
				"window", "window_start_utc",
			},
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
		GoSources: []goSource{
			{
				File: "admin/topology_providers_today.go",
				Func: "handleTopologyProvidersToday",
				Expect: []string{
					"day_utc", "degraded", "error_code", "generated_at", "items",
					"rollup_cadence", "source_high_watermark", "tenant_scope", "totals",
					"window", "window_start_utc",
				},
				Note: "★ providers-today：**必然只有 4 个**（★ 三条响应路径取交集 ★）、★ 可能 11 个 ★",
			},
			{
				File: "admin/topology_models_today.go",
				Func: "handleTopologyModelsToday",
				Expect: []string{
					"day_utc", "degraded", "error_code", "generated_at", "items",
					"rollup_cadence", "source_high_watermark", "tenant_scope",
					"total_requests", "truncated", "window",
				},
				Note: "★ models-today：**没有 window_start_utc**、★ 多 total_requests/truncated；★ 必然 6 个 ★",
			},
			{
				File: "admin/topology_clients_today.go",
				Func: "handleTopologyClientsToday",
				Expect: []string{
					"day_utc", "degraded", "error_code", "generated_at", "items",
					"rollup_cadence", "source_high_watermark", "tenant_scope",
					"total_requests", "truncated", "window", "window_start_utc",
				},
				Note: "★ clients-today：与 models-today 相同、★ 多 window_start_utc；★ 必然 6 个 ★",
			},
		},
		Note: "★ **一份前端声明服务三个端点** ⇒ ★ 必然取交集（**三个**：day_utc/generated_at/items ★）、★ " +
			"可能取并集（**十三个** ★）；★ 消费方读 totals 时取的是 providers-today ⇒ ★ 无真 bug ★",
	},
}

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

// contractShapes 取一个契约各 Go 来源的响应形状（★ 源码现读、★ 不缓存 ★）。
func (r *Repo) contractShapes(c endpointContract) ([]goResponseShape, error) {
	var out []goResponseShape
	for _, s := range c.GoSources {
		src, err := r.read(s.File)
		if err != nil {
			return nil, err
		}
		shape, err := goResponseShapeOf(src, s.Func)
		if err != nil {
			return nil, err
		}
		out = append(out, shape)
	}
	return out, nil
}

// alwaysKeys 取契约的「必然返回」键集（★ 多来源取交集 ★）。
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

// allKeys 取契约的「可能返回」键集（★ 多来源取并集 ★）。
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

// C10：★ 登记的 Go 真值必须与 Go 源码**逐字一致** ★。
//
// ★★★ **★ 为什么必须有它（★ 本轮的核心教训 ★）★★★：
//
//	★ 上一轮 C9 的 Go 真值是「**手写登记**」、★ 而那份登记是**照抄自动提取结果**的 ★
//	★ ⇒ ★ 自动提取把**嵌套键**当成了顶层键（★ `last_error_at` ★）★
//	★ ⇒ ⇒ ★ **登记包庇了一处真漂移** ★
//	★ ⇒ ⇒ ★★ **登记必须被源码验证** ⇒ ★★ 人工声明 ＋ 机器校验 ★★ ★
//
// ★★★ **判据方向（★ 双向精确相等 ★）★★★：
//
//	★ · Go 加了键 ⇒ ★ 红（★ 登记落后于源码 ⇒ 前端也没跟上 ★）
//	★ · Go 删了键 ⇒ ★ 红（★ 登记承诺了后端没有的能力 ★）
//	★ ⇒ ⇒ **只有「契约真的变了」才会红** ★
func (r *Repo) checkEndpointContractTruth() ([]Violation, error) {
	var out []Violation
	for _, c := range endpointContracts {
		for _, s := range c.GoSources {
			src, err := r.read(s.File)
			if err != nil {
				return nil, err
			}
			shape, err := goResponseShapeOf(src, s.Func)
			if err != nil {
				out = append(out, Violation{CheckEndpointContractTruth, s.File,
					fmt.Sprintf("端点 %s（%s#%s）：Go 响应形状提取失败：%v",
						c.ID, s.File, s.Func, err)})
				continue
			}
			extracted := shape.All()
			missing, extra := setEqual(s.Expect, extracted)
			if len(missing) == 0 && len(extra) == 0 {
				continue
			}
			out = append(out, Violation{CheckEndpointContractTruth, s.File,
				fmt.Sprintf("端点 %s（%s#%s）：登记的 Go 真值与源码不一致（★ 登记缺少 %s；"+
					"源码多出 %s ★）⇒ ⇒ 请同步更新登记与前端声明（★ 形态：%s ★）",
					c.ID, s.File, s.Func, joinList(missing), joinList(extra), s.Note)})
		}
	}
	return out, nil
}

// sourceLabel 列出契约的 Go 侧来源（★ 稳定键、★ 不含行号 ★）。
func (c endpointContract) sourceLabel() string {
	var parts []string
	for _, s := range c.GoSources {
		parts = append(parts, s.File+"#"+s.Func)
	}
	return strings.Join(parts, "、")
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
