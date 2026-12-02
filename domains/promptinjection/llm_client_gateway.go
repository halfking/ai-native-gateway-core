// Package promptinjection - LLM 客户端实现
// 用途：集成网关已有的 LLM 调用能力，供错误分析器使用
//
// ★ 2026-11-17 审计轮 P0：原实现是**返回成功的空桩**：
//
//	func (c *GatewayLLMClient) Analyze(...) (string, int, error) {
//	    // TODO: 实现实际的 LLM 调用
//	    response := ""
//	    tokensUsed := 0
//	    return response, tokensUsed, nil        // ← 无错误！
//	}
//
//	⇒ parseResponse("") ⇒ extractJSON("") ⇒ 无 "{" ⇒ 返回 "" ⇒
//	「no valid JSON found in response」⇒ 每一条队列记录都会失败 3 次
//	并被标成 failed，而日志只有一行 Info「sending analysis request」，
//	看起来像在正常工作 ⇒ **静默全失败**。
//	⇒ 现实现真实调用；未配置时**显式报错**（绝不返回空成功）。
//
// ★ 为什么指向**外部**分析端点而不是网关自己（2026-11-17 审计轮 P1，递归风险）：
//
//	原设计（docs/pi-agent-*.md）建议「回环调用网关自己的 /v1/chat/completions」。
//	但分析提示词里装的是**攻击者可控的原始载荷** ⇒ 该请求对 PI 检测器而言
//	**本身就是攻击流量** ⇒
//	  · fail-closed 打开 ⇒ 分析请求被自己的防护阻断 ⇒ 分析永远失败；
//	  · fail-open（默认）⇒ 载荷被判为注入 ⇒ 记一条误报 ⇒ **被收集进队列**
//	    ⇒ 被分析 ⇒ 再次回环 ⇒ **自放大循环**（每轮多一条队列记录 + 一次 LLM 花费）。
//	⇒ 改用本仓**既有正典**约定（cmd/gateway/main_pipeline.go:1472-1476 的
//	LLMGATEWAY_ANALYSIS_BASE_URL / LLM_GATEWAY_ANALYSIS_API_KEY +
//	validateAnalysisEndpoint），即**外部**分析端点 ⇒ 结构性地不经过
//	网关自己的请求链路 ⇒ 没有递归面。
//	⇒ 端点合法性由**接线处**（cmd/gateway）用 validateAnalysisEndpoint 校验后
//	再传进来，本包不重复实现 SSRF 闸（但仍做一次最基本的存在性检查）。
package promptinjection

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kaixuan/llm-gateway-go/secret"
)

// 分析器公共常量（原在 llm_client_impl.go；2026-11-18 死面清理随该文件迁入——
// HTTPLLMClient 是 GatewayLLMClient 的修复前旧拷贝（默认回环端点、无禁重定向/
// 空内容守卫），零调用方 ⇒ 按退役纪律删除，生产实现以本文件为准）。
const (
	defaultAnalyzerTimeout = 60 * time.Second
	maxResponseBytes       = 2 << 20 // 2MB
)

// GatewayLLMClient 使用外部分析端点的 LLM 客户端。
type GatewayLLMClient struct {
	model    string
	endpoint string // 例如：https://api.example.com/v1
	apiKey   string
	baseURL  string

	httpClient *http.Client

	// ★ 2026-12-01 分析 key 回退：主 key（env 配置）被端点拒绝（401/403）时，
	//   改用 FallbackKeyProvider 给出的备选 key 重试一次；成功后**粘性切换**
	//   （后续调用直接用备选 key，备选也被拒时回主 key 再走一遍正常回退）。
	//   动机（211 生产事故 2026-12-01）：env 的 LLM_GATEWAY_ANALYSIS_API_KEY
	//   失效（不在网关 key 库）⇒ 分析链 4 天 100% 失败 ⇒ 一行配置错误不应
	//   打死整条分析链。备选 key 来源＝接线处注入（cmd/gateway 从库里取
	//   default 租户的有效 key 并解密），本包不直接依赖 DB。
	fallbackProvider FallbackKeyProvider
	fallbackMu       sync.Mutex
	useFallback      bool // true ⇒ 当前粘性走备选 key

	// finishReasons 按**提示词**记最近一次回答的结束原因（finish_reason）。
	// ★ 为什么按提示词而不是「最近一次」：定向分析与后台 worker 可能并发共用同一个
	//   客户端 ⇒ 只存「最近一次」会把别的调用的结束原因记到这条分析头上。
	// ★★★ **必须有界（2026-11-26 12h 审计轮 D-C-3）**：★★★ 原来这里是个
	//   `sync.Map`，**只写不删**（全文件 1 处 Store、**0** 处 Delete）⇒ 键是
	//   **逐次不同**的提示词哈希（提示词含本次取证的摘要 ⇒ 每次分析都不同）
	//   ⇒ ⇒ **每条分析新增一条永不留存的记录** ⇒ ⇒ 长生命周期进程内
	//   **无上界增长**（只有进程重启才释放）⇒ ⇒ 改用**有界 FIFO**。
	finishReasons finishReasonStore // prompt 哈希 → finish_reason（有界）
}

// FallbackKeyProvider 提供备选分析 key。
//
// 契约：
//   - 返回空串 ⇒ 没有备选（接线处取不到/解不开都算没有），客户端跳过回退；
//   - 实现方应自行缓存（客户端只在主 key 被拒时调用，频次天然有界）；
//   - 实现方**不得** panic（客户端不 recover，接线处自行兜底）。
type FallbackKeyProvider interface {
	FallbackAnalysisKey() string
}

// SetFallbackKeyProvider 注入备选 key 提供者；nil ⇒ 关闭回退（默认）。
func (c *GatewayLLMClient) SetFallbackKeyProvider(p FallbackKeyProvider) {
	if c == nil {
		return
	}
	c.fallbackMu.Lock()
	defer c.fallbackMu.Unlock()
	c.fallbackProvider = p
	c.useFallback = false
}

// analyzerMaxTokens 是分析回答的输出额度。
//
//	★ 2026-11-26 实测调大（4000 → 6000）：分析模型带推理，**推理过程的 token 计入
//	  输出额度**（211 上回一个「ok」就用掉 51 个推理 token）⇒ 4000 里先扣推理、剩下
//	  的才轮到正式 JSON；本轮又让模型多输出结构化修正方案 ⇒ 211 首批 6 条新分析里
//	  2 条在额度处被截断（结构化方案那一段丢失）。
//	★ 为什么不是更大：额度越大、单次回答的生成越久，在上游不稳定时暴露窗口越大
//	  （211 上 8000 的第一条定向分析就撞上 glm-5.3-flash 上游换节点重试、300s 超时——
//	  成因是上游不稳定，但没必要再拉长生成时间）。完整回答多数不到 4000；被截断的
//	  回答有 repairTruncatedJSON 兜着（断点之前的完整成员都保留）。
//	  （211 上经网关实测 4000 / 8000 / 16000 均被接受。）
const analyzerMaxTokens = 6000

// NewGatewayLLMClient 创建网关 LLM 客户端。
//
// ★ baseURL 必须是**已经过 validateAnalysisEndpoint 校验**的外部分析端点
// （接线处负责）；本构造函数只做存在性检查。
func NewGatewayLLMClient(model, endpoint, apiKey, baseURL string) *GatewayLLMClient {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		endpoint = "/chat/completions"
	}
	return &GatewayLLMClient{
		model:    model,
		endpoint: endpoint,
		apiKey:   apiKey,
		baseURL:  baseURL,
		httpClient: &http.Client{
			Timeout: defaultAnalyzerTimeout,
			// ★ 2026-11-17 第57增量：**禁跟随重定向**。
			//
			//	validateAnalysisEndpoint 只校验**初始 URL**（禁私网/回环、强制
			//	https）；默认 http.Client 会把带 Authorization 头的请求跟着
			//	30x 转到**任意主机**（含私网）⇒ 端点校验被绕过 + API key 泄给
			//	重定向目标。fail-closed：不跟随，3xx 落到非 2xx 错误分支。
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// SetTimeout 设置超时时间。
func (c *GatewayLLMClient) SetTimeout(timeout time.Duration) {
	if timeout > 0 && c.httpClient != nil {
		c.httpClient.Timeout = timeout
	}
}

// Analyze 调用 LLM 进行分析。
//
// ★ 契约：未配置端点/未配置 key 时**必须返回错误**，
//
//	绝不能返回 ("", 0, nil)（空成功是本仓最危险的一种桩）。
//
// ★ 2026-12-01 key 回退：当前 key 被端点拒绝（401/403＝认证面失败）时，
//
//	若注入了备选 key 提供者，则换备选 key 重试一次；成功 ⇒ 粘性切到备选。
//	非 401/403（网络/超时/5xx/限流）**不触发**回退——那不是 key 的问题。
func (c *GatewayLLMClient) Analyze(ctx context.Context, prompt string) (string, int, error) {
	if c == nil {
		return "", 0, fmt.Errorf("gateway llm client: nil client")
	}
	if strings.TrimSpace(c.baseURL) == "" {
		return "", 0, fmt.Errorf("gateway llm client: analysis endpoint not configured")
	}
	if strings.TrimSpace(c.model) == "" {
		return "", 0, fmt.Errorf("gateway llm client: analysis model not configured")
	}

	// 选当前 key：粘性备选优先，否则主 key。主 key 未配置但备选可用 ⇒ 直接用备选。
	c.fallbackMu.Lock()
	sticky := c.useFallback
	provider := c.fallbackProvider
	c.fallbackMu.Unlock()

	primary := strings.TrimSpace(c.apiKey)
	var curKey string
	if sticky {
		curKey = ""
	} else {
		curKey = primary
	}
	if curKey == "" && provider != nil {
		if fb := strings.TrimSpace(provider.FallbackAnalysisKey()); fb != "" {
			curKey = fb
		}
	}
	if curKey == "" {
		return "", 0, fmt.Errorf("gateway llm client: analysis api key not configured")
	}

	content, tokens, err := c.analyzeWithKey(ctx, curKey, prompt)
	if err == nil {
		return content, tokens, nil
	}

	// 认证面失败 ⇒ 尝试回退（provider 缺席/无备选 key ⇒ 原样返回主错误）。
	if !isAuthFailure(err) || provider == nil {
		return "", 0, err
	}

	c.fallbackMu.Lock()
	provider = c.fallbackProvider
	c.fallbackMu.Unlock()
	if provider == nil {
		return "", 0, err
	}
	fb := strings.TrimSpace(provider.FallbackAnalysisKey())
	if fb == "" || fb == curKey {
		return "", 0, err
	}

	slog.Warn("pi analysis: primary key rejected by endpoint; falling back to db key",
		"status", authStatusOf(err))

	content, tokens, err2 := c.analyzeWithKey(ctx, fb, prompt)
	if err2 == nil {
		// 粘性切换：后续调用直接走备选。
		c.fallbackMu.Lock()
		c.useFallback = true
		c.fallbackMu.Unlock()
		return content, tokens, nil
	}
	// 备选也被拒 ⇒ 若此前是粘性备选态，回主 key 态（下次先试主 key，
	// 主 key 可能已被修复）；两个错误都返回给调用方与日志。
	if isAuthFailure(err2) {
		c.fallbackMu.Lock()
		c.useFallback = false
		c.fallbackMu.Unlock()
		// 可选回调：provider 若实现了拒绝登记接口，记下这条坏 key
		// （防同一条坏 key 反复回退）。
		if m, ok := provider.(interface{ MarkFallbackRejected(string) }); ok {
			m.MarkFallbackRejected(fb)
		}
		slog.Warn("pi analysis: fallback key also rejected; un-sticking to primary",
			"primary_status", authStatusOf(err), "fallback_status", authStatusOf(err2))
	}
	return "", 0, fmt.Errorf("analysis failed with primary and fallback keys: primary: %v; fallback: %v", err, err2)
}

// isAuthFailure 判定 err 是否为端点认证面失败（401/403）。
// 只匹配 analyzeWithKey 里「analysis endpoint returned status %d」的形态，
// 网络错误/解析错误/空内容都不是认证失败。
func isAuthFailure(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "analysis endpoint returned status 401") ||
		strings.Contains(s, "analysis endpoint returned status 403")
}

// authStatusOf 从错误串里取状态码用于日志（取不到 ⇒ 0）。
func authStatusOf(err error) int {
	if err == nil {
		return 0
	}
	s := err.Error()
	for _, code := range []string{"status 401", "status 403"} {
		if strings.Contains(s, code) {
			if strings.HasPrefix(code, "status 401") {
				return 401
			}
			return 403
		}
	}
	return 0
}

// analyzeWithKey 用给定 key 执行一次分析调用（Analyze 的单发核心）。
func (c *GatewayLLMClient) analyzeWithKey(ctx context.Context, key, prompt string) (string, int, error) {
	if strings.TrimSpace(key) == "" {
		return "", 0, fmt.Errorf("gateway llm client: analysis api key not configured")
	}

	reqBody := map[string]interface{}{
		"model": c.model,
		"messages": []map[string]string{
			{
				"role":    "user",
				"content": prompt,
			},
		},
		"temperature": 0.3, // 降低随机性，提高一致性
		"max_tokens":  analyzerMaxTokens,
	}

	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return "", 0, fmt.Errorf("failed to marshal request: %w", err)
	}

	url := c.baseURL + c.endpoint
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", 0, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	// ★ 内部标记：便于上游/网关日志区分「这是 PI 错误分析请求」，
	//   也便于将来给 PI 检测面加豁免通道时精确定位这一类请求。
	req.Header.Set("User-Agent", "llm-gateway-pi-analyzer/1.0")
	req.Header.Set("X-Llmgw-Pi-Analyzer", "1")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("analysis request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return "", 0, fmt.Errorf("failed to read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("analysis endpoint returned status %d: %s", resp.StatusCode, string(body))
	}

	var apiResp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}

	if err := json.Unmarshal(body, &apiResp); err != nil {
		return "", 0, fmt.Errorf("failed to parse response: %w", err)
	}

	if len(apiResp.Choices) == 0 {
		return "", 0, fmt.Errorf("no choices in response")
	}

	content := apiResp.Choices[0].Message.Content
	if strings.TrimSpace(content) == "" {
		// 空内容不是合法分析结果 ⇒ 必须报错，否则下游会把它当
		// 「解析失败」再重试 3 次，浪费 3 倍调用。
		return "", 0, fmt.Errorf("analysis endpoint returned empty content")
	}

	c.finishReasons.store(promptFinishKey(prompt), strings.ToLower(strings.TrimSpace(apiResp.Choices[0].FinishReason)))

	return content, apiResp.Usage.TotalTokens, nil
}

// dbFallbackKeyProvider 从网关自己的 key 库取备选分析 key：
// default 租户里 enabled 且未过期的最新一条（有密文才可恢复）。
//
// ★ 为什么是 default 租户：分析链是平台级设施、不属于任何业务租户；
//
//	env 约定（is_system 形态）失效时，回落到「平台自己名下」的 key。
//
// ★ 缓存：解析（查库＋解密）只在主 key 被拒后发生 ⇒ 频次天然有界；
//
//	仍加 5 分钟缓存挡「主 key 长期失效＋备选也在变」时的反复查库。
type dbFallbackKeyProvider struct {
	db        *sql.DB
	keyring   *secret.Keyring
	fernetKey []byte

	mu       sync.Mutex
	cached   string
	cachedAt time.Time
	consumed map[string]bool // 已被端点拒绝过的备选 key ⇒ 不再返回（避免死循环）
}

const dbFallbackKeyTTL = 5 * time.Minute

func (p *dbFallbackKeyProvider) FallbackAnalysisKey() string {
	if p == nil || p.db == nil {
		return ""
	}
	p.mu.Lock()
	if p.cached != "" && time.Since(p.cachedAt) < dbFallbackKeyTTL && !p.consumed[p.cached] {
		k := p.cached
		p.mu.Unlock()
		return k
	}
	p.mu.Unlock()

	// ★ 慢路径：★ 取候选时**跳过已拒的 key**（★ 护栏在慢路径也生效 ★）。
	k := p.queryKey()
	p.mu.Lock()
	defer p.mu.Unlock()
	if k == "" {
		p.cached = ""
		return ""
	}
	// ★★ 竞态自愈：★ 若这条 key 在查库期间被别的 goroutine 登记为已拒 ⇒ ★
	//   **不缓存、不交出**（★ 否则下一轮又会把它交出去 ★）。
	if p.consumed[k] {
		p.cached = ""
		return ""
	}
	p.cached = k
	p.cachedAt = time.Now()
	return k
}

// MarkFallbackRejected 由客户端在备选 key 也被拒时回调（可选——当前客户端
// 不调它，靠粘性态回切兜底；留作将来多备选轮换的挂点）。
func (p *dbFallbackKeyProvider) MarkFallbackRejected(key string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.consumed == nil {
		p.consumed = make(map[string]bool)
	}
	p.consumed[key] = true
	if p.cached == key {
		p.cached = ""
	}
}

// queryKey 取一条**可用**的备选 key（★ 已被端点拒过的跳过 ★）。
//
// ★★★ 2026-12-02 12h 审计轮 P1-1（★ 护栏落到慢路径 ★★★）：
//
//	★ 原实现 `LIMIT 1` ⇒ ★ 只能拿到**最新那一条** ⇒ ★ 若它已被拒，★
//	  **没有第二条可试** ⇒ ★ 护栏要么失效（把坏 key 再交出去）、★
//	  要么直接空转（返回 "" ⇒ 回退功能整体失效）★ ⇒ ★ **两条都是错的** ★
//
//	★ ⇒ ★ 现在取**多行候选**、★ 逐条解密、★ **跳过 consumed 集里的**、
//	  ★ 返回第一条可用的 ⇒ ★ ★★ 「换一条备选」这件事第一次真的做得到 ★★。
//
// ★ ★★ 与 cmd/gateway 侧那份实现（pi_analysis_fallback_key.go）**同款口径** ★★：
//
//	★ ★★ 两份实现此前是「照抄」关系（★ 同名机制、★ 同款缺陷 ★）⇒ ★
//	  ★ 修一处必须修另一处 ⇒ ★ 否则两条分析链的回退行为分叉 ★
//	★ ⇒ ★ 本仓的纪律：★ **同一把尺子只留一份实现、同款修正** ★。
func (p *dbFallbackKeyProvider) queryKey() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// 选取口径：default 租户、enabled、非 revoked、未过期、有密文 ⇒ 最新在前。
	// key_hash 只能验证不能还原 ⇒ 必须有 key_ciphertext 才能解出明文。
	rows, err := p.db.QueryContext(ctx, `
		SELECT key_ciphertext FROM api_keys
		WHERE tenant_id = 'default'
		  AND enabled = TRUE
		  AND COALESCE(status, 'active') <> 'revoked'
		  AND (expires_at IS NULL OR expires_at > NOW())
		  AND key_ciphertext IS NOT NULL AND key_ciphertext <> ''
		ORDER BY created_at DESC
		LIMIT 8
	`)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("pi analysis fallback key: query failed", "error", err)
		}
		return ""
	}
	defer rows.Close()

	if p.keyring == nil && len(p.fernetKey) == 0 {
		slog.Warn("pi analysis fallback key: no decryption material (keyring/fernet absent)")
		return ""
	}

	// ★ 快照 consumed 集：★ 查库在锁外（★ 不持锁做 I/O ★）⇒ ★ 这里读一次快照 ★。
	p.mu.Lock()
	consumed := make(map[string]bool, len(p.consumed))
	for k, v := range p.consumed {
		consumed[k] = v
	}
	p.mu.Unlock()

	for rows.Next() {
		var cipher string
		if err := rows.Scan(&cipher); err != nil {
			slog.Warn("pi analysis fallback key: scan failed", "error", err)
			continue
		}
		pt, _, err := secret.DecryptAny(cipher, p.keyring, p.fernetKey)
		if err != nil {
			slog.Warn("pi analysis fallback key: decrypt failed", "error", err)
			continue
		}
		k := strings.TrimSpace(string(pt))
		if k == "" {
			continue
		}
		// ★★ 护栏在慢路径生效：★ 这条被拒过 ⇒ **跳过、试下一条** ★★。
		if consumed[k] {
			continue
		}
		return k
	}
	if err := rows.Err(); err != nil {
		slog.Warn("pi analysis fallback key: rows iteration failed", "error", err)
	}
	return ""
}

// FinishReasonForCall 返回某次调用（按提示词）得到的结束原因；没有记录 ⇒ 空串。
// 它是分析端可选扩展 finishReasonForCaller 的实现。
func (c *GatewayLLMClient) FinishReasonForCall(prompt string) string {
	if c == nil {
		return ""
	}
	if v, ok := c.finishReasons.load(promptFinishKey(prompt)); ok {
		return v
	}
	return ""
}

// promptFinishKey 是提示词的哈希（提示词很长，不原样留作键）。
func promptFinishKey(prompt string) string {
	sum := sha256.Sum256([]byte(prompt))
	return hex.EncodeToString(sum[:])
}

// finishReasonStoreCap 是「提示词哈希 → finish_reason」的有界容量。
//
// ★ 取 256 的理由：★ 它要覆盖的是「**同时在飞**的定向分析 + 后台 worker 分析」
// 的去重要求（★ 按提示词存就是为了不让并发调用互相串台 ★）⇒ 容量必须**明显大于**
// 并发分析数；★ 但又必须**有上界** ⇒ ⇒ 256 条在正常并发下远远够用
// （每条 ≈ 64B 键 ＋ 值 ⇒ 上界 ≈ 几十 KB ⇒ 可忽略）。
const finishReasonStoreCap = 256

// finishReasonStore 是「提示词哈希 → finish_reason」的**有界 FIFO**。
//
// ★★ **语义保持不变**（★ 逐条对齐原 `sync.Map` 的用法 ★）：
//
//	· 同一个键重复写入 ⇒ **就地更新**、**不换位** ⇒ 「最近一次」这个语义不变 ★；
//	· 键不存在 ⇒ 追加；超过容量 ⇒ **淘汰最老的一条** ★。
//
// ★ **淘汰的代价可接受**：读出口 `FinishReasonForCall` 是分析端的
//
//	**可选扩展**（★ `finishReasonForCaller` ★）⇒ 读不到时返回空串 ⇒
//	下游只是少一个可选字段，**不是错误路径** ⇒ ⇒ 有界化不引入新的失败面 ★。
//
// ★ 并发：★ 全部读��都在**同一把锁**内 ⇒ 不存在 map 并发读写问题
//
//	（★ 原 `sync.Map` 靠自身保证；这里换成本仓惯常的「一把锁」模型 ★）。
type finishReasonStore struct {
	mu    sync.Mutex
	order []string          // 插入序（最老在前）
	vals  map[string]string // 键 → finish_reason
}

func (s *finishReasonStore) store(key, reason string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.vals == nil {
		s.vals = make(map[string]string)
	}
	if _, ok := s.vals[key]; ok {
		// ★ 同键更新 ⇒ 就地改值、不动顺序（★ 「最近一次」语义靠这个保住的 ★）。
		s.vals[key] = reason
		return
	}
	s.vals[key] = reason
	s.order = append(s.order, key)
	for len(s.order) > finishReasonStoreCap {
		oldest := s.order[0]
		s.order = s.order[1:]
		delete(s.vals, oldest)
	}
}

func (s *finishReasonStore) load(key string) (string, bool) {
	if s == nil {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.vals[key]
	return v, ok
}
