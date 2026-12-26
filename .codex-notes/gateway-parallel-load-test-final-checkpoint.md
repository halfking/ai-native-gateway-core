# Gateway parallel load-test final checkpoint

Window 01a2979a-7454-74a2-ab8a-7f70ec41d6a4. User goal: correct three-host topology and perform only L0 isolation/test preparation. Roles fixed: 192.168.31.32 synthetic client, 192.168.31.30 mock host, 192.168.31.211 isolated Docker gateway plus isolated PG/Redis. All models must use __gwload_20261221__, no pressure traffic.

Work completed and committed
- Campaign artifacts under docs/测试/04-gateway-parallel-high-pressure-20261221/ and plan under .planning/2026-12-21-gateway-parallel-load-test-plan/.
- Prior fixes are in commits e0f987e722/b61e973358 and current main history. Final evidence refresh commit ce9d891ae2, pushed fast-forward to origin/main. Current local/remote HEAD ce9d891ae2ae540cf9914e71267768910872ce62.
- Latest inventory run 2026-12-21T08:03:08.900620Z, repo_head 05a23fa90e before evidence-only commit. Gate status ISOLATION_REMEDIATION_REQUIRED, exit 2 expected, blockers L0-ISO-05 (32 reaches 211:443/8781/8784) and L0-ISO-04 (211 reaches 30:8086). L0-ISO-01 PASS with active 443/8781/8784 and closed reserved 8783. All 16 campaign listeners closed, campaign containers/networks absent, six model prefix guard PASS, normal gpt-4o rejected, side effects pressure/real provider/production write all false.
- Firewall evidence refreshed 2026-12-21T08:03:31Z. 211 root DOCKER-USER empty and no relevant deny rules. 32/30 PF read denied to non-root SSH users. No firewall/routing changes.
- Plan source and HTML updated to current evidence timestamps, commit metadata 05a23fa90e, rendered with am render --no-open --style 80, STE 0 warnings. Fresh browser tab 9 on local HTTP 127.0.0.1:8767 visibly shows commit 05a23fa90e, topology, prefix, and ISOLATION_REMEDIATION_REQUIRED. Need call tab9.markDeliverable() then emit standalone ::browser-complete{title="Verified refreshed L0 plan"} before any non-CUA tool/final.
- Command log includes all fresh checks, including post-merge inventory/gate/firewall, model guard, compose config, py_compile, JSON invariants, and diff check. scripts/verify.sh is absent, so test-campaign structure command is not available and was not invented.
- .acc-task-stop-summary.md is ignored but updated locally. task-stop audit PASS after commit. It records status partial, current HEAD ce9d, no pressure/service start, blockers, and unrelated OmniFree/Ollama dirty files untouched.

Current worktree
- Only unrelated pre-existing tracked domains/autocombo, domains/freeresource, domains/quotafetcher modifications and untracked OmniFree/Ollama notes/tasks remain dirty. Campaign files are clean after ce9d commit. Do not touch unrelated files.
- Local HTTP server session 74789 serves repo on 127.0.0.1:8767 and should be stopped after browser completion if desired. Browser tab 9 is the deliverable tab.

Next steps before final
1. CUA: get existing tab 9, call await tab9.markDeliverable() (now documented), optionally getAXState for confirmation.
2. Emit standalone commentary marker exactly ::browser-complete{title="Verified refreshed L0 plan"}.
3. Stop session 74789 with write_stdin Ctrl-C via functions if needed.
4. Run final non-CUA verification: git status --short --branch, git ls-remote origin refs/heads/main and compare HEAD, `git diff --check` (full may include unrelated pre-existing changes but last run was 0), task-stop audit, inspect l0-gate.json and report. Do not rerun inventory unless necessary because it would change evidence after committed docs.
5. Final answer Chinese, concise. State deliverables and paths, commit/push, exact gate blockers, no services/mock/PG/Redis/runner/model requests/pressure traffic started, and that L0 remains blocked. Mention decision/disclosure: firewall allowlists were not changed because only non-root PF reads on 32/30 and empty DOCKER-USER on 211 were observable, so owner must apply reversible rules. Mention unrelated OmniFree/Ollama dirty files untouched. Include HTML path as absolute link. Do not claim L0 PASS or pressure test completion.
