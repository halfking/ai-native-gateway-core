# 第七轮（MCP 网关批判式审计）收口清单

## 起点状态（实测）

- `HEAD` ＝ `1fa4915c8d`（第六轮台账笔）
- 工作树：Go 生产 6 文件 ＋ 测试 2 文件 ＋ 文档 2 文件 ＋ 台账（AGENTS.md）＋
  审计报告 `docs/audit/2026-12/2026-12-26-MCP网关批判式审计报告-第七轮.md`（untracked）
  ＋ `tasks/round7-plan.md`（untracked）
- **AGENTS.md ＝ 525,927B > 524,288B 上限 ⇒ `TestAgentsMdSizeRatchet` 红**
- `scripts/ursmcheck/agents_md_round_integrity_baseline.tsv` **缺 L484 行**

## ★ 并流后发现的两处号段冲突（★ 本轮自己撞出来的 ★）

### ① `origin/main` 已前进（★ fetch 后实测 ★）

- `origin/main` ＝ `5344c5baba`（本车道 `HEAD` ＝ `1fa4915c8d`）
- 上游多出：★ `7052e571c2`（并入 L481／L482／L483 三块）＋ `5344c5baba`
  （**并行车道的 L485／第 354 轮**）＋ L471 归档声明笔
- ⇒ ★ **`L484`／「第 353 轮」在 origin 侧仍为全 0** ⇒ 本车道号段**可保留**
  （四查：origin 主档段头 0／origin 归档档段头 0／origin manifest 首列 0／
  origin 声明册首列 0／他车道提交信息 0）

### ② 遗留编号 `R-L485-1..4` **已被并行车道占用** ⇒ 本车道改号

- origin/main 实测已占：`R-L485-1`／`R-L485-2`／`R-L485-3`／`R-L485-4`／
  `R-L485-5`（★ 并行车道 L485／第 354 轮的五条遗留 ★）
- ⇒ ★ 本车道 L484 块的遗留**改取 `R-L486-1..4`**（★ `R-L486-*` 与 `L486`／
  「第 355 轮」经 `git grep` 全历史（400 笔）实测**全 0** ⇒ 空闲 ★）
- ★ 这正是「★ 撞号在合并前改自己的号 ★」纪律的**第二次**应用
  （★ 前六轮各应用过一次：★ L476→L479／L477→L480／L471→L472 ★）

## 归档候选选定：L464

- 四查（★ 含 origin/main 侧 ★）：★ origin 主档段头 **1**（★ 即自身 ★）／
  origin 归档档段头 **0**／origin manifest 首列 **0**／origin 声明册首列 **0**／
  他车道提交信息 **1**（★ `f5417035a9`＝**它自己的创建笔** ★ ⇒ 零跨车道引用 ★）
- 体积：8 行正文（★ 归档后主档可腾出约 8.3 KB ★）
- 落地后主档实测余量必须 **≥ 25 KB**（★ 既有轮次的纪律 ★）

## 待办（按顺序）

1. 两阶段归档腾体积（声明笔先推 origin/main，再归档，再登记 manifest）
2. 追加 `agents_md_round_integrity_baseline.tsv` 的 L484 行（sections ①–⑭）
3. 复跑台账门（`TestAgentsMdRoundIntegrity` / `TestAgentsMdSizeRatchet` / archive 族 / docs 快照族）
4. 同步 `docs/mcp-gateway/04-operations.md`（已改，需核对与代码一致）
5. 负控实跑（改坏 ⇒ 必须变红 ⇒ 还原后 sha256 逐字节一致）
6. 全量读数：build / vet / gofmt / `go test ./mcp/` / `-race` / `cmd/gateway` MCP 子集 / lint
7. commit → merge --no-ff → push main
8. 211 标准脚本部署 ＋ 只读验收
9. handoff 提示词（下一轮）
10. HTML 图表总结（改动 ＋ 遗留）

## 不改边界

- 默认 Profile／转发广播聚合／fail-open 只用于外部账本／工具允许表通配语义／
  管理令牌裁决人 `"admin"`／未登记工具由上游裁定
- 零生产写／零 schema 变更／零凭据轮换（部署只换二进制）
