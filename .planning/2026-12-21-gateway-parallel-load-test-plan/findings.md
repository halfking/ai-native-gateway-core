# Findings & Decisions

## Requirements
- Prepare an approval-ready plan before running any pressure test.
- Use the current host, 211, and 192.168.31.30 as coordinated load-test resources.
- Run a long-duration, high-pressure parallel test with mock providers and mock clients only.
- Cover short, medium, and long conversations with multiple models, turns, and content shapes.
- Use 211 session data as sample input only after sanitization and without exposing secrets or PII.
- Verify billing attribution and arithmetic at tenant, organization, and user scopes.
- Produce a complete standard-style report plan and an HTML deliverable for approval.
- Keep this phase plan-only. Do not deploy, write production data, or start load generation before approval.

## Research Findings
- An unrelated Ollama plan is already open in `tasks/plan.md`; it must not be overwritten.
- The worktree already contains unrelated modified and untracked files. The pressure-test plan must avoid them.
- Candidate reusable assets include `sql/scripts/06-comprehensive-stress-test-credentials.sql`, `/mock/v1/chat/completions/*`, `/mock/v1/messages/*`, session validation tools under `cmd/tools/validate_sessions_v2`, and three-tier billing code under `maas/` and `domains/streaming/`.
- The gateway exposes OpenAI-compatible chat/completions and responses paths, Anthropic messages, and mock routes. Exact load-test contracts still need confirmation from source and deployment documents.
- Archived load-test guidance describes a local topology with mock ports 19080–19083 and client concurrency up to 20, while `scripts/comprehensive-loadtest.sh` defaults to 150 clients and 80 rounds. These are historical starting points, not acceptance limits.
- `scripts/run-gateway-loadtest.sh` still has TODO run commands, so the plan must define a real runner and evidence format instead of assuming that wrapper is executable.
- `scripts/run-stress-test.sh` measures QPS, latency, memory, goroutine growth, and leak flags, but it is aimed at injection testing and does not by itself prove gateway routing or billing correctness.
- `sql/scripts/06-comprehensive-stress-test-credentials.sql` creates 60 mock providers, 15 synthetic models, and credentials 9010–9069. It contains a literal encrypted test value, so the approved execution must generate or inject secrets from a protected environment and must never print them.
- `maas/DeductCreditsThreeTier` executes tenant, organization, and user wallet deductions in one transaction, performs request-level idempotency checks, and writes ledger rows with pool values `subscription_quota`/`granted`/`purchased`, `org_wallet`, and `user_wallet`.
- Three-tier routing can fall back to tenant-only when the feature switch is off, observe-only, tenant is not whitelisted, an organization is blacklisted, or a user/org lookup fails. These branches require separate expected outcomes in the plan.
- Earlier verification material said request-preflight three-tier blocking was not implemented. Current source at `domains/streaming/handler.go:2624-2695` contains tenant, organization and user prechecks, with fail-open query-error branches. The campaign must test both blocking and fail-open characterization instead of treating preflight as absent.
- Existing three-tier real-DB tests refuse to run against a database whose name does not end in `_test`. The same isolation rule should apply to the campaign database.
- Session ownership is represented in `request_logs` and propagated to `session_dim`/`session_owners` through `tenant_id`, `owner_user`, `api_key_owner_user`, `end_user_id`, `api_key_id`, and `application_code`. Sessions V2 stores per-turn `request_id`, model, provider, token counts, cost, latency, status, and success.
- The campaign must correlate each generated request ID with request logs, session turns, ledger rows, wallet deltas, and mock-upstream receipts. A single aggregate success rate is insufficient evidence.
- API keys are verified by HMAC-SHA256 `key_hash` using the gateway secret. `KeyInfo` carries tenant, owner user, default client profile, rate limits, key tier, and team identity, so generated test identities should be real isolated rows with raw key material kept only in a protected runner environment.
- `tests/stress/CAPACITY_HANDOVER.md` explicitly disclaims using its in-process `tests/stress/gateway` numbers as production capacity. It also records that macOS lacks cgroup/taskset enforcement and that old matrix numbers were not valid acceptance evidence.
- Existing 211 deployment notes show Docker blue-green slots around ports 8781/8783, with PostgreSQL and Redis reused by the 211 instance. A high-pressure test must use an isolated test database/Redis namespace and an isolated gateway instance or fail the go/no-go gate.
- Existing stress scenarios include baseline, single/all-provider failure, slow provider, quota exhaustion, recovery, burst, sustained load, long prompt, and dynamic weighting. The new campaign should reuse scenario semantics while adding real `cmd/gateway` routing, session, identity, and billing evidence.

## Technical Decisions
| Decision | Rationale |
|----------|-----------|
| Create an isolated `.planning/2026-12-21-gateway-parallel-load-test-plan/` plan | Preserve the existing unrelated `tasks/` plan and uncommitted worktree changes |
| Plan a phased campaign with preflight, calibration, soak, stress, recovery, and billing reconciliation gates | Separate capacity discovery from long-duration stability and accounting correctness |
| Use only synthetic provider responses and synthetic client traffic; treat 211 sessions as sanitized templates | Prevent real vendor calls and preserve data confidentiality |
| Reuse existing mock/load-test scripts only as components | Existing wrappers have historical assumptions and at least one TODO path |

## Issues Encountered
| Issue | Resolution |
|-------|------------|

## L0 execution findings

- The requested three-host role split is now explicit. `192.168.31.32` is the synthetic request client, `192.168.31.30` is the host-Python mock provider, and `192.168.31.211` is the only host for the isolated Docker gateway, PostgreSQL and Redis.
- The first compose parse failed because PG and Redis referenced undefined `gw-loadtest-net-20261221`. Both now use `gw-loadtest-core-20261221`.
- The first compose parse also resolved `build.context: ../../..` to the `docs` directory. It now uses `../../../..` and resolves to the repository root.
- The gateway mock URL was changed from a direct provider IP to `http://gw-loadtest-egress-proxy:19080`. Only the proxy is allowed to forward to 19080–19091.
- The latest 211 snapshot has active listeners on 443, 8783 and 8784, while 8781 is closed and remains a reserved forbidden target. The plan and inventory reserve 443, 8781, 8783 and 8784 regardless of slot rotation.
- Final read-only inventory at `2026-12-21T08:10:19Z` found all 16 campaign listeners closed, no `gw-loadtest-*` runtime on 211, all three hosts reachable by ping and SSH, and no load process.
- The model manifest contains six unique IDs with the exact marker `__gwload_20261221__`. The positive guard passed and `gpt-4o` was rejected before send.
- L0 remains blocked because 192.168.31.32 can reach 211:443/8783/8784 and 211 can reach 192.168.31.30:8086. The final firewall capture at `2026-12-21T08:10:22Z` confirms no rules were changed. L0-ISO-01 now reports the active/closed mix without treating slot rotation as a blocker. No services or model requests were started.

## Follow-up source audit

- `cmd/sessionmeta-bench/sampler.go` checks `default_transaction_read_only` only with a warning. The campaign must require a read-only role and connection setting outside the tool.
- `SamplerConfig.ExcludeActors` is currently ignored by the sampling SQL. The campaign must filter `origin_actor` / `is_auto_request` with a separate read-only query and perform post-export review.
- `SamplerConfig.RandomSeed` is used in the hash only. The session selection uses `ORDER BY RANDOM()`, so the seed does not reproduce the same sample. Freeze the returned session-hash manifest and file checksum.
- `cmd/gateway` owns the server request ID in `X-Request-Id` and preserves the runner correlation value in `X-Gw-Client-Request-Id` / `client_request_id`. The runner and reconciliation report must keep both IDs.
- `server-v3.py` natively exposes `/v1/chat/completions` and `/v1/models`; `/v1/messages` and `/v1/responses` must be tested as gateway protocol adapters over the chat-shaped mock upstream.

## Resources
- Production route registration is in `cmd/gateway/main.go:7860-7865`; optional V2 wrappers are registered in `cmd/gateway/main.go:8173-8179`. The server uses `MaxConcurrentStreams: 250` in `cmd/gateway/main_http_server.go:64-71`.
- `scripts/run-gateway-loadtest.sh:23-38` advertises setup, verify, and run commands, but `scripts/run-gateway-loadtest.sh:105-110` leaves `run` and `run-all` as TODOs. This plan must define a real runner contract.
- `scripts/comprehensive-loadtest.sh:34-46` defaults to 20 mock providers, 150 clients, and 80 rounds, but `scripts/comprehensive-loadtest.sh:160-247` embeds fixture deletion and a literal encrypted credential value. It cannot be used against 211.
- `scripts/loadtest-gateway-pressure.py:66-133` keeps each client's turns serial and reads the API key from `LLM_GATEWAY_API_KEY`; `scripts/loadtest-gateway-pressure.py:170-202` writes aggregate JSON and returns non-zero for failures.
- `scripts/mocks/llm-mock-upstream/server-v3.py:36-85` supports concurrency, token quota, RPM, latency distributions, and counters. Admin profile/state/quota/concurrency endpoints are registered in `scripts/mocks/llm-mock-upstream/server-v3.py:782-800`.
- `cmd/sessionmeta-bench/main.go:109-169` samples with a bounded target, turn range, time window, seed, and excluded internal actors. `cmd/sessionmeta-bench/sampler.go:81-167` checks read-only mode, stratifies by turn count, and samples from `session_bodies_unified`; `cmd/sessionmeta-bench/sampler.go:169-241` limits turns and emits an irreversible session hash. `cmd/sessionmeta-bench/sampler.go:311-329` redacts common PII, bearer tokens, connection strings, file paths, and URL queries.
- `domains/streaming/handler.go:2624-2664` runs tenant preflight before streaming. `domains/streaming/handler.go:2666-2695` runs organization and user preflight with fail-open query errors. `domains/streaming/handler.go:11232-11290` performs completed-side asynchronous three-tier deduction and enqueues failures for retry.
- `maas/deduct_three_tier.go:218-231` applies no-op/default guards. `maas/deduct_three_tier.go:339-431` opens one transaction, checks idempotency, deducts the three layers, commits, and records post-commit metrics. `maas/deduct_three_tier.go:568-654` writes tenant/org/user ledger rows and explicitly degrades when an org or user wallet row is absent.
- `maas/deduct_three_tier_test.go:31-61` requires `TEST_DATABASE_URL` to resolve to a database whose name ends in `_test` before writing fixtures. The campaign must adopt the same fail-closed rule.
- `scripts/deploy-211.sh:17-45` identifies 211 as `192.168.31.211`, blue-green ports 8781/8783, secondary port 8784, and a rollback path. `scripts/deploy-211.sh:352-362` shows the production database name and Redis allocation range. The campaign must not reuse them.
- `tests/stress/CAPACITY_HANDOVER.md:7-13` disclaims the in-process stress gateway as production `cmd/gateway` evidence and records macOS cgroup/taskset limits. `tests/stress/CAPACITY_HANDOVER.md:70-82` requires a real production-harness handoff before capacity claims.
-

## L0 recovery verification

- 2026-12-21T15:01:25Z 的新鲜只读探针发现 211 上 `GWLOAD_L0_20261221` 链已不存在，32→211 生产端口和 211→30 legacy 端口因此暂时可达。
- 按此前 owner 授权的可回滚操作重新执行 `firewall-allowlist.sh apply`，仅恢复 campaign 自有链和 INPUT/OUTPUT/DOCKER-USER 三处带标签跳转。
- 2026-12-21T15:03:33Z 复核通过，四个生产禁止端口、三组旧 mock/provider 端口和全部 campaign 端口均符合门禁，压力请求、真实 provider 调用和生产写入均为 0。
