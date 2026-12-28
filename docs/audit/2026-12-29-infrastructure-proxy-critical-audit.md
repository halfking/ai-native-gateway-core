# Infrastructure Proxy Critical Audit Report

**Date**: 2026-12-29  
**Auditor**: AI Assistant  
**Status**: 🔴 Critical Architecture Mismatch Discovered

---

## Executive Summary

The infrastructure proxy system has a **fundamental architectural flaw** that prevents it from working as implemented. The gateway expects HTTP endpoints that do not exist in memora.

**Root Cause**: Protocol mismatch between gateway HTTP proxy and memora MCP tool architecture.

**Impact**: Infrastructure query functionality is **non-functional** in production despite successful initialization logs.

---

## Critical Finding: HTTP vs MCP Protocol Mismatch

### Gateway Implementation (llm-gateway-go)

**Location**: `internal/infraproxy/handler.go:97`

```go
// Gateway rewrites paths from /api/v1/* to /api/mcp/*
r.URL.Path = "/api/mcp" + r.URL.Path[len("/api/v1"):]
```

**Expected HTTP Endpoints**:
- `POST /api/mcp/infrastructure/query`
- `GET /api/mcp/infrastructure/server?identifier=211`
- `GET /api/mcp/infrastructure/service?name=memora`
- `GET /api/mcp/infrastructure/database?server=211`

### Memora Implementation

**Location**: `internal/mcpserver/catalog.go:539-649`

**MCP Tool Definitions** (JSON-RPC, NOT HTTP routes):
```go
{
    Name: "infrastructure_query",
    PathTemplate: "/api/mcp/infrastructure/query",  // ← This is NOT an HTTP route!
    Method: http.MethodPost,
}
```

**Actual HTTP Routes** (`internal/mcpserver/server.go:86-88`):
```go
mux := http.NewServeMux()
mux.Handle("/mcp", s.MCPHandler())  // ← ONLY /mcp exists
return mux
```

### The Mismatch

```
Gateway Request Flow:
  Client → /api/v1/infrastructure/query
         → Gateway rewrites to /api/mcp/infrastructure/query
         → Reverse proxy to memora
         → ❌ 404 Not Found (route doesn't exist)

Memora MCP Architecture:
  All tools → JSON-RPC calls to /mcp endpoint
            → MCP server dispatches by tool name
            → Tool handler calls internal dispatch.go
            → HTTP call to internal Gin engine
```

**Conclusion**: Gateway sends HTTP to paths that only exist as MCP tool metadata, not as HTTP routes.

---

## Verification Evidence

### 1. Memora HTTP Routes Grep

```bash
$ grep -rn "/api/mcp/infrastructure" internal/mcpserver/ cmd/
# Returns: Only tool catalog definitions, NO route registrations
```

### 2. MCP Handler Structure

```go
// internal/mcpserver/server.go:67
func (s *Server) MCPHandler() http.Handler {
    streamable := mcp.NewStreamableHTTPHandler(
        func(req *http.Request) *mcp.Server {
            return s.newServerForRequest(req)
        },
        // JSON-RPC protocol, NOT REST API
    )
}
```

### 3. Tool Dispatch Mechanism

```go
// internal/mcpserver/dispatch.go:91
func (s *Server) dispatchTool(ctx context.Context, spec toolSpec, args map[string]interface{}) (interface{}, error) {
    // Constructs HTTP request to internal engine
    // PathTemplate is for internal routing, not external HTTP
}
```

---

## Impact Analysis

### Functional Impact

| Component | Status | Evidence |
|-----------|--------|----------|
| Gateway initialization | ✅ Success | "infrastructure proxy initialized" log |
| Gateway route registration | ✅ Success | 5 routes registered at /api/v1/* |
| Token minting | ✅ Success | JWT signing works |
| Token caching | ✅ Success | Redis connection works |
| **HTTP proxy to memora** | ❌ **FAIL** | Requests → 404 Not Found |
| **End-to-end functionality** | ❌ **BROKEN** | Cannot query infrastructure |

### Production Risk

- **Severity**: 🔴 P0 (Complete feature failure)
- **Detection**: Low (logs show "initialized" but feature doesn't work)
- **User Impact**: Any agent attempting infrastructure queries receives 404 errors

---

## Root Cause Analysis

### Design Assumption Error

**Original Design Document** (`docs/design/credential-unification-plan.md`):
```
API Key → JWT → memora MCP API
```

**Assumed**: "memora MCP API" meant HTTP REST endpoints  
**Reality**: "memora MCP API" is a JSON-RPC tool protocol at `/mcp`

### Why This Wasn't Caught

1. **No Integration Tests**: Gateway and memora never tested together
2. **Logs Misleading**: "infrastructure proxy initialized" only means struct created, not functionality verified
3. **Documentation Ambiguity**: "MCP API" interpreted as REST API instead of JSON-RPC

---

## Solution Paths

### Path A: Add HTTP Routes to Memora (Quick Fix) ⭐

**Approach**: Bypass MCP layer, add direct HTTP handlers in memora

**Implementation**:
```go
// cmd/gateway/main.go
router.POST("/api/mcp/infrastructure/query", infraHandler.QueryHandler)
router.GET("/api/mcp/infrastructure/servers/:identifier", infraHandler.ServerHandler)
// ... etc
```

**Pros**:
- Simple: ~200 lines of code
- Fast: 1-2 hours implementation
- Clear: HTTP→HTTP flow

**Cons**:
- Duplicates MCP tool logic
- Bypasses MCP security/audit layer
- Two parallel paths for same functionality

**Recommendation**: ✅ **Use this for immediate fix**

### Path B: Convert Gateway to MCP Client (Architecturally Correct)

**Approach**: Gateway sends JSON-RPC to memora's `/mcp` endpoint

**Implementation**:
```go
// Gateway becomes an MCP client
mcpClient := mcp.NewClient(memoraURL + "/mcp")
response := mcpClient.CallTool("infrastructure_query", args)
```

**Pros**:
- Architecturally correct
- Single code path
- Proper MCP security/audit

**Cons**:
- Complex: ~500 lines of code
- Slow: 1-2 days implementation
- Requires MCP client library integration

**Recommendation**: ⏰ **Future refactor**

---

## Recommended Fix (Path A Implementation)

### Step 1: Add HTTP Handler in Memora

**File**: `internal/server/infrastructure_routes.go` (NEW)

```go
package server

import (
    "net/http"
    "github.com/gin-gonic/gin"
    "github.com/kx/kxmemory-go/internal/mcp"
)

type InfrastructureHandler struct {
    querier *mcp.InfrastructureQuerier
}

func NewInfrastructureHandler(querier *mcp.InfrastructureQuerier) *InfrastructureHandler {
    return &InfrastructureHandler{querier: querier}
}

func (h *InfrastructureHandler) QueryHandler(c *gin.Context) {
    var req struct {
        Query string `json:"query" binding:"required"`
        Limit int    `json:"limit"`
    }
    if err := c.ShouldBindJSON(&req); err != nil {
        c.JSON(400, gin.H{"error": err.Error()})
        return
    }
    
    results, err := h.querier.QueryInfrastructure(c.Request.Context(), req.Query, req.Limit)
    if err != nil {
        c.JSON(500, gin.H{"error": err.Error()})
        return
    }
    
    c.JSON(200, gin.H{"results": results})
}

// ServerHandler, ServiceHandler, DatabaseHandler similarly...
```

### Step 2: Register Routes in Gateway Main

**File**: `cmd/gateway/main.go` (MODIFY)

```go
// After MCP server setup
infraQuerier := mcp.NewInfrastructureQuerier(kbService, memoryService, logger)
infraHandler := server.NewInfrastructureHandler(infraQuerier)

router.POST("/api/mcp/infrastructure/query", infraHandler.QueryHandler)
router.GET("/api/mcp/infrastructure/servers/:identifier", infraHandler.ServerHandler)
router.GET("/api/mcp/infrastructure/services/:name", infraHandler.ServiceHandler)
router.GET("/api/mcp/infrastructure/databases", infraHandler.DatabaseHandler)
```

### Step 3: Add Authentication Middleware

```go
// Use existing JWT middleware
infraGroup := router.Group("/api/mcp/infrastructure")
infraGroup.Use(middleware.ServiceJWTAuth(verifier))
{
    infraGroup.POST("/query", infraHandler.QueryHandler)
    // ...
}
```

---

## Testing Requirements

### Unit Tests
- [ ] Gateway token minting
- [ ] Gateway token caching
- [ ] Memora HTTP handlers

### Integration Tests
- [ ] Gateway → Memora HTTP flow
- [ ] JWT authentication end-to-end
- [ ] Error handling (404, 401, 500)

### E2E Tests
- [ ] Query "211服务器" returns server-211
- [ ] Query with invalid token returns 401
- [ ] Query with valid token returns results

---

## Deployment Plan

### Pre-Deployment
1. Implement Path A fix in memora
2. Run integration tests locally
3. Update documentation

### Deployment
1. Deploy memora (adds HTTP routes)
2. Verify routes with curl
3. Deploy/restart gateway (no code changes needed)
4. Run E2E verification

### Verification Commands

```bash
# 1. Check memora routes exist
curl http://memora-server:8080/api/mcp/infrastructure/health

# 2. Test with gateway
curl -X POST https://llm.itestu.cn/api/v1/infrastructure/query \
  -H "Authorization: Bearer sk-xxx" \
  -d '{"query":"211服务器"}'
```

---

## Lessons Learned

### Design Phase
- ❌ **Don't assume**: "MCP API" needs explicit protocol definition
- ✅ **Do specify**: HTTP vs JSON-RPC vs gRPC explicitly

### Implementation Phase
- ❌ **Don't trust logs**: "initialized" ≠ "functional"
- ✅ **Do test**: Integration tests before deployment

### Documentation Phase
- ❌ **Don't use ambiguous terms**: "proxy to MCP" can mean many things
- ✅ **Do show examples**: Actual curl commands or code snippets

---

## Action Items

| Priority | Task | Owner | Status |
|----------|------|-------|--------|
| P0 | Implement Path A fix in memora | AI | 🔄 In Progress |
| P0 | Add integration tests | AI | ⏳ Pending |
| P0 | Deploy to 211 | AI | ⏳ Pending |
| P1 | Update design documentation | AI | ⏳ Pending |
| P2 | Plan Path B refactor | Team | ⏳ Backlog |

---

**Next Steps**: Implement Path A fix and deploy to 211 for verification.
