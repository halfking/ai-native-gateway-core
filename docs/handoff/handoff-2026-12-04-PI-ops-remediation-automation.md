# Handoff: PI 运维动作自动化（2026-12-04）

**分支**：`feat/pi-ops-remediation`（基于 origin/main，8 笔提交）
**主题**：落地 handoff-2026-12-04-PI-analysis-operations.md §6.1「运维流程自动化」——
PI 分析产出的高置信度运维动作可一键应用、可回滚、可自动应用（默认关）。

---

## 一、决定性前提（实测订正原 handoff 的错误前提）

原 handoff 声称「LLM 生成 credential_demote / disable_node 建议、只是需手工执行」。

**实测证伪**（211 生产，`error_analysis_results` 近 30 天 76 条）：

| 断言 | 实测 |
|------|------|
| `rule_adjustment` 承载运维动作 | **100% 是 JSON null**（76/76） |
| `fix_plan.auto_actions` 有动作 | **100% 为空** |
| `credential_demote`/`disable_node` 在哪 | 只在 `suggested_fix` **散文**里（给运维读的文字），结构化字段从未出现过 |

⇒ 「自动执行高置信度建议」此前无从谈起：**不存在可执行的结构化建议**。
本轮必须先补产出面，再补执行面。

---

## 二、交付物（三层，缺一不可）

### 2.1 产出面：analyzer 产出结构化 ops_actions

| 文件 | 内容 |
|------|------|
| `domains/promptinjection/error_analyzer.go` | 输出契约新增 `fix_plan.ops_actions` 槽位 + 5 条硬约束（id 必须来自取证材料真实编号、单点偶发不给、动作闭集只有两种、不许殃及健康凭据、改权重/配额走 manual_steps） |
| `domains/promptinjection/error_analyzer_harvest.go` | `opsActionKeys` 别名通道（顶层与 fix_plan 双路收取）、`FixPlan.OpsActions` 字段、与 rule_adjustment **分字段**（不同表/白名单/回滚语义） |

### 2.2 执行面：admin 执行器（零 schema 变更）

| 文件 | 内容 |
|------|------|
| `admin/pi_ops_remediation.go` | 归一化（多形状识别、未识别计数）、白名单闭集、置信度硬门 0.90、目标存在性校验（幻觉 id ⇒ 整事务回滚）、旧值快照、revert 逐字段恢复、恢复时长**上限** 72h；非正值（`<= 0`）回落默认 2h，区间 `(0,1)` 原样透传（**无下限夹取**）
   ★ 2026-12-04 订正：原写「夹取 1..72h」—— 实测 `admin/pi_ops_remediation.go:244,247,250` 只有
   `<= 0 → 2.0` 的回落与 `> 72 → 72` 的上限，**没有下限夹取**、业务/驱动错误分流（422/500） |
| `admin/pi_ops_remediation_worker.go` | 状态存 `metadata->'ops_remediation'`（971 的 JSONB 列全仓零写入方 ⇒ **零迁移**；jsonb_set 只覆盖自己的键）、`apply-ops`/`revert-ops` HTTP 端点、自动应用 worker（默认关） |
| `admin/pi_analysis_handler.go` | 路由分发表 ＋2 臂（apply-ops / revert-ops，均过超管闸） |

**关键安全设计**：
- `disable_node` **不允许自动执行**：完整禁用语义（该 provider 下全部凭据 manual_disabled
  + URSM v2 同步 + 候选缓存失效）只有 `PATCH /api/admin/providers/{id}/enable` 才有；
  自动通道只写得到 PG 一列 ⇒ 会留下「PG 禁用 / URSM 可用」分裂态。
  它经 apply-ops 也只会跳过并记日志——**永远走人工**。
- `credential_demote` 自带恢复时间（默认 2h，夹取 1..72h）⇒ 到点自愈，不是永久摘除；
  `availability_state='cooling'` 由路由候选实时读 ⇒ 无需清缓存。
- 两本账分开：规则类用 `auto_applied/applied_actions`（979），运维类用 `metadata.ops_remediation`。

### 2.3 调度面：自动应用 worker（默认关）

| 文件 | 内容 |
|------|------|
| `settings/pi_analysis_specs.go` | 4 个旋钮：`ops_auto_apply_enabled`（默认 false，Dangerous 级）、`min_confidence`（0.90，只能调高）、`max_per_round`（3，硬顶 10）、`interval_minutes`（5） |
| `cmd/gateway/pi_agent_init.go` | `loadPIOpsRemediationConfig` 热读 |
| `cmd/gateway/main.go` | pi-analysis 注册点后装配 worker |

---

## 三、测试与变异自证

**门**：`admin/pi_ops_remediation_test.go`（9 道门，每道正控+负控，负控走判据本体）。

**变异自证 10/10 全红在预期判据上**：

| 变异 | 攻击点 | 结果 |
|------|--------|------|
| M1 | 白名单放行 drop_table/exec | KILLED（门1） |
| M2 | 置信度门 0.90→0.0 | KILLED（门3） |
| M3 | 恢复时长上限摘除 | KILLED（门2） |
| M4 | disable_node 允许自动 | KILLED（门7） |
| M5 | 状态写回 0 行检查改恒假（可编译） | KILLED（门9） |
| M6 | 设置夹取硬门摘除 | KILLED（门8） |
| M7 | id 非正校验摘除 | KILLED（门1） |
| M8 | 已禁用凭据也被改 | KILLED（只动可用凭据） |
| M9 | notReverted 汇总中止摘除 | **首轮存活** ⇒ 补 disable_node 失败臂后 KILLED（门6） |
| M10 | 候选 SQL 幂等谓词删除 | KILLED（SQL 源码契约门） |

> M9 首轮存活是真缺口：当时只有 demote 的 0 行失败臂，`notReverted` 清单路径
> （disable_node 恢复不了）没有专属门 ⇒ 判据被短接门仍绿。补臂后红。
> M5 首轮脚本报「编译失败」不算数 ⇒ 改成 `n < 0`（可编译但恒假）重跑才算。

**回归验证**：
- `go build` / `go vet` 四包 EXIT=0；改动文件 gofmt 净。
- 双树对照：admin 包两个既有红项（`TestNoInternalErrorEchoIn500Responses`、
  `TestCanonicalReadPointRegistryCoversEveryMentionedFile`）在分支点 `71dbce6c6`
  干净树上**同红同名单** ⇒ 上游既有，非本轮引入。
- `domains/promptinjection`、`settings`、`admin`（含本轮门）全绿；`cmd/gateway` ok。

---

## 四、事故登记：工作树被并行车清空（自伤+并发复合）

**事实**：wt-ops-remediation 工作树在 9 笔提交全部完成、测试全绿之后、
**提交之前**被并行车道清空（`git worktree prune` + 分支消失），未提交改动全部丢失。

**挽回**：/tmp 变异备份脚本恰好持有两个核心新文件的字节级副本
（`pi_ops_remediation.go` / `pi_ops_remediation_worker.go`——变异脚本每次变异前
都独立备份），其余 7 处编辑按上下文逐字重放。重建后 rebase origin/main 零冲突，
全部测试与 10/10 变异自证在新树复跑通过。

**教训**（与 LESSONS L310 块⑦同款，再次实证）：
- **改完一个逻辑单元立刻提交**——「等测试全绿再一起提」在共享多车道环境是拿全部工作赌并行车不动树；
- 变异脚本的独立备份习惯意外成了恢复源——临时件在提交前不要清。

---

## 五、运维手册

`docs/operations/pi-remediation-runbook.md` 重写（+180/−97）：初版三处事实错误
逐条订正（rule_adjustment 真相、节点禁用真实端点与列名、验证 SQL），
新增 apply-ops/revert-ops 用法、自动应用开关、错误码排查表、修订依据对照表（§九）。

---

## 六、下一轮入口

1. **合入 review**：~~8 笔在 `feat/pi-ops-remediation`，未部署~~ → **已合入 main**（`ac31f480e`
   `Merge feat/pi-ops-remediation: PI 分析运维动作自动执行器（默认关）`，11 files / +2446 / −102；
   `git merge-base --is-ancestor ac31f480e HEAD` = YES）★ 2026-12-04 订正
2. **211 实测**：部署后观察 `pi_ops_remediation: round completed` 日志 +
   新分析结果里 `ops_actions` 是否开始出现（需要新错误进来重新分析才会产出）。
3. **是否打开自动应用**：owner 口径（`pi_analysis.ops_auto_apply_enabled`，默认关）。
4. **前端**：管理面 PI 详情页加「应用运维动作 / 回滚」按钮（读 `metadata.ops_remediation`）。
5. **disable_node 的自动语义**（如 owner 真要）：需要把 URSM v2 同步注入执行器
   （依赖从 handler 层下沉），本轮有意不做。

---

## 七、本 handoff 未做 / 边界（如实）

- 零 schema 变更、零部署、零生产写。
- 未动原 handoff 文档本身（历史快照保持原样，订正记录在本文件 §一 与 runbook §九）。
- 未实现 ingress 429 收集扩展（原 handoff §4.3，属另一轮）。
- 自动应用只覆盖 `credential_demote`；`disable_node` 有意排除（安全边界，见 §2.2）。
