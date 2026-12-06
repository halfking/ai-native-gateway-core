package streaming

// Claude Code CLI 账户验证端点（/v1/account、/v1/users/me）。
//
// Claude Code CLI 在启动时会探测这两个端点来验证 API key 与识别身份；缺路由
// 时 mux 回答纯文本 404，CLI 据此判定「账户不可用 / 模型不存在」，即便
// /v1/models 与 /v1/messages 都工作正常（2026-12-07 handoff 事故线，同
// 2026-09-21 count_tokens 那次「缺路由 ⇒ 严格客户端会话级失败」的形态）。
//
// 响应形状是 Anthropic 账户对象的最小子集（id / type / email）：CLI 只读这三
// 个字段做存在性验证，多给的字段没有消费者，少给的字段会让 CLI 的 unmarshal
// 失败——形状以此为准。
//
// 鉴权委托链与 /v1/models 同构（Rule 20 §2）：middleware/auth_mw.go 对 sk-*
// 故意放行，校验责任落在 handler 自己身上。只做认证，不做限流、预算与状态门
// ——理由同 ModelsHandler.authenticate 的注释：纯读端点，客户端拿它做启动期
// 探活，套上数据面判定会在限流尖峰期把「账户还有没有效」也一并挡掉。
//
// ★ 数据面：两个端点不走 DB。它们回答的是「这把 key 是否有效」，这个问题
// keyVerifier.Verify 已经回答；账户的邮箱等档案字段网关侧并不持有（网关是
// key 中转，不是账户系统）⇒ 返回占位身份，CLI 不会把 email 用于任何路由决策。

import (
	"net/http"

	"github.com/kaixuan/llm-gateway-go/domains/authentication" //nolint:depguard // same handler authentication surface
)

// accountUserID / accountUserType / accountUserEmail 组成 Anthropic 账户对象
// 的最小形状。id 必须稳定而不是每次随机：部分客户端把它当作会话内缓存键，
// 值一变就触发无谓的重新初始化。
const (
	accountUserID    = "user_mock_id"
	accountUserType  = "user"
	accountUserEmail = "user@gateway.local"
)

// AccountHandler serves GET /v1/account.
type AccountHandler struct {
	keyVerifier requestKeyVerifier
}

// NewAccountHandler constructs the handler; auth is wired later via SetAuth.
func NewAccountHandler() *AccountHandler {
	return &AccountHandler{}
}

// SetAuth wires the data-plane key verifier, same contract as ModelsHandler.
func (h *AccountHandler) SetAuth(kv *authentication.KeyVerifier) {
	if h == nil || kv == nil {
		return
	}
	h.keyVerifier = kv
}

// UsersMeHandler serves GET /v1/users/me.
type UsersMeHandler struct {
	keyVerifier requestKeyVerifier
}

// NewUsersMeHandler constructs the handler; auth is wired later via SetAuth.
func NewUsersMeHandler() *UsersMeHandler {
	return &UsersMeHandler{}
}

// SetAuth wires the data-plane key verifier, same contract as ModelsHandler.
func (h *UsersMeHandler) SetAuth(kv *authentication.KeyVerifier) {
	if h == nil || kv == nil {
		return
	}
	h.keyVerifier = kv
}

// serveAccountAnswer 是两个端点共用的请求体：先鉴权（判据与
// ModelsHandler.authenticate 逐条同构：校验器缺失＝lite/本地模式放行；
// 缺凭据 401 missing_key；校验失败 401 invalid_key + WWW-Authenticate），
// 再限 GET/HEAD，最后写出占位账户对象。
func serveAccountAnswer(h interface{ authVerifier() requestKeyVerifier }, w http.ResponseWriter, r *http.Request) {
	kv := h.authVerifier()
	if kv != nil && kv.Enabled() {
		rawKey := extractBearerToken(r)
		if rawKey == "" {
			writeAccountAuthError(w, "Missing API key", "missing_key")
			return
		}
		if _, err := kv.Verify(r.Context(), rawKey); err != nil {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeAccountAuthError(w, "Invalid or expired API key", "invalid_key")
			return
		}
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", http.MethodGet+", "+http.MethodHead)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{
			"error": map[string]string{
				"message": "Method not allowed",
				"type":    "invalid_request_error",
				"code":    "method_not_allowed",
			},
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":    accountUserID,
		"type":  accountUserType,
		"email": accountUserEmail,
	})
}

func (h *AccountHandler) authVerifier() requestKeyVerifier { return h.keyVerifier }
func (h *UsersMeHandler) authVerifier() requestKeyVerifier { return h.keyVerifier }

// writeAccountAuthError 与 writeModelsAuthError 同形状（OpenAI error 包裹），
// 避免客户端因为换了错误结构而走不同分支。
func writeAccountAuthError(w http.ResponseWriter, message, code string) {
	writeJSON(w, http.StatusUnauthorized, map[string]any{
		"error": map[string]string{
			"message": message,
			"type":    "authentication_error",
			"code":    code,
		},
	})
}

func (h *AccountHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	serveAccountAnswer(h, w, r)
}

func (h *UsersMeHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	serveAccountAnswer(h, w, r)
}
