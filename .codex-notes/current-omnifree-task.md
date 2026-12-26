# OmniFree external free quota pools checkpoint

Window: 01a29781-1382-7d90-9c0e-739d7f478671
Active user request: 回归 OmniFree 核心任务，下载分析 OmniFree 源码，优化免费模型路线，持续获取可用免费模型 token，继续接入 OpenRouter、Groq、Google AI Studio 外部免费额度池，实现按凭据配额、429 冷却和动态路由，补齐测试文档并提交合并。

Scope and decisions
- Treat current campaign harness dirty files as out of scope. Do not stage or revert docs/测试/04-gateway-parallel-high-pressure-20261221 report changes, .codex-notes, .codex-selfcheck-progress.md, .planning/.active_plan, tasks.
- Current main HEAD/origin at 185324c6cd. Working tree has campaign report modifications/untracked artifacts only, no current Go OmniFree changes visible in git status.
- Feature workflow required by new AGENTS: writing-plans, subagent-driven-development, test-driven-development, verification-before-completion. Plan path should be docs/superpowers/plans/YYYY-MM-DD-<feature>.md.
- Must preserve no secrets, use official docs and public source, commit/merge/push only after fresh tests and task-stop audit.

Actions completed in this window
- Read repo status, current checkpoint, and relevant skills.
- Spawned three agents:
  - /root/omnifree_source_audit: download/publicly inspect OmniFree source, license, quota/cooling/routing modules.
  - /root/repo_free_route_architecture: inspect current domains/quotafetcher, autocombo, freeresource, provider/router paths and propose minimal integration.
  - /root/provider_quota_docs_audit: verify official OpenRouter, Groq, Google AI Studio quota/free-model/429 documentation.
- No code changes or external downloads performed by root yet.

Known existing files from status/search
- domains/quotafetcher/manager.go, openrouter.go, types.go, quotafetcher_test.go
- domains/autocombo/quota_fetcher_adapter.go, virtual_factory.go, quota_fetcher_adapter_test.go
- domains/freeresource/quota_tracker.go, google_quota.go, google_quota_test.go
- docs/optimization/2026-12-21-omnifree-external-quota-pools.md exists but is untracked from prior parallel work and must be reviewed before reuse, not blindly staged.
- internal/omnifree and scripts/omnifree exist.

Next steps
1. Wait for the three research agents and read their factual outputs.
2. Inspect current OmniFree-related untracked docs/code and current quota fetcher APIs personally. Identify whether prior parallel implementation is complete, partial, or should be discarded, without touching campaign files.
3. Download upstream source into /tmp/omnifree-* and record URL/commit/license in the plan or research notes.
4. Write complete implementation plan before production code. Break into independently testable tasks. Use TDD red-green for each behavior.
5. Implement only after failing tests are observed. Likely tasks include OpenRouter free model/daily request quota, Groq request/day + token/minute windows and Retry-After, Google AI Studio evidence boundary/fail-open, adapter projection and dynamic routing/cooling integration, docs.
6. Use spec and code-quality review agents after each implementation task as required by subagent-driven-development. Do not run pressure campaign or production deployment for this feature unless user later requests it.
7. Final checks must include focused Go tests, race/vet/build where relevant, docs snapshot, git diff/status audit, task-stop audit, commit/FF push, and disclosure of Google AI Studio unsupported remaining-quota API if still true.

## Code review checkpoint — window 01a29c3f-bb5b-7fd0-a6b3-a785aa012ac6
- Parent task: review OmniFree quota-window/cooldown hardening before commit.
- Reviewed scope: autocombo dynamic routing, freeresource cooldown tracker, streaming handler, source/docs.
- Earlier findings fixed by parent: unknown snapshots neutralized, Known/knownHealthy added, secondary token-only zero scoring, explicit secondary LimitReached persisted, generation-based stale queued correction ordering, duplicate marker and compile errors fixed.
- Current focused checks after latest stable snapshot: `go test ./domains/autocombo ./domains/freeresource ./domains/streaming -run 'Quota|Cooldown|OmniFree' -count=1` passed. Earlier race, vet and build passed before latest generation edits. Current `QuotaTracker` generation logic uses MarkCooldown returning uint64, handler captures it once, correctionSuperseded compares latest/cleared generation. No remaining CRITICAL/HIGH after this fix.
- Remaining review concern to tell parent: `normalizeFetchedQuota` still returns `in,false` for finite primary/secondary below-10%-remaining threshold, so `preflightQuota` skips ApplyFetchedQuota. If fetch later nil/errors, stale DB can reroute threshold-dropped candidate. Decide whether threshold rejections should be persisted as LimitReached with reset or document per-request-only behavior. This is MEDIUM/spec concern.
- Current latest code lines: `virtual_factory.go` 522-532 persists only normalized.LimitReached, 620/639 return in,false for threshold. `quota_cooldown.go` 137-148 generation supersession. `handler_autocombo.go` 439-442 single marker return.
- Next: send final review to /root after parent decision, mention focused tests and threshold durability concern. Do not modify feature code as reviewer.
