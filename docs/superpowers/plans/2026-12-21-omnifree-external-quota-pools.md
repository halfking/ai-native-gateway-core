# OmniFree External Quota Pools Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make OpenRouter and Groq free-tier quota signals drive per-credential OmniFree routing while preserving Google AI Studio's evidence-based 429 cooldown path without inventing an unsupported polling quota endpoint.

**Architecture:** Keep the existing `quotafetcher.Manager -> autocombo.VirtualFactory -> freeresource.QuotaTracker` flow. OpenRouter reads `/api/v1/key` and optional `/api/v1/credits`, Groq samples `/openai/v1/models` response headers, and Google remains fail-open for proactive polling because AI Studio has no supported remaining-quota REST endpoint. Each provider fetcher projects its request-count window into the existing day-1 preflight contract, while the adapter retains other windows in observability fields until the tracker gains first-class multi-window application.

**Tech Stack:** Go, `net/http`, `httptest`, existing `quotafetcher`, `autocombo`, `freeresource`, Prometheus-compatible metrics already used by the gateway.

---

### Task 1: Repair OpenRouter quota endpoint and free daily signal

**Files:**
- Modify: `domains/quotafetcher/openrouter.go`
- Test: `domains/quotafetcher/quotafetcher_test.go` or a focused `openrouter_test.go`

- [ ] **Step 1: Write failing tests** for a BaseURL ending in `/api/v1` producing exactly `/api/v1/key` and `/api/v1/credits`, and for `free_model_daily_requests` being used only when `FetchRequest.Model` ends in `:free`.
- [ ] **Step 2: Run the focused tests** and confirm they fail because the current code duplicates `/api/v1` and ignores the nested daily field.
- [ ] **Step 3: Implement endpoint joining and nested daily parsing**. Keep `/credits` best effort, preserve fail-open behavior, and never classify a paid OpenRouter model as exhausted from the free daily pool.
- [ ] **Step 4: Run `go test ./domains/quotafetcher -run 'Openrouter|OpenRouter' -count=1`** and confirm the focused tests pass.

### Task 2: Add Groq request/token window observer

**Files:**
- Create: `domains/quotafetcher/groq.go`
- Test: `domains/quotafetcher/groq_test.go`

- [ ] **Step 1: Write failing `httptest` cases** for `/openai/v1/models`, request and token headers, missing headers, 401/429 responses, and composite decimal reset values such as `2m59.56s` and `7.66s`.
- [ ] **Step 2: Run the focused tests** and confirm the parser/fetcher is absent or incorrect.
- [ ] **Step 3: Implement a fail-open Groq fetcher** using `upstreamurl.ModelsURL`, bearer authentication, bounded response reads, request-day as the primary routing signal, token-minute as a secondary `Window`, and no fabricated zero quota when headers are absent.
- [ ] **Step 4: Run `go test ./domains/quotafetcher -run 'Groq' -count=1`** and confirm all cases pass.

### Task 3: Normalize window data into routing without schema changes

**Files:**
- Modify: `domains/quotafetcher/types.go`
- Modify: `domains/autocombo/quota_fetcher_adapter.go`
- Modify: `domains/autocombo/virtual_factory.go`
- Test: `domains/autocombo/quota_fetcher_adapter_test.go` or the nearest existing adapter/factory tests

- [ ] **Step 1: Write failing tests** that prove request-window totals, usage percentage, reset time, and exhaustion survive the Manager adapter, while unknown windows remain fail-open.
- [ ] **Step 2: Run the focused adapter tests** and confirm the current projection drops `Windows`.
- [ ] **Step 3: Implement the minimal projection**. Preserve the provider-selected request-count primary fields, copy all normalized `Windows` and `Extra` evidence into `fetchedQuota`, and keep the existing day-1 `ApplyFetchedQuota` contract so no migration is introduced.
- [ ] **Step 4: Run focused autocombo tests** and confirm dynamic candidate ordering and exhaustion filtering still pass.

### Task 4: Register providers and document Google evidence boundary

**Files:**
- Modify: `domains/quotafetcher/manager.go`
- Modify: `domains/quotafetcher/quotafetcher_test.go`
- Create: `docs/optimization/2026-12-21-omnifree-external-quota-pools.md`

- [ ] **Step 1: Write failing registration tests** for `openrouter`, `groq`, and `google-ai-studio` support, plus a Google fail-open test that proves no quota is invented when the official endpoint exposes no remaining-quota field.
- [ ] **Step 2: Implement provider registration**. OpenRouter and Groq use the concrete fetchers. Google uses a documented no-op/fail-open observer path and relies on the existing 429 body/header correction pipeline for cooldowns.
- [ ] **Step 3: Add the operator document** covering endpoint behavior, per-credential scope, shared Groq org/project scope, Google project scope, 429 reset precedence, cache/fail-open behavior, and the fact that `/credits` may return 403 for ordinary OpenRouter inference keys.
- [ ] **Step 4: Run focused package tests, build, and docs checks**.

### Task 5: Verification and delivery

**Files:**
- Modify: `.acc-task-stop-summary.md`

- [ ] **Step 1: Run fresh verification** with `gofmt -l`, `git diff --check`, focused package tests, `go vet` for changed packages, and `go build -mod=vendor -tags 'storage_s3,storage_oss' ./...`.
- [ ] **Step 2: Inspect full change scope** with `git status --short`, staged and unstaged diffs, and untracked files. Leave unrelated process artifacts out of the commit.
- [ ] **Step 3: Write and validate the task-stop summary** with `bash scripts/task-stop-audit.sh verify .acc-task-stop-summary.md`.
- [ ] **Step 4: Commit the completed slices, fetch and fast-forward merge any remote work, push `main`, and compare local HEAD with `origin/main`**.
