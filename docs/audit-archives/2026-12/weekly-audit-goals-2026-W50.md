# 一周审核目标（2026-12-08 → 2026-12-14 · W50）

> **本文件是本周（近 7 天）审计与完善的唯一目标台账。**
> 上一轮（`weekly-audit-goals-2026-12-05.md`，跨 49 仓口径）已被本文件**取代**，
> 已归档至 `docs/audit-archives/2026-12/weekly-audit-goals-2026-12-05.md`。
>
> **范围**：本仓 `llm-gateway-go`（worktree `llm-gateway-go-orca`）＋ 其共享仓的
> 分支/worktree 治理。**不含**跨 49 仓的口径（那是 12-05 那份的职责）。
>
> **事实基线**：`origin/main = c8c5245914`（2026-12-14 21:2x+08）
> **发起**：用户 /goal「对此两周内的修正任务进行审计与完善」
> **测量时点**：2026-12-14 20:0x–21:3x+08（每个数字均附取数命令）
> **本轮产出**：8 项缺陷已修 · 12 个对象已清理 · 4 笔提交已推 origin/main 与 github 镜像
> **HTML 总结**：`docs/audit/weekly-audit-2026-W50.html`（生成器 `scripts/audit/gen_w50_audit_summary_html.py`）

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

| 数字 | 取数命令 | 值（2026-12-14 21:3x+08） |
|------|----------|------|
| main 提交数（近两周） | `git log --oneline --since=2026-12-01 origin/main \| wc -l` | **3,221**（轮初读数） |
| 全 ref 提交数（近两周） | `git log --oneline --since=2026-12-01 --all \| wc -l` | **4,712**（轮初读数） |
| origin/main HEAD | `git log -1 --format='%H %ad' origin/main` | `c8c5245914` / 2026-12-14 21:2x+08 |
| 本轮提交 | `git log --oneline e5cf75b5ca..c8c5245914` | **4 笔**（含 1 笔合并） |
| 本轮改动文件 | `git diff --name-only e5cf75b5ca..c8c5245914 \| wc -l` | **30**（+1097 / −57） |
| 本地分支数 | `git branch --format='%(refname:short)'` | **2**（main + `audit/w50-followup`＝本会话工作树） |
| worktree 数 | `git worktree list` | **2**（轮初 7 → 清理 5 个） |
| 清理对象 | 见 §二 | **12**（分支 4 + worktree 5 + ref 3） |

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

### 2.1 实测清单（2026-12-14 21:3x+08 · 处置已完成）

| 分支 | 相对 main | 判定 | 处置 |
|---|---|---|---|
| `ia/s14359-refresh` | **领先 1 笔**（`0aa76869f4`） | **KEEP_MERGE**（有价值，但原提交含 2 处缺陷） | 修正后合入 main（`3ca534eb67`），随后删除分支 |
| `feature/api-validation` | 落后 3（= `origin/main` 的祖先） | **KEEP_MERGE**（唯一内容未提交到任何 ref） | 提交 3 文件（`963e1645a7`）→ 合入 main（`fa1f33aa00`）→ 删除分支与 worktree |
| `huangzhouzixuan/merganser` | 同上，与 `feature/api-validation` **同一 SHA** | **SUPERSEDED**（纯别名） | 删除 |
| `huangzhouzixuan/cabezon` / `loach` | 与 main 同 SHA、干净 | **SUPERSEDED**（并行车道新建、ahead=0） | 删除分支与 worktree |
| `probe/audit/05-cursor-i18n-deadkeys` | 8 个 `routingAudit.ts` **与 main 逐字相同**（实测 8/8 SAME） | **REDUNDANT** | 删除 ref |
| `probe/audit/06-cursor-three-tier-quota-i18n` | 15/16 文件与 main 不同（实测 15 DIFF / 1 SAME） | **DISPOSABLE-BUT-UNMERGED**（唯一副本） | **先保全为 tag** `archive/probe-cursor-three-tier-quota-i18n-20261214`（已推 origin）→ 再删 ref |
| `probe/audit/06-cursor-inflight-snapshot2` | `zh-TW/common.ts` 仅 **5 行**且 `dialog:` 键**重复 2 次**（main 583 行 / 1 键） | **BROKEN** | 删除 ref |

### 2.1′ worktree 清理明细

| worktree | 判定依据 | 处置 |
|---|---|---|
| `llm-gateway-go-v1acct` | 暂存区要删的两份文档在 main 上**都存在**（其中一份已被本轮归档）⇒ 陈旧残留而非在途工作；最后活动 12 小时前 | 丢弃陈旧暂存区（`git reset` + `git checkout main -- .`）→ 状态归零 → 移除 |
| `orca/…/merganser` | 唯一内容（3 个未跟踪文件）已提交到 `feature/api-validation` 并合入 main | 移除 |
| `/private/tmp/gate-base` | detached @ main 祖先 `e1c089682a`；唯一未跟踪文件 `admin/marketplace_race_test.go` 是 main 上 `admin/marketplace_concurrency_test.go`（更强：含丢更新断言）的**弱化重复** | 移除 |
| `/private/tmp/lgw-deploy-main` | detached @ main 祖先 `dc15d50146`；仅版本戳差异（main 已是 3257） | 移除 |
| `/private/tmp/lgw-maincheck` | 本轮自建的 origin/main 对拍树 | 移除 |
| `llm-gateway-go-orca`（本会话） | 全部提交已在 origin/main | 保留为 `audit/w50-followup`（会话工作目录） |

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

### F6（P1）API 文档按推测写，与实现 5 处不符 ⇒ 已修

- `docs/api/provider-management-api.md` ＋ `docs/api/model-catalog-api.md`
  原版是按**推测的契约**写的，与 `admin/providers.go` / `admin/models.go` 实测不符：
  ① 创建返回实为 **200 + `{id, message}`**（文档写 201 + 完整对象）；
  ② 更新端点实为 **PATCH**（文档写 PUT；发 PUT 会 405）；
  ③ `GET /api/providers` 实为**裸数组**（文档写 `{providers:[...]}` 包装）；
  ④ `GET /api/models` 实为 **`{total, items}`**（文档写 `{models,total,limit,offset}`）；
  ⑤ `/api/models` 的过滤参数实为 **status / family / modality**
  （文档写的 vendor / search / limit / offset **实现里不存在** ⇒ 传了静默失效）。
- 修复：按实现实测逐条重写两份文档。

### F7（P1）恒绿测试：零断言的功能验证 ⇒ 已修

- 现象：`TestAPIEndpoints_FunctionalVerification` 只有 `t.Logf` ⇒ **零断言**
  ⇒ 它对任何实现回归都**永远绿** ⇒ 等于没有门。
- 修复：改为逐端点**真调用**对应 handler + 断言状态码与响应体是**合法非空 JSON**
  （9 个子用例）。

### F8（P2）归档搬移后台账未重钉（origin/main 既有红）⇒ 已修

- 现象：`ff8f478529` 改了 `docs/audit/2026-12-07-Codex-web_search误判为远端态-根修.md`
  却未更新登记册 sha ⇒ `TestDocsSnapshotLedgerIsFresh` 红
  （在 origin/main 纯树复现同样红）。
- 修复：按既有协议（`3b8f3d58a2`）按当前路径重钉。

---

## 四、门禁读数

| 门 | 归属 | 读数 | EXIT | 是否本轮引入 |
|---|---|---|---|---|
| `go build ./...` | 本车道 | **0**（无编译错误） | 0 | — |
| `go vet ./admin/ ./scripts/ursmcheck/` | 本车道 | **0**（无 vet 告警） | 0 | — |
| `gofmt -l`（3 个改动 .go） | 本车道 | **0 行输出** | 0 | — |
| `go test ./admin -run 'TestSection143(43|59)\|TestProviderManagementAPI\|TestModelCatalogAPI\|TestAPIEndpoints'` | 本车道 | **35 PASS**（含子用例） | 0 | ❌ 否（原提交即红） |
| `go test ./scripts/ursmcheck/ -run 'TestDocsSnapshot\|TestAgentsMd'` | 本车道 | **ok 22.497s** | 0 | ❌ 否（main 即红） |
| `go test ./admin`（全包） | 并行车道 | **1 红**：`TestAdminSQLDoesNotReferenceUndeliveredSchema` | 1 | ❌ 否（origin/main 纯树复现同样红；豁免表已认领，到期 2027-01-10） |

---

## 五、遗留项台账

| # | 遗留 | 阻塞原因 | 谁能定 | 状态 |
|---|---|---|---|---|
| L1 | `lifecycle.usage_facts_ttl_days` 生产侧仍无登记（R7 实测 = 0）⇒ usage_facts 族**无界增长** | 需部署 | 部署授权 | ⏸ 待拍板 |
| L2 | `probe/audit/06-cursor-three-tier-quota-i18n` 持有**唯一副本**的 i18n 对齐改动（未入 main） | `probe` 非正式 remote ⇒ `fetch --prune` 不清理；源分支已从 origin 删除 | 需属主决定「合入 or 丢弃」 | ⬜ **已保全为 tag** `archive/probe-cursor-three-tier-quota-i18n-20261214`（已推 origin）⇒ 不再丢失 |
| L3 | `route_incident_events` 留存 worker 零生产调用方（形态 B） | 属主决策；当前数据下接线无收益 | 属主 | ⏸ |
| L4 | `session_summaries` 归档器从未归档 ⇒ trimmer 每轮删 0 行（形态 C） | 属主决策 | 属主 | ⏸ |
| L5 | `ursm_node_snapshot_min` 迁移 830 为 manual-by-design ⇒ 新装库必重现 bloat | 属主未拍板 | 属主 | ⏸ |
| L6 | 登记册陈旧度上限 45 天 ⇒ **下次刷新死线 2026-12-28** | 到期需再跑只读脚本 | 轮次机制 | ⏳ 已排期 |
| L7 | `docs/audit-master-index.md` 仍标「最后更新 2026-12-04」，且含**死链** `audit-patterns/data-consistency.md`（同族 `concurrency-safety.md:422` / `error-handling.md:464` 重复该死链） | 需编辑索引 | 本车道 | ⬜ 本轮未处置（登记） |
| L8 | `TestAdminSQLDoesNotReferenceUndeliveredSchema` 在 admin 包仍红 | 366_subscription_plans.sql 未投递族；豁免表已认领（到期 2027-01-10） | 并行车道 | ⏸ 既有红 |
| L9 | `docs/audit-master-index.md` 的月归档计数陈旧（标「2026-12: 6 份」，实际 `docs/audit-archives/2026-12/` 40 份 ＋ `docs/audit/2026-12/` 49 份） | 同 L7 | 本车道 | ⬜ 本轮未处置（登记） |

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
| **归档** | `docs/12小时内修订审计-2026-12-12-0745.md` / `-14-0722.md` / `-14-0750.md` | 12h 档归入 `docs/audit-archives/2026-12/` ⇒ ★ **docs 根目录已无 12h 散落档** ★；连带修好 `…-14-0722.md:6` 那条指向**尚不存在**归档路径的「前序」死指针 |
| **新增** | `docs/audit/weekly-audit-2026-W50.html` ＋ `scripts/audit/gen_w50_audit_summary_html.py` | 本轮 HTML 总结 ＋ 可复算的生成器 |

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
