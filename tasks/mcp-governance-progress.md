# MCP governance implementation checkpoint

## Goal
Integrate MCP registration, shared gateway API-key authentication, service/user/org/tenant security, agent-readable descriptions, and multidimensional usage/security analysis.

## User requirements
- Reuse gateway API-key authentication for MCP.
- MCP may be invisible or unusable for users, departments/orgs, or tenants.
- Each MCP service needs descriptions for future agents to read/select.
- Analyze which MCPs, users, workloads/work, and conditions are used most, with safety analysis.

## Plan
- `tasks/plan.md` and `tasks/todo.md` exist. No prior incomplete plan existed.
- No DB schema change planned. Analysis explicitly reports current audit ring retention.
- Feature workflow skills loaded: planning, TDD, subagent-driven development, verification-before-completion.

## Completed in workspace
Task 1 implementation (tests passed focused):
- `mcp/auth.go`: `SharedCredentialVerifier`, `SharedCredential`, shared-auth priority, fail-closed without explicit mcp scope, identity restrictions/work fields.
- `mcp/server.go`: shared verifier config/setter.
- `cmd/gateway/mcp_shared_auth.go` + test: adapts `domains/authentication.KeyVerifier`, maps exact `mcp.*` capabilities and KeyInfo identity fields.
- `cmd/gateway/mcp_gateway.go`: optional verifier injection.
- `cmd/gateway/main.go`: production call now passes `keyVerifier`.
- `mcp/auth_shared_test.go`, gateway tests.

Task 2 implementation (focused tests reported passing):
- `mcp/types.go`: Adapter Instructions, UseCases, Tags, Work []string, Visibility, Teams, OrgID, user/org/tenant allow and deny lists.
- `mcp/policy.go`: `serviceVisible` with tenant isolation, deny precedence, allow-list constraints, private/team/public.
- `mcp/server.go`: service ACL enforced in tools/list, tools/call, resources forwarding.
- `mcp/control.go`: health/routes/list adapters filtering, `GET /catalog` with analyze scope.
- `mcp/catalog.go`: safe agent-facing catalog DTO excludes endpoint/headers/auth secret/ACL.
- `mcp/service_governance_test.go`: ACL, discovery/call/forward filtering, catalog redaction and metadata.

## Verification already run
- `go test ./mcp -run 'TestSharedCredential|TestNoSharedVerifier' -count=1` => pass.
- `go test ./cmd/gateway -run 'Test(RegisterMCPGateway|SharedCredential)' -count=1` => pass.
- Task 2 reported `go test ./mcp -run 'Service|Catalog|Visibility|Adapter' -count=1` => pass.
- `gofmt`/`git diff --check` checked before task2 changes.

## Current active work
- `/root/task3_usage_analysis` implementing audit dimensions and `mcp/analysis.go` + tests. It must only touch mcp types/audit/server/new analysis/test files, not control.go or cmd/gateway.
- Task2 spec reviewer was started but interrupted due no response. Need still do/retry spec and code quality reviews before final if possible.

## Needed next
1. Wait for task3, inspect and run tests.
2. Add Task4 endpoint `/mcp/control/analysis` in control.go and docs under `docs/mcp-gateway/04-operations.md` (and maybe capability matrix), with tests. Use `ScopeAnalyze`, tenant-scoped filters, window params, no secret leakage.
3. Ensure service ACL does not leak hidden tools in `/routes` and hidden adapter details through `GET /adapters/{name}` for business identities. Existing task2 filters adapter list/health/routes but routes tool list may need filtering. Review `handleGetAdapter` and `handleRoutes`.
4. Add `ApplicationCode`, `ClientProfile`, `Capability`, `Work`, `Sensitivity` to call audit events via `handleToolsCall` and top-level HandleMCP context as needed. Task3 may implement helper.
5. Run `go test ./mcp/...`, focused cmd/gateway tests, `go build ./...`, `go vet ./mcp/...`, `gofmt -l` modified files, `git diff --check`, and repository verification-before-completion. Report any existing failures honestly.
6. Update tasks/todo.md checkboxes and final response in Chinese. Mention decisions: explicit `mcp.*` capability required, service ACL deny wins, analysis is current in-memory ring unless audit file sink, no schema/deployment changes.

## Important design decisions
- Shared valid model API key without explicit `mcp.*` capability is denied. `mcp.admin` is full scope. MCP-specific tool/adapter allowlists, visibility, approvals, rate limits, circuit breaker, parameter validation, redaction remain.
- Main gateway passes shared verifier. Standalone `cmd/mcp-gateway` without verifier retains local/remote ledger behavior.
- Do not use user/work as Prometheus labels due cardinality. Keep in audit analysis JSON.
