# Campaign runner review checkpoint

Window: 01a29929-d5aa-78e2-a2f2-79de39e42953
Goal: review commit ea4cc80080 gateway parallel high-pressure campaign runner for parent /root. User task is the repository AGENTS/project-doc continuation. No code edits made by reviewer.

Verified
- `python3 -m unittest -v docs/测试/04-gateway-parallel-high-pressure-20261221/runner/test_campaign.py` passed all 17 tests in 0.353s.
- Commit adds campaign_ctl.py, campaign_lib.py, load_runner.py, mock_pool.py, seed_campaign.py, test_campaign.py, campaign.sh, gateway-parallel-verify.sh plus docs/evidence.
- Deterministic proof via monkeypatch: mock_pool.action_down first SSH command is `if [ -f pid-19080 ] ...` and does not contain REMOTE_DIR, while action_up stores pid files under `/tmp/gwload-mock-20261221`. Teardown leaves mock processes running.

Findings sent to parent /root
1. HIGH teardown bug at mock_pool.py:172-186. action_down omits `cd /tmp/gwload-mock-20261221`, so it cannot find pid files or stop mocks.
2. HIGH cleanup gaps in campaign_ctl.py: action_env_down (385-397) ignores compose_down/mock result and returns key-file removal rc. action_ci (610-620) enters finally only after action_env_up success. env-up failures or health timeout leave started mocks/stack. action_env_up also raises on degraded mock/compose failure without cleanup.
3. HIGH full L5 fault matrix not injected. campaign_lib PHASES L5 scenarios have inject=None. campaign_ctl.apply_step_mock_profile only handles explicit inject and healthy/reset scenarios, so single_provider_500, slow, rate_429, quota_exhausted, all_bad, broken_stream, recovery run stale/healthy profiles.
4. HIGH isolation freshness. campaign_ctl.preflight only trusts static l0-gate.json PASS (around 214-238), with no fresh inventory/firewall probe. We observed chain disappear after PASS, reopening paths. Later preflight could still pass and allow env-up after approval while production paths are open.
5. Medium L7 convergence step clients=0 is immediately marked SKIPPED without 60s wait/reconcile.
6. Medium preflight only token-scans compose, never runs docker compose config despite docs claim.
7. Medium max_requests checked per session, so one session can exceed cap by multiple turns.

Next: parent should acknowledge/fix HIGH findings before accepting commit. No further tools in this window.
