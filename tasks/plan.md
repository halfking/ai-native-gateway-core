# Implementation Plan: MCP gateway governance and multidimensional analysis

## Overview
Integrate MCP with the gateway's existing API-key verifier while retaining MCP-specific authorization, add service-level visibility and agent-readable catalog metadata, and expose usage/security analysis by MCP service, user, department, tenant, application/workload, capability, and tool.

## Architecture Decisions
- The `mcp` package receives a narrow credential-verifier interface. `cmd/gateway` adapts the existing `domains/authentication.KeyVerifier`, so API-key hashing, expiry, status, cache, revocation, and tenant identity remain single-sourced.
- Shared API keys must carry explicit `mcp.*` capabilities. A valid model API key without an MCP capability is denied, which prevents accidental access expansion. MCP scopes, tool/adapter allowlists, visibility, approvals, rate limits, circuit breaking, parameter validation, and redaction remain enforced.
- Service-level ACLs are stored with the MCP adapter. Deny lists win, then tenant/org/user allowlists and visibility are evaluated. Hidden services are omitted from discovery and rejected at call time.
- Analysis is derived from the existing MCP audit log without adding high-cardinality Prometheus labels or a database migration. Responses identify the in-process audit retention boundary.

## Task List

### Phase 1: Shared authentication and service governance
- [x] Task 1: Add injected shared-credential verifier and map the gateway KeyVerifier identity/capabilities into MCP scopes.
- [x] Task 2: Add service-level ACL and agent-readable metadata to adapters, enforce it in discovery, forwarding, and calls, and expose a catalog endpoint.

### Checkpoint: Governance foundation
- [x] Focused MCP and gateway tests pass.
- [x] Shared API-key path fails closed without an explicit `mcp.*` capability.
- [x] Existing local MCP-key tests remain green when no shared verifier is configured.

### Phase 2: Multidimensional usage and security analysis
- [x] Task 3: Extend audit dimensions and implement bounded analysis aggregation with user/org/tenant/work/MCP/tool views and risk flags.
- [x] Task 4: Add the protected `/mcp/control/analysis` endpoint and update operational documentation.

### Checkpoint: Analysis
- [x] Analysis responses are tenant-scoped for business keys.
- [x] Percentiles and success/denial/error rates are covered by tests.
- [x] No credentials or high-cardinality labels are emitted.

### Checkpoint: Complete
- [x] `go test ./mcp/...` and focused `cmd/gateway` tests pass.
- [ ] `go build ./...`, `go vet ./mcp/...`, `gofmt -l` and repository verification pass. The focused MCP gates pass, while `go test ./...` still has unrelated pre-existing plugin, large-ingress, ledger, snapshot, and performance failures.
- [x] Review confirms scope alignment and security boundaries.

## Risks and Mitigations
| Risk | Impact | Mitigation |
|---|---|---|
| Existing model keys accidentally gain MCP access | High | Require explicit `mcp.*` capability and fail closed |
| User or department data leaks across tenants | High | Apply tenant scope before all analysis and service listing |
| ACL metadata leaks sensitive endpoint details | Medium | Catalog omits secrets and exposes only agent-facing descriptions |
| Ring-buffer data is mistaken for long-term usage | Medium | Include retention/source metadata in every analysis response and document persistence boundary |
| Prometheus label cardinality explosion | Medium | Keep dimensions in audit analysis JSON, avoid user labels in metrics |

## Open Questions
- Long-term cross-restart MCP analytics should later use the existing usage/request ledger or a dedicated sink. This change intentionally keeps the current MCP audit storage contract and makes its boundary explicit.
