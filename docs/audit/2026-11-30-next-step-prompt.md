# 下一步执行提示词（billing 战役收官后的接力起点）

> **生成时间**：2026-11-30
> **对齐依据**：`docs/audit/2026-11-30-handoff-alignment-audit.md`（handoff vs 代码实态逐项审计）
> **当前坐标**：`origin/main` = `687cbf5f3f`（双远端 0/0）｜211 在役 = build 3354 = `687cbf5f`（**与尖端一致，落后 0 笔**）
> **上游已交付**：handoff 的 P0（20 在途文件收口）与 P1（部署追平 + 真机出账探针）**全部兑现**；12h 审计轮 W-1/W-2 已落地

---

## 复制以下整段作为新会话的用户指令

```text
接手 llm-gateway-go 的 billing 战役收尾任务。已完成交接对齐审计（docs/audit/2026-11-30-handoff-alignment-audit.md）：
handoff 的 P0/P1 已全部兑现，P2 八项是 owner 决策项（W-5）。本轮请聚焦**唯一可代码化的技术缺口 W-4**：

【W-4 现状（审计实测，非估算结论）】
- 聚合读面超时/客户端取消被记成 500：统一守卫 admin/aggregate_read_guard.go 的 writeAggRowsErr 已做分流
  （取消⇒499、超时⇒503），覆盖 123 个生产调用点。
- 但 admin/internal_error.go 的 writeInternalErr 是全仓统一的 500 收口 helper，生产调用点 704 处
  （admin 123 + licensing 5 + fault 2，三包各一份同名实现），它们**不做**超时/取消分流
  ⇒ 约 312 处「读超时被记 500」仍未收口。
- ⇒ 收窄点：**不需要逐个改 312 处**，只需在这 3 个 helper 内部加一层分类即可全族生效
  （errors.Is(err, context.Canceled) ⇒ 499；errors.Is(err, context.DeadlineExceeded) ⇒ 503；
  其余保持 500）。

【必须先做的三步前置核查（不要跳过）】
1. 三个 helper 的形态不同：admin 版签名是 (w http.ResponseWriter, op string, err error)；
   licensing/fault 版是 (c *echo.Context, op string, err error) error（echo 框架）⇒ 改法不能照抄。
2. 逐处判定 op 语义：部分 500 是**故意**表达业务失败（如「触发探测失败」「创建任务失败」），
   把它们改成 503 会改产品语义 ⇒ 需要一份「哪些 op 属于读超时/取消」的清单，不要一刀切。
3. writeInternalTextErr（text/plain 形状）与 writeInternalErrStr（flat {"error":…} 形状）
   的**响应形状是端点契约** ⇒ 改状态码时必须保留原形状，只换 code。

【执行要求（沿本仓既有纪律）】
- 判据要覆盖「分类正确」＋「**响应形状未被破坏**」＋「**故意 500 的业务路径未被误改**」三类；
- 必须有**负控**：摘掉分类分支 ⇒ 判据精确红；恢复后 cp＋diff -q 逐字一致且绿；
- 门读数：go build ./... ＋ go vet ./admin/ ./licensing/ ./fault/ ＋ go test ./admin/ 全量
  ＋ 相关包 ＋ 全量 scripts/ursmcheck（EXIT=0）；
- 沿 L194 纪律：**门读数必须在 rebase 后的终态树上复做**（提交树编译红的历史教训）；
- 落笔前 fetch复核 AGENTS.md 主档最高号，**撞号按「后登者让号」**（沿 L116/L157/L171/L176/L185/L192 七次先例）；
- 共享树纪律：只 stage 自己的文件；若并行车道在同一文件在途，**让行观察**而非抢做。

【不要做的事】
- 不要动 P2 八项 owner 决策项（A-2 幂等键 / A-9 float64 / ASR 上游计费 / gemini 声明清单 /
  demoadmin 改密 / 5917·33370 fp_slot_limit / 5 万过期会话哈希 / reportrollup 人维度口径）——
  这些等 owner 裁决，本轮只登记不实施；
- 不要做 1008 down 件回滚演练（属运维窗口 + 生产备份）；
- 不要动 L191/L193 已收口的 reportrollup 读面一致性根修与投影64 位根修（已各自取证在役）。

【交付物】
1. W-4 的分层修法（一处改全族生效的三处 helper 改动）＋ 判据 ＋ 负控 ＋ 门读数；
2. AGENTS.md 新轮块（取号遵守撞号纪律）＋ 双远端推平；
3. 一份诚实边界清单（哪些 500 路径**故意不改**、W-4 收敛后残余面多少）。

【开工前必做的事实核查（不要凭 handoff 自述）】
- git fetch origin main；git log --oneline -3；git status（共享树可能脏）；
- ssh 211 读在役 healthz（确认 build 与 git_sha）；
- go test ./maas/billing/ -count=1（确认基线绿）。
```

---

## 备选路线（按价值排序，供 owner 改选）

| 优先级 | 路线 | 价值 | 风险 | 归属 |
|---|---|---|---|---|
| **A（默认）** | **W-4 全族收口**（`writeInternalErr` ×3 处 helper 加分类） | 高：一处改全族生效，直接消掉「读超时被记 500」的污染面 | 低-中：需逐处判 op 语义，避免把业务 500 改掉 | 技术可直接做 |
| B | W-3 残余面（事务内假降级只覆盖 reportrollup，其余事务内读面未覆盖） | 中：另一类「假降级」形态 | 中：需逐读面判断是否该有 savepoint | 技术可直接做 |
| C | A-2 幂等键落地（`SettleConsumption` 调用点持 request_id 级幂等） | 高：booster_pack 真实启用扣减的前置条件 | 中：涉及扣款语义，须先定幂等键的存储与去重口径 | **owner 排期**（handoff P1-3 明写「owner 排期」） |
| D | 5 万过期会话哈希清理的**残余复查**（已清 48,036 条，Redis 侧是否还有逻辑过期哈希） | 中：只占内存 | 低（只读复查）⇒ 若有残留再做守卫式清理 | 需 owner 授权生产写 |
| E | 1008 down 件回滚演练 | 中：验证共享函数 DROP 已去除后的回滚安全 | 高：需运维窗口 + 生产备份 | **运维窗口项** |

---

## 一句话交接

**billing 战役的代码面已收口**（P0 在途入库、P1 部署追平且真机出账已实证、211 在役与 origin/main 尖端一致 0 笔落后）；**下一步不该再动 billing**，而应转向**跨端点的读面超时语义收口（W-4）**——它是被 handoff 与 12h 审计连续两轮登记、且本次审计证明「可一处改全族生效」的唯一技术缺口。
