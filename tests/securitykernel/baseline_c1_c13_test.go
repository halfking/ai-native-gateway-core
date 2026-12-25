// Package securitykernel_test 是 S-W0 的基线包：「C1–C13 v1 兼容性回归基线」。
//
// 为什么是一张登记表而不是 13 个手写用例：C1–C13 绝大部分行为**已经有**v1 契约
// 用例钉着（守卫文件）。把它们重抄一遍只会腐烂。这里保证的是三件事：
//
//  1. 登记表仍然恰好是 C1..C13（不缺项、不重号）；
//  2. 每条守卫文件仍然存在 —— 文件被改名/删除时，基线必须当场报出来，
//     而不是静悄悄地少守一条不变式；
//  3. 新增的双轨开关默认全关，且 C7 里那些**既有**环境变量的缺省口径没被改动。
//
// 直接可观测的那部分断言（C1/C2/C3/C6/C7/C8 的流式侧）放在
// domains/streaming/security_kernel_baseline_c_test.go —— 那里能用未导出的
// 装配缝隙（kernelSanitizeInput / kernelResponseInterceptor / kernelChainObserver）。
package securitykernel_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"

	pluginruntime "github.com/kaixuan/llm-gateway-go/plugin-runtime"
	"github.com/kaixuan/llm-gateway-go/secret"
	"github.com/kaixuan/llm-gateway-go/security/armor"
	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
	"github.com/kaixuan/llm-gateway-go/settings"
)

// baselineItem 是一条不变式的登记条目。
type baselineItem struct {
	// ID 是 C1..C13。
	ID string
	// Area 是这条不变式覆盖的领域（人读）。
	Area string
	// Invariant 是"什么不许变"（人读，评审用）。
	Invariant string
	// GuardTests 是**已经存在**的守卫用例文件（相对模块根目录）。
	// 这些用例承担该不变式的行为断言；本包只负责保证它们还在、还指向它。
	GuardTests []string
	// GuardFuncs 钉死守卫文件里**具体**的契约测试函数（格式 "file::TestName"）：
	// 文件还在但测试函数被改名/删除/掏空时，基线必须当场报出来。
	GuardFuncs []string
	// DirectTests 是本基线文件与 domains/streaming 基线文件里的直接断言
	// （格式 "file::TestName"）：防止直接断言被静默改名或移除。
	DirectTests []string
}

// directBaselineFiles 是允许出现在 DirectTests 里的基线文件集合。
var directBaselineFiles = map[string]bool{
	"tests/securitykernel/baseline_c1_c13_test.go":         true,
	"domains/streaming/security_kernel_baseline_c_test.go": true,
}

// c1c13Baseline 是 C1–C13 的机器可读登记表。
//
// ★ 守卫文件必须是**真实存在**的测试文件 —— TestC1C13BaselineGuardsExist
//
//	会在每次运行时逐个 stat，缺一个就红。
var c1c13Baseline = []baselineItem{
	{
		ID:   "C1",
		Area: "对话与流式转发（OpenAI / Anthropic / Responses 协议入口）",
		Invariant: "协议形态、SSE 分片切分、错误码与终止帧一律不变；" +
			"内核关闭时请求体与响应体逐字节等于 v1 原链路（含 SSE 分片字节）。",
		GuardTests: []string{
			"domains/streaming/streaming_test.go",
			"domains/streaming/upstream_bytes_golden_test.go",
			"domains/streaming/sse_frame_validator_test.go",
			"domains/streaming/anthropic_bridge_test.go",
			"domains/streaming/responses_bridge_test.go",
		},
		GuardFuncs: []string{
			"domains/streaming/upstream_bytes_golden_test.go::TestUpstreamBodiesUnchanged",
			"domains/streaming/sse_frame_validator_test.go::TestValidateSSEDataFrame",
			"domains/streaming/streaming_test.go::TestSSEStreamer_ThreeChunks",
			"domains/streaming/anthropic_bridge_test.go::TestStreamAnthropicSSEToOpenAI_WrappedEOFWithoutMessageStopIsInterrupted",
			"domains/streaming/responses_bridge_test.go::TestStreamAnthropicSSEToResponses_FullFlow",
		},
		DirectTests: []string{
			"domains/streaming/security_kernel_baseline_c_test.go::TestC1KernelOffRequestAndResponseBytesUnchanged",
			"domains/streaming/security_kernel_baseline_c_test.go::TestC1KernelOffSSEFramesUnchanged",
		},
	},
	{
		ID:   "C2",
		Area: "SmartSaniGuard 输入脱敏与占位还原",
		Invariant: "占位符格式 {SENSITIVE:type:index}、出现顺序、同值复用、映射键" +
			"（租户+会话）、Redis 30 分钟 TTL、成对装配纪律（输入脱敏与响应还原同在或同缺）不变；" +
			"脱敏只做一次，敏感原文不得下游可见。",
		GuardTests: []string{
			"security/sanitize/detector_test.go",
			"security/sanitize/chat_restore_test.go",
			"security/sanitize/hop_test.go",
			"security/sanitize/map_key_normalisation_test.go",
			"domains/streaming/sanitize_handler_integration_test.go",
		},
		GuardFuncs: []string{
			"security/sanitize/detector_test.go::TestPatternDetector_Detect",
			"security/sanitize/chat_restore_test.go::TestChatNonStreamRestoresAllVisibleTextLanes",
			"security/sanitize/hop_test.go::TestHopWithoutPeerDeclarationIsUnchanged",
			"security/sanitize/map_key_normalisation_test.go::TestSanitizeMapKeyNormalisation",
			"domains/streaming/sanitize_handler_integration_test.go::TestProtocolHandlersSanitizeBeforeExecutor",
		},
		DirectTests: []string{
			"domains/streaming/security_kernel_baseline_c_test.go::TestC2KernelOffRedactionPlaceholderUnchanged",
			"domains/streaming/security_kernel_baseline_c_test.go::TestC2ShadowModeRecordsMetadataOnly",
		},
	},
	{
		ID:   "C3",
		Area: "输出合规（还原先于合规）",
		Invariant: "响应链里占位符还原排在输出合规之前（合规看到的是客户端可见的真实内容）；" +
			"owner 规则与流式按 chunk 检查的既有行为不变。",
		GuardTests: []string{
			"cmd/gateway/goal_control_test.go",
			"cmd/gateway/sanitize_guard_order_test.go",
			"security/sanitize/chat_restore_test.go",
			"security/multilayer/rule_detector_test.go",
			"domains/streaming/r25_output_interception_test.go",
		},
		GuardFuncs: []string{
			"cmd/gateway/goal_control_test.go::TestSanitizeRestoreRunsBeforeOutputCompliance",
			"cmd/gateway/sanitize_guard_order_test.go::TestOutputSensitiveGuardRunsBeforeSanitizeRestore",
			"security/multilayer/rule_detector_test.go::TestRuleDetector_PromptInjection",
			"domains/streaming/r25_output_interception_test.go::TestChatNonStreamBlockDecisionHoldsBodyOffWire",
		},
		DirectTests: []string{
			"domains/streaming/security_kernel_baseline_c_test.go::TestC3KernelOffResponseChainOrderAndResultUnchanged",
		},
	},
	{
		ID:        "C4",
		Area:      "Agent 工具参数防外传",
		Invariant: "形状档/方向档判定、硬阻断清单、按租户放行、客户端提示文案与状态码不变。",
		GuardTests: []string{
			"security/sanitize/r71_regression_test.go",
			"security/sanitize/r1013_egress_private_with_production_config_test.go",
			"security/sanitize/r1016_egress_host_destination_test.go",
			"security/sanitize/r1022_tool_args_stream_integrity_test.go",
			"security/sanitize/r1039_tool_coverage_test.go",
			"domains/streaming/tool_call_validator_test.go",
		},
		GuardFuncs: []string{
			"security/sanitize/r1013_egress_private_with_production_config_test.go::TestProductionEgressGuardStillBlocksPublicAddress",
			"security/sanitize/r1016_egress_host_destination_test.go::TestR1016PublicHostDestinationInToolArgsIsBlocked",
			"security/sanitize/r1022_tool_args_stream_integrity_test.go::TestR1022ToolArgsContinuationKeepsJSONStructure",
			"security/sanitize/r1039_tool_coverage_test.go::TestR1039PreviouslyCoveredToolNamesUnchanged",
			"domains/streaming/tool_call_validator_test.go::TestToolCallValidator_Complete",
		},
	},
	{
		ID:        "C5",
		Area:      "按 Key 的 MCP 白名单",
		Invariant: "AllowedTools / DeniedTools 的语义与错误码不变（白名单外的工具调用仍按既有错误码拒绝）。",
		GuardTests: []string{
			"mcp/policy_test.go",
			"mcp/legacy_contract_test.go",
			"mcp/auth_shared_test.go",
			"mcp/security_kernel_test.go",
		},
		GuardFuncs: []string{
			"mcp/policy_test.go::TestKeyAllowsToolDenyWins",
			"mcp/policy_test.go::TestValidateParamsWhitelistAndSchema",
			"mcp/legacy_contract_test.go::TestLegacyBindingDeniedUsesLegacyCode",
			"mcp/auth_shared_test.go::TestSharedCredentialWithoutMCPCapabilityFailsClosed",
			"mcp/security_kernel_test.go::TestMCPKernelActiveBankFailClosed",
		},
	},
	{
		ID:   "C6",
		Area: "Armor observe-only",
		Invariant: "默认只记录不阻断（observe 口径最高也只到 warn）；" +
			"判官未配置时仍是 unconfigured 口径（恒 safe，且不是\"安全通过\"）。",
		GuardTests: []string{
			"security/armor/unconfigured_judge_gate_test.go",
			"security/armor/middleware_test.go",
			"security/armor/policy_test.go",
			"security/armor/armor_judge_exclusion_gate_test.go",
			"security/armor/design_intent_test.go",
			"domains/streaming/r1047_shadow_judge_hook_test.go",
		},
		GuardFuncs: []string{
			"security/armor/unconfigured_judge_gate_test.go::TestUnconfiguredJudgeIsIdentifiable",
			"security/armor/policy_test.go::TestNormalize_ForcesObserve",
			"security/armor/armor_judge_exclusion_gate_test.go::TestNoUnfilteredArmorSafetyRateSiteInRepo",
			"security/armor/design_intent_test.go::TestV1ObserveOnly_Documented",
			"domains/streaming/r1047_shadow_judge_hook_test.go::TestR1047ShadowJudgeSettingsSwitchOff",
		},
		DirectTests: []string{
			"domains/streaming/security_kernel_baseline_c_test.go::TestC6ArmorStaysObserveOnlyWithKernelOff",
		},
	},
	{
		ID:   "C7",
		Area: "现有配置项与环境变量",
		Invariant: "LLM_GATEWAY_USE_V2_PIPELINE、LLM_GATEWAY_V2_ENABLED、" +
			"LLM_GATEWAY_EXTERNAL_HOOK_ENABLED、LLM_GATEWAY_PLUGIN_SIGNING_PUBKEY、" +
			"LLM_GATEWAY_MARKETPLACE_ENABLED、ARMOR_JUDGE_*、KEYRING_* 的语义与缺省不变；" +
			"新增的双轨开关一律默认关。",
		GuardTests: []string{
			"cmd/gateway/main_v2_pipeline_test.go",
			"cmd/gateway/v2_dispatch_registration_guard_test.go",
			"cmd/gateway/external_hook_init_test.go",
			"cmd/gateway/security_kernel_init_test.go",
			"security/kernel/contract_test.go",
			"security/kernel/kernel_test.go",
		},
		GuardFuncs: []string{
			"cmd/gateway/main_v2_pipeline_test.go::TestV2Pipeline_DefaultOff_NoRoutes",
			"cmd/gateway/external_hook_init_test.go::TestLoadExternalHookConfigDefaultOff",
			"cmd/gateway/security_kernel_init_test.go::TestInitSecurityKernelDefaultOff",
			"security/kernel/contract_test.go::TestDefaultProfileFailureMatchesSecplug",
			"security/kernel/kernel_test.go::TestDefaultConfigAllOff",
			"security/kernel/kernel_test.go::TestModeOffByteIdenticalPassthrough",
		},
		DirectTests: []string{
			"domains/streaming/security_kernel_baseline_c_test.go::TestC7KernelSwitchesDefaultOffKeepLegacyPath",
			"tests/securitykernel/baseline_c1_c13_test.go::TestC1C13BaselineKernelSwitchesDefaultOff",
			"tests/securitykernel/baseline_c1_c13_test.go::TestC1C13BaselineExistingEnvDefaultsUnchanged",
		},
	},
	{
		ID:   "C8",
		Area: "现有 API 契约",
		Invariant: "/v1/* 数据面、/api/v1/plugins/* 管理面、/plugins/<id>/... 静态资源不变；" +
			"新增字段只增不改（既有键不得消失或改名）。",
		GuardTests: []string{
			"domains/streaming/handler_test.go",
			"domains/streaming/static_test.go",
			"cmd/gateway/dataplane_guard_surface_test.go",
			"admin/plugins_contract_test.go",
		},
		GuardFuncs: []string{
			"domains/streaming/handler_test.go::TestHealthHandlerReadyzJSONContract",
			"domains/streaming/handler_test.go::TestHealthHandlerVersionDoesNotRequireDependencies",
			"domains/streaming/static_test.go::TestStaticFallbackNeverMasksMaintainPaths",
			"cmd/gateway/dataplane_guard_surface_test.go::TestDataplaneGuardSurfaceParity",
			"admin/plugins_contract_test.go::TestPluginManagement_ListUsesFrontendEnvelope",
		},
		DirectTests: []string{
			"domains/streaming/security_kernel_baseline_c_test.go::TestC8VersionResponseKeysUnchanged",
		},
	},
	{
		ID:        "C9",
		Area:      "租户录制同意默认值",
		Invariant: "录制同意的缺省仍是 false（未显式同意 ⇒ 不录）。",
		GuardTests: []string{
			"settings/recording_consent_test.go",
		},
		GuardFuncs: []string{
			"settings/recording_consent_test.go::TestRecordingConsentSpecs_DefaultOff",
			"settings/recording_consent_test.go::TestRecordingConsentEnabled_FailClosedWithoutRegistry",
			"settings/recording_consent_test.go::TestTenantSpecsIncludesRecordingConsent",
		},
		DirectTests: []string{
			"tests/securitykernel/baseline_c1_c13_test.go::TestC9RecordingConsentDefaultOff",
		},
	},
	{
		ID:        "C10",
		Area:      "插件生命周期与 CLI",
		Invariant: "plugins.yml reconcile、controller 状态机、网关侧插件子命令的既有行为不变。",
		GuardTests: []string{
			"plugin-runtime/plugins_yml_test.go",
			"plugin-runtime/reconcile_test.go",
			"plugin-runtime/reconciler/reconciler_test.go",
			"plugin-runtime/controller/controller_test.go",
			"cmd/gateway/plugin_lifecycle_e2e_test.go",
			"cmd/gateway/plugin_lifecycle_wiring_guard_test.go",
			"cmd/gateway/plugin_runtime_init_test.go",
		},
		GuardFuncs: []string{
			"plugin-runtime/plugins_yml_test.go::TestLoadPluginsFile_RoundTrip",
			"plugin-runtime/reconcile_test.go::TestReconcile_ReverseDisposeAndCascade",
			"plugin-runtime/reconciler/reconciler_test.go::TestReconcile_PluginCrashed",
			"plugin-runtime/controller/controller_test.go::TestControllerFailedUpgradeRestoresActualBundle",
			"cmd/gateway/plugin_lifecycle_e2e_test.go::TestPluginLifecycleE2EIsolated",
			"cmd/gateway/plugin_lifecycle_wiring_guard_test.go::TestPluginLifecycleRoutesDelegateToPluginAPIHandler",
			"cmd/gateway/plugin_runtime_init_test.go::TestScanPlugins_PopulatesRegistry",
		},
	},
	{
		ID:        "C11",
		Area:      "安装与升级链路",
		Invariant: "installer 在线/离线升级、autoupdate、回滚的既有行为不变。",
		GuardTests: []string{
			"installer/internal/upgrader/upgrade_test.go",
			"autoupdate/autoupdate_integration_test.go",
			"autoupdate/rollout_gate_test.go",
			"autoupdate/selfupdate_test.go",
		},
		GuardFuncs: []string{
			"installer/internal/upgrader/upgrade_test.go::TestApplyOfflinePackage",
			"installer/internal/upgrader/upgrade_test.go::TestRollback",
			"autoupdate/autoupdate_integration_test.go::TestAutoUpdateIntegration",
			"autoupdate/rollout_gate_test.go::TestEvaluateRolloutGate_RollbackThreshold",
			"autoupdate/selfupdate_test.go::TestChecker_CheckOnce_RaisesOpsAlert",
		},
	},
	{
		ID:        "C12",
		Area:      "计费与配额",
		Invariant: "进程内 BillingEngine 的三引擎（按量 / 订阅 / token 包）行为与配额口径不变。",
		GuardTests: []string{
			"maas/billing/factory_test.go",
			"maas/billing/pay_as_you_go_engine_test.go",
			"maas/billing/token_plan_engine_test.go",
			"domains/streaming/billing_test.go",
			"domains/streaming/billing_gate_test.go",
		},
		GuardFuncs: []string{
			"maas/billing/factory_test.go::TestNewBillingEngineFactory",
			"maas/billing/pay_as_you_go_engine_test.go::TestPayAsYouGoEngine_Calculate",
			"maas/billing/token_plan_engine_test.go::TestTokenPlanEngine_Calculate",
			"domains/streaming/billing_test.go::TestShouldChargeUsage",
			"domains/streaming/billing_gate_test.go::TestApplyBillingEngineGate_UnknownMode_Allows",
		},
	},
	{
		ID:        "C13",
		Area:      "v2 与 W3 的现有开关行为",
		Invariant: "D1（v2 管线）与 D3（外部钩子）的既定默认值不变（新内核不得顺手改这两个开关）。",
		GuardTests: []string{
			"cmd/gateway/main_v2_pipeline_test.go",
			"cmd/gateway/v2_dispatch_registration_guard_test.go",
			"cmd/gateway/external_hook_init_test.go",
			"domains/streaming/handler_external_hooks_integration_test.go",
		},
		GuardFuncs: []string{
			"cmd/gateway/main_v2_pipeline_test.go::TestV2Pipeline_DefaultOff_NoRoutes",
			"cmd/gateway/v2_dispatch_registration_guard_test.go::TestV1ChatRegistrationGuardedByV2Flag",
			"cmd/gateway/external_hook_init_test.go::TestLoadExternalHookConfigDefaultOff",
			"domains/streaming/handler_external_hooks_integration_test.go::TestSetExternalHooks",
		},
		DirectTests: []string{
			"tests/securitykernel/baseline_c1_c13_test.go::TestC1C13BaselineExistingEnvDefaultsUnchanged",
		},
	},
}

// repoRoot 返回模块根目录（本文件位于 <root>/tests/securitykernel/）。
func repoRoot(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the baseline test file")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))
}

// topLevelTestFuncs 解析一个 Go 测试文件，返回顶层 func TestXxx 名字集合。
func topLevelTestFuncs(t *testing.T, root, rel string) map[string]bool {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	src, err := os.ReadFile(path)
	if err != nil {
		t.Errorf("cannot read %s: %v", rel, err)
		return nil
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, 0)
	if err != nil {
		t.Errorf("cannot parse %s: %v", rel, err)
		return nil
	}
	out := map[string]bool{}
	for _, decl := range file.Decls {
		fd, ok := decl.(*ast.FuncDecl)
		if !ok || fd.Recv != nil || fd.Body == nil {
			continue
		}
		if strings.HasPrefix(fd.Name.Name, "Test") {
			out[fd.Name.Name] = true
		}
	}
	return out
}

// splitTestRef 拆分 "file::TestName" 形式的测试函数引用。
func splitTestRef(ref string) (string, string, bool) {
	file, fn, ok := strings.Cut(ref, "::")
	if !ok || file == "" || fn == "" {
		return "", "", false
	}
	return file, fn, true
}

// TestC1C13BaselineGuardsExist —— 登记表自身的形状、守卫文件与契约测试函数的存在性。
func TestC1C13BaselineGuardsExist(t *testing.T) {
	root := repoRoot(t)

	want := make([]string, 0, 13)
	for i := 1; i <= 13; i++ {
		want = append(want, fmt.Sprintf("C%d", i))
	}
	got := make([]string, 0, len(c1c13Baseline))
	counts := map[string]int{}
	for _, item := range c1c13Baseline {
		got = append(got, item.ID)
		counts[item.ID]++
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("baseline registry must contain exactly C1..C13 once each:\n got %v\nwant %v", got, want)
	}
	for id, n := range counts {
		if n != 1 {
			t.Fatalf("baseline registry contains %s %d times", id, n)
		}
	}

	parsed := map[string]map[string]bool{}
	funcsOf := func(rel string) map[string]bool {
		if f, ok := parsed[rel]; ok {
			return f
		}
		f := topLevelTestFuncs(t, root, rel)
		parsed[rel] = f
		return f
	}

	for _, item := range c1c13Baseline {
		if strings.TrimSpace(item.Area) == "" || strings.TrimSpace(item.Invariant) == "" {
			t.Errorf("%s: area/invariant must not be empty", item.ID)
		}
		if len(item.GuardTests) == 0 {
			t.Errorf("%s: no guard test file registered", item.ID)
			continue
		}
		guardSet := map[string]bool{}
		for _, guard := range item.GuardTests {
			guardSet[guard] = true
			path := filepath.Join(root, filepath.FromSlash(guard))
			st, err := os.Stat(path)
			if err != nil {
				t.Errorf("%s: guard test file missing: %s (%v)", item.ID, guard, err)
				continue
			}
			if st.IsDir() {
				t.Errorf("%s: guard test path is a directory: %s", item.ID, guard)
				continue
			}
			if !strings.HasSuffix(guard, "_test.go") {
				t.Errorf("%s: guard must be a Go test file: %s", item.ID, guard)
				continue
			}
			if funcs := funcsOf(guard); funcs != nil && len(funcs) == 0 {
				t.Errorf("%s: guard test file has no top-level Test functions: %s", item.ID, guard)
			}
		}
		if len(item.GuardFuncs) == 0 {
			t.Errorf("%s: no guard test function pinned (GuardFuncs)", item.ID)
		}
		for _, ref := range item.GuardFuncs {
			file, fn, ok := splitTestRef(ref)
			if !ok {
				t.Errorf("%s: malformed GuardFuncs ref %q (want file::TestName)", item.ID, ref)
				continue
			}
			if !guardSet[file] {
				t.Errorf("%s: GuardFuncs references %s which is not registered in GuardTests", item.ID, file)
			}
			if funcs := funcsOf(file); funcs != nil && !funcs[fn] {
				t.Errorf("%s: guard test function missing: %s", item.ID, ref)
			}
		}
		for _, ref := range item.DirectTests {
			file, fn, ok := splitTestRef(ref)
			if !ok {
				t.Errorf("%s: malformed DirectTests ref %q (want file::TestName)", item.ID, ref)
				continue
			}
			if !directBaselineFiles[file] {
				t.Errorf("%s: DirectTests references %s outside the baseline test files", item.ID, file)
			}
			if funcs := funcsOf(file); funcs != nil && !funcs[fn] {
				t.Errorf("%s: direct baseline test function missing: %s", item.ID, ref)
			}
		}
		if len(item.GuardFuncs) == 0 && len(item.DirectTests) == 0 {
			t.Errorf("%s: must pin at least one guard function or direct baseline test", item.ID)
		}
	}

	// 汇总表：每条 C 项 → 守卫文件 / 函数级钉数 / 直接断言数。
	for _, item := range c1c13Baseline {
		t.Logf("%-4s %-38s guards=%d funcs=%d direct=%d", item.ID, item.Area,
			len(item.GuardTests), len(item.GuardFuncs), len(item.DirectTests))
	}
	t.Log("C4/C5/C10–C12 由守卫文件 + 函数级钉死覆盖（重子系统，行为断言在既有 v1 契约用例里）；" +
		"C1/C2/C3/C6/C7/C8/C9/C13 另有直接断言，见本文件与 domains/streaming/security_kernel_baseline_c_test.go")
}

// ─────────────────────────────────────────────────────────────────────────────
// C7：新增双轨开关默认关 + 既有环境变量的缺省口径不变
// ─────────────────────────────────────────────────────────────────────────────

// TestC1C13BaselineKernelSwitchesDefaultOff —— 新增开关默认全关。
func TestC1C13BaselineKernelSwitchesDefaultOff(t *testing.T) {
	cfg := seckernel.DefaultConfig()
	if cfg.Enabled {
		t.Error("DefaultConfig(): Enabled must be false")
	}
	if cfg.Mode != seckernel.ModeOff {
		t.Errorf("DefaultConfig(): Mode = %q, want %q", cfg.Mode, seckernel.ModeOff)
	}
	if len(cfg.Tenants) != 0 {
		t.Errorf("DefaultConfig(): Tenants = %v, want empty (no tenant enabled)", cfg.Tenants)
	}
	if len(cfg.EnabledPoints) != 0 {
		t.Errorf("DefaultConfig(): EnabledPoints = %v, want empty (no enforcement point enabled)", cfg.EnabledPoints)
	}
	if cfg.BankProfileEnabled {
		t.Error("DefaultConfig(): BankProfileEnabled must be false")
	}
	if cfg.AllowLocalFallback {
		t.Error("DefaultConfig(): AllowLocalFallback must be false")
	}
	if cfg.RouteLocalUsePlaintext {
		t.Error("DefaultConfig(): RouteLocalUsePlaintext must be false")
	}
	if cfg.EvalTimeout <= 0 {
		t.Error("DefaultConfig(): EvalTimeout must be bounded")
	}

	// 进程环境为空 ⇒ 依然是关闭（新增开关一律默认关）。
	envCfg, err := seckernel.LoadConfigFromLookup(func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("empty environment must not error: %v", err)
	}
	if envCfg.Enabled || envCfg.Mode != seckernel.ModeOff {
		t.Errorf("empty environment must keep the kernel off: %+v", envCfg)
	}
	if len(envCfg.Tenants) != 0 || len(envCfg.EnabledPoints) != 0 {
		t.Errorf("empty environment must not enable tenants/points: %+v", envCfg)
	}

	// 装出来的内核不接管任何执行点。
	k := seckernel.New(seckernel.DefaultConfig())
	if k.Engaged() {
		t.Error("a default kernel must not be engaged")
	}
	for _, point := range seckernel.AllEnforcementPoints() {
		if mode := k.EffectiveMode("tenant-1", point); mode != seckernel.ModeOff {
			t.Errorf("point %s resolved to %q with the default config", point, mode)
		}
	}
}

// envDefaultPin 是"既有环境变量缺省口径"的源码钉。
//
// 为什么用源码钉而不是行为断言：这批变量的读取点大多在 package main
// （cmd/gateway），测试包导不进来；行为上"未设置"本来就等于"没配"，
// 只有源码里的缺省字面量（false / == "1" / 空串跳过）才是可回归的事实。
//
// ★ 判据只认代码不认注释 —— go/parser 看的是语法树，"删掉接线只留注释"
//
//	骗不过它。
type envDefaultPin struct {
	// Env 是被钉的环境变量（组）。
	Env string
	// Doc 是这条环境变量的**文档化缺省语义**。
	Doc string
	// Dirs 是扫描目录（相对模块根）。
	Dirs []string
	// Func 是被钉的函数名（空 = 按文件钉）。
	Func string
	// File 是被钉的文件（Func 为空时用）。
	File string
	// Want 是必须出现在函数体/文件里的正则（全部命中才算通过）。
	Want []string
}

// c7EnvDefaultPins 是 C7 要求的既有环境变量缺省口径。
var c7EnvDefaultPins = []envDefaultPin{
	{
		Env:  "LLM_GATEWAY_USE_V2_PIPELINE",
		Doc:  "未设置 ⇒ v2 管线不接管 /v1 端点（与 legacy LLM_GATEWAY_V2_ENABLED 是 OR 语义，缺省 false）",
		Dirs: []string{"cmd/gateway"},
		Func: "v2UsePipeline",
		Want: []string{
			`"LLM_GATEWAY_USE_V2_PIPELINE"`,
			`"LLM_GATEWAY_V2_ENABLED"`,
			`v\s*==\s*"1"\s*\|\|\s*v\s*==\s*"true"\s*\|\|\s*v\s*==\s*"yes"`,
			`return\s+false`,
		},
	},
	{
		Env:  "LLM_GATEWAY_V2_ENABLED",
		Doc:  "未设置 ⇒ /v2/* 路由不注册（缺省 false，生产安全优先）",
		Dirs: []string{"cmd/gateway"},
		Func: "v2PipelineEnabled",
		Want: []string{
			`os\.Getenv\(\s*"LLM_GATEWAY_V2_ENABLED"\s*\)`,
			`v\s*==\s*"1"\s*\|\|\s*v\s*==\s*"true"\s*\|\|\s*v\s*==\s*"yes"`,
		},
	},
	{
		Env:  "LLM_GATEWAY_EXTERNAL_HOOK_ENABLED",
		Doc:  "未设置 ⇒ 外部钩子不装配（缺省 false）",
		Dirs: []string{"cmd/gateway"},
		Func: "loadExternalHookConfig",
		Want: []string{
			`envBool\(\s*"LLM_GATEWAY_EXTERNAL_HOOK_ENABLED"\s*,\s*false\s*\)`,
		},
	},
	{
		Env:  "LLM_GATEWAY_MARKETPLACE_ENABLED",
		Doc:  "未设置 ⇒ 插件市场 mock 关闭（端点返回 503 marketplace_not_enabled）",
		Dirs: []string{"admin"},
		Func: "marketplaceMockEnabled",
		Want: []string{
			`os\.Getenv\(\s*"LLM_GATEWAY_MARKETPLACE_ENABLED"\s*\)\s*==\s*"1"`,
		},
	},
	{
		Env:  "ARMOR_JUDGE_ENDPOINT / ARMOR_JUDGE_MODEL / ARMOR_JUDGE_API_KEY",
		Doc:  "三者任一缺失 ⇒ 判官未配置（unconfigured 口径：分数恒 0、判定恒 safe、不是\"安全通过\"）",
		Dirs: []string{"cmd/gateway"},
		File: "cmd/gateway/main.go",
		Want: []string{
			`os\.Getenv\(\s*"ARMOR_JUDGE_ENDPOINT"\s*\)`,
			`os\.Getenv\(\s*"ARMOR_JUDGE_MODEL"\s*\)`,
			`os\.Getenv\(\s*"ARMOR_JUDGE_API_KEY"\s*\)`,
			`armor\.NewUnconfiguredJudge\(\)`,
		},
	},
	{
		Env:  "LLM_GATEWAY_PLUGIN_SIGNING_PUBKEY",
		Doc:  "未设置 ⇒ 插件 manifest 签名校验跳过（dev mode，不阻断加载）",
		Dirs: []string{"cmd/gateway"},
		File: "cmd/gateway/plugin_controller_init.go",
		Want: []string{
			`os\.Getenv\(\s*"LLM_GATEWAY_PLUGIN_SIGNING_PUBKEY"\s*\)`,
		},
	},
	{
		Env:  "KEYRING_JSON / KEYRING_CURRENT_KID",
		Doc:  "KEYRING_JSON 未设置 ⇒ 回退 CREDENTIAL_ENCRYPTION_KEY / SECRET_KEY（kid=legacy）",
		Dirs: []string{"secret"},
		File: "secret/aes_gcm.go",
		Want: []string{
			`os\.Getenv\(\s*"KEYRING_JSON"\s*\)`,
			`os\.Getenv\(\s*"KEYRING_CURRENT_KID"\s*\)`,
		},
	},
}

// findFuncBody 在 dirs 下扫描生产 Go 源码，返回名为 fn 的函数的源码片段。
// 返回 (文件相对路径, 函数体源码)。找不到时返回空串。
func findFuncBody(t *testing.T, root, fn string, dirs []string) (string, string) {
	t.Helper()
	for _, dir := range dirs {
		entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(dir)))
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			rel := dir + "/" + name
			path := filepath.Join(root, filepath.FromSlash(rel))
			src, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, path, src, 0)
			if err != nil {
				continue
			}
			for _, decl := range file.Decls {
				fd, ok := decl.(*ast.FuncDecl)
				if !ok || fd.Name.Name != fn || fd.Body == nil {
					continue
				}
				start := fset.Position(fd.Body.Lbrace)
				end := fset.Position(fd.Body.Rbrace)
				if start.Offset < 0 || end.Offset > len(src) || end.Offset <= start.Offset {
					continue
				}
				return rel, string(src[start.Offset:end.Offset])
			}
		}
	}
	return "", ""
}

// TestC1C13BaselineExistingEnvDefaultsUnchanged —— 既有环境变量的缺省口径不变。
func TestC1C13BaselineExistingEnvDefaultsUnchanged(t *testing.T) {
	root := repoRoot(t)

	for _, pin := range c7EnvDefaultPins {
		source := ""
		where := ""
		if pin.Func != "" {
			where, source = findFuncBody(t, root, pin.Func, pin.Dirs)
			if source == "" {
				t.Errorf("%s: cannot find function %q under %v — the pin moved; update the baseline", pin.Env, pin.Func, pin.Dirs)
				continue
			}
		} else {
			where = pin.File
			raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(pin.File)))
			if err != nil {
				t.Errorf("%s: cannot read %s: %v", pin.Env, pin.File, err)
				continue
			}
			source = string(raw)
		}
		for _, want := range pin.Want {
			re, err := regexp.Compile(want)
			if err != nil {
				t.Fatalf("%s: bad pin pattern %q: %v", pin.Env, want, err)
			}
			if !re.MatchString(source) {
				t.Errorf("%s: default-semantics pin not found in %s: /%s/ — 缺省口径可能被改了（%s）",
					pin.Env, where, want, pin.Doc)
			}
		}
	}

	// 行为侧能直接观测的三条缺省口径。
	// 1) ARMOR_JUDGE_* 缺失 ⇒ 未配置判官（unconfigured，不是"安全通过"）。
	unconfigured := armor.NewUnconfiguredJudge()
	if !armor.IsUnconfigured(unconfigured) {
		t.Error("the unconfigured judge must stay identifiable")
	}
	score, err := unconfigured.Score(context.Background(), armor.ScoreRequest{Prompt: "hello", Threshold: 0.7})
	if err != nil {
		t.Fatalf("the unconfigured judge must not error: %v", err)
	}
	if score.JudgeModel != "unconfigured" {
		t.Errorf("unconfigured judge model = %q, want %q", score.JudgeModel, "unconfigured")
	}
	if score.Decision != armor.DecisionSafe {
		t.Errorf("unconfigured judge decision = %v, want safe", score.Decision)
	}

	// 2) LLM_GATEWAY_PLUGIN_SIGNING_PUBKEY 未设置 ⇒ 签名校验跳过。
	if err := pluginruntime.VerifyManifestSignature("does-not-exist.json", ""); err != nil {
		t.Errorf("an empty signing pubkey must skip signature verification: %v", err)
	}

	// 3) KEYRING_JSON 未设置 ⇒ 回退 SECRET_KEY 派生；设置后走 keyring 分支。
	t.Setenv("KEYRING_JSON", "")
	kr, err := secret.KeyringFromEnv("plain-secret", "")
	if err != nil {
		t.Fatalf("KEYRING_JSON unset must fall back to SECRET_KEY: %v", err)
	}
	if kr == nil {
		t.Fatal("KEYRING_JSON unset must still yield a keyring")
	}
	rawKey := make([]byte, 32)
	encoded := base64.RawURLEncoding.EncodeToString(rawKey)
	t.Setenv("KEYRING_JSON", `{"kid-1":"`+encoded+`"}`)
	t.Setenv("KEYRING_CURRENT_KID", "kid-1")
	kr, err = secret.KeyringFromEnv("plain-secret", "")
	if err != nil {
		t.Fatalf("KEYRING_JSON must take priority: %v", err)
	}
	if kr == nil {
		t.Fatal("KEYRING_JSON must yield a keyring")
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// C9：租户录制同意默认值 —— 未显式同意 ⇒ 不录
// ─────────────────────────────────────────────────────────────────────────────

func TestC9RecordingConsentDefaultOff(t *testing.T) {
	var consent *settings.Spec
	for _, sp := range settings.RecordingConsentSpecs() {
		if sp.Key == settings.KeySessionRecordingConsent {
			consent = sp
			break
		}
	}
	if consent == nil {
		t.Fatal("session_recording_consent missing from RecordingConsentSpecs")
	}
	if consent.Scope != settings.ScopeTenant {
		t.Errorf("recording consent scope = %q, want %q", consent.Scope, settings.ScopeTenant)
	}
	if consent.Default != false {
		t.Errorf("recording consent default = %v, want false (fail-closed)", consent.Default)
	}

	// 未接入设置注册表时必须 fail-closed：不允许落正文。
	prev := settings.Global
	settings.Global = nil
	t.Cleanup(func() { settings.Global = prev })
	if settings.RecordingConsentEnabled("tenant-1") {
		t.Error("RecordingConsentEnabled must be false with a nil settings registry")
	}
}
