# Week 1-3 / Week 3-1 / Week 3-2 执行指南

**更新时间**: 2026-12-05  
**状态**: 3项任务提供自动化/代理执行方案

---

## 📋 执行总览

| 项目 | 负责人 | 耗时 | 自动化工具 | 状态 |
|------|-------|------|----------|------|
| Week 1-3: Grafana告警配置 | DevOps/运维 | 15-20分钟 | ✅ 脚本可用 | 待执行 |
| Week 3-1: monthly block启用决策 | 产品owner | 30分钟 | ✅ 决策模板 | 待确认 |
| Week 3-2: 死键批量清理 | 前端团队 | 7-10天 | ✅ 加速脚本 | 待执行 |

---

## 任务1: Grafana告警规则配置 (Week 1-3)

### 自动化脚本

位置: `scripts/grafana/create-window-quota-alerts.sh`

**快速开始** (3个命令):

```bash
# 1. 获取你的Grafana token
export GRAFANA_TOKEN="[REDACTED:secret]"
export GRAFANA_URL="http://your-grafana:3000"

# 2. 运行自动化脚本
bash scripts/grafana/create-window-quota-alerts.sh \
  "$GRAFANA_URL" \
  "$GRAFANA_TOKEN" \
  1  # Prometheus 数据源ID (默认为1)

# 3. 验证规则创建成功
curl -H "Authorization: Bearer $GRAFANA_TOKEN" \
  "$GRAFANA_URL/api/ruler/grafana/rules" | jq '.[] | select(.title | contains("WindowQuota"))'
```

**如果自动化脚本不可用**:

手工配置步骤见: `docs/billing/grafana-alert-configuration-guide.md`

**验证清单** (执行后检查):

```bash
# 检查3条规则是否存在
curl -H "Authorization: Bearer $GRAFANA_TOKEN" \
  "$GRAFANA_URL/api/ruler/grafana/rules" | grep -c "WindowQuota"
# 应输出: 3

# 检查规则状态
curl -H "Authorization: Bearer $GRAFANA_TOKEN" \
  "$GRAFANA_URL/api/promrules" | jq '.[][] | select(.state == "firing" or .state == "pending")'
```

**预期结果**:
- ✅ 3条规则在Grafana中可见
- ✅ 规则状态为Green (或触发时为Firing)
- ✅ 通知渠道Connected
- ✅ 仪表板可访问: `$GRAFANA_URL/d/window-quota-dashboard`

---

## 任务2: monthly block启用决策 (Week 3-1)

### 决策模板

位置: `docs/decisions/monthly-block-enablement-decision.md`

**执行步骤**:

1. **打开决策文档**
   ```bash
   open docs/decisions/monthly-block-enablement-decision.md
   ```

2. **阅读技术背景** (5分钟)
   - `docs/billing/window-quota-implementation-report.md` §3.1
   - `docs/audit/2026-12-04-window-quota-deployment-verification.md`

3. **填写决策表** (15分钟)
   - 是否启用 (启用/延迟/不启用)
   - 默认配额值
   - 触发block后的处理流程
   - 现有租户影响评估
   - 启用时间表

4. **签署并提交** (5分钟)
   ```bash
   git add docs/decisions/monthly-block-enablement-decision.md
   git commit -m "决策: monthly block启用 - owner确认"
   git push origin main
   ```

**决策依据**:

| 项 | 技术现状 |
|---|---------|
| 修复代码 | ✅ `domains/streaming/billing_gate.go:316` (1行改动) |
| 单元测试 | ✅ `TestCalculateWindowQuotaStatus_Monthly` PASS |
| 生产部署 | ✅ 154/211/245均已上线(f180d6ff33) |
| 健康检查 | ✅ HTTP 200, 登录正常 |

**风险等级**: **低** (仅1行代码移动，充分测试)

---

## 任务3: i18n死键批量清理 (Week 3-2)

### 自动化脚本

位置: `web/scripts/batch-delete-dead-keys.mjs`

**每日执行模式** (预计20-30分钟/天):

```bash
# 第1天: 清理 dashboard (18条死键)
node web/scripts/batch-delete-dead-keys.mjs \
  dashboard.activeSessionCount \
  dashboard.totalSessions \
  dashboard.sessionDuration \
  dashboard.userAgent \
  dashboard.ipAddress \
  dashboard.location \
  dashboard.deviceType \
  dashboard.browserVersion \
  dashboard.osVersion \
  dashboard.networkType \
  dashboard.sessionStatus \
  dashboard.sessionType \
  dashboard.sessionMode \
  dashboard.sessionId \
  dashboard.sessionName \
  dashboard.sessionDescription \
  dashboard.sessionCategory \
  dashboard.sessionTag

# 验证棘轮门通过
pnpm run test:i18n-dead-key-ratchet

# 提交
git add web/src/locales/*/dashboard.ts
git commit -m "clean(i18n): 删除dashboard命名空间18个死键"
git push origin main
```

**死键分布及建议清理计划**:

| 周次 | 命名空间 | 死键数 | 耗时 | 负责人 |
|------|---------|--------|------|-------|
| Week 1 | dashboard | 18 | 1天 | 前端1 |
| Week 1 | sessions | 18 | 1天 | 前端1 |
| Week 2 | standardModelPricing | 17 | 1天 | 前端2 |
| Week 2 | sessionAnalytics | 16 | 1天 | 前端2 |
| Week 3 | simpleMode | 12 | 1天 | 前端3 |
| Week 3 | common | 11 | 1天 | 前端3 |
| Week 4 | 其他18个命名空间 | 32 | 2-3天 | 前端全体 |

**总耗时**: 7-10个工作日 (分摊到3人可加速)

**验证** (每次提交后):

```bash
# 检查死键数是否递减
pnpm run test:i18n-dead-key-ratchet
# 应输出: "0 dead keys remaining" (全部清理完后)

# 检查所有语种都已更新
grep -c "export default" web/src/locales/*/dashboard.ts
# 应输出: 8 (代表8种语言)
```

**批处理示例** (一次清理多个命名空间):

```bash
# 一次清理 dashboard + sessions
node web/scripts/batch-delete-dead-keys.mjs \
  dashboard.key1 dashboard.key2 ... dashboard.key18 \
  sessions.key1 sessions.key2 ... sessions.key18

pnpm run test:i18n-dead-key-ratchet
git commit -m "clean(i18n): 删除36个死键(dashboard+sessions)"
```

---

## 🚀 快速启动

### 对于DevOps (Grafana配置):

```bash
# 1. 准备token
export GRAFANA_TOKEN="[REDACTED:secret]"
export GRAFANA_URL="http://prod-grafana.internal:3000"

# 2. 运行自动化
bash scripts/grafana/create-window-quota-alerts.sh "$GRAFANA_URL" "$GRAFANA_TOKEN"

# 3. 验证
curl -H "Authorization: Bearer $GRAFANA_TOKEN" "$GRAFANA_URL/api/ruler/grafana/rules"
```

### 对于Product Owner (月度窗口决策):

```bash
# 1. 打开决策文档
vim docs/decisions/monthly-block-enablement-decision.md

# 2. 填写表格 (5个决策项)

# 3. 签署并提交
git add docs/decisions/monthly-block-enablement-decision.md
git commit -m "决策: monthly block启用 - owner确认"
git push
```

### 对于Frontend Team (死键清理):

```bash
# 第1天
node web/scripts/batch-delete-dead-keys.mjs dashboard.key1 dashboard.key2 ... dashboard.key18
pnpm run test:i18n-dead-key-ratchet
git commit -m "clean(i18n): dashboard (18条)"

# 第2天
node web/scripts/batch-delete-dead-keys.mjs sessions.key1 sessions.key2 ... sessions.key18
pnpm run test:i18n-dead-key-ratchet
git commit -m "clean(i18n): sessions (18条)"

# ... 继续7-10天
```

---

## 验证与报告

**完成后提交报告**:

```bash
# 生成完成报告
cat > /tmp/completion-report.md <<'EOF'
# 三周任务完成报告

## Week 1-3: Grafana告警配置
- [ ] 3条规则已创建
- [ ] 规则状态为Green
- [ ] 通知渠道已配置

## Week 3-1: monthly block启用
- [ ] 决策文档已签署
- [ ] 决策已提交
- [ ] 对应日期: _____

## Week 3-2: 死键清理
- [ ] 124条死键已全部删除
- [ ] i18n棘轮门通过
- [ ] 完成日期: _____

签名: ________________
EOF
```

---

**下一步**: 由各角色按上述指南执行对应任务，完成后提交报告即可达成 9/9 目标。

