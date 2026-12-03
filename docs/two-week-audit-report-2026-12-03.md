# 双周审计报告（2026-11-20 至 2026-12-03）

## 执行摘要

**审计时间**：2026-12-03 16:30  
**审计范围**：最近14天的代码变更、文档更新、分支管理、worktree 清理  
**执行状态**：进行中

## 一、已完成阶段

### 1.1 代码同步与编译测试 ✅

**执行结果**：
- 合并主分支最新代码：成功（包含 L310 billing 窗口限额功能）
- 修复在途修改：`web-mobile/src/api/users.ts` updateUserWallet 函数
  - 问题：响应处理不完整，测试 4/6 失败
  - 修复：实现 undefined→null 归一化、credit_policy 收敛为 warn、错误信息中文化
  - 验证：6/6 测试通过
- Go 编译：通过（`go build ./...`）
- 提交：`5a615eb38` (fix(web-mobile): 完善 updateUserWallet 响应处理与测试)

### 1.2 不活跃分支清理 ✅

**识别的分支**：
- `origin/refactor/split-handler` - 1小时前活跃（**保留**）
- `origin/refactor/split-streaming-handler` - 6小时前不活跃（**已合并**）
- `origin/refactor/split-main-function` - 未检查（需要后续处理）

**合并执行**：
- 分支：`refactor/split-streaming-handler`
- 内容：从 handler.go 提取 RequestIdentity (256行) 和 StreamWriter (711行)
- 冲突：零冲突
- 验证：
  - 编译通过：`go build ./domains/streaming/...`
  - 测试通过：`go test ./domains/streaming/...` (110.398s)
- 提交：`00ed064b4` (merge: 合并 refactor/split-streaming-handler 重构分支)

### 1.3 Worktree 清理 ✅

**清理执行**：
- 识别：`/private/tmp/wt-audit-check` (4小时前，detached HEAD 521e51dde)
- 状态：工作区干净，无未提交修改
- 操作：`git worktree remove` 执行成功
- 结果：当前仅保留主工作树

### 1.4 远程同步 ✅

- `git fetch` + `git pull --rebase` 成功
- 合并上游提交：`fba4d1af3` (L310 审计修正轮)
- `git push origin main` 成功（终态：`e72c07123`）

## 二、最近两周提交分析

### 2.1 提交统计（2026-11-20 至 2026-12-03）

**总提交数**：47 个（非合并提交）

**按类型分类**：
- 功能开发 (feat)：8 个
  - billing 窗口限额 (L310)
  - session title 生成 (Migration 1013)
  - 三级钱包扣费完整交付
  - 归档工具声明自动化
  - 组织分配手动模式
  - embedding 维度可配
  
- 缺陷修复 (fix)：19 个
  - billing 合并臂场景修正
  - 迁移顺序错误修复
  - 审计门红色收口
  - 编译不过修复
  - 少收钱缺陷修复
  
- 文档更新 (docs)：12 个
  - 台账块 L310/L309/L308/L307
  - 审计文档 sha 回填
  - 文档一致性订正
  
- 重构 (refactor)：2 个
  - streaming handler 拆分
  
- 维护 (chore)：5 个
  - 归档声明
  - 审计文档 sha 登记
  
- 样式 (style)：1 个
  - gofmt 修正

### 2.2 关键功能变更

#### A. L310 轮：billing 窗口限额（★ 第 181 轮 ★）
- **提交**：`8ecb8e065`
- **内容**：token_plan 加 five_hour/weekly 窗口限额 + 超额 warn/block 两态
- **改动**：
  - `maas/billing/window_quota.go` (新增)
  - `maas/billing/window_quota_test.go` (新增，15用例)
  - `domains/streaming/billing_gate.go` (窗口判定)
  - 管理面窗口读数 API
- **验证**：25 用例全部通过 + 变异自证
- **风险评估**：✅ 低风险（零 schema 变更、fail-open 纪律、完整测试）

#### B. Session Title 生成（Migration 1013）
- **提交**：`4a24233e8`
- **内容**：LLM 驱动的会话标题生成
- **迁移**：`1013_session_title_fields.sql`
- **改动**：
  - `domains/session/title_generator.go` (新增)
  - `admin/session_title_handler.go` (新增)
- **验证状态**：需要检查测试覆盖
- **风险评估**：⚠️ 中风险（schema 变更、需验证迁移一致性）

#### C. 三级钱包扣费完整交付
- **提交**：`09641a5fc`
- **内容**：SQL 迁移 + 部署脚本 + 集成测试
- **后续修复**：`81bb3c058` (批判式审计修复)
- **后续修复**：`804039c5c` (编译不过 + 少收钱缺陷)
- **风险评估**：⚠️ 高风险（计费逻辑、已有两次修复、需深度审计）

### 2.3 迁移一致性检查

**已识别的迁移**：
- 1004A/1004B：组织支持（双文件同步问题已修复 `b66321659`）
- 1011：Casdoor 组织映射
- 1012：组织层级支持
- 1013：会话标题字段（**新增**）

**待验证项**：
- [ ] 1013 迁移是否在所有部署通道登记
- [ ] 1013 迁移 sha 是否在 sha-ledger 登记
- [ ] 1013 up/down 迁移对称性

## 三、文档整理分析

### 3.1 文档统计（最近两周更新）

**按目录统计**（Top 10）：
1. `audit/` - 146 个文档
2. `audit-archives/` - 110 个文档
3. `全面审计v3/` - 38 个文档
4. `handoff/` - 36 个文档
5. `fixes/` - 17 个文档
6. `operations/` - 10 个文档
7. `security/` - 9 个文档
8. `deployment/` - 9 个文档
9. `archive/` - 9 个文档
10. `06-deployment/` - 9 个文档

**根目录文档**：52 个（需要整理）

### 3.2 识别的重复/过期文档

**审计文档**：
- `12小时内修订审计-2026-12-03-*.md` (2个) - **当前活跃**
- `audit-archives/2026-11/` - 29 个归档 - **已归档**
- `audit-archives/2026-12/` - 4 个归档 - **当月归档**

**部署验证文档**（可能重复）：
- `2026-11-19-211部署验证报告.md`
- `2026-11-19-211部署验证状态报告.md`
- `211-deployment-verification-plan.md`
- `211-user-auth-*.md` (3个)
- `252-database-fix-*.md` (2个)

**统计相关文档**（可能重复）：
- `statistics-standardization-*.md` (4个)
- `STATS_*.md` (3个)
- `statistics-master-reference.md`
- `statistics-audit-completion-report-2026-11-27.md`

### 3.3 待整理操作

**建议归档**（已完成的阶段性报告）：
- 211 部署验证系列（2026-11-19 至 2026-11-23）
- 252 数据库修复系列（2个）
- 统计标准化完成报告系列（4个）
- PI 错误分析系列（2个）

**建议合并**（内容重叠）：
- session-analytics-integration-*.md (2个) → 统一为实施指南
- w2-q2-*.md (2个) → 统一为 W2.Q2 实施总结

## 四、审核目标清单

### 4.1 代码质量审核

- [ ] **P0：三级钱包扣费完整性**
  - 验证编译通过（已修复 `804039c5c`）
  - 审计扣费逻辑正确性（少收钱缺陷已修复）
  - 检查边界条件测试覆盖
  - 验证 SQL 迁移幂等性

- [ ] **P1：Migration 1013 一致性**
  - 验证迁移在所有部署通道登记
  - 验证 sha-ledger 登记
  - 验证 up/down 对称性
  - 检查 session title 功能端到端

- [ ] **P1：billing 窗口限额生产就绪**
  - 验证 fail-open 行为
  - 验证 Redis 缺席降级
  - 验证窗口键 TTL 策略
  - 检查管理面 API 权限

- [ ] **P2：streaming 重构完整性**
  - 验证提取后的文件导入路径
  - 检查是否有遗漏的测试
  - 验证性能无回归

### 4.2 文档一致性审核

- [ ] **文档归档操作**
  - 归档根目录已完成阶段性报告（约10个）
  - 更新 audit-master-index.md
  - 更新 docs/INDEX.md

- [ ] **文档合并操作**
  - 合并 session-analytics 重复文档
  - 合并 w2-q2 重复文档
  - 合并统计标准化文档

- [ ] **文档引用更新**
  - 检查归档后的死链
  - 更新 handoff 文档中的引用
  - 更新 README 中的文档索引

### 4.3 部署验证审核

- [ ] **211 环境状态**
  - 验证最新部署版本
  - 验证迁移执行状态
  - 验证关键功能可用性

- [ ] **252 环境状态**
  - 验证数据库修复状态
  - 验证数据一致性

- [ ] **配置一致性**
  - 验证环境变量完整性
  - 验证迁移配置同步

## 五、已识别问题

### 5.1 代码问题

1. **已修复**：web-mobile updateUserWallet 响应处理不完整 → `5a615eb38`
2. **待验证**：三级钱包扣费逻辑（已有两次修复，需深度审计）
3. **待验证**：Migration 1013 完整性

### 5.2 分支管理问题

1. **已清理**：refactor/split-streaming-handler 不活跃分支 → 已合并
2. **待处理**：refactor/split-main-function 分支状态未检查

### 5.3 文档问题

1. **根目录文档过多**：52个文档需要分类整理
2. **重复文档**：统计、部署验证等主题有多个文档
3. **审计文档**：当前有2个活跃的12小时审计文档

## 六、下一步行动

### 6.1 立即执行（本轮）

1. ✅ 完成代码同步与编译测试
2. ✅ 完成不活跃分支清理
3. ✅ 完成 worktree 清理
4. ⏳ 执行代码审核目标（P0/P1 项）
5. ⏳ 执行文档整理操作
6. ⏳ 生成 HTML 可视化报告

### 6.2 后续跟进

1. 完成 refactor/split-main-function 分支评估
2. 执行 P2 审核项
3. 更新所有文档索引
4. 准备 handoff 文档（如需继续）

## 七、附录

### 7.1 关键提交列表

```
e72c07123 refactor(streaming): 提取 RequestIdentity 到独立文件
12817a5c4 fix(web-mobile): 完善 updateUserWallet 响应处理与测试
fba4d1af3 fix(billing): L310 审计修正轮
8ecb8e065 feat(billing): L310 轮——token_plan 套餐窗口限额
4a24233e8 feat(session): add LLM-based session title generation (Migration 1013)
09641a5fc feat(maas): 三级钱包扣费完整交付
804039c5c fix(maas): L308 轮——三级钱包扣费编译不过+少收钱缺陷
```

### 7.2 测试执行记录

- web-mobile 钱包测试：6/6 通过
- streaming 包测试：110.398s 通过
- Go 编译：通过

---

**报告生成时间**：2026-12-03 16:30  
**审计执行者**：MiniMax Code (Mavis)  
**下次更新**：完成 P0/P1 审核项后
