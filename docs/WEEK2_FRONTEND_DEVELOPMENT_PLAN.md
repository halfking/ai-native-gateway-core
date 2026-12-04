# Week 2: 前端管理台开发规划

**周期**: 7 天  
**目标**: 实现完整的窗口配额管理前端界面  
**优先级**: P2

---

## 📋 任务分解

### Day 1-3: 窗口配置表单 (3 天)

**需求**:
- 创建/编辑窗口配额的表单
- 字段: 租户ID、窗口类型、配额限制、超额策略
- 表单验证
- API 集成

**交付物**:
- API 端点: `GET/PUT /api/v1/tenants/{id}/window-quota`
- React 组件: `<WindowQuotaForm />`
- 表单验证规则
- 单元测试

---

### Day 4-5: 用量图表组件 (2 天)

**需求**:
- 显示窗口配额的实时使用率
- 显示剩余配额趋势
- 支持时间范围筛选
- 多窗口对比

**交付物**:
- React 组件: `<QuotaChart />`
- 数据获取 hook: `useQuotaUsage()`
- ECharts 集成
- 单元测试

---

### Day 6-7: 8 语种 i18n + 测试 (2 天)

**需求**:
- 提取所有文案到 locale 文件
- 8 语种翻译:
  - zh-CN / zh-TW
  - en
  - ja / ko
  - fr / de / es
- i18n 测试
- CJK 棘轮基线更新

**交付物**:
- locale 文件 (8 语种)
- i18n 配置
- 集成测试
- 棘轮基线

---

## 🛠️ 技术栈

### 前端
- React 18+
- TypeScript
- TailwindCSS (样式)
- ECharts (图表)
- React Hook Form (表单)
- i18next (国际化)

### API
- RESTful
- OpenAPI 规范
- 错误处理
- 认证: JWT

### 测试
- Jest (单元测试)
- React Testing Library
- E2E: Cypress (可选)
- i18n: 专项测试

---

## 📁 文件结构

```
frontend/
├── src/
│   ├── components/
│   │   ├── WindowQuotaForm/
│   │   │   ├── index.tsx
│   │   │   ├── WindowQuotaForm.test.tsx
│   │   │   ├── validation.ts
│   │   │   └── types.ts
│   │   └── QuotaChart/
│   │       ├── index.tsx
│   │├── QuotaChart.test.tsx
│   │       ├── hooks.ts
│   │└── types.ts
│   ├── pages/
│   │   ├── WindowQuotaManagement/
│   │   │   ├── index.tsx
│   │   │   └── styles.ts
│   │   └── Dashboard/
│   │       ├── index.tsx
│   │       └── styles.ts
│   ├── api/
│   │   ├── windowQuota.ts
│   │   └── types.ts
│   ├── locales/
│   │   ├── zh-CN.json
│   │   ├── zh-TW.json
│   │   ├── en.json
│   │   ├── ja.json
│   │   ├── ko.json
│   │   ├── fr.json
│   │   ├── de.json
│   │   └── es.json
│   ├── hooks/
│   │   └── useQuotaUsage.ts
│   └── config/
│└── i18n.ts
├── __tests__/
│   └── i18n.test.ts
└── package.json
```

---

## 🎯 验收标准

### Day 1-3: 表单
- [ ] 表单组件可正常渲染
- [ ] 所有字段验证规则生效
- [ ] API 调用正确
- [ ] 错误处理完善
- [ ] 单元测试 > 80% 覆盖率

### Day 4-5: 图表
- [ ] 图表正确显示数据
- [ ] 时间范围筛选生效
- [ ] 多窗口对比正确
- [ ] 响应式设计
- [ ] 单元测试 > 80% 覆盖率

### Day 6-7: i18n + 测试
- [ ] 8 语种都能正常切换
- [ ] 文案翻译准确无误
- [ ] i18n 测试全部通过
- [ ] CJK 棘轮基线已更新
- [ ] 集成测试通过

---

## 📦 交付物清单

### 代码
- [ ] WindowQuotaForm 组件 (TypeScript + React)
- [ ] QuotaChart 组件 (ECharts 集成)
- [ ] API 客户端 (TypeScript)
- [ ] 自定义 Hooks

### 国际化
- [ ] 8 个 locale 文件 (JSON)
- [ ] i18n 配置文件
- [ ] 翻译质量检查

### 测试
- [ ] 单元测试 (Jest)
- [ ] 集成测试 (React Testing Library)
- [ ] i18n 专项测试

### 文档
- [ ] 组件文档 (Storybook 或 README)
- [ ] API 文档
- [ ] i18n 使用指南

---

## 🚀 开发指南

### Day 1 (表单第 1 天)
1. 创建 API 端点文档
2. 创建 WindowQuotaForm 组件框架
3. 实现表单字段和验证

###Day 2 (表单第 2 天)
1. 实现表单 submit 逻辑
2. 集成 API 调用
3. 错误处理和反馈

### Day 3 (表单第 3 天)
1. 完善 UI/UX
2. 单元测试
3. 代码审查

### Day 4 (图表第 1 天)
1. 创建 QuotaChart 组件框架
2. 集成 ECharts
3. 实现数据展示

### Day 5 (图表第 2 天)
1. 实现时间范围筛选
2. 多窗口对比
3. 单元测试

### Day 6 (i18n 第 1 天)
1. 提取所有文案
2. 配置 i18next
3. 创建 8 个 locale 文件

### Day 7 (i18n 第 2 天)
1. 翻译质量检查
2. i18n 集成测试
3. 棘轮基线更新

---

## 📊 预计进度

```
Day 1 |||||  表单基础 (40%)
Day 2 |||||||||  表单完成 (70%)
Day 3 ||||||||||||  表单 + 测试 (100%)
Day 4 |||  图表基础 (30%)
Day 5 |||||||||  图表完成 (70%)
Day 6 |||||||||||  i18n 配置 (80%)
Day 7 ||||||||||||  全部完成 (100%)
```

---

**下一步**: 进入 Day 1，开始创建 WindowQuotaForm 组件和 API 端点

---

**版本**: v1.0  
**最后更新**: 2026-12-04
