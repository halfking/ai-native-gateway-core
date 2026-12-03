# 代码清理建议

## 1. .bak 文件清理（✅ **已完成** — `52dbb2e67`）

> ★ 2026-12-04 订正：本节原写「优先级：高 / 建议操作 git rm …」，但该清理**已由 `52dbb2e67`
> （`chore(gateway): 移除过时的 .bak 文件`）执行完毕** ⇒ 实测 `git ls-files | grep -E '\.bak(10|11|12|8)?$'`
> = **0 条已跟踪**，下面的 `git rm` 命令现在会失败（文件不在索引里）。历史记录见 `docs/w51-context-removal-record.md`。

**问题**：
- 4 个 `.bak` 文件占用 1.8MB
- 来自 2 个月前提交（a5cc6d7fe4，2026-11-14）
- bak8 有语法错误（missing ','）
- 当前 main.go 已重构（**9,690 行** ★ 2026-12-04 订正：原写 9,760；实测 `git show HEAD:cmd/gateway/main.go | wc -l` = 9,690 vs bak 的 9,352-9,364 行）

**建议操作**：
```bash
git rm cmd/gateway/main.go.bak{8,10,11,12}
git commit -m "chore(gateway): 移除过时的 .bak 文件

4 个 .bak 文件（1.8MB）来自 2026-11-14，main.go 已完成 Phase 1-4 
重构（9,760 行），这些快照已无参考价值。bak8 存在语法错误。"
```

**风险评估**：低（Git 历史保留完整记录，可随时恢复）

---

## 2. W5.1 端点死代码（✅ **已完成** — `21884d5fa`）

> ★ 2026-12-04 订正：本节原写「优先级：中 / **需要 Owner 决策**」，但该处置**已由 `21884d5fa`
> （`refactor(domains): 移除 W5.1 context 端点死代码`）执行完毕** ⇒ 实测 `ls domains/context/` = **不存在**。

**问题**：
- `/v1/context/prepare` 注册已从 main.go 移除
- 实现代码原在 `domains/context/prepare.go`，**已随 `21884d5fa` 删除**（`ls domains/context/` 实测不存在）
- 测试文件存在但端点不可达

**建议操作**：
- **选项 A**：删除 `domains/context/` 目录（彻底移除）
- **选项 B**：保留代码，添加注释说明端点已下线（便于恢复）

**需要 Owner 决策**

---

## 3. 工作树管理

**当前状态**：
- `/private/tmp/wt-main`：分支已合入 main，工作树可保留（后续 Phase 继续用）或删除

**建议操作**（如果不再需要）：
```bash
cd ~/workspace/ai-native-tools/llm-gateway/llm-gateway-go-cursor
git worktree remove /private/tmp/wt-main
```

---

生成时间：2026-12-04 03:47
