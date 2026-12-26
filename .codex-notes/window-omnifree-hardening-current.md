# OmniFree hardening checkpoint (window 01a29c95-135c-7d43-8d24-a8575b741667)

Goal: Continue active user request in project context to analyze/download OmniRoute/OmniFree source, improve external free-model route (OpenRouter, Groq, Google AI Studio), per-credential quota, 429 cooldown, dynamic routing, tests/docs, then commit/push. Do not touch unrelated gateway parallel campaign artifacts or start pressure/production work.

Baseline: repo `/Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-codex`, branch main at 4756779c01/origin/main. Dirty unrelated campaign report files and untracked `.codex-notes`, `.codex-selfcheck-progress.md`, `.planning/.active_plan`, `tasks`, plus feature docs/code. Do not stage campaign artifacts or notes/planning/tasks. Feature plan is `docs/superpowers/plans/2026-12-22-omnifree-route-hardening.md` (untracked). Source audit doc `docs/research/omnifree-source-2026-12-22.md` and operator doc `docs/optimization/2026-12-21-omnifree-external-quota-pools.md` are feature scope.

Prior work: Task 1 source audit done. Task 2 all-window routing implemented. Task 3 immediate cooldown implemented. This turn fixed review blockers.

Current changes made in shared tree:
- `QuotaInfo.Fresh` and `HealthyEvidence` in `domains/quotafetcher/types.go`. Cache `Get` returns shallow copy with Fresh=false. OpenRouter/balance direct responses set Fresh=true, HealthyEvidence=true. Groq direct 200 sets both true, direct 429 sets Fresh=true, HealthyEvidence=false. Adapter projects both to `fetchedQuota`.
- `fetchedQuota` adds Fresh/HealthyEvidence. VirtualFactory captures `CurrentCooldownGeneration` before fetch, passes generation/Fresh to `ApplyRequest`, logs ApplyFetchedQuota errors instead of discarding. Primary day-1 persistence uses raw primary `LimitReached`; secondary token exhaustion only drops current route and does not persist as day-1. `knownHealthyFetchedQuota` now requires primary finite evidence and HealthyEvidence. `normalizeFetchedQuota` scans all windows even when top-level LimitReached and preserves earliest reset.
- `ApplyRequest` adds Fresh and CooldownGeneration. `QuotaTracker.ApplyFetchedQuota` skips cached samples, locks per-key generation through transaction, skips stale generation, clears cooldown only for fresh healthy evidence. `CorrectFromHeaders` marks/locks per-key generation through DB commit. `quota_cooldown.go` now has per-key `cooldownLocks` map, not global lock across transactions. `QuotaTracker` struct initializes map. All state methods lock key then global map. Need inspect for missing global unlocks/deadlocks.
- Replaced fmt.Printf logging in quota_tracker.go SET LOCAL failures with slog.Warn. Removed unrelated `println("MB-DEBUG...")` from handler.go.
- Added SQLMock tests in `domains/freeresource/quota_cooldown_test.go` for cached no DB, fresh healthy apply, stale apply, stale correction, persistence correction, cooldown preflight short-circuit, DB preflight, generation. Fixed chain dots recently.
- Added virtual_factory tests for token-only exhaustion not durable, top-level exhaustion scanning secondary, direct 429 not healthy, and updated known healthy assertions. Added cache Fresh assertion and Groq Fresh/HealthyEvidence assertions.
- Operator doc now documents synchronous local cooldown, cache-only admission, per-key transaction ordering.

Review findings received from `/root/omnifree_code_review` and addressed:
1. global cooldownMu held across DB tx -> per-key lock map implemented.
2. Groq 429 with positive headers treated as healthy -> HealthyEvidence false on status 429.
3. syntax errors in new SQLMock test -> fixed.
Earlier reviewers flagged stale cache, TOCTOU, token-only clearing/persistence, all addressed.

Verification already passed after latest functionality (before current full package poll):
- `go test ./domains/freeresource ./domains/quotafetcher ./domains/autocombo ./domains/streaming -run 'Quota|Cooldown|OmniFree|Normalize|Known|GroqFetcher' -count=1` PASS.
- Same focused command with `-race` PASS.
- `go vet ./domains/quotafetcher ./domains/freeresource ./domains/autocombo ./domains/streaming` passed before latest per-key/HealthyEvidence edits. Re-run.
- `gofmt -l` changed files empty and `git diff --check` passed before latest docs/test edits. Re-run.
- Full streaming package run `go test ./domains/streaming -count=1 -timeout=2m -v` found pre-existing unrelated `TestBridgeDeferredModeNormalStreamByteIdentical/anthropic_to_openai_normal_stream` timestamp mismatch (created vs deferred differ by one second), then was interrupted at 62s during long suite. Targeted streaming tests pass. Disclose if needed.
- Current command `go test ./domains/freeresource ./domains/quotafetcher ./domains/autocombo ./domains/streaming -count=1` is still running in session 74015, freeresource/quotafetcher/autocombo passed; poll streaming.

Next steps:
1. Poll session 74015. Re-run gofmt/diff, full relevant package tests maybe streaming is long. Run go vet after latest edits, focused race.
2. Ask/receive code-review re-review if possible. Existing review agent was asked follow-up, may return final.
3. Add optional per-key lock concurrency test if time, but not essential.
4. Update plan Task 4 Step 3/4 after task-stop summary. Need write `.acc-task-stop-summary.md` with exact feature files and excluded dirty/untracked artifacts, run `bash scripts/task-stop-audit.sh verify .acc-task-stop-summary.md`.
5. Run docs snapshot if required (likely `go test ./scripts/ursmcheck -run TestDocsSnapshot -count=1`, can be long). Build `go build ./...` and relevant tests. Do not deploy.
6. Stage only feature docs/code/tests (`docs/research/...`, `docs/optimization/...`, `docs/superpowers/plans/...`, autocombo files, freeresource files, quotafetcher files, streaming handler files, maybe no campaign). Commit, fetch/rebase/FF if origin advanced, push main, compare HEAD to `git ls-remote origin refs/heads/main`. Final Chinese concise, disclose source commit, Google no authoritative remaining-quota API, no production deployment, unrelated work untouched, full streaming pre-existing failure if still relevant.
