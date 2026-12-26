# Gateway parallel load-test L0 checkpoint

- Goal: fix three-host topology and execute only L0 isolation/test preparation. User required 192.168.31.32 request client, 192.168.31.30 mock provider host, 192.168.31.211 isolated Docker gateway plus isolated PG/Redis. No pressure traffic.
- Baseline: main HEAD 7eb765129b18be24ee075b42f45e38868ec4393d. Worktree had unrelated quota-fetcher/Ollama changes and notes. Those remain untouched.
- In-scope campaign: docs/测试/04-gateway-parallel-high-pressure-20261221 and plan .planning/2026-12-21-gateway-parallel-load-test-plan.
- Fixes: compose PG/Redis undefined network -> gw-loadtest-core-20261221. Build context ../../.. -> ../../../.. repository root. Gateway mock base -> http://gw-loadtest-egress-proxy:19080. Model marker -> __gwload_20261221__, exact manifest membership guard. Inventory probes all 19080-19091 and current forbidden 443/8781/8783/8784. Added l0_gate.py and cases for client/gateway bypass paths.
- Evidence files: 05-reports/l0-inventory.json, l0-gate.json, l0-command-log.txt, l0-compose-config.txt, model-guard-positive.json, model-guard-negative.txt, l0-report.md. Latest inventory 2026-12-21T07:15:56.055390+00:00. Latest gate status ISOLATION_REMEDIATION_REQUIRED, expected exit 2, blockers L0-ISO-05 (32 reaches 211:443/8783/8784) and L0-ISO-04 (211 reaches 30:8086). Pressure/real-provider/production writes all 0.
- Verification: Python compile PASS, JSON validation PASS, model guard positive exit 0 and normal gpt-4o negative exit 1, compose config PASS exit 0, inventory PASS, gate expected blocked, transient env absent, git diff --check PASS. Browser via localhost HTTP preview PASS. HTML shows topology, unique marker, blocked status. Directory expanded and panel-M jump verified. Local server stopped. Tab marked deliverable.
- Need next: update .acc-task-stop-summary verification from pending to final evidence and rerun bash scripts/task-stop-audit.sh verify. Final response should disclose L0 remains blocked and no services/traffic started. Mention paths and fixes. Do not claim completion of isolation gate.

## Continuation checkpoint
- New automatic continuation turn revalidated current worktree and latest `05-reports/l0-gate.json`. The same two blockers remain. No services or traffic were started.
- Current objective remains to complete L0 isolation and preparation for the fixed topology. Next safe action is to inspect whether 211 has a reversible allowlist mechanism. If none exists, gather authoritative firewall state and determine whether user authorization is required before changing network policy.
- Current files remain uncommitted because the worktree contains unrelated dirty changes. Do not touch those files.
