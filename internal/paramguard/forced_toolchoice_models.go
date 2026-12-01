package paramguard

import (
	"encoding/json"
	"log/slog"
	"strings"

	"github.com/kaixuan/llm-gateway-go/internal/paramreg"
)

// ─── 强制钳制 forced tool_choice 的模型族（2026-11-29 claude-sonnet-5-5 事故轮）───
//
// 背景（211 生产实证，apiclaude 中继 + vapeur/Bedrock 双上游交叉确认）：
//
//	claude-sonnet-5-5 + tool_choice {"type":"tool","name":X} ⇒ 400
//	  "claude-sonnet-5-5 does not support forced tool_choice; use auto or none"
//	claude-sonnet-5-5 + tool_choice {"type":"any"}（OpenAI required 的投影）⇒ 400（同文案）
//	claude-sonnet-5-5 + tool_choice {"type":"auto"}                          ⇒ 200
//	claude-sonnet-5-5 + 无 tool_choice                                        ⇒ 200
//
// Bedrock 侧同款限制（vapeur 候选的活体回显）："tool_choice: type \"tool\"
// and \"any\" are not supported for this model" ⇒ 这是**模型代际**的属性，
// 不是某个中继的怪癖。网关若把 forced 形态原样发出，上游 100% 拒收。
//
// 211 活体（candidate_failure_logs，2026-11-29 22:37，request
// 0bc7af3ba575833381ca10c4cc9bb474）：ZCode（openai-chat 入口）→ 网关
// 解析到 apiclaude（anthropic-messages 出口）⇒ IR 投影出 forced 形态 ⇒
// 全候选 4 次尝试全 400（apiclaude ×3 + vapeur/Bedrock ×1）⇒ 客户端
// 「Provider rejected the model request / invalid_request / 400 /
// retryable=false」。同族 14 天窗口共 451 请求 / 4 模型-供应商组合
// （candidate_failure_logs，error_message LIKE '%tool_choice%'）。
//
// ★ 为什么这条规则落在 paramguard（与 adaptive-thinking 同款论证）：
// 出站两条腿（legacy 直传腿 + IR 序列化腿）都会带 tool_choice，paramguard
// 是两条腿唯一共用的出站改写点（finalizeAnthropicRequestBody 的
// applyParamguardLedger），改一处即覆盖两腿。
//
// ★ 为什么按**模型**门控而不是按方言（与 fixAdaptiveOnlyThinking 同款判据）：
// 强制 tool_choice 的支持与否是**模型代际**的属性 —— 同一条
// anthropic-messages 方言下，多数 claude 模型对 {"type":"tool"} 全兼容
// （生产日常流量在用），只有特定代际（当前 claude-sonnet-5-5）拒绝 ⇒
// 按方言改会误伤其余模型 ⇒ 门控判据必须是「出站 body 的 model 字段」，
// 与 adaptiveOnlyModels（isGrokReasoningModel 同源）一致。
//
// ★ 改写语义选择（保约束 vs 保可达）：
//	forced tool（{"type":"tool","name":X}）→ {"type":"auto"}
//	forced any（{"type":"any"}，OpenAI required 的投影）→ {"type":"auto"}
//	auto / none → 不动（上游接受）
//	无 tool_choice → 不动
//
// forced → auto 是「放宽」而不是「保真」：上游没有等价形态可翻译（
// any/tool 都被拒），保住请求可达的唯一方式是降级为 auto。客户端意图
// 「强制用某个工具」会退化为「模型自选」，但这好于 400 砖化整个 turn
// （retryable=false ⇒ ZCode 报「Provider rejected」并终止回合）。与
// adaptive-thinking 的 disabled→adaptive 同款权衡：语义近似 + 可达 优于
// 语义精确 + 必炸。Report 里 Action=normalize、Reason 写明原形态，客户端
// 可从 paramledger 回显看到改写。
//
// ★ 容忍宿主前缀（如 "anthropic/claude-sonnet-5-5"）：判据剥前缀后
// 精确名匹配（与 requiresAdaptiveThinking 同款）。

// forcedToolChoiceRejectedModels 是「拒绝 forced tool_choice（tool/any 形态）」
// 的模型名集合。判据是精确名而非前缀（防止误伤同族可用的旧代际，与
// adaptiveOnlyModels 同款纪律）。
var forcedToolChoiceRejectedModels = map[string]bool{
	"claude-sonnet-5-5": true,
}

// forcedToolChoiceRejectedModelNames 供测试与文档引用（保序，便于人工核对）。
var forcedToolChoiceRejectedModelNames = []string{
	"claude-sonnet-5-5",
}

// rejectsForcedToolChoice 报告该出站模型是否拒绝 forced tool_choice。
// model 取自出站 body 的 model 字段（已含 vendor/宿主前缀可能）。
func rejectsForcedToolChoice(model string) bool {
	if model == "" {
		return false
	}
	model = strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndexByte(model, '/'); i >= 0 {
		model = model[i+1:]
	}
	return forcedToolChoiceRejectedModels[model]
}

// fixForcedToolChoice 把「拒绝 forced tool_choice」的模型上的
// tool_choice forced 形态（{"type":"tool"} / {"type":"any"}）改写为
// {"type":"auto"}。返回 true 表示 body 被修改。
//
// 只在 Anthropic 方言下生效（{"type":"tool"/"any"} 是 Anthropic 的
// tool_choice 词汇；OpenAI 方言的 forced 形态是
// {"type":"function","function":{...}}，由各自出口转换后再经本门）。
func fixForcedToolChoice(obj map[string]json.RawMessage, dialect paramreg.Dialect, rep reporter) bool {
	if dialect != paramreg.DialectAnthropic {
		return false
	}
	rawModel, ok := stringField(obj, "model")
	if !ok || !rejectsForcedToolChoice(rawModel) {
		return false
	}
	raw, ok := obj["tool_choice"]
	if !ok {
		return false
	}
	var tc struct {
		Type string `json:"type"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &tc); err != nil {
		return false
	}
	// auto / none 上游接受；对象之外形态（裸字符串等）不是本规则的对象，
	// 原样交由上游判定（网关不猜）。
	if tc.Type != "tool" && tc.Type != "any" {
		return false
	}
	obj["tool_choice"] = json.RawMessage(`{"type":"auto"}`)
	slog.Warn("paramguard: rewrote forced tool_choice to auto for model that rejects it",
		"model", rawModel, "original_type", tc.Type, "original_name", tc.Name)
	repField(rep, Report{
		Field: "tool_choice.type", Original: tc.Type, Sent: "auto",
		Action: "normalize", Reason: "paramguard: model rejects forced tool_choice",
	})
	return true
}
