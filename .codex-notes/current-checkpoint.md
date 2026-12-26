# Checkpoint — gateway parallel campaign harness hardening

## Goal
Continue the active gateway parallel high-pressure campaign task. Keep all pressure traffic, campaign services, model requests, and production writes stopped. Deliver a safe repeatable harness only after fresh L0 isolation evidence and offline verification.

## Baseline and unexpected parallel commit
- Workspace `/Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-codex`.
- `main`/`origin/main` advanced automatically to `ea4cc80080adde00fa8e89fea7ab177ec3df0534` (`test(load): add repeatable campaign runner and CI verification modes`) while this turn was running.
- That commit added runner code/docs/tests and included my L0 evidence refresh. Untracked external work remains `.codex-notes/`, `.codex-selfcheck-progress.md`, `.planning/.active_plan`, `tasks/`. Do not stage those.
- Earlier fresh L0 probe at 15:01 found 211 campaign firewall chain absent. Previously authorized reversible `firewall-allowlist.sh apply` restored it. Fresh 15:03:33 inventory/gate PASS, repo_head `5d4a9b798f`, zero pressure/provider/write side effects. HTML browser-use verification passed, then local HTTP server was stopped.

## Fresh verification already passed
- JSON invariants PASS, model guard positive exit 0, normal `gpt-4o` negative exit 1.
- Offline `docker compose config` exit 0, Python/Bash syntax exit 0, `git diff --check` exit 0.
- docs snapshot generator check 1912/1912 and `go test ./scripts/ursmcheck -run 'TestDocsSnapshot' -count=1` PASS 88.592s before runner hardening.
- New harness tests before hardening: 17 unittest PASS, preflight PASS, smoke plan 3 steps/120 seconds, seed plan counts 3/6/30/60/72, unapproved verify exit 10 with no service startup.
- Independent reviewer `/root/review_campaign_runner` found high issues and no code changes.

## Hardening changes currently unstaged
Files modified by this turn include `docs/测试/04-gateway-parallel-high-pressure-20261221/runner/mock_pool.py`, `campaign_ctl.py`, and CI verification doc. Changes applied:
- `mock_pool.action_down` now `cd /tmp/gwload-mock-20261221` before PID lookup/removal.
- `campaign_ctl` added `SCENARIO_INJECTIONS`, healthy profile reset, scenario fault mapping for L5, `wait_reconcile_window`, fresh `refresh_l0_gate` before env startup, Compose config check in preflight.
- Added `cleanup_environment` with flags for compose/mock/key/config ownership, remote config/source cleanup, and cleanup status handling.
- `action_env_up` now runs fresh L0 and ownership probes before mock startup, rejects existing campaign mocks/config/containers, tracks ownership, cleans only owned resources on errors.
- `action_env_down` uses cleanup helper. `action_ci` always cleans in finally and propagates cleanup failures.
- L7 records `WAITED_RECONCILE_WINDOW` and sleeps planned duration.
- CI doc says preflight has 8 local checks and env-up re-runs read-only L0 before starting mock.

## Remaining reviewer findings to fix
1. `runner/l0_inventory.py` remote_tcp treats missing remote `nc` as usable because `_probe` can pass and `probe_ok` only rejects 124. Add explicit `command -v nc` requirement and fail-closed probe metadata. This is high isolation risk.
2. Add tests for hardening. Existing 17 tests lack teardown path, scenario fault mapping, L7 wait, max request, and fresh-L0/cleanup behavior. Add targeted unittest methods with `unittest.mock.patch`.
3. Inspect `seed_campaign` secret/key reuse and `campaign_ctl` cleanup semantics after patches. Reviewer noted `action_down` fixed, cleanup gaps fixed in progress, L5 injection and L7 fixed in progress, preflight static gate fixed by env-up fresh L0.
4. Re-run `python3 -m py_compile runner/*.py`, `bash -n`, `python3 -m unittest runner/test_campaign.py`, preflight/plan/seed/unapproved verify, docs snapshot check, `go test ./scripts/ursmcheck -run 'TestDocsSnapshot'`, `git diff --check`.
5. Run code reviewer again after fixes. Fix any remaining HIGH/MEDIUM findings.
6. Update `.acc-task-stop-summary.md` to include current unstaged hardening files and external untracked entries, run `bash scripts/task-stop-audit.sh verify .acc-task-stop-summary.md`.
7. Stage only campaign harness/docs files. Do not stage `.codex-notes`, `.codex-selfcheck-progress.md`, `.planning/.active_plan`, `tasks`.
8. Commit/push only after tests and review. Compare `git rev-parse HEAD` to `git ls-remote origin refs/heads/main`. Re-run final checks after any parallel origin advance.

## Safety boundaries
- Do not start mock pool, isolated compose, PG, Redis, runner or model requests. `verify` without approval must remain exit 10.
- Campaign firewall chain and client PF anchor are intentionally active. No production deployment or production writes.
- Final answer Chinese, concise, disclose unexpected parallel commit, fresh L0 recovery, no services/traffic, tests, pushed commit, and external untouched work.
