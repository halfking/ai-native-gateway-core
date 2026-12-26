# OmniFree route hardening checkpoint

Goal: Continue user request to analyze/download OmniRoute source and improve free-model route with OpenRouter/Groq/Google pools, per-credential quota, 429 cooldown, dynamic routing, tests/docs, commit/push.

Baseline: workspace /Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-codex, main at 185324c6cd, campaign report files are unrelated dirty/untracked and must not be staged. Existing prior quota integration commit 141f547da1 already has OpenRouter, Groq, Google fail-open, adapter, docs and tests.

Skills loaded: writing-plans, subagent-driven-development, test-driven-development, verification-before-completion. New plan created at docs/superpowers/plans/2026-12-22-omnifree-route-hardening.md.

Source audit done: cloned public https://github.com/TribAI-LLC/omniroute into /tmp/omnifree-source-1797915799. HEAD e654fde47f851fadd799fc40e006b4ab841afe90, MIT. Added docs/research/omnifree-source-2026-12-22.md and appended source-audit section to docs/optimization/2026-12-21-omnifree-external-quota-pools.md. These are unstaged feature docs.

Task 2 dynamic routing implemented in domains/autocombo/virtual_factory.go, engine.go, virtual_factory_test.go. Added normalizeFetchedQuota and all finite Windows admission, worst PercentUsed / earliest ResetAt snapshot, known zero quota ranking, NaN/Inf PercentUsed handling, explicit LimitReached, exact 10% threshold handling, malformed Total guard for secondary windows. RED tests observed for all main behaviors, GREEN focused/full/race/vet/diff checks passed. Reviewer /root/window_routing_review gave final PASS, optional finite total guard was added and tested after review. Current task 2 code is unstaged.

Task 3 in progress with TDD. Added freeresource/quota_cooldown_test.go and observed compile RED for missing quotaCooldownResetAt, markCooldownAt, cooldownActiveAt. Implemented freeresource/quota_cooldown.go and modified quota_tracker.go. New code adds mutex map on QuotaTracker, quotaCooldownResetAt precedence, 60s default for headerless transient 429, Google RetryInfo/QuotaFailure, permanent quota no expiry, MarkCooldown, local cooldownActive in Preflight, clearCooldown after healthy ApplyFetchedQuota, CorrectFromHeaders calls MarkCooldown and shared reset helper. Current freeresource quota cooldown focused tests and full package pass.

Task 3 handler TDD: Added fakeQuotaRecorder.cooldowns + MarkCooldown and test TestRecordOmniFreeQuota_MarksCooldownBeforeQueue in domains/streaming/handler_autocombo_test.go. RED observed because recordOmniFreeQuota does not yet call optional marker. Need implement optional interface and synchronous call in handler.

Next actions:
1. In domains/streaming/handler_autocombo.go define optional interface, probably `type quotaCooldownMarker interface { MarkCooldown(freeresource.CorrectionRequest) }`. In recordOmniFreeQuota construct correctionReq before quotaRecordTask, call marker synchronously before enqueue, then use correctionReq in task. Run `go test ./domains/streaming -run 'MarksCooldownBeforeQueue' -count=1` and full focused OmniFree/Quota tests.
2. Review Task 3 code for compile/vet and possible issue. quota_cooldown.go imports strings. quota_tracker.go still imports errorsx for sink classification. Ensure CorrectFromHeaders no accidental behavior regressions. Add tests for cooldown body and expiry already pass.
3. Run code reviewer after Task3 implementation, then final verification packages domains/quotafetcher freeresource autocombo freediscovery and streaming focused, vet/build/gofmt/diff. Update .acc-task-stop-summary with feature files and excluded campaign artifacts. Run task-stop-audit verify. Do not stage .codex-notes, campaign files, .codex-selfcheck-progress, .planning/.active_plan, tasks.
4. Commit feature docs/code only, fetch/rebase/FF as needed, push main, ls-remote compare. Final Chinese response disclose source commit, Google unsupported remaining-quota boundary, no production deployment unless requested.
