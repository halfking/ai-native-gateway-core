# Handoff：billing 战役收官审计 与 下一步任务清单（2026-11-30 00:xx）

## 交接快照

| 项 | 值 |
|---|---|
| main 尖端 | 95af38164（codeup+github 双远端推平，rev-list 0/0） |
| 211 在役 | 2.6.4-87531a86 build 3349（ready，含迁移 1008 四表在役） |
| 在役落后 main | 13 笔（全为 docs/gates/审计修正，非测试 Go 源码增量沿常核对） |
| 工作树 | 20 个未提交文件＝并行车 billing 在途（P0 Task 3 + P1 Tasks 4-6），归其车道收口 |
| 本会话产物 | L166（接线包 A-1~A-8+迁移1008 五点投递+Admin API）→ L167 续（SetupStack+冒烟双缺陷）→ 门禁资产 3 笔 → 审计晚轮 b092e3b3f |

---

## 一、审计结论（本轮「审计→修正→推送」的交付面）

对 L166/门禁资产 3 笔与 billing 交互面做 20 项逐点审计，**发现 4 项真问题并当轮修复**（b092e3b3f，已推平）：

1. **环境依赖判据 ×2**：`cache_test.go` / `redis_cache_test.go` 的「死端口」假设用 16379——本机 acc-dev-redis 恰监听 16379 ⇒ 判据恒假红。改 `127.0.0.1:0`（拨号必败）。
2. **1008 down 件无条件 DROP 共享触发器函数**：`update_updated_at_column()` 与域迁移 130 同名同体在用，回滚会拆掉 130 的地基（42883）。去 DROP 留注释；embeddata 副本同步。（并行车 e669d0fb0 登记 owner 项，本轮落实）
3. **注释虚报 ×2**（自查扩散 e669d0fb0 登记的 A-7 同族）：A-7 头注释声称「归并进月度累计」但降级分支只退回本批值；SettleConsumption「原子性由实现方保证」但 DBPackManager 跨包非事务。均改注释如实描述现状+局限+登记彻底修法。
4. **streaming messages goldens ×4**：af7604d41（tool_choice 对象形态）已随 build 3349 上役但 golden 判据未跟——两车道各登记未修的 `TestUpstreamBodiesUnchanged` 4 红当轮收口（仅改 *messages* 4 个 golden；chat/responses 出站保持字符串形态正确不动）。

**门读数**：build/vet EXIT=0；maas/billing ok（含在途文件）；domains/streaming 全量 ok 108.8s（预存 4 红清零）；admin ok 104.9s；cmd/gateway ok 47.0s；AGENTS 三门＋锚点门绿。

---

## 二、下一步任务（按优先级）

### P0 — 并行车在途收口（不归本会话代办，交接给其车道）

1. **billing P0 Task 3 + P1 Tasks 4-6 的 20 个在途文件提交入库**（`domains/streaming/handler.go` 数据面接线、`maas/billing/cron.go/metrics.go/loader_list_test.go`、`prometheus_alerts_billing.yml`、3 份 handoff 证据文档、`p0-billing-dataplane-integration-plan.md`）。代码已 build/test 绿（本会话审计点 16/18 实测），差收口提交。
2. **收口提交须把 AGENTS.md 的 L171 块一并落库**（现工作树未提交状态；L174/L173/L172 已在其车道提交）。

### P1 — billing 数据面真机验证（随下次部署）

1. **211 部署追平 main 尖端**（含 SetupStack 全组件装配 b092e3b3f 前身 7de5dbd56 + 并行车数据面接线）。部署后验收：
   - 启动日志 `billing stack wired`（l2_redis/quota/packs 三字段）＝全组件装配生效
   - `/api/admin/billing/modes` 三模式 Available=true（super_admin JWT）
   - billing_configs 建一条租户配置 → `/v1/chat/completions` 正常出账（新旧双计费体系并存验证：旧 maas.Service 继续工作）
   - cron 日志：`billing cron: no token_plan tenants to reset`（空跑正常）
2. **迁移 1008 down 件修正的再验证**：本会话去掉了共享函数 DROP——下次如有回滚演练，确认 130 的触发器不受影响。
3. **A-2 幂等键落地**：`SettleConsumption` 契约要求调用方持 request_id 级幂等——数据面接线真正启用 booster_pack 扣减前必须先做（owner 排期）。

### P2 — 登记沿办（owner 决策项）

| 项 | 来源 | 状态 |
|---|---|---|
| A-2 幂等键 / DeductFromPacks 跨包事务 | e669d0fb0 | 接线期增强，quota manager 需「读-改-写归并」接口 |
| A-9 float64 金额债 | 12h 审计 | 沿登记 |
| ASR 上游计费（glm-asr 余额不足） | L165 | 运营充值/重排映射 |
| gemini-generate 是否入自适应声明清单 | L167 | 7 天无业务流量，无实测依据 |
| demoadmin 管理令牌是否改密 | L165⑥ | 无状态 JWT 不可单独吊销 |
| 5917/33370 fp_slot_limit | L163 | 6h 降档 4 次全 slotless，暂不动 |
| 5 万条逻辑过期会话哈希滞留 Redis | L169 | 独立运维清理项 |
| `TestRequestMetricsProjectionPostgres` 5 子测试红 | L168 | 上游 V2 重写钳制决策未同步判据，非本族 |

### 观察项（不需要动作，窗口复查）

- `tool_choice … valid object` 应继续为 0（L170②；本会话已把 goldens 对齐，防判据层噪音）
- prompt_injection 检测记录写入失败率保持 0（L165④ 修后）
- family 扫描错 / `All providers unavailable` / panic 保持 0

---

## 三、经验教训（本轮新增）

1. **「死端口」判据要写 port 0**：任何「假设无监听」的判据在共享开发机上都会撞真实服务（16379=acc-dev-redis 实证）。`127.0.0.1:0` 是唯一不依赖环境巧合的注入形态。
2. **注释虚报与代码虚报同罪**：A-7 头注释描述了没实现的「归并」逻辑——注释里描述的机制必须在代码里存在，否则就是给人读的假合约。审计要既查代码也查注释。
3. **已在役的修复必须收口判据**：af7604d41 上线 6 小时后 goldens 仍红，两车道各登记「预存非我引入」而没人修——「非我引入」不是「不用修」；判据与在役行为对齐后才轮到下一批人干净地跑门。
4. **共享函数不能被迁移 down 无条件 DROP**：`CREATE OR REPLACE` 的共享函数归第一个创建者管 down，其余使用方只写注释指向（130 down 已是正确先例）。

---

**生成时间**：2026-11-30 00:xx
**双远端**：codeup+github @ 95af38164（0/0 推平）
**在役**：211 build 3349（87531a86）
