Task: review uncommitted credential selfcheck batch/status changes for /root. Current shared edits include bg/credential_selfcheck.go, tests, main wiring, changelog. Parent requested actionable code review.

Validation run: `go test ./bg -count=1` passed before concurrent additions; `go vet ./bg ./cmd/gateway` passed; targeted gateway-auth/status tests passed after another agent added patches. `git diff --check` passed.

Initially identified high risks, then another agent patched them in shared workspace while reviewing:
- gateway-side auth/transport errors: doHTTP now detects HTTP 401 JSON code invalid_key/missing_key as ErrType gateway_auth; selfcheckHealthStatus maps timeout/http_000/gateway_auth to empty status, preserving credential health. This addresses mass demotion if self-check API key stale or loopback gateway unavailable.
- status write failure: runOne now calls requeueSelfcheckRun setting completed_at=NULL,status='retrying'. New test expects retry update. Need review this patch and remaining bugs.

Current code relevant lines (after patch):
- bg/credential_selfcheck.go status helper around 689; doHTTP auth detection around 1106 and 1200; runOne requeue around 608-623.
- New test bg/selfcheck_probe_cost_test.go TestSelfcheckGatewayAuthIsNotCredentialEvidence and status retry expectation.

Potential remaining concern: requeueSelfcheckRun is called with same ctx after status write error. If ctx canceled/expired, requeue fails, but status write likely failed due same ctx. More important status retry semantics rely on picker query only completed_at MAX. retrying row with NULL completed_at is ignored by MAX, so older completed row can still make credential appear not due for 15m. Since pick query MAX(completed_at) ignores NULL, requeue may not actually make immediate retry if prior completed row exists. Need verify and report parent. Also `requeueSelfcheckRun` only updates if completed_at IS NOT NULL, okay but run status check allows retrying.

Another possible concern: no-model branch writes health/probe fields despite zero HTTP, likely intentional.

Send parent final review findings via collaboration. Do not modify files unless asked. Parent agent /root.

Latest review updates
- Parent fixed gateway-only status handling by adding gatewayOnly bool, skipping credential status writes on timeout/http_000/gateway_auth/shared-key 429, and mapping gateway_auth persisted error_type to internal. Tests compile and pass.
- Parent fixed health freshness bug after review. selfcheckCredentialStatusSQL now computes `has_health_evidence` from non-empty health verdict and gates health_status, health_error, health_checked_at, source, latency, model, and returned healthUpdated on stale+evidence. Probe cadence remains unconditional for executed evidence rounds. Header comments now state inconclusive observation-only.
- Found and reported temporary SQL bug: `RETURNING candidate.health_is_stale AND candidate.has_health_evidence` needed `AS health_is_stale`. Parent fixed. Targeted/full bg tests pass after fix.
- Current tests observed PASS: `go test ./bg -count=1` 38.5s, `go test ./cmd/gateway -count=1` 23.7s, `go vet ./bg ./cmd/gateway`, git diff check and gofmt clean.
- Remaining optional review concern sent to parent: runOne passes `w.gatewayRateLimitedInRun` OR across all rounds as gatewayOnly. With ratelimit_abort=false, an earlier shared-key 429 can suppress bookkeeping for a later provider failure. Better track final round gateway-only flag. Another medium concern: retrying rows are left NULL completed forever after a later successful retry because each retry inserts a new row. Parent may accept/document.
- User request context: parent /root asked concrete required fixes, especially requeue semantics and correctness. No code modifications made by this reviewer.

Latest checkpoint before context reset
- Parent requested a fresh re-review after health-evidence gate, final-round gateway rate-limit flag, and canceled-context requeue fix.
- Prior state: HIGH issues fixed. Current required review scope is SQL syntax, tests, correctness, remaining release blockers. No code edits by reviewer.
- Last observed tests before reset: go test ./bg -count=1 PASS, go test ./cmd/gateway -count=1 PASS, go vet ./bg ./cmd/gateway PASS, git diff --check/gofmt clean.
- Parent had changed runOne to track lastFailureGatewayRateLimited per final failed round and pass that to status update, resolving mixed-round any-round OR concern. Remaining medium concern from prior review: retrying self_check_runs rows remain NULL/completed and orphaned after later successful run inserts a new row.
