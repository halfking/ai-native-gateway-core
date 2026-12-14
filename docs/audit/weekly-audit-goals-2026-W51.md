# 一周审核目标（2026-12-08 → 2026-12-14 · W51）

> **本文件是本轮（近 7 天）审计与完善的唯一目标台账。**
> 上一轮（`weekly-audit-goals-2026-W50.md`）已被本文件**取代**，
> 已归档至 `docs/audit-archives/2026-12/weekly-audit-goals-2026-W50.md`。
>
> **范围**：本仓 `llm-gateway-go`（worktree `llm-gateway-go-orca`）＋ 其共享仓的
> 分支/worktree/ref 治理。**不含**跨 49 仓的口径（那是 12-05 那份的职责）。
>
> **事实基线**：`origin/main = c8c6d19789`（2026-12-14 21:36+08）
> **发起**：用户 /goal「对此两周内的修正任务进行审计与完善」
> **测量时点**：2026-12-14 21:4x–23:0x+08（每个数字均附取数命令）
> **本轮产出**：3 项缺陷已修 · 13 份文档已归档 · 2 个陈旧 ref 已清理 · 1 个新模式文档已建
> **HTML 总结**：`docs/audit/weekly-audit-2026-W51.html`（生成器 `scripts/audit/gen_w51_audit_summary_html.py`）

---

## 〇、口径与范围

### 0.1 本轮范围

| 项 | 内容 |
|---|---|
| **主战场** | `llm-gateway-go` 本仓（共享仓 ＋ 3 个 worktree） |
| **含** | 失活未合并分支、闲置 worktree、陈旧 ref、docs 治理、i18n 遗留分支裁决、门禁红 |
| **不含** | 跨 49 仓的分支/文档普查（12-05 那份的口径） |
| **不含** | 生产环境写操作（本轮**零生产写**、零部署、零容器重启） |
| **不含** | 并行车道的**在途**工作（见 §二 2.4） |

### 0.2 读数规则（基数与数字一起发布）

| 数字 | 取数命令 | 值（2026-12-15 00:2x+08） |
|------|----------|------|
| main 提交数（近一周） | `git log --oneline --since=2026-12-08 origin/main \| wc -l` | **197** |
| 全 ref 提交数（近一周） | `git log --oneline --since=2026-12-08 --all \| wc -l` | **232** |
| origin/main HEAD | `git rev-parse origin/main` | `c8c6d19789` / 2026-12-14 21:36+08 |
| 本轮提交 | `git log --oneline origin/main..HEAD` | **6 笔**（归档搬移 1 ＋ 台账/索引/门禁 4 ＋ 补记对拍 1） |
| 本地分支数 | `git branch --format='%(refname:short)' \| wc -l` | **3**（main + `audit/w50-followup` + 并行 `docs/readme-refresh-20261214`） |
| worktree 数 | `git worktree list \| wc -l` | **3**（含并行 `llm-gateway-go-readme-20261214`） |
| 未入 main 的 ref 数 | `git for-each-ref refs/remotes \| grep -v <main-sha> \| wc -l` | **0**（轮初 2 → 本轮清理 2 个） |
| docs 根目录 md 数 | `ls docs/*.md \| wc -l` | **226**（轮初 238 → 归档 12 份） |
| docs 根目录散落审计档 | `find docs -maxdepth 1 -type f -name "*.md" \| grep -cE "24h\|96h\|审计第\|修订审计"` | **0**（轮初 12） |
| 月归档文档数 | `ls docs/audit-archives/YYYY-MM/*.md \| wc -l` | 10月 **70** / 11月 **50** / 12月 **48** |
| 工作区审计产物 | `ls docs/audit/2026-12/*.md \| wc -l` | **35** 份 md（另含压测日志/截图/JSON，不计入月归档） |
| 模式文档数 | `ls docs/audit-patterns/*.md \| wc -l` | **3**（轮初 2） |

### 0.3 与往期周审计文档的关系

| 文档 | 窗口 | 范围 | 状态 |
|---|---|---|---|
| `2026-11-25-一周审核目标.md` | 11-18 → 11-25 | 单仓 | **已归档** → `docs/audit-archives/2026-11/` |
| `2026-11-26-weekly-audit-r2-goals.md` | 11 月 r2 | 单仓 | **已归档** → `docs/audit-archives/2026-11/` |
| `2026-11-27-weekly-audit-r3-goals.md` | 11 月 r3 | 单仓 | **已归档** → `docs/audit-archives/2026-11/` |
| `2026-12-04-weekly-audit-objectives.md` | 11-20 → 12-04 | 单仓功能交付 | **已归档** → `docs/audit-archives/2026-12/` |
| `weekly-audit-goals-2026-12-05.md` | 12-03 → 12-05 | **跨 49 仓** | **已归档** → `docs/audit-archives/2026-12/` |
| `2026-12-13-审核目标增补-部署与整理轮.md` | 12-05 → 12-13 | 单仓 | **已归档** → `docs/audit-archives/2026-12/` |
| `weekly-audit-goals-2026-W50.md` | 12-08 → 12-14 | 单仓治理 | **已归档** → `docs/audit-archives/2026-12/` |
| **本文件** | **12-08 → 12-14（收尾轮）** | **单仓治理** | **现行** |

> ⚠️ **窗口说明（如实登记）**：本轮在 2026-12-14 执行，落在 W50 窗口
> （12-08 → 12-14）之内。交接文档称「下一轮窗口为 2026-12-15 → 2026-12-21」，
> 但该窗口尚未开始 ⇒ 本轮定性为 **W50 窗口的收尾轮**，台账沿用 W51 编号
> 以承接 W50 的未决遗留项（L2 / L7 / L9）。**下一个真正的窗口是 12-15 → 12-21**，
> 届时需另建台账（建议 `weekly-audit-goals-2026-W52.md`）。

---

## 一、主线目标：拉取合并 → 编译测试 → 修正

| # | 目标 | 判定标准 | 本轮实测读数 | 状态 |
|---|---|---|---|---|
| 1.1 | 拉取主分支最新代码并合并到本地 | 远端分支刷新成功、本地分支与 `origin/main` 无落后 | `git fetch origin --prune --no-tags` 成功；`git rev-list --left-right --count main...origin/main` = **0/0** | ✅ |
| 1.2 | 裁决上一轮未决遗留项 | L2 / L7 / L9 全部有明确裁决与证据 | 见 §三 F1 / F3 / F4 | ✅ |
| 1.3 | 合并不得破坏并行车道工作 | 并行会话在途文件不被误提交 | 并行 `docs/readme-refresh-20261214`（@ `8d5cbdcfef`）**未被触碰**；★ 并行会话在窗口内新推 4 笔（`origin/main` 前进到 `0a5c085ea2`）⇒ ★ 本轮已 **rebase** 后再推（★ 台账重钉后复跑门禁全绿 ★） | ✅ |
| 1.4 | 编译 + 测试修正发现的问题 | `go build ./...` rc=0；受影响包测试全绿 | 见 §五 | ✅ |

### 1.1 fetch 纪律（沿用 W50）

★ `git fetch --all --tags` 会因本地/远端**同名 tag 冲突**失败并中止（80+ 个 tag）
⇒ **后续一律用 `git fetch origin --prune --no-tags`**。

---

## 二、分支 / worktree / ref 的审计与处置

### 2.1 三层判定法（缺一不可，沿用 W50）

1. **真实改动量**：`git diff --name-only $(git merge-base origin/main <br>)..<br>`
   （不用 `main..br` —— 后者含 main 的反向差异，文件数虚高）。
2. **patch-id 归属**：`git cherry origin/main <br>` 区分「内容已在 main」与「真未入 main」。
3. **等价实现核对**：在 main 上 grep 分支的能力主张标识符，确认是「缺失」还是「已被另一形态覆盖」。

### 2.2 本轮实测清单

| 对象 | 相对 main | 判定 | 处置 |
|---|---|---|---|
| `codeup/ia/s14359-refresh` | `0aa76869f4` **已是 origin/main 的祖先**（`git merge-base --is-ancestor` = true） | **STALE-TRACKING-REF**（远端分支已不存在：`git ls-remote --heads codeup` 只返回 `refs/heads/main`） | ✅ **已删除本地陈旧跟踪引用** |
| `probe/audit/06-cursor-three-tier-quota-i18n` | `12b9c2c2a4`，与 tag `archive/probe-cursor-three-tier-quota-i18n-20261214` **同 SHA** | **SUPERSEDED-BY-TAG**（tag 已推 origin，内容有唯一副本） | ✅ **已删除本地 ref**（L2 裁决见 §三 F1） |
| `docs/readme-refresh-20261214` | `8d5cbdcfef`，**领先 main 1 笔**（`git cherry` = `+`），改动 `README.md` + `README.zh-CN.md`（+175 / −1170） | **IN-FLIGHT**（并行车道 22:56 刚提交，内容未入 main） | ⏸ **不处置**（在途工作只登记） |
| `llm-gateway-go-readme-20261214`（worktree） | 工作树干净，绑定上行分支 | **IN-FLIGHT** | ⏸ **不处置** |
| `llm-gateway-go`（worktree） | `@ c8c6d19789` `[main]` | 主工作树 | 保留 |
| `llm-gateway-go-orca`（worktree） | `@ c8c6d19789` `[audit/w50-followup]` | 本会话工作目录 | 保留 |

### 2.3 `probe/*` ref 的特殊性质（沿用 W50 登记）

- `probe` **不是已配置的 remote**（`git config --get-regexp remote.*.fetch` 只有
  `origin` / `codeup` / `github`）；这些 ref 由一次性
  `git fetch origin refs/heads/audit/2026-12-*:refs/remotes/probe/audit/*` 创建。
- ⇒ `git fetch --prune` **不会**清理它们 ⇒ 需显式 `git update-ref -d`。
- ⇒ **本轮实测该 ref 仍在**（W50 台账 §2.1 声称已删）⇒ **W50 的处置声明与实际状态不符**
  ⇒ 本轮据实修正。

### 2.4 并行车道在途工作（不处置的理由）

- 分支 `docs/readme-refresh-20261214`（`8d5cbdcfef`，作者 `huangzhouzixuan`，
  提交时刻 **2026-12-14 22:56**）与 worktree
  `llm-gateway-go-readme-20261214`（工作树**干净**）是**刚刚交付**的在途工作。
- 其内容（README 大改，−1170/+175 行）**未入 main**，内容有价值且**尚未被任何门禁覆盖**。
- ⇒ 本轮**不合入、不删除、不改其文件** ⇒ 只登记，等属主决定其去留。

---

## 三、本轮发现的缺陷与处置

### F1（P1）L2：唯一副本的 i18n 分支原样合入会引入 5 处界面缺陷 ⇒ **裁决丢弃**

- **背景**：`probe/audit/06-cursor-three-tier-quota-i18n` 持有唯一副本的「三档配额 i18n 对齐」改动
  （16 个 locale 文件 × 2 个模块），W50 已保全为 tag `archive/probe-cursor-three-tier-quota-i18n-20261214`。
- **本轮裁决方法**：不整树合并（tag 是 2026-12-06 的**旧快照**，main 在此之后已有大量改进
  ——插件管理 i18n 键族、L404/L407 等；整树 diff 会回退这些改进）⇒
  改为**只取该快照自身的 16 文件改动**（`git diff <第一父> <tag>`），逐条核对。
- **实测（把 tag 的 16 个文件原样套到 main 上）**：
  `npx vitest run src/i18n/callSitePlaceholderArgs.test.ts` ⇒ **当场报红 5 处**：

  | 调用点 | 缺失占位符 |
  |---|---|
  | `views/StandardModelPricingView.vue:827` `standardModelPricing.page.title` | `{name}` |
  | `views/StandardModelPricingView.vue:841` `standardModelPricing.settings.title` | `{name}` |
  | `views/StandardModelPricingView.vue:909` `standardModelPricing.globalModelFilter.title` | `{name}` |
  | `views/StandardModelPricingView.vue:1171` `standardModelPricing.history.title` | `{name}` |
  | `views/billing/WindowQuotaUsage.vue:476` `windowQuota.error.notTokenPlanMode` | `{mode}` |

  ⇒ 运行时后果：vue-i18n v9 把未传的占位符替换成**空串** ⇒ 界面上出现**空括号**。
- **逐条对照裁决**：

  | tag 改动 | main 现状 | 裁决 |
  |---|---|---|
  | `editModal.title` + `{name}` | main 已有，且调用点 `:1217` 已传 `{ name: editRow.display_name }` | 已覆盖，丢弃 |
  | `windowQuota.error.{invalidLimit,invalidPolicy}` + `{window}` | main 已有 `{window}` 插值，调用点 `:140/:148` 已传 | 已覆盖，丢弃 |
  | `notTokenPlanMode` + `{mode}` | main 改用**独立键** `notTokenPlanModeWithMode`（调用点 `:73` 传 `{mode}`），从而让**无 mode 上下文**的调用点 `:476` 仍能拿到无占位符的文案 | **main 更优**，丢弃 |
  | `page/settings/globalModelFilter/history.title` + `{name}` | 4 个调用点均不传参 | **会引入空括号**，丢弃 |
  | tag 删除 `usageLoadFailed` / `window.*` 键 | main 有，且 `api/windowQuota.ts:232-234` 在用 | 丢弃 |

- **额外发现（tag 自身的质量问题）**：`es-ES/windowQuota.ts` 的 tag 版本
  把 `notTokenPlanMode` 改成了 `"El inquilinoactual no ha habilitado el modo defacturación …"`
  ——**两个词粘连缺空格** ⇒ 即便修好占位符也不该合入。
- **结论**：**裁决为「丢弃」**。tag **保留在 origin**（`refs/tags/archive/probe-cursor-three-tier-quota-i18n-20261214`
  已实测存在）供回溯；本地 `probe/...` ref 已删（tag 同 SHA 覆盖它）。
- **回归钉**：`npx vitest run src/i18n/callSitePlaceholderArgs.test.ts`（main 基线 **6/6 PASS、0 违例**）。

### F2（P2）主索引 2 条死链 ⇒ **已修**

- **现象**（`python3` 遍历全部相对链接实测）：`docs/audit-master-index.md` 33 条链接里 **2 条死链**：
  ① `audit/2026-12-04-weekly-audit-objectives.md` ⇒ 已搬到 `audit-archives/2026-12/`；
  ② `audit-patterns/data-consistency.md` ⇒ **该文件从未存在**。
- **根因**：① 归档搬移后未修入链；② 索引 §核心模式 列了 3 个模式，第三个**只有链接没有文件**
  （`docs/audit-patterns/` 实测只有 2 个 md）。
- **修复**：① 修指向归档新路径；② **新建** `docs/audit-patterns/data-consistency.md`
  （内容基于仓内真实案例：L367 候选缓存代次失效、L395 读缓存/降级竞态、L385 载荷意图位、
  数据统计口径三路径分叉），不是空壳占位。
- **附带**：同族两处重复死链（`audit-patterns/concurrency-safety.md:422`、
  `audit-patterns/error-handling.md:464`）**因文件新建而自动变活**，无需改动。

### F3（P1）主索引日期与月归档计数陈旧 ⇒ **已修**

- **现象**：「最后更新 2026-12-04」；2026-12 标「6 份」、11 月标「46 份」、总计「110 份」。
- **实测**（2026-12-14）：

  | 口径 | 索引原值 | 实测值 | 取数命令 |
  |---|---|---|---|
  | `docs/audit-archives/2026-12/*.md` | 6 | **47**（归档后 **48**） | `ls docs/audit-archives/2026-12/*.md \| wc -l` |
  | `docs/audit-archives/2026-11/*.md` | 46 | **49**（归档后 **50**） | `ls docs/audit-archives/2026-11/*.md \| wc -l` |
  | `docs/audit-archives/2026-10/*.md` | 59 | 59（本轮后 **70**） | 同上 |
  | `docs/audit/2026-12/`（工作区） | 未列 | **68 个文件**（35 md ＋ 压测产物） | `find docs/audit/2026-12 -type f \| wc -l` |

- **修复**：全部改为实测值并**逐项标注取数命令**；同时把「月归档」与「工作区审计产物」
  两类**分开计数并说明口径**（原索引把两者混在一起，是计数陈旧的深层原因）。

### F4（P2）主索引「整合计划」是一份**已过期**的未执行指令 ⇒ **已改为复核结论**

- **现象**：§待整合文档 写着「46 → 52」等三条**从未执行**的阶段指令，且状态标「待迁移」。
- **实测复核**（2026-12-14）：
  - 6 份 2026-11 HANDOFF **实际已在** `docs/archive-reports/`（该目录 29 份 md）⇒ **迁移已完成**，只是落点不同；
  - `AUDIT_DOCS_MOVED.md` **不存在** ⇒ 该子项确实未做；
  - `.gitignore` **无** `HANDOFF` 规则 ⇒ 该子项确实未做；
  - ⇒ **原「待迁移」的状态标注是错的**（迁移早已完成）。
- **修复**：把该节改写为**复核结论表**（逐项标注实际状态），
  并登记「根目录仍留 3 份在用的 HANDOFF」⇒ 明确**不得**用 `HANDOFF-*.md` 通配规则一刀切忽略。

### F5（P2）docs 根目录仍散落 12 份历史审计档 ⇒ **已归档**

- **现象**：W50 §6.1 声称「docs 根目录已无 12h 散落档」，但该结论只覆盖了
  `12小时内修订审计-*` **一种命名**；另外 3 种命名
  （`24h审计第N轮-*`、`24小时内修订审计-*`、`96小时内修订审计-*`）漏掉了。
- **实测**（`find docs -maxdepth 1 -type f -name "*.md" | grep -E "24h|96h|审计第|修订审计"`）：
  **12 份**，其中 11 份属 10 月、1 份属 11 月。
- **修复**：按归档协议 `git mv` 至 `docs/audit-archives/2026-10/`（11 份）与
  `docs/audit-archives/2026-11/`（1 份），**正文零改动**（`git show --stat` 显示每份 0 行变更）。
- **★ 一条方法论教训（本轮实测踩到并修正 ★）**：
  - ★ **第一版做法**：连带把入链里的 `docs/<name>` 批量替换成新路径 ⇒ ★ **正文被改** ⇒
    ★ 文档内容一变、它引用的行号就跟着变 ⇒ ★ 触发行号真错门报出 4 条**新的**真错。
  - ★ **根因**：★ `snapshot_sha` 的口径是「**该文件最后一次被改的那笔提交**」⇒
    ★ 门禁按**那棵树里的文件**算行数 ⇒ ★ 正文一改、快照树一换、越界判定就跟着变。
  - ★ **第二版做法（采用）**：**只搬路径、不动正文** ⇒ 内容 blob 逐字不变 ⇒
    ★ 台账登记的 sha 改指新树（`76f9aa3bb`）后、行号判定与搬移前完全一致。
  - ★ **一条工具坑（★ 差点导致误判 ★）**：★ `git ls-tree` / `git ls-files` 对**非 ASCII 路径**
    ★ 默认输出**八进制转义**（`core.quotePath=true`）⇒ ★ 用 Python `endswith` 匹配会**全部落空**
    ★ ⇒ ★ 差点把「12 份全部未跟踪」当成事实 ⇒ ★ **正确口径是 `-z`**（`git ls-tree -r -z --name-only`）
    ★ ★ ★ **凡是拿 git 的路径列表做字符串匹配的，一律加 `-z` ★★★**。
- **附带**：按「**活豁免**」纪律（`scripts/tools/docs_snapshot_line_baseline.tsv`
头部自述「每一条都必须**仍然越界**，修好了就得删」）补登 **2 条既有真错**：
  `96小时内修订审计-20261007-1350.md` 里的两处指向主档 `AGENTS.md` 旧行号的陈旧引用
  （★ 具体行号见 `scripts/tools/docs_snapshot_line_baseline.tsv` 的补登两行 ★
  ★ ——★ 本文件**刻意不写具体行号**：★ 写出来会让自己也变成越界引用 ★）。
  ★ 它们**不是本轮引入的债**：引用文本与搬移前逐字相同；只是新树里的主档 `AGENTS.md`
  是**归档压缩后的 524 行**版本（旧 sha 树里是 16182 行）⇒ 越界被暴露出来。
- **★ 连带修正（★ 门禁源码里的硬编码路径 ★）**：★ `scripts/ursmcheck/section_numbering_uniqueness_test.go`
  的 `runbookPath` 常量与 `scripts/mutate-section-numbering-gate.py` 的 `RUNBOOK_REL`
  都硬编码了 `docs/96小时内修订审计-20261007-1350.md` ⇒ ★ 搬移后**该门直接报红**
  （`读 ../../docs/96小时内修订审计-20261007-1350.md 失败：no such file or directory`）
  ⇒ ★ **必须**跟着改。★ 豁免表 `exemptedSectionCounts` 以 `runbookPath` **常量**为键
  ⇒ ★ **只改常量、豁免条目自动跟随** ⇒ ★ 读数不变（`go test ./scripts/ursmcheck -run TestSectionNumber` = ok）。
- **★ 一条自我订正（如实登记 ★）**：★ 本轮中途曾判断「那 2 处门禁源码**刻意不动**、
  ★ 因为量具口径不该变」⇒ ★ **该判断被实测推翻**：★ 门禁**直接报红**（读不到文件）
  ⇒ ★ ⇒ **正确做法是改常量**（豁免表按常量索引 ⇒ 口径不变 ★）。
- **★ 73 处纯文本溯源标注（★ 刻意不改 ★）**：★ 仓内仍有 73 处写着**旧路径**的
  纯文本标注（`LESSONS.md` 12 处、`AGENTS-archive-20261031.md` 15 处、
  playbook README 8 处、22 份轮次档 30 处等）⇒ ★ 它们**不是 markdown 链接** ⇒
  ★ **不构成死链**、门禁不判 ⇒ ★ 改正文会连带改动行号引用 ⇒ ★ **成本远大于收益**
  ⇒ ★ **改用 `docs/AUDIT_DOCS_MOVED.md` 路径映射表承载可寻址性**（★ 同时闭合 L12 ★）。
- **对拍证据**（`python3 scripts/tools/docs_snapshot_line_probe.py 0<明细>`）：
  真错 **66** 条 ／ 基线 **60** 条 ⇒ **新增 2 条、不再越界 0 条** ⇒ 补登 2 条后与实测逐条相等。
- **回归钉**：`go test ./scripts/ursmcheck -run 'TestDocsSnapshot' -count=1`（PASS）。

---

## 四、文档治理

### 4.1 本轮新增 / 归档 / 取代

| 动作 | 文件 | 理由 |
|---|---|---|
| **新增** | `docs/audit/weekly-audit-goals-2026-W51.md` | 本轮唯一现行口径台账 |
| **新增** | `docs/audit-patterns/data-consistency.md` | 补齐主索引列了却从不存在的第 3 个模式文档（内容基于真实案例） |
| **新增** | `docs/AUDIT_DOCS_MOVED.md` | 路径重定向索引（闭合原整合计划里的 `AUDIT_DOCS_MOVED.md` 子项；承载 73 处纯文本溯源标注的可寻址性） |
| **新增** | `docs/audit/weekly-audit-2026-W51.html` ＋ `scripts/audit/gen_w51_audit_summary_html.py` | 本轮 HTML 总结 ＋ 可复算生成器（连跑两次 sha 逐字相同） |
| **归档** | `docs/audit/weekly-audit-goals-2026-W50.md` → `docs/audit-archives/2026-12/` | 已被本文件取代（`git mv`，正文零改动） |
| **归档** | 12 份 `24h/96h` 历史审计档 → `docs/audit-archives/2026-10/`（11 份）、`2026-11/`（1 份） | F5：`docs/` 根目录只应留当前口径文档 |
| **编辑** | `docs/audit-master-index.md` | F2 / F3 / F4：死链、日期、月归档计数、过期指令 |
| **编辑** | `scripts/ursmcheck/docs_snapshot_ledger.tsv` | 12 条路径随搬移改名 + sha 重钉；新增 W51 台账登记行；删除「已不含行号引用」的 `data-consistency.md` 行 |
| **编辑** | `scripts/tools/docs_snapshot_line_baseline.tsv` | 补登 2 条既有真错（活豁免纪律） |

### 4.2 归档纪律（沿用 W50）

- **归档不删内容，只是不再作为口径来源**。
- `git mv` 保留历史 ⇒ 可寻址性不破。
- ★★ **搬移优先「只搬路径、不动正文」** ★★（★ 本轮实测修正 ★）：
  - ★ 理由：`snapshot_sha` 的口径是「**该文件最后一次被改的那笔提交**」⇒
    ★ 门禁按**那棵树里的文件**算行号 ⇒ **正文一改、越界判定就跟着变** ⇒
    ★ 归档动作会连带制造出「新的行号真错」。
  - ★ ⇒ 本轮 12 份搬移**正文零改动**（`git show --stat` 每份 0 行变更）⇒
    ★ 内容 blob 逐字不变 ⇒ 行号判定与搬移前完全一致。
- ★ 搬移后**必须**按新路径重钉 `scripts/ursmcheck/docs_snapshot_ledger.tsv` 的
  `snapshot_sha`（★ 本轮 12 条 ✔ ★）。
- ★ 若确有**既有真错**被新树口径暴露出来 ⇒ 按「**活豁免**」纪律补登
  `scripts/tools/docs_snapshot_line_baseline.tsv`（★ 本轮补登 2 条 ✔ ★），
  且**必须**与探针实测逐条对拍（★ 新增 2 条／不再越界 0 条 ★）。
- ★★ **工具纪律**：★ 凡是拿 git 的**路径列表**做字符串匹配的，**一律加 `-z`**
  （★ `git ls-tree -r -z --name-only` ★）——★ 默认对非 ASCII 路径做**八进制转义** ★
  ⇒ ★ 不加 `-z` 会让 CJK 路径**全部匹配落空**（★ 本轮因此差点误判 ★）。★★

---

## 五、门禁读数

| 门 | 归属 | 读数 | EXIT | 是否本轮引入 |
|---|---|---|---|---|
| `go build ./...` | 本车道 | **0**（无编译错误） | 0 | — |
| `go vet ./...` | 本车道 | **0**（无 vet 告警） | 0 | — |
| `gofmt -l`（改动 .go） | 本车道 | **0 行输出** | 0 | — |
| `npx vitest run src/i18n/callSitePlaceholderArgs.test.ts`（main 基线） | 本车道 | **6/6 PASS**（0 违例） | 0 | — |
| 同上（叠加 tag 的 16 文件后） | 本车道 | **FAIL，5 处违例**（F1 的证据） | 1 | ✅ **本轮有意触发**（负控） |
| `go test ./scripts/ursmcheck -run 'TestDocsSnapshot' -count=1` | 本车道 | **ok 13.3s** | 0 | ❌ 否 |
| `go test ./scripts/ursmcheck -run 'TestAgentsMd' -count=1` | 本车道 | **ok 6.9s** | 0 | ❌ 否 |
| `go test ./scripts/ursmcheck -run 'TestSectionNumber' -count=1` | 本车道 | **ok 1.2s** | 0 | ❌ 否（F5 连带修好） |
| `python3 scripts/tools/docs_snapshot_line_probe.py 0<明细>` | 本车道 | 真错 **66** ／ 基线 **60** ⇒ 新增 **2**、不再越界 **0** | — | 补登 2 条既有真错后归零 |
| `go test ./scripts/ursmcheck/`（**整包**，当前树） | 本车道 | **FAIL，4 条红** | 1 | ❌ **零新增**（见下对拍） |
| `go test ./scripts/ursmcheck/`（**整包**，`origin/main` 纯树） | 对拍 | **FAIL，4 条红**（逐条同名） | 1 | — |
| `go test ./admin`（全包） | 并行车道 | `TestAdminSQLDoesNotReferenceUndeliveredSchema` 既有红；豁免表已认领（到期 2027-01-10） | 1 | ❌ 否（origin/main 纯树复现同样红） |

###5.1 整包对拍（★证明「零新增红」 ★）

| 测试 | 当前树 | `origin/main` 纯树 | 判定 |
|---|---|---|---|
| `TestDanglingRelationReferencesAreExempted` | FAIL | FAIL | 既有红 |
| `TestDeploySequenceProbesAreDeliverable` | FAIL | FAIL | 既有红 |
| `TestProductionSQLDoesNotReferenceUndeliveredSchema` | FAIL | FAIL | 既有红 |
| `TestScriptFamilyCompileSitesUseDedicatedGoCache` | FAIL | FAIL | 既有红（★ 读数不同、★ 见下 ★） |

⇒ **当前树独有 = 空**、**main 独有 = 空** ⇒ ★ **本轮零新增红、零掩盖既有红** ★。

### 5.2 一条**如实登记**：本轮让 `TestScriptFamilyCompileSitesUseDedicatedGoCache` 的读数从 214 变 215

- **读数**：登记簿 `scripts/ursmcheck/gocache_script_family_exclusions.json` 的
  `measuredCompileFiles` = **213**；实测 main 纯树 **214**、本轮树 **215**。
- **本轮的贡献**：`scripts/audit/gen_w51_audit_summary_html.py`（★ 本轮新增的 HTML 生成器 ★）
  进了该门的「作用域内编译型脚本」清单（★ 用门自带 `GOCACHE_GATE_SCOPE_DUMP` 实测：
  ★ dump 215 行、★ 其中 `gen_w50_audit_summary_html.py` 与 `gen_w51_audit_summary_html.py` 各一行 ★）。
- **但这条红不是本轮引入**：main 纯树实测已是 **214 ≠ 213** ⇒ 红在并行车道那笔
  `c8c5245914`（新增 `gen_w50_...py`）之后就已经存在（★ 并行车道已在
  `docs/audit/2026-12-07-Codex-web_search误判为远端态-根修.md` §13.7 完整登记 ★）。
- **本轮不代改**（★ 按「登记不代改」纪律 ★）：
  - ★ 并行车道已实测「**重锚计数到 214 修不好**」（★ 同测试下一段判据改判「压根没指向专用目录」照样红 ★）
 ⇒ ⇒ **根因在作用域判定（量具）、不在陈旧计数** ★。
  - ★ 三条可选处置（★ 修量具／登记豁免／只登记 ★）**均需 owner 裁决** ⇒ ★ 本轮**只登记** ★。
- ★ **一条边界**：★ 本轮**没有**修改量具、**没有**修改并行车道的脚本、**没有**动豁免表 ★。


---

## 六、遗留项台账

| # | 遗留 | 阻塞原因 | 谁能定 | 状态 |
|---|---|---|---|---|
| L1 | `lifecycle.usage_facts_ttl_days` 生产侧仍无登记（R7 实测 = 0）⇒ usage_facts 族**无界增长** | 需部署 | 部署授权 | ⏸ 待拍板 |
| L2 | `probe/audit/06-cursor-three-tier-quota-i18n` 的 i18n 对齐改动 | — | — | ✅ **本轮裁决「丢弃」**（F1：原样合入会引入 5 处界面缺陷；tag 保留在 origin 供回溯） |
| L3 | `route_incident_events` 留存 worker 零生产调用方（形态 B） | 属主决策；当前数据下接线无收益 | 属主 | ⏸ |
| L4 | `session_summaries` 归档器从未归档 ⇒ trimmer 每轮删 0 行（形态 C） | 属主决策 | 属主 | ⏸ |
| L5 | `ursm_node_snapshot_min` 迁移 830 为 manual-by-design ⇒ 新装库必重现 bloat | 属主未拍板 | 属主 | ⏸ |
| L6 | 登记册陈旧度上限 45 天 ⇒ **下次刷新死线 2026-12-28** | 到期需再跑只读脚本 | 轮次机制 | ⏳ 已排期 |
| L7 | 主索引死链 + 陈旧日期 | — | 本车道 | ✅ **本轮已修**（F2 / F3） |
| L8 | `TestAdminSQLDoesNotReferenceUndeliveredSchema` 在 admin 包仍红 | 366_subscription_plans.sql 未投递族；豁免表已认领（到期 2027-01-10） | 并行车道 | ⏸ 既有红 |
| L9 | 主索引月归档计数陈旧 | — | 本车道 | ✅ **本轮已修**（F3） |
| **L10（新增）** | 并行车道在途分支 `docs/readme-refresh-20261214`（`8d5cbdcfef`）与 worktree `llm-gateway-go-readme-20261214` 未入 main | 在途工作不处置 | 属主 | ⏸ **只登记** |
| **L11（新增）** | 根目录仍留 3 份在用的 HANDOFF（`HANDOFF-20261206.md` / `HANDOFF-AUDIT-2026-12-03.md` / `HANDOFF-THREE-TIER-QUOTA-SESSION3.md`） | 逐份确认可归档前不得一刀切 | 属主 | ⏸ **只登记** |
| **L12（新增）** | `docs/AUDIT_DOCS_MOVED.md` 重定向说明未建、`.gitignore` 无 `HANDOFF-*.md` 规则 | 原整合计划的两个未执行子项 | 本车道 | 🟡 **本轮已建重定向说明**；`.gitignore` 规则需先解 L11 |

---

## 七、复算命令附录

```bash
# ── ① 同步（三远端一致）────────────────────────────────────────
cd /Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-orca
git fetch origin --prune --no-tags              # ★ 不可用 --tags（同名 tag 冲突）
git rev-list --left-right --count main...origin/main    # 期望 0  0
git ls-remote origin main
git ls-remote codeup main
git ls-remote github main

# ── ② 分支/worktree/ref 普查 ───────────────────────────────────
git branch --format='%(refname:short) %(objectname:short)'
git worktree list
git for-each-ref --format='%(refname) %(objectname:short)' refs/remotes | grep -v "$(git rev-parse --short origin/main)"
git ls-remote --heads origin
git ls-remote --heads codeup

# 三层判定法（对任一候选分支）
MB=$(git merge-base origin/main <branch>)
git diff --name-only $MB..<branch>       # ① 真实改动量
git cherry origin/main <branch>          # ② patch-id 归属
grep -rn "<能力主张标识符>" --include="*.go" .   # ③ 等价实现核对

# ── ③ docs 治理 ────────────────────────────────────────────────
ls docs/*.md | wc -l
find docs -maxdepth 1 -type f -name "*.md" | grep -E "24h|96h|审计第|修订审计"   # 期望 0
for m in 10 11 12; do echo "$m: $(ls docs/audit-archives/2026-$m/*.md | wc -l)"; done
ls docs/audit-patterns/*.md | wc -l # 期望 3

# ── ③bis 主索引死链自检 ─────────────────────────────────────────
cd docs && python3 - <<'PY'
import re,os
for p in ['audit-master-index.md','audit-patterns/concurrency-safety.md',
          'audit-patterns/error-handling.md','audit-patterns/data-consistency.md']:
    s=open(p,encoding='utf-8').read(); dead=[]
    for label,target in re.findall(r'\[([^\]]*)\]\(([^)]+)\)',s):
        t=target.split('#')[0]
        if not t or t.startswith('http'): continue
        if not os.path.exists(os.path.normpath(os.path.join(os.path.dirname(p),t))):
            dead.append((label,target))
    print(f"{p}: dead={len(dead)} {dead}")
PY
cd ..

# ── ③ter ★搬移后「行号真错」对拍（★ 活豁免纪律 ★）────────────
python3 scripts/tools/docs_snapshot_line_probe.py 0 /tmp/w51_line_errs.txt
python3 - <<'PY'
import csv
rows=[x for x in csv.DictReader(open('/tmp/w51_line_errs.txt',encoding='utf-8'),delimiter='\t')
      if x['kind'] in ('oob_start','oob_end','pre')]
base=set()
for ln in open('scripts/tools/docs_snapshot_line_baseline.tsv',encoding='utf-8'):
    if ln.startswith('#') or not ln.strip(): continue
    f=ln.rstrip('\n').split('\t'); base.add((f[0],f[1],f[2],f[3],f[4]))
cur=set((x['doc'],x['raw'],x['line'],x['end'] or '0',x['kind']) for x in rows)
print("真错",len(cur),"基线",len(base),"新增",len(cur-base),"不再越界",len(base-cur))
PY

# ── ④ i18n 占位符门（L2 的裁决判据）────────────────────────────
cd web && npm ci --no-audit --no-fund        # 首次需装依赖
npx vitest run src/i18n/callSitePlaceholderArgs.test.ts
cd ..

# ── ⑤ Go 门禁 ──────────────────────────────────────────────────
go build ./...
go vet ./...
gofmt -l $(git diff --name-only origin/main -- '*.go' | tr '\n' ' ')
go test ./scripts/ursmcheck -run 'TestDocsSnapshot|TestAgentsMd|TestSectionNumber' -count=1
go test ./admin -run 'TestSection143(43|59)' -count=1

# ── ⑥ HTML 总结重生成（★ 可复算：连跑两次 sha 必一致 ★）──────
python3 scripts/audit/gen_w51_audit_summary_html.py
shasum -a 256 docs/audit/weekly-audit-2026-W51.html
python3 scripts/audit/gen_w51_audit_summary_html.py >/dev/null && shasum -a 256 docs/audit/weekly-audit-2026-W51.html
```

---

## 八、本轮没有做到的事（如实登记）

1. **零生产写、零部署、零容器重启** —— 本轮只读生产 ＋ 仓内改动。
2. **未处置 L1 / L3 / L4 / L5** —— 均属主决策项或需部署授权，本轮只登记。
3. **未处置 L10 / L11** —— 并行车道在途工作与根目录 HANDOFF 归档均需属主确认。
4. **未做跨 49 仓普查** —— 那是 12-05 那份的口径，本轮范围已声明不含。
5. **未实测 L6 的登记册刷新** —— 死线 2026-12-28，本轮未到。
6. **未代改 `TestScriptFamilyCompileSitesUseDedicatedGoCache` 那条红**（★ §5.2 ★）：
   ★ 根因在**量具的作用域判定**、不在陈旧计数 ⇒ ★修它要动量具与既有钉测 ⇒ ★ **需 owner 裁决** ★
   ⇒ ★ 本轮**只登记**（★ 且如实登记「本轮让读数从 214 变 215」★）。
7. **未改 73 处纯文本溯源标注**（★ 用 `docs/AUDIT_DOCS_MOVED.md` 路径映射表承载可寻址性 ★）
   —— ★ 改正文会连带改动行号引用 ⇒ ★ 成本远大于收益 ★。
8. **窗口说明**：★ 本轮在2026-12-14收尾、跨到 2026-12-15 ⇒ ★ 落在 W50 窗口内
   ⇒ ★ 定性为 **W50 窗口的收尾轮**、沿用 W51 编号承接遗留项 ⇒ ★ **下一个真正的窗口是 12-15 → 12-21** ★。

---

**文档版本**：v1.0（W51）
**最后更新**：2026-12-14
**下次复查**：2026-12-21（12-15 → 12-21 窗口）
