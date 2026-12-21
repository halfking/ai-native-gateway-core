# 网关并行高压压测 campaign

- campaign_id: `gateway-parallel-high-pressure-20261221`
- status: `L0_CHECKED_ISOLATION_REMEDIATION_REQUIRED`
- source_plan: `../../../.planning/2026-12-21-gateway-parallel-load-test-plan/gateway-parallel-high-pressure-approval-plan.md`
- model_prefix: `__gwload_20261221__`
- pressure_traffic_started: `false`
- real_provider_calls: `forbidden`
- production_write: `forbidden`

## Fixed topology

| host | role | endpoint | state |
|---|---|---|---|
| current host | control, plan, evidence | local workspace | active |
| 192.168.31.32 | synthetic request client | SSH-prepared runner host | L0 evidence complete, egress blocked |
| 192.168.31.30 | mock provider host | Python mock-v3 on 19080–19091 | L0 evidence complete, not started |
| 192.168.31.211 | isolated gateway stack | dedicated gateway port 18881 | ports checked, egress blocked, stack not started |
| 192.168.31.211 existing stack | read-only session sample source | existing 443/8781/8783/8784 | no test traffic |

## Current gate

L0 may prepare files, inspect resources, reserve names and verify network paths. It must not start the pressure runner, send model requests, change the existing 211 stack, or read raw production session bodies before the read-only role is verified.

## Evidence index

- `05-reports/l0-inventory.json` records the host and port checks.
- `05-reports/l0-gate.json` records the machine-evaluated L0 decision and blockers.
- `05-reports/l0-command-log.txt` records commands and exit codes without secrets.
- `05-reports/l0-compose-config.txt` records the offline compose topology after placeholder scrubbing.
- `05-reports/model-guard-positive.json` and `05-reports/model-guard-negative.txt` record model namespace controls.
- `05-reports/l0-report.md` records the gate decision and open items.
- `03-env-deploy/isolated-stack.env.example` contains placeholders only.
- `03-env-deploy/compose.gateway-isolated.yml` defines the independent 211 stack.
- `03-env-deploy/firewall-check.md` records the read-only host firewall evidence and the two unresolved allowlist blockers.
- `02-test-data/seeds/model-registry.json` is the model-prefix source of truth.
- `runner/model_guard.py` rejects any model outside the campaign prefix.
- `05-reports/l0-report.md` records the current gate result and the reason pressure traffic remains forbidden.
