# Progress Log

## Session: 2026-12-21

### Current Status
- **Phase:** 6 - L0 Execution and Topology Correction
- **L0 status:** complete, environment startup remains approval-gated
- **Started:** 2026-12-21

### Actions Taken
- Preserved the unrelated in-progress Ollama plan in `tasks/plan.md`.
- Created isolated planning directory `.planning/2026-12-21-gateway-parallel-load-test-plan/`.
- Read planning, performance, test-campaign, HTML, and verification skill instructions.
- Inspected existing mock upstreams, stress scripts, k6 scripts, `tests/stress`, session tooling, API-key auth, and three-tier billing code.
- Confirmed the 211 deployment is Docker blue-green and commonly reuses PostgreSQL/Redis, which requires an isolation gate before high-pressure execution.

### Phase 2: Planning & Structure
- **Status:** complete
- Required sections identified: topology, isolation, sanitized session sampling, mock behavior, load profile, billing reconciliation, observability, stop criteria, rollback, evidence, and approval decisions.
- The plan will use 211 only for read-only, sanitized session templates. It will use a separately provisioned test database, Redis namespace, gateway instance, and mock upstreams for execution.

### Phase 3: Implementation
- **Status:** complete for plan artifacts, campaign execution intentionally blocked until approval.
- Companion Markdown and HTML are the only deliverables in this phase.

### Phase 4: Testing & Verification
- **Status:** complete
- `am render --no-open` produced a 13-panel HTML page with STE 0 warnings and no diagram warnings after the flow was changed to top-to-bottom.
- Artifact existence and content checks passed. `git diff --check` passed. No load generation, deployment, browser action, or production write ran.

### Phase 5: Delivery
- **Status:** complete
- Markdown plan: `gateway-parallel-high-pressure-approval-plan.md`.
- HTML approval page: `gateway-parallel-high-pressure-approval.html`.
- Task-stop audit: `bash scripts/task-stop-audit.sh verify .acc-task-stop-summary.md` passes. The in-scope diff check also passes.

### Test Results
| Test | Expected | Actual | Status |
|------|----------|--------|--------|

## Next Step

L0 reports `PASS`. Keep all service startup and pressure traffic blocked until the independent environment-layer approval is recorded.

### Phase 6: L0 Execution and Topology Correction
- **Status:** complete for L0; environment startup remains approval-gated
- Corrected PG/Redis network references and repository build context in `03-env-deploy/compose.gateway-isolated.yml`.
- Changed the campaign-only model namespace to `__gwload_20261221__` in the manifest, runner guard, HTML plan and environment example.
- Changed gateway mock base URL to `http://gw-loadtest-egress-proxy:19080` and documented proxy-only egress.
- Extended `runner/l0_inventory.py` to all mock ports, active 8783 production-slot detection, campaign runtime checks and batched remote probes.
- Added `runner/l0_gate.py` and L0 cases for client and gateway bypass paths.
- Re-ran read-only inventory at `2026-12-21T15:03:33Z` after a 15:01 UTC read found the 211 campaign chain absent. The previously authorized reversible `firewall-allowlist.sh apply` restored the chain, and the fresh L0 evidence was refreshed after the recovery. The current 211 snapshot has 443, 8783 and 8784 listening, with 8781 closed. The gate treats all four production ports as forbidden regardless of slot rotation. Campaign port closure is read from 211 itself, and incomplete remote probes now fail closed.
- `docker compose config` exit 0. Model guard positive exit 0 and normal-model negative exit 1.
- `l0_gate.py` exit 0 with `PASS`. The client PF anchor blocks 32 to 30:8086/8090/8899. The 211 deny chain blocks its legacy egress, and 32 to 211 model ports is blocked. L0-ISO-01 reports the active/closed mix without treating slot rotation as a blocker.
- Saved `l0-inventory.json`, `l0-gate.json`, `l0-command-log.txt`, `l0-compose-config.txt`, model guard outputs and refreshed `l0-report.md`.
- Removed the missing `isolated-stack.env` runtime-file dependency from compose and bound required gateway environment variables explicitly through the protected `--env-file` input. Offline compose validation remains green.
- Read-only firewall inspection at 15:03:33Z confirmed the recovered campaign chain in 211 `INPUT`, `OUTPUT` and `DOCKER-USER`, plus the client PF anchor on 32 with three legacy-port rejects. The final gate is PASS with zero pressure requests, zero real-provider calls and zero production writes. L0-ISO-01 reports active/closed forbidden-port states without false blocking.

### Errors
| Error | Resolution |
|-------|------------|

### Phase 7: Repeatable harness and CI mode (offline validated)

- Added stdlib-only shared guards/plans/summary (`runner/campaign_lib.py`), load runner
  (`runner/load_runner.py`), mock pool controller (`runner/mock_pool.py`), seed helper
  (`runner/seed_campaign.py`), orchestrator (`runner/campaign_ctl.py`), entrypoint
  `runner/campaign.sh` and repo wrapper `scripts/gateway-parallel-verify.sh`.
- Added 17 offline unit tests in `runner/test_campaign.py`; all pass. `py_compile` and
  `bash -n` pass. `campaign_ctl.py preflight --write-evidence` returns PASS; `plan --mode smoke`
  is 3 steps / 120s; `seed_campaign.py plan` is 3 tenants / 6 orgs / 30 users / 60 keys / 72 offers.
- No service was started, no SSH/docker action, no model request and no production write.
  Environment-layer execution still requires owner approval (`GWLOAD_ENV_APPROVED=1`).

### Phase 7 follow-up: verifier gaps closed (offline)

- Gap 1 fixed: `seed_campaign.py` now creates model offers via
  `POST /api/providers/{provider_id}/credentials/{credential_id}/models` (previous
  `/api/providers/{id}/models/` hit the offer force-recover route and returned 400).
  Existing keys (POST 409) are recovered via `GET /api/keys?tenant=&owner=` + `/reveal`;
  fake-http unit test covers 72 offers and 60 recovered keys.
- Gap 2 fixed: full L5 steps now carry explicit `inject` profiles (7 scenarios, including
  `all_bad` = all 12 mock ports `connection_refused`); `action_run` resets all mock roles per
  step, applies injections, and runs L6 soak with a 1800s profile rotation
  (healthy → 500 → 429 → broken_stream → recovery, 12 cycles) without `/admin/reset` so
  counters accumulate; rotation thread errors fail the step.
- Gap 3 fixed: added `runner/reconcile.py` with 11 assertions (request log/session/ledger/
  ghost bill/retry queue/wallet delta/mock aggregate) evaluating PASS/FAIL/UNKNOWN; full
  L7 waits 60s then runs read-only queries through the 211 isolated compose PG, writing
  `reconciliation-input.json` and `reconciliation.json`; `report` renders the assertion table
  and limitations, and UNKNOWN is not collapsed into PASS/FAIL (exit 3).
- Gap 4 fixed: `preflight --live` performs read-only SSH checks for 211 image/compose and
  30/32 python3/curl; `env-up` re-checks L0 and runs the same prerequisite gate before
  starting the mock pool.
- Gap 5 fixed: unapproved `ci` performs preflight/plan only in memory, returns 10 and writes
  no files (verified by a unit test snapshotting `05-reports/`); local modules disable
  bytecode writes on that path. Approved `ci` propagates run/report exit codes including 3.
- Expanded offline suite to 37 tests (all pass); refreshed `preflight.json` (8 local checks)
  and `plan-smoke.json` (steps carry inject/allow_error_classes/rotation/reconcile).
- Verifier follow-up fixed: `reconcile.py` wallet delta SQL now emits plural keys
  (`tenants_delta`/`orgs_delta`/`users_delta`) matching `evaluate()`'s `tier + "_delta"` reads;
  added regression test `test_wallet_delta_sql_keys_match_evaluate` (suite now 38 tests).
- Seed hardening integrated on top: existing provider/credential metadata and credential
  secret are validated before reuse, recovered/new API keys are normalized to
  `rpm=600 / concurrent=100 / tpm=0`, and the keys file stores `api_key_id` with 0600 /
  non-symlink checks; smoke `fault_500_recovery` also maps to the single_provider_500 runtime.
- Environment layer (env-up/seed/run/reconcile against real 211/30/32) remains unexecuted:
  requires explicit owner approval and the 0600 protected env file.

### Phase 8: existing211 target (no gwload env isolation)

- 用户明确要求不做 gwload 环境隔离，直接使用 211 现有测试网关与现有 `llm_gateway` 库；定时任务
  `2026-12-22 06:00 CST` 先跑 smoke 门禁，通过后跑 full L1–L7，发现问题修复验证后重跑。
- `GWLOAD_TARGET=existing211` 分支：`validate_gateway_url` 接受 8781/8783/8784；`mock_base_url`
  改为 `http://192.168.31.30:<port>`；`preflight` 6 项本地检查；`preflight --live` 只读检查
  活跃端口 `/healthz`、`acc-pg17/llm_gateway` 16 个 schema 对象、30/32 Python、32 curl；
  `env-up` 只启动 mock 池并校验管理员登录；`seed` 经 `acc-pg17` 写身份 SQL 后在 32 走管理面
  创建/校验 provider/credential/model offer/key；`psql_json` 走现有库只读查询；`run` 每步动态探测
  211 活跃端口并内联 `GWLOAD_TARGET=existing211`；`env-down` 只停 mock 并删 32 `api_keys.json`。
- 管理面认证改为 `POST /api/auth/token`（密码来自 `~/.llm-gateway-211.env` 的 `DD_ADMIN_PASSWORD`，0600），
  密码/JWT 不打印、不落盘。
- 离线单测新增 11 条 existing211 用例，合计 49 条全绿；`py_compile` 通过。
- 实时只读验证：`existing211 preflight --live` PASS（活跃端口 8783 健康、schema 16/16、Python 3.9.6、
  curl 8.7.1）；管理员登录函数实跑 true；32 `aiohttp=3.13.5`；mock 池 `up_count=0`；网关容器到
  `192.168.31.30:19080` 连接拒绝（仅推断路由可达，实际 mock 连通性待 06:00 启动后实测）。
- 尚未执行：existing211 下 mock 启动、种子写入、真实 smoke/full 压测（由 06:00 定时任务执行）。
