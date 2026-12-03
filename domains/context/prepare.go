// Package context implements the /v1/context/prepare endpoint for W5.1 memory recall.
//
// W5 记忆与上下文闭环：召回面（读）+ 沉淀面（写）。
// 本包实现召回面，对标灵果 mem0/cognee 的检索能力。
//
// 架构决策：
//   - 包装现有的 domains/memory.Reader 接口（已实现 Memora 集成）
//   - 利用 domains/hooks/externalhost 可选 enrich（W3.3 外部钩子）
//   - fail-open 语义：Memora 故障不阻塞主请求路径
package context

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/memory"
)

// PrepareRequest is the input to POST /v1/context/prepare.
type PrepareRequest struct {
	// SessionID 会话 ID，用于召回该会话的历史记忆
	SessionID string `json:"session_id"`

	// Query 当前用户查询，用于相似度检索
	Query string `json:"query"`

	// TopK 返回 Top-K 条最相关记忆，默认 5
	TopK int `json:"top_k,omitempty"`

	// UserID 用户 ID（可选，用于跨会话召回）
	UserID string `json:"user_id,omitempty"`
}

// PrepareResponse is the output of POST /v1/context/prepare.
type PrepareResponse struct {
	// Memories 召回的记忆列表，按相似度降序
	Memories []Memory `json:"memories"`

	// TotalRecalled 实际召回的记忆数
	TotalRecalled int `json:"total_recalled"`

	// Source 记忆来源（memora/mem0/cognee）
	Source string `json:"source"`

	// LatencyMs 召回耗时（毫秒）
	LatencyMs int64 `json:"latency_ms"`
}

// Memory represents a single recalled memory item.
type Memory struct {
	// ID 记忆唯一标识
	ID string `json:"id"`

	// Text 记忆文本内容
	Text string `json:"text"`

	// Score 相似度得分（0-1，越高越相关）
	Score float64 `json:"score"`

	// Tags 标签（可选）
	Tags []string `json:"tags,omitempty"`

	// CubeID 知识立方体 ID（可选）
	CubeID string `json:"cube_id,omitempty"`
}

// PrepareHandler handles POST /v1/context/prepare requests.
type PrepareHandler struct {
	// memoryReader 记忆检索接口（包装 Memora 客户端）
	memoryReader memory.Reader

	// defaultTopK 默认返回 Top-K 条记忆
	defaultTopK int

	// timeout 召回超时时间
	timeout time.Duration
}

// NewPrepareHandler creates a new PrepareHandler.
func NewPrepareHandler(memoryReader memory.Reader) *PrepareHandler {
	return &PrepareHandler{
		memoryReader: memoryReader,
		defaultTopK:  5,
		timeout:      3 * time.Second,
	}
}

// ServeHTTP implements http.Handler.
func (h *PrepareHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// 1. 解析请求
	var req PrepareRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body: "+err.Error())
		return
	}

	// 2. 参数校验
	if req.Query == "" {
		writeError(w, http.StatusBadRequest, "query is required")
		return
	}
	topK := req.TopK
	if topK <= 0 {
		topK = h.defaultTopK
	}
	if topK > 50 {
		topK = 50 // 限制最大返回数
	}

	// 3. 检查 memoryReader 是否禁用
	if h.memoryReader == nil || h.memoryReader.Disabled() {
		// fail-open：Memora 未配置或禁用时返回空列表
		writeJSON(w, PrepareResponse{
			Memories:      []Memory{},
			TotalRecalled: 0,
			Source:        "disabled",
			LatencyMs:     0,
		})
		return
	}

	// 4. 召回记忆（带超时）
	startTime := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), h.timeout)
	defer cancel()

	// 优先使用 UserID（跨会话召回），其次使用 SessionID
	searchKey := req.UserID
	if searchKey == "" {
		searchKey = req.SessionID
	}

	memories, err := h.memoryReader.Search(ctx, searchKey, req.Query, topK)
	latencyMs := time.Since(startTime).Milliseconds()

	if err != nil {
		// fail-open：召回失败返回空列表（不阻塞主请求）
		writeJSON(w, PrepareResponse{
			Memories:      []Memory{},
			TotalRecalled: 0,
			Source:        "error",
			LatencyMs:     latencyMs,
		})
		return
	}

	// 5. 转换为响应格式
	result := make([]Memory, 0, len(memories))
	for _, m := range memories {
		result = append(result, Memory{
			ID:     m.ID,
			Text:   m.Text,
			Score:  m.Score,
			Tags:   m.Tags,
			CubeID: m.CubeID,
		})
	}

	writeJSON(w, PrepareResponse{
		Memories:      result,
		TotalRecalled: len(result),
		Source:        "memora",
		LatencyMs:     latencyMs,
	})
}

// writeJSON writes a JSON response.
func writeJSON(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// writeError writes a JSON error response.
func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}
