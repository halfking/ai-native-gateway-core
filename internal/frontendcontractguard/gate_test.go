package frontendcontractguard_test

// AUDIT-GUARD: 本文件的门**必须随包在 CI 上执行** ⇒ 该包已登记进 Makefile 的
// GUARD_PACKAGES ⇒ ⇒ 它进 `guards-fast` ⇒ ⇒ 进 **codeup 载体**
// （★ 本仓唯一在跑的载体 ★）。

// gate_test.go —— 「前端契约闭集必须与 Go 真源一致」门（★ 2026-12-01 架构降熵轮立项 ★）
//
// ★★ **这道门立的是哪条规矩 ★★：
//
//	★ 前端有一批「把后端的枚举/类型**抄成一份 TS 声明**」的地方 ⇒ ★ 抄本会漂 ★
//	★★ 实测漂移都造成**用户可见故障**、★ 且**类型系统抓不到**（★ 值来自网络 ★）：
//	  ① 执行状态闭集（★ 多两个后端从不产出的值、★ 漏三个后端真会产出的值 ★）
//	  ② `pending_unknown` 声明成数字（★ 后端是分桶对象 ⇒ 页面渲染 `[object Object]` ★）
//	  ③ `group_by` 闭集（★ 三个值后端不认 ⇒ ★ **用户点一下就 400** ★）
//	  ④ `danger_level` 声明成字符串（★ 后端是 int ⇒ ★ 色调恒为 muted ★）
//	★ ⇒ 本门要求：★ 这些声明**必须与 Go 源码里的真源逐项一致** ★。
//
// ★★ **★ 负控是本门的牙齿 ★★**：★
//	★ 若判据恒绿（★ 例如正则失配、★ 路径写错 ★）⇒ ⇒ 门形同虚设
//	  ⇒ ⇒ **比没有门更坏**（★ 它会给出「已覆盖」的假信号 ★）。
//	★ ⇒ 本文件用**逐条改坏**证明：★ 每条判据都会**精确红**、★ 且点名自己那一条。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/frontendcontractguard"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatalf("找不到仓根（go.mod）")
	return ""
}

// contractFiles 是本门要读的全部文件（★ 负控用的临时仓也只放这些 ★）。
var contractFiles = []string{
	frontendcontractguard.FileMobileErrorPlaybook,
	frontendcontractguard.FileMobileUsageEnhanced,
	frontendcontractguard.FileMobileModules,
	frontendcontractguard.FileMobileKeys,
	frontendcontractguard.FileDesktopKeys,
	frontendcontractguard.FileGoErrorPlaybook,
	frontendcontractguard.FileGoErrorEngine,
	frontendcontractguard.FileGoUsageEnhanced,
	frontendcontractguard.FileGoSettingsSpec,
	frontendcontractguard.FileDesktopOpsOverview,
	frontendcontractguard.FileMobileOpsOverview,
	frontendcontractguard.FileGoOpsOverview,
	// ★ C9/C10 需要的文件（★ 负控的临时仓只复制这张清单 ★）★
	frontendcontractguard.FileDesktopMemora,
	frontendcontractguard.FileDesktopProxy,
	frontendcontractguard.FileDesktopTurns,
	frontendcontractguard.FileDesktopLogs,
	frontendcontractguard.FileDesktopRouting,
	frontendcontractguard.FileDesktopTopology,
	frontendcontractguard.FileMobileLiveTopology,
	frontendcontractguard.FileMobileRequestLogs,
	frontendcontractguard.FileGoMemoraHandlers,
	frontendcontractguard.FileGoProxy,
	frontendcontractguard.FileGoTurnsFilterOptions,
	frontendcontractguard.FileGoLogs,
	frontendcontractguard.FileGoRouting,
	frontendcontractguard.FileGoTopologyProviders,
	frontendcontractguard.FileGoTopologyModels,
	frontendcontractguard.FileGoTopologyClients,
	// ★ C11 的路由表需要**路由注册文件**（★ 临时仓里没有它 ⇒ 路由表为空 ⇒ C11 假红 ★）
	frontendcontractguard.FileGoAdminHandler,
	// ★ L224 轮扩面涉及的文件（★ 负控的临时仓也要能读到它们 ★）
	frontendcontractguard.FileDesktopCredentialMonitor,
	frontendcontractguard.FileDesktopFormatAnomalies,
	frontendcontractguard.FileDesktopDataInit,
	frontendcontractguard.FileDesktopSystem,
	frontendcontractguard.FileDesktopSettings,
	frontendcontractguard.FileDesktopRequestAnomalies,
	frontendcontractguard.FileDesktopFreePool,
	frontendcontractguard.FileDesktopPromptInjection,
	frontendcontractguard.FileGoCredentialMonitor,
	frontendcontractguard.FileGoCredentialRoutingLog,
	frontendcontractguard.FileGoFormatAnomalies,
	frontendcontractguard.FileGoDataLifecycleDataInit,
	frontendcontractguard.FileGoTopologyPlugins,
	frontendcontractguard.FileGoTopologyProviderKinds,
	frontendcontractguard.FileGoMisc,
	frontendcontractguard.FileGoBasicConfig,
	frontendcontractguard.FileGoRequestAnomalies,
	frontendcontractguard.FileGoPromptInjection,
	// ★ L227 轮扩面涉及的文件（★ 负控的临时仓也要能读到它们 ★）
	"admin/auth_captcha.go",
	"admin/auto_route_tuning.go",
	"admin/candidate_failure_handlers.go",
	"admin/connection_registry.go",
	"admin/credential_monitor.go",
	"admin/credential_monitor_heatmap.go",
	"admin/data_horizon.go",
	"admin/data_lifecycle_attachments.go",
	"admin/data_lifecycle_attachments_filesystem.go",
	"admin/data_lifecycle_blobs.go",
	"admin/data_lifecycle_storage.go",
	"admin/diagnostics_credential.go",
	"admin/free_pool_extra.go",
	"admin/log_management.go",
	"admin/logs_body_cache.go",
	"admin/market_compare.go",
	"admin/market_model_platforms.go",
	"admin/request_actions.go",
	"admin/auth.go",
	"admin/routing.go",
	"admin/storage_config.go",
	"admin/storage_migration.go",
	"admin/systemmonitor_handlers.go",
	"admin/user_usage_stats_v2.go",
	"admin/vendor_credential_error_handlers.go",
	"web-mobile/src/api/alerts.ts",
	"web-mobile/src/api/auth.ts",
	"web-mobile/src/api/credentialHeatmap.ts",
	"web-mobile/src/api/credentialWriteOps.ts",
	"web-mobile/src/api/credentialsOps.ts",
	"web-mobile/src/api/systemMonitor.ts",
	"web/src/api/admin.ts",
	"web/src/api/auth.ts",
	"web/src/api/connection-registry.ts",
	"web/src/api/credential-monitor.ts",
	"web/src/api/dataHorizon.ts",
	"web/src/api/free-pool.ts",
	"web/src/api/logs.ts",
	"web/src/api/market.ts",
	"web/src/api/requestActions.ts",
	"web/src/api/routing.ts",
	"web/src/api/tuning.ts",
	"web/src/api/vendor-credential-error.ts",
	// ★ L231 轮扩面涉及的文件（★ 负控的临时仓也要能读到它们 ★）
	"admin/compression_sessions.go",
	"admin/compression_stats.go",
	"admin/maas_handlers.go",
	"admin/model_integrity.go",
	"admin/model_name_mapping.go",
	"admin/node_health.go",
	"admin/probe_dashboard.go",
	"admin/session_online.go",
	"admin/session_state_handlers.go",
	"admin/turns_sessions.go",
	"admin/usage.go",
	"api/approval_handler.go",
	// ★ `/api/admin/approvals` 的**路由注册**在网关装配里（★ `cmd/gateway/main.go` ★）
	// ★ ⇒ ★ 不复制它 ⇒ ★ 临时仓的路由表里**没有这条** ⇒ ★ C11「路径不存在」假红 ★
	// ★ ⇒ ★ 实测：★ 加上它之后、★ 93 条登记路径里**只有这一条**的解析结果改变 ★
	"cmd/gateway/main.go",
	"web-mobile/src/api/autoRouteInsights.ts",
	"web-mobile/src/api/modelIntegrity.ts",
	"web-mobile/src/api/probeTimelineCache.ts",
	"web-mobile/src/api/routingLog.ts",
	// ★ L242 轮扩面涉及的文件（★ 负控的临时仓也要能读到它们 ★）
	// ★ ★★ **为什么这三份都要 ★**：★
	//	★ `web/src/api/usage.ts` ＝ 前端声明（★ 两条 usage-trend 端点 ★）★
	//	★ `admin/usage_trend_v2.go` ＝ Go 侧**路径分发器**（★ 被裁剪的那个 ★）★
	//	★ `admin/usage_trend_series.go` ＝ 响应类型的**声明文件**（★ `usageTrendModelsResponse` ★）
	//	★   （★ 结构体类型不在分发器本文件 ⇒ ★ 不复制它 ⇒ ★ 形状提不出来 ⇒ ★ **假红** ★）★
	"admin/usage_trend_v2.go",
	"admin/usage_trend_series.go",
	"web/src/api/usage.ts",
	"web-mobile/src/api/sessions.ts",
	"web-mobile/src/api/turnsSessions.ts",
	"web/src/api/approval.ts",
	"web/src/api/compression.ts",
	"web/src/api/maas.ts",
	"web/src/api/models.ts",
	"web/src/api/node-health.ts",
	"web/src/api/session.ts",
	"web/src/api/tenants.ts",
	// ★ L303 轮扩面涉及的文件（★ 负控的临时仓也要能读到它们 ★）
	// ★ ★★ **为什么这一条要 ★**：★
	//	★ `web/src/api/integrity.ts` ＝ 桌面端的**三条** model-integrity 声明 ★
	//	  ★ （★ `GetModelIntegrityResponse`／★ `GetModelIntegritySummaryResponse`／★ `GetModelIntegrityDriftResponse` ★）★
	//	★ ⇒ ★ 而它们的 Go 侧**四叶子分发器**（★ `admin/model_integrity.go` ★）**已在 L231 轮那组里** ★
	//	★ ⇒ ★ ⇒ ★ 缺这一条 ⇒ ★ 负控的临时仓里**读不到前端声明** ⇒ ★ **假红** ★
	"web/src/api/integrity.ts",
}

// tempRepo 造一个只含本门所需文件的临时仓（★ 供负控改坏 ★）。
func tempRepo(t *testing.T) string {
	t.Helper()
	src := repoRoot(t)
	dst := t.TempDir()
	for _, rel := range contractFiles {
		b, err := os.ReadFile(filepath.Join(src, rel))
		if err != nil {
			t.Fatalf("读 %s: %v", rel, err)
		}
		p := filepath.Join(dst, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("建目录 %s: %v", p, err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatalf("写 %s: %v", p, err)
		}
	}
	return dst
}

// mutate 改坏临时仓里的一个文件（★ old → new ★）。
//
// ★★★ **★ 为什么强制「锚点必须唯一」（★ 本轮实测踩到的坑 ★）★★★：
//
//	★ 负控锚点是**源码文本** ⇒ ★ 若同一段文本在文件里出现多次 ⇒ ★
//	  ★ `strings.Replace(…, 1)` 只改**第一处** ⇒ ★ 变异可能落在**别的 interface** 里 ★
//	★ ⇒ ★ 门看不见 ⇒ ★ **负控静默失灵**（★ 本轮 C9 负控 ① 就是这么失灵的 ★
//	  ★ 锚点 `last_error_at: string | null` 在 memora.ts 里出现两次：★
//	    ★ `MemoraSinkStats`（★ 嵌套、★ Go 确实返回 ★）与 `MemoraStatus`（★ 顶层、★ Go 不返回 ★）★
//	  ★ ⇒ ★ 变异落在前者 ⇒ ★ **门绿** ⇒ ★ 而负控却以为自己在验 C9 ★）
//	★ ⇒ ⇒ ★ **锚点歧义 = 负控失灵** ⇒ ★ 这里直接判失败、★ 不让歧义溜过去 ★
func mutate(t *testing.T, root, rel, old, new string) {
	t.Helper()
	p := filepath.Join(root, rel)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("读 %s: %v", rel, err)
	}
	s := string(b)
	n := strings.Count(s, old)
	if n != 1 {
		t.Fatalf("★ 负控锚点在 %s 里出现 %d 次（★ 必须恰好一次、★ 否则变异会落错位置 ★）：%q",
			rel, n, old)
	}
	if err := os.WriteFile(p, []byte(strings.Replace(s, old, new, 1)), 0o644); err != nil {
		t.Fatalf("写 %s: %v", rel, err)
	}
}

// TestContractRepoIsGreen —— ★ 主判据：★ 真实仓上五条判据全绿 ★。
//
// ★★★ **这条是「真实读数」★★★：★ 它跑在**真实前端源码与真实 Go 源码**上 ⇒ ⇒
//
//	★ 任何前端契约漂移 ⇒ ⇒ **当场红** ★★。
func TestContractRepoIsGreen(t *testing.T) {
	root := repoRoot(t)
	vs, err := frontendcontractguard.NewRepo(root).Check()
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if len(vs) != 0 {
		for _, v := range vs {
			t.Errorf("★ 契约漂移：%s", v)
		}
		t.Fatalf("期望零违规，实际 %d 条", len(vs))
	}
}

// TestEachCheckDetectsDrift —— ★★ 逐条负控：★ 改坏一处 ⇒ **恰好**红对应那一条 ★★。
//
// ★★★ **为什么必须「恰好」而不只是「会红」★★★：
//
//	★ 若改坏 A 却报出 B ⇒ ⇒ 说明判据的**定位**错了 ⇒ ⇒ 它在真仓上绿也只是**碰巧** ★
//	★ ⇒ ⇒ 每条负控都断言「违规集合里包含本条、且不含其它条」 ★★。
func TestEachCheckDetectsDrift(t *testing.T) {
	cases := []struct {
		name string
		// expect 是期望红的那几条检查 ID（★ 集合必须**恰好**相等 ★）。
		expect []string
		// expectNone 表示「这次改坏**必须零违规**」（★ L224 轮新增的语义 ★）。
		//
		// ★★★ **为什么需要它（★ 真源归一后的新语义 ★）★★★：
		//
		//	★ C10 被删后、★ 「Go 侧新增／删除一个**前端没声明**的键」**不再红** ★
		//	★ ⇒ ★ 那是**无害方向**（★ 运行时不受影响 ★）★
		//	★ ⇒ ★ 但「不红」必须是**被钉死的**（★ 而不是「没人测过」★）★★
		expectNone bool
		file       string
		old        string
		new        string
	}{
		{
			name:   "C1：前端执行状态集多一个后端不产出的值",
			expect: []string{frontendcontractguard.CheckExecutionStatuses},
			file:   frontendcontractguard.FileMobileErrorPlaybook,
			old:    "export const EXECUTION_STATUSES = ['succeeded', 'failed', 'skipped', 'awaiting_approval', 'no_action'] as const",
			new:    "export const EXECUTION_STATUSES = ['running', 'success', 'failed', 'skipped'] as const",
		},
		{
			name:   "C2：pending_unknown 又被抄成数字",
			expect: []string{frontendcontractguard.CheckPendingUnknownType},
			file:   frontendcontractguard.FileMobileErrorPlaybook,
			old:    "  pending_unknown?: Record<string, number>",
			new:    "  pending_unknown?: number",
		},
		{
			name:   "C3：group_by 闭集混进后端不认的维度",
			expect: []string{frontendcontractguard.CheckCostTrendGroupBys},
			file:   frontendcontractguard.FileMobileUsageEnhanced,
			old:    "export const COST_TREND_GROUP_BYS = ['model', 'provider', 'intent', 'work_type', 'api_key'] as const",
			new:    "export const COST_TREND_GROUP_BYS = ['model', 'provider', 'key', 'application', 'tenant'] as const",
		},
		{
			name:   "C4：danger_level 又被抄成字符串",
			expect: []string{frontendcontractguard.CheckDangerLevelType},
			file:   frontendcontractguard.FileMobileModules,
			old:    "  danger_level: number",
			new:    "  danger_level: string",
		},
		{
			name:   "C6：桌面端 payload 键集与移动端分叉",
			expect: []string{frontendcontractguard.CheckPayloadKeysParity},
			file:   frontendcontractguard.FileDesktopOpsOverview,
			old:    "  runtime_metrics_summary?: OpsRuntimeMetric[]\n}",
			new:    "  runtime_metrics_summary?: OpsRuntimeMetric[]\n  legacy_extra_key?: string\n}",
		},
		{
			name:   "C7：桌面端数据面表键集与 Go 不符",
			expect: []string{frontendcontractguard.CheckDataPlaneKeys},
			file:   frontendcontractguard.FileDesktopOpsOverview,
			old:    "  'licenses',\n] as const",
			new:    "  'licenses',\n  'not_a_real_table',\n] as const",
		},
		{
			name:   "C8：桌面端 fault_stats 键集与移动端分叉",
			expect: []string{frontendcontractguard.CheckStatSubShapes},
			file:   frontendcontractguard.FileDesktopOpsOverview,
			old:    "export interface OpsFaultStats {\n  open_events: number\n}",
			new:    "export interface OpsFaultStats {\n  open_events: number\n  total?: number\n}",
		},
		{
			name:   "C5：移动端密钥启停又退回 POST",
			expect: []string{frontendcontractguard.CheckKeyWriteMethod},
			file:   frontendcontractguard.FileMobileKeys,
			old:    "req<{ message: string }>('PATCH', `/api/keys/${id}/disable`",
			new:    "req<{ message: string }>('POST', `/api/keys/${id}/disable`",
		},
		{
			// ★★★ **C9 负控 ①：★ 前端给端点加一个后端不返回的**必填**字段 ★★★
			// ★ 判据口径 = 「必填字段 ⊆ Go 的**必然返回**键集」★
			// ★ ⇒ ★ 这条同时命中 C9 的两条规则（★ 必填越界 ＋ 死声明 ★）⇒ ★ 仍是 {C9} ★
			//
			// ★★★ **锚点为什么必须唯一（★ 本轮实测的失灵根因 ★）★★★：
			//
			//	★ 首版锚点取 `last_error_at: string | null` ⇒ ★ **该文本在 memora.ts 里出现两次** ★
			//	★   （★ `MemoraSinkStats` 的 ＋ `MemoraStatus` 的 ★）★
			//	★ ⇒ ★ `Replace(…, 1)` 只改**第一处**（★ `MemoraSinkStats` ★）★
			//	★ ⇒ ★ **`MemoraStatus` 根本没被改** ⇒ ★ 门绿 ⇒ ★ **负控失灵** ★
			//	★ ⇒ ⇒ ★ 锚点改成 `interface 头 ＋ 首字段` ⇒ ★ **唯一定位到目标 interface** ★
			name:   "C9：前端给已登记端点加一个后端不返回的必填字段",
			expect: []string{frontendcontractguard.CheckEndpointContracts},
			file:   frontendcontractguard.FileDesktopMemora,
			old:    "export interface MemoraStatus {\n  enabled: boolean\n",
			new:    "export interface MemoraStatus {\n  enabled: boolean\n  never_returned_field: string\n",
		},
		{
			// ★★★ **C9 负控 ②：★ 把已改成可选的 api_keys 改回必填 ★★★
			// ★ 这一条守的是 L222 轮那笔真实修复（★ api_keys 后端从不返回 ★）
			// ★ ⇒ ★ 「必填」⇒ ★ 越出「必然返回」键集 ⇒ ★ 红 ★
			name:   "C9：已改成可选的 api_keys 被改回必填（后端从不返回它）",
			expect: []string{frontendcontractguard.CheckEndpointContracts},
			file:   frontendcontractguard.FileDesktopTurns,
			old:    "  api_keys?: TurnsAPIKeyOption[]\n",
			new:    "  api_keys: TurnsAPIKeyOption[]\n",
		},
		{
			// ★★★ **C9 负控 ③：★ 死字段豁免的**棘轮** ★★★
			// ★ 「后端开始返回 api_keys」⇒ ★ 豁免必须**立刻失效** ★
			// ★ ⇒ ★ C9 红（★ 豁免失效 ★）＋ C10 红（★ 登记落后于源码 ★）★
			name:   "C9：后端开始返回 api_keys ⇒ 死字段豁免的棘轮应当触发",
			expect: []string{frontendcontractguard.CheckEndpointContracts},
			file:   frontendcontractguard.FileGoTurnsFilterOptions,
			old:    "\tStatusCodes []string `json:\"status_codes\"`\n",
			new:    "\tStatusCodes []string `json:\"status_codes\"`\n\tAPIKeys    []string `json:\"api_keys\"`\n",
		},
		{
			// ★★★ **L242 轮负控：★ 「按路径裁剪」多抓得到的那一类漂移 ★★★**
			//
			// ★★★ **★ 这条负控证明的是「**能力差**」（★ 而不是「接线没接上」★）★★★**：
			//
			//	★ `UsageTrendModelsResponse`（★ `/api/admin/usage/v2/trend-models` ★）与
			//	  `UsageTrendSeriesResponse`（★ `/api/admin/usage/v2/trend-series` ★）
			//	  ★ **共用同一个分发器** `handleUsageTrendV2` ★
			//	★ ⇒ ★ **全量口径**下两条端点的形状**一样宽**（★ 都是两条分支的并集 ★）★
			//	★ ⇒ ★ 往 models 的声明里塞一个**只有 series 才返回**的键（★ `series` ★）★
			//	★   ★ **全量口径下抓不到**（★ 并集里有它 ⇒ ★ 不算死声明 ★）★ ★★
			//	★   ★ **按路径裁剪后抓得到**（★ models 的形状里没有它 ⇒ ★ 死声明 ★）★★
			//
			// ★★★ **★ 而「接线有没有接上」由**另一条证据**钉（★ 别混为一谈 ★）★★★：
			//
			//	★ **那 2 条新登记本身**就是活证据：★ 不接裁剪 ⇒ ★ 它们的必填字段
			//	  （★ `models`／★ `series`／★ `bucket_minutes`／★ `top` ★）**不在**「必然返回」里 ★
			//	  ⇒ ★ **门当场红**（★ 实测：★ 变异后报「必填越界」★）★★
			//	★ ⇒ ★ 本负控守的是**另一件事**：★ 「跨端点的死声明**抓得到**」★
			//	  ⇒ ★ 它的「死声明」信号在**去掉裁剪后消失**（★ 实测 ★）⇒ ★ 它**有牙齿** ★★
			name:   "L242：usage-trend 的 models 端点声明了只有 series 才返回的键（死声明）",
			expect: []string{frontendcontractguard.CheckEndpointContracts},
			file:   "web/src/api/usage.ts",
			old:    "export interface UsageTrendModelsResponse {\n  start: string\n",
			new:    "export interface UsageTrendModelsResponse {\n  start: string\n  series: UsageTrendSeriesEntry[]\n",
		},
		{
			// ★★★ **L224 轮新语义 ①：★ Go 侧新增一个**前端没声明**的键 ⇒ ★ **不得红** ★★★
			//
			// ★★★ **为什么这条现在必须「零违规」（★ 真源归一的直接后果 ★）★★★：
			//
			//	★ 旧形态：★ 登记里有一份**手写的 Go 键集** ⇒ ★ Go 加键 ⇒ 「登记落后」⇒ ★ 红 ★
			//	★ L224 轮：★ **删掉那份手写键集**（★ 真源归一 ⇒ ★ Go 源码是唯一真源 ★）★
			//	★ ⇒ ★ 「Go 加了一个前端没声明的键」**不再有任何判据会红** ★
			//	★ ⇒ ★ 那是**无害方向**（★ 前端没声明它、★ 运行时也不受影响 ★）★
			//	★ ⇒ ★ 但「不红」必须**被钉死**（★ 否则没人知道它是不红、还是没人测过 ★）★★
			name:       "L224：Go 侧新增一个前端没声明的键（无害方向 ⇒ 必须零违规）",
			expectNone: true,
			file:       frontendcontractguard.FileGoMemoraHandlers,
			old:        "\t\tresp[\"sink_paused\"] = true\n",
			new:        "\t\tresp[\"sink_paused\"] = true\n\t\tresp[\"brand_new_key\"] = true\n",
		},
		{
			// ★★★ **L224 轮新语义 ②：★ Go 侧删掉一个**前端没声明**的键 ⇒ ★ **不得红** ★★★
			//
			// ★ 删的是 `security_pattern_sync`（★ 前端**没声明**它 ★）⇒ ★ C9 不红 ★
			// ★ ⇒ ★ C10 已删 ⇒ ★ 整体零违规 ⇒ ★ 负控把这条**钉死** ★
			// ★ `_ = block` 是为了不让 `block` 变量变成「声明未使用」（★ Go 会编译报错 ★）
			name:       "L224：Go 侧删掉一个前端没声明的键（无害方向 ⇒ 必须零违规）",
			expectNone: true,
			file:       frontendcontractguard.FileGoMemoraHandlers,
			old:        "\t\tresp[\"security_pattern_sync\"] = block\n",
			new:        "\t\t_ = block\n",
		},
		{
			// ★★★ **C9 负控 ④：★ 把 `selection_error` 改回必填 ★★★
			// ★ 这一条守的是 L223 轮那笔真实修复（★ Go 侧只在「选点失败」分支里写它 ★）
			// ★ ⇒ ★ 改回必填 ⇒ ★ 它不在 Go 的**必然返回**键集里 ⇒ ★ C9 红 ★
			name:   "C9：条件返回的 selection_error 被改回必填",
			expect: []string{frontendcontractguard.CheckEndpointContracts},
			file:   frontendcontractguard.FileDesktopProxy,
			old:    "  selection_error?: string\n",
			new:    "  selection_error: string\n",
		},
		{
			// ★★★ **C10 负控 ③：★ Go 侧把一个**两端都声明**的键改掉 ★★★
			// ★ ⇒ ⇒ **C9 与 C10 同时红**（★ 两个判据各自说对了一件事 ★）
			//   ★ ★ C9：★ 前端声明的 `totals` 不在 Go 的可能键集里 ⇒ ★ **死声明** ★
			//   ★ ★ C10：★ 登记与源码不一致 ★
			name:   "C9：Go 侧把两端都声明的 totals 改名（前端死声明 ⇒ C9 红）",
			expect: []string{frontendcontractguard.CheckEndpointContracts},
			file:   frontendcontractguard.FileGoTopologyProviders,
			old:    "`json:\"totals\"`",
			new:    "`json:\"totals_x\"`",
		},
		{
			// ★★★ **L224 轮新语义 ③：★ Go 侧删掉一个**前端没声明**的键 ★★★
			// ★ ⇒ ⇒ **零违规**（★ 前端没声明它 ⇒ ★ C9 不判它；★ C10 已删 ★）
			// ★ ★ 这是「无害方向」的第三个实例 ⇒ ★ 三条一起把新语义钉死 ★★
			name:       "L224：Go 侧删掉前端没声明的 query_window_start（无害方向 ⇒ 必须零违规）",
			expectNone: true,
			file:       frontendcontractguard.FileGoLogs,
			old:        "\tresp[\"query_window_start\"] = start\n",
			new:        "\t_ = start // negative control：该键已从响应里去掉\n",
		},
		{
			// ★★★ **C11 负控 ①：★ 登记的端点路径在 Go 路由表里**不存在** ★★★
			//
			// ★ 改的是**路由注册本身**（★ 把路径写错 ★）⇒ ★ 登记里的路径再也匹配不到 ★
			// ★ ⇒ ★ C11 红（★ 「路径不存在」★）
			// ★ ⇒ ★ **C9 不红**（★ C9 用的是登记的 `文件#函数`、★ 与路由无关 ★）⇒ ★ 负控精确 ✔
			name:   "C11：Go 侧的路由路径与登记的不一致（路径不存在）",
			expect: []string{frontendcontractguard.CheckEndpointAttribution},
			file:   frontendcontractguard.FileGoAdminHandler,
			old:    `mux.HandleFunc("/api/system/memora-status", h.admin(h.handleMemoraStatus))`,
			new:    `mux.HandleFunc("/api/system/memora-status-typo", h.admin(h.handleMemoraStatus))`,
		},
		{
			// ★★★ **C11 负控 ②：★ 路由的 handler 换成了另一个函数 ★★★
			//
			// ★ 改的是**路由注册的 handler**（★ 指向一个不相关的函数 ★）
			// ★ ⇒ ★ 登记的 Go 来源 `handleMemoraStatus` **既不是 handler、★ 也没被它调用** ★
			// ★ ⇒ ★ C11 红（★ 「来源没有归属到任何端点」★）
			// ★ ⇒ ★ **C9 不红**（★ C9 只看登记的 `文件#函数` ★）⇒ ★ 负控精确 ✔
			//
			// ★★★ **★ 这条负控守的正是「登记指向错误的函数」这个缺口 ★★ ★
			// ★ ★★ 它是 L224 轮立项 C11 的**根因**本身 ★★
			name:   "C11：路由的 handler 被换成另一个函数（登记的来源不再归属）",
			expect: []string{frontendcontractguard.CheckEndpointAttribution},
			file:   frontendcontractguard.FileGoAdminHandler,
			old:    `mux.HandleFunc("/api/system/memora-status", h.admin(h.handleMemoraStatus))`,
			new:    `mux.HandleFunc("/api/system/memora-status", h.admin(h.handleSystemVersion))`,
		},
		{
			// ★★★ **Go 侧负控（★ L215 轮补上 ★）** ★★★
			//
			// ★ **为什么必须有它（★ 上一轮没它时漏掉的那件事 ★）**：
			//
			//	★ 上一轮 C7 的负控**只改前端**（★ 往 OPS_DATA_PLANE_KEYS 里塞一个假表名 ★）
			//	★ ⇒ ⇒ **Go 侧真值到底提取得准不准、★ 从来没被验过** ★
			//	★ ⇒ ⇒ 本轮实测坐实：★ 真值提取吃的是**一个纯偶然的书写形态** ★
			//	  （★ `[]tableSpec{{"k", q}, ...}` 的位置写法 ★）⇒ ★ 换等价写法就假红 ★
			//	★ ⇒ ⇒ **这条负控把「Go 侧真值漂移」也纳入覆盖** ★
			//
			// ★ **锚点为什么选 SQL 里的表名（★ 而不是整个 struct 字面量 ★）**：
			//
			//	★ 负控锚点是**源码文本**⇒ ⇒ **源码一改、锚点就没了** ⇒ ⇒ 负控自身失效
			//	  （★ 本轮实测踩到：★ 把 spec 改成具名字段写法后、★ 锚点 `{"download_events", …}`
			//	    消失 ⇒ ★ 负控直接报「锚点不在文件里」⇒ ★ **门红了、但红的原因与契约无关** ★）
			//	★ ⇒ ⇒ ★ **锚点必须选「语义位置」而非「书写形态」** ★（★ L206「门禁键用稳定键」同族 ★）
			//	★ ⇒ ⇒ SQL 里的表名是**语义位置**（★ 表名一定在那儿 ★）⇒ ★ 结构体怎么写都不影响它 ★
			name:   "C7：Go 侧真值表名被改（双来源不一致）",
			expect: []string{frontendcontractguard.CheckDataPlaneKeys},
			file:   frontendcontractguard.FileGoOpsOverview,
			old:    "SELECT COUNT(*)::int FROM download_events",
			new:    "SELECT COUNT(*)::int FROM download_eventz",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := tempRepo(t)
			mutate(t, root, tc.file, tc.old, tc.new)

			vs, err := frontendcontractguard.NewRepo(root).Check()
			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			got := map[string]bool{}
			for _, v := range vs {
				got[v.CheckID] = true
				t.Logf("★ 负控命中：%s", v)
			}
			if tc.expectNone {
				// ★ 「无害方向」⇒ ★ 必须**零违规**（★ 把新语义钉死 ★）★★
				if len(vs) != 0 {
					t.Fatalf("★ 负控失灵：这次改坏**应当零违规**、却报出 %d 条：%v", len(vs), vs)
				}
				return
			}
			want := map[string]bool{}
			for _, id := range tc.expect {
				want[id] = true
			}
			for id := range want {
				if !got[id] {
					t.Errorf("★ 负控失灵：改坏后 %s 没红", id)
				}
			}
			for id := range got {
				if !want[id] {
					t.Errorf("★ 负控不精确：期望红 %v、却报出 %s", tc.expect, id)
				}
			}
			if t.Failed() {
				t.FailNow()
			}

			// 还原 ⇒ 必须重新变绿（★ 证明红是「改动引起」的、★ 不是「本来就红」 ★）。
			mutate(t, root, tc.file, tc.new, tc.old)
			vs2, err := frontendcontractguard.NewRepo(root).Check()
			if err != nil {
				t.Fatalf("Check(还原): %v", err)
			}
			if len(vs2) != 0 {
				t.Fatalf("★ 还原后仍有违规：%v", vs2)
			}
		})
	}
}

// TestGoSideDriftAlsoRed —— ★ 后端一侧漂移也要红（★ 门是**双向**的 ★）。
//
// ★★★ **为什么必须双向 ★★★：★
//
//	★ 只盯前端 ⇒ ⇒ 后端改了枚举、前端没跟上时**门不红** ★
//	★ ⇒ ⇒ 那正是最常见的漂移方向（★ 后端加了一个状态值 ★）⇒ ⇒ 必须也能红 ★★。
func TestGoSideDriftAlsoRed(t *testing.T) {
	root := tempRepo(t)
	mutate(t, root, frontendcontractguard.FileGoErrorPlaybook,
		`StatusNoAction         = "no_action"`,
		`StatusNoAction         = "no_action"`+"\n\t"+`StatusArchived        = "archived"`)

	vs, err := frontendcontractguard.NewRepo(root).Check()
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	found := false
	for _, v := range vs {
		if v.CheckID == frontendcontractguard.CheckExecutionStatuses {
			found = true
			t.Logf("★ 负控命中（后端侧）：%s", v)
		}
	}
	if !found {
		t.Fatalf("★ 后端侧漂移未被抓到：%v", vs)
	}
}
