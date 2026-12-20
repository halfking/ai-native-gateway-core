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
	apiKey, source := auth.ExtractClientKey(r)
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
	
	// 修改请求路径：/api/v1/infrastructure/* → /api/mcp/infrastructure/*
	r.URL.Path = "/api/mcp" + r.URL.Path[len("/api/v1"):]
	r.RequestURI = ""

	h.reverseProxy.ServeHTTP(w, r)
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
