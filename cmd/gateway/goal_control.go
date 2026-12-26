package main

// goal_control.go — wires the goal/audit response interceptors into the
// streaming ChatHandler.
//
// This is the "last mile" connection that activates the goal feature. The
// hook implementations (domains/hooks/goal) and the interceptor plumbing
// (domains/hooks/response + streaming.response_interceptor_helpers) already
// exist; this file just constructs them with the right stores/caller and
// hands the chain to ChatHandler.SetResponseInterceptor.
//
// Safety: every layer defaults to disabled, so building + running this code
// has zero effect unless an operator opts in via:
//   - LLM_GATEWAY_GOAL_ENABLED=true (or goal.enabled setting, platform-scoped),
//     AND
//   - LLMGatewayAutoLLMEndpoint=... (so the completion-detection/audit LLM
//     judgement calls have somewhere to go)
// The follow-up engine itself enforces MaxFollowUpDepth / MaxFollowUpsPerSession
// regardless of configuration.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/autoroute"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/goal"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/handoff"
	outputcompliancehook "github.com/kaixuan/llm-gateway-go/domains/hooks/outputcompliance"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/response"
	streaming "github.com/kaixuan/llm-gateway-go/domains/streaming"
	"github.com/kaixuan/llm-gateway-go/security/sanitize"
	"github.com/kaixuan/llm-gateway-go/settings"
	"github.com/redis/go-redis/v9"
)

// settingsAdapter adapts the global settings registry to goal.SettingsGetter.
// It reads tenant-scoped values (goal.* / handoff.*) and falls back to the
// provided default when unset or unparseable.
type settingsAdapter struct{}

func (settingsAdapter) settingScope(key string) settings.Scope {
	if spec := settings.Global.Spec(key); spec != nil {
		return spec.Scope
	}
	return settings.ScopeTenant
}

func (a settingsAdapter) GetBool(tenantID, key string, def bool) bool {
	if settings.Global == nil {
		return def
	}
	val, _, err := settings.Global.EffectiveValue(a.settingScope(key), key, tenantID)
	if err != nil || len(val) == 0 {
		return def
	}
	var out bool
	if err := json.Unmarshal(val, &out); err != nil {
		return def
	}
	return out
}

func (a settingsAdapter) GetInt(tenantID, key string, def int) int {
	if settings.Global == nil {
		return def
	}
	val, _, err := settings.Global.EffectiveValue(a.settingScope(key), key, tenantID)
	if err != nil || len(val) == 0 {
		return def
	}
	var out int
	if err := json.Unmarshal(val, &out); err != nil {
		return def
	}
	return out
}

func (a settingsAdapter) GetFloat(tenantID, key string, def float64) float64 {
	if settings.Global == nil {
		return def
	}
	val, _, err := settings.Global.EffectiveValue(a.settingScope(key), key, tenantID)
	if err != nil || len(val) == 0 {
		return def
	}
	var out float64
	if err := json.Unmarshal(val, &out); err != nil {
		return def
	}
	return out
}

func (a settingsAdapter) GetString(tenantID, key string, def string) string {
	if settings.Global == nil {
		return def
	}
	val, _, err := settings.Global.EffectiveValue(a.settingScope(key), key, tenantID)
	if err != nil || len(val) == 0 {
		return def
	}
	var out string
	if err := json.Unmarshal(val, &out); err != nil {
		return def
	}
	return out
}

// initGoalControl constructs the goal + audit + handoff interceptor chain and
// registers it on the chat handler. It also registers the goal/handoff
// configuration specs with the global settings registry so the goal.* /
// handoff.* keys resolve.
//
// Safe to call when db is nil (no-op). The feature still honours the
// goal.enabled flag at runtime via settingsAdapter, so even with the chain
// installed the hooks are inert until enabled.
//
// NOTE: This function is only invoked in non-data-plane mode (see
// cmd/gateway/main.go). The settings specs alone are registered
// unconditionally via registerAutoControlSettings so admins can configure
// handoff.* via the UI even in data-plane mode (where the runtime hook is
// not wired).
// 返回值：输出合规拦截器装配失败时返回非 nil error（default 画像由调用方
// 忽略并沿用既有「feature inert」降级；Bank 画像由
// bankOutputComplianceStartupError 转拒启，Q4-b）。db == nil 的显式禁用
// 返回 nil（边界见 bank_startup_guard.go ⑦）。
func initGoalControl(db *sql.DB, chatHandler *streaming.ChatHandler) error {
	if db == nil {
		slog.Info("goal_control: disabled (no DB)")
		return nil
	}

	// 1. Register configuration specs (idempotent).
	for _, spec := range settings.AutoControlSpecs() {
		s := spec // take a stable address
		if err := settings.Global.RegisterSpec(&s); err != nil {
			// Already-registered is fine (e.g. restart); only warn on real errors.
			slog.Debug("goal_control: spec register skipped",
				"key", spec.Key, "error", err)
		}
	}

	// 2. Build the stores.
	goalStore := goal.NewPGStore(db)
	historyStore := goal.NewPGHistoryStore(db)

	// 3. Build the LLM caller used by completion detection + audit. Reuse the
	// same endpoint/key wiring as autoroute (LLMGatewayAutoLLM* env vars). When
	// no endpoint is configured, install a no-op caller — the keyword/heuristic
	// completion strategies still work, and audit simply skips its LLM step.
	caller := buildGoalLLMCaller()

	// 4. Settings adapter shared by both hooks.
	adapter := settingsAdapter{}

	// 5. Goal retry policy resolver (2026-07-23)
	retryResolver := newGoalRetryPolicyResolver(adapter)

	// 5. Goal mode hook: drives activation, completion detection, and the
	//    "please continue" auto-follow-up, including model switching on loops.
	//
	//    Cost Mode Integration (2026-07-19, Phase 0):
	//    The config below is seeded from environment variables BUT can be
	//    overridden by cost_mode presets at runtime (per-tenant). The preset
	//    system (docs/会话优化v2/18-Goal模式成本控制与分级方案.md) lets
	//    users select "minimal", "balanced", or "aggressive" instead of tuning
	//    dozens of individual knobs.
	//
	//    At boot, we infer the cost mode from env vars for backward compat
	//    (if LLM_GATEWAY_GOAL_AUTO_FIX=true → aggressive, etc.). At runtime,
	//    ModeHook.loadCostMode reads the tenant's goal.cost_mode setting and
	//    applies the full preset.
	//
	//    Env var precedence (for explicit overrides by advanced users):
	//      1. Explicit goal.cost_mode setting (tenant-scoped)
	//      2. Inferred mode from legacy env vars (boot-time fallback)
	//      3. Individual env var overrides (LLM_GATEWAY_GOAL_MAX_RETRY, etc.)
	//
	// Infer cost mode from env vars (backward compat).
	inferredCostMode := goal.InferCostMode(
		getEnv("LLM_GATEWAY_GOAL_COST_MODE", ""),
		getEnvBool("LLM_GATEWAY_GOAL_AUTO_FIX", false),
		getEnvBool("LLM_GATEWAY_GOAL_AUTO_CONTINUE", false),
		getEnvBool("LLM_GATEWAY_GOAL_RETRY_ON_ERROR", false),
	)

	// Load the preset as the baseline configuration.
	preset := goal.GetPreset(inferredCostMode)

	// Build config: preset defaults + env var overrides.
	goalCfg := goal.ModeConfig{
		Enabled:               getEnvBool("LLM_GATEWAY_GOAL_ENABLED", false),
		DetectionMode:         goal.DetectionMode(getEnv("LLM_GATEWAY_GOAL_DETECTION_MODE", preset.DetectionMode)),
		AutoSelectRecommended: getEnvBool("LLM_GATEWAY_GOAL_AUTO_SELECT", true),

		// Retry settings from preset (overridable by env)
		RetryOnError:      getEnvBool("LLM_GATEWAY_GOAL_RETRY_ON_ERROR", preset.RetryEnabled),
		MaxRetryCount:     getEnvInt("LLM_GATEWAY_GOAL_MAX_RETRY", preset.MaxRetryCount),
		RetryDelaySeconds: getEnvInt("LLM_GATEWAY_GOAL_RETRY_DELAY_SECONDS", preset.RetryDelaySeconds),
		RetryTotalTimeout: getEnvInt("LLM_GATEWAY_GOAL_RETRY_TOTAL_TIMEOUT", preset.RetryTotalTimeout),

		// Auto-continue settings from preset
		AutoContinueOnPause:  getEnvBool("LLM_GATEWAY_GOAL_AUTO_CONTINUE", preset.AutoContinue),
		MaxAutoContinueCount: getEnvInt("LLM_GATEWAY_GOAL_MAX_AUTO_CONTINUE", preset.MaxContinueCount),
		CompletionConfidence: getEnvFloat("LLM_GATEWAY_GOAL_COMPLETION_CONFIDENCE", preset.CompletionConfidence),

		// Client-driven control signals. Wave 1 A5 (2026-09-22): gw-continue
		// 零上下文方案转默认开启——client 侧自驱续跑是设计的首选路径（影子
		// 指令不回灌客户端会话）；X-Gw-Capabilities 仍按请求授权，legacy
		// 客户端（未声明 capability）拿不到信号，行为不变。租户键
		// goal.client_signal_enabled 可显式关闭；env 默认值由 false 翻转。
		ClientSignalEnabled:          getEnvBool("LLM_GATEWAY_GOAL_CLIENT_DRIVEN", true),
		ClientSignalMode:             getEnv("LLM_GATEWAY_GOAL_CLIENT_SIGNAL_MODE", "auto"),
		HandoffSignalThresholdTokens: getEnvInt("LLM_GATEWAY_GOAL_HANDOFF_SIGNAL_THRESHOLD", 200000),
		ClientSignalOnToolCalls:      getEnvBool("LLM_GATEWAY_GOAL_CLIENT_SIGNAL_ON_TOOL_CALLS", false),

		// Audit/Fix settings from preset
		UseAudit:             getEnvBool("LLM_GATEWAY_GOAL_AUDIT_ENABLED", preset.UseAudit),
		UseAutorouteForAudit: getEnvBool("LLM_GATEWAY_GOAL_USE_AUTOROUTE_AUDIT", preset.UseAutorouteAudit),

		AutoFixEnabled: getEnvBool("LLM_GATEWAY_GOAL_AUTO_FIX", preset.AutoFixEnabled),

		// Loop detection from preset
		ModelSwitchOnLoop:      getEnvBool("LLM_GATEWAY_GOAL_MODEL_SWITCH_ON_LOOP", preset.LoopDetectionEnabled),
		MaxModelSwitchCount:    getEnvInt("LLM_GATEWAY_GOAL_MAX_MODEL_SWITCH", preset.MaxModelSwitch),
		RepeatDetectionEnabled: getEnvBool("LLM_GATEWAY_GOAL_REPEAT_DETECTION", preset.LoopDetectionEnabled),
		RepeatThreshold:        getEnvInt("LLM_GATEWAY_GOAL_REPEAT_THRESHOLD", preset.LoopThreshold),

		// Budget limits from preset
		MonthlyTokenLimit:  getEnvInt("LLM_GATEWAY_GOAL_MONTHLY_TOKEN_LIMIT", preset.MonthlyTokenLimit),
		SessionTokenBudget: getEnvInt("LLM_GATEWAY_GOAL_SESSION_TOKEN_BUDGET", preset.SessionTokenBudget),
		CostAlertThreshold: getEnvFloat("LLM_GATEWAY_GOAL_COST_ALERT_THRESHOLD", preset.CostAlertThreshold),
		DowngradeOnBudget:  getEnvBool("LLM_GATEWAY_GOAL_DOWNGRADE_ON_BUDGET", preset.DowngradeOnBudget),

		// Legacy settings (not in preset)
		UseAutorouteForIntent:  getEnvBool("LLM_GATEWAY_GOAL_USE_AUTOROUTE_INTENT", true),
		FallbackAuditModel:     getEnv("LLM_GATEWAY_GOAL_FALLBACK_AUDIT_MODEL", "auto"),
		FallbackModels:         parseModelList(getEnv("LLM_GATEWAY_GOAL_FALLBACK_MODELS", "")),
		RepeatResetOnProgress:  true,
		MaxFollowUpDepth:       getEnvInt("LLM_GATEWAY_GOAL_MAX_FOLLOW_UP_DEPTH", 15),
		MaxFollowUpsPerSession: getEnvInt("LLM_GATEWAY_GOAL_MAX_FOLLOW_UPS_PER_SESSION", 50),

		SettingsGetter: adapter,
	}

	slog.Info("goal_control: cost_mode configured",
		"inferred_mode", inferredCostMode,
		"retry_enabled", goalCfg.RetryOnError,
		"max_retry", goalCfg.MaxRetryCount,
		"auto_continue", goalCfg.AutoContinueOnPause,
		"max_continue", goalCfg.MaxAutoContinueCount,
		"auto_fix", goalCfg.AutoFixEnabled,
		"monthly_limit", goalCfg.MonthlyTokenLimit,
	)

	// 2026-09-17 silent-degradation guard (会话优化v4/18 §5): the completion
	// detector's LLM-judge strategy and the audit hook both need the shared
	// LLMGatewayAutoLLM* endpoint. When goal mode is enabled but the endpoint
	// is missing, they quietly degrade to keyword heuristics — completion
	// verdicts get noticeably worse with zero operator feedback. Warn loudly
	// at boot so the misconfiguration surfaces before the first misjudged
	// session. R34: audit-only deployments (goal.audit_enabled without
	// goal.enabled) share the same LLM dependency, so they warn too.
	// Known gap, accepted: a tenant flipping goal.enabled at runtime via
	// settings hot-reload gets no boot-time warning.
	if (goalCfg.Enabled || goalCfg.UseAudit) && !llmCallerConfigured() {
		slog.Warn("goal_control: goal/audit enabled but LLMGatewayAutoLLMEndpoint is not configured; "+
			"LLM-judge completion detection and audit degrade to keyword heuristics",
			"fix", "set LLMGatewayAutoLLMEndpoint (and LLMGatewayAutoLLMApiKey/Model) to restore full judgement",
			"impact", "keyword-only completion detection may misjudge 'done' claims and audit will skip its LLM step")
	}

	// Enforce the budget-exhaustion invariant: the loop detector's
	// budgetExhausted branch only fires when MaxFollowUpDepth can accommodate
	// MaxAutoContinueCount × (MaxModelSwitchCount + 1). Otherwise the
	// depth-guardrail truncates the loop before budget exhaustion, and the
	// model-switch fallback never fires (see 903dc8b4d follow-up audit).
	//
	// The adjustment mutates a copy so per-tenant runtime overrides remain
	// authoritative inside the hook; the boot value is only the baseline.
	enforceFollowUpDepthBudgetInvariant(&goalCfg)

	// Apply the follow-up engine limits so the loop guardrails honour the
	// goal config from boot. Per-tenant runtime overrides still apply inside
	// the hook via settings; this just sets a sane process-wide default.
	streaming.SetFollowUpLimits(goalCfg.MaxFollowUpDepth, goalCfg.MaxFollowUpsPerSession)

	goalHook := goal.NewModeHookWithHistory(goalCfg, goalStore, caller, historyStore)

	// 6. Audit hook: runs after completion, uses the full conversation
	//    transcript (historyStore) and a separate audit model.
	auditCfg := goal.AuditConfig{
		Enabled:        goalCfg.UseAudit,
		UseAutoroute:   goalCfg.UseAutorouteForAudit,
		FallbackModel:  goalCfg.FallbackAuditModel,
		AutoFixEnabled: goalCfg.AutoFixEnabled,
		MinConfidence:  0.7,
		SettingsGetter: adapter,
	}
	auditHook := goal.NewAuditHookWithHistory(goalStore, caller, auditCfg, goalHook.History())

	// 6b. Handoff hook: triggers when a session approaches its context
	//     window, injecting a handoff skill invocation to start a fresh
	//     context. Placed LAST in the chain below so that when both it and
	//     goal mode fire on the same response, the handoff follow-up wins
	//     (InterceptResult.InjectFollowUp is last-writer-wins): rotating to
	//     a new session takes priority over nudging a near-full context.
	//     Defaults to disabled (LLM_GATEWAY_HANDOFF_ENABLED=false) — inert
	//     unless an operator opts in.
	//
	// Restored 2026-07-09: was parked at _to-be-deprecated/hooks-handoff-20260706/
	// because the original SQL referenced a non-existent `sessions` master
	// table. The replacement uses session_summaries + adds 8 new tunable
	// settings (summary engine, model, cooldown, max_per_session, etc.).
	handoffStore := handoff.NewPGStore(db)
	goalHandoffTrigger := handoff.NewMemoryHandoffTrigger(5*time.Minute, goalStore)
	goalStateSerializer := handoff.NewMemoryGoalStateSerializer(goalStore)
	goalHook.SetOutcomeObserver(goalHandoffTrigger)
	handoffCfg := handoff.TriggerConfig{
		Enabled:             getEnvBool("LLM_GATEWAY_HANDOFF_ENABLED", false),
		TriggerMode:         handoff.TriggerMode(getEnv("LLM_GATEWAY_HANDOFF_TRIGGER_MODE", "auto")),
		AbsoluteThreshold:   getEnvInt("LLM_GATEWAY_HANDOFF_ABSOLUTE_THRESHOLD", 300000), // Wave2: 与 handoff_specs 种子同步 300K
		PercentageThreshold: getEnvFloat("LLM_GATEWAY_HANDOFF_PERCENTAGE_THRESHOLD", 0.8),
		MessageThreshold:    getEnvInt("LLM_GATEWAY_HANDOFF_MESSAGE_THRESHOLD", 0),
		IdleMinutes:         getEnvInt("LLM_GATEWAY_HANDOFF_IDLE_MINUTES", 0),
		MinMessages:         getEnvInt("LLM_GATEWAY_HANDOFF_MIN_MESSAGES", 10),
		SkillName:           getEnv("LLM_GATEWAY_HANDOFF_SKILL_NAME", "handoff"),
		SummaryEngine:       handoff.SummaryEngine(getEnv("LLM_GATEWAY_HANDOFF_SUMMARY_ENGINE", "llm")),
		SummaryModel:        getEnv("LLM_GATEWAY_HANDOFF_SUMMARY_MODEL", ""),
		KeepRecentN:         getEnvInt("LLM_GATEWAY_HANDOFF_SUMMARY_KEEP_RECENT_N", 4),
		MaxSummaryTokens:    getEnvInt("LLM_GATEWAY_HANDOFF_SUMMARY_MAX_TOKENS", 2000),
		SummaryPromptTpl:    getEnv("LLM_GATEWAY_HANDOFF_SUMMARY_PROMPT_TPL", ""),
		ExtractFacts:        getEnvBool("LLM_GATEWAY_HANDOFF_SUMMARY_EXTRACT_FACTS", true),
		CooldownSeconds:     getEnvInt("LLM_GATEWAY_HANDOFF_COOLDOWN_SECONDS", 60),
		MaxPerSession:       getEnvInt("LLM_GATEWAY_HANDOFF_MAX_PER_SESSION", 5),
		RetryOnFailure:      getEnvInt("LLM_GATEWAY_HANDOFF_RETRY_ON_FAILURE", 1),
		NotifyLevel:         handoff.NotifyLevel(getEnv("LLM_GATEWAY_HANDOFF_NOTIFY_LEVEL", "warn")),
		NotifyWebhook:       getEnv("LLM_GATEWAY_HANDOFF_NOTIFY_WEBHOOK", ""),
		ContinueHintTpl:     getEnv("LLM_GATEWAY_HANDOFF_CONTINUE_HINT_TPL", ""),
		ContextMonitor:      handoff.NewMemoryContextMonitor(0, 0),
		GoalStateSerializer: goalStateSerializer,
		GoalTrigger:         goalHandoffTrigger,
		MessageBuilder:      handoff.NewMemoryHandoffMessageBuilder(0),
		GoalCostMode: func(tenantID string) string {
			return adapter.GetString(tenantID, "goal.cost_mode", string(inferredCostMode))
		},
		SettingsGetter: adapter,
		// LLMCaller shared with goal mode — reuses LLMGatewayAutoLLM* env vars
		// via the same HTTPLlmCallerConfig. When no endpoint is configured,
		// the hook auto-degrades to rule-based extraction.
		LLMCaller: buildHandoffLLMCaller(),
	}
	handoffHook := handoff.NewTriggerHook(handoffCfg, handoffStore)

	// 7. Handoff runs before provider dispatch so a threshold hit rewrites the
	// current request and rotates the real gateway session. Keep it out of the
	// response chain: response-side follow-ups duplicate an already completed
	// turn and cannot change the client-visible session.
	chatHandler.SetHandoffHook(handoffHook)
	interceptors := []response.ResponseInterceptor{goalHook, auditHook}

	// 7b. Output compliance interceptor（输出合规/脱敏，2026-07-09）。
	// 用同一 *sql.DB 构造 checker；ownerFn 从 session_dim 查询 dataOwner +
	// 从最新 request_log 的 api_key_owner_user 取 callerOwner。
	// db 为 nil 时 buildOutputComplianceInterceptor 返回 nil，链自动跳过。
	//
	// ★ 2026-10-31 拦截归因轮：ocEnabled **不再**用 `len(interceptors) > 3` 判 ★
	// —— ★ 那条判据**恒假**（这条切片最多 3 个：goal + audit + oc；SmartSaniGuard
	// 的两个拦截器是**之后**由 installSmartSaniGuard 装到链上的，不在这条切片里）★★
	// ⇒ ★★ 启动日志恒打 `output_compliance_enabled=false` ⇒ ★★ 运维据此读成
	// 「输出合规没开」★★ ⇒ ★★ 而同一份启动日志里明明有
	// 「output compliance guard configured pending_max_bytes=1048576」★★
	// ⇒ ⇒ **两处读数互相矛盾**，而矛盾的那一处（false）更显眼 ⇒ ⇒ 必须修。
	ocEnabled := false
	ocHook, ocErr := buildOutputComplianceInterceptor(db)
	if ocHook != nil {
		interceptors = append(interceptors, ocHook)
		ocEnabled = true
	}

	// SmartSaniGuard 的输入/输出接入已迁移到 installSmartSaniGuard
	// （在 initGoalControl 返回后由 main.go 显式调用），不再受本函数
	// 的 db!=nil gate 限制——data-plane 模式（bgDataPlaneOnly=true）
	// 下也能启用脱敏能力。

	chain := response.NewInterceptorChain(interceptors...)
	chatHandler.SetResponseInterceptor(chain)

	// 7a. Handoff fallback API key (2026-07-11, handoff self-call fix).
	chatHandler.SetHandoffFallbackAPIKey(strings.TrimSpace(os.Getenv("LLM_GATEWAY_HANDOFF_FALLBACK_API_KEY")))

	// 7b. Wire Goal retry policy resolver and recorder (2026-07-23)
	chatHandler.SetGoalRetryPolicyResolver(retryResolver)
	chatHandler.SetGoalRetryRecorder(goalStore)
	chatHandler.SetGoalOutcomeObserver(goalHandoffTrigger)

	handoffEnabled := handoffCfg.Enabled
	// ★ ocEnabled 在 7b 处按「输出合规拦截器是否装上」判定（见那里的注释：
	// ★ 旧判据 len(interceptors) > 3 恒假 ⇒ 启动日志恒打 false ⇒ 与同一份
	// ★ 日志里的「output compliance guard configured」互相矛盾 ★）。
	slog.Info("goal_control: interceptors installed",
		"goal_enabled", goalCfg.Enabled,
		"detection_mode", goalCfg.DetectionMode,
		"audit_enabled", auditCfg.Enabled,
		"handoff_enabled", handoffEnabled,
		"handoff_trigger_mode", string(handoffCfg.TriggerMode),
		"handoff_summary_engine", string(handoffCfg.SummaryEngine),
		"output_compliance_enabled", ocEnabled,
		"model_switch_on_loop", goalCfg.ModelSwitchOnLoop,
		"max_model_switch", goalCfg.MaxModelSwitchCount,
		"fallback_models", goalCfg.FallbackModels,
		"repeat_threshold", goalCfg.RepeatThreshold,
		"completion_confidence", goalCfg.CompletionConfidence,
		"llm_caller_configured", llmCallerConfigured(),
	)
	return ocErr
}

// minBudgetExhaustionMargin is the slack added on top of the strict
// max-auto-continue × (max-model-switch + 1) bound when the boot invariant
// lifts MaxFollowUpDepth. It guarantees a small buffer for follow-up
// messages that aren't continue-budget events (e.g. handoff follow-ups),
// so the depth guardrail still terminates deterministically after at most
// (continue slots + margin) iterations.
const minBudgetExhaustionMargin = 3

// enforceFollowUpDepthBudgetInvariant adjusts cfg.MaxFollowUpDepth upward
// when it is strictly less than MaxAutoContinueCount × (MaxModelSwitchCount+1).
//
// Why this exists:
//   - loop_detector.go declares budgetExhausted=true once the continue counter
//     reaches MaxAutoContinueCount, then triggers applyModelSwitch.
//   - Each model-switch resets the continue counter to zero and rolls forward
//     to the next fallback model. The full chain therefore consumes up to
//     MaxAutoContinueCount × (MaxModelSwitchCount + 1) follow-up slots.
//   - If MaxFollowUpDepth is below that product, the depth guardrail aborts
//     the loop before budgetExhausted can fire — silently disabling the
//     budget-exhaustion model-switch path.
//
// When the invariant is violated (typically under the cost_mode `balanced`
// or `aggressive` presets whose MaxAutoContinueCount=5/10 was chosen
// before 903dc8b4d tightened the depth default), this helper lifts the
// depth so the user gets the documented behaviour. A warning is logged at
// boot so operators can diagnose the lifting without surprise.
//
// Negative or zero values disable the check (treat as "inactive path");
// the depth at zero or below is not a valid config in practice.
func enforceFollowUpDepthBudgetInvariant(cfg *goal.ModeConfig) {
	if cfg == nil {
		return
	}
	if cfg.MaxAutoContinueCount <= 0 || cfg.MaxModelSwitchCount < 0 {
		// Auto-continue off or model-switch disabled: invariant does not
		// apply. Nothing to adjust.
		return
	}
	required := cfg.MaxAutoContinueCount * (cfg.MaxModelSwitchCount + 1)
	if cfg.MaxFollowUpDepth >= required {
		// Invariant already satisfied.
		return
	}
	oldDepth := cfg.MaxFollowUpDepth
	cfg.MaxFollowUpDepth = required + minBudgetExhaustionMargin
	slog.Warn("goal_control: follow_up_depth_below_budget_invariant; auto-lifting",
		"old_depth", oldDepth,
		"max_auto_continue", cfg.MaxAutoContinueCount,
		"max_model_switch", cfg.MaxModelSwitchCount,
		"required_minimum", required,
		"new_depth", cfg.MaxFollowUpDepth,
		"reason", "without this lift, the depth guardrail truncates the loop before budgetExhausted can fire (903dc8b4d audit-fix followup)")
}

// buildHandoffLLMCaller builds the LLMCaller used by the handoff hook's
// summary step. Reuses the same LLMGatewayAutoLLM* env vars as the goal
// hook so operators only configure one endpoint. Returns a no-op caller
// when no endpoint is configured, in which case the handoff hook auto-
// degrades to rule-based extraction (handoff.summary_engine=rule).
func buildHandoffLLMCaller() handoff.LLMCaller {
	cfg, ok := buildGoalLLMConfig()
	if !ok {
		return handoff.NoopLLMCaller{}
	}
	return handoff.NewChatLLMCallerFromConfig(cfg)
}

// parseModelList splits a comma-separated model list (e.g. "auto,gpt-4o,claude-3-5-sonnet")
// into a clean slice. Empty input yields nil so the hook falls back to "auto".
func parseModelList(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	out := make([]string, 0, 4)
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// buildSanitizeRestoreInterceptor 构造 SmartSaniGuard 占位符还原拦截器。
// Redis 为 nil 时使用本轮 Context 映射；初始化失败时返回 error。
//
// 返回具体类型而不是接口：装配期要把 SessionValues 注入给输出合规拦截器
// （见 wireRestoredValueSource），接口上没有这个方法。
func buildSanitizeRestoreInterceptor(redisClient *redis.Client, detector *sanitize.PatternDetector) (*sanitize.SanitizeRestoreInterceptor, error) {
	s, err := sanitize.NewSanitizer(detector)
	if err != nil {
		return nil, err
	}
	return sanitize.NewSanitizeRestoreInterceptor(s, redisClient, 30*time.Minute)
}

// buildSanitizeInputMiddleware 构造 SmartSaniGuard 输入脱敏中间件。
// 返回的函数可直接传给 chatHandler.SetSanitizeInputMiddleware。
// db 非 nil 时挂 706 的 session_censors DB 双写 sink（best-effort）。
func buildSanitizeInputMiddleware(redisClient *redis.Client, detector *sanitize.PatternDetector, db *sql.DB) (func(http.Handler) http.Handler, error) {
	s, err := sanitize.NewSanitizer(detector)
	if err != nil {
		return nil, err
	}
	mw, err := sanitize.NewSanitizeInputMiddleware(s, redisClient, 30*time.Minute)
	if err != nil {
		return nil, err
	}
	if db != nil {
		mw.SetCensorSink(sanitize.NewPostgresCensorSink(db))
	}
	return mw.Wrap, nil
}

func newSanitizePatternDetector() (*sanitize.PatternDetector, error) {
	return loadSanitizePatternDetector("configs/sensitive_patterns.yaml")
}

// loadSanitizePatternDetector 装载脱敏规则配置；失败时仍返回内置 fallback 检测器
// （default 画像零行为变更）并把降级事实作为 error 上报。
func loadSanitizePatternDetector(configPath string) (*sanitize.PatternDetector, error) {
	detector, err := sanitize.NewPatternDetectorFromFile(configPath)
	if err != nil {
		slog.Warn("sanitize pattern config unavailable; using built-in fallback", "path", configPath, "error", err)
		// 仍返回内置 fallback 检测器（default 画像零行为变更）；第二个返回值把
		// 「本次装配跑的是降级规则集」这一事实交给调用方 —— Bank 画像下由
		// bankSmartSaniGuardStartupError 判定为装配失败（fail-closed，见
		// bank_startup_guard.go ⑥）。
		return sanitize.NewPatternDetector(), fmt.Errorf("sensitive pattern config %q unavailable (built-in fallback active): %w", configPath, err)
	}
	slog.Info("sanitize pattern detector ready", "path", configPath)
	return detector, nil
}

// installSmartSaniGuard 在 chatHandler 上挂载 SmartSaniGuard 的请求侧
// 中间件（输入脱敏）与响应侧占位符还原拦截器。
//
// 设计要点：
//   - 持久化依赖 Redis，请求级处理与 DB / goal / audit 完全解耦
//   - 因此可以在 bgDataPlaneOnly=true（纯数据面模式）下也启用，
//     不被 initGoalControl 的 db!=nil gate 限制
//   - Redis 为 nil 时仍启用请求级脱敏/还原与输出防护，缺少跨请求映射持久化
//   - 输入中间件 + 还原拦截器同时挂上，二者缺一不可（中间件负责
//     写 Context / Redis map，还原拦截器负责读取映射并还原响应）
//
// 入口：main.go 在调用 initGoalControl 之外单独调用本函数，
//
//	bgDataPlaneOnly 与 !bgDataPlaneOnly 两个分支都会执行。
//
// 返回值：
//   - 第一个返回值是检测器（装配降级时仍返回可用实例，default 画像行为不变）；
//   - 第二个返回值报告本次装配是否**降级/失败**：
//     ① 规则配置不可读，回落到内置 fallback 规则集；
//     ② 规则版本管理器基线非法（installSanitizeRuleManager 失败，本地 detector 规则仍在）；
//     ③ 输入侧脱敏中间件构造失败（跳过请求侧）；
//     ④ 还原拦截器构造失败（按成对纪律撤回输入侧与 media 面）；
//     ⑤ LLM_GATEWAY_SANITIZE_OUTPUT_ACTION 非法（回落 mask 的既有语义保留）。
//     任何一项都意味着 SmartSaniGuard 没有以完整形态在位。default 画像只记
//     ERROR/WARN 并沿用既有降级路径（调用方可忽略）；Bank 画像下由
//     bankSmartSaniGuardStartupError 转为**拒启**（Q4-b，见 bank_startup_guard.go ⑥）。
//   - chatHandler == nil：没有可挂载的请求面 ⇒ (nil, nil)（边界见同处注释）。
func installSmartSaniGuard(chatHandler *streaming.ChatHandler, imagesHandler *streaming.ImagesGenerationsHandler, videosHandler *streaming.VideosGenerationsHandler, redisClient *redis.Client, db *sql.DB) (*sanitize.PatternDetector, error) {
	if chatHandler == nil {
		return nil, nil
	}
	detector, detectorErr := newSanitizePatternDetector()
	return installSmartSaniGuardWith(chatHandler, imagesHandler, videosHandler, redisClient, db, detector, detectorErr, nil, nil, nil)
}

// parseSanitizeOutputAction 解析 LLM_GATEWAY_SANITIZE_OUTPUT_ACTION：
// 空/未设置 ⇒ OutputMask（既有默认）；"block"（大小写不敏感）⇒ OutputBlock；
// 其余值 ⇒ 返回 OutputMask 与错误（调用方保留回落 mask 的既有语义，并把非法值
// 并入装配返回值 ⇒ Bank 画像经既有 bankSmartSaniGuardStartupError 拒启）。
func parseSanitizeOutputAction(raw string) (sanitize.OutputSensitiveAction, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return sanitize.OutputMask, nil
	}
	if strings.EqualFold(raw, "block") {
		return sanitize.OutputBlock, nil
	}
	return sanitize.OutputMask, fmt.Errorf("unrecognized LLM_GATEWAY_SANITIZE_OUTPUT_ACTION %q (accepted: block)", raw)
}

// installSmartSaniGuardWith 是 installSmartSaniGuard 的可注入实现：检测器、两个
// 构造函数与规则版本管理器装配函数由调用方传入，测试据此覆盖四条降级分支
// （而不依赖不可控的 DB/Redis）。
func installSmartSaniGuardWith(
	chatHandler *streaming.ChatHandler,
	imagesHandler *streaming.ImagesGenerationsHandler,
	videosHandler *streaming.VideosGenerationsHandler,
	redisClient *redis.Client,
	db *sql.DB,
	detector *sanitize.PatternDetector,
	detectorErr error,
	buildInput func(*redis.Client, *sanitize.PatternDetector, *sql.DB) (func(http.Handler) http.Handler, error),
	buildRestore func(*redis.Client, *sanitize.PatternDetector) (*sanitize.SanitizeRestoreInterceptor, error),
	installRules func(*streaming.ChatHandler, *sanitize.PatternDetector, *sql.DB, *redis.Client) error,
) (*sanitize.PatternDetector, error) {
	if chatHandler == nil {
		return nil, nil
	}
	if installRules == nil {
		installRules = installSanitizeRuleManager
	}
	var rulesErr error
	if err := installRules(chatHandler, detector, db, redisClient); err != nil {
		rulesErr = fmt.Errorf("smart_sani_guard sanitize rules manager init failed: %w", err)
	}
	outputActionRaw := strings.TrimSpace(os.Getenv("LLM_GATEWAY_SANITIZE_OUTPUT_ACTION"))
	action, actionErr := parseSanitizeOutputAction(outputActionRaw)
	if actionErr != nil {
		// 非法值此前仅 WARN 并回落 mask：运维把 block 拼错（Block/true/deny）
		// 会无声降级成遮蔽，排障时无从发现。这里保留 WARN 与回落语义，同时把
		// 非法值并入装配返回值（default 忽略；Bank 由既有 ⑥ 闸拒启）。
		slog.Warn("smart_sani_guard: unrecognized LLM_GATEWAY_SANITIZE_OUTPUT_ACTION, falling back to mask",
			"value", outputActionRaw, "accepted", "block")
		actionErr = fmt.Errorf("smart_sani_guard output action init failed: %w", actionErr)
	}
	chatHandler.SetHistoryGuardFactory(detector.HistoryGuard)
	// 2026-11-23：历史守卫判决缓存 + 归约逐条并行（见 history_guard_memo_init.go）。
	installHistoryGuardMemo(chatHandler, detector, redisClient)
	// 2026-11-23（第三步）：归约的分段抽取式摘要（见 session_digest_init.go）。
	installSessionDigest(chatHandler)

	// 1. 输入侧中间件（chatHandler.ServeHTTP 入口处生效）
	if buildInput == nil {
		// 保持 buildSanitizeInputMiddleware 的 AST 调用级证据（dataplane_guard_surface_test.go）。
		buildInput = func(redisClient *redis.Client, detector *sanitize.PatternDetector, db *sql.DB) (func(http.Handler) http.Handler, error) {
			return buildSanitizeInputMiddleware(redisClient, detector, db)
		}
	}
	if buildRestore == nil {
		// 保持 buildSanitizeRestoreInterceptor 的 AST 调用级证据（dataplane_guard_surface_test.go）。
		buildRestore = func(redisClient *redis.Client, detector *sanitize.PatternDetector) (*sanitize.SanitizeRestoreInterceptor, error) {
			return buildSanitizeRestoreInterceptor(redisClient, detector)
		}
	}
	var inputErr error
	mwFn, mwErr := buildInput(redisClient, detector, db)
	if mwErr != nil || mwFn == nil {
		if mwErr != nil {
			inputErr = fmt.Errorf("smart_sani_guard input middleware init failed: %w", mwErr)
		} else {
			inputErr = errors.New("smart_sani_guard input middleware init failed: nil middleware")
		}
		slog.Warn("smart_sani_guard: input middleware init failed, skip request-side",
			"error", mwErr)
	} else {
		chatHandler.SetSanitizeInputMiddleware(mwFn)
		slog.Info("smart_sani_guard: input middleware wired")
		// media generations 面同款装配（2026-11-13 脱敏域审计 P2：此前
		// images/videos 两个端点完全绕过 SmartSaniGuard）。响应侧还原
		// hook 在下方 2 段构建成功后一并挂（二者缺一不可，与 chat 同纪律）。
		if imagesHandler != nil {
			imagesHandler.SetSanitizeGuard(mwFn, nil)
		}
		if videosHandler != nil {
			videosHandler.SetSanitizeGuard(mwFn, nil)
		}
	}

	// 2. 响应侧还原拦截器：先恢复输出中的原文，再让 output_compliance
	//    检查真实客户端可见内容。此前反向排序会让合规检查只看到占位符。
	restoreHook, restoreErr := buildRestore(redisClient, detector)
	if restoreErr != nil || restoreHook == nil {
		var restoreReportErr error
		if restoreErr != nil {
			restoreReportErr = fmt.Errorf("smart_sani_guard restore interceptor init failed: %w", restoreErr)
		} else {
			restoreReportErr = errors.New("smart_sani_guard restore interceptor init failed: nil interceptor")
		}
		slog.Warn("smart_sani_guard: restore interceptor init failed, skip response-side",
			"error", restoreErr)
		// media 面撤回到无守卫（输入中间件已在上段挂上）：半装配
		// （只脱敏不还原）比不装配更糟——占位符出得去、原文回不来。
		// 撤回后 media 面保持历史直通行为，等下一次启动重试成对装配。
		if imagesHandler != nil {
			imagesHandler.SetSanitizeGuard(nil, nil)
		}
		if videosHandler != nil {
			videosHandler.SetSanitizeGuard(nil, nil)
		}
		// R-7③ 收口（2026-11-14 复审）：chat 面同纪律——上段已挂的输入
		// 中间件必须一并撤回（SetSanitizeInputMiddleware(nil) 安全：直接
		// 赋值，nil 即不挂）。此前只撤 media 两面，chat 面保持半装配态：
		// 占位符照发、还原链已断 ⇒ 原文回不来（r1043 会话字典污染族的同
		// 启动形态）⇒「成对在场或成对缺席」对三个面一视同仁。
		chatHandler.SetSanitizeInputMiddleware(nil)
		slog.Warn("smart_sani_guard: chat input middleware retracted — paired-assembly discipline (§704②)",
			"reason", "restore interceptor init failed")
		return detector, errors.Join(detectorErr, rulesErr, inputErr, restoreReportErr, actionErr)
	}
	// media 面的响应侧还原补挂：输入中间件 + 还原拦截器成对生效。
	if imagesHandler != nil {
		imagesHandler.SetSanitizeGuard(mwFn, restoreHook)
	}
	if videosHandler != nil {
		videosHandler.SetSanitizeGuard(mwFn, restoreHook)
	}

	// 把现有 chain + 还原拦截器重组成新 chain，保持插入顺序。
	// chain.go.NewInterceptorChain 内部只是把切片存起来，不做其他副作用，
	// 因此可以安全重建。
	existing := chatHandler.ResponseInterceptorForWire()
	ordered := insertSanitizeRestoreBeforeOutputCompliance(existing.ListInterceptors(), restoreHook)
	// 同一个来源还要喂给 write-time 脱敏器（BuildRedactBodyFn）：它跑在还原
	// 之后、改的是 w.Write 之前的客户端字节，是离客户端最近的一道，豁免不到
	// 就等于把拦截器刚放行的值又毁在这里。
	restoredValues := sanitizeSessionValuesFunc(
		func(ctx context.Context, sessionID, tenantID string) ([]string, error) {
			return restoreHook.SessionValues(ctx, sessionID, tenantID)
		})
	storeSanitizeRestoredValues(restoredValues)
	wireRestoredValueSource(ordered, restoredValues)
	s, _ := sanitize.NewSanitizer(detector)
	guard := sanitize.NewOutputSensitiveInterceptor(s, action)
	for index, interceptor := range ordered {
		if interceptor == restoreHook {
			ordered = append(ordered, nil)
			copy(ordered[index+1:], ordered[index:])
			ordered[index] = guard
			break
		}
	}
	chatHandler.SetResponseInterceptor(response.NewInterceptorChain(ordered...))
	slog.Info("smart_sani_guard: restore interceptor wired",
		"chain_length", len(ordered), "output_sensitive_action", action)
	// 输入侧失败但还原侧成功时，链上只有「输出闸 + 还原」而无输入脱敏中间件：
	// 仍是降级装配，必须如实上报（default 沿用既有行为；Bank 由启动闸拒启）。
	return detector, errors.Join(detectorErr, rulesErr, inputErr, actionErr)
}

// wireRestoredValueSource 把还原器的会话原值来源注入给可选的输出合规拦截器。
//
// 为什么需要（2026-10-10）：输出合规排在占位符还原**之后**，因此它看到的
// 文本里混着模型写的值和网关刚还原回去的调用方原值，却分不出来。旧实现两者
// 一视同仁地遮蔽，于是用户自己发来的 IP 刚被还原出来就被压成星号，且没有
// 任何映射能换回去——请求里好好的、响应回来变成 ****，可复制的运维命令与
// 工具参数（代码执行走同一条链）全部失效。
//
// 强制守卫不受影响：SetRestoredValueSource 内部对 mandatory 实例直接返回，
// 它排在还原之前，职责是筛查模型自造值，豁免对它没有意义。
func wireRestoredValueSource(interceptors []response.ResponseInterceptor, source sanitizeSessionValuesFunc) {
	if source == nil {
		return
	}
	for _, interceptor := range interceptors {
		compliance, ok := interceptor.(*outputcompliancehook.OutputComplianceInterceptor)
		if !ok {
			continue
		}
		compliance.SetRestoredValueSource(source)
	}
}

// insertSanitizeRestoreBeforeOutputCompliance preserves the existing response
// chain order while placing restoration before the checker that evaluates
// client-visible output. If output compliance is absent, restoration remains
// the final interceptor.
func insertSanitizeRestoreBeforeOutputCompliance(
	existing []response.ResponseInterceptor,
	restore response.ResponseInterceptor,
) []response.ResponseInterceptor {
	ordered := append([]response.ResponseInterceptor(nil), existing...)
	for index, interceptor := range ordered {
		if _, ok := interceptor.(*outputcompliancehook.OutputComplianceInterceptor); !ok {
			continue
		}
		ordered = append(ordered, nil)
		copy(ordered[index+1:], ordered[index:])
		ordered[index] = restore
		return ordered
	}
	return append(ordered, restore)
}

// buildGoalLLMCaller builds the LLMCaller used by completion detection + audit.
func buildGoalLLMCaller() goal.LLMCaller {
	cfg, ok := buildGoalLLMConfig()
	if !ok {
		return goal.NoopLLMCaller()
	}
	return goal.NewChatLLMCaller(cfg)
}

// llmCallerConfigured reports whether the LLM endpoint env var is present.
func llmCallerConfigured() bool {
	_, ok := buildGoalLLMConfig()
	return ok
}

// buildGoalLLMConfig reads the shared autoroute LLM env vars into a
// HTTPLlmCallerConfig (with goal-appropriate MaxTokens/Timeout defaults applied)
// and reports whether an endpoint was configured.
func buildGoalLLMConfig() (autoroute.HTTPLlmCallerConfig, bool) {
	endpoint := strings.TrimSpace(os.Getenv("LLMGatewayAutoLLMEndpoint"))
	if endpoint == "" {
		return autoroute.HTTPLlmCallerConfig{}, false
	}
	cfg := autoroute.HTTPLlmCallerConfig{
		Endpoint: endpoint,
		APIKey:   strings.TrimSpace(os.Getenv("LLMGatewayAutoLLMApiKey")),
		Model:    strings.TrimSpace(os.Getenv("LLMGatewayAutoLLMModel")),
	}
	goal.ApplyHTTPLlmCallerDefaults(&cfg)
	return cfg, true
}

func getEnv(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func getEnvBool(key string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "true", "1":
		return true
	case "false", "0":
		return false
	}
	return def
}

func getEnvInt(key string, def int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func getEnvFloat(key string, def float64) float64 {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	}
	return def
}
