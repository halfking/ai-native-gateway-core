# OmniFree Route Hardening Implementation Plan

> **For agentic workers** Use the subagent-driven-development workflow for each task. Each task follows a test-first cycle and records its verification evidence.

**Goal** Make every known quota window participate in free-model routing, make 429 cooldowns visible before asynchronous persistence finishes, and document the downloaded OmniRoute source analysis that informed the design.

**Architecture** Keep the existing `quotafetcher.Manager` and `autocombo.VirtualFactory` boundaries. The factory evaluates all finite windows in a fetched per-credential snapshot before the database preflight, then scores surviving credentials with the worst known window. `freeresource.QuotaTracker` gets a process-local cooldown index that is updated synchronously on a 429 and reconciled with the existing database writer.

**Tech Stack** Go, `net/http`, PostgreSQL-backed `freeresource`, existing `autocombo` scoring, `httptest`, and the public OmniRoute MIT source snapshot.

---

### Task 1  Record the OmniRoute source audit

**Files**

- Create `docs/research/omnifree-source-2026-12-22.md`
- Modify `docs/optimization/2026-12-21-omnifree-external-quota-pools.md`

- [x] **Step 1  Capture source facts**

Record the repository URL `https://github.com/TribAI-LLC/omniroute`, the downloaded commit `e654fde47f851fadd799fc40e006b4ab841afe90`, the MIT license, and the exact source paths `open-sse/services/quotaPreflight.ts`, `open-sse/services/openrouterQuotaFetcher.ts`, `open-sse/services/quotaFetchThrottle.ts`, `open-sse/services/combo/quotaScoring.ts`, and `open-sse/services/combo/comboCooldownRetry.ts`.

- [x] **Step 2  Describe adopted and rejected behavior**

Document that the Go gateway adopts per-connection cache keys, all-window cutoff evaluation, a shared fetch throttle, reset-aware scoring, and short-cooldown retry semantics. State that Google AI Studio remains evidence based because the downloaded source does not create a supported remaining-quota endpoint for ordinary AI Studio keys.

- [x] **Step 3  Update the operator guide**

Add a source-audit section to the existing external quota document. Keep the provider limits and Google evidence boundary explicit and link the new research file.

### Task 2  Enforce all fetched quota windows in dynamic routing

**Files**

- Modify `domains/autocombo/virtual_factory.go`
- Modify `domains/autocombo/engine.go`
- Test `domains/autocombo/virtual_factory_test.go`

- [x] **Step 1  Write the failing tests**

Add a test that passes a Groq snapshot with a healthy request window and an exhausted `tokens_per_minute` window, then asserts that `preflightQuota` drops the candidate. Add a test that passes two finite windows and asserts that the snapshot used for sorting reports the largest `PercentUsed` and the earliest reset. Add a test that proves a known zero-percent, finite window scores as full headroom instead of the unknown neutral value.

- [x] **Step 2  Run the focused tests and observe the failure**

Run `go test ./domains/autocombo -run 'AllQuotaWindows|WorstQuotaWindow|KnownZeroQuota' -count=1`. The new tests must fail because only `LimitReached` and the top-level window currently affect admission and scoring.

- [x] **Step 3  Implement the smallest routing change**

Add a pure helper in `virtual_factory.go` that ignores windows with `Total <= 0`, rejects a candidate when any finite window is exhausted or has less than ten percent remaining, and returns a normalized snapshot whose `PercentUsed` is the worst finite percentage and whose `ResetAt` is the earliest finite reset. Call it immediately after a successful fetch and before `ApplyFetchedQuota`. Update `engine.go` to use a finite `Total` or a positive percentage as proof that a snapshot is known, so a real zero-percent window receives a headroom score of `1`.

- [x] **Step 4  Run focused tests and the package suite**

Run `gofmt -w domains/autocombo/virtual_factory.go domains/autocombo/engine.go domains/autocombo/virtual_factory_test.go`, then run the focused command again and `go test ./domains/autocombo -count=1`.

### Task 3  Make 429 cooldowns immediate and consistent

**Files**

- Modify `domains/freeresource/types.go`
- Modify `domains/freeresource/quota_tracker.go`
- Create `domains/freeresource/quota_cooldown.go`
- Create `domains/freeresource/quota_cooldown_test.go`
- Modify `domains/streaming/handler_autocombo.go`
- Modify `domains/streaming/handler_autocombo_test.go`

- [x] **Step 1  Write the failing tests**

Add pure tests for a 429 with no reset header receiving the default sixty-second cooldown, a `RetryInfo` body taking precedence, a permanent quota body producing a non-expiring cooldown, and an expired cooldown being removed. Add a handler test with a fake recorder that implements the optional cooldown marker and assert that a 429 marks the credential before the queued correction is consumed.

- [x] **Step 2  Run the focused tests and observe the failure**

Run `go test ./domains/freeresource ./domains/streaming -run 'Cooldown|Immediate429' -count=1`. The new tests must fail because the current path only queues `CorrectFromHeaders` and treats a headerless rate-limit response as immediately resettable.

- [x] **Step 3  Add the process-local cooldown index**

Create a mutex-protected map keyed by tenant, credential, provider, and model. Expose `MarkCooldown(CorrectionRequest)` on `QuotaTracker` and consult it at the start of `Preflight`. Reuse the existing retry, Google body, and permanent quota classification rules. A rate-limit response without reset evidence gets sixty seconds. A periodic quota response uses its inferred reset. A permanent quota response remains blocked until a healthy proactive fetch clears the key.

- [x] **Step 4  Mark before enqueue and reconcile later**

Define a small optional `QuotaCooldownMarker` interface in `handler_autocombo.go`. When `recordOmniFreeQuota` builds a 429 correction, call the marker synchronously and still enqueue `CorrectFromHeaders` for durable persistence. `ApplyFetchedQuota` clears a local cooldown only when the upstream snapshot is explicitly healthy.

- [x] **Step 5  Run focused tests and the package suites**

Run `gofmt -w domains/freeresource/quota_cooldown.go domains/freeresource/quota_tracker.go domains/freeresource/types.go domains/freeresource/quota_tracker_test.go domains/streaming/handler_autocombo.go domains/streaming/handler_autocombo_test.go`, then run the focused command again, `go test ./domains/freeresource -count=1`, and `go test ./domains/streaming -run 'OmniFree|Quota' -count=1`.

### Task 4  Final verification and delivery

**Files**

- Modify `.acc-task-stop-summary.md`

- [x] **Step 1  Run fresh verification**

Run `go test ./domains/quotafetcher ./domains/freeresource ./domains/autocombo ./domains/freediscovery`, `go test ./domains/streaming -run 'OmniFree|Quota' -count=1`, `go vet ./domains/quotafetcher ./domains/freeresource ./domains/autocombo ./domains/streaming`, `go build ./...`, `gofmt -l` on changed Go files, and `git diff --check`.

The package tests, `go vet`, `go build ./domains/...`, formatting, and diff checks passed. The full `go build ./...` command reached the linker but macOS `strip` stopped with `No space left on device`, so that environment limitation remains recorded.

- [x] **Step 2  Audit the complete change scope**

Inspect `git status --short`, staged and unstaged diffs, and untracked files. Keep the existing gateway parallel campaign reports, `.codex-notes`, `.codex-selfcheck-progress.md`, `.planning/.active_plan`, and `tasks` out of the feature commit.

- [x] **Step 3  Validate the task stop summary**

Record the baseline, exact feature files, excluded parallel artifacts, test commands, and any unresolved Google quota boundary. Run `bash scripts/task-stop-audit.sh verify .acc-task-stop-summary.md`.

- [x] **Step 4  Commit and push**

Commit only the feature files, verify the commit with the focused suites again, fast-forward against `origin/main`, push `main`, and compare `git rev-parse HEAD` with `git ls-remote origin refs/heads/main`.

Feature commit `63c210155ca6eb7b045c9e0baba4ddf30e639700` was pushed to `origin/main`; the final plan-state update is a separate fast-forward documentation commit.
