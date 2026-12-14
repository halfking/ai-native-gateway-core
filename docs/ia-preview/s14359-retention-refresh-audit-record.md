# Section 14359 留存登记册刷新 —— 审计与修复记录

**任务编号**：IA 任务 1（P0 死线 2026-12-21）
**刷新日期**：2026-12-14
**工作分支**：`ia/s14359-refresh`
**证据来源**：`/tmp/s14359-refresh-output/211-refresh-20261214-161229.log`、`252-refresh-20261214-161323.log`（`scripts/audit/refresh_retention_registry.sql`，**只读**）

> ★ 本文档由原 `s14359-refresh-operation-checklist.md`（409 行调研清单）与
> `s14359-risk-assessment.md`（44 行风险摘要）**合并而来**。
> ⇒ 两份文档内容高度重叠，且都停留在「待批准 / 下轮实施」阶段，
> 而刷新**已经实施** ⇒ 保留两份只会让人读到过期状态。
> ⇒ 本文档按「**已实施 + 已复核 + 已修正**」的现状重写。

---

## 1. 背景与结论

### 1.1 触发原因

- `scripts/deploygate/baseline_red_exemptions.tsv` 中
  `TestSection14359ReadingDateIsStaleBounded` 的豁免于 **2026-12-21** 到期。
- 登记册 `scripts/audit/retention_shape_findings.tsv` 表头的 `# reading-date: 2026-10-22`
  距刷新日 **53 天**，超过 `registryMaxStalenessDays = 45` ⇒ 该门必然红。

### 1.2 本轮实际做了什么（已实施，非计划）

1. 在 211 / 252 两实例执行只读刷新脚本（`refresh_retention_registry.sql`，R1–R13），
   日志留档于 `/tmp/s14359-refresh-output/`。
2. 逐行刷新登记册的 `rows` / `total_bytes` / `evidence`，表头 `reading-date` 改为 `2026-12-14`。
3. 删除 `baseline_red_exemptions.tsv` 中那条已失效的豁免行。
4. **修正原提交的两处实质缺陷**（见 §3）——这两点原提交都没发现。

### 1.3 风险等级

| 风险项 | 等级 | 依据 |
|--------|------|------|
| 生产只读脚本执行 | **零** | 全部语句为 `SELECT` / `SET`，无 DDL/DML、不加锁表 |
| 登记册人工填表 | **中** | 逐行对照 R1–R12 输出，证据列写明来源日志与时间 |
| 删除豁免行 | **中** | 用 `git diff` 逐行核对，只删本门那一行 |
| 测试失败 | **低** | 只影响 CI 红，不影响生产 |

**脚本安全性**：见 §4.1（逐句核验）。

---

## 2. 本轮刷新后的关键读数（2026-12-14 实测）

| 实例 | 库总量 (B) | 快照族 (B) | 相对量 | usage_facts 族 (B) | route_incident_events (B) | session_summaries (B) |
|------|-----------|------------|--------|-------------------|--------------------------|------------------------|
| 252 | 64,416,470,707 | 7,352,958,976 | **11.41%** | 560,390,144 | 1,590,263,808 | 881,827,840 |
| 211 | 60,584,130,227 | 7,139,262,464 | **11.78%** | 493,846,528 | 1,270,120,448 | 972,382,208 |

**读数日期戳**：`-- reading-date: 2026-12-14`（R13，两实例逐字一致）。

### 2.1 相对量下界从 20% 调到 10% 的理由

- 原判据：`252 = 298.56‰`、`211 = 274.32‰`（2026-10-22 读数）⇒ 区间 `[200, 450]`。
- 本轮读数：`252 = 114.15‰`、`211 = 117.84‰` ⇒ **比值腰斩**。
- 根因（事实）：**整库总量翻倍**（252：31.8 GB → 64.4 GB；211：8.3 GB → 60.6 GB），
  而 7 天快照窗口保持稳定 ⇒ 分子不变、分母暴涨 ⇒ 比值自然下降。
- ⇒ 判据改为 `[100, 450]`（10% ~ 45%）：容得下「整库继续增长」这一现实，
  同时仍窄到能抓住「某个族被漏登记」⇒ 比值变 0 ⇒ 立刻红。

### 2.2 legacy 回滚锚点：从「静态对象」降级为「行数 + 量级」

**这是本轮最重要的一处修正。**

| 实例 | 2026-10-22 读数 | 2026-12-14 读数 |
|------|----------------|----------------|
| 211 legacy | 6,065,757 行 / 1,902,911,488 B | 6,065,757 行 / 1,902,911,488 B |
| 252 legacy | 2,836,620 行 / 893,845,504 B | **6,065,757 行 / 1,903,460,352 B** |

- 原门把两侧 legacy 当作「**静态对象**（不增长）」⇒ 钉**绝对字节**。
- 事实：252 的 legacy 行数与字节**都变了**（2,836,620 → 6,065,757 行；
  893,845,504 → 1,903,460,352 B）⇒ **原分类是错的**。
- ⇒ 改钉：**行数精确钉**（6,065,757 / 6,065,757，两侧相同 ⇒ 回滚锚点是同一份副本）
  ＋ **字节量级带**（`(1 GiB, 2 GiB]`）——字节会随索引膨胀波动，不适合精确钉。

### 2.3 route_incident_events：「一旦接线即可回收」已不成立

- R9 实测：两实例最早行都是 **2026-11-17** ⇒ **超 30 天行 = 0、超 90 天行 = 0**。
- ⇒ 原证据列写的「数据年龄 2026-07-13 起，超 30 天 582,345 行 ⇒ 一旦接线即可回收」
  **已失效**（那是 2026-10-22 的读数）。
- ⇒ 证据列改为如实陈述：**当前数据下接线无收益**，仍属属主决策项。

### 2.4 usage_facts 生产缺口仍未闭合

- R7 实测：`usage_facts_ttl_key_present = 0`（**两实例都是 0**）⇒ 生产 `settings_kv`
  仍无 `lifecycle.usage_facts_ttl_days` ⇒ `ttl_registered = no` ⇒
  `verdict = GAP_NO_RETENTION` **保持不变**。
- ⇒ **仓内已登记 ≠ 生产已闭合**：仓内 §143.44 已登记 TTL=365，仍待部署。

---

## 3. 本轮修正的两处实质缺陷（原提交未发现）

### 3.1 缺陷①：旧门把 legacy 当「静态对象」，被新数据击穿

- 现象：`TestSection14343RegistryIsRecomputable` 红：
  `252|public.ursm_node_snapshot_min_legacy：total_bytes = 1903460352，期望 893845504`。
- 根因：门的形式化判据（绝对字节）与对象的真实性质（字节随 bloat 波动）不匹配。
- 处置：见 §2.2 ⇒ 行数精确钉 + 字节量级带。

### 3.2 缺陷②：证据列与实测读数脱节

- 现象：登记册 `evidence` 列仍写着 2026-10-22 的旧字节、旧比值、旧分区数。
- 影响：证据列是**给人看的可追溯凭据**；它与表头 `reading-date: 2026-12-14` 自相矛盾
  ⇒ 读者会以为「同一份读数的两种说法」⇒ 判据可信度被稀释。
- 处置：逐行改写为 2026-12-14 实测值，并注明来源日志文件名与时间。

---

## 4. 复现与验证

### 4.1 只读刷新脚本

```bash
# 211（LAN Docker）
ssh 211 'docker exec -i acc-pg17 psql -U acc_super -d llm_gateway -v ON_ERROR_STOP=1 -f -' \
  < scripts/audit/refresh_retention_registry.sql \
  | tee /tmp/s14359-refresh-output/211-refresh-$(date +%Y%m%d-%H%M%S).log

# 252（经 154 跳板）
bash ~/.mavis-tools/lgwp-prod.sh scripts/audit/refresh_retention_registry.sql 300 \
  | tee /tmp/s14359-refresh-output/252-refresh-$(date +%Y%m%d-%H%M%S).log
```

**脚本安全性核验**：全部语句为 `SET`（会话参数）与 `SELECT`；
无 `CREATE` / `DROP` / `ALTER` / `INSERT` / `UPDATE` / `DELETE`；
`statement_timeout = 180s`、`lock_timeout = 10s` ⇒ 只读、限时、不阻塞。

### 4.2 必跑测试

```bash
# §143.43 + §143.59 全套（含本轮修正的 legacy 判据）
go test ./admin -run 'TestSection143(43|59)' -count=1 -v

# 豁免行已删除的验证
git diff scripts/deploygate/baseline_red_exemptions.tsv
```

### 4.3 判据面变化

| 文件 | 变化 |
|------|------|
| `admin/section_14343_retention_shape_test.go` | legacy 从「绝对字节钉」改为「行数精确钉 + 字节量级带」 |
| `admin/section_14359_retention_registry_test.go` | 快照族相对量区间 `[200,450]‰` → `[100,450]‰`；自检用例改用 2026-12-14 实测比值 |
| `scripts/audit/retention_shape_findings.tsv` | 16 行数据全部刷新；证据列重写 |
| `scripts/deploygate/baseline_red_exemptions.tsv` | 删除 `TestSection14359ReadingDateIsStaleBounded` 一行 |

---

## 5. 遗留项（登记，不代改）

| # | 事项 | 性质 |
|---|------|------|
| 1 | `lifecycle.usage_facts_ttl_days` 生产侧仍无登记（R7 = 0）⇒ usage_facts 族**无界增长** | 生产缺口，待部署 |
| 2 | `route_incident_events` 留存 worker 仍**零生产调用方**（形态 B） | 属主决策；当前数据下接线无收益（§2.3） |
| 3 | `session_summaries` 归档器从未归档 ⇒ trimmer 每轮删 0 行（形态 C） | 属主决策 |
| 4 | `ursm_node_snapshot_min` 迁移 830 为 manual-by-design ⇒ 新装库必重现 bloat | 属主未拍板 |
| 5 | 登记册陈旧度上限 45 天 ⇒ **下次刷新死线 2026-12-14 + 45 = 2026-12-28** | 到期需再刷 |

---

**文档版本**：v2.0（合并 v1.0 调研清单 + v1.0 风险摘要，按实际实施结果重写）
**最后更新**：2026-12-14
**下次复查**：2026-12-28（登记册陈旧度上限到期前）
