# Current checkpoint

Goal is to finish the active gateway parallel load-test harness changes. User message supplied AGENTS/project instructions. Existing Ollama integration is already committed and unrelated. Current main/origin HEAD is 06e94975e9 (`fix(load): harden seed reuse validation and key limits`) after another agent committed 9968dd365d and 06e94975e9. Do not touch unrelated untracked `.codex-selfcheck-progress.md`, `tasks/`, `.planning/.active_plan`, `.codex-notes/`.

Current working-tree modifications are only four campaign files:
- `docs/测试/04-gateway-parallel-high-pressure-20261221/runner/campaign_ctl.py`
- `.../runner/mock_pool.py`
- `.../runner/seed_campaign.py`
- `.../runner/test_campaign.py`

Fixes applied locally on top of 06e949:
1. `campaign_ctl.action_env_up` marks mock/config/compose ownership before partial starts, so partial failures are cleaned safely. `action_ci` tracks `env_started` and skips cleanup if env-up did not complete, avoiding teardown of pre-existing resources.
2. Added `step_run_seed(run_id, step_id)` and unique UTC run_id with nanoseconds. `action_run` passes `--run-seed` to every remote load step and records it, preventing request/session id collisions across runs.
3. `mock_pool.action_profile` now supports role `all`, used by campaign reset/rotation code. Previously role all failed because ROLE_PORTS lacked all.
4. `seed_campaign` validates existing provider enabled/manual_disabled and existing credential manual/lifecycle/availability/quota state, validates key detail tenant/alias, normalizes key limits, and uses GET key reveal (credential reveal remains POST). Existing fake test updated to GET. Added key RPM assertion and provider/credential guard test.

Tests already run after changes:
- `python3 -m py_compile docs/测试/04-gateway-parallel-high-pressure-20261221/runner/*.py` passes.
- `python3 -m unittest docs.测试.04-gateway-parallel-high-pressure-20261221.runner.test_campaign -v` passes 36 tests.
- `git diff --check` passes.

Review findings addressed from `/root/review_campaign_runner`:
- default key tier is 12 RPM, seed now already had RPM=600 in 06e949 and current tests assert it.
- provider/credential reuse must be exact and key limits must apply to reused/recovered keys.
- partial mock/compose/config cleanup ownership.
- unique run seed/session IDs.
- role-all mock profile and fault injection handling were already in committed 9968dd, current patch fixes mock_pool endpoint.

Docs currently stale saying 35 tests in:
- `docs/测试/04-gateway-parallel-high-pressure-20261221/01-test-cases/CI-verification.md` lines around 13,70
- `.../INDEX.md` line ~45
- `.../01-test-cases/L1-L7-campaign.md` line ~131
- `.planning/.../progress.md` and `task_plan.md` mention 35 tests.
Need update at least campaign docs to 36 tests and describe unique per-step seed/ownership cleanup if desired. Do not modify generated preflight unless rerunning.

Need next:
1. New context. Inspect `git diff`, update docs counts to 36 and maybe progress/task plan.
2. Run full offline checks, `bash -n runner/campaign.sh`, preflight evidence if appropriate, task-stop audit. Ensure no service/network actions. Check `git status`, staged/untracked separation.
3. Use required `verification-before-completion` skill and task-stop audit as AGENTS requires. Existing `.acc-task-stop-summary.md` may be stale. Update with current baseline 06e949, four modified files + docs, tests, no env startup/traffic.
4. Commit small diff and fast-forward push origin/main. Recheck `git ls-remote` equals HEAD. Do not stage unrelated untracked files.
5. Final Chinese concise, mention fixes/tests, no services/pressure traffic, and disclose unrelated dirty files untouched.
