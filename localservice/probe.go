package localservice

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// 默认探测参数。★ 本地服务都是回环/私网 ⇒ 超时给短一点，扫描才不拖。
const (
	// DefaultProbeTimeout 是单次 HTTP 探测的超时。
	DefaultProbeTimeout = 1200 * time.Millisecond
	// probeMaxBodyBytes 是探测响应体的读取上限（防本地服务回大 body）。
	probeMaxBodyBytes = 4 << 20
	// nativeModelProbeLimit 是 Ollama 原生 /api/tags 最多读多少个模型名。
	nativeModelProbeLimit = 512
)

// Service 是一个**被认出来**的本地推理服务。
//
// ★ 它描述的是「这台服务是什么、在哪、暴露了什么」，
//
//	**不含**任何供应商/凭据语义（那是 register.go 的事）。
type Service struct {
	// Kind 是运行时种类（KindOllama / KindLlamaCPP / … / KindOpenAICompat）。
	Kind string `json:"kind"`
	// DisplayName 是面向人的名字（认不出具体家数时给通用名）。
	DisplayName string `json:"display_name"`
	// RootURL 是服务根（http://host:port）。
	RootURL string `json:"root_url"`
	// BaseURL 是 OpenAI 兼容面的 base（http://host:port/v1）——供应商用它。
	BaseURL string `json:"base_url"`
	// Host / Port 是拆开形态（注册时拼 base_url 用）。
	Host string `json:"host"`
	Port int    `json:"port"`
	// Models 是该服务当前暴露的模型（OpenAI 兼容面的 id 形态）。
	Models []string `json:"models"`
	// Version 是服务自报版本（认得出才有）。
	Version string `json:"version"`
}

// ProbeResult 是探测结果。
//
// ★ 用结构体而不是 (svc, err) 表达「不是本地服务」——
//
//	「没认出来」是**正常结论**（端口上跑的是别的东西），不是错误。
type ProbeResult struct {
	// Recognized 表示认出了一种本地推理服务。
	Recognized bool
	// Service 在 Recognized=true 时非空。
	Service *Service
	// Reason 在 Recognized=false 时说明为什么（例如「/v1/models 返回 404」）。
	Reason string
}

// Probe 对一个候选端点做指纹识别。
//
// ★ root 允许带 /v1 后缀（内部会剥掉）——因为调用方手里的 base_url 常常
//
//	就是 `http://host:11434/v1` 这种形态。
func Probe(ctx context.Context, client *http.Client, root string) ProbeResult {
	if client == nil {
		client = &http.Client{Timeout: DefaultProbeTimeout}
	}
	root = normalizeRoot(root)
	if root == "" {
		return ProbeResult{Reason: "empty endpoint"}
	}

	// ① Ollama 原生面（决定性）：/api/tags 返回 {"models":[...]}。
	//
	// ★ 为什么先探它而不是先探 /v1/models：ollama **同时**提供两者，
	//   而 /v1/models 的形状与 llama.cpp/vLLM/LM Studio 完全一样 ⇒
	//   先探通用面会丢掉「这是 ollama」这个信息。
	if body, ok := getJSON(ctx, client, root+"/api/tags"); ok {
		if _, hasModels := body["models"]; hasModels {
			svc := &Service{
				Kind:        KindOllama,
				DisplayName: "Ollama",
				RootURL:     root,
				// ★ 有 OpenAI 兼容面（★ ollama 两面都有 ★）⇒ ★ base_url 带 /v1 ★
				BaseURL: root + "/v1",
			}
			svc.Models = openAIModelIDs(ctx, client, root)
			if len(svc.Models) == 0 {
				svc.Models = nativeModelNames(body)
			}
			svc.Version = ollamaVersion(ctx, client, root)
			return ProbeResult{Recognized: true, Service: svc}
		}
	}

	// ② OpenAI 兼容面：/v1/models 返回 {"object":"list","data":[...]}。
	modelsBody, ok := getJSON(ctx, client, root+"/v1/models")
	if !ok {
		// ★ ②' 根页自报（★ 只在 OpenAI 兼容面**不可用**时启用 ★）：
		//
		//   有些本地服务根本不说 OpenAI 方言（★ whisper.cpp：/v1/models 404 ★）
		//   ⇒ ★ 路径判据一条都判不出来 ⇒ ★ 唯一的身份来源是**它自己的根页** ★
		if svc, hit := probeRootSelfReport(ctx, client, root); hit {
			return ProbeResult{Recognized: true, Service: svc}
		}
		return ProbeResult{Reason: "no OpenAI-compatible /v1/models on this endpoint"}
	}
	if _, hasData := modelsBody["data"]; !hasData {
		return ProbeResult{Reason: "/v1/models response has no \"data\" array"}
	}

	svc := &Service{
		Kind:        KindOpenAICompat,
		DisplayName: "OpenAI-compatible local service",
		RootURL:     root,
		// ★ 有 OpenAI 兼容面 ⇒ ★ base_url 带 /v1 ★
		BaseURL: root + "/v1",
		Models:  modelIDsFromOpenAI(modelsBody),
	}
	svc.Kind, svc.DisplayName = refineKind(ctx, client, root, modelsBody)
	return ProbeResult{Recognized: true, Service: svc}
}

// probeRootSelfReport 按**服务根页的自报**认运行时。
//
// ★ 口径：★ 遍历指纹表（★ 同一把尺子 ★）⇒ ★ 谁的 RootTitleMarker 逐字出现在
//
//	根页 HTML 里 ⇒ 就是谁（★ 表里没有声明 ⇒ 认不出、★ 不猜 ★）
//
// ★ 为什么只在「OpenAI 兼容面不可用」时启用（★ 不在 refineKind 里 ★）：
//
//	★ 兼容面可用时**已经认得出家数**（★ 有载荷自报、有路径判据 ★）
//	⇒ ★ 先走兼容面（★ 顺带拿到模型清单 ★）⇒ ★ 兼容面不可用时才落到这里 ★
//	⇒ ★ 也因此**不会**给每个本地服务都多发一次根页请求 ★
//
// ★ 为什么标题自报够格当判据（★ 与 owned_by 同级 ★）：★ 它是服务**自己
//
//	声明**自己是谁（★ 而「/health 回 200」只说明「服务有这条路径」★）
//
// ★ 而 BaseURL **留空**：★ 这个服务**没有** OpenAI 兼容面 ⇒ ★ 它的 base_url
//
//	由目录模板给（★ whisper.cpp 的端点是 /inference、★ 不带 /v1 ★）
func probeRootSelfReport(ctx context.Context, client *http.Client, root string) (*Service, bool) {
	body, ok := getText(ctx, client, root+"/")
	if !ok {
		return nil, false
	}
	for _, rt := range runtimes {
		if rt.RootTitleMarker == "" {
			continue
		}
		if !strings.Contains(body, rt.RootTitleMarker) {
			continue
		}
		return &Service{
			Kind:        rt.Kind,
			DisplayName: rt.DisplayName,
			RootURL:     root,
		}, true
	}
	return nil, false
}

// refineKind 在「已确认是 OpenAI 兼容服务」之后细分家数。
//
// ★ 判据强度排序（★ 强 → 弱 ★）：
//
//	① 载荷自报 owned_by（★ 服务**自己声明**自己是谁 ★）
//	② /props（llama.cpp 独有字段）→ /api/v0/models（LM Studio 独有）
//	→ /version（vLLM 回 JSON）→ /health（★ 最松：★ 任何回 200 的 /health
//	  都会被当成 MLX ★）
//
// ★ ①② 的顺序**不能反**（★ 2026-12-02 第 155 轮实测 ★）：★ macOS say 垫片
//
//	的 /props、/version、/api/v0/models、/api/tags **全 404** ⇒ ★ 路径一条
//	都判不出来 ★ ⇒ ★ 而它的 /health 回 200 ⇒ ⇒ **落进 ② 的最后一条**
//	⇒ ⇒ **TTS 服务被认成 MLX LM** ⇒ ⇒ 载荷自报 owned_by="macos-say" 是
//	**决定性**的 ⇒ ★ 必须排在 /health 那条松判据之前 ★
//
// ★ 细分失败**不是失败**：退回 KindOpenAICompat（可报告、不可注册）。
func refineKind(ctx context.Context, client *http.Client, root string, modelsBody map[string]any) (kind, display string) {
	// ① 载荷自报身份（★ 比「路径存在」更强 ★）。
	if rt, ok := runtimeByPayloadOwner(modelsBody); ok {
		return rt.Kind, rt.DisplayName
	}
	// ② llama.cpp：/props 的 JSON 里有 model_path / model_type。
	if body, ok := getJSON(ctx, client, root+"/props"); ok {
		if _, hasPath := body["model_path"]; hasPath {
			return KindLlamaCPP, "llama.cpp"
		}
		if _, hasType := body["model_type"]; hasType {
			return KindLlamaCPP, "llama.cpp"
		}
	}
	// LM Studio：/api/v0/models（OpenAI 兼容面之外的 v0 管理面）。
	if _, ok := getJSON(ctx, client, root+"/api/v0/models"); ok {
		return KindLMStudio, "LM Studio"
	}
	// vLLM：/version 回 JSON（llama.cpp 的 /version 是纯文本 ⇒ 不吃这一条）。
	if body, ok := getJSON(ctx, client, root+"/version"); ok {
		if _, hasVersion := body["version"]; hasVersion {
			return KindVLLM, "vLLM"
		}
	}
	// MLX：/health 回 200（llama.cpp 也有 /health，但它上面已被 /props 摘走）。
	if ok := getStatusOK(ctx, client, root+"/health"); ok {
		return KindMLXLM, "MLX LM"
	}
	return KindOpenAICompat, "OpenAI-compatible local service"
}

// runtimeByPayloadOwner 按 /v1/models 载荷里自报的 owned_by 认运行时。
//
// ★ 口径：★ 遍历指纹表（★ 同一把尺子 ★）⇒ ★ 谁声明的 owned_by 对得上、
//
//	就是谁 ⇒ ★ 表里没有声明 ⇒ 认不出（★ 不猜 ★）
//
// ★ 判据强度：★ 「某个路径存在」只能说明「服务有这条路径」（★ 弱 ★）；
//
//	而 owned_by 是服务**自己声明**自己是谁（★ 强 ★）⇒ ★ 所以它排在
//	路径判据之前（★ 见 refineKind ★）
func runtimeByPayloadOwner(body map[string]any) (Runtime, bool) {
	owners := payloadOwners(body)
	if len(owners) == 0 {
		return Runtime{}, false
	}
	for _, rt := range runtimes {
		if rt.PayloadOwner == "" {
			continue
		}
		if owners[strings.ToLower(rt.PayloadOwner)] {
			return rt, true
		}
	}
	return Runtime{}, false
}

// payloadOwners 收集 /v1/models 载荷里各模型自报的 owned_by（小写、去重）。
func payloadOwners(body map[string]any) map[string]bool {
	out := map[string]bool{}
	data, _ := body["data"].([]any)
	for _, item := range data {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		owner, _ := m["owned_by"].(string)
		owner = strings.ToLower(strings.TrimSpace(owner))
		if owner == "" {
			continue
		}
		out[owner] = true
	}
	return out
}

// normalizeRoot 把候选端点归一成「服务根」形态：去掉尾斜杠与 /v1 后缀。
func normalizeRoot(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.TrimRight(s, "/")
	s = strings.TrimSuffix(s, "/v1")
	return strings.TrimRight(s, "/")
}

// getJSON 发一次 GET 并解析 JSON。ok=false 表示「不可用或不是 JSON」。
//
// ★ 只对 200 判定 ok=true —— 404/500 一律当作「这条路径不成立」，
//
//	而不是错误（本地服务的路径差异是常态，不是异常）。
func getJSON(ctx context.Context, client *http.Client, url string) (map[string]any, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, false
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, probeMaxBodyBytes))
	if err != nil {
		return nil, false
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, false
	}
	return out, true
}

// getText 发一次 GET 并取回**文本**响应体（给根页 HTML 这种非 JSON 路径用）。
//
// ★ 只对 200 判定 ok=true —— 与 getJSON 同一口径（★ 404/500 = 「这条路径
//
//	不成立」★，不是错误）。
func getText(ctx context.Context, client *http.Client, url string) (string, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", false
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, probeMaxBodyBytes))
	if err != nil {
		return "", false
	}
	return string(raw), true
}

// getStatusOK 只看状态码（给 /health 这种非 JSON 路径用）。
func getStatusOK(ctx context.Context, client *http.Client, url string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, probeMaxBodyBytes))
	return resp.StatusCode == http.StatusOK
}

// modelIDsFromOpenAI 从 {"data":[{"id":"..."}]} 取模型 id。
func modelIDsFromOpenAI(body map[string]any) []string {
	data, _ := body["data"].([]any)
	out := make([]string, 0, len(data))
	for _, item := range data {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id, _ := m["id"].(string)
		if id == "" {
			continue
		}
		out = append(out, id)
	}
	return out
}

// nativeModelNames 从 ollama 原生 {"models":[{"name":"..."}]} 取模型名。
func nativeModelNames(body map[string]any) []string {
	models, _ := body["models"].([]any)
	out := make([]string, 0, len(models))
	for _, item := range models {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := m["name"].(string)
		if name == "" {
			name, _ = m["model"].(string)
		}
		if name == "" {
			continue
		}
		out = append(out, name)
	}
	return out
}

// openAIModelIDs 取 OpenAI 兼容面的模型 id（认不出时返回空）。
func openAIModelIDs(ctx context.Context, client *http.Client, root string) []string {
	body, ok := getJSON(ctx, client, root+"/v1/models")
	if !ok {
		return nil
	}
	return modelIDsFromOpenAI(body)
}

// ollamaVersion 取 ollama 版本（取不到不影响识别）。
func ollamaVersion(ctx context.Context, client *http.Client, root string) string {
	body, ok := getJSON(ctx, client, root+"/api/version")
	if !ok {
		return ""
	}
	v, _ := body["version"].(string)
	return v
}

// sortServices 按 kind 排序（报告稳定可读）。
func sortServices(svcs []Service) {
	sort.Slice(svcs, func(i, j int) bool { return svcs[i].Kind < svcs[j].Kind })
}
