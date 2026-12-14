# 审计文档路径重定向说明（2026-12-15 · W51 轮）

> 本文件是 `docs/audit-archives/` 归档搬移的**路径重定向索引**。
>
> **为什么需要它**：W51 轮把 12 份散落在 `docs/` 根目录的历史审计档搬进了
> `docs/audit-archives/YYYY-MM/`（**正文零改动**，仅路径搬移）。
> 仓内仍有 **73 处**纯文本溯源标注写着**旧路径**（形如
> `docs/96小时内修订审计-20261007-1350.md §十四`）。
>
> ★ 那 73 处**不是 markdown 链接** ⇒ **不构成死链** ⇒门禁不判 ⇒
> ★ 本轮**刻意不改**它们的正文（★ 改正文会连带改动行号引用 ⇒
> ★ 触发行号真错门 ⇒ 成本远大于收益 ★）⇒ ★ 改用本映射表承载可寻址性 ★。
>
> 取数命令（★ 可复算 ★）：
> ```bash
> for f in 24h审计第十八轮-20261001-1040.md 24h审计第三十轮-20261002.md \
>          24h审计第三十一轮-20261002.md 24h审计第三十二轮-20261002.md \
>          24h审计第三十三轮-20261003.md 24h审计第三十四轮-20261003.md \
>          24h审计第三十六轮-20261003.md 24h审计第三十八轮-20261003.md \
>          24h审计第二十八轮-20261002.md 96小时内修订审计-20261007-1350.md \
>          96小时内修订审计-20261022-0345.md 24小时内修订审计-20261114-1630.md; do
>   echo "$f: $(grep -rl --include='*.md' --include='*.go' --include='*.py' \
>                 --include='*.tsv' -F "docs/$f" . 2>/dev/null \
>                 | grep -v '^./docs/audit-archives' | wc -l) 处入链"
> done
> ```

---

## 📋 路径映射表（旧路径 → 新路径）

| 旧路径 | 新路径 |
|---|---|
| `docs/24h审计第十八轮-20261001-1040.md` | `docs/audit-archives/2026-10/24h审计第十八轮-20261001-1040.md` |
| `docs/24h审计第二十八轮-20261002.md` | `docs/audit-archives/2026-10/24h审计第二十八轮-20261002.md` |
| `docs/24h审计第三十轮-20261002.md` | `docs/audit-archives/2026-10/24h审计第三十轮-20261002.md` |
| `docs/24h审计第三十一轮-20261002.md` | `docs/audit-archives/2026-10/24h审计第三十一轮-20261002.md` |
| `docs/24h审计第三十二轮-20261002.md` | `docs/audit-archives/2026-10/24h审计第三十二轮-20261002.md` |
| `docs/24h审计第三十三轮-20261003.md` | `docs/audit-archives/2026-10/24h审计第三十三轮-20261003.md` |
| `docs/24h审计第三十四轮-20261003.md` | `docs/audit-archives/2026-10/24h审计第三十四轮-20261003.md` |
| `docs/24h审计第三十六轮-20261003.md` | `docs/audit-archives/2026-10/24h审计第三十六轮-20261003.md` |
| `docs/24h审计第三十八轮-20261003.md` | `docs/audit-archives/2026-10/24h审计第三十八轮-20261003.md` |
| `docs/96小时内修订审计-20261007-1350.md` | `docs/audit-archives/2026-10/96小时内修订审计-20261007-1350.md` |
| `docs/96小时内修订审计-20261022-0345.md` | `docs/audit-archives/2026-10/96小时内修订审计-20261022-0345.md` |
| `docs/24小时内修订审计-20261114-1630.md` | `docs/audit-archives/2026-11/24小时内修订审计-20261114-1630.md` |
| `docs/audit/weekly-audit-goals-2026-W50.md` | `docs/audit-archives/2026-12/weekly-audit-goals-2026-W50.md` |

---

## 🔍 入链分布（谁还在引用旧路径）

| 引用者 | 处数 | 形态 |
|---|---|---|
| `AGENTS-archive-20261031.md` | 15 | 归档主档正文里的溯源标注 |
| `LESSONS.md` | 12 | `- 溯源：R56 轮（2026-10-21）`docs/96小时内修订审计-20261007-1350.md` §十四` |
| `docs/operations/2026-11-23-211配置优化执行报告.md` | 4 | 散文溯源 |
| `docs/audit/playbook/runs/R89–R98-2026-10-0{2,3}/README.md` | 8 | `入口：docs/24h审计第N轮-…md §四` |
| `docs/audit/2026-10-*`（22 份轮次档） | 30 | 轮间衔接标注（`入口 = docs/… §四`） |
| `scripts/ursmcheck/section_numbering_uniqueness_test.go` | 1 | **门禁源码里的路径常量**（读的是本地文件） |
| `scripts/mutate-section-numbering-gate.py` | 1 | 同上（变异脚本的还原目标） |
| 其余 | 余量 | 散文溯源 |

---

## ⚠️ 门禁源码里的硬编码路径（★ 已跟着改 ★）

★ `scripts/ursmcheck/section_numbering_uniqueness_test.go` 的 `runbookPath` 常量与
★ `scripts/mutate-section-numbering-gate.py` 的 `RUNBOOK_REL` 都硬编码了
★ `docs/96小时内修订审计-20261007-1350.md` ⇒ ★ 搬移后**该门直接报红**
★ （`读 ../../docs/96小时内修订审计-20261007-1350.md 失败：no such file or directory`）
★ ⇒ ★ **已改为新路径**。
★ 豁免表 `exemptedSectionCounts` 以 `runbookPath` **常量**为键 ⇒ ★ **只改常量、
★ 豁免条目自动跟随** ⇒ ★ 读数不变（`go test ./scripts/ursmcheck -run TestSectionNumber` = ok）。

★ ★★ **给下一轮的判据 ★★**：★ 「搬移后**只改台账路径**」**不够** ——
★ **凡是把某文件路径写死在源码／脚本／配置里的，搬移后都必须一并跟进**，
★ 否则那套门禁会**直接读不到文件而报红**（★ 而这与「门禁发现真错」是两件事 ★）。★★

---

**文档版本**：v1.0（W51）
**最后更新**：2026-12-15
