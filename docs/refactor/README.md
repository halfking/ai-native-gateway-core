# 架构降熵与规范化治理

**任务 ID**: refactor-2026-12-07
**开始时间**: 2026-12-07 05:30 UTC+8
**总指挥**: Opus 5.5 (编排智能体)
**执行团队**: 5 个 Sonnet 5.5 worker
**入 main**: 2026-12-07（★ 本目录随「★ main 分支未同步项收口轮 ★」入 `main` ★）

## 任务目标

对整个代码库进行系统性的架构降熵、规范化归一、模块解耦和复杂度治理。

## 7 层治理清单

- [x] Layer 1: UI 组件与设计系统（`layer-1-ui-scan.md`）
- [x] Layer 2: 业务逻辑与领域模型（`layer-2-backend-scan.md`）
- [x] Layer 3: 数据结构与状态管理（`layer-3-data-scan.md`）
- [x] Layer 4: 配置与基础设施（`layer-4-infra-scan.md`）
- [x] Layer 5: 代码质量与注释（`layer-5-quality-scan.md`）
- [ ] Layer 6: 错误处理与日志 —— **本轮无产出**（未生成独立扫描报告）
- [ ] Layer 7: 命名与目录结构 —— **本轮无产出**（未生成独立扫描报告）

> ★ **清单与产出的差异说明**：本轮 5 个 worker 各负责一层，**实际交付 5 份扫描报告**
> （Layer 1–5）；Layer 6（错误处理与日志）、Layer 7（命名与目录结构）
> **未产出独立报告** ⇒ 勾选框保留未勾选，**不假装已完成**。
> 其中 Layer 6 的部分内容（全局错误码注册表、错误处理规范）
> 已并入 `layer-4-infra-scan.md` 的扫描范围。
>
> ★ **层名以各报告自身标题为准**（★ 上面的层名即取自各文件首行 ★）：
> ★ 原清单写的「Layer 4 = API 接口与数据契约」「Layer 5 = 配置与环境变量」
> ★ 与实际报告（★ Layer 4 = 配置与基础设施、★ Layer 5 = 代码质量与注释 ★）
> ★ **不一致** ⇒ 此处按**实际产出**校正，避免索引与产物对不上。

## 附加产出

- `00-architecture-map.md` —— 后端架构总览（Layer 2 的架构面）
- `02-complexity-hotspots.md` —— 复杂度热点清单（跨层汇总）
- `04-streaming-refactor-plan.md` —— `serveWithExecutor()` 7 阶段 Pipeline 拆分方案

## 进度跟踪

本轮扫描已全部完成，各层报告的进度记录在**各报告文件内部**。
（原 README 指向的 `progress.md` 未随本轮产出落盘，故不保留该指针。）
