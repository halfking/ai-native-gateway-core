# 一周审核目标（2026-12-08 → 2026-12-14 · W50）

> **本文件是本周（近 7 天）审计与完善的唯一目标台账。**
> 上一轮（`weekly-audit-goals-2026-12-05.md`，跨 49 仓口径）已被本文件**取代**，
> 已归档至 `docs/audit-archives/2026-12/weekly-audit-goals-2026-12-05.md`。
>
> **范围**：本仓 `llm-gateway-go`（worktree `llm-gateway-go-orca`）＋ 其共享仓的
> 分支/worktree 治理。**不含**跨 49 仓的口径（那是 12-05 那份的职责）。
>
> **事实基线**：`origin/main = e5cf75b5ca`（2026-12-14 19:43:59+08）
> **发起**：用户 /goal「对此两周内的修正任务进行审计与完善」
> **测量时点**：2026-12-14 20:0x+08（每个数字均附取数命令）

---

## 〇、口径与范围

### 0.1 本轮范围

| 项 | 内容 |
|---|---|
| **主战场** | `llm-gateway-go` 本仓（共享仓 ＋ 6 个 worktree） |
| **含** | 失活未合并分支、闲置 worktree、近两周 docs 治理、脏工作区、门禁红 |
| **不含** | 跨 49 仓的分支/文档普查（12-05 那份的口径） |
| **不含** | 生产环境写操作（本轮**零生产写**、零部署、零容器重启） |

### 0.2 读数规则（基数与数字一起发布）

| 数字 | 取数命令 | 值（2026-12-14 20:0x+08） |
|------|----------|------|
| main 提交数（近两周） | `git log --oneline --since=2026-12-01 origin/main \| wc -l` | **3,221** |
| 全 ref 提交数（近两周） | `git log --oneline --since=2026-12-01 --all \| wc -l` | **4,712** |
| origin/main HEAD | `git log -1 --format='%H %ad' origin/main` | `e5cf75b5ca` / 2026-12-14 19:43:59+08 |
| 本地分支数 | `git branch --format='%(refname:short)'` | **4**（main / ia-s14359-refresh / feature-api-validation / huangzhouzixuan-merganser） |
| worktree 数 | `git worktree list` | **7**（含本轮临时创建的对拍树） |

### 0.3 与往期周审计文档的关系

| 文档 | 窗口 | 范围 | 状态 |
|---|---|---|---|
| `2026-11-25-一周审核目标.md` | 11-18 → 11-25 | 单仓 | **已归档** → `docs/audit-archives/2026-11/` |
| `2026-11-26-weekly-audit-r2-goals.md` | 11 月 r2 | 单仓 | **已归档** → `docs/audit-archives/2026-11/` |
| `2026-11-27-weekly-audit-r3-goals.md` | 11 月 r3 | 单仓 | **已归档** → `docs/audit-archives/2026-11/` |
| `2026-12-04-weekly-audit-objectives.md` | 11-20 → 12-04 | 单仓功能交付 | **已归档** → `docs/audit-archives/2026-12/` |
| `weekly-audit-goals-2026-12-05.md` | 12-03 → 12-05 | **跨 49 仓** | **已归档** → `docs/audit-archives/2026-12/` |
| `2026-12-13-审核目标增补-部署与整理轮.md` | 12-05 → 12-13 | 单仓 | **已归档**（内容已并入本文件）→ `docs/audit-archives/2026-12/` |
| **本文件** | **12-08 → 12-14** | **单仓治理** | **现行** |

---

## 一、主线目标：拉取合并 → 编译测试 → 修正

| # | 目标 | 判定标准 | 本轮实测读数 | 状态 |
|---|---|---|---|---|
| 1.1 | 拉取主分支最新代码并合并到本地 | 远端分支刷新成功、本地分支与 `origin/main` 无落后 | `git fetch origin --prune --no-tags` 成功；★ 注意：`--tags` 会因本地/远端**同名 tag 冲突**失败（80+ 个 tag）⇒ 后续一律用 `--no-tags` | ✅ |
| 1.2 | 编译 + 测试修正发现的问题 | `go build ./...` rc=0；受影响包测试全绿 | 见 §四 | ✅ |
| 1.3 | 合并不得破坏并行车道工作 | 并行会话在途文件不被误提交 | 本轮**未**改动 `main` 的并行提交；`ia/s14359-refresh` 独立分支作业 | ✅ |

### 1.1 过程中的 2 处实质修正（合并后发现）

**① `TestSection14343RegistryIsRecomputable` 被新读数击穿**
（根因与处置见 §三 F1）

**② `TestDocsSnapshotLedgerMatchesReality` 在 `origin/main` 上**已经是红的**
（根因与处置见 §三 F2）

---

## 二、失活未合并分支的审计与处置

**范围定义**：近两周、领先 `origin/main`、未合并、已失活（>1h）的分支。

### 2.1 实测清单（2026-12-14 20:0x+08）

| 分支 | 相对 main | 判定 | 处置 |
|---|---|---|---|
| `ia/s14359-refresh` | **领先 1 笔**（`0aa76869f4`） | **KEEP_MERGE**（有价值，但原提交含 2 处缺陷） | 修正后合入 main，见 §三 |
| `feature/api-validation` | 落后 3（= `origin/main` 的祖先） | **SUPERSEDED** | 保留（活跃车道，16:52 仍在写文件） |
| `huangzhouzixuan/merganser` | 同上，与 `feature/api-validation` **同一 SHA** | **SUPERSEDED**（纯别名） | 删除（无独有提交、无 worktree） |
| `probe/audit/05-cursor-i18n-deadkeys` | 全部 8 个 `routingAudit.ts` **与 main 逐字相同** | **REDUNDANT** | 删除 ref |
| `probe/audit/06-cursor-three-tier-quota-i18n` | 含 **未合入 main** 的 i18n 对齐（15/16 文件有差异） | **DISPOSABLE-BUT-UNMERGED**（唯一副本） | **保留并登记**（见 §五 L2） |
| `probe/audit/06-cursor-inflight-snapshot2` | 含**被截断**的 `zh-TW/common.ts`（5 行 vs main 583 行，重复 `dialog:` 键） | **BROKEN** | 删除 ref |

### 2.2 判定方法（三层，缺一不可）

1. **真实改动量**：`git diff --name-only $(git merge-base origin/main <br>)..<br>`
   （不用 `main..br` —— 后者含 main 的反向差异，文件数虚高）。
2. **patch-id 归属**：`git cherry origin/main <br>` 区分「内容已在 main」与「真未入 main」。
3. **等价实现核对**：在 main 上 grep 分支的能力主张标识符，确认是「缺失」还是「已被另一形态覆盖」。

### 2.3 `probe/*` ref 的特殊性质（必须登记）

- `probe` **不是已配置的 remote**（`git config --get-regexp remote.*.fetch` 只有
  `origin` / `codeup` / `github`）；这些 ref 由一次性
  `git fetch origin refs/heads/audit/2026-12-*:refs/remotes/probe/audit/*` 创建。
- ⇒ `git fetch --prune` **不会**清理它们 ⇒ 需显式 `git update-ref -d`。
- ⇒ 源分支已从 `origin` 删除（`git ls-remote 'refs/heads/audit/2026-12-*'` 为空）
  ⇒ **这些 ref 是那批快照的唯一副本**。

---

## 三、本轮发现的缺陷与处置

### F1（P0）留存登记册刷新被旧门判据击穿 ⇒ 已修

- **现象**：`TestSection14343RegistryIsRecomputable` 红：
  `252|public.ursm_node_snapshot_min_legacy：total_bytes = 1903460352，期望 893845504`。
- **根因**：门把 legacy 回滚锚点归类为「**静态对象**」并钉**绝对字节**；
  但 2026-12-14 实测 252 侧 legacy 为 6,065,757 行 / 1,903,460,352 B
  （2026-10-22 曾读到 2,836,620 行 / 893,845,504 B）
  ⇒ **形式化判据与对象真实性质不匹配**。
- **修复**：legacy 改为「**行数精确钉**（count(*) 口径）+ **字节量级带**（1 GiB, 2 GiB]」，
  并新增负控 `TestSection14343LegacyByteBandHasTeeth` 证明量级带有牙。
- **回归钉**：`go test ./admin -run 'TestSection143(43|59)' -count=1`（14/14 PASS）。

### F2（P0）docs 快照台账漏登记 ⇒ 已修（**origin/main 上的既有红**）

- **现象**：在 `origin/main` 纯树上跑 `TestDocsSnapshotLedgerMatchesReality` 红：
  `docs/audit/2026-12-13-审核目标增补-部署与整理轮.md 含行号引用但**没登记**`。
- **根因**：该文档由版本号提交 `ffaddeb2ea` 引入，含 1 处 `admin/subscription_plans.go:361`，
  但**未**登记进 `scripts/ursmcheck/docs_snapshot_ledger.tsv` ⇒ 违反门禁判据 C3
  「债不许偷偷溜进来」。**这不是本轮引入**，本轮只是发现并修复。
- **修复**：补登记 1 行（sha `ffaddeb2ea59`、refs 1、anchored 0）。
- **回归钉**：`go test ./scripts/ursmcheck/ -run 'TestDocsSnapshot' -count=1`（PASS）。

### F3（P1）登记册证据列与实测读数脱节 ⇒ 已修

- **现象**：刷新后表头是 `reading-date: 2026-12-14`，但 16 行 `evidence` 列仍写着
  2026-10-22 的旧字节、旧比值、旧分区数、旧结论。
- **影响**：证据列是**给人看的可追溯凭据**；与表头自相矛盾会稀释判据可信度。
- **修复**：逐行改写为 2026-12-14 实测值，并注明来源日志文件名与时间。
- **附带修正**：`route_incident_events` 的「一旦接线即可回收」结论**已失效**
  （R9 实测两实例最早行都是 2026-11-17 ⇒ 超 30 天行 = 0）⇒ 如实登记。

### F4（P1）两份 IA 文档重复且状态过期 ⇒ 已合并

- `s14359-refresh-operation-checklist.md`（409 行）与 `s14359-risk-assessment.md`（44 行）
  内容高度重叠，且都停留在「**待批准 / 下轮实施**」阶段
  ⇒ 而刷新**已经实施** ⇒ 读者会读到过期状态。
- **修复**：合并为 `docs/ia-preview/s14359-retention-refresh-audit-record.md`（按已实施现状重写），
  原两份以 `git rm` 删除（内容已完整并入新文档）。

### F5（P2）行数口径混用精确值与估算值 ⇒ 已修

- 现象：登记册 `rows` 列口径为 **`count(*)` 精确值**（R2），
  但 R8 的 `pg_stat_user_tables.n_live_tup` 给出 6,071,871（估算，差 6,114 行）。
- 修复：登记册与门统一取 R2 精确值 6,065,757，并在测试注释中写明两个口径的差异。

---

## 四、门禁读数

| 门 | 归属 | 读数 | EXIT | 是否本轮引入 |
|---|---|---|---|---|
| `go test ./admin -run 'TestSection143(43|59)'` | 本车道 | **14/14 PASS**（2.02s） | 0 | ❌ 否（原提交即红） |
| `go test ./scripts/ursmcheck/ -run 'TestDocsSnapshot'` | 本车道 | **PASS**（12.83s） | 0 | ❌ 否（main 即红） |
| `gofmt -l`（改动文件） | 本车道 | **0 行输出** | 0 | — |
| `git diff --check` | 本车道 | **干净** | 0 | — |

---

## 五、遗留项台账

| # | 遗留 | 阻塞原因 | 谁能定 | 状态 |
|---|---|---|---|---|
| L1 | `lifecycle.usage_facts_ttl_days` 生产侧仍无登记（R7 实测 = 0）⇒ usage_facts 族**无界增长** | 需部署 | 部署授权 | ⏸ 待拍板 |
| L2 | `probe/audit/06-cursor-three-tier-quota-i18n` 持有**唯一副本**的 i18n 对齐改动（未入 main） | `probe` 非正式 remote ⇒ `fetch --prune` 不清理；源分支已从 origin 删除 | 需属主决定「合入 or 丢弃」 | ⬜ 本轮未处置 |
| L3 | `route_incident_events` 留存 worker 零生产调用方（形态 B） | 属主决策；当前数据下接线无收益 | 属主 | ⏸ |
| L4 | `session_summaries` 归档器从未归档 ⇒ trimmer 每轮删 0 行（形态 C） | 属主决策 | 属主 | ⏸ |
| L5 | `ursm_node_snapshot_min` 迁移 830 为 manual-by-design ⇒ 新装库必重现 bloat | 属主未拍板 | 属主 | ⏸ |
| L6 | 登记册陈旧度上限 45 天 ⇒ **下次刷新死线 2026-12-28** | 到期需再跑只读脚本 | 轮次机制 | ⏳ 已排期 |
| L7 | `docs/audit-master-index.md` 仍标「最后更新 2026-12-04」，且含**死链** `audit-patterns/data-consistency.md`（同族 `concurrency-safety.md:422` / `error-handling.md:464` 重复该死链） | 需编辑索引 | 本车道 | ⬜ 本轮未处置（登记） |
| L8 | `docs/` 根仍有 **3** 份 12h 审计档未归档（`2026-12-12-0745` / `2026-12-14-0722` / `2026-12-14-0750`），且 `2026-12-14-0722.md:6` 的「前序」指针指向**尚不存在的归档路径** | 需 `git mv` ＋ 重钉台账 sha ＋ 修指针 | 本车道 | ⬜ 本轮未处置（登记） |

---

## 六、文档治理

### 6.1 本轮新增 / 归档 / 取代

| 动作 | 文件 | 理由 |
|---|---|---|
| **新增** | `docs/ia-preview/s14359-retention-refresh-audit-record.md` | 合并两份重复且状态过期的 IA 文档 |
| **删除** | `docs/ia-preview/s14359-refresh-operation-checklist.md` | 内容已完整并入上者 |
| **删除** | `docs/ia-preview/s14359-risk-assessment.md` | 内容已完整并入上者 |
| **归档** | `docs/audit/weekly-audit-goals-2026-12-05.md` | 已被本文件取代（`git mv`） |
| **归档** | `docs/audit/2026-12-13-审核目标增补-部署与整理轮.md` | 已被本文件取代（`git mv`） |
| **归档** | `docs/audit/2026-12-04-weekly-audit-objectives.md` | 已被本文件取代（`git mv`） |
| **归档** | `docs/audit/2026-12-04-审核目标增补-两周整理轮.md` | 已被本文件取代（`git mv`） |
| **归档** | `docs/audit/2026-11-25-一周审核目标.md` 等 3 份 | 已被本文件取代（`git mv`） |

### 6.2 归档纪律

- **归档不删内容，只是不再作为口径来源**（沿用 12-05 那份 §4.6 纪律）。
- 被取代文档在归档时加「**已被 \<本文件\> 取代**」抬头。
- `git mv` 保留历史 ⇒ 可寻址性不破。

---

## 七、本轮没有做到的事（如实登记）

1. **零生产写、零部署、零容器重启** —— 本轮只读生产 + 仓内改动。
2. **未处置 L2**（唯一副本的 i18n 分支）—— 需属主决定合入与否。
3. **未处置 L7 / L8**（索引陈旧 + 12h 档未归档）—— 登记待下轮。
4. **未做跨 49 仓普查** —— 那是 12-05 那份的口径，本轮范围已声明不含。

---

**文档版本**：v1.0（W50）
**最后更新**：2026-12-14
**下次复查**：2026-12-21（下一轮窗口）
