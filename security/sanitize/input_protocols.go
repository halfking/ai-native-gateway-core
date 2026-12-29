package sanitize

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/compression"
)

var errInvalidSanitizeInput = errors.New("invalid sanitizable request")

type authenticatedTenantContextKey struct{}

// WithAuthenticatedTenant binds the namespace supplied by a verified API key.
// Request headers are never accepted as a tenant authority by the sanitizer.
func WithAuthenticatedTenant(ctx context.Context, tenantID string) context.Context {
	return context.WithValue(ctx, authenticatedTenantContextKey{}, tenantID)
}

func authenticatedTenant(ctx context.Context) string {
	tenantID, _ := ctx.Value(authenticatedTenantContextKey{}).(string)
	return tenantID
}

// requestInputSanitizer changes only protocol text fields. RawMessage keeps
// opaque image, audio, document, tool schema and extension payloads intact.
type requestInputSanitizer struct {
	ctx          context.Context
	sanitizer    *Sanitizer
	offset       map[SensitiveType]int
	mapping      SanitizeMap
	usedCount    map[string]int
	existing     sanitizeReuseIndex
	replacements int
	contentDepth int
	// logger 供签名 thinking 观测 WARN 使用；nil 时退回 slog.Default()。
	// 测试直接构造 worker 时不设也安全。
	logger *slog.Logger
}

// Go struct decoders match field names case-insensitively, while map lookups
// are exact. Use the same names for protected protocol fields so a retry
// cannot pick up an unexamined spelling. Leave client-defined keys alone.
func normalizeInputFields(obj map[string]json.RawMessage, fields ...string) error {
	for name, value := range obj {
		for _, field := range fields {
			if name == field {
				break
			}
			if strings.EqualFold(name, field) {
				if _, exists := obj[field]; exists {
					return fmt.Errorf("%w: ambiguous %s", errInvalidSanitizeInput, field)
				}
				delete(obj, name)
				obj[field] = value
				break
			}
		}
	}
	return nil
}

func (s *requestInputSanitizer) sanitizeEnvelope(body []byte, path string) ([]byte, []compression.SanitizedMessageRef, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil || envelope == nil {
		return nil, nil, fmt.Errorf("%w: JSON object required: %v", errInvalidSanitizeInput, err)
	}
	changed := false
	var refs []compression.SanitizedMessageRef
	// LargeIngress accepts both mounted and versioned protocol paths.
	switch strings.TrimSuffix(path, "/") {
	case "/messages", "/v1/messages":
		if err := normalizeInputFields(envelope, "system", "messages"); err != nil {
			return nil, nil, err
		}
		if raw, ok := envelope["system"]; ok {
			updated, didChange, err := s.sanitizeContent(raw, "system")
			if err != nil {
				return nil, nil, err
			}
			if didChange {
				envelope["system"], changed = updated, true
			}
		}
		var err error
		refs, changed, err = s.sanitizeMessageList(envelope, "messages", changed)
		if err != nil {
			return nil, nil, err
		}
	case "/responses", "/v1/responses":
		if err := normalizeInputFields(envelope, "instructions", "input", "messages"); err != nil {
			return nil, nil, err
		}
		if raw, ok := envelope["instructions"]; ok {
			updated, didChange, err := s.sanitizeText(raw, "instructions")
			if err != nil {
				return nil, nil, err
			}
			if didChange {
				envelope["instructions"], changed = updated, true
			}
		}
		if raw, ok := envelope["input"]; ok {
			updated, inputRefs, didChange, err := s.sanitizeResponsesInput(raw)
			if err != nil {
				return nil, nil, err
			}
			refs = inputRefs
			if didChange {
				envelope["input"], changed = updated, true
			}
		}
		// The compatibility converter carries extra fields into Chat.
		// Protect messages as well, but keep history references tied to input.
		if _, ok := envelope["messages"]; ok {
			var err error
			_, changed, err = s.sanitizeMessageList(envelope, "messages", changed)
			if err != nil {
				return nil, nil, err
			}
		}
	case "/completions", "/v1/completions", "/chat/completions", "/v1/chat/completions":
		if err := normalizeInputFields(envelope, "prompt", "messages"); err != nil {
			return nil, nil, err
		}
		if raw, ok := envelope["prompt"]; ok {
			updated, promptRefs, didChange, err := s.sanitizeCompletionPrompt(raw)
			if err != nil {
				return nil, nil, err
			}
			refs = promptRefs
			if didChange {
				envelope["prompt"], changed = updated, true
			}
		}
		// Both routes share ChatHandler. A compatibility request can carry
		// both fields, and the executor uses messages for chat providers.
		if _, ok := envelope["messages"]; ok {
			var err error
			refs, changed, err = s.sanitizeMessageList(envelope, "messages", changed)
			if err != nil {
				return nil, nil, err
			}
		}
	case "/v1/images/generations", "/v1/videos/generations":
		// Compatible media providers also accept a negative prompt. Process
		// every spelling in stable order so retries use the same placeholders.
		var fields []string
		for name := range envelope {
			if strings.EqualFold(name, "prompt") || strings.EqualFold(name, "negative_prompt") {
				fields = append(fields, name)
			}
		}
		sort.Strings(fields)
		for _, name := range fields {
			updated, promptRefs, didChange, err := s.sanitizeCompletionPrompt(envelope[name])
			if err != nil {
				return nil, nil, err
			}
			for i := range promptRefs {
				promptRefs[i].RawIndex += len(refs)
				promptRefs[i].SanitizedIndex += len(refs)
			}
			refs = append(refs, promptRefs...)
			if didChange {
				envelope[name], changed = updated, true
			}
		}
	default:
		if err := normalizeInputFields(envelope, "messages"); err != nil {
			return nil, nil, err
		}
		var err error
		refs, changed, err = s.sanitizeMessageList(envelope, "messages", false)
		if err != nil {
			return nil, nil, err
		}
	}
	if !changed {
		return nil, refs, nil
	}
	updated, err := json.Marshal(envelope)
	return updated, refs, err
}

func (s *requestInputSanitizer) sanitizeCompletionPrompt(raw json.RawMessage) (json.RawMessage, []compression.SanitizedMessageRef, bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return raw, nil, false, nil
	}
	if trimmed[0] == '"' {
		before := s.replacements
		updated, changed, err := s.sanitizeText(raw, "prompt")
		return updated, []compression.SanitizedMessageRef{messageRef(0, raw, updated, changed, s.replacements-before)}, changed, err
	}
	if trimmed[0] != '[' {
		return raw, nil, false, nil // Token-ID prompt, if supported by the upstream.
	}
	var prompts []json.RawMessage
	if err := json.Unmarshal(raw, &prompts); err != nil {
		return nil, nil, false, fmt.Errorf("%w: prompt: %v", errInvalidSanitizeInput, err)
	}
	refs := make([]compression.SanitizedMessageRef, 0, len(prompts))
	changed := false
	for i, prompt := range prompts {
		before := s.replacements
		updated := prompt
		didChange := false
		if item := bytes.TrimSpace(prompt); len(item) > 0 && item[0] == '"' {
			var err error
			updated, didChange, err = s.sanitizeText(prompt, "prompt")
			if err != nil {
				return nil, nil, false, err
			}
		}
		refs = append(refs, messageRef(i, prompt, updated, didChange, s.replacements-before))
		if didChange {
			prompts[i], changed = updated, true
		}
	}
	if !changed {
		return raw, refs, false, nil
	}
	updated, err := json.Marshal(prompts)
	return updated, refs, true, err
}

func (s *requestInputSanitizer) sanitizeMessageList(envelope map[string]json.RawMessage, key string, changed bool) ([]compression.SanitizedMessageRef, bool, error) {
	raw, ok := envelope[key]
	if !ok {
		return nil, changed, nil
	}
	var messages []json.RawMessage
	if err := json.Unmarshal(raw, &messages); err != nil {
		return nil, false, fmt.Errorf("%w: %s: %v", errInvalidSanitizeInput, key, err)
	}
	refs := make([]compression.SanitizedMessageRef, 0, len(messages))
	for i, original := range messages {
		before := s.replacements
		updated, didChange, err := s.sanitizeMessage(original)
		if err != nil {
			return nil, false, err
		}
		ref := messageRef(i, original, updated, didChange, s.replacements-before)
		refs = append(refs, ref)
		if didChange {
			messages[i], changed = updated, true
		}
	}
	if changed {
		updated, err := json.Marshal(messages)
		if err != nil {
			return nil, false, err
		}
		envelope[key] = updated
	}
	return refs, changed, nil
}

func messageRef(index int, original, updated json.RawMessage, changed bool, placeholderCount int) compression.SanitizedMessageRef {
	if !changed {
		updated = original
	}
	return compression.SanitizedMessageRef{
		RawIndex: index, SanitizedIndex: index,
		RawHash:       fingerprintRawMessage(original),
		SanitizedHash: fingerprintRawMessage(updated),
		Changed:       changed, PlaceholderCount: placeholderCount,
	}
}

func fingerprintRawMessage(raw json.RawMessage) string {
	var compact bytes.Buffer
	if json.Compact(&compact, raw) == nil {
		return compression.MessageFingerprint(compact.Bytes())
	}
	return compression.MessageFingerprint(raw)
}

func (s *requestInputSanitizer) sanitizeMessage(raw json.RawMessage) (json.RawMessage, bool, error) {
	var message map[string]json.RawMessage
	if err := json.Unmarshal(raw, &message); err != nil || message == nil {
		return nil, false, fmt.Errorf("%w: message object required: %v", errInvalidSanitizeInput, err)
	}
	if err := normalizeInputFields(message, "role", "content", "reasoning_content", "tool_calls", "function_call"); err != nil {
		return nil, false, err
	}
	// Some protocol adapters accept alternate roles. Apply protection to
	// the same fields regardless of how the downstream maps the sender.
	changed := false
	for _, field := range []string{"content", "reasoning_content"} {
		if content, ok := message[field]; ok {
			updated, didChange, err := s.sanitizeContent(content, field)
			if err != nil {
				return nil, false, err
			}
			if didChange {
				message[field], changed = updated, true
			}
		}
	}
	for _, field := range []string{"tool_calls", "function_call"} {
		if value, ok := message[field]; ok {
			updated, didChange, err := s.sanitizeToolCalls(value)
			if err != nil {
				return nil, false, err
			}
			if didChange {
				message[field], changed = updated, true
			}
		}
	}
	if !changed {
		return raw, false, nil
	}
	out, err := json.Marshal(message)
	return out, true, err
}

func (s *requestInputSanitizer) sanitizeResponsesInput(raw json.RawMessage) (json.RawMessage, []compression.SanitizedMessageRef, bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return raw, nil, false, nil
	}
	if trimmed[0] == '"' {
		before := s.replacements
		updated, changed, err := s.sanitizeText(raw, "input")
		return updated, []compression.SanitizedMessageRef{messageRef(0, raw, updated, changed, s.replacements-before)}, changed, err
	}
	if trimmed[0] == '{' {
		before := s.replacements
		updated, changed, err := s.sanitizeResponsesItem(raw)
		return updated, []compression.SanitizedMessageRef{messageRef(0, raw, updated, changed, s.replacements-before)}, changed, err
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, nil, false, fmt.Errorf("%w: input: %v", errInvalidSanitizeInput, err)
	}
	refs := make([]compression.SanitizedMessageRef, 0, len(items))
	changed := false
	for i, item := range items {
		before := s.replacements
		updated, didChange, err := s.sanitizeResponsesItem(item)
		if err != nil {
			return nil, nil, false, err
		}
		refs = append(refs, messageRef(i, item, updated, didChange, s.replacements-before))
		if didChange {
			items[i], changed = updated, true
		}
	}
	if !changed {
		return raw, refs, false, nil
	}
	updated, err := json.Marshal(items)
	return updated, refs, true, err
}

func (s *requestInputSanitizer) sanitizeResponsesItem(raw json.RawMessage) (json.RawMessage, bool, error) {
	var item map[string]json.RawMessage
	if err := json.Unmarshal(raw, &item); err != nil || item == nil {
		return nil, false, fmt.Errorf("%w: input item object required: %v", errInvalidSanitizeInput, err)
	}
	if err := normalizeInputFields(item, "type", "content", "text", "refusal", "arguments", "input", "output",
		"name", "action", "summary", "queries", "results", "code", "outputs"); err != nil {
		return nil, false, err
	}
	var kind string
	_ = json.Unmarshal(item["type"], &kind)
	// The IR and legacy Chat adapters can choose different fields from the
	// same item. Keep its typed payload and protect each fallback exactly once.
	updated, changed, err := s.sanitizeResponsesDetails(raw, item, strings.ToLower(strings.TrimSpace(kind)))
	if err != nil {
		return nil, false, err
	}
	out, textChanged, err := s.sanitizeContentFields(updated, item, "text", "content")
	return out, changed || textChanged, err
}

func (s *requestInputSanitizer) sanitizeResponsesDetails(raw json.RawMessage, item map[string]json.RawMessage, kind string) (json.RawMessage, bool, error) {
	// Keep the carrier list aligned with response restoration and compliance.
	// Only the outer walk consumes text and content, including on tool results.
	var changed bool
	var err error
	switch kind {
	case "message", "":
		raw, changed, err = s.sanitizeContentFields(raw, item, "refusal")
	case "function_call", "tool_search_call", "mcp_approval_request", "mcp_call",
		"function_call_output", "custom_tool_call_output", "local_shell_call_output", "apply_patch_call_output":
		return s.sanitizeCallFields(raw, item)
	case "custom_tool_call":
		if value, ok := item["input"]; ok {
			raw, changed, err = s.sanitizeToolBlock(raw, item, "input", value)
		}
	case "reasoning":
		// summary[].text is plaintext the client echoes back next to the
		// opaque encrypted_content; passing it through unsanitized was a
		// verified leak (12h 审计第二十七轮 N1, 2026-10-02). encrypted_content
		// is provider ciphertext and is not inspected.
		raw, changed, err = s.sanitizeContentFields(raw, item, "summary")
	case "web_search_call":
		// action.query is the replayed search text.
		raw, changed, err = s.sanitizeWebSearchCallItem(raw, item)
	case "file_search_call":
		// queries[] and results[].text are replayed plaintext.
		raw, changed, err = s.sanitizeFileSearchCallItem(raw, item)
	case "shell_call_output":
		// Shell outputs use a separate array of text containers.
		raw, changed, err = s.sanitizeShellCallOutputItem(raw, item)
	case "code_interpreter_call":
		// code + outputs[].logs are model/tool plaintext; container_id and
		// image outputs are metadata.
		raw, changed, err = s.sanitizeCodeInterpreterCallItem(raw, item)
	case "apply_patch_call":
		// action.content (create/update patch payload) is plaintext;
		// action.type / action.path are metadata.
		raw, changed, err = s.sanitizeApplyPatchCallItem(raw, item)
	case "shell_call", "local_shell_call", "computer_call":
		// Codex/computer-use 请求侧配对项（*_output 必有对应 call，回放成对）：
		// action 子树（command[]、type 动作的 text、env 等）是客户端回显明文，
		// 逐叶子清洗（第三十轮，2026-10-02）。
		raw, changed, err = s.sanitizeShellActionCallItem(raw, item)
	}
	if err != nil || (item["arguments"] == nil && item["output"] == nil) {
		return raw, changed, err
	}
	// Compatibility adapters can treat a named message as a tool call.
	out, callChanged, err := s.sanitizeCallFields(raw, item)
	return out, changed || callChanged, err
}

func (s *requestInputSanitizer) sanitizeContentFields(raw json.RawMessage, item map[string]json.RawMessage, fields ...string) (json.RawMessage, bool, error) {
	changed := false
	for _, field := range fields {
		value, ok := item[field]
		if !ok {
			continue
		}
		var updated json.RawMessage
		var didChange bool
		var err error
		if field == "text" {
			updated, didChange, err = s.sanitizeText(value, field)
		} else {
			updated, didChange, err = s.sanitizeContent(value, field)
		}
		if err != nil {
			return nil, false, err
		}
		if didChange {
			item[field] = updated
			changed = true
		}
	}
	if !changed {
		return raw, false, nil
	}
	out, err := json.Marshal(item)
	return out, changed, err
}

// A named message can become a tool call even without type=function_call.
// Keep the tool identity scoped to its arguments and output.
func (s *requestInputSanitizer) sanitizeCallFields(raw json.RawMessage, item map[string]json.RawMessage) (json.RawMessage, bool, error) {
	prior := s.ctx
	var tool string
	_ = json.Unmarshal(item["name"], &tool)
	s.ctx = WithRuleField(prior, tool, "")
	defer func() { s.ctx = prior }()
	changed := false
	if value, ok := item["arguments"]; ok {
		updated, didChange, err := s.sanitizeToolValueWithLabel(value, 0, "arguments")
		if err != nil {
			return nil, false, err
		}
		if didChange {
			item["arguments"], changed = updated, true
		}
	}
	if value, ok := item["output"]; ok {
		updated, didChange, err := s.sanitizeContent(value, "output")
		if err != nil {
			return nil, false, err
		}
		if didChange {
			item["output"], changed = updated, true
		}
	}
	if !changed {
		return raw, false, nil
	}
	out, err := json.Marshal(item)
	return out, changed, err
}

// web_search_call 的 action.query 是客户端回传的检索明文；action.results 是
// 回传命中结果（字符串数组或 {text} 对象数组，第三十一轮 §四#7 收口），逐值
// 入洗；action 其余字段与 item 级 id/status 是元数据不动。
func (s *requestInputSanitizer) sanitizeWebSearchCallItem(raw json.RawMessage, item map[string]json.RawMessage) (json.RawMessage, bool, error) {
	actionRaw, ok := item["action"]
	if !ok {
		return raw, false, nil
	}
	var action map[string]json.RawMessage
	if err := json.Unmarshal(actionRaw, &action); err != nil || action == nil {
		// 显式 "action": null 与字段缺失同义直通（错误拒单与缺失直通不一致，
		// R29 审计）；只有非对象形态才拒。
		if actionRaw != nil && string(bytes.TrimSpace(actionRaw)) == "null" {
			return raw, false, nil
		}
		return nil, false, fmt.Errorf("%w: web_search_call action object required: %v", errInvalidSanitizeInput, err)
	}
	changed := false
	if err := normalizeInputFields(action, "query", "results"); err != nil {
		return nil, false, err
	}
	if query, ok := action["query"]; ok {
		updated, didChange, err := s.sanitizeText(query, "query")
		if err != nil {
			return nil, false, err
		}
		if didChange {
			action["query"], changed = updated, true
		}
	}
	if resultsRaw, ok := action["results"]; ok && !(resultsRaw != nil && string(bytes.TrimSpace(resultsRaw)) == "null") {
		// 形态口径与 file_search_call.results 同族：缺失/null 直通、非数组拒单；
		// 元素为字符串直洗，对象洗 .text 叶，其余形态拒单。
		var results []json.RawMessage
		if err := json.Unmarshal(resultsRaw, &results); err != nil {
			return nil, false, fmt.Errorf("%w: web_search_call action.results array required: %v", errInvalidSanitizeInput, err)
		}
		rChanged := false
		for i, el := range results {
			var textEl string
			if err := json.Unmarshal(el, &textEl); err == nil {
				updated, didChange, err := s.sanitizeText(el, "results")
				if err != nil {
					return nil, false, err
				}
				if didChange {
					results[i], rChanged = updated, true
				}
				continue
			}
			var obj map[string]json.RawMessage
			if err := json.Unmarshal(el, &obj); err != nil || obj == nil {
				return nil, false, fmt.Errorf("%w: web_search_call action.results element must be a string or an object", errInvalidSanitizeInput)
			}
			if err := normalizeInputFields(obj, "text"); err != nil {
				return nil, false, err
			}
			text, ok := obj["text"]
			if !ok {
				continue
			}
			updated, didChange, err := s.sanitizeText(text, "text")
			if err != nil {
				return nil, false, err
			}
			if didChange {
				obj["text"] = updated
				out, err := json.Marshal(obj)
				if err != nil {
					return nil, false, err
				}
				results[i], rChanged = out, true
			}
		}
		if rChanged {
			out, err := json.Marshal(results)
			if err != nil {
				return nil, false, err
			}
			action["results"], changed = out, true
		}
	}
	if !changed {
		return raw, false, nil
	}
	actionOut, err := json.Marshal(action)
	if err != nil {
		return nil, false, err
	}
	item["action"] = actionOut
	out, err := json.Marshal(item)
	return out, true, err
}

// file_search_call 回传检索参数与命中结果：queries[]（字符串数组）与
// results[].text（明文）入洗；file_id / attributes / score 等元数据不动。
func (s *requestInputSanitizer) sanitizeFileSearchCallItem(raw json.RawMessage, item map[string]json.RawMessage) (json.RawMessage, bool, error) {
	changed := false
	if value, ok := item["queries"]; ok {
		var queries []json.RawMessage
		if err := json.Unmarshal(value, &queries); err != nil {
			return nil, false, fmt.Errorf("%w: file_search_call queries array: %v", errInvalidSanitizeInput, err)
		}
		qChanged := false
		for i, q := range queries {
			updated, didChange, err := s.sanitizeText(q, "queries")
			if err != nil {
				return nil, false, err
			}
			if didChange {
				queries[i], qChanged = updated, true
			}
		}
		if qChanged {
			out, err := json.Marshal(queries)
			if err != nil {
				return nil, false, err
			}
			item["queries"], changed = out, true
		}
	}
	if value, ok := item["results"]; ok {
		var results []map[string]json.RawMessage
		if err := json.Unmarshal(value, &results); err != nil {
			return nil, false, fmt.Errorf("%w: file_search_call results array: %v", errInvalidSanitizeInput, err)
		}
		rChanged := false
		for _, result := range results {
			if err := normalizeInputFields(result, "text"); err != nil {
				return nil, false, err
			}
			text, ok := result["text"]
			if !ok {
				continue
			}
			updated, didChange, err := s.sanitizeText(text, "text")
			if err != nil {
				return nil, false, err
			}
			if didChange {
				result["text"], rChanged = updated, true
			}
		}
		if rChanged {
			out, err := json.Marshal(results)
			if err != nil {
				return nil, false, err
			}
			item["results"], changed = out, true
		}
	}
	if !changed {
		return raw, false, nil
	}
	out, err := json.Marshal(item)
	return out, changed, err
}

// shell_call_output 回传 shell 执行产物：outputs[] 是无 type 字段的 {text}
// 容器（sanitizeContent 的 typed-block 行走会跳过），逐元素清洗 text。
func (s *requestInputSanitizer) sanitizeShellCallOutputItem(raw json.RawMessage, item map[string]json.RawMessage) (json.RawMessage, bool, error) {
	value, ok := item["outputs"]
	if !ok {
		return raw, false, nil
	}
	var outputs []map[string]json.RawMessage
	if err := json.Unmarshal(value, &outputs); err != nil {
		return nil, false, fmt.Errorf("%w: shell_call_output outputs array: %v", errInvalidSanitizeInput, err)
	}
	changed := false
	for _, output := range outputs {
		if err := normalizeInputFields(output, "text"); err != nil {
			return nil, false, err
		}
		text, ok := output["text"]
		if !ok {
			continue
		}
		updated, didChange, err := s.sanitizeText(text, "text")
		if err != nil {
			return nil, false, err
		}
		if didChange {
			output["text"], changed = updated, true
		}
	}
	if !changed {
		return raw, false, nil
	}
	outArr, err := json.Marshal(outputs)
	if err != nil {
		return nil, false, err
	}
	item["outputs"] = outArr
	out, err := json.Marshal(item)
	return out, true, err
}

// code_interpreter_call 回传模型代码与执行输出：code（明文）与 outputs[].logs
// （stdout/stderr 明文）入洗；container_id 与 image 类输出不动。
func (s *requestInputSanitizer) sanitizeCodeInterpreterCallItem(raw json.RawMessage, item map[string]json.RawMessage) (json.RawMessage, bool, error) {
	changed := false
	if value, ok := item["code"]; ok {
		updated, didChange, err := s.sanitizeText(value, "code")
		if err != nil {
			return nil, false, err
		}
		if didChange {
			item["code"], changed = updated, true
		}
	}
	if value, ok := item["outputs"]; ok {
		var outputs []map[string]json.RawMessage
		if err := json.Unmarshal(value, &outputs); err != nil {
			return nil, false, fmt.Errorf("%w: code_interpreter_call outputs array: %v", errInvalidSanitizeInput, err)
		}
		oChanged := false
		for _, output := range outputs {
			if err := normalizeInputFields(output, "logs"); err != nil {
				return nil, false, err
			}
			logs, ok := output["logs"]
			if !ok {
				continue
			}
			updated, didChange, err := s.sanitizeText(logs, "logs")
			if err != nil {
				return nil, false, err
			}
			if didChange {
				output["logs"] = updated
				oChanged = true
			}
		}
		if oChanged {
			outArr, err := json.Marshal(outputs)
			if err != nil {
				return nil, false, err
			}
			item["outputs"], changed = outArr, true
		}
	}
	if !changed {
		return raw, false, nil
	}
	out, err := json.Marshal(item)
	return out, changed, err
}

// apply_patch_call 回传补丁动作：action.content（create/update 的文件内容）
// 是明文；action.type / action.path 与 call_id 是元数据不动。
func (s *requestInputSanitizer) sanitizeApplyPatchCallItem(raw json.RawMessage, item map[string]json.RawMessage) (json.RawMessage, bool, error) {
	actionRaw, ok := item["action"]
	if !ok {
		return raw, false, nil
	}
	var action map[string]json.RawMessage
	if err := json.Unmarshal(actionRaw, &action); err != nil {
		return nil, false, fmt.Errorf("%w: apply_patch_call action object required: %v", errInvalidSanitizeInput, err)
	}
	if action == nil {
		// 显式 "action": null 与缺失同义直通，非对象形态才拒——与
		// web_search_call 同口径（R29 修 web_search、R30 补齐本族）。
		return raw, false, nil
	}
	if err := normalizeInputFields(action, "content"); err != nil {
		return nil, false, err
	}
	content, ok := action["content"]
	if !ok {
		return raw, false, nil
	}
	updated, didChange, err := s.sanitizeText(content, "content")
	if err != nil {
		return nil, false, err
	}
	if !didChange {
		return raw, false, nil
	}
	action["content"] = updated
	actionOut, err := json.Marshal(action)
	if err != nil {
		return nil, false, err
	}
	item["action"] = actionOut
	out, err := json.Marshal(item)
	return out, true, err
}

// shell_call / local_shell_call / computer_call 的 action 子树逐叶子入洗
// （复用 sanitizeToolValue 的递归行走，credential 键名语义一并继承）。
// 显式 "action": null 与字段缺失同义直通；非对象形态拒单——与
// web_search_call 同口径（R29/R30）。
func (s *requestInputSanitizer) sanitizeShellActionCallItem(raw json.RawMessage, item map[string]json.RawMessage) (json.RawMessage, bool, error) {
	actionRaw, ok := item["action"]
	if !ok {
		return raw, false, nil
	}
	trimmed := bytes.TrimSpace(actionRaw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return raw, false, nil
	}
	if trimmed[0] != '{' {
		return nil, false, fmt.Errorf("%w: action object required", errInvalidSanitizeInput)
	}
	updated, didChange, err := s.sanitizeToolValue(actionRaw, 0)
	if err != nil {
		return nil, false, err
	}
	if !didChange {
		return raw, false, nil
	}
	item["action"] = updated
	out, err := json.Marshal(item)
	return out, true, err
}

// bindInputField scopes metadata to one protocol leaf. Nested text blocks may
// override their container field while tool identity and request pinning survive;
// restoring the previous context prevents leakage into sibling fields.
func (s *requestInputSanitizer) bindInputField(field string) func() {
	prior := s.ctx
	meta, _ := prior.Value(ruleFieldKey{}).(ruleField)
	s.ctx = WithRuleField(prior, meta.tool, field)
	return func() { s.ctx = prior }
}

func (s *requestInputSanitizer) sanitizeContent(raw json.RawMessage, fields ...string) (json.RawMessage, bool, error) {
	if s.contentDepth >= maxNativeToolInputDepth {
		return nil, false, fmt.Errorf("%w: nested content depth", errInvalidSanitizeInput)
	}
	s.contentDepth++
	defer func() { s.contentDepth-- }()
	if len(fields) > 0 {
		restore := s.bindInputField(fields[0])
		defer restore()
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return raw, false, nil
	}
	switch trimmed[0] {
	case '"':
		return s.sanitizeText(raw)
	case '{':
		return s.sanitizeContentBlock(raw)
	case '[':
		var blocks []json.RawMessage
		if err := json.Unmarshal(raw, &blocks); err != nil {
			return nil, false, fmt.Errorf("%w: content blocks: %v", errInvalidSanitizeInput, err)
		}
		changed := false
		for i, block := range blocks {
			var updated json.RawMessage
			var didChange bool
			var err error
			if trimmedBlock := bytes.TrimSpace(block); len(trimmedBlock) > 0 && trimmedBlock[0] == '"' {
				updated, didChange, err = s.sanitizeText(block)
			} else {
				updated, didChange, err = s.sanitizeContentBlock(block)
			}
			if err != nil {
				return nil, false, err
			}
			if didChange {
				blocks[i], changed = updated, true
			}
		}
		if !changed {
			return raw, false, nil
		}
		updated, err := json.Marshal(blocks)
		return updated, true, err
	default:
		return nil, false, fmt.Errorf("%w: content must be text or content blocks", errInvalidSanitizeInput)
	}
}

func (s *requestInputSanitizer) sanitizeContentBlock(raw json.RawMessage) (json.RawMessage, bool, error) {
	var block map[string]json.RawMessage
	if err := json.Unmarshal(raw, &block); err != nil || block == nil {
		return nil, false, fmt.Errorf("%w: content block object required: %v", errInvalidSanitizeInput, err)
	}
	if err := normalizeInputFields(block, "type", "text", "refusal", "content", "input", "name", "thinking", "signature"); err != nil {
		return nil, false, err
	}
	var kind string
	_ = json.Unmarshal(block["type"], &kind)
	// Tool-result and system adapters can read text on any kind of block.
	// Only inspect these named fields, never media source.data or signatures.
	changed := false
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "refusal":
		return s.sanitizeContentFields(raw, block, "refusal", "text", "content")
	case "tool_use":
		if value, ok := block["input"]; ok {
			var err error
			raw, changed, err = s.sanitizeToolBlock(raw, block, "input", value)
			if err != nil {
				return nil, false, err
			}
		}
	case "thinking":
		if !signedThinkingBlock(block) {
			return s.sanitizeContentFields(raw, block, "thinking", "text", "content")
		}
		// Check signed thinking before creating any placeholders (r1058).
		// Adapters can also consume adjacent message fields.
		if _, ok := block["thinking"]; ok {
			if _, _, err := s.sanitizeSignedThinkingBlock(raw, block); err != nil {
				return nil, false, err
			}
		}
	}
	out, textChanged, err := s.sanitizeContentFields(raw, block, "text", "content")
	return out, changed || textChanged, err
}

// signedThinkingBlock reports a thinking block that carries a non-empty
// signature. Anthropic validates the signature over the thinking text: the
// bytes cannot be rewritten without invalidating the request upstream.
func signedThinkingBlock(block map[string]json.RawMessage) bool {
	var signature string
	_ = json.Unmarshal(block["signature"], &signature)
	return signature != ""
}

// sanitizeSignedThinkingBlock 对带签名的 thinking 块只检测、不改写，
// 并按「强凭据 / 散文弱命中」**分级**处理（★ D1，2026-11-19 审计轮）。
//
// r1057（2026-11-17）把「有签名即拒」收窄成「检出敏感且需改写才拒」；
// r1058（2026-11-18）再收掉最后一档：**不再拒绝，放行原文 + WARN 观测**。
// 生产实证（211 request 8c7f0963）：检测器在签名 thinking 里把普通英文词
// 当凭据（"Bearer token 检查" 里的 "token"），拒绝＝把「一次误报」升级成
// 「整个会话砖化」，且客户端不可自愈（重发的还是同一份会话）。
//
// ★ D1 分级阻断（本轮落地）：r1058 的「一律放行」留了一个真实缺口——
//
//	`signature` 字段**完全由客户端控制**，客户端可以伪造一个带签名的
//	thinking 块把真凭据夹带出网。对**不验签的上游**（自建 vLLM / Ollama /
//	内部代理）这条路径等于无条件脱敏旁路。而 Anthropic 官方上游验签 ⇒
//	「客户端伪造会在上游被拒」的论证只对那部分上游成立。
//
//	分级后的行为：
//	  · 强凭据形态（厂商密钥前缀 / JWT / 长不透明令牌）⇒ **拒整请求(400)**。
//	    这是唯一能真正关闭旁路的动作（改写不可行、剥块会改变会话语义）。
//	  · 散文级弱命中 ⇒ 仍原样放行（保持 r1058 的「不砖化会话」结论），
//	    但日志从 WARN 升级为 ERROR 并带规则名。
//
// 为什么放行（弱命中）是安全的：
//   - 正常链路里这段文本是**模型自己上一轮的思考回显**——上游模型已经见过
//     并签名过这些字节；原样送回不产生新的暴露面；
//   - 改写在密码学上不可能（签名覆盖 thinking 文本），拒绝只留下「砖会话」
//     这一种结局——误报债（r1028/r1046/r1058 三轮同族）会让它反复兑现。
//
// 日志与错误串只带类型/规则/计数（security 轮纪律：观测日志与错误响应
// 均不含用户原文/凭据）。残余风险（窄判据漏过的裸长串）登记在主档 D1。
func (s *requestInputSanitizer) sanitizeSignedThinkingBlock(raw json.RawMessage, block map[string]json.RawMessage) (json.RawMessage, bool, error) {
	restore := s.bindInputField("thinking")
	defer restore()
	var text string
	if err := json.Unmarshal(block["thinking"], &text); err != nil {
		return nil, false, fmt.Errorf("%w: thinking field must be a string: %v", errInvalidSanitizeInput, err)
	}
	fragments, err := s.sanitizer.detectInputFragments(s.ctx, text)
	if err != nil {
		return nil, false, err
	}
	if len(fragments) == 0 {
		return raw, false, nil
	}
	types := make([]string, 0, len(fragments))
	rules := map[string]bool{}
	for _, f := range fragments {
		types = append(types, string(f.Type))
		if f.RuleID != "" {
			rules[f.RuleID] = true
		}
	}
	sort.Strings(types)
	ruleList := make([]string, 0, len(rules))
	for id := range rules {
		ruleList = append(ruleList, id)
	}
	sort.Strings(ruleList)
	logger := s.logger
	if logger == nil {
		logger = slog.Default()
	}
	// ★ D1（2026-11-19 审计轮）分级阻断：
	//
	//	· 强凭据形态（厂商密钥 / JWT / 长不透明令牌）⇒ **拒整请求**。
	//	  `signature` 字段完全由客户端控制，客户端可以伪造带签名的 thinking
	//	  块把真凭据夹带出网；对不验签的上游（自建 vLLM / Ollama / 内部
	//	  代理）等于无条件脱敏旁路。
	//	· 散文级弱命中 ⇒ 仍原样放行（拒＝会话砖化，r1058 事故本体），
	//	  但日志从 WARN 升级为 ERROR 并带规则名，让「被放行的敏感内容」
	//	  在观测面上可见。
	//
	// 错误串只含固定文案，**不含**任何命中值（security 轮纪律：观测日志
	// 与错误响应均不含用户原文/凭据）。
	strong, weak := classifySignedThinkingFragments(fragments)
	if len(strong) > 0 {
		strongTypes := make([]string, 0, len(strong))
		strongRules := map[string]bool{}
		for _, f := range strong {
			strongTypes = append(strongTypes, string(f.Type))
			if f.RuleID != "" {
				strongRules[f.RuleID] = true
			}
		}
		sort.Strings(strongTypes)
		strongRuleList := make([]string, 0, len(strongRules))
		for id := range strongRules {
			strongRuleList = append(strongRuleList, id)
		}
		sort.Strings(strongRuleList)
		logger.ErrorContext(s.ctx, "sanitize: signed thinking carries credential-shaped content, request rejected",
			"action", "block",
			"hits", len(strong),
			"types", strings.Join(strongTypes, ","),
			"rules", strings.Join(strongRuleList, ","),
		)
		return nil, false, fmt.Errorf("%w: signed thinking carries credential-shaped content", errInvalidSanitizeInput)
	}
	logger.ErrorContext(s.ctx, "sanitize: signed thinking passed through verbatim (signature cannot be rewritten)",
		"action", "observe",
		"hits", len(weak),
		"types", strings.Join(types, ","),
		"rules", strings.Join(ruleList, ","),
	)
	// 原样放行：不铸占位符、不动 offset/mapping（外发 body 与会话字典
	// 都不该看到这次未发生的改写）。
	return raw, false, nil
}

func (s *requestInputSanitizer) sanitizeText(raw json.RawMessage, fields ...string) (json.RawMessage, bool, error) {
	if len(fields) > 0 {
		restore := s.bindInputField(fields[0])
		defer restore()
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, false, fmt.Errorf("%w: text field must be a string: %v", errInvalidSanitizeInput, err)
	}
	result, err := s.sanitizer.sanitizeInputStable(s.ctx, value, s.offset, s.existing)
	if err != nil {
		return nil, false, err
	}
	if len(result.SanitizeMap) == 0 {
		return raw, false, nil
	}
	s.replacements += len(result.Fragments)
	for placeholder, original := range result.SanitizeMap {
		s.mapping[placeholder] = original
		if p, ok := ParsePlaceholder(placeholder); ok {
			if p.Index > s.offset[p.Type] {
				s.offset[p.Type] = p.Index
			}
			if p.Index > s.usedCount[string(p.Type)] {
				s.usedCount[string(p.Type)] = p.Index
			}
		}
	}
	updated, err := json.Marshal(result.SanitizedText)
	return updated, true, err
}

func writeSanitizeFailure(w http.ResponseWriter, r *http.Request, status int) {
	message := "Request sanitization unavailable"
	kind := "server_error"
	if status == http.StatusForbidden {
		message, kind = "Request blocked by sensitive information policy", "policy_violation"
	}
	if status == http.StatusBadRequest {
		message, kind = "Invalid request body", "invalid_request"
	} else if status == http.StatusRequestEntityTooLarge {
		message, kind = "Request body too large", "invalid_request"
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if r != nil && r.URL != nil && r.URL.Path == "/v1/messages" {
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": map[string]string{"type": kind, "message": message}})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"type": kind, "message": message, "code": "sanitization_failed"}})
}
