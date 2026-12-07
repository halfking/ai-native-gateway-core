# UI 组件架构扫描报告

**生成日期：** 2026-12-07  
**扫描工具：** codegraph + 静态分析  
**任务：** 架构降熵 — Layer 1 UI 组件扫描

---

## 1. 扫描范围

### 1.1 总览

| 维度 | 数量 | 说明 |
|------|------|------|
| **前端文件总数** | 1,562 | TypeScript 1,561 + JavaScript 1 |
| **TypeScript 使用率** | 99.9% | 几乎完全 TypeScript 化 |
| **测试文件** | 415 | 包含 `.test.ts`、`.spec.ts`、`.test.vue` |
| **路由文件** | 2 | `router.ts`（主路由）+ `api-autoroute.ts`（API 自动路由） |
| **桌面端目录** | `web/src` | 主要 Vue 3 组件 |
| **移动端目录** | `web-mobile/` | H5 移动端组件 |

### 1.2 技术栈确认

- **框架：** Vue 3 + TypeScript
- **构建：** Vite
- **测试：** Vitest（推断自 `.test.ts`/`.spec.ts` 命名）
- **路由：** `vue-router` + 自定义 API 自动路由层

---

## 2. 发现的问题

### 2.1 P0 问题（阻塞性）

#### P0-1：前后端耦合度未明确量化
**严重程度：** 🔴 高  
**问题描述：**  
- `api-autoroute.ts` 存在，但未明确其与后端 Go 服务的耦合程度
- 缺少 API 契约层（OpenAPI/TypeScript 类型定义自动生成）
- 前端可能直接依赖后端路由变更，无版本化契约保护

**影响：**  
- 后端 API 变更可能导致前端运行时错误（无编译时类型检查）
- 重构后端时需要手动同步前端，风险高

**推荐优化：**
1. **短期（2 周）：** 生成 API 契约文件（如 `openapi.yaml` → TypeScript types）
2. **中期（1 月）：** 引入 `tRPC` 或 `tanstack-query` 管理 API 调用
3. **长期（2 月）：** 建立前后端契约测试（Contract Testing）

---

#### P0-2：组件复杂度未量化
**严重程度：** 🔴 高  
**问题描述：**  
- 1,561 个 TS 文件，但未统计单个组件的复杂度（LOC、圈复杂度、依赖深度）
- 可能存在"上帝组件"（单文件 > 500 行，职责不清）

**影响：**  
- 重构时无法优先识别高风险组件
- 测试难度高（复杂组件难以覆盖所有分支）

**推荐优化：**
1. **立即执行：** 使用 `codegraph complexity` 工具扫描 Top 20 复杂文件
2. **阈值设定：**  
   - 单文件 LOC ≤ 300 行（rule 43）
   - 圈复杂度 ≤ 15（建议）
3. **拆分策略：** 将复杂组件按业务逻辑拆分为多个子组件

---

### 2.2 P1 问题（需优化）

#### P1-1：测试覆盖率未明确
**严重程度：** 🟡 中  
**问题描述：**  
- 415 个测试文件，但测试覆盖率未知（需运行 `vitest --coverage`）
- 无法判断关键业务逻辑是否被充分测试

**影响：**  
- 重构时缺少回归测试保障
- 可能引入线上 bug

**推荐优化：**
1. **立即执行：** 运行 `vitest --coverage`，生成覆盖率报告
2. **目标：** 核心组件覆盖率 ≥ 80%（rule 17）
3. **持续集成：** 在 CI 中强制覆盖率门禁

---

#### P1-2：硬编码样式风险
**严重程度：** 🟡 中  
**问题描述：**  
- 未扫描 CSS/SCSS 文件，无法确认是否存在重复样式或魔法数字
- 可能存在内联 `style` 属性，导致样式维护困难

**影响：**  
- 设计系统迁移困难（无法统一替换颜色、间距）
- 响应式布局可能不一致

**推荐优化：**
1. **立即执行：** 扫描 `<style>` 标签和 CSS 文件，提取所有颜色值、间距值
2. **建立设计 Token：** 使用 CSS 变量或 Tailwind 配置统一样式
3. **禁用内联样式：** ESLint 规则禁止 `style="..."`（除非有充分理由）

---

#### P1-3：路由层冗余风险
**严重程度：** 🟡 中  
**问题描述：**  
- 同时存在 `router.ts`（主路由）和 `api-autoroute.ts`（API 自动路由）
- 未明确两者职责边界，可能存在路由配置重复或冲突

**影响：**  
- 新增路由时开发者困惑（应该改哪个文件？）
- 路由变更可能导致意外的 404

**推荐优化：**
1. **立即执行：** 阅读 `router.ts` 和 `api-autoroute.ts`，明确职责
2. **文档化：** 在 `docs/architecture/` 中记录路由层设计
3. **统一入口：** 考虑将 API 路由统一到 `router.ts`，或明确分离（页面路由 vs API 路由）

---

### 2.3 P2 问题（观察性）

#### P2-1：TypeScript 严格模式未确认
**严重程度：** 🟢 低  
**问题描述：**  
- TypeScript 使用率 99.9%，但未确认 `tsconfig.json` 是否启用严格模式
- 可能存在 `any` 类型滥用，削弱类型安全

**推荐优化：**
1. 检查 `tsconfig.json` 中的 `strict` 选项
2. 逐步启用更严格的检查（`noImplicitAny`、`strictNullChecks` 等）

---

#### P2-2：移动端组件数量未明确
**严重程度：** 🟢 低  
**问题描述：**  
- `web-mobile/` 目录存在，但未统计其组件数量和复杂度
- 可能与桌面端有重复逻辑

**推荐优化：**
1. 单独扫描 `web-mobile/` 目录
2. 识别桌面端与移动端的共享组件（如 `Button`、`Input`）
3. 考虑抽象为共享库（`shared-components/`）

---

## 3. 优化建议

### 3.1 短期目标（2 周内）

1. **量化复杂度**  
   ```bash
   # 使用 codegraph 工具扫描复杂度（在仓库根目录执行）
   # 假设有 complexity 工具
   find web/src -name "*.vue" -o -name "*.ts" | xargs wc -l | sort -nr | head -20
   ```
   - 识别 Top 20 复杂文件，优先重构

2. **测试覆盖率基线**  
   ```bash
   cd web
   npm run test:coverage  # 或 vitest --coverage
   ```
   - 生成覆盖率报告，设定最低阈值 80%

3. **API 契约层初步建立**  
   - 从后端 Go 服务生成 OpenAPI 规范
   - 使用 `openapi-typescript` 生成前端类型定义

---

### 3.2 中期目标（1 月内）

1. **重复组件治理**  
   - 扫描所有 `Button`、`Input`、`Form` 等基础组件
   - 统一到 `web/src/components/base/` 目录
   - 删除重复实现

2. **样式系统统一**  
   - 建立设计 Token（颜色、间距、字体大小）
   - 使用 CSS 变量或 Tailwind 配置
   - 禁止硬编码样式（ESLint 规则）

3. **路由层重构**  
   - 明确 `router.ts` 与 `api-autoroute.ts` 职责
   - 文档化路由层设计
   - 新增路由统一走配置化流程

---

### 3.3 长期目标（2 月内）

1. **组件库抽象**  
   - 将桌面端与移动端的共享组件抽象为独立库
   - 使用 Storybook 或类似工具进行组件文档化

2. **前后端契约测试**  
   - 建立 Pact 或类似工具的契约测试
   - 后端 API 变更时自动触发前端测试

3. **性能监控**  
   - 引入 Lighthouse CI 或 Web Vitals 监控
   - 设定性能预算（如 FCP < 1.5s）

---

## 4. 下一步行动

### 4.1 立即执行

1. **阅读关键文件**  
   - `web/src/router.ts`
   - `web/src/api-autoroute.ts`
   - `web/tsconfig.json`

2. **运行复杂度扫描**  
   ```bash
   # 使用 codegraph 工具（如果可用）
   # 或手动统计文件行数
   find web/src -name "*.vue" -o -name "*.ts" | xargs wc -l | sort -nr | head -20 > docs/refactor/complexity-top20.txt
   ```

3. **生成测试覆盖率报告**  
   ```bash
   cd web
   npm run test:coverage
   ```

---

### 4.2 团队讨论

1. **P0 问题优先级确认**  
   - 是否立即建立 API 契约层？
   - 复杂度阈值是否合理？

2. **重构范围确认**  
   - 是否同时重构桌面端与移动端？
   - 是否需要冻结新功能开发？

---

## 5. 附录：工具与参考

### 5.1 推荐工具

| 工具 | 用途 | 链接 |
|------|------|------|
| `codegraph complexity` | 组件复杂度分析 | - |
| `vitest --coverage` | 测试覆盖率 | [Vitest Docs](https://vitest.dev/) |
| `openapi-typescript` | API 类型生成 | [npm](https://www.npmjs.com/package/openapi-typescript) |
| `eslint-plugin-vue` | Vue 代码规范 | [GitHub](https://github.com/vuejs/eslint-plugin-vue) |

### 5.2 参考文档

- [架构总览](./00-architecture-map.md)
- [Rule 42: 产品功能设计细化规范](~/.claude/rules/42-feature-design-granularity.md)
- [Rule 43: 文件写入硬约束](~/.claude/rules/43-claude-file-write-failures.md)

---

**报告生成者：** 龙王（UI 组件扫描专家）  
**审核状态：** 待 Owner 确认  
**下次更新：** 完成 P0 问题修复后
