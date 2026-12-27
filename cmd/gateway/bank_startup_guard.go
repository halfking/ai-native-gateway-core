// cmd/gateway/bank_startup_guard.go — Q4-b 启动装配闸（T-04 2026-12-25；T-06/T-07 统一收口 2026-12-26）。
//
// 口径来源：03 §五 Q4（**问卷超时自动选中推荐项，非 owner 显式确认；可随时改**）：
//
//	Q4-b：Bank Profile 下启动装配失败 ⇒ 拒绝启动（fail-closed）。
//
// 各装配面：
//
//	T-04（管理面「正文查看分权与审计」闸）：
//	  ① Bank 开关 env（LLM_GATEWAY_BANK_SECURITY_PROFILE /
//	     LLM_GATEWAY_BANK_SECURITY_TENANTS）解析失败 ⇒ 无法判定哪些租户按 Bank
//	     口径走 ⇒ **拒绝启动**（不能带着含糊画像继续跑：请求期虽然会按 Bank
//	     fail-closed，但启动期就必须把配置错误暴露给启动脚本/探针）。
//	  ② Bank 画像生效（全局或按租户任一）且管理面审计 sink（数据库）不可用 ⇒
//	     content_auditor 的正文访问审计写不进去 ⇒ **拒绝启动**（正文审计是
//	     Bank 下查看正文的前置条件，缺 sink 等于该面恒不可用，早失败优于
//	     启动后在请求期逐个 503）。
//
//	T-06（v1 输入侧提示词注入防护 guard，2026-12-26 统一收口）：
//	  ③ Bank 画像生效且全局总闸 LLM_GATEWAY_PROMPT_INJECTION_ENFORCE 已开，但
//	     guard 装配失败（数据库不可用或 guard 构造报错）⇒ **拒绝启动**（否则
//	     总闸开了却没有任何阻断，请求面静默 fail-open）。总闸关或 default 画像
//	     ⇒ 既有行为零变更（仅打 ERROR 日志）。
//
//	T-07（plugin-runtime 签名门禁，2026-12-26 统一收口）：
//	  ④ Bank 画像生效且 plugins 目录扫描失败（目录存在但读取失败）⇒ 启动期
//	     无法完成插件清单发现 ⇒ **拒绝启动**。
//	  ⑤ Bank 画像生效且 plugins 目录里存在待扫描的插件清单候选，但未配置签名
//	     公钥 LLM_GATEWAY_PLUGIN_SIGNING_PUBKEY ⇒ 签名门禁整体装配不起来 ⇒
//	     **拒绝启动**（不能静默跳过所有插件继续跑）。
//	  ★ 单个插件清单缺 .sig / 验签失败仍维持 T-07 既有「逐插件拒载」口径，
//	    不在此处拒启（见 plugin-runtime/signature_policy.go）。
//
//	SmartSaniGuard（输入脱敏 + 占位符还原 + 输出敏感闸，2026-12-26 收口）：
//	  ⑥ Bank 画像生效且 SmartSaniGuard 装配降级/失败 ⇒ **拒绝启动**。降级/失败
//	     五种形态：规则配置脱敏规则集不可读（回落内置 fallback 规则集）、规则版本
//	     管理器基线非法（installSanitizeRuleManager 失败，本地 detector 规则仍在）、
//	     输入侧脱敏中间件构造失败、还原拦截器构造失败（成对纪律会撤回全部守卫）、
//	     LLM_GATEWAY_SANITIZE_OUTPUT_ACTION 非法（回落 mask 的既有语义保留）。而
//	     default 画像下这些只记 WARN 并沿用既有降级路径（「整面撤下」不再静默，
//	     但在 Bank 下等于输入明文直出上游 + 原文不可还原 ⇒ 必须 Fail-closed）。
//	     chatHandler == nil（没有挂载面）不判失败，记为边界。
//
//	Output Compliance（输出合规拦截器 + write-time 客户端可见脱敏，2026-12-27 收口）：
//	  ⑦ Bank 画像生效且输出合规装配失败 ⇒ **拒绝启动**。两处装配点：①
//	     write-time 脱敏函数构造（buildRedactBodyWithContextFn，main.go 路由装配处）；
//	     ② 响应侧输出合规拦截器构造（buildOutputComplianceInterceptor，经
//	     initGoalControl 返回值上报）。二者共同依赖 outputcompliance.NewChecker(db)，
//	     失败即 checker/脱敏函数缺席 ⇒ Bank 下输出不经合规拦截/脱敏直出客户端
//	     ⇒ 必须 fail-closed。default 画像下两处仍仅 WARN 并沿用「feature inert」
//	     降级（零行为变更）。db == nil 的显式禁用（lite/no-DB）不判失败，记为边界。
//
//	Output Compliance（cred-recovery 开关绕过路径，2026-12-27 收口 R-L495-1）：
//	  ⑧ Bank 画像生效且数据库可用、但 LLM_GATEWAY_CRED_RECOVERY_DISABLED=true
//	     ⇒ **拒绝启动**。原因：main.go 的 goal/audit/output-compliance 响应拦截器链
//	     装配（initGoalControl）位于 `if dbConn != nil && dbConn.Enabled() &&
//	     !config.IsCredRecoveryDisabled()` 块内 ⇒ 该开关会连带跳过响应侧输出合规
//	     拦截器装配 ⇒ Bank 输出不经合规拦截直出客户端 ⇒ 必须 fail-closed。
//	     lite/no-DB（数据库不可用）下的 Bank 已由 T-04 闸（adminDB==nil）拒绝，
//	     不在此闸重复；default 画像恒 nil（零行为变更）。
//
//	Hard Block Policy（硬阻断清单 env 非法，2026-12-27 收口 L493 审计边界项）：
//	  ⑨ Bank 画像生效且 LLM_GATEWAY_HARD_BLOCK_RULES 解析失败 ⇒ **拒绝启动**。
//	     现状：loadHardBlockPolicy 解析失败只 slog.Error 并保持默认清单（仅 input:*
//	     硬阻断；运维配置的 output/egress 硬阻断项被静默丢弃）⇒ Bank 下必须把配置
//	     错误暴露给启动脚本/探针，不能带着被丢弃的配置继续跑。default 画像恒 nil
//	     （既有行为零变更：仅 slog.Error＋默认清单）。Bank env 解析失败 ⇒ error
//	     （与 T-04/T-06/T-07/SmartSaniGuard/输出合规闸同口径）。
//
//	v2 Prompt Injection Detector（v2 管线 PI 检测器初始化失败，2026-12-27 收口）：
//	  ⑩ Bank 画像生效且 v2 管线（LLM_GATEWAY_USE_V2_PIPELINE=true）已启用、数据库
//	     可用，但 promptinjection.NewDetector 初始化失败 ⇒ **拒绝启动**。原因：该
//	     检测器只在这一分支构造，失败后 governance_prompt_injection stage 空转
//	     （no-op）⇒ v2 管线的提示词注入检查静默缺席。该分支本身已在
//	     v2DispatchEnabled 且 dbConn.Pool()!=nil 之内 ⇒ 闸在失败分支内调用；default
//	     画像 / 非 v2 路径恒 nil（default 仍仅记 WARN，零行为变更）。Bank env 解析
//	     失败 ⇒ error（与 T-04/T-06/T-07/SmartSaniGuard/输出合规/硬阻断闸同口径）。
//
//	Sensitive Word Engine（敏感词配置缺失/非法/空词表，2026-12-27 收口）：
//	  ⑪ Bank 画像生效且 configs/sensitive_words.json 读取/解析失败，或文件有效
//	     但加载出的词表为空（LoadedWordCount==0）⇒ **拒绝启动**。
//	     现状：BuildFromFile 失败仅 slog.Warn 并保持空引擎（所有检查放行）；词表
//	     为空时也只打一条 "sensitive word engine ready words=0" ⇒ admin 管理面与
//	     v2 governance_security 敏感词插件都拦不了任何东西 ⇒ Bank 下必须
//	     fail-closed。default 画像恒 nil（既有行为零变更：仍仅 WARN/INFO＋空引擎）。
//	     Bank env 解析失败 ⇒ error（与 T-04/T-06/T-07/SmartSaniGuard/输出合规/
//	     硬阻断/v2 PI 闸同口径）。空词表由 bankSensitiveWordEngineEmptyStartupError
//	     （Q4-b ⑪ 扩展；L503／第 372 轮）在 BuildFromFile 成功分支内判定。
//
//	Security Kernel（配置 env 非法，2026-12-27 收口）：
//	  ⑫ Bank 画像生效且 LLM_GATEWAY_SECURITY_KERNEL_* 配置解析失败 ⇒ **拒绝启动**。
//	     现状：initSecurityKernel 解析失败仅 slog.Error 并把内核降级为 off-mode
//	     （fail-open）⇒ 运营把 MODE/POINTS/EVAL_TIMEOUT_MS 等写错会被静默忽略，
//	     Bank 下双轨内核检查整体缺席 ⇒ 必须 fail-closed。default 画像恒 nil（既有
//	     行为零变更：仍仅 ERROR＋off-mode 回落）。内核显式关闭（ENABLED=false／
//	     MODE=off）不会产生解析错误，不在此闸。Bank env 解析失败 ⇒ error（与
//	     T-04/T-06/T-07/SmartSaniGuard/输出合规/硬阻断/v2 PI/敏感词引擎闸同口径）。
//
// default 画像（两个开关均未设置 / 关闭 / 全空）⇒ 恒 nil，既有启动行为零变更。
//
// ★ 作用域登记（12 小时内修订审计 F2，★ **进程级**判定 ★）
//
//	`BankProfileActiveFromLookup` 的口径是 `enabled || len(tenants) > 0`
//	⇒ ⇒ **只要有任一租户被列为 Bank，本文件的全部闸都按「进程级 Bank」判**
//	⇒ ⇒ 任一被守的装配面失败 ⇒ `os.Exit(1)` ⇒ **整个网关停摆**
//	（含所有 default 租户）。
//
//	★ 与「按租户开启时其余租户保持 default 画像零行为变更」的文档口径
//	  存在张力 ⇒ **本轮显式登记为取舍，不改判定**：
//	  收窄到「仅 Bank 租户」意味着全局组件（SmartSaniGuard / 输出合规 /
//	  敏感词 / 审计 sink）缺席时 default 租户仍带着降级跑 ⇒ ⇒ 净效果是
//	  把 fail-closed 变成 fail-open ⇒ ⇒ 正确处置是**登记**，不是改语义。
//	★ 待 owner 决策的三个方案见 `docs/12小时内修订审计-20261227-0715.md` §4.2
//	  （推荐：Bank「按租户开启」须同时开启全局 Bank 开关 ⇒ 口径最简，
//	  且不引入请求期分支）。
//
// 回滚：关闭 Bank 开关即恢复正常启动；或 revert 本文件与 main.go 的调用点。
package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/kaixuan/llm-gateway-go/domains/sanitizerules"
	pluginruntime "github.com/kaixuan/llm-gateway-go/plugin-runtime"
	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
)

// bankContentAccessStartupError 判 T-04 装配面在启动期是否必须拒绝启动。
// 返回 error ⇒ 调用方（main）必须 slog.Error 后 os.Exit(1)。
//
// adminDBAvailable：管理面数据库连接池是否可用（admin handler 的审计 sink）。
func bankContentAccessStartupError(lookup func(string) (string, bool), adminDBAvailable bool) error {
	bankActive, err := seckernel.BankProfileActiveFromLookup(lookup)
	if err != nil {
		return fmt.Errorf("invalid bank security profile env: %w", err)
	}
	if !bankActive {
		return nil
	}
	if !adminDBAvailable {
		return errors.New("bank security profile is active but the admin database " +
			"(content-access audit sink) is unavailable; refusing to start with content auditing disabled")
	}
	return nil
}

// bankPromptInjectionStartupError 判 T-06 输入防护装配面在启动期是否必须拒绝启动。
//
// 口径：Bank 画像生效且全局 enforce 总闸已开，但 guard 装配失败
// （guardErr != nil：数据库不可用或 guard 构造报错）⇒ 拒绝启动。
// default 画像或总闸关 ⇒ 恒 nil（既有行为：只打 ERROR 日志，不拒启）。
// Bank env 解析失败 ⇒ error（无法判定画像，与 T-04 闸同口径）。
func bankPromptInjectionStartupError(lookup func(string) (string, bool), enforceOn bool, guardErr error) error {
	bankActive, err := seckernel.BankProfileActiveFromLookup(lookup)
	if err != nil {
		return fmt.Errorf("invalid bank security profile env: %w", err)
	}
	if !bankActive || !enforceOn || guardErr == nil {
		return nil
	}
	return fmt.Errorf("bank security profile is active and %s is ON, but the v1 prompt-injection guard "+
		"failed to assemble: %w; refusing to start with input protection silently disabled",
		promptInjectionEnforceEnvKey, guardErr)
}

// bankPluginSignatureStartupError 判 T-07 插件签名门禁在启动装配期是否必须拒绝启动。
//
// manifestCandidates：pluginsDir 下发现的插件清单候选数（含随后加载失败的）。
// scanErr：plugins 目录读取/扫描错误（目录不存在不算错误，返回 nil）。
//
// 口径：Bank 画像生效时——
//   - 目录扫描失败 ⇒ 拒绝启动；
//   - 存在候选清单但签名公钥为空 ⇒ 拒绝启动；
//   - 单个插件清单缺 .sig / 验签失败 ⇒ 维持 T-07 既有「逐插件拒载」，不拒启；
//   - default 画像或无候选清单 ⇒ 恒 nil。
func bankPluginSignatureStartupError(lookup func(string) (string, bool), scanErr error, manifestCandidates int, signingPubkey string) error {
	bankActive, err := seckernel.BankProfileActiveFromLookup(lookup)
	if err != nil {
		return fmt.Errorf("invalid bank security profile env: %w", err)
	}
	if !bankActive {
		return nil
	}
	if scanErr != nil {
		return fmt.Errorf("bank security profile is active but the plugins directory scan failed: %w; "+
			"refusing to start without plugin signature verification", scanErr)
	}
	if manifestCandidates > 0 && strings.TrimSpace(signingPubkey) == "" {
		return fmt.Errorf("bank security profile is active and %d plugin manifest candidate(s) are present, "+
			"but %s is not set; refusing to start with the plugin signature gate unassembled",
			manifestCandidates, pluginruntime.PluginSigningPubkeyEnvKey)
	}
	return nil
}

// bankSmartSaniGuardStartupError 判 SmartSaniGuard 装配面在启动期是否必须拒绝启动。
//
// guardErr：installSmartSaniGuard 的第二个返回值（装配降级/失败；nil 表示完整在位）。
//
// 口径：Bank 画像生效且 guardErr != nil ⇒ 拒绝启动（不能带着脱敏/还原/输出闸缺席
// 或降级规则集跑 Bank 流量）；default 画像恒 nil（既有 WARN＋降级路径零变更）。
// Bank env 解析失败 ⇒ error（无法判定画像，与 T-04/T-06/T-07 闸同口径）。
func bankSmartSaniGuardStartupError(lookup func(string) (string, bool), guardErr error) error {
	bankActive, err := seckernel.BankProfileActiveFromLookup(lookup)
	if err != nil {
		return fmt.Errorf("invalid bank security profile env: %w", err)
	}
	if !bankActive || guardErr == nil {
		return nil
	}
	return fmt.Errorf("bank security profile is active but SmartSaniGuard failed to assemble: %w; "+
		"refusing to start with input sanitization/restoration degraded or withdrawn", guardErr)
}

// bankOutputComplianceStartupError 判输出合规装配面在启动期是否必须拒绝启动。
//
// guardErr：两处装配点任一失败时传入的错误：
//   - buildRedactBodyWithContextFn 的 error（write-time 客户端可见脱敏）；
//   - initGoalControl 的返回值（响应侧输出合规拦截器装配失败）。
//
// 口径：Bank 画像生效且 guardErr != nil ⇒ 拒绝启动（不能带着输出合规拦截器或
// write-time 脱敏缺席跑 Bank 流量）；default 画像恒 nil（既有 WARN＋降级路径
// 零变更）。Bank env 解析失败 ⇒ error（无法判定画像，与 T-04/T-06/T-07/
// SmartSaniGuard 闸同口径）。
func bankOutputComplianceStartupError(lookup func(string) (string, bool), guardErr error) error {
	bankActive, err := seckernel.BankProfileActiveFromLookup(lookup)
	if err != nil {
		return fmt.Errorf("invalid bank security profile env: %w", err)
	}
	if !bankActive || guardErr == nil {
		return nil
	}
	return fmt.Errorf("bank security profile is active but output compliance failed to assemble: %w; "+
		"refusing to start with output compliance/redaction silently disabled", guardErr)
}

// bankOutputComplianceBypassStartupError 判输出合规拦截器链因 cred-recovery 开关被
// 跳过时，Bank 画像下是否必须拒绝启动（R-L495-1 收口；Q4-b ⑧）。
//
// dbAvailable：数据库是否可用（main.go 的 initGoalControl 装配块前置条件之一）。
// credRecoveryDisabled：LLM_GATEWAY_CRED_RECOVERY_DISABLED=true。
//
// 口径：Bank 画像生效且 dbAvailable 且 credRecoveryDisabled ⇒ 拒绝启动。原因：
// main.go 的 goal/audit/output-compliance 拦截器链装配（initGoalControl）位于
// `if dbConn != nil && dbConn.Enabled() && !config.IsCredRecoveryDisabled()` 块内
// ⇒ 开关打开会连带跳过响应侧输出合规拦截器装配 ⇒ Bank 输出不经合规拦截直出。
// 数据库不可用（lite/no-DB）下的 Bank 已由 T-04 闸（adminDB==nil）拒绝，此处返回
// nil 不重复；default 画像 / 开关关闭 / DB 不可用 ⇒ nil（既有行为零变更）。
// Bank env 解析失败 ⇒ error（与 T-04/T-06/T-07/SmartSaniGuard/输出合规闸同口径）。
func bankOutputComplianceBypassStartupError(lookup func(string) (string, bool), dbAvailable, credRecoveryDisabled bool) error {
	bankActive, err := seckernel.BankProfileActiveFromLookup(lookup)
	if err != nil {
		return fmt.Errorf("invalid bank security profile env: %w", err)
	}
	if !bankActive || !dbAvailable || !credRecoveryDisabled {
		return nil
	}
	return errors.New("bank security profile is active and LLM_GATEWAY_CRED_RECOVERY_DISABLED is set; " +
		"cred-recovery disable also skips the goal/audit/output-compliance interceptor chain " +
		"(initGoalControl) in main.go; refusing to start with output compliance disabled")
}

// bankHardBlockPolicyStartupError 判硬阻断清单配置面在启动期是否必须拒绝启动
// （Q4-b ⑨；L497／第 366 轮，收口 L493 审计边界项）。
//
// policyErr：loadHardBlockPolicy 的返回值（LLM_GATEWAY_HARD_BLOCK_RULES 解析失败）。
//
// 口径：Bank 画像生效且 policyErr != nil ⇒ 拒绝启动。解析失败时
// LoadHardBlockAllowsFromEnv 直接返回、不调用 SetHardBlockAllows ⇒ 进程级清单仍是
// 默认 input:*，运维配置的 output/egress 硬阻断项被静默丢弃 ⇒ Bank 必须 fail-closed。
// default 画像 / 无错 ⇒ nil（既有行为零变更：仅 slog.Error 并保持默认清单）。
// Bank env 解析失败 ⇒ error（与 T-04/T-06/T-07/SmartSaniGuard/输出合规闸同口径）。
func bankHardBlockPolicyStartupError(lookup func(string) (string, bool), policyErr error) error {
	bankActive, err := seckernel.BankProfileActiveFromLookup(lookup)
	if err != nil {
		return fmt.Errorf("invalid bank security profile env: %w", err)
	}
	if !bankActive || policyErr == nil {
		return nil
	}
	return fmt.Errorf("bank security profile is active but %s is invalid: %w; "+
		"refusing to start with the configured hard-block policy silently dropped (default input:* list only)",
		sanitizerules.HardBlockAllowEnv, policyErr)
}

// bankV2PromptInjectionDetectorStartupError 判 v2 管线提示词注入检测器初始化失败时
// Bank 画像下是否必须拒绝启动（Q4-b ⑩；L499／第 368 轮）。
//
// detectorErr：promptinjection.NewDetector(piSQLDB) 的返回值（规则装载失败等）。
//
// 口径：Bank 画像生效且 detectorErr != nil ⇒ 拒绝启动（detector 只在 v2 管线且 DB
// 可用分支构造；失败即 governance_prompt_injection stage 空转 ⇒ v2 管线提示词注入
// 检查静默缺席）。该闸只在失败分支内调用，分支自身已保证 v2 启用且 DB 可用；
// default 画像 / 无错 ⇒ nil（既有行为零变更：仍仅 WARN，stage 空转）。
// Bank env 解析失败 ⇒ error（与 T-04/T-06/T-07/SmartSaniGuard/输出合规/硬阻断闸同口径）。
func bankV2PromptInjectionDetectorStartupError(lookup func(string) (string, bool), detectorErr error) error {
	bankActive, err := seckernel.BankProfileActiveFromLookup(lookup)
	if err != nil {
		return fmt.Errorf("invalid bank security profile env: %w", err)
	}
	if !bankActive || detectorErr == nil {
		return nil
	}
	return fmt.Errorf("bank security profile is active and the v2 prompt-injection detector failed to initialise: %w; "+
		"refusing to start with governance_prompt_injection silently left as a no-op", detectorErr)
}

// bankSensitiveWordEngineStartupError 判敏感词引擎初始化失败在启动期是否必须拒绝启动。
// 返回 error ⇒ 调用方（main）必须 slog.Error 后 os.Exit(1)。
//
// 口径：Bank 画像生效且 initErr != nil ⇒ 拒绝启动（BuildFromFile 失败后引擎保持空，
// 所有检查放行 ⇒ admin 管理面与 v2 governance_security 敏感词插件都拦不了任何东西）。
// default 画像 / 无错 ⇒ nil（既有行为零变更：仍仅 WARN＋空引擎）。有效 JSON 但词表为
// 空（LoadedWordCount==0）由 bankSensitiveWordEngineEmptyStartupError（⑪ 扩展）判定。
// Bank env 解析失败 ⇒ error（与 T-04/T-06/T-07/SmartSaniGuard/输出合规/硬阻断/v2 PI 闸同口径）。
func bankSensitiveWordEngineStartupError(lookup func(string) (string, bool), initErr error) error {
	bankActive, err := seckernel.BankProfileActiveFromLookup(lookup)
	if err != nil {
		return fmt.Errorf("invalid bank security profile env: %w", err)
	}
	if !bankActive || initErr == nil {
		return nil
	}
	return fmt.Errorf("bank security profile is active and the sensitive word engine failed to initialise: %w; "+
		"refusing to start with sensitive word filtering silently left empty (all checks pass)", initErr)
}

// bankSecurityKernelStartupError 判安全内核配置解析失败在启动期是否必须拒绝启动
// （Q4-b ⑫；L502／第 371 轮）。
//
// configErr：seckernel.LoadConfigFromEnv 的返回值（LLM_GATEWAY_SECURITY_KERNEL_*
// 任一非法值；空/未设置不算错误）。
//
// 口径：Bank 画像生效且 configErr != nil ⇒ 拒绝启动。解析失败时
// initSecurityKernel 退回 DefaultConfig（off-mode，仅 slog.Error），内核执行点
// 静默退回 v1 路径 ⇒ Bank 下双轨内核检查整体缺席 ⇒ 必须 fail-closed。
// default 画像 / 无错 ⇒ nil（既有行为零变更：仍仅 ERROR＋off-mode 回落）。
// 内核显式关闭（ENABLED=false／MODE=off）不会产生 configErr，不在此闸。
// Bank env 解析失败 ⇒ error（无法判定画像，与 T-04/T-06/T-07/SmartSaniGuard/
// 输出合规/硬阻断/v2 PI/敏感词引擎闸同口径）。
func bankSecurityKernelStartupError(lookup func(string) (string, bool), configErr error) error {
	bankActive, err := seckernel.BankProfileActiveFromLookup(lookup)
	if err != nil {
		return fmt.Errorf("invalid bank security profile env: %w", err)
	}
	if !bankActive || configErr == nil {
		return nil
	}
	return fmt.Errorf("bank security profile is active and the security kernel configuration is invalid: %w; "+
		"refusing to start with the dual-track security kernel silently disabled (off-mode fallback)", configErr)
}

// bankRawAuditLogStartupError 判「原始审计数据落盘被显式关闭」在启动期是否必须
// 拒绝启动（Q4-b ⑬；12 小时内修订审计 F3-1）。
//
// rawLogDisabled：LLM_GATEWAY_RAW_LOG_ENABLED=false（原始审计数据**不落盘**）。
//
// 口径：Bank 画像生效且 rawLogDisabled ⇒ 拒绝启动。现状：该开关只打一条 WARN
// （"audit data will not be persisted"）⇒ ⇒ Bank 下 P0 审计原始数据**静默不落盘**
// ⇒ ⇒ 与既有各闸同族的「能力缺席却不报错」形态 ⇒ 必须 fail-closed。
// default 画像 / 开关未关 ⇒ nil（既有行为零变更：仅 WARN）。
// Bank env 解析失败 ⇒ error（与既有各闸同口径）。
func bankRawAuditLogStartupError(lookup func(string) (string, bool), rawLogDisabled bool) error {
	bankActive, err := seckernel.BankProfileActiveFromLookup(lookup)
	if err != nil {
		return fmt.Errorf("invalid bank security profile env: %w", err)
	}
	if !bankActive || !rawLogDisabled {
		return nil
	}
	return errors.New("bank security profile is active but LLM_GATEWAY_RAW_LOG_ENABLED=false " +
		"disables raw audit persistence; refusing to start with P0 audit data not persisted")
}

// bankPluginRegistryStartupError 判插件注册表装配失败在启动期是否必须拒绝启动
// （Q4-b ⑭；12 小时内修订审计 F3-2）。
//
// registryErr：插件注册表初始化错误（initializePluginRegistry 返回值）。
//
// 口径：Bank 画像生效且 registryErr != nil ⇒ 拒绝启动。现状：该错误只打 slog.Error
// 后**继续跑**（"handlers will fall back to legacy implementations"）⇒ ⇒ Bank 下
// 认证/审批插件面退回 legacy 实现 ⇒ ⇒ 能力降级却不中止 ⇒ 必须 fail-closed。
// default 画像 / 无错 ⇒ nil（既有行为零变更：仅 ERROR＋legacy 回落）。
// Bank env 解析失败 ⇒ error（与既有各闸同口径）。
func bankPluginRegistryStartupError(lookup func(string) (string, bool), registryErr error) error {
	bankActive, err := seckernel.BankProfileActiveFromLookup(lookup)
	if err != nil {
		return fmt.Errorf("invalid bank security profile env: %w", err)
	}
	if !bankActive || registryErr == nil {
		return nil
	}
	return fmt.Errorf("bank security profile is active but the plugin registry failed to initialise: %w; "+
		"refusing to start with auth/approval plugin faces silently falling back to legacy implementations", registryErr)
}

// bankSensitiveWordEngineEmptyStartupError 判敏感词词表为空在启动期是否必须拒绝启动
// （Q4-b ⑪ 扩展；L503／第 372 轮）。
//
// wordCount：BuildFromFile 成功后的 swEngine.LoadedWordCount()。
//
// 口径：Bank 画像生效且 wordCount <= 0 ⇒ 拒绝启动。有效 JSON 但词表为空（含全空白词
// 被跳过）时 BuildFromFile 返回 nil、引擎加载 0 词 ⇒ 所有检查放行，与读取/解析失败
// 同属「能力缺席却不报错」形态 ⇒ 必须 fail-closed。
// default 画像 / 非空词表 ⇒ nil（既有行为零变更：仍仅 INFO "sensitive word engine
// ready" words=0）。
// Bank env 解析失败 ⇒ error（与 T-04/T-06/T-07/SmartSaniGuard/输出合规/硬阻断/v2 PI/
// 敏感词引擎/安全内核/raw-log/插件注册表闸同口径）。
func bankSensitiveWordEngineEmptyStartupError(lookup func(string) (string, bool), wordCount int) error {
	bankActive, err := seckernel.BankProfileActiveFromLookup(lookup)
	if err != nil {
		return fmt.Errorf("invalid bank security profile env: %w", err)
	}
	if !bankActive || wordCount > 0 {
		return nil
	}
	return errors.New("bank security profile is active and configs/sensitive_words.json loaded 0 " +
		"sensitive words; refusing to start with sensitive word filtering silently left empty (all checks pass)")
}
