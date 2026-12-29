package infraproxy

// handler.go — 基础设施查询HTTP handler
//
// 功能：
//   1. 验证gateway API Key
//   2. 生成或从缓存获取memora JWT
//   3. 代理请求到memora MCP API
//
// 路由：
//   POST /api/v1/infrastructure/query          — 语义搜索
//   GET  /api/v1/infrastructure/server         — 服务器查询
//   GET  /api/v1/infrastructure/service        — 服务查询
//   GET  /api/v1/infrastructure/database       — 数据库查询

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/auth"
)

// Handler 基础设施查询代理handler
type Handler struct {
	memoraURL    *url.URL
	tokenCache   *TokenCache
	reverseProxy *httputil.ReverseProxy
}

// NewHandler 创建基础设施代理handler
//
// 参数：
//   - memoraURLStr: memora服务地址，如 "http://192.168.31.211:12113"
//   - tokenCache: token缓存实例
func NewHandler(memoraURLStr string, tokenCache *TokenCache) (*Handler, error) {
	memoraURL, err := url.Parse(memoraURLStr)
	if err != nil {
		return nil, fmt.Errorf("parse memora URL: %w", err)
	}

	// 创建反向代理
	proxy := httputil.NewSingleHostReverseProxy(memoraURL)

	// 自定义Director，注入JWT token
	originalDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		originalDirector(req)
		req.Host = memoraURL.Host
		// JWT token在ServeHTTP中注入
	}

	// 设置超时
	proxy.Transport = &http.Transport{
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}

	return &Handler{
		memoraURL:    memoraURL,
		tokenCache:   tokenCache,
		reverseProxy: proxy,
	}, nil
}

// ServeHTTP 处理基础设施查询请求
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// 1. 提取API Key (复用existing auth middleware)
	apiKey, _ := auth.ExtractClientKey(r)
	if apiKey == "" {
		http.Error(w, "missing API key", http.StatusUnauthorized)
		return
	}

	// 2. 确定需要的scopes
	scopes := ScopesForAPIKey(apiKey)

	// 3. 获取或签发JWT token
	token, err := h.tokenCache.GetOrMint(ctx, apiKey, scopes)
	if err != nil {
		http.Error(w, "auth failed", http.StatusUnauthorized)
		return
	}

	// 4. 注入JWT并代理到memora
	r.Header.Set("Authorization", "Bearer "+token)

	// 5. 路径映射：gateway 的 /api/v1/infrastructure/* → memora 的 /api/mcp/infrastructure/*
	//
	// ★ 为什么需要显式映射而不是简单前缀替换 ★：
	//
	// gateway 侧用「单数 + query 参数」命名（/server?identifier=211），
	// 而 memora 的 MCP 路由用「复数 + 路径参数」命名（/servers/:identifier）。
	// 简单的前缀替换会产出 /api/mcp/infrastructure/server —— 那是**不存在的路径**
	// ⇒ memora 直接 404 ⇒ 功能看起来"通了"（token 签发成功）但永远拿不到数据。
	//
	// 所以这里按 (method, gateway 路径) 显式映射到 memora 的真实路径，
	// 并把 query 参数搬进路径参数。映射表是**单一事实源**：新增/改名时
	// 只改这一处，且路由缺失会在本地被下面的测试钉住。
	targetPath, ok := mapToMemoraPath(r)
	if !ok {
		http.Error(w, "unsupported infrastructure route", http.StatusNotFound)
		return
	}
	r.URL.Path = targetPath
	r.RequestURI = ""

	h.reverseProxy.ServeHTTP(w, r)
}

// mapToMemoraPath 把 gateway 的 infrastructure 路由映射到 memora 的 MCP 路径。
//
// 返回值 ok=false 表示该 (method, path) 没有对应目标 ⇒ 调用方应 404 而不是
// 把请求原样透过去（原样透传会打到 memora 上一个语义相近但参数形态不同的路径，
// 产生更难排查的 404）。
func mapToMemoraPath(r *http.Request) (string, bool) {
	const (
		gwPrefix  = "/api/v1/infrastructure"
		memPrefix = "/api/mcp/infrastructure"
	)

	path := r.URL.Path
	if len(path) < len(gwPrefix) || path[:len(gwPrefix)] != gwPrefix {
		return "", false
	}
	suffix := path[len(gwPrefix):] // e.g. "/server" or "/query"

	switch {
	case r.Method == http.MethodPost && suffix == "/query":
		return memPrefix + "/query", true

	case r.Method == http.MethodGet && suffix == "/server":
		// memora: GET /servers/:identifier
		id := r.URL.Query().Get("identifier")
		if id == "" {
			return "", false
		}
		return memPrefix + "/servers/" + url.PathEscape(id), true

	case r.Method == http.MethodGet && suffix == "/service":
		// memora: GET /services/:name
		name := r.URL.Query().Get("name")
		if name == "" {
			return "", false
		}
		return memPrefix + "/services/" + url.PathEscape(name), true

	case r.Method == http.MethodGet && suffix == "/database":
		// memora: GET /databases?server=…&type=…
		// 查询参数形态一致 ⇒ 原样保留 query string。
		if r.URL.Query().Get("server") == "" {
			return "", false
		}
		return memPrefix + "/databases", true

	case r.Method == http.MethodGet && suffix == "/health":
		// memora: GET /infrastructure/health
		return memPrefix + "/health", true
	}

	return "", false
}

// ProxyQuery 代理语义搜索请求
func (h *Handler) ProxyQuery(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	h.ServeHTTP(w, r)
}

// ProxyServer 代理服务器查询请求
func (h *Handler) ProxyServer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	h.ServeHTTP(w, r)
}

// ProxyService 代理服务查询请求
func (h *Handler) ProxyService(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	h.ServeHTTP(w, r)
}

// ProxyDatabase 代理数据库查询请求
func (h *Handler) ProxyDatabase(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	h.ServeHTTP(w, r)
}

// HealthCheck 健康检查端点
func (h *Handler) HealthCheck(w http.ResponseWriter, r *http.Request) {
	// 检查memora连接
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	req, _ := http.NewRequestWithContext(ctx, "GET", h.memoraURL.String()+"/healthz", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		http.Error(w, "memora unreachable", http.StatusServiceUnavailable)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		http.Error(w, "memora unhealthy", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	io.WriteString(w, `{"status":"ok","memora":"reachable"}`)
}
