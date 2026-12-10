package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestAuthRoutes_PublicPathsAccessible verifies that public paths in the whitelist
// are accessible without authentication
func TestAuthRoutes_PublicPathsAccessible(t *testing.T) {
	apiKey := "test-api-key"
	mw := NewAuthMiddleware(apiKey)
	
	publicPaths := []string{
		"/healthz",
		"/healthz/full",
		"/readyz",
		"/version",
		"/metrics",
		"/",
		"/index.html",
		"/favicon.png",
		"/logo-icon.png",
		"/theme-init.js",
		"/user-agreement.html",
	}
	
	handler := mw.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK"))
	}))
	
	for _, path := range publicPaths {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			w := httptest.NewRecorder()
			
			handler.ServeHTTP(w, req)
			
			if w.Code != http.StatusOK {
				t.Errorf("Public path %s should be accessible without auth, got status %d", path, w.Code)
			}
		})
	}
}

// TestAuthRoutes_ProtectedPathsRequireAuth verifies that non-whitelisted paths
// require authentication
func TestAuthRoutes_ProtectedPathsRequireAuth(t *testing.T) {
	apiKey := "test-api-key"
	mw := NewAuthMiddleware(apiKey)
	
	protectedPaths := []string{
		"/v1/chat/completions",
		"/v1/messages",
		"/v1/models",
		"/some/random/path",
		"/data/sensitive.json",
	}
	
	handler := mw.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK"))
	}))
	
	for _, path := range protectedPaths {
		t.Run(path+"_without_auth", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, nil)
			w := httptest.NewRecorder()
			
			handler.ServeHTTP(w, req)
			
			if w.Code == http.StatusOK {
				t.Errorf("Protected path %s should require auth but was accessible", path)
			}
		})
		
		t.Run(path+"_with_valid_auth", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, nil)
			req.Header.Set("Authorization", "Bearer "+apiKey)
			w := httptest.NewRecorder()
			
			handler.ServeHTTP(w, req)
			
			if w.Code != http.StatusOK {
				t.Errorf("Protected path %s with valid auth should be accessible, got status %d", path, w.Code)
			}
		})
	}
}

// TestAuthRoutes_PrefixBypassPaths verifies that prefix bypass paths work correctly
func TestAuthRoutes_PrefixBypassPaths(t *testing.T) {
	apiKey := "test-api-key"
	mw := NewAuthMiddleware(apiKey)
	
	// These paths should bypass auth at the global level
	// (but may have their own auth at handler level)
	bypassPrefixes := map[string][]string{
		"/api/":           {"/api/health", "/api/v1/users"},
		"/admin/":         {"/admin/dashboard", "/admin/settings"},
		"/assets/":        {"/assets/style.css", "/assets/app.js"},
		"/maintain/":      {"/maintain/status", "/maintain/config"},
		"/maintain-api/":  {"/maintain-api/endpoints"},
		"/plugins/":       {"/plugins/list", "/plugins/install"},
		"/mock/":          {"/mock/v1/chat/completions"},
		"/m/":             {"/m/dashboard"},
		"/m-assets/":      {"/m-assets/mobile.css"},
		"/mcp":            {"/mcp/tools", "/mcp/control/status"},
	}
	
	handler := mw.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK"))
	}))
	
	for prefix, paths := range bypassPrefixes {
		for _, path := range paths {
			t.Run(path, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, path, nil)
				w := httptest.NewRecorder()
				
				handler.ServeHTTP(w, req)
				
				if w.Code != http.StatusOK {
					t.Errorf("Prefix bypass path %s (prefix %s) should bypass global auth, got status %d", 
						path, prefix, w.Code)
				}
			})
		}
	}
}

// TestAuthRoutes_SPANavigationBypass verifies that SPA navigation requests
// (Accept: text/html) bypass auth for browser deep-links
func TestAuthRoutes_SPANavigationBypass(t *testing.T) {
	apiKey := "test-api-key"
	mw := NewAuthMiddleware(apiKey)
	
	spaRoutes := []string{
		"/dashboard",
		"/login",
		"/routing-v2/models",
		"/users/profile",
	}
	
	handler := mw.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK"))
	}))
	
	for _, route := range spaRoutes {
		t.Run(route+"_browser_navigation", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, route, nil)
			req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9")
			w := httptest.NewRecorder()
			
			handler.ServeHTTP(w, req)
			
			if w.Code != http.StatusOK {
				t.Errorf("SPA route %s with Accept: text/html should bypass auth, got status %d", route, w.Code)
			}
		})
		
		t.Run(route+"_api_request", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, route, nil)
			req.Header.Set("Accept", "application/json")
			w := httptest.NewRecorder()
			
			handler.ServeHTTP(w, req)
			
			// API requests (non-HTML Accept) should require auth
			if w.Code == http.StatusOK {
				t.Errorf("SPA route %s with Accept: application/json should require auth", route)
			}
		})
	}
}

// TestAuthRoutes_AnthropicAPIKeyHeader verifies that Anthropic-style x-api-key
// header is accepted for authentication
func TestAuthRoutes_AnthropicAPIKeyHeader(t *testing.T) {
	apiKey := "test-api-key"
	mw := NewAuthMiddleware(apiKey)
	
	handler := mw.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK"))
	}))
	
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	req.Header.Set("x-api-key", apiKey)
	w := httptest.NewRecorder()
	
	handler.ServeHTTP(w, req)
	
	if w.Code != http.StatusOK {
		t.Errorf("Request with valid x-api-key should be authenticated, got status %d", w.Code)
	}
}

// TestAuthRoutes_InvalidCredentialsRejected verifies that invalid credentials are rejected
func TestAuthRoutes_InvalidCredentialsRejected(t *testing.T) {
	apiKey := "correct-api-key"
	mw := NewAuthMiddleware(apiKey)
	
	handler := mw.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK"))
	}))
	
	tests := []struct {
		name   string
		header string
		value  string
	}{
		{
			name:   "wrong_bearer_token",
			header: "Authorization",
			value:  "Bearer wrong-api-key",
		},
		{
			name:   "wrong_x_api_key",
			header: "x-api-key",
			value:  "wrong-api-key",
		},
		{
			name:   "malformed_authorization",
			header: "Authorization",
			value:  "Invalid format",
		},
	}
	
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			req.Header.Set(tt.header, tt.value)
			w := httptest.NewRecorder()
			
			handler.ServeHTTP(w, req)
			
			if w.Code == http.StatusOK {
				t.Errorf("Request with invalid credentials should be rejected, got status %d", w.Code)
			}
		})
	}
}

// TestAuthRoutes_NoAuthWhenKeyEmpty verifies that when API key is empty,
// all requests pass through (auth disabled)
func TestAuthRoutes_NoAuthWhenKeyEmpty(t *testing.T) {
	mw := NewAuthMiddleware("") // Empty API key = auth disabled
	
	handler := mw.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK"))
	}))
	
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	w := httptest.NewRecorder()
	
	handler.ServeHTTP(w, req)
	
	if w.Code != http.StatusOK {
		t.Errorf("When API key is empty, auth should be disabled, got status %d", w.Code)
	}
}

// TestAuthRoutes_SecurityBoundary verifies the security boundary between
// public and protected routes
func TestAuthRoutes_SecurityBoundary(t *testing.T) {
	apiKey := "test-api-key"
	mw := NewAuthMiddleware(apiKey)
	
	handler := mw.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK"))
	}))
	
	tests := []struct {
		path         string
		requiresAuth bool
		description  string
	}{
		{"/healthz", false, "health check endpoint"},
		{"/api/health", false, "API prefix bypasses global auth"},
		{"/admin/settings", false, "admin prefix bypasses global auth (has own auth)"},
		{"/v1/models", true, "OpenAI-style endpoint requires auth"},
		{"/v1/chat/completions", true, "chat endpoint requires auth"},
		{"/v1/messages", true, "Anthropic-style endpoint requires auth"},
		{"/internal/secret", true, "internal paths require auth"},
		{"/favicon.png", false, "public asset"},
		{"/logo-icon.png", false, "public asset"},
		{"/some-random-path.json", true, "unknown paths require auth"},
	}
	
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			w := httptest.NewRecorder()
			
			handler.ServeHTTP(w, req)
			
			if tt.requiresAuth {
				if w.Code == http.StatusOK {
					t.Errorf("%s (%s) should require auth but was accessible", tt.path, tt.description)
				}
			} else {
				if w.Code != http.StatusOK {
					t.Errorf("%s (%s) should not require auth, got status %d", tt.path, tt.description, w.Code)
				}
			}
		})
	}
}
