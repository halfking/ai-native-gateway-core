package admin

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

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
var mockMyPlugins = []MyPlugin{
	{
		PluginID:    "mcp-redis-cache",
		PurchasedAt: time.Now().AddDate(0, -2, 0),
		InstalledAt: timePtr(time.Now().AddDate(0, -2, 0)),
		Status:      "active",
	},
}

func timePtr(t time.Time) *time.Time {
	return &t
}

// HandleListMarketplacePlugins handles GET /api/v1/marketplace/plugins
func HandleListMarketplacePlugins(w http.ResponseWriter, r *http.Request) {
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

// HandlePurchasePlugin handles POST /api/v1/marketplace/purchase
func HandlePurchasePlugin(w http.ResponseWriter, r *http.Request) {
	var req PurchaseRequest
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
	for _, mp := range mockMyPlugins {
		if mp.PluginID == req.PluginID {
			respPkg.WriteJSON(w, http.StatusConflict, map[string]interface{}{
				"success": false,
				"error":   "Plugin already purchased",
			})
			return
		}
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

	mockMyPlugins = append(mockMyPlugins, newPurchase)

	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
		"data":    newPurchase,
		"message": "Plugin purchased successfully",
	})
}

// HandleInstallPlugin handles POST /api/v1/marketplace/install
func HandleInstallPlugin(w http.ResponseWriter, r *http.Request) {
	var req InstallRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "Invalid request: "+err.Error(), err)
		return
	}

	if req.PluginID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "plugin_id is required", nil)
		return
	}

	// Find purchased plugin
	var myPlugin *MyPlugin
	for i := range mockMyPlugins {
		if mockMyPlugins[i].PluginID == req.PluginID {
			myPlugin = &mockMyPlugins[i]
			break
		}
	}

	if myPlugin == nil {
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
	myPlugin.InstalledAt = &now
	myPlugin.Status = "installed"

	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
		"data":    myPlugin,
		"message": "Plugin installed successfully",
	})
}

// HandleListMyPlugins handles GET /api/v1/marketplace/my-plugins
func HandleListMyPlugins(w http.ResponseWriter, r *http.Request) {
	// Enrich my plugins with marketplace data
	type EnrichedMyPlugin struct {
		MyPlugin
		Plugin *MarketplacePlugin `json:"plugin"`
	}

	var enriched []EnrichedMyPlugin
	for _, mp := range mockMyPlugins {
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
