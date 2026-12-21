# 网关并行高压压测 campaign

- campaign_id: `gateway-parallel-high-pressure-20261221`
- status: `L0_PASS_READY_FOR_ENVIRONMENT`
- source_plan: `../../../.planning/2026-12-21-gateway-parallel-load-test-plan/gateway-parallel-high-pressure-approval-plan.md`
- model_prefix: `__gwload_20261221__`
- pressure_traffic_started: `false`
- real_provider_calls: `forbidden`
- production_write: `forbidden`

## Fixed topology

| host | role | endpoint | state |
|---|---|---|---|
| current host | control, plan, evidence | local workspace | active |
| 192.168.31.32 | synthetic request client | SSH-prepared runner host | campaign PF blocks legacy direct egress, L0 PASS |
| 192.168.31.30 | mock provider host | Python mock-v3 on 19080–19091 | L0 evidence complete, not started |
| 192.168.31.211 | isolated gateway stack | dedicated gateway port 18881 | ports checked, allowlist PASS on 211, stack not started |
| 192.168.31.211 existing stack | read-only session sample source | existing 443/8781/8783/8784 | no test traffic |

## Current gate

L0 is PASS after a privileged, campaign-owned PF anchor on 192.168.31.32 blocks 192.168.31.30:8086/8090/8899. This phase still does not start the pressure runner, send model requests, change the existing 211 stack, or read raw production session bodies. Independent mock, gateway, PG and Redis startup requires a separate environment approval.

## Evidence index

- `05-reports/l0-inventory.json` records the host and port checks.
- `05-reports/l0-gate.json` records the machine-evaluated L0 decision and blockers.
- `05-reports/l0-command-log.txt` records commands and exit codes without secrets.
- `05-reports/l0-compose-config.txt` records the offline compose topology after placeholder scrubbing.
- `05-reports/model-guard-positive.json` and `05-reports/model-guard-negative.txt` record model namespace controls.
- `05-reports/l0-report.md` records the gate decision and open items.
- `05-reports/l0-firewall-allowlist.txt` records the reversible 211 firewall change and before/after state.
- `03-env-deploy/isolated-stack.env.example` contains placeholders only.
- `03-env-deploy/compose.gateway-isolated.yml` defines the independent 211 stack.
- `03-env-deploy/firewall-check.md` records the host firewall evidence, applied allowlist and rollback path.
- `02-test-data/seeds/model-registry.json` is the model-prefix source of truth.
- `runner/model_guard.py` rejects any model outside the campaign prefix.
- `05-reports/l0-report.md` records the PASS gate, client PF anchor and remaining environment-approval boundary.
