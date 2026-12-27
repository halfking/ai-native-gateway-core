# 在 Orca 中继续本工作树的操作说明

> ★ 历史文档（2026-12-06）：记录当时在 Orca 中并行开发「IA 预览壳」的操作方式。
> 2026-12-26 起新左侧边栏已是**默认入口**（无需 `?ia=next`；旧版用 `?ia=current`），
> 当前工作树为 `main` 分支的 `llm-gateway-go-cursor`。下文旧目录名/旧分支/
> 「默认仍是旧菜单」等表述均为当时事实，保留作历史记录；现行口径见 [README.md](README.md)。

阅读日期：Asia/Shanghai 2026-12-06。  
**不要编造未核实的 GUI 点击路径**；下列以本机已核实事实为准。

## 1. 用哪一个目录 / 分支

| 项 | 值 |
|---|---|
| 目录 | `/Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-orca` |
| 分支 | `wt/ia-preview-20261206`（**无 upstream**，避免误推 origin/main） |
| **不要**用 | 旧烟测分支 `wt/orca-local-smoke-20261206`；不要用 `/Users/xutaohuang/orca/workspaces/llm-gateway-go-orca/orca-readme-smoke` |
| **不要**改 | `/Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go`（可能脏，并行主仓） |

未跟踪文件请保留不动：`opencode.json`、`.orca-demo-screenshots/`。

## 2. 打开 Orca

- 应用：`/Applications/Orca.app`
- CLI：优先 `/Applications/Orca.app/Contents/Resources/bin/orca`  
  （`~/.local/bin/orca` 与 app **1.4.215** 不完全兼容，勿依赖。）
- 将项目/工作目录指向上表「目录」。
- 入门指南：https://book.oiloil.org/articles/orca-from-scratch

## 3. 模型与供应商（已配置事实）

- Provider：`local` → `https://llm.itestu.cn/v1`
- 机械向任务包可用便宜模型：`glm-5.4` / `minimax-m3` / `glm-5.3-flash` 等
- **禁止**在文档、日志、任务包正文或命令行参数中写入/复述任何 API Key

## 4. 并行方式（保守）

- **主话题**只做协调：拆包、验收、合并决策；不与子话题抢同一文件。
- 每个子话题：**独立 worktree + 文件白名单**。
- 第一波并行建议 **2–3 个互不重叠**的包（多子话题并行能力尚未充分核实）。
- 任何包：**禁止**改默认真源 `NAV_GROUPS` / `navCounts.lock.json`（除非单独评审的默认切换工作，不在本预览线）。

## 5. 建议第一波

1. **Pack A**（文案打磨）— 与 Pack B 文件集不重叠 → 可并行  
2. **Pack B**（仅 `data-ia=next` 令牌微调整）— 可与 A 并行  
3. **Pack C**（仅 next 去 emoji）— 建议 A/B 合并或验收后再开，避免与 A 抢 `nav.ts`

主话题已完成的「预览壳」不要让子话题重写；子话题只在白名单内追加。

## 6. 每个子话题开工检查单

- [ ] worktree 基于 `wt/ia-preview-20261206` 当前 tip（含未提交预览壳）或按其说明 cherry/patch  
- [ ] 已读本包「允许 / 禁止」文件列表  
- [ ] 跑通包内要求的 vitest 门  
- [ ] 默认入口（不加 `?ia`）进入新 IA 左侧边栏；旧版回退加 `?ia=current`（2026-12-26 起现行口径；原文「默认仍是旧菜单」已过时）
- [ ] 不 commit，除非用户明确要求  

## 7. 回滚

- 丢弃本工作树未提交改动即可回到干净 `0d120e85e` 基线。  
- 预览壳与默认导航文件集分离：回滚预览不应需要改 `navCounts.lock.json`。
