# W-3 残余面收口·outbox 尽力而为读面 savepoint 真降级（2026-11-30）

> **轮次背景**: 交接对齐审计（`docs/audit/2026-11-30-handoff-alignment-audit.md`）W-3 登记「事务内假降级形态仅 reportrollup 侧有 savepoint 修复，其余事务内读面未覆盖」。本轮对其残余面做全仓取证扫描，发现并收口第二处实证，订正其余候选为非缺陷。
> **基线**: `ac2303bf98`（双远端一致）
> **范式来源**: `domains/reportrollup/modelnames.go` 的 `resolveModelRawNamesSafe`（L189 合流提交 `9d1fd5b5e2`）——同一形态的既有修法。

---

## 一、残余面取证（17 候选 → 1 真缺陷）

对全仓「事务内失败 → 降级值继续用」形态做结构化扫描（降级注释 × 事务参数 × 后续写三特征交叠），17 个候选逐一核：

| 候选 | 判定 | 依据 |
|---|---|---|
| **telemetry outbox 链**（`lookupProviderName` / `lookupTurnNumber`） | **真缺陷（本轮收口）** | 两函数自陈「Non-fatal fallback」且跑在 `buildRequestCompletedEvent` 的**事务主体**上——失败后同事务全部 25P02 |
| `analysis/projectattr/attributor.go:153` | 排除 | 三级降级链全部 pool 直读，非事务，降级承诺真实成立 |
| `analysis/state_projector.go` | 排除 | 复用 analysis.DB（pgxpool），非事务 |
| `stats/reconciliation.go:584` | 排除 | 递归分窗是控制流不是降级 |
| `reportrollup` 自身 | 已修复 | L189 的 savepoint 范式，本轮仅复用其口径 |
| 其余 12 处（telemetry request_logger fallbackUpdates 等） | 排除 | 磁盘 fallback 是**跨层**兜底非事务内降级；或无事务上下文 |

## 二、缺陷形态（outbox 链）

`buildRequestCompletedEvent`（`domains/hooks/observability/telemetry/client.go`）在外层事务里：

1. `lookupProviderName(tx, …)`：providers 查询失败（瞬时 DB 故障/行硬删）→ **返回 "unknown" 但事务已 aborted**（PG 25P02）
2. `lookupTurnNumber(tx, …)`：再查 → 25P02 → 「降级」turn_no=1——**降级值是被中止状态逼出来的假值**，非语义降级
3. `insertRequestCompletedEvent` → 25P02 → return err → **整个事务回滚**：前面已成功的 `UPDATE usage_ledger_hot`、`UPDATE api_keys`、`insertSessionOpenedEvent` 全部陪葬
4. entry 落磁盘 fallback 等重放——瞬时故障可自愈（最终一致），但平白多一次完整回滚 + 磁盘往返 + 重放延迟；「Non-fatal fallback」的承诺在事务主体上不成立

**为什么不能移出事务**：`lookupTurnNumber` 有读己之写依赖（注释自陈「including the current insert from the same tx」——要数到本事务刚插的行）⇒ savepoint 是保持该依赖同时让降级为真的唯一修法。

## 三、修法（与 reportrollup 同范式同口径）

1. **新文件** `domains/hooks/observability/telemetry/lookup_savepoint.go`：`queryInSavepoint(ctx, q, fn)`——q 是 `pgx.Tx` ⇒ 嵌套 Begin（SAVEPOINT）/ 失败 Rollback（ROLLBACK TO SAVEPOINT）/ 成功 Commit（RELEASE）；q 非 transaction（pool）直接执行。复用包内既有 `execQuerier` 接口，不新造类型。
2. **接线**：`lookupProviderName` 与 `lookupTurnNumber` 的查询体改经 `queryInSavepoint`；降级值语义（"unknown"/1）与日志文案不变。
3. **测试期望同步**：`TestLookupProviderName`（4 子例）、`TestLookupTurnNumber`（5 子例）、`TestUpdateRequestLog_TerminalPathEmitsIdempotentOpened` 补 savepoint 的 Begin/Commit/Rollback 期望序列（pgxmock 的嵌套 tx 即同一 mock 上的 ExpectBegin/ExpectCommit/ExpectRollback）。
4. **录制器补盲区**：`recordingTx.Begin` 覆写——嵌套 Begin（savepoint）返回的也要是包装 tx，否则 savepoint 内的查询绕过 sqlRecorder（该录制器的存在意义正是防「匹配器盲区假绿」，见其文件头教训 17 注释）。

## 四、判据与负控（三条腿全 PASS）

| 判据 | 形态 | 结果 |
|---|---|---|
| `TestLookupSavepoint_DegradedLookupKeepsTxUsable` | **真库正腿**：savepoint 内注入 1/0 除零 → 失败 → 外层事务后续 SELECT/Commit 成功 | PASS（一次性探针库实测） |
| `TestLookupSavepoint_NegativeControl_BareQueryPoisonsTx` | **真库负控**：改造前形态（直查）→ 后续语句必然 25P02，判据钉住该错误码 | PASS——证明修掉的正是这个形态 |
| `TestLookupSavepoint_ProducesSavepointStatements` | **单元腿**（无需 DSN）：savepoint 语句序列形状钉桩（pgxmock） | PASS |
| **摘 savepoint 负控**（直查变异） | 单元腿精确红（`TestLookupProviderName` + 形状判据同红），恢复后 `diff` 逐字还原、复跑绿 | 红→绿确认 |

## 五、门读数

| 门 | 读数 |
|---|---|
| `go build ./...` | EXIT=0 |
| `go test ./domains/hooks/observability/telemetry/ -count=1` | **ok**（全包；含三处期望序列改造后的既有判据全绿） |
| 真库判据（`LLM_GATEWAY_PG_TEST_URL` 门控） | 正腿 PASS / 负控 PASS（一次性探针库 `llm_gw_savepoint_probe`，跑后 DROP、临时口令清除——零残留） |

## 六、诚实边界

1. **outbox 链的严重度定级 P3**（自愈型）：tx 回滚 → 磁盘 fallback → 重放自愈，最终一致无损；本轮修的是「降级承诺为真」与「瞬时故障时的陪葬回滚成本」，非资金/数据正确性级。
2. `lookupProviderName` 的真实失败场景罕见（providers 生产为软删，id 仍在）；高频场景是瞬时 DB 故障——这正是判据注入除零错误而非 ErrNoRows 的原因。
3. savepoint 引入每 lookup 两个额外 ROUND TRIP（SAVEPOINT/RELEASE）——遥测写路径为批量异步（worker flush），非请求热路径，成本可接受；若未来 profiling 显示该链路成为瓶颈，providers 查询可走进程内缓存（本轮不做）。
4. `queryInSavepoint` 只覆盖 telemetry 包内两处调用点；reportrollup 的 `resolveModelRawNamesSafe` 未合并到同一 helper（跨包依赖方向不成立——reportrollup 不应 import telemetry；两处范式一致但各自独立，抽公共包属后续重构决策，登记不实施）。
5. W-3 残余面经本轮全仓扫描后**收敛为已尽**：17 候选中 1 收口、16 排除（各有结构化依据，见 §一）；后续新增「事务内降级」面应直接走 `queryInSavepoint` 范式。
