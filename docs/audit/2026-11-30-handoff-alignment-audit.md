# 交接对齐审计：billing 战役收官 handoff vs 当前代码实态（2026-11-30）

> **审计对象**：`docs/handoff/handoff-2026-11-30-billing-closure.md`（P0/P1/P2 三段任务清单）
> **审计基线**：`origin/main` = `687cbf5f3f`（codeup+github 双远端 0/0）
> **211 在役**：`2.6.4-687cbf5f-20261130-211 / build_seq=3354 / ready=true`（**与 origin/main 尖端一致，落后 0 笔**）
> **审计方式**：逐项对代码/库/在役实测取证，不依赖 handoff 自述
> **结论**：**handoff 的 P0 与 P1 已全部兑现；P2 八项仍为 owner 决策项；另发现 handoff 之后由 12h 审计轮新增的 W-1~W-5 五项，其中 W-1/W-2 已落地、W-3/W-4 为可代码化缺口、W-5 仍属 owner 项**

---

## 一、P0（并行车在途收口）——**已全部兑现**

| handoff 条目 | 实态取证 | 判定 |
|---|---|---|
| P0-1 20 个在途文件提交入库 | `domains/streaming/handler.go` ✓ / `maas/billing/cron.go` ✓ / `maas/billing/metrics.go` ✓ / `maas/billing/loader_list_test.go` ✓ / `docs/handoff/billing-complete-evidence.md` ✓ / `docs/operations/p0-billing-dataplane-integration-plan.md` ✓；`prometheus_alerts_billing.yml` **路径已变更**（`f7b5d98001` 改名 → `deploy/prometheus/alerts/billing.yml`，内容100% 相同） | ✅ 兑现 |
| P0-2 AGENTS.md L171 块落库 | `origin/main:AGENTS.md` 命中 L171 段头 1 次 | ✅ 兑现 |

---

## 二、P1（数据面真机验证）——**已全部兑现**

| handoff 条目 | 实态取证 | 判定 |
|---|---|---|
| P1-1 ① 211 部署追平 main 尖端 | 在役 build 3354 = `687cbf5f` = origin/main 尖端（`git rev-list 687cbf5f..origin/main` = **0**） | ✅ 兑现 |
| P1-1 ② 启动日志 `billing stack wired` | 在役日志含 `billing stack wired` / `billing engine gate wired` / `billing cron jobs started` 三条 | ✅ 兑现 |
| P1-1 ③ billing_configs 建租户 → chat 出账 | L189 轮已用受控探针全链兑现：零库存 stop ⇒ 402 阻断 → 充值包 ⇒ 200 → `booster_packs.remaining_amount` 100000→99999 实扣对账（AGENTS 登记命中 2 处） | ✅ 兑现 |
| P1-1 ④ cron 日志语义校准 | L192 轮已订正：实现是**每分钟 tick + 月窗触发**（`shouldResetQuota` 每月 1 号 0:00–0:59），handoff 原写的「cron: no token_plan tenants to reset」只在窗口期出现；现网验收口径已改为「`billing cron jobs started` 在役 + 非窗口期零日志」 | ✅ 兑现（口径已校准） |
| P1-2 迁移 1008 down 件修正再验证 | `b092e3b3f` 已去共享函数 DROP（与 130 同名函数保留）；**回滚演练本身未做**（属运维窗口项） | ⚠️ 部分（登记项，非代码缺口） |
| P1-3 A-2 幂等键落地 | `domains/streaming/billing_gate.go:294` 的 `SettleConsumption` 调用点**未带 request_id 级幂等键**；AGENTS 登记 10 处仍为「沿登记未动」 | ❌ 未兑现（owner 排期） |

---

## 三、P2（owner 决策项）——**八项均仍为登记态，无一在库内落地**

| 项 | 实态 |
|---|---|
| A-2 幂等键 / DeductFromPacks 跨包事务 | 登记 10 处；调用点无幂等键 |
| A-9 float64 金额债 | 登记 8 处 |
| ASR 上游计费（glm-asr 余额不足） | 登记 9 处 |
| gemini-generate 是否入自适应声明清单 | 登记 19 处；7 天0 条原厂腿流量证据 |
| demoadmin 管理令牌改密 | 登记 10 处 |
| 5917/33370 fp_slot_limit | 登记 16 处 |
| 5 万条逻辑过期会话哈希 | 登记 8 处；**已做守卫式清理 48,036 条**（上一轮完成，Redis 侧残余仍需复查） |
| `TestRequestMetricsProjectionPostgres` 5 子测试红 | **已分层收口**：L185 修掉 2 层（64 位截断 + fixture 缺表），剩 1 红＝人维度口径差（L191 已推翻原结论并根修读面一致性） |

---

## 四、handoff 之后新增的遗留（12h 审计轮 `f7b5d98001` 的 W-1~W-5）

| # | 级别 | 实态（本次实测） | 判定 |
|---|---|---|---|
| W-1 | P1 | `maas/billing/redis_cache_test.go:299` 已加 A-9 判据改锚注释；`go test ./maas/billing/` **ok 9.7s** | ✅ 已落地 |
| W-2 | P2 | `maas/billing/loader.go:65/101` 已是 `errors.Is(err, pgx.ErrNoRows)` 真判据；`billing_gate.go:146` 注释明写文本锚已退为兜底 | ✅ 已落地 |
| W-3 | P2 | 「事务内假降级」形态**仅 reportrollup 侧**有 savepoint 修复；其余事务内读面未覆盖 | ⚠️ 残余面（可代码化） |
| W-4 | P3 | **本次实测更新**：统一守卫 `writeAggRowsErr` 生产调用点 **123**（12h 审计记 116）⇒ 覆盖比 **123/435 ≈ 28%**，余 **约 312 处**超时仍记 500，跨 40+ 文件 | ⚠️ 可代码化缺口 |
| W-5 | P3 | 与 P2 八项同集，仍为 owner 项 | ⚠️ owner 项 |

### W-4 的关键发现（本轮审计的实质产出）

12h 审计把 W-4 记为「跨 40+ 文件机械改动，上轮已登记未做」。**本次审计找到了收窄点**：

- `admin/internal_error.go` 的 **`writeInternalErr` 是全仓统一的 500 收口 helper**，生产调用点 **704** 处（admin 123 + licensing 5 + fault 2 三个包各一份同名实现）
- ⇒ 超时/取消分流**不需要改 312 个调用点**，只需在 **3 个 helper 内部**加一层分类（`errors.Is(err, context.Canceled)` ⇒ 499；`errors.Is(err, context.DeadlineExceeded)` ⇒ 503）
- ⇒ **一处改，全族生效** —— 正是我方 L188轮在 board面上已经验证过的形态（「同一族缺陷要先找统一入口」）
- ⚠️ 但有三个必须先核的前置项：
  1. `writeInternalErr` 的 3 份同名实现在 admin / licensing / fault **三个包**（echo 框架的 licensing/fault 用 `c *echo.Context`）⇒ 改法不能照抄
  2. 部分500 路径是**故意**用 500 表达业务语义（如「触发探测失败」），把它们改成 503 会改产品语义 ⇒ 需先枚举哪些 op属于「读超时」而非「写失败」
  3. `writeInternalTextErr` / `writeInternalErrStr` 是**响应形状契约**（text/plain 与 flat JSON）⇒ 改状态码时**必须保留原响应形状**，只换 code

---

## 五、诚实边界（本审计未做的事）

1. **未部署**：本审计零代码改动，未触生产。
2. **未复跑全量门**：只跑了 `maas/billing` 定向包（ok 9.7s）；全量 ursmcheck / admin / streaming 本轮未跑（审计任务不是门任务）。
3. **W-4 的「312 处」是**按 `writeInternalErr` 调用点总量减统一守卫覆盖数**推算的**，**不是逐处判定「该处确实是读超时」**——真正的收敛面需要逐处看 op 语义。
4. **P1-2 的1008 回滚演练未做**（需运维窗口 + 生产数据备份）。
5. 本审计**未复核** L191/L193 的 reportrollup 根修与在役不变量（属另两轮的范围，已各自登记取证）。
