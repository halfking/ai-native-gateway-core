# MCP governance and analysis tasks

- [x] Task 1: Shared credential verifier and gateway KeyVerifier adapter
- [x] Task 2: Service ACL, metadata, and catalog discovery
- [x] Checkpoint: Governance foundation
- [x] Task 3: Audit dimensions and multidimensional analysis
- [x] Task 4: Analysis endpoint and documentation
- [x] Checkpoint: Analysis
- [x] Checkpoint: Complete

## 三级额度核验轮（2026-12-24 续办）

- [x] 修 reviewer 缺口 1：协议测试未启用钱包预留 → `protocols.py` 现设 `credit_policy=block` 并断言 `wallet_credit_reservations` 3 行
- [x] 修 reviewer 缺口 2：计量测试未区分「余额不足」与「周期超限」→ `metering.py` 按错误前缀区分两种 402
- [x] 修 reviewer 缺口 3：跨网关测试只轮询模型目录 → `peers.py` 现对 peer 发真实计费请求并核对 usage_facts 与三层流水
- [ ] 复跑受影响的定向 Go 测试（maas / admin / cmd/gateway）
- [ ] 复跑前端 pnpm test / typecheck / i18n:check / build
- [ ] 复跑三个被修的 e2e 套件（protocols / metering / peers）取新鲜证据
- [ ] task-stop-audit + .acc-task-stop-summary.md 校验
- [ ] 按 AGENTS 增量收口纪律决定 commit / merge / push（不部署 211）
