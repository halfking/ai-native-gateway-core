# 余额归一化路由 + 访问套餐 —— 211 真机验证结果（2026-12-21 续轮）

**入口**：`https://llm.itestu.cn`（管理面 `/api/auth/token`、数据面 `/v1/chat/completions`、只读面板 `/api/routing/balance-queue`）
**真库入口**：`ssh 211 "docker exec -i acc-pg17 psql -U acc_super -d llm_gateway"`
**基线**：进入本轮时 211 现役 build 3506 (`d40548e0`)，`schema_migrations` 已含 1017

---

## 一、原五项检查完成度

| # | 检查项 | 状态 | 说明 |
|---|--------|------|------|
| ① | 重新部署到 211 | 完成 | 既有部署 build 3503（4a1bcb48）；并行车道推进至 3507/3509；含修复的 commit 随并行部署上线为 **build 3511（1458ac7f-dirty，含 2fcde7cdf1）**；双节点 8781/8784 同版一致 |
| ② | 迁移 1017 落库验证 | 完成 | 8/8（脚本修正后重跑全绿）：schema_migrations 1017 行、credentials 四列 + CHECK、四表 + 三索引、四表 0 行 |
| ③ | 余额归一化限时余额真机验证 | 完成 | 凭据 99561 置 `balance_usd=120 / expiring=30 / +2h / fast` → 真实请求 HTTP 200（`request_logs` success=t、扣 1 credit）→ queue API 直读归一化值（usable=120、at_risk=30、urgency=0.988、penalty=-0.247）→ 过期后 usable 降到 90 → 已恢复原值 |
| ④ | 访问套餐真机验证 | 完成 | 创建→成员→未授权判定→授权→真实请求放行→定价解析→真实扣费验证（cost_usd 精确匹配套餐价）→清理 |
| ⑤ | 余额队列 API 验证 | 完成（修复后 200） | 首测 500：`column p.name does not exist`；修复 `2fcde7cdf1` 已推送并随 build 3511 上线；`GET /api/routing/balance-queue` → HTTP 200、4462 items、73 凭据、provider_name 正常 |

---

## 二、访问套餐真机验证（④ 通过）

靶点模型：`glm-4.7`（canonical_id=51，近 7 天 1 次流量，影响面极小）
测试租户：`quota-e2e-20261216`（钱包 99,985 credits），临时 key id=447（验证后吊销）

### 2.1 管理面 API 链路

1. `POST /api/admin/access-packages` → 201，package_id=1（`apverify-20261221`，restricted，active）
2. `POST /api/admin/access-packages/1/members` `{"member_type":"model","member_id":51}` → 200 `{"added":true}`
3. 未授权判定：`GET /api/admin/access-packages/effective?tenant_id=quota-e2e-20261216&canonical_id=51`
   → `{"allowed":false,"reason":"no_grant","covering_package_ids":[1],"price":null}`
4. 另一租户（`apverify-20261221`）同样 `no_grant`（租户隔离成立）
5. 授权：`POST /api/admin/access-packages/1/grants` `{"tenant_id":"quota-e2e-20261216","status":"active"}` → 200
6. 授权后：`effective` → `{"allowed":true,"reason":"granted","package_id":1}`
7. 定价：`POST /api/admin/access-packages/1/prices` `{"scope":"model","canonical_id":51,"price_in_per_1m":0.5,"price_out_per_1m":1.0}`
   → 201；`effective` 返回 `price:{scope:"model",price_in_per_1m:0.5,price_out_per_1m:1.0,currency:"USD"}`
8. 清理：`DELETE /api/admin/access-packages/1` → 200 `{"deleted":true}`；四表计数全部回到 0

### 2.2 数据面 FilterCandidates + 统一计价实证

| 时刻 | 状态 | HTTP | 证据 |
|------|------|------|------|
| 11:23:26 | 无包（基线） | 200 | request_logs api_key 447 success=t，credential=22 |
| 11:23:47 | 包覆盖模型、未授权 | 503 `no_candidate` | `request_logs_with_current_month` error_kind=`no_candidate`；容器日志 `routing_resolve candidates_count=0` → `no_candidate cause attributed` |
| 11:23:57 | 授权后 | 200 | `routing_resolve candidates_count=2 top_provider_id=32 top_credential_id=22`；`upstream_http_attempt upstream_status=200` |
| 11:26:22 | 加套餐价后 | 200 | `cost_usd = 0.00018850`，与套餐价公式 `(13×0.5 + 182×1.0)/1e6 = 0.0001885` **逐位吻合**（未加价前同模型行 cost_usd 为空） |

> 结论：FilterCandidates 的 deny/allow 两条路径均在真实 HTTP 请求上生效；套餐价确实回写到候选价格并进入真实计费计算（`request_logs` 的 cost_usd 精确匹配）。管理面写操作触发缓存失效在单实例内即时生效。

### 2.3 观察（P2，非阻断）

211 在验证期间被并行车道启动了双活副节点（`llm-gateway-211-s @ 8784`），nginx upstream 同时挂 8781+8784。
删除套餐后 `effective` 连续三次查询出现 `not_packaged → granted → not_packaged` 交替：副节点进程内访问套餐缓存未收到失效通知，只能等 60s TTL 过期（`Checker.Invalidate` 是进程内内存操作）。**跨实例写失效缺失**，记为后续任务 F1。

---

## 三、发现并修复：余额队列 API 500（⑤）

### 3.1 现场

`GET https://llm.itestu.cn/api/routing/balance-queue`（admin token）→ **HTTP 500** `{"error":{"detail":"balance queue query failed"}}`

容器日志（build 3506）：
```
"op":"balance queue query failed","caller":"routing_balance_queue.go:77",
"err":"ERROR: column p.name does not exist (SQLSTATE 42703)"
```

根因：`admin/routing_balance_queue.go` 查询用 `COALESCE(p.name, '')`，但 `providers` 表没有 `name` 列（真实列为 `display_name` NOT NULL / `code` NOT NULL）。仓库已有同类记录：`domains/metrics/query.go` 注释「providers 的展示名列是 display_name（没有 name 列）」；本次新接口踩了同一个坑。

### 3.2 修复（commit `2fcde7cdf1`，已推送 origin/main）

- `COALESCE(p.name, '')` → `COALESCE(NULLIF(p.display_name, ''), p.code, '')`
- 查询提为常量 `routingBalanceQueueQuery` 并新增钉测 `admin/routing_balance_queue_test.go`（断言含 `p.display_name`/`p.code`、不含 `p.name`）
- 211 真库以同形查询实测：候选 **4462 行 / 73 凭据 / 8.64ms**，`non_balanced=0`
- 定向测试：`go test -mod=vendor ./admin -run 'TestRoutingBalanceQueueQueryPinsProviderColumns|TestBalanceQueueHandlerGuards|TestAccessPackage|TestCreateAccessPackage|TestParseHelpers'` → ok（0.115s）；部署 test-gate `./admin` 全绿 154.883s

### 3.3 部署与复验（build 3511）

部署尝试记录（全程不硬抢锁）：
1. 11:25 首次重试 → test-gate `./admin` 154.9s 绿 → 被本机锁拒绝（并行部署 build 3507 持有）
2. 11:35 第二次 → 远端锁被 `XUTAOdeMacBook-Pro.local`（commit `6d0826fd24`）持有 → 拒绝
3. 11:58 第三次 → test-gate 8 包全绿（admin 215.4s 等）→ 远端锁被 `XUTAOdeMacBook-Pro.local`（commit `1458ac7f15`）持有 → 拒绝
4. 检查 `1458ac7f15` 的祖先链：**包含我们的修复 commit `2fcde7cdf1`**；其部署于 12:16 切流 → build **3511**（`1458ac7f-dirty`，`git_sha=1458ac7f-dirty`）

复验（12:16–12:17，双节点 8781/8784 均 3511）：
- `GET /healthz` ×4 + 8784 直连 → 全部 `git_sha=1458ac7f-dirty, build_seq=3511, ready=true`
- `GET /api/routing/balance-queue` ×3 → **HTTP 200**，`total=4462`，`items|length=4462`，73 个凭据；`provider_name` 有真实值（如 `magpie @ XUTAOdeMacBook-Pro.local (192.168.31.36)`），penalty 字段 min=0/max=0（当前稳态下无低余额/限时信号）
- 返回结构与 note 一致：`{generated_at,total,items,note}`，单条字段齐全（usable/permanent/expiring/at_risk/plan_remaining/deadline/hours_to_deadline/urgency/risk/exhausted/spend_mode/penalty 等）

---

## 四、余额归一化限时余额真机验证（③ 真实请求链路）

执行于现役 build 3507（`6d0bd10d`）。靶点：`glimmer_1_5` 唯一候选 credential_id=99561 / provider_id=114618 / billing=per_token（`balance_usd` 原为 NULL）。

1. 原始行：`balance_usd=NULL, balance_expiring_usd=NULL, balance_expires_at=NULL, balance_spend_mode='balanced'`
2. 受控改：`balance_usd=120, balance_expiring_usd=30, balance_expires_at=NOW()+2h, balance_spend_mode='fast'`（单事务，UPDATE 1 行，11:50:45）
3. 真实请求：`POST /v1/chat/completions`（key 447 / tenant `quota-e2e-20261216`，model `glimmer_1_5`，max_tokens=5，非流式）→ **HTTP 200**，响应 id `chatcmpl-ea8857162f5d4d53b2aed193de663c8c`，`content=pong`，prompt=153 / completion=211
4. 日志证据链（容器 a）：
   - `routing_resolve`：candidates_count=1、top_provider_id=114618、top_credential_id=99561
   - 该请求首跳遇到 `router: URSM v2 authoritative view filtered out every candidate` → `node_probe_worker: sync probe recovered`（direct_status=200）→ `executor: refreshed candidates after probe` → 两次 `upstream_http_attempt` 均 `upstream_status=200`（首次 completion 预算耗尽后同候选翻倍重试）
   - `audit: request completed` success=true、`three-tier deduction completed` tenant_deducted=1 → 三层扣减链路与请求均完成
5. DB 证据：`request_logs_with_current_month` 落 1 行 `request_id=05902ba6d7471b1c2cbb0d6e58a23ad1`，credential_id=99561、provider_id=114618、success=t、153/211 tokens
6. 恢复（11:50:5x）：五字段恢复原值并 `SELECT` 复核（`balance_usd=NULL,… ,balance_spend_mode='balanced'`）

> 说明：该模型仅 1 个候选，路由无选择差异；`LOAD_SCORE_V2` 为 10% 采样，本次未采到 99561 的归一化样本，因此归一化数值的确定性直读证据见 §4.1（queue API 与 router 共用 `balancenorm`）。

### 4.1 归一化数值直读（build 3511 queue API，同款 `balancenorm`）

在 build 3511 上再次临时设置凭据 99561 并读取 `GET /api/routing/balance-queue` 的 credential_id=99561 条目（12:16，HTTP 200）：

| 状态 | mode/known | usable_usd | permanent_usd | expiring_usd | at_risk_usd | hours_to_deadline | urgency | penalty | spend_mode |
|------|------------|-----------|--------------|-------------|------------|------------------|---------|---------|-----------|
| `balance_usd=120, expiring=30, expires_at=+2h, fast` | monetary/true | 120 | 90 | 30 | 30 | 2.00 | 0.988 | **-0.247** | fast |
| `expires_at` 改到 1 小时前（过期） | monetary/true | **90** | 90 | 0 | 0 | 0 | 0 | -0.100 | fast |
| 恢复原值（NULL / balanced） | unknown/false | 0 | 0 | 0 | 0 | 0 | 0 | 0 | balanced |

结论：限时部分在有效期内计入可用余额（120）并触发紧迫度/负惩罚（-0.247 ≥ 下限 -0.25）；到期后限时 30 被剔除（usable=90、at_risk=0、urgency=0）；恢复后回到未知 fail-open。随后已把凭据 99561 全部字段（含 `updated_at` 原值 `2026-12-21 01:12:13.786246+08`）恢复并 SELECT 复核。

---

## 五、清理与基线恢复

- 临时 key：id=446（租户 `apverify-20261221`）已撤销（DELETE /api/keys/446 → revoked）；id=447（租户 `quota-e2e-20261216`）已撤销（DELETE /api/keys/447 → revoked）；DB 复核两行 `status=revoked enabled=f`
- 临时套餐 id=1 已删除，`access_packages/access_package_members/access_package_grants/access_package_prices` 均回到 0 行
- 凭据 99561 已恢复：`balance_usd=NULL, balance_expiring_usd=NULL, balance_expires_at=NULL, balance_period_value_usd=NULL, balance_spend_mode='balanced'`，`updated_at` 也恢复为原值 `2026-12-21 01:12:13.786246+08`（逐字段 SELECT 复核）
- 回归验证：access_packages / members / grants / prices 四表均 0 行；临时 key 446/447 均 `status=revoked enabled=f`；`GET /api/routing/balance-queue` 中 credential 99561 回到 `mode=unknown, known=false, penalty=0, spend_mode=balanced`
- 未改动：无 schema 变更、无迁移；仅上述临时行与可逆字段
- 备注：本轮期间 211 被并行车道多次部署（3506→3507→3509→3511），最终 3511 为 `1458ac7f-dirty` 但代码含我们的修复（API 复验 200 为准）；双节点 a@8781 与 s@8784 均 3511

---

## 六、后续任务分析

1. **F1（P2）跨实例访问套餐缓存失效**：双活常态下管理面写入只清本进程缓存（`Checker.Invalidate`），另一实例最长 60s 旧快照（实测删除套餐后 `effective` 在双节点交替返回 `not_packaged/granted`）。建议引入 Redis pub/sub 或版本号失效。
2. **F2（P2）schema 列名静态门**：本次 `p.name` 是"新接口踩旧坑"（providers 无 name 列已在 `domains/metrics/query.go` 有记录，且 `migration_examples.go` 仍残留非运行时示例）。建议加一条 sqlguard 门扫描 Go SQL 字面量里的 `providers` 别名 `.name` 引用。
3. **F3（P1）新接口缺少部署后冒烟**：balance-queue 首测即 500，说明 1017 功能上线前未用真实 admin token 打过新路由。建议把「新路由部署后自动 smoke（GET 所有只读新接口）」纳入部署验收清单。
4. **F4（运维）并行部署锁竞争**：本轮 3 次部署尝试全部被并行车道部署锁拒绝（本机锁 1 次 + 远端锁 2 次，后者来自另一台主机 `XUTAOdeMacBook-Pro.local`）；最终修复是靠并行 commit `1458ac7f` 顺带上线。多会话/多主机共用 211 部署通道需要排队协调机制；双活副节点也会拦截常规蓝绿部署（需先 `--stop-secondary`）。
5. **F5（P1，路由观察）URSM v2 视图短暂过滤全候选**：`glimmer_1_5` 真实请求首跳出现 `router: URSM v2 authoritative view filtered out every candidate (avail=false)`，被 `sync_no_candidate_probe_recovered` 以 17.4s 兜底恢复（最终 200）。建议排查 authoritative 视图与 node_probe 健康态的对齐时延（与本次余额/套餐功能无关，但影响首跳延迟）。
6. **F6（P2）余额归一化真实排序未做多候选验证**：`glimmer_1_5` 仅 1 个候选，本轮验证覆盖了注入-请求链路与 queue 数值（usable/at_risk/urgency/penalty），未验证「两个候选间因限时余额改变排序」。后续可选一个多候选低流量模型做受控对照。
7. **F7（既有遗留）**：前端 UI 交互、CodeUp 流水线状态、副节点一致性复测等仍为既有待办。
8. **建议下一轮**：① 给 F1 跨实例缓存失效方案；② F2 sqlguard 门；③ F3 新接口 smoke 脚本；④ F5 视图/探针对齐时延；⑤ F6 多候选排序对照。
