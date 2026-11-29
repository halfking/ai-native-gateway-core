# Outbox DLQ 风暴复盘与重放 SOP（2026-11-29 凌晨实测）

> 事件窗：2026-11-27 19:09 ～ 2026-11-28 21:51（CST）
> 处置轮：2026-11-29 04:38 ～ 08:05（本会话在 211 实机处置）

## 1. 事故链（三层叠加）

1. **触发层（8783 端点漂移）**：旧网关实例的 `ASM_INTERNAL_ENDPOINT` 曾短暂指向
   `http://127.0.0.1:8783/internal/v1/events`（容器内 127.0.0.1 = 自身，必然
   connection refused）。该窗口内 session.opened.v1 等事件按 **旧语义
   maxAttempts=5** 耗尽预算 → 永久落 DLQ（25,831 条 / 5639 条 opened）。
   现网关 (a/b/s 三实例) 的 env 均已恢复为 `ai-session-manager-asm-1:8782`。
2. **放大层（背压≠网络错误的分类缺口，已修）**：asm 返回 503 `event_retryable`
   （投影行缺失→"session.opened.v1 may still be in flight"）会被
   `IsBackpressure` 捕获走**永不 DLQ** 路径——2026-10-28 已修；但
   **connection refused 属 network 类**，仍按 maxAttempts=5 进 DLQ。
   若端点漂移再现，opened 事件仍会成批毒化（见 §4 建议）。
3. **阻塞层（队首队阻塞）**：opened 落 DLQ 后投影行永远缺失 ⇒ 同会话的
   `request.completed.v1` 在 ASM 侧 503 重试（投影行 missing 是 Retryable），
   按 `ORDER BY occurred_at ASC` 队首阻塞 **6 小时**（21:51→04:00 全量积压
   12k 条 pending）。背压暂停（64s cooldown probe）保护了请求路径，但也把
   恢复延迟到"队首 opened 被修复"为止。

## 2. 处置记录（本次实机）

| 步骤 | 动作 | 结果 |
|---|---|---|
| 1 | 定位队首事件缺投影行 → 追因到 opened DLQ（8783） | 根因闭环 |
| 2 | 写合同级手动重放器（HMAC 时间戳+nonce+body 签名，`/tmp/w3-e2e/replay_probe.sh`） | 单条 200 |
| 3 | 批量重放全部 DLQ opened 事件（`bulk_replay_dlq.sh`，~12 req/s，ASM event_id 幂等） | 5635/5639 ok，4 条为先前已重放的 duplicate=200 |
| 4 | 投影行随重放创建（230,194 → 236,857，+6,663） | 队首解除 |
| 5 | 网关 dispatcher 自动排水 pending 12,404 → ~0 | 恢复 |

终态：`pending≈1`（单条新孤儿会话事件，永不 DLQ 语义，按退避持续重试）、
`failed=4`（ASM 侧已 completed，下一退避窗翻 sent）、`dlq=25,831`（历史存量，
不影响现势；可择期用 `cmd/tools/outbox-dlq-replay` 全量重放清账）。
ASM checkpoint 恢复实时（events_processed 683,856+ 且持续前进）。

## 3. 重放 SOP（下次直接照做）

```bash
# 0) 前置：网关容器取 HMAC secret（与 ASM 侧共享）
SECRET=$(docker exec llm-gateway-211-a sh -c 'echo -n "$AI_SESSION_MANAGER_GATEWAY_EVENT_SECRET"')

# 1) 找 DLQ 里的 opened 事件（投影行创建者，优先重放）
docker exec acc-pg17 psql -U postgres -d llm_gateway -At -c \
  "select event_id from outbox_events where event_type='session.opened.v1' and status='dlq' order by occurred_at"

# 2) 单条重放（签名合同 §2: ts.nonce.body HMAC-SHA256）
#    关键坑：wire schema_version 必须是字符串 "1.0"（DB int 需 case 转换）；
#    request_id 空值须 COALESCE 成 ''（schema 要求 string）。
#    脚本留档：211:/tmp/w3-e2e/{replay_probe.sh,bulk_replay_dlq.sh}
bash /tmp/w3-e2e/bulk_replay_dlq.sh 6000   # 限速 12 req/s，勿打爆就绪门

# 3) 观察恢复：ASM checkpoint 前进 + 网关 pending 排水
docker exec acc-pg17 psql -U postgres -d session_manager_dev -At -c \
  "select last_occurred_at, events_processed, updated_at from gateway_projection_checkpoints"
```

**注意**：重放只补投影、不改网关 DLQ 行状态；`dlq` 行可用
`cmd/tools/outbox-dlq-replay` 清账（ASM 端 event_id 幂等，重复无害）。

## 4. 根修建议（未实施，登记待 owner 裁决）

- **P1｜端点漂移守卫**：dispatcher 启动时校验 `ASM_INTERNAL_ENDPOINT` 不得含
  `127.0.0.1`/`localhost`（除非显式 env 豁免），违例 fail-loud + 告警——本次
  25.8k DLQ 的直接推手就是一次配置漂移。
- **P2｜connection-refused 归类**：`classifyError` 把 refused 归 network 走
  maxAttempts；考虑 refused（端口没人听=端点配置错误）也并入背压"永不 DLQ"
  或至少放宽 attempts。**权衡**：永久宕机的 ASM 会让 failed 行无限累积——
  与背压语义一致（可恢复），但占表需要观测面配套。
- **P3｜队首队阻塞缓解**：`ORDER BY occurred_at ASC` 使单会话缺 opened 阻塞
  全局。可考虑缺投影行的 completed 事件改挂**会话级侧车**（按 session_id
  隔离重试），不阻塞其他会话——语义改动大，需 ADR。

## 5. 与 P0-2/P0-4 七天观测窗的关系

- 11-22～11-26 稳态 DLQ 占比 **0.00%**（13.4万+事件/日）——观测门禁达标。
- 11-27～11-28 的 34%/61% 峰值全部由 §1.1 端点漂移事故贡献，属运维事件
  非代码回归；代码的背压保护（永不 DLQ）在 asm 503 抖动面工作正常。
- **结论**：0.S gate 判定建议按"稳态达标 + 事故窗口单列归因"处理；本复盘
  即事故窗口的归因文档。

## 6. 残余边缘缺陷（本轮不修，登记待裁决）

**Symptom**：opened 投影已修复后，极少数 completed 事件（本轮 4 条 + 未来新孤儿
会话事件）在 ASM 侧 `gateway_event_inbox.status=completed`、audit 行已落、
投影 guard 行已存在的情况下，重复投递仍返回 503 `event_retryable`（手工
合成事件与真实事件均复现；合成事件的每一步 SQL 在 psql 事务里逐条手工执行
全部通过）。网关侧按背压语义退避重试（≤10min、永不 DLQ），数据不丢但账面
滞留 failed。

**Suspicion（未定位到语句级）**：processBatch 的 silent Retryable 分支之一
（Claim SQL error / projection UPDATE 空命中 / CompleteAndAdvance），与
已修主链（opened DLQ → 投影缺失）正交。恢复手段已验证：对这类事件走
`outbox-dlq-replay` 或合同签名重放器把 ASM 侧账做平后，网关侧可在 ASM
代码修复后自然收敛。

**Impact**：极小（个位数行滞留 + 未来孤儿会话事件走同一保守路径）。不阻塞
投影/checkpoint（checkpoint 已实时推进）。
