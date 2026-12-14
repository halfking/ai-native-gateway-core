package admin

import (
	"encoding/json"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

// ★★★ marketplaceMockEnabled —— 插件市场 **mock API** 的挂载开关 ★★★
//
// ★ 2026-12-14 12h 审计轮补（P0）★★
// ★ 【问题】本文件的 5 个 handler 返回的是**硬编码 mock 数据**（★ mockMarketplacePlugins
// ★   ＝ 3 条写死的插件；mockMyPlugins ＝ 1 条写死的「已购买」记录 ★）⇒ ★ 全文件
// ★   **0 次** DB 访问（★ grep sql./pgx/QueryRow/Exec ＝ 0 ★）⇒ ★ 数据不落库、
// ★   进程重启即丢；而 cmd/gateway/main.go **无条件注册**这 5 条路由
// ★   （★ 无 build tag、无 dev 判定、无 feature flag ★）⇒ ⇒ ★ **生产上把
// ★   「写死的假插件」当真实插件事实发出去** ★ ★。
// ★ 【为什么缺省关而不是直接删】★ 整条链的去留属**属主拍板项**
// ★   （★ 见 docs/12小时内修订审计-2026-12-12-0745.md §五 O1 ★）⇒ ★ 本轮
// ★   **不代删** ⇒ ★ 但「缺省开着、拿假数据当真的」这个**事实**必须先止住 ★。
// ★ 【口径】★ **缺省关** ⇒ 生产上这 5 个端点返回 503 + 明确 code ⇒
// ★   既不泄露假插件、也不把「路径写错」和「功能未启用」混为一谈。
// ★ 【打开方式】★ `LLM_GATEWAY_MARKETPLACE_ENABLED=1`（★ 仅演示环境用 ★）。
func marketplaceMockEnabled() bool {
	return os.Getenv("LLM_GATEWAY_MARKETPLACE_ENABLED") == "1"
}

// marketplaceDisabledResponse 是「mock 市场未启用」的统一应答。
func marketplaceDisabledResponse(w http.ResponseWriter) {
	respPkg.WriteJSONErrorWithCode(w, http.StatusServiceUnavailable,
		"marketplace_not_enabled",
		"plugin marketplace is not enabled (mock implementation; set LLM_GATEWAY_MARKETPLACE_ENABLED=1 to enable)", nil)
}

// MarketplacePlugin represents a plugin available in the marketplace
type MarketplacePlugin struct {
	ID            string        `json:"id"`
	Name          string        `json:"name"`
	DisplayName   string        `json:"display_name"`
	Description   string        `json:"description"`
	Version       string        `json:"version"`
	Author        string        `json:"author"`
	AuthorAvatar  string        `json:"author_avatar"`
	Category      string        `json:"category"`
	Tags          []string      `json:"tags"`
	IconURL       string        `json:"icon_url"`
	Screenshots   []string      `json:"screenshots"`
	DownloadURL   string        `json:"download_url"`
	Homepage      string        `json:"homepage"`
	Repository    string        `json:"repository"`
	Pricing       Pricing       `json:"pricing"`
	Stats         Stats         `json:"stats"`
	Compatibility Compatibility `json:"compatibility"`
	CreatedAt     time.Time     `json:"created_at"`
	UpdatedAt     time.Time     `json:"updated_at"`
	Featured      bool          `json:"featured"`
}

// Pricing represents plugin pricing information
type Pricing struct {
	Type     string  `json:"type"` // free, one_time, subscription, usage_based
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
	Period   string  `json:"period,omitempty"` // month, year (for subscription)
}

// Stats represents plugin statistics
type Stats struct {
	Downloads   int     `json:"downloads"`
	ActiveUsers int     `json:"active_users"`
	Rating      float64 `json:"rating"`
	ReviewCount int     `json:"review_count"`
}

// Compatibility represents plugin compatibility requirements
type Compatibility struct {
	MinVersion      string   `json:"min_version"`
	MaxVersion      string   `json:"max_version,omitempty"`
	RequiredPlugins []string `json:"required_plugins,omitempty"`
}

// MyPlugin represents a purchased/installed plugin
type MyPlugin struct {
	PluginID    string     `json:"plugin_id"`
	PurchasedAt time.Time  `json:"purchased_at"`
	InstalledAt *time.Time `json:"installed_at,omitempty"`
	LicenseKey  string     `json:"license_key,omitempty"`
	Status      string     `json:"status"` // purchased, installed, active
}

// PurchaseRequest represents a plugin purchase request
type PurchaseRequest struct {
	PluginID string `json:"plugin_id"`
}

// InstallRequest represents a plugin installation request
type InstallRequest struct {
	PluginID   string `json:"plugin_id"`
	LicenseKey string `json:"license_key,omitempty"`
}

// Mock data for marketplace plugins (TODO: replace with database)
var mockMarketplacePlugins = []MarketplacePlugin{
	{
		ID:           "mcp-redis-cache",
		Name:         "redis-cache",
		DisplayName:  "Redis Cache Plugin",
		Description:  "High-performance caching using Redis",
		Version:      "1.2.0",
		Author:       "LLM Gateway Team",
		AuthorAvatar: "https://avatars.githubusercontent.com/u/123456",
		Category:     "cache",
		Tags:         []string{"cache", "redis", "performance"},
		IconURL:      "https://example.com/icons/redis.png",
		Screenshots:  []string{"https://example.com/screenshots/redis1.png"},
		DownloadURL:  "https://example.com/downloads/redis-cache-1.2.0.zip",
		Homepage:     "https://example.com/plugins/redis-cache",
		Repository:   "https://github.com/llm-gateway/redis-cache",
		Pricing: Pricing{
			Type:     "free",
			Amount:   0,
			Currency: "USD",
		},
		Stats: Stats{
			Downloads:   5420,
			ActiveUsers: 1230,
			Rating:      4.8,
			ReviewCount: 156,
		},
		Compatibility: Compatibility{
			MinVersion: "2.0.0",
		},
		CreatedAt: time.Now().AddDate(0, -6, 0),
		UpdatedAt: time.Now().AddDate(0, 0, -7),
		Featured:  true,
	},
	{
		ID:           "mcp-auth-sso",
		Name:         "auth-sso",
		DisplayName:  "SSO Authentication",
		Description:  "Single Sign-On integration for enterprise",
		Version:      "2.1.0",
		Author:       "Enterprise Team",
		AuthorAvatar: "https://avatars.githubusercontent.com/u/234567",
		Category:     "auth",
		Tags:         []string{"auth", "sso", "enterprise"},
		IconURL:      "https://example.com/icons/sso.png",
		Screenshots:  []string{"https://example.com/screenshots/sso1.png"},
		DownloadURL:  "https://example.com/downloads/auth-sso-2.1.0.zip",
		Homepage:     "https://example.com/plugins/auth-sso",
		Repository:   "https://github.com/llm-gateway/auth-sso",
		Pricing: Pricing{
			Type:     "subscription",
			Amount:   99.00,
			Currency: "USD",
			Period:   "month",
		},
		Stats: Stats{
			Downloads:   2340,
			ActiveUsers: 450,
			Rating:      4.9,
			ReviewCount: 89,
		},
		Compatibility: Compatibility{
			MinVersion: "2.0.0",
		},
		CreatedAt: time.Now().AddDate(0, -4, 0),
		UpdatedAt: time.Now().AddDate(0, 0, -3),
		Featured:  true,
	},
	{
		ID:           "mcp-analytics",
		Name:         "analytics",
		DisplayName:  "Advanced Analytics",
		Description:  "Real-time analytics and reporting",
		Version:      "1.5.0",
		Author:       "Analytics Inc",
		AuthorAvatar: "https://avatars.githubusercontent.com/u/345678",
		Category:     "analytics",
		Tags:         []string{"analytics", "reporting", "metrics"},
		IconURL:      "https://example.com/icons/analytics.png",
		Screenshots:  []string{"https://example.com/screenshots/analytics1.png"},
		DownloadURL:  "https://example.com/downloads/analytics-1.5.0.zip",
		Homepage:     "https://example.com/plugins/analytics",
		Repository:   "https://github.com/llm-gateway/analytics",
		Pricing: Pricing{
			Type:     "one_time",
			Amount:   299.00,
			Currency: "USD",
		},
		Stats: Stats{
			Downloads:   3210,
			ActiveUsers: 890,
			Rating:      4.7,
			ReviewCount: 124,
		},
		Compatibility: Compatibility{
			MinVersion: "2.0.0",
		},
		CreatedAt: time.Now().AddDate(0, -8, 0),
		UpdatedAt: time.Now().AddDate(0, 0, -14),
		Featured:  false,
	},
}

// Mock data for user's purchased/installed plugins
//
// ★ 2026-12-13 12h 审计轮（★ F1 · P0 ★）：本切片此前**无锁**，
// 而 purchase／install 两个 handler 都会**写**它（append 与原地改字段）
// ⇒ 两个管理员并发购买时：① `go test -race` 实测报 DATA RACE
// （写点 marketplace.go:322「mockMyPlugins = append(…)」vs 读点 :300）
// ② 即便没有 race，append 也不是原子的 ⇒ **丢更新**（两次购买只留一条）。
// ⇒ 处置：**锁下沉到数据的家**（★ 锁住「读-改-写」全序列 ★），
// ★ 读写两侧一律走本文件内的 accessor ⇒ 不留裸访问点。
var (
	// mockMyPluginsMu 保护 mockMyPlugins 的读-改-写全序列。
	mockMyPluginsMu sync.Mutex

	mockMyPlugins = []MyPlugin{
		{
			PluginID:    "mcp-redis-cache",
			PurchasedAt: time.Now().AddDate(0, -2, 0),
			InstalledAt: timePtr(time.Now().AddDate(0, -2, 0)),
			Status:      "active",
		},
	}
)

// mockMyPluginsSnapshot 返回 mockMyPlugins 的**副本**（★ 拷锁内 ★）。
//
// ★ 返回副本而不是切片本身 ⇒ 调用方拿到的切片与包内状态**不再别名**
// ⇒ 读侧也不必持锁 ⇒ ★ 读侧拿到的始终是一个一致的快照 ★。
func mockMyPluginsSnapshot() []MyPlugin {
	mockMyPluginsMu.Lock()
	defer mockMyPluginsMu.Unlock()
	out := make([]MyPlugin, len(mockMyPlugins))
	copy(out, mockMyPlugins)
	return out
}

// mockMyPluginsHasPurchased 报告该 plugin_id 是否已购买（★ 拷锁内 ★）。
func mockMyPluginsHasPurchased(pluginID string) bool {
	mockMyPluginsMu.Lock()
	defer mockMyPluginsMu.Unlock()
	for _, mp := range mockMyPlugins {
		if mp.PluginID == pluginID {
			return true
		}
	}
	return false
}

// mockMyPluginsAppend 在**锁内**追加一条购买记录（★ 读-改-写全序列 ★）。
//
// ★ 返回 false ⇒ 该 plugin_id 已被购买（★ 检查与追加在同一临界区 ★
// ⇒ ★ 两个并发购买不会都成功 ⇒ 不会重复入库 ★）。
func mockMyPluginsAppend(p MyPlugin) bool {
	mockMyPluginsMu.Lock()
	defer mockMyPluginsMu.Unlock()
	for _, mp := range mockMyPlugins {
		if mp.PluginID == p.PluginID {
			return false
		}
	}
	mockMyPlugins = append(mockMyPlugins, p)
	return true
}

// mockMyPluginsMutate 对某条已购记录做原地修改（★ 锁内 ★）。
//
// ★ 不存在 ⇒ 返回 false（★ 调用方据此报「未购买」★）。
func mockMyPluginsMutate(pluginID string, fn func(*MyPlugin)) bool {
	mockMyPluginsMu.Lock()
	defer mockMyPluginsMu.Unlock()
	for i := range mockMyPlugins {
		if mockMyPlugins[i].PluginID == pluginID {
			fn(&mockMyPlugins[i])
			return true
		}
	}
	return false
}

// mockMyPluginsGet 取某条已购记录的**副本**（★ 拷锁内 ★）。
func mockMyPluginsGet(pluginID string) (MyPlugin, bool) {
	mockMyPluginsMu.Lock()
	defer mockMyPluginsMu.Unlock()
	for _, mp := range mockMyPlugins {
		if mp.PluginID == pluginID {
			return mp, true
		}
	}
	return MyPlugin{}, false
}

func timePtr(t time.Time) *time.Time {
	return &t
}

// HandleListMarketplacePlugins handles GET /api/v1/marketplace/plugins
func HandleListMarketplacePlugins(w http.ResponseWriter, r *http.Request) {
	// ★ mock 市场缺省关（2026-12-14 12h 审计轮补）：见 marketplaceMockEnabled 的说明
	if !marketplaceMockEnabled() {
		marketplaceDisabledResponse(w)
		return
	}

	query := strings.ToLower(r.URL.Query().Get("q"))
	category := r.URL.Query().Get("category")
	sortBy := r.URL.Query().Get("sort")
	if sortBy == "" {
		sortBy = "downloads"
	}

	// Filter plugins
	var filtered []MarketplacePlugin
	for _, p := range mockMarketplacePlugins {
		// Search filter
		if query != "" {
			match := strings.Contains(strings.ToLower(p.DisplayName), query) ||
				strings.Contains(strings.ToLower(p.Description), query) ||
				containsTag(p.Tags, query)
			if !match {
				continue
			}
		}

		// Category filter
		if category != "" && p.Category != category {
			continue
		}

		filtered = append(filtered, p)
	}

	// Sort plugins
	sort.Slice(filtered, func(i, j int) bool {
		switch sortBy {
		case "rating":
			return filtered[i].Stats.Rating > filtered[j].Stats.Rating
		case "created_at":
			return filtered[i].CreatedAt.After(filtered[j].CreatedAt)
		case "updated_at":
			return filtered[i].UpdatedAt.After(filtered[j].UpdatedAt)
		default: // downloads
			return filtered[i].Stats.Downloads > filtered[j].Stats.Downloads
		}
	})

	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
		"data":    filtered,
		"total":   len(filtered),
	})
}

// HandleGetMarketplacePlugin handles GET /api/v1/marketplace/plugins/:id
func HandleGetMarketplacePlugin(w http.ResponseWriter, r *http.Request) {
	// ★ mock 市场缺省关（2026-12-14 12h 审计轮补）：见 marketplaceMockEnabled 的说明
	if !marketplaceMockEnabled() {
		marketplaceDisabledResponse(w)
		return
	}

	pluginID := r.PathValue("id")

	for _, p := range mockMarketplacePlugins {
		if p.ID == pluginID {
			respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
				"success": true,
				"data":    p,
			})
			return
		}
	}

	respPkg.WriteJSON(w, http.StatusNotFound, map[string]interface{}{
		"success": false,
		"error":   "Plugin not found",
	})
}

// maxMarketplaceRequestBodyBytes 是 marketplace 端点请求体的上限。
//
// ★ 2026-12-13 12h 审计轮（F9 · P2）★★：purchase／install 两个 handler 此前
// `json.NewDecoder(r.Body).Decode(…)` **无上限** ⇒ 一个超大 body 就能把网关
// 进程的内存吃满（★ 请求数据转换面 ★）。
// ⇒ 处置：按仓内既有约定（admin/handler.go 的 maxAdminBodySize 等）加 MaxBytesReader。
const maxMarketplaceRequestBodyBytes = 1 << 20 // 1 MiB

// HandlePurchasePlugin handles POST /api/v1/marketplace/purchase
func HandlePurchasePlugin(w http.ResponseWriter, r *http.Request) {
	// ★ mock 市场缺省关（2026-12-14 12h 审计轮补）：见 marketplaceMockEnabled 的说明
	if !marketplaceMockEnabled() {
		marketplaceDisabledResponse(w)
		return
	}

	var req PurchaseRequest
	r.Body = http.MaxBytesReader(w, r.Body, maxMarketplaceRequestBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "Invalid request: "+err.Error(), err)
		return
	}

	if req.PluginID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "plugin_id is required", nil)
		return
	}

	// Check if plugin exists
	var plugin *MarketplacePlugin
	for i := range mockMarketplacePlugins {
		if mockMarketplacePlugins[i].ID == req.PluginID {
			plugin = &mockMarketplacePlugins[i]
			break
		}
	}

	if plugin == nil {
		respPkg.WriteJSON(w, http.StatusNotFound, map[string]interface{}{
			"success": false,
			"error":   "Plugin not found",
		})
		return
	}

	// Check if already purchased
	if mockMyPluginsHasPurchased(req.PluginID) {
		respPkg.WriteJSON(w, http.StatusConflict, map[string]interface{}{
			"success": false,
			"error":   "Plugin already purchased",
		})
		return
	}

	// Mock purchase (TODO: integrate with payment system)
	newPurchase := MyPlugin{
		PluginID:    req.PluginID,
		PurchasedAt: time.Now(),
		Status:      "purchased",
	}

	// Generate license key for paid plugins
	if plugin.Pricing.Type != "free" {
		newPurchase.LicenseKey = generateMockLicenseKey()
	}

	// ★ 检查与追加在【同一临界区】⇒ 两个并发购买不会都成功（★ 不重复入库 ★）。
	if !mockMyPluginsAppend(newPurchase) {
		respPkg.WriteJSON(w, http.StatusConflict, map[string]interface{}{
			"success": false,
			"error":   "Plugin already purchased",
		})
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
		"data":    newPurchase,
		"message": "Plugin purchased successfully",
	})
}

// HandleInstallPlugin handles POST /api/v1/marketplace/install
func HandleInstallPlugin(w http.ResponseWriter, r *http.Request) {
	// ★ mock 市场缺省关（2026-12-14 12h 审计轮补）：见 marketplaceMockEnabled 的说明
	if !marketplaceMockEnabled() {
		marketplaceDisabledResponse(w)
		return
	}

	var req InstallRequest
	r.Body = http.MaxBytesReader(w, r.Body, maxMarketplaceRequestBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "Invalid request: "+err.Error(), err)
		return
	}

	if req.PluginID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "plugin_id is required", nil)
		return
	}

	// Find purchased plugin
	myPlugin, ok := mockMyPluginsGet(req.PluginID)
	if !ok {
		respPkg.WriteJSON(w, http.StatusForbidden, map[string]interface{}{
			"success": false,
			"error":   "Plugin not purchased. Please purchase before installing.",
		})
		return
	}

	// Verify license key for paid plugins
	if myPlugin.LicenseKey != "" && req.LicenseKey != myPlugin.LicenseKey {
		respPkg.WriteJSON(w, http.StatusForbidden, map[string]interface{}{
			"success": false,
			"error":   "Invalid license key",
		})
		return
	}

	// Mock installation (TODO: integrate with plugin-runtime)
	now := time.Now()
	// ★ 原地改字段在锁内完成（★ 读-改-写全序列 ★）⇒ 不会与并发 purchase 交错。
	mockMyPluginsMutate(req.PluginID, func(p *MyPlugin) {
		p.InstalledAt = &now
		p.Status = "installed"
	})
	// 回读最新状态（★ 副本 ★）⇒ 响应体与最终状态一致。
	myPlugin, _ = mockMyPluginsGet(req.PluginID)

	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
		"data":    myPlugin,
		"message": "Plugin installed successfully",
	})
}

// HandleListMyPlugins handles GET /api/v1/marketplace/my-plugins
func HandleListMyPlugins(w http.ResponseWriter, r *http.Request) {
	// ★ mock 市场缺省关（2026-12-14 12h 审计轮补）：见 marketplaceMockEnabled 的说明
	if !marketplaceMockEnabled() {
		marketplaceDisabledResponse(w)
		return
	}

	// Enrich my plugins with marketplace data
	type EnrichedMyPlugin struct {
		MyPlugin
		Plugin *MarketplacePlugin `json:"plugin"`
	}

	var enriched []EnrichedMyPlugin
	// ★ 读侧取【快照副本】⇒ 不与并发 purchase/install 交错（★ 无别名 ★）。
	for _, mp := range mockMyPluginsSnapshot() {
		e := EnrichedMyPlugin{
			MyPlugin: mp,
		}

		// Find corresponding marketplace plugin
		for i := range mockMarketplacePlugins {
			if mockMarketplacePlugins[i].ID == mp.PluginID {
				e.Plugin = &mockMarketplacePlugins[i]
				break
			}
		}

		enriched = append(enriched, e)
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
		"data":    enriched,
		"total":   len(enriched),
	})
}

// Helper functions

func containsTag(tags []string, query string) bool {
	for _, tag := range tags {
		if strings.Contains(strings.ToLower(tag), query) {
			return true
		}
	}
	return false
}

func generateMockLicenseKey() string {
	// Mock license key generation
	return "LK-XXXX-XXXX-XXXX-XXXX"
}
