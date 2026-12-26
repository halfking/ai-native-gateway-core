# Gateway parallel load-test L0 PASS checkpoint

- Goal: fix the three-host topology, complete L0 isolation and preparation only, keep pressure traffic stopped. Roles are .32 client, .30 mock, .211 isolated Docker gateway plus isolated PG/Redis. Models use `__gwload_20261221__` only.
- User explicitly authorized a reversible PF rule on .32 and supplied owner credentials. SSH default user on .32 is `xutaohuang`, `sudo` password accepted. Do not print or persist the password.
- Applied `.32` PF anchor `com.apple/gwload-l0-20261221` with only three blocks to `.30:8086/8090/8899`. PF was Disabled, enabled via `pfctl -E`, token `4304295433627701793`. Anchor probes all `ok=0 rc=1`. Rollback is anchor flush then `pfctl -X token`, never flush main PF ruleset.
- Fresh inventory at `2026-12-21T09:20:55.991852+00:00` and gate are PASS. `l0_gate.py` exit 0, blockers none, pressure/real provider/production writes all 0. No services or traffic started.
- Updated reports/index/firewall-check, plan Markdown, task plan/progress, command log, firewall state, and regenerated HTML. Browser verified updated HTML body has PASS, no old blocked sentence, and PF anchor text.
- Remaining work: run final verification and task-stop audit, inspect/stage only campaign files plus `.acc-task-stop-summary.md`, commit, fast-forward push, recheck local/remote HEAD. Leave unrelated Ollama dirty files untouched. Emit browser completion before any non-CUA tool/final reply. Mention environment startup remains separately approval-gated and disclose PF applied as a user-authorized security setting.
