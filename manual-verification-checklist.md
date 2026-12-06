# 三级配额制手动验证清单

## 部署状态
- ✓ 版本：3422（https://llm.itestu.cn/version）
- ✓ 前端已重构建（包含Vite base='/admin/'修复）
- ✓ 三条API URL已修正

## 需要手动验证的项目

### 1. Users页面配额列（P0修复验证）
**URL**: https://llm.itestu.cn/users
**登录**: admin / Veritrans&9527

**验证点**:
- [ ] 配额列不再显示固定的「—」
- [ ] 显示真实的配额余额（如「∞」或具体数字）
- [ ] 超管能看到所有租户的用户配额

**预期行为**:
- 超管会调用 `GET /api/admin/billing/quotas/{tenant}/summary` 加载每个租户的配额
- 非超管用户会显示「—」（不发起403请求）

---

### 2. TenantDetail页面三级汇总（已实现）
**URL**: https://llm.itestu.cn/tenants/kevin

**验证点**:
- [ ] 顶部显示「组织配额」和「用户配额」两个section
- [ ] 每个section有表格显示余额/限额/使用率
- [ ] 使用率百分比正确（0-100%，不是10000%）
- [ ] 告警颜色正确（>80%红色，>50%黄色，其他绿色）

---

### 3. OrganizationUsersView页面（**阶段B未实现**）
**URL**: https://llm.itestu.cn/orgs/{id}/users （页面不存在）

**缺失功能**:
- 组织下的用户列表页面
- 显示该组织所有用户的配额余额
- 类似UsersView但限定在单个组织范围

**状态**: ❌ 未实现（需4小时开发）

---

### 4. 用量统计卡片（**阶段B未实现**）
**URL**: 各级别页面顶部（tenants/kevin、/orgs/{id}、/tenant/usage）

**缺失功能**:
- 折线图上方的统计卡片
- 显示：模型数、总请求数、总token量、输入/输出/缓存、缓存率、成功率、消耗积分数

**状态**: ❌ 未实现（需13小时开发）

---

### 5. 多角色用量视图（**阶段C未实现**）
**URL**: https://llm.itestu.cn/tenant/usage

**缺失功能**:
- 用户有多个角色时显示多个角色的用量
- 角色切换器

**状态**: ❌ 未实现（需4小时开发）

---

## 决策点

### 如果验证1-2通过（P0修复成功）：
✓ 阶段A完成
→ **建议**：继续实现阶段B（OrganizationUsersView + 统计卡片）

### 如果验证1-2失败：
✗ P0修复未生效
→ **必须**：排查问题（可能是前端构建未包含、nginx配置、API权限等）

### 完整交付时间估算：
- 阶段B（P1功能）：17小时
- 阶段C（P2优化）：6.25小时
- 阶段D（验收）：2.25小时
- **总计**：25.5小时（约3-4个工作日）

---

## Maestro验证失败分析

**失败信息**: `Assertion is false: id: login-modal-title is visible`

**可能原因**:
1. 页面加载时机问题（Maestro太快，模态框未渲染）
2. 元素ID变更（login-modal-title已改名）
3. 页面结构变化（登录模态框已改为其他实现）

**建议**:
- 检查flow文件与当前UI的匹配度
- 或跳过Maestro，使用手动验证

---

## 下一步行动

**立即**（5分钟）:
1. 访问 https://llm.itestu.cn/users 验证配额列
2. 访问 https://llm.itestu.cn/tenants/kevin 验证三级汇总
3. 记录验证结果

**如果验证通过**（继续实现完整功能）:
1. 实现OrganizationUsersView页面（4h）
2. 实现用量统计卡片组件（13h）
3. 实现多角色视图（4h）
4. 完整验收测试（2.25h）

**如果验证失败**（排查修复）:
1. 检查浏览器Network面板API调用
2. 检查Console是否有错误
3. 检查后端日志
4. 排查nginx配置或构建产物
