# Task Plan: Gateway Parallel High-Pressure Campaign

## Goal
Produce an approval-ready Markdown and HTML plan for a long-duration, high-pressure gateway campaign that uses mock clients and mock providers, isolates all state from 211 production, and proves routing, sessions, and three-tier billing attribution before any execution.

## Next Step
L0 已通过。等待独立环境层审批后再启动 mock、独立 gateway、PG 或 Redis。没有该审批，不启动任何服务或压力流量。

## Current Phase
Phase 6

## Phases

### Phase 1: Requirements & Discovery
- [x] Understand user intent
- [x] Identify constraints
- [x] Document in findings.md
- **Status:** complete

### Phase 2: Planning & Structure
- [x] Define approach
- [x] Create project structure
- **Status:** complete

### Phase 3: Implementation
- [ ] Execute the campaign
- [x] Write the plan before any execution
- **Status:** skipped by approval gate

### Phase 4: Testing & Verification
- [x] Verify plan structure and render output
- [x] Document that no load test or deployment ran
- **Status:** complete

### Phase 5: Delivery
- [x] Review outputs
- [x] Deliver Markdown and HTML paths
- **Status:** complete

### Phase 6: L0 Execution and Topology Correction
- [x] Correct the three-host topology and egress path
- [x] Enforce a unique campaign-only model marker
- [x] Run read-only host, port, runtime and model namespace checks
- [x] Validate the isolated compose file offline without starting services
- [x] Save inventory, command log, gate result and L0 report
- [x] Apply and re-verify client and gateway firewall/egress allowlists
- **Status:** complete for L0; environment startup remains approval-gated


### Phase 7: Repeatable harness and CI mode
- [x] Add campaign library, load runner, mock pool controller, seed helper and orchestrator
- [x] Add offline unit tests and preflight/plan evidence
- [x] Document SMOKE/CI/FULL modes and approval gates
- [x] Fix seed model-offer route and add 409 key recovery
- [x] Wire L5 fault injections, L6 soak rotation and L7 read-only reconciliation
- [x] Add live preflight prerequisites and env-up prechecks
- [x] Make unapproved `ci` return 10 without writing any files
- [ ] Execute environment layer (requires owner approval)
- **Status:** harness complete offline (38 tests); execution approval-gated

## Decisions Made
| Decision | Rationale |
|----------|-----------|
| Plan only until approval | The campaign is high pressure and must not touch 211 production before isolation and go/no-go approval. |
| Mock providers and synthetic clients only | Prevents vendor spend and keeps traffic deterministic. |
| Billing correctness is a reconciliation gate | Existing code proves completed-side deductions, while request-preflight blocking is not implemented. |
| Fixed topology | 192.168.31.32 is the request client, 192.168.31.30 is the mock host, and 192.168.31.211 carries only the isolated Docker gateway and test data services. |
| Campaign-only model namespace | All six test models use `__gwload_20261221__`; the guard rejects normal or unlisted model names before any send. |
| Proxy-only mock egress | The gateway uses `gw-loadtest-egress-proxy`; direct gateway-to-192.168.31.30 access is forbidden. |

## Errors Encountered
| Error | Resolution |
|-------|------------|
| `scripts/run-gateway-loadtest.sh` contains TODO run paths | Define an executable runner contract, evidence schema, and stop conditions in the plan instead of invoking the wrapper. |
| Compose PG/Redis referenced undefined `gw-loadtest-net-20261221` | Point both services to the defined `gw-loadtest-core-20261221` network and verify with `docker compose config`. |
| Compose build context resolved to `docs` | Change context to `../../../..` so the isolated gateway builds from the repository root. |
| 211 active gateway slot was on 8783 rather than stale 8781 | Add 8783 to the forbidden production-port inventory and reserve 8781/8783/8784 together. |
| L0 found direct paths on 32 and 211 | Apply only campaign-owned, reversible egress rules, rerun probes, and keep service startup approval-gated. |
