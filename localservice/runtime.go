// Package localservice —— 本地推理服务的「自动感知 / 启动 / 入供应商」。
//
// # 这条线要解决什么
//
// 仓库里早就有 kind='local' 的供应商通路（provider_catalog 的 ollama / mlx /
// llamacpp / lmstudio / vllm 条目、admin 的本地供应商创建、discovery 的本地
// 上下文回填、domains/streaming/executors/executor_ollama.go 的 ollama-native
// 协议执行器），但**「谁来把本机跑着的本地服务变成供应商」这一段是空的**：
//
//   - scripts/local-models/register-local-provider.sh 是**手工脚本**（要人先
//     敲一条命令、再登录网关）；
//   - 网关自己**不会**去问「本机有没有推理服务在跑」。
//
// ⇒ 于是「本地明明跑着 ollama、模型就在那儿、但网关不知道」是常态。
//
// # 本包的职责边界（刻意收窄，避免与既有实现重复造轮子）
//
//	感知（Scan）  —— 探本机/本容器可达的候选端点，认出是哪一种运行时、
//	                 列出它暴露的模型。**只读**，不碰 DB。
//	启动（Start） —— 把「可机器化启动」的运行时拉起来（目前只有 ollama
//	                 `ollama serve`），并等它就绪。**只管进程**，不管注册。
//	入供应商（Register） —— 把认出来的服务幂等地写成 providers + 占位凭据，
//	                 随后触发既有的 discovery 管线去建 provider_models /
//	                 credential_model_bindings。
//
// ★ **模型清单的落库不在本包做**：既有管线（modelcatalog.UpsertCredentialModel
//
//	＋ discovery.Service.RunOnce）已经是唯一实现 ⇒ 本包只**触发**它，不重写它。
//
// # 端口/启动提示词的真源在 DB
//
// provider_catalog.capabilities 里已经登记了 hosting_type / default_port /
// start_hint（migration 671 起的既有数据）。⇒ 本包的 Go 侧表只负责
// **「怎么认出一种运行时」（指纹）**，端口等元数据默认从 DB 读；
// 无 DB 的场景（宿主侧 CLI）才退回到本包的兜底端口表 —— 且那道兜底表
// 由 TestDefaultPortsMatchCatalogMigration 钉住与 migration 671 一致。
package localservice

import (
	"sort"
	"strings"
)

// 运行时种类。★ 取值域与 provider_catalog.capabilities.hosting_type 对齐
// （ollama / mlx-lm / llamacpp / lmstudio / vllm）。
const (
	// KindOllama —— Ollama（原生 /api/tags + OpenAI 兼容 /v1/models）。
	KindOllama = "ollama"
	// KindLlamaCPP —— llama.cpp 的 llama-server（/props 暴露 model_path）。
	KindLlamaCPP = "llamacpp"
	// KindLMStudio —— LM Studio 本地服务器（/api/v0/models）。
	KindLMStudio = "lmstudio"
	// KindVLLM —— vLLM 的 OpenAI 兼容服务器（/version 回 JSON version）。
	KindVLLM = "vllm"
	// KindMLXLM —— mlx_lm.server（/health）。
	KindMLXLM = "mlx-lm"
	// KindMacosSay —— macOS say+afconvert 的 OpenAI 兼容 TTS 垫片。
	//
	// ★ 它**没有**独有的原生路径（★ 实测 /props、/version、/api/v0/models、
	//   /api/tags 全 404 ★）⇒ ★ 靠载荷自报认出（★ 见 `Runtime.PayloadOwner` ★）。
	KindMacosSay = "macos-say"
	// KindOpenAICompat —— 认出是「OpenAI 兼容的本地推理服务」，但认不出具体家数。
	//
	// ★ 它**不参与注册**：provider_catalog 里没有对应的 kind='local' 条目 ⇒
	//   只能**报告**（「这台认不出来但确实是本地推理服务」），不硬塞一个供应商。
	KindOpenAICompat = "openai-compatible"
)

// Runtime 描述一种本地推理运行时的**指纹**与**兜底元数据**。
//
// ★ 字段分工（别混）：
//   - Kind / NativeProbePath / VersionPath 是**指纹**（怎么认出它）——本包的真源。
//   - DefaultPort / StartHint 是**兜底元数据**（无 DB 时的退路）——DB 里
//     provider_catalog.capabilities 有权威副本；两者不一致由
//     TestDefaultPortsMatchCatalogMigration 门红。
type Runtime struct {
	// Kind 是运行时种类（= hosting_type）。
	Kind string
	// DisplayName 是面向人的名字。
	DisplayName string
	// DefaultPort 是该运行时的默认端口（兜底用；DB 有权威副本）。
	DefaultPort int
	// NativeProbePath 是该运行时的**决定性**原生探针路径（相对服务根）。
	//
	// ★ 只在「已确认是 OpenAI 兼容服务」之后才用来细分家数 ⇒ 它 404 只说明
	//   「不是这一家」，不说明「服务坏了」。
	NativeProbePath string
	// PayloadOwner 是该运行时在 OpenAI 兼容面 /v1/models 里**自报**的 owned_by
	// （★ 空 ⇒ 该运行时的指纹不靠载荷自报 ★）。
	//
	// ★ 为什么要这一维（★ 2026-12-02 第 155 轮实测 ★）：★ 有些本地服务
	//   **没有**独有的原生路径（★ macOS say 垫片的 /props、/version、
	//   /api/v0/models 全 404 ⇒ 路径一条都判不出来 ★）⇒ ★ 但它在 /v1/models
	//   里自报 owned_by ⇒ ★ 载荷自报是**比「路径存在」更强**的身份声明
	//   （★ 路径存在只说明「服务有这条路径」★）⇒ ★ 用它做判据、★
	//   且排在路径判据**之前**（★ 见 probe.go 的 refineKind ★）
	PayloadOwner string
	// VersionPath 是取版本号的路径（可空）。
	VersionPath string
	// StartCommand 是**可机器化**的启动命令（可空 ⇒ 该运行时需人工启动）。
	//
	// ★ 只放「不需要模型参数就能起来」的运行时（目前只有 ollama serve）。
	//   vLLM / llama.cpp / LM Studio 的启动命令依赖具体模型路径或 GUI，
	//   写进来就是**假自动化** ⇒ 不写（Start 走「不可自动启动」分支，
	//   并把 catalog 的 start_hint 回给操作者）。
	StartCommand []string
	// StartHint 是给人看的启动提示（兜底用；DB 里有权威副本）。
	StartHint string
}

// runtimes 是本包认识的运行时指纹表。
//
// ★ 顺序即**细分优先级**：Scan 先用 ollama 的原生路径（决定性），
//
//	其余家数在确认 OpenAI 兼容面之后按此表顺序细分。
var runtimes = []Runtime{
	{
		Kind:            KindOllama,
		DisplayName:     "Ollama",
		DefaultPort:     11434,
		NativeProbePath: "/api/tags",
		VersionPath:     "/api/version",
		StartCommand:    []string{"ollama", "serve"},
		StartHint:       "ollama serve",
	},
	{
		Kind:            KindLlamaCPP,
		DisplayName:     "llama.cpp",
		DefaultPort:     8082,
		NativeProbePath: "/props",
		StartHint:       "llama-server -m <gguf> --port 8082",
	},
	{
		Kind:            KindLMStudio,
		DisplayName:     "LM Studio",
		DefaultPort:     1234,
		NativeProbePath: "/api/v0/models",
		StartHint:       "LM Studio GUI → Developer → Start Server",
	},
	{
		Kind:            KindVLLM,
		DisplayName:     "vLLM",
		DefaultPort:     8000,
		NativeProbePath: "/version",
		StartHint:       "vllm serve <model> --port 8000",
	},
	{
		Kind:            KindMLXLM,
		DisplayName:     "MLX LM",
		DefaultPort:     8080,
		NativeProbePath: "/health",
		StartHint:       "mlx_lm.server --model <path> --port 8080",
	},
	{
		// ★ macOS say TTS 垫片（★ 排在本表末尾：★ 它的判据是**载荷自报**、
		//   不靠路径 ⇒ ★ 在 refineKind 里**先于**路径判据生效 ★）。
		//
		// ★ 为什么必须有它（★ 2026-12-02 第 155 轮实测 ★）：★ 该垫片的
		//   /props、/version、/api/v0/models、/api/tags **全 404** ★
		//   ⇒ ★ 路径一条都判不出来 ★；★★ 而它的 /health 回 200 ⇒ ⇒
		//   ⇒ 落进「/health ⇒ MLX」那条**松判据** ⇒ ⇒ **TTS 服务被认成
		//   MLX LM** ⇒ ⇒ 顺带把一个 TTS 服务注册成了 `mlx` 供应商 ★★
		//   ⇒ ⇒ 载荷自报 owned_by="macos-say" 是**决定性**的（★ 实测
		//   /v1/models 回 {"id":"tts-macos-say","owned_by":"macos-say",
		//   "capabilities":{"audio_output":true}} ★）
		Kind:         KindMacosSay,
		DisplayName:  "macOS say TTS",
		DefaultPort:  8086,
		PayloadOwner: "macos-say",
		StartHint:    "python3 modelhub-tts-server.py --host 0.0.0.0 --port 8086",
	},
}

// RuntimeByKind 按 kind 取运行时描述（未知名 ⇒ ok=false）。
func RuntimeByKind(kind string) (Runtime, bool) {
	kind = strings.TrimSpace(strings.ToLower(kind))
	for _, rt := range runtimes {
		if rt.Kind == kind {
			return rt, true
		}
	}
	return Runtime{}, false
}

// KnownRuntimes 返回全部已知运行时（副本，调用方改不动包内状态）。
func KnownRuntimes() []Runtime {
	out := make([]Runtime, len(runtimes))
	copy(out, runtimes)
	return out
}

// DefaultPorts 返回兜底端口表（升序、去重）。
//
// ★ 这张表是**无 DB 场景**（宿主侧 CLI / 单测）的退路；网关运行时用的是
//
//	provider_catalog.capabilities.default_port（DB 真源）。
func DefaultPorts() []int {
	seen := map[int]bool{}
	var out []int
	for _, rt := range runtimes {
		if rt.DefaultPort <= 0 || seen[rt.DefaultPort] {
			continue
		}
		seen[rt.DefaultPort] = true
		out = append(out, rt.DefaultPort)
	}
	sort.Ints(out)
	return out
}
