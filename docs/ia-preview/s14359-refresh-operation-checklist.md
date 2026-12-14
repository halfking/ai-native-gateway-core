# Section 14359 豁免续期前置调研报告

**任务编号**：IA任务1 - P0死线12-21  
**调研日期**：2026-12-14  
**调研人**：quality_ops  
**工作分支**：ia/s14359-refresh

---

## 1. 背景与目标

### 1.1 问题描述
- **豁免到期**：`scripts/deploygate/baseline_red_exemptions.tsv` 第70行豁免将于 2026-12-21 到期
- **测试失败**：`TestSection14359ReadingDateIsStaleBounded` 因 reading-date (2026-10-22) 超过 45 天陈旧度上限而失败
- **当前状态**：豁免已生效 46 天（2026-12-07 记录），距到期仅剩 7 天

### 1.2 调研目标（第一阶段：只读分析）
✅ 读懂测试逻辑，明确校验内容  
✅ 分析刷新脚本，列出操作清单  
✅ 评估风险，确认脚本安全性  
✅ 给出刷新后需同步修改的文件清单和测试清单

---

## 2. 测试文件分析

### 2.1 文件位置
`admin/section_14359_retention_registry_test.go`

### 2.2 测试校验的核心内容

#### 2.2.1 TestSection14359ReadingDateIsStaleBounded（触发豁免的测试）
**校验内容**：检查 reading-date 是否在 45 天陈旧度上限内

**工作原理**：
1. 读取 `scripts/audit/retention_shape_findings.tsv` 文件头的 `# reading-date: YYYY-MM-DD`
2. 解析日期并计算距今天数
3. 断言：`天数 <= registryMaxStalenessDays (45天)`

**失败原因**：
- 当前 reading-date: 2026-10-22
- 今天：2026-12-14
- 陈旧度：53 天 > 45 天上限

#### 2.2.2 其他关键测试

| 测试名 | 校验内容 | 判据来源 |
|--------|---------|---------|
| TestSection14359MagnitudeInBand | 增长族的字节数在量级区间内 | `retention14359GrowingBands` map |
| TestSection14359RatioInBand | 族总量÷库总量的相对量在合理范围 | `retention14359RelativeBands` map |
| TestSection14359GapObjectCoverageIsClosed | 无回收路径的大对象在登记册中 | `retention14359RequiredGapRows` map |
| TestSection14359MechanismStatesAreConsistent | scope 与 mechanism_state 相容 | 决策表逻辑 |

### 2.3 reading-date 在哪

**位置**：`scripts/audit/retention_shape_findings.tsv` 文件头第 4 行  
**格式**：`# reading-date: 2026-10-22`  
**解析函数**：`registryReadingDate(t, raw)` 在测试文件中

### 2.4 随生产变化的字段

登记册中的以下字段会随生产数据变化：

| 字段 | 说明 | 变化原因 |
|------|------|---------|
| **rows** | 对象的行数 | 数据写入/删除、分区到期清理 |
| **total_bytes** | 对象总字节数 | 数据增长、VACUUM、DROP 分区 |
| **db_total_bytes** | 数据库总大小（R11查询） | 整库数据变化 |
| **相对量（千分比）** | 族总量 ÷ 库总量 × 1000 | 分子分母同时变化 |
| **reading-date** | 读数日期戳 | 每次刷新更新到当天 |

**实测数据**（§143.59 文档）：
- 252 快照族：10,193,199,104 B → 9,508,798,464 B（1.5小时内 -6.7%）
- 原因：7天窗口的日分区到期被删

**不变字段**：
- `scope`：对象分类（SNAPSHOT_FAMILY / USAGE_FACTS_FAMILY / RETENTION_GAP_OBJECT 等）
- `mechanism_state`：回收机制状态（NONE / NOT_WIRED / TARGET_EMPTY / NOT_YET_DUE 等）
- `verdict`：由 `ClassifyRetentionShape()` 函数重算，不是人工填写

---

## 3. 刷新脚本分析

### 3.1 文件位置
`scripts/audit/refresh_retention_registry.sql`

### 3.2 脚本安全性评估

#### ✅ 完全只读，零风险
```sql
-- 所有语句均为：
SET statement_timeout = '180s';  -- 会话参数
SET lock_timeout = '10s';        -- 会话参数
SELECT ...;                       -- 只读查询
```

**结论**：
- ❌ 无 DDL（CREATE / DROP / ALTER）
- ❌ 无 DML（INSERT / UPDATE / DELETE）
- ❌ 无锁表操作
- ✅ 所有查询都是 SELECT
- ✅ 不会影响生产数据
- ✅ 不会影响现网服务

**风险等级**：**零风险（只读）**

### 3.3 刷新操作清单

脚本执行 13 个查询（R1-R13），产出数据需人工填入登记册：

| 查询 | 输出内容 | 用途 | 对应登记册行 |
|------|---------|------|-------------|
| R1 | 快照族父表信息 | relkind、行数、字节数 | 252/211 ursm_node_snapshot_min |
| R2 | 快照族 legacy 表 | 迁移回滚锚点行数、字节数 | 252/211 ursm_node_snapshot_min_legacy |
| R3 | 快照族日分区清单 | 分区名、到期时间、字节数 | 各日分区（已过期的可DROP） |
| R4 | usage_facts 族父表 | relkind、行数、字节数 | 252/211 usage_facts |
| R5 | usage_facts 子对象 | 各子表精确行数、字节数 | usage_facts 相关子表 |
| R6 | TTL 键存在性 | settings_kv 中的 lifecycle.*ttl_days 键 | ttl_registered 字段 |
| R7 | usage_facts TTL 键 | 特定键是否存在 | usage_facts ttl_registered |
| R8 | 死元组统计 | n_live_tup、n_dead_tup | 普通表的空间代价 |
| R9 | route_incident_events | 行数、时间范围、超期行数、字节数 | 211/252 route_incident_events |
| R9b | created_at 索引 | 是否有 created_at 首列索引 | route_incident_events 机制前提 |
| R10 | session_summaries | 行数、archived 分布、字节数 | 211/252 session_summaries |
| R11 | 库级总量 + 快照族总量 | 相对量锚点（族÷库） | db_total_bytes 基准行 |
| R12 | 机制存在性 | TTL 键 + session_final_full 键 | mechanism_state 判据 |
| **R13** | **读数日期戳** | **当天日期（上海时区）** | **表头 reading-date 行** |

### 3.4 执行环境与命令

#### 211 环境（LAN Docker）
```bash
ssh 211 'docker exec -i acc-pg17 psql -U acc_super -d llm_gateway -v ON_ERROR_STOP=1 -f -' \
  < scripts/audit/refresh_retention_registry.sql
```

#### 252 环境（经 154 跳板）
```bash
bash ~/.mavis-tools/lgwp-prod.sh scripts/audit/refresh_retention_registry.sql 300
```

---

## 4. 刷新后需同步修改的文件清单

### 4.1 必改文件（P0）

#### 文件1：scripts/audit/retention_shape_findings.tsv
**修改位置**：
- **第4行**：`# reading-date: 2026-10-22` → `# reading-date: 2026-12-XX`（执行当天）
- **数据行**：根据 R1-R12 查询结果，更新所有实例的行数、字节数

**修改方法**：
1. 复制 R13 输出的 `-- reading-date: YYYY-MM-DD` 行到表头第4行
2. 逐行对比查询结果与登记册，更新变化的字段：
   - `rows`：精确行数
   - `total_bytes`：总字节数
   - `db_total_bytes`：R11 查询的库级总量（基准行）

**关键字段映射**：
```
R1 → 252|public.ursm_node_snapshot_min (行: rows_exact, 字节: total_bytes)
R2 → 252|public.ursm_node_snapshot_min_legacy
R4 → 252|public.usage_facts
R9 → 211|public.route_incident_events / 252|public.route_incident_events
R10 → 211|public.session_summaries / 252|public.session_summaries
R11 → 252|__DB_TOTAL__ (基准行), 252|public.ursm_node_snapshot_min (family_bytes)
```

#### 文件2：scripts/deploygate/baseline_red_exemptions.tsv
**修改位置**：**删除第70行**

**第70行内容**：
```tsv
TestSection14359ReadingDateIsStaleBounded	AI会话-IA运维融合	2026-12-21	登记册 reading-date=2026-10-22 越过 registryMaxStalenessDays=45；本轮交付是 web IA/运维中心融合，不连带跑 211/252 留存刷新；计划下轮 scripts/audit/refresh_retention_registry.sql 后删本行
```

**删除时机**：刷新登记册并验证测试通过后

**验证**：
```bash
go test -v -run TestSection14359ReadingDateIsStaleBounded ./admin
```

### 4.2 可选文件（文档类）

#### 文件3：admin/section_14359_retention_registry_test.go
**是否需要修改**：**大概率不需要**

**需要修改的情况**：
- 新增对象需要纳入登记册覆盖面（如新增 GAP_OBJECT）
- 量级区间调整（`retention14359GrowingBands` map）
- 相对量区间调整（`retention14359RelativeBands` map）

**当前情况**：只是刷新数据，不涉及新对象或判据变化 → **无需修改**

---

## 5. 风险评估

### 5.1 刷新脚本风险

| 风险项 | 风险等级 | 评估依据 |
|--------|---------|---------|
| 数据修改风险 | **零** | 脚本只有 SELECT 和 SET（会话参数），无 DML/DDL |
| 锁表风险 | **极低** | lock_timeout=10s，且只读查询不持有写锁 |
| 性能影响 | **低** | statement_timeout=180s，主要是统计查询 |
| 连接生产风险 | **需控制** | 本阶段**禁止连接**，仅分析脚本 |

### 5.2 操作风险

| 操作阶段 | 风险等级 | 缓解措施 |
|---------|---------|---------|
| **阶段1：脚本分析（本轮）** | **零** | 只读文件，不连接生产 |
| **阶段2：执行SQL（下轮）** | **低** | 只读查询，先在 211 测试，再 252 |
| **阶段3：更新登记册** | **中** | 人工填写可能出错 → 需交叉验证 |
| **阶段4：删除豁免** | **中** | 删错行会导致其他豁免失效 → 需精确定位第70行 |
| **阶段5：测试验证** | **低** | 测试失败只是红灯，不影响生产 |

### 5.3 时间窗口风险

**死线压力**：
- 豁免到期：2026-12-21（距今 7 天）
- 建议执行窗口：2026-12-16 ~ 2026-12-19（留 2 天 buffer）

**如果逾期未刷新**：
- TestSection14359ReadingDateIsStaleBounded 变红
- CI 门禁失败
- 需紧急豁免续期或快速刷新

---

## 6. 测试验证清单

### 6.1 刷新后必跑测试（P0）

```bash
# 进入工作目录
cd ~/workspace/ai-native-tools/llm-gateway/llm-gateway-go-orca

# 测试1：reading-date 陈旧度（本次豁免的核心）
go test -v -run TestSection14359ReadingDateIsStaleBounded ./admin

# 测试2：量级区间（确保更新后的字节数仍在合理范围）
go test -v -run TestSection14359MagnitudeInBand ./admin

# 测试3：相对量区间（确保族÷库比值未偏离）
go test -v -run TestSection14359RatioInBand ./admin

# 测试4：覆盖面（确保关键对象仍在册）
go test -v -run TestSection14359GapObjectCoverageIsClosed ./admin

# 测试5：一致性（确保 scope 与 mechanism_state 相容）
go test -v -run TestSection14359MechanismStatesAreConsistent ./admin
```

### 6.2 完整 Section 14359 测试套件

```bash
# 运行所有 14359 相关测试
go test -v -run TestSection14359 ./admin

# 预期结果：全部 PASS，无 FAIL
```

### 6.3 关联测试（P1）

```bash
# Section 14343 测试（登记册决策表重算）
go test -v -run TestSection14343 ./admin

# 预期：逐行重算 verdict，与登记册一致
```

### 6.4 豁免文件验证

```bash
# 确认第70行已删除
sed -n '70p' scripts/deploygate/baseline_red_exemptions.tsv

# 预期输出：不再是 TestSection14359ReadingDateIsStaleBounded 相关内容
```

---

## 7. 执行步骤建议（下轮实施）

### 阶段1：准备（211测试环境）
1. ✅ 确认 211 可访问：`ssh 211 'docker ps | grep acc-pg17'`
2. ✅ 备份当前登记册：`cp scripts/audit/retention_shape_findings.tsv scripts/audit/retention_shape_findings.tsv.backup-$(date +%Y%m%d)`
3. ✅ 创建输出目录：`mkdir -p /tmp/s14359-refresh-output`

### 阶段2：执行SQL（211环境）
```bash
# 执行刷新脚本，输出保存到文件
ssh 211 'docker exec -i acc-pg17 psql -U acc_super -d llm_gateway -v ON_ERROR_STOP=1 -f -' \
  < scripts/audit/refresh_retention_registry.sql \
  | tee /tmp/s14359-refresh-output/211-refresh-$(date +%Y%m%d-%H%M%S).log
```

### 阶段3：执行SQL（252环境）
```bash
# 执行刷新脚本，输出保存到文件
bash ~/.mavis-tools/lgwp-prod.sh scripts/audit/refresh_retention_registry.sql 300 \
  | tee /tmp/s14359-refresh-output/252-refresh-$(date +%Y%m%d-%H%M%S).log
```

### 阶段4：更新登记册
1. 提取 R13 的 reading-date 行，更新到 `retention_shape_findings.tsv` 第4行
2. 逐行对比 R1-R12 输出与登记册，更新变化的 rows、total_bytes 字段
3. 特别注意 R11 的 db_total_bytes（基准行）

### 阶段5：删除豁免
```bash
# 精确删除第70行
sed -i.bak '70d' scripts/deploygate/baseline_red_exemptions.tsv

# 验证删除结果
git diff scripts/deploygate/baseline_red_exemptions.tsv
```

### 阶段6：测试验证
```bash
# 运行完整测试套件
go test -v -run TestSection14359 ./admin

# 检查结果
echo "预期：所有测试 PASS"
```

### 阶段7：提交推送
```bash
git add scripts/audit/retention_shape_findings.tsv
git add scripts/deploygate/baseline_red_exemptions.tsv
git commit -m "chore(ia): refresh Section 14359 retention registry for 2026-12-XX

- Update reading-date from 2026-10-22 to 2026-12-XX
- Refresh rows/total_bytes from 211/252 production
- Remove exemption for TestSection14359ReadingDateIsStaleBounded (baseline_red_exemptions.tsv:70)
- All Section 14359 tests passing

Resolves: P0 deadline 2026-12-21"

git push origin ia/s14359-refresh
```

---

## 8. 交付清单

### 8.1 本阶段交付（只读分析）

✅ **操作清单文档**：`docs/ia-preview/s14359-refresh-operation-checklist.md`（本文件）  
✅ **风险评估**：零风险（脚本只读）  
✅ **文件清单**：2 个必改文件（retention_shape_findings.tsv, baseline_red_exemptions.tsv）  
✅ **测试清单**：6 个必跑测试 + 1 个完整套件

### 8.2 文件路径与行号清单

| 文件 | 路径 | 关键行号 | 操作 |
|------|------|---------|------|
| **登记册** | `scripts/audit/retention_shape_findings.tsv` | 第4行 | 更新 reading-date |
| **登记册** | `scripts/audit/retention_shape_findings.tsv` | 数据行 | 更新 rows、total_bytes |
| **豁免文件** | `scripts/deploygate/baseline_red_exemptions.tsv` | 第70行 | 删除 |
| **测试文件** | `admin/section_14359_retention_registry_test.go` | 全文 | 仅阅读，无需修改 |
| **刷新脚本** | `scripts/audit/refresh_retention_registry.sql` | 全文 | 仅执行，无需修改 |

### 8.3 下轮需要（实施阶段）

⏭️ 老板批准连接 211/252 生产环境  
⏭️ 执行刷新 SQL，获取最新读数  
⏭️ 更新登记册和删除豁免  
⏭️ 运行测试验证  
⏭️ 提交推送代码

---

## 9. 结论

### 9.1 核心发现

1. **脚本安全**：`refresh_retention_registry.sql` 完全只读，零修改风险
2. **操作清晰**：13 个查询（R1-R13）→ 更新登记册 → 删除豁免 → 测试验证
3. **时间紧迫**：距豁免到期仅剩 7 天，建议 12-16 ~ 12-19 执行
4. **测试完整**：5 个核心测试 + 1 个完整套件，覆盖所有判据

### 9.2 风险可控

- ✅ 本阶段（只读分析）零风险
- ✅ 下阶段（执行SQL）低风险（只读查询）
- ⚠️ 人工填写登记册需交叉验证（中风险）
- ⚠️ 删除豁免需精确定位第70行（中风险）

### 9.3 下一步行动

**建议**：
1. 请老板审阅本文档，确认操作清单无误
2. 获批后进入实施阶段（连接生产、执行SQL）
3. 预留 2 天 buffer 应对意外情况

**阻塞项**：
- 需要老板批准连接 211/252 生产环境
- 需要 `~/.mavis-tools/lgwp-prod.sh` 脚本可用（252 跳板）

---

**文档版本**：v1.0  
**最后更新**：2026-12-14  
**下次复查**：实施阶段启动时
