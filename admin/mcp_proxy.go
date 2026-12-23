package admin

import (
	"net/http"
)

// RegisterMCPControlProxy registers the browser-facing MCP control-plane
// proxy under /api/admin/mcp/.
//
// The admin SPA authenticates with its normal admin session (JWT / cookie);
// this gate reuses the same super_admin rule as the rest of the /api/admin/*
// surface. The actual proxy is supplied by cmd/gateway because it needs the
// MCP gateway instance and the server-side admin token, which must never be
// exposed to the browser.
//
// Passing a nil proxy is a no-op so callers can wire it unconditionally when
// the MCP gateway failed to mount.
func (h *Handler) RegisterMCPControlProxy(mux *http.ServeMux, proxy http.Handler) {
	if mux == nil || proxy == nil {
		return
	}
	mux.Handle("/api/admin/mcp/", h.superAdmin(proxy.ServeHTTP))
}
