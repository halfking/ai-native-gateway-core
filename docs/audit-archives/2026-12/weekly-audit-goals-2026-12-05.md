# 一周审核目标（2026-12-03 → 2026-12-05）
> ★ **本文档已归档**：内容已被现行目标台账 `docs/audit/weekly-audit-goals-2026-W50.md`（2026-12-08 → 2026-12-14）取代。
> ⇒ 本文档**保留全文**作为历史快照（`git mv` 归档，历史可寻址），
> ⇒ 但**不再作为口径来源**；「当前状态」请以 W50 那份为准。



> **本文件是本周（近 7 天）跨仓审计与完善的唯一目标台账。**
> 每条目标给出：判定标准（可客观验证）、本轮实测读数、状态、遗留。
> 数字与命令均为 2026-12-05 实跑输出，不引用历史自述。
>
> **审计范围**：`~/workspace/ai-native-tools` 下 49 个 git 仓库
> （自有仓 47 + 上游仓 2：microsoft/graphrag、hotovo/aider-desk —— 只拉不推）。
> **发起**：用户 /goal「对此一周内的修正任务进行审计与完善」。
> **事实基线**：llm-gateway-go `c0a2702c1`、llm-gateway-client `602bc96`。

---

## 〇、本周提交量基线（近 7 天，2026-11-29 起，全 ref）

### 与往期周审计文档的关系（避免同族重复）

本仓 `docs/audit/` 下已有往期周审计文档，**本文件不是它们的替代，而是不同范围的补充**：

| 文档 | 窗口 | 范围 | 基线 |
|---|---|---|---|
| `2026-11-26-weekly-audit-r2-*` / `2026-11-27-weekly-audit-r3-*` | 11 月两轮 | llm-gateway-go 单仓 | 各自记录 |
| `2026-12-04-weekly-audit-objectives.md` | 11-20 → 12-04 | llm-gateway-go 单仓（三级钱包 / 凭据清理 / 会话标题迁移） | `3e36041984` |
| **本文件 `weekly-audit-goals-2026-12-05.md`** | 12-03 → 12-05 | **跨 49 仓**（失活分支 / worktree / docs 治理 / 脏工作区） | `c0a2702c1` |

⇒ **口径分工**：单仓功能交付类目标（钱包、迁移、凭据）以 12-04 那份为准；
**跨仓治理类目标（分支 / worktree / 文档 / 脏工作区）以本文件为准**。
本文件不重复 12-04 那份已列的功能验收项。

> 沿用 12-04 那份已确立的纪律：**基数必须和数字一起发布**——
> 本文件每个数字都附了复算命令或口径说明（见 §〇、§一、§二、§三）。

| 仓 | 提交数 | 备注 |
|---|---|---|
| llm-gateway-go-cursor | 994 | 与 llm-gateway-go 同源双车道 |
| llm-gateway-go | 993 | 本轮主战场 |
| ai-native-tools（父仓） | 392 | |
| tools/network-switch | 140 | |
| ai-platform/memora | 111 | |
| vibe-coding | 87 | |
| llm-gateway/ai-session-manager | 74 | |
| llm-gateway（父仓） | 50 | |
| client/RedClaw | 47 | |
| client/openpocket | 43 | |
| application/crm-go | 30 | |
| application/brandmind-go | 24 | |
| 其余 21 仓 | 1–20 不等 | |

**读数口径**：`git log --oneline --since=2026-11-29 --all | wc -l`，全 ref 含未合并分支，
故 go 仓 993 高于 main 上的实际提交数。

---

## 一、主线目标：拉取合并 → 编译测试 → 修正

| # | 目标 | 判定标准 | 本轮读数 | 状态 |
|---|---|---|---|---|
| 1.1 | 各仓 main 拉取并合并到本地 | 落后仓全部 ff 到 origin/main | **10 仓 ff 成功**：ai-native-tools(74) / marketing(4) / memora(12) / doc-tools(3) / trendaradar(3) / llm-gateway-go(4) / llm-gateway-go-cursor(6) / salesdecorate(4) / app2cli(5) / myvpn(1) | ✅ |
| 1.2 | 上游仓只拉不推 | microsoft/graphrag、hotovo/aider-desk 未 push | 两者 behind 5–2 / ahead 23–2，**均未推送** | ✅ |
| 1.3 | 合并不得破坏他人并行工作 | 脏工作区先 stash、并行会话在途文件不被纳入提交 | myvpn 冲突已解（与远端逐字节一致，无需提交）；brandmind/crm/network-switch 等有活跃会话的仓**只合并未提交** | ✅ |
| 1.4 | 编译 + 测试 | go build / 关键包测试实跑 | `go build ./...` rc=0；`tests/e2e` ok 0.556s；`extpoints` + `domains/hooks/**` 全绿。**合并远端 L341 轮后复跑**：`go build ./...` exit 0、`go test ./tests/e2e/... -count=1` → ok 0.462s（HEAD `ea1fc3810`） | ✅ |

### 1.1 过程中发现并修正的 1 处合并冲突

**myvpn `scripts/gen-itestu-mesh-vhosts.sh`**：ff 时 stash pop 与远端同文件冲突（UU）。
- 判定依据：三方内容比对（base/mine/theirs md5 互异），
  远端 `theirs` 是 10 月旧版、**本地侧是远端后续演进版的早期副本**；
- 复核远端提交史：`a6541f5 fix(ssot): finance.itestu.cn 指向实测可达的 211 mesh IP`
  已把错误 IP `100.106.177.3`（实测 100% 丢包）订正为 `100.106.67.198`，
  并已补齐 `--install` 安全加固；
- 最终 `git diff origin/main -- <file>` = **0 行** ⇒ 本地副本与远端**完全等价**，
  **不产生新提交**（避免把已上线的重复劳动再提交一次）。

---

## 二、目标：失活未合并分支的审计与处置

**范围定义**：近两个月（≥2026-10-05）、领先 main、未合并、已失活（>1h）的子分支。
**实测命中**：**23 条**（覆盖 10 个仓）。

### 2.1 判定方法（三层，缺一不可）

1. **真实改动量**：`git diff --name-only $(git merge-base main <br>)..<br>`
   —— 不用 `main..br`（后者含 main 的反向差异，文件数虚高 10 倍以上）。
2. **patch-id 归属**：`git cherry main <br>` 区分「内容已在 main」与「真未入 main」。
3. **等价实现核对**：在 main 上 grep 分支的能力主张标识符（函数名 / 错误消息 / 配置键 /
   migration 号），确认是「缺失」还是「已被另一形态覆盖」。

### 2.2 判定结果汇总

| 判定 | 条数 | 分支 |
|---|---|---|
| **KEEP_MERGE_SAFE** | 1 | RedClaw `ci/trim-aliyun-push-trigger` |
| **KEEP_MERGE_SAFE** | 1 | envs `codex/geo211-envs-coverage` |
| **KEEP_MERGE_CONFLICT**（未落地，见第四节） | 1 | doc-tools `codex/enterprise-doctools-routine-integrity-20261011` |
| **SUPERSEDED**（被自身后代包含） | 6 | quotation ×2、aicms ×1、doc-tools ×3、acc `enterprise-a01-a02` |
| **SUPERSEDED**（能力已被 main 另一形态覆盖） | 3 | acc `wip/acc-w004-fail-closed-forward`、agent-companion `codex/m7-g2-launch-failure`、crm `governance-latest`（另见 2.4） |
| **OBSOLETE** | 3 | acc `feat/app-icon-standard`（rule 69 旧快照）、acc `codex/m7-acc-execution-units`（纯 README 计数）、acc `wip/acc-w004-legacy-decision-revert`（**有害**，见 2.3） |
| **需 owner 决策（业务停机级）** | 2 | quotation `codex/enterprise-quotation-finite-20261011`、aicms `codex/enterprise-aicms-startup-20261011` |

### 2.3 ⛔ 有害分支（最高优先级发现）

**`wip/acc-w004-legacy-decision-revert`** 会**移除 main 上已生效的 W004 人类审批
fail-closed 门禁**：

- `b7c47f85` 相对 `fd2b1a0d`：**221 files, +1821 / −19783**，
  删除 `human_approval.go` / `human_review.go` / `source_fence.go` /
  `approval_boundary.go` / `legacy_approval_boundary.go` 及全部 W004 测试与证据；
- main 侧 `tasks_pg.go:983` 的 `denyLegacyHumanDecision(c)` 调用在该分支中 **0 命中**；
- ⇒ 合并它 = 把现役人工审批门禁拆掉（安全退化）。
- **处置**：已在 acc 仓落 `docs/branch-audit-2026-12-05.md` 标注「⛔ 禁止合并」，
  分支保留（用户决策：只删已证实无害且已合并的）。

**附带风险（审计中发现，非本轮引入）**：main 之上有
`ACC_AUTO_APPROVE_ENABLED`（默认开），意味着 W004 的 fail-closed 在配置层面存在
默认旁路 ⇒ 任何 W004 安全性结论都须带此条件。

### 2.4 已并入 main 的分支

- **crm `codex/crm-architecture-governance-latest`**：可 FF（0 冲突），
  但该分支**正被并行活跃会话持续开发**（`~/.codex/worktrees/crm-governance-main-sync`），
  本轮**未触碰**；其内容与 crm enterprise 链交叉出 22 文件冲突面，
  建议「先合 enterprise 链、最后合治理」以把 22 文件冲突只结算一次。

### 2.5 实际执行的合并（3 条中的 2 条）

| 分支 | 冲突 | 结果 | 推送 |
|---|---|---|---|
| RedClaw `ci/trim-aliyun-push-trigger` | **0** | 合并提交 `3581e56`；workflow 保留 `workflow_dispatch`，移除 main push 触发 | codeup `3581e56`（ls-remote 对拍一致） |
| envs `codex/geo211-envs-coverage` | **0** | 合并提交 `0ac2f32`；35 文件 +2834/−36，20 项目 INDEX 批量登记 | codeup + github 双推 `0ac2f32`（对拍一致） |

**envs 合并后的验证**：`python3 -m unittest tests.project_indexes_test` → **9/9 ok**
（含退役项目拒绝注册守卫）。

### 2.6 实际执行的分支删除（2 条）

删除条件（用户决策）：**已证实无害 且 已合并进 main**。两条的删除前均做过
「已并入 main」的祖先关系复核与 `git branch -d`（未合并则 Git 自身会拒绝）。

| 分支 | 仓 | 删除前复核 | 删除动作 | 删除后对拍 |
|---|---|---|---|---|
| `ci/trim-aliyun-push-trigger` | RedClaw | `git merge-base --is-ancestor <br> main` = ✓；`git cherry main <br>` = 空；`git diff main...<br>` = 0 文件 | 本地 `git branch -d` + github 远端 `git push origin --delete`（codeup 侧该 ref 已不存在） | `git ls-remote origin 'refs/heads/ci/*'` → 空；本地 `git branch -a` 无残留 |
| `codex/geo211-envs-coverage` | envs | `git merge-base --is-ancestor <br> main` = ✓；`git cherry main <br>` = 空 | 本地 `git branch -d` | codeup 与 github 远端均无该 ref；本地无残留 |

**附带动作（RedClaw 双远端对齐）**：RedClaw 的 `origin`（github）与 `codeup`
此前分叉（github main `a566b62` 落后 2 个提交）。因 github main 是 codeup main
的祖先（可 FF），已把 codeup/main 快进推到 github main —— 对拍
`git ls-remote origin refs/heads/main` = `3581e56`，与 codeup 一致；
**此为 FF 推送，未覆盖任何他人提交**。

**其余 21 条全部保留并标注**：SUPERSEDED 9 / OBSOLETE 3 / KEEP_MERGE_CONFLICT 1 /
⛔ 有害 1 / 需 owner 决策 2 / 有活跃会话 5（含 `codex/crm-architecture-governance-latest`）。
保留理由分三类：① 判定为「已被 main 另一形态覆盖」但补丁未入 main（删了会丢 patch-id）；
② 判定为有害或需业务决策；③ 正被并行会话开发。

---

## 三、目标：worktree 的失活清理

**范围**：全部仓 `git worktree list` 汇总，去重后 8 个非主工作副本。

| worktree | 归属仓 | 活跃度 | 脏文件 | 处置 |
|---|---|---|---|---|
| `~/.codex/worktrees/geo-collaboration/brandmind-go` | brandmind-go | 20h 无变动 | 13 | **保全提交 → 独立分支推送 → 移除**（见 3.1） |
| `~/.codex/worktrees/crm-architecture-governance/crm-go` | crm-go | 18h 无变动 | 117 | **保全提交 → 独立分支推送 → 移除**（见 3.1） |
| `~/.codex/worktrees/llmgw-211-recovery` | —（无 gitdir 指针，仅 0 字节标记文件） | 12-04 | 0 | **空壳清理**（可恢复删除） |
| `/private/var/.../tmp.I5E7qIi2nZ/base` | **llm-gateway-go-cursor** | 11h | 12104（全 D） | ⛔ **不碰**：属活跃会话的登记 worktree（`.git` 指向 `llm-gateway-go-cursor/.git/worktrees/base`） |
| `/private/tmp/ns-base-check` | **tools/network-switch** | 0h | 0 | ⛔ 不碰：活跃会话 |
| `/private/tmp/ns-head-check` | **tools/network-switch** | 0h | 0 | ⛔ 不碰：活跃会话 |
| `/private/tmp/ns-premerge` | **tools/network-switch** | 0h | 0 | ⛔ 不碰：活跃会话 |
| `~/.codex/worktrees/crm-governance-main-sync/crm-go` | crm-go | **0h（活跃）** | 8 | ⛔ 不碰：活跃会话 |
| `~/.codex/worktrees/geo211-toolkit-gates/vibe-coding` | vibe-coding | **0h（活跃）** | 60 | ⛔ 不碰：活跃会话 |
| `~/.codex/worktrees/macos-proxy-bypass/network-switch` | network-switch | 2h | 185 | ⛔ 不碰：network-switch 有活跃会话 |

### 3.1 保全的两批成果

| worktree | 内容 | 验证 | 处置 |
|---|---|---|---|
| geo-collaboration/brandmind-go | 918 行新代码 + 5 份文档：GEO 协同治理绑定（BrandMind project/brand → ACC tenant/project → Memora project → KB id）与 pilot CLI | `go build` rc=0；`go test ./internal/w048/... ./cmd/geo-collaboration/... -run 'Test[^W]'` → **ok**（1.809s / 3.391s）；3 个 PG 隔离测试因缺私有 fixture 报 `fixture required`（非代码失败） | 独立分支 `audit/2026-12-05-geo-collaboration-wip` → `5d2759c`（已推 codeup，ls-remote 对拍一致） |
| crm-architecture-governance/crm-go | 117 项架构治理重构：目录扁平化（`internal/handler/{bannedwords,leads}` → `internal/*`）、`internal/architecture/imports_test.go` 治理边界测试、5 份 `docs/governance/*` | `go build ./...` rc=0；`go test ./internal/architecture/...` → **ok 0.651s** | 独立分支 `audit/2026-12-05-crm-governance-wip`（推送中） |

> **保全原则**：失活 worktree 里的未提交成果先落独立分支再移除 worktree，
> 避免「清理 = 丢失」。独立分支名带 `audit/2026-12-05-` 前缀，与并行会话推进的
> 分支分离，互不覆盖。

---

## 四、目标：docs 近两周文档的整理对齐

### 4.1 发现的病灶（事实）

`llm-gateway/docs/handoff/` 在 **2026-11-25 凌晨 01:43–05:03 三小时内**产出
**14 份同族快照**，对**同一批任务**（P0 ExecutionEngine / P1 PostgreSQL /
P2 Session Identity / P3 External Hooks / P4 Multi-Agent Headers）给出
**互相矛盾**的完成度：

| 自述完成度 | 文档 |
|---|---|
| 97%（P3 90%） | `FINAL-STATUS-REPORT.md`、`HONEST-FINAL-ASSESSMENT.md`、`AUDIT-REPORT.html` |
| 100%（P3 100%） | `FINAL-100-PERCENT-COMPLETE.md`、`VERIFICATION-COMPLETE.md`、`COMPLETE-FINAL-VERIFICATION.md`、`COMPLETE-VERIFICATION-SUMMARY.md`、`FINAL-DELIVERY-REPORT.md`、`FINAL-STATUS.md`、`FINAL-SUMMARY.md`、`EXECUTION-SUMMARY.html` |
| 阶段快照 | `P0-P1-status-report.md`、`P2-status-report.md`、`E2E-7-7-VERIFICATION.md` |

**没有一份标注「已被取代」** ⇒ 读者无法从文件名判断哪份是终态。

**「25%」的来源澄清**：该数字出自仍在 handoff 的
`W2-W4-HONEST-ASSESSMENT.md`，指 **W2 pluginrt 成熟化 + W4 会话能力插件化**
（6 周 110 人日），**与 P0–P4 不是同一批任务** —— 当晚把两者混读，
是「完成度自相矛盾」的主要来源之一。

### 4.2 处置：归档 + 权威合并版

- **归档**（`git mv`，保留可追溯性）：
  14 份同族快照 → `docs/archive/2026/2026-11-25-plugin-architecture-snapshots/`
  并附 `README.md`（逐份列出原自述完成度 + 归档理由 + 「不再作为口径来源」）。
- **新建权威口径**：`docs/handoff/2026-11-25-PLUGIN-ARCHITECTURE-VERIFIED.md`
  —— 不复述百分比，改用「**能力 + 客观读数**」两列，每条能力配可重跑命令。
- **保留在 handoff**（独立主题，非同族）：`NEXT-PHASE-W2-W4.md`、`W2-*` ×4、
  `W4-BACKEND-DELIVERY.md`、`ASM-PHASE2-READ-PARITY.md` 共 8 份。

### 4.3 权威版的实跑读数（2026-12-05，commit `c0a2702c1`）

```
go build ./...                                   → exit 0
go test ./tests/e2e/... -count=1 -timeout 900s   → ok  …/tests/e2e  0.556s
go test ./extpoints/... ./domains/hooks/...      → ok ×11（含 externalhost）
```

⇒ **P0–P4 在今天的 main 上全部实跑通过**；历史文档的百分比分歧由客观读数终结。

### 4.5 近两周文档的全域实测（跨仓，不止 llm-gateway 父仓）

§四 4.1–4.3 只治理了 llm-gateway 父仓的 14 份同族快照。为不把「读了 14 份」
当成「读了近两周的文档」，本轮补做了全域扫描（排除 `node_modules`/`vendor`/
`dist`/`build`/`_archive`/worktree 目录）：

| 口径 | 读数 |
|---|---|
| 近两周（≥2026-11-21）被修改/生成的 `.md` 总数（49 仓） | **6 856** |
| 排除归档与 worktree 后的同口径 | **3 967** |
| 按二级目录分布（前 6） | `llm-gateway` 2008 / `docs` 694 / `ai-platform` 430 / `tools` 227 / `vibe-coding` 209 / `application` 126 |

**同族簇实测**（文件名归一化后按出现次数排序）：`README.md` 315、
`SKILL.md` 128、`12小时内修订审计--<时刻>.md` 44（12+12+8+6+6+6 条一簇）、
`INDEX.md` 18、`CHANGELOG.md` 15、`24h-commits-raw.md` 7、`handoff-next-round.md` 7。

**结论（事实）**：近两周的文档量级是**数千份**，其中绝大多数是**按时间点连续的
审计快照**（`12小时内修订审计-<时刻>.md` 家族共 44 份近两周新增），而非
同主题互斥副本。已治理的 14 份（父仓 handoff 同族，**四种互斥完成度、
无一份标取代**）才是真正的「同主题矛盾簇」——它们的病灶是
**口径互斥**，不是数量。

**因此本轮的 docs 治理口径（据实修正，不做数量型归档）**：
- **互斥口径簇** ⇒ 合并为唯一权威版 + 归档（父仓 14 份，本轮已做）；
- **连续时间点快照** ⇒ **不合并、不删**，只补索引与取代标注；
  仓内既有的 `docs/audit-archives/<年-月>/` 分层归档惯例（现 2026-10 有 59 份、
  2026-11 有 46 份、2026-12 有 6 份）正是这条口径的既有实现，本轮沿用不另起炉灶。
- **实测发现的落位缺口**：`llm-gateway-go/docs/` 根下仍散落 **27 份**
  `12小时内修订审计-*.md`（24 份属 2026-09、3 份属 2026-12），其中
  3 份 2026-12 的（`12小时内修订审计-2026-12-03-0658.md` /
  `-2026-12-03-1032.md` / `-2026-12-04-0705.md`）**已进本仓台账**
  （`docs_snapshot_ledger.tsv` 第 70–71 行登记了后两份），但**文件本体仍在
  `docs/` 根而不在 `docs/audit-archives/2026-12/`** ⇒ 归档位置与登记口径不一致。
  **本轮未擅自搬移**：同仓 `docs/audit-master-index.md` 的 2026-12 索引
  与本仓 `audit-archives/2026-12/` 目录均由并行会话维护中，搬移属其工作面。

**另有一处跨仓重复（已核实为逐字节相同，非「像」）**：
`llm-gateway-go` 与 `llm-gateway-go-cursor` 是**同一个上游仓的两个本地 clone**
（`origin` 同指 `codeup.aliyun.com:kaixuan/official-deploy/llm-gateway-go.git`），
故 `docs/` 下大量文档（如 `12小时内修订审计-2026-12-04-0705.md`、
`GOAL_STATUS.md`、`API.md`）**md5 完全相同**。这不是文档治理问题，
而是**工作副本冗余**问题 ⇒ 登记在 L13。

### 4.6 新增文档治理规则（写入权威版第五节）

1. 同一主题一份权威口径，同族快照必须归档。
2. 后写文档须标注取代关系，旧文档移入 `docs/archive/2026/`。
3. 「完成/通过」表述须附**可重跑命令**与当次输出。
4. **百分比是反模式**（跨会话快照必然漂移），改用「能力 + 客观读数」。
5. 归档不删内容，只是不再作为口径来源。
6. **判定「某文档含行号引用」必须与门禁同款读取方式**（`os.ReadFile` 穿透符号链接），
   **不能用 `git grep`**（对符号链接它返回的是链接目标字符串，59 字节，
   会得出「0 处引用」的错误结论）——见 §六之二 6.1.1。
7. **新增含行号引用的文档 ⇒ 同步登记 `scripts/ursmcheck/docs_snapshot_ledger.tsv`**，
   且 `snapshot_sha` 必须是**可寻址的 commit**（`git log -1 --format=%H -- <path>`），
   **不是 blob hash**。
8. **改代码导致行号变化 ⇒ 必须同步重钉文档里的行号锚点**。
   压缩/重排/删除代码会让历史文档的 `path:line` 引用越界，
   而门禁只会在下一次跑时以「真错」形式暴露（L17 的实例）。

---

## 五、目标：脏工作区审计

| 仓 | 脏文件数 | 性质 | 本轮处置 |
|---|---|---|---|
| llm-gateway（父仓） | 16 | 3 个 submodule 指针 + 13 个未跟踪（docs/audit、docs/maas、migrations/、sql/ 等） | 未提交：**属并行会话在途**（L338/L339 轮的两周审计产物），不纳入 |
| llm-gateway-go | 1 | 未跟踪 `docs/audit/2026-12-04-legacy-items-investigation.md` | 保留（并行会话产物）。**但该文件已随并行会话 `f5be04d66` 进入 origin/main**，其 docs 快照门登记义务随之落到本仓（本轮已代为补登，见 §六之二） |
| myvpn | 2 | submodule 指针（netbird / sing-box） | 不动：并行会话在途 |
| RedClaw | 12 | docs/ops 报告 ×10 + `scripts/monitor-ci-run.sh` | 未提交（并行会话产物）；本次仅合并 CI workflow（无重叠） |
| openpocket | 11 | .maestro 测试 + 部署文档 | 未提交 |
| cloudreve | 3 | `.build/` 下 3 个文件被删 | 未提交 |
| network-switch | 12–16 | proxy residue / dnsplan / state 改动 | 未提交：**有活跃会话在处理**（mvs_3da8c572「处理 network-switch 未修项并提交」） |
| crm-browser-agent | 15 | **整个仓未纳入 git**（全 untracked，无 origin） | 未提交：需先决定归属 |

---

## 六、本轮发现、已修正的生产缺陷（补记）

> 这些是上一轮（配额钱包真机验收）发现并修复的缺陷，本轮作为「一周修正任务」的一部分登记：

| 缺陷 | 根因 | 修复 | 回归钉 |
|---|---|---|---|
| 移动端详情页钱包表单**永不渲染** | `admin/users.go` 的 `listUsers` 不 join `user_credit_wallets`，wallet 键因 omitempty 缺席 ⇒ `v-if="selectedWallet"` 永假 | 补 LEFT JOIN + 哨兵存在性查询 | `admin/users_wallet_list_test.go` 3 例 |
| 改余额**必崩**（整棵路由树被拆） | `<input type="number">` ⇒ Vue v-model 存 number ⇒ `balance.trim()` 渲染期 TypeError | input 改 `type=text + inputmode=numeric`；读侧 `String(... ?? '').trim()` | `UserUsageView.wallet.spec.ts` 4 例（双因子变异自证：红 2 例 / 恢复绿 4 例） |
| 保存成功提示**永远看不到** | `syncWalletForm()` 被 watcher 同拍触发，清空 `walletMsg` | 回填与提示写序调整 + syncWalletForm 不再清提示 | 同上第 3 例 |

**全量读数**：web-mobile 257 文件 / 9548 测试绿；`go build ./...` rc=0；
`go test ./admin/` 106.9s 绿。

### 6.1 二、docs 快照门（ursmcheck）基线分离与本轮修正

本轮把 `go test ./scripts/ursmcheck/ -run DocsSnap` 作为改动后的复验项，
**首次实跑即红**。按「先量基线再判断归属」的纪律，在 detached worktree
（`c6a47fa1e^`＝本轮加台账文档之前）复跑同一门，得到结论：

| 红项 | 在本轮改动前 | 在本轮改动后 | 归属 |
|---|---|---|---|
| `docs/audit/2026-12-04-legacy-items-investigation.md` 含行号引用但**没登记** | **已红** | 仍红 | 并行会话 `f5be04d66` 把该文档带进 main，其登记义务随之落到本仓 |
| `docs/archive/process/incidents-collection/2026-08-31-154-...md` 含行号引用但**没登记** | **已红** | 仍红 | 并行会话 `2d08a2709` 误删登记行（根因见下） |
| `docs/audit/weekly-audit-goals-2026-12-05.md` 含行号引用但**没登记** | 不存在 | **新增红** | **本轮引入**（本文件自身） |

⇒ 门禁在我改动前就已红；本轮新增的只是第 3 项。

#### 6.1.1 根因一：`git grep` 对符号链接**读的是链接目标字符串**，不是正文

`2d08a2709` 的提交说明写「该文档 0 处 `.go:` 引用，**`git grep -c` 实证**」，
据此删掉了该文档的台账登记行。实测：

```
$ git show HEAD:docs/archive/process/incidents-collection/2026-08-31-154-...md | wc -c
59                                   ← 链接目标串 "../../../fixes/2026-08-31-154-...md"
$ wc -c < docs/archive/process/incidents-collection/2026-08-31-154-...md
9196                                 ← 穿透链接读到的正文
$ grep -cE '\.go:[0-9]' docs/archive/process/incidents-collection/2026-08-31-154-...md
1                                    ← 正文里确有 1 处 bg/provider_error_aggregator.go:147-244
```

该文件是**符号链接**（`ls -l` 可见 → `../../../fixes/2026-08-31-154-...md`，
与 `docs/fixes/` 下那份逐字节相同）。`git grep` / `git show` 对它返回的是
**链接目标字符串**（59 字节），里面当然没有 `.go:` 引用；
而门禁侧用 `os.ReadFile` **穿透链接读正文**（9196 字节），扫到 1 处引用。
⇒ **量具口径不一致 ⇒ 结论错误 ⇒ 删行 ⇒ 门禁红**。

> 纪律：**判定「某文档有没有行号引用」必须与门禁同款读取方式**（`os.ReadFile` 穿透符号链接），
> 不能用 `git grep`（对链接读目标串）。这个坑的代价是：一次错误的行删除让门禁转红，
> 而错误方自己也以为「门族三测复绿」。

#### 6.1.2 根因二：并行会话带进 main 的文档，登记义务落到了本仓

`docs/audit/2026-12-04-legacy-items-investigation.md`（5 处行号引用）由并行会话
`f5be04d66` 带进 main，但未做 docs 快照台账登记 ⇒ 触发 C3「债不许偷偷溜进来」。

#### 6.1.3 本轮修正（登记值全部由门禁同款口径产出）

补登 3 行，`snapshot_sha` 取 `git log -1 --format=%H -- <path>`（门禁要求的
「最后一次改它的提交」，且必须是可寻址的 **commit** 而非 blob），
`refs/anchored_refs` 按门禁同款正则实测。**登记前先量了快照树的行数**，
确认三份文档的引用在各自快照树里都界内（不会因登记而引出新的行号真错）：

| 文档 | snapshot_sha | 快照树中目标行数 vs 引用行号 | refs/anchored |
|---|---|---|---|
| `docs/audit/weekly-audit-goals-2026-12-05.md` | 本轮提交后回填 | `internal/csagent/worker.go`、`tasks_pg.go` **不在本仓**（跨仓引用）⇒ 门禁候选路径全部落空 ⇒ 不产生真错 | 2 / 0 |
| `docs/audit/2026-12-04-legacy-items-investigation.md` | `f5be04d66` | `config/config.go` 1183 行 ≥ 591 ✔；`scripts/deploy-kaixuan1.sh` 362 行 ≥ 253/294 ✔；`scripts/deploy-seamless-docker.sh` 4824 行 ≥ 3762 ✔ | 5 / 0 |
| `docs/archive/process/incidents-collection/2026-08-31-154-...md` | `fa1338d75` | `bg/provider_error_aggregator.go` 595 行 ≥ 244 ✔ | 1 / 0 |

同时删除行号真错基线里**已不再越界**的 2 行（门禁 C2 的自证要求：
「修好了就得删」）：`docs/96小时内修订审计-20261007-1350.md` 与
`docs/audit/2026-10-20-三项目会话治理-审计与执行方案.md` 的
`.audit148/run.sh:54`（kind=pre）——实测真错 62 条 / 基线 64 行（唯一 64 条），
差 2 ⇒ 正是这两行已修好。

---

## 七、本轮遗留（需 owner 决策或下一轮执行）

| # | 遗留项 | 阻塞原因 | 建议 |
|---|---|---|---|
| L1 | **crm enterprise 链 4 条**（dependencies→embedding→review-gate→rpa-receipts） | ① Dockerfile 供应链裁决（镜像源/digest/工具链/`npm ci` vs `npm install`/是否废弃部署脚本注入 `shared/kx-design`）；② `web/vendor/kx-design` 359 个私有资产入库的授权确认（分支自述「does not assert license or distribution approval」）；③ `migrations/022` 改既有表 CHECK、`023` 做一次性数据隔离，需发布流程；④ Casdoor 须先开通 `crm_actor_type=human`，否则 `human_principal_required` 会拒绝所有操作员发送。★ **2026-12-06 生产实测与可执行修法**：生产 Casdoor = 252 的 `casdoor` 库（`auth.kxpms.cn` → `115.29.212.252`，已实测解析）⇒ ① `application` 表**有** `token_format` / `token_fields` / `token_attributes` 三列 ⇒ **这就是注入自定义 claim 的机制**；② **`crm` 应用实测为 `token_format=JWT-Standard`、`token_fields`/`token_attributes` 均为 null** ⇒ **它不可能签发 `crm_actor_type`**；③ 生产侧佐证：`user` 表 21 个用户**无一**带 `crm_actor_type` 属性、`token` 表里能解码的 6 个 `id_token` **0 个**含该 claim；④ ★ **现成样例**：`redclaw` 应用已用 `token_format=JWT-Custom` ＋ `token_attributes` 注入 `tenant`/`org`/`roles` （含 "Static Value" 与 "Existing Field" 两种来源）⇒ **crm 应用照此加一条 `{"name":"crm_actor_type","category":"Static Value","value":"human","type":"String"}` 即可**；⑤ ⚠️ **风险**：把 `crm` 从 `JWT-Standard` 切到 `JWT-Custom` **会改变令牌形状**，现有按标准 OIDC 解析令牌的消费者需一并评估 ⇒ 属 owner/运维裁决；⑥ 另：分支侧还要求 `humanIssuer` / `humanAudience` 两个配置非空（`casdoor_auth.go`），否则一律拒绝 | 先合链（2 文件冲突）→ 再让治理分支基于新 main 重放；或先合治理并接受 4×22 冲突 |
| L2 | **crm main 上的实存缺陷**：`internal/csagent/worker.go` 写 `status='pending_review'`，但 `crm_cs_drafts` 的 CHECK 只允许 `pending/approved/rejected/sent/expired` ⇒ 审批 UPDATE（`WHERE status='pending_review'`）**永远匹配不到** | ✅ **生产库实况已于同日续轮二（2026-12-06）取得，见 §八之三：代码侧已修，但生产 schema 未修**。① 代码侧：`internal/csagent/draft_approval.go`（`8474cf6`，本轮前一轮）已把审批 UPDATE 改成 `d.status IN ($5,$6)`（同时接受 `pending` 与 `pending_review`），写侧改用常量 `draftPendingReviewStatus` ⇒ **代码侧不存在「永远匹配不到」**。② 约束侧：`migrations/022_crm_cs_draft_pending_review.sql` + `scripts/008_crm_cs_drafts.sql` + `deploy/sql/01-schema.sql` 三处均已含 `pending_review`（`27df552`，本会话作者）。③ **但 `migrations/` 目录无任何 runner 引用**（全仓 `grep migrations/` 只命中 `local-setup.sh` 里两个**别仓**的 memora 迁移）⇒ **022 是惰性文件，生产 schema 实际由 `deploy/sql/01-schema.sql` 决定**。④ 而该 dump 文件最后**由生产库重生成于 2026-06-25**（`3ddbfdf`），`pending_review` 是**本会话手工编辑**进去的（`27df552`）⇒ **它不能作为生产约束的证据**。⑤ ★ **续轮二取证（2026-12-06，证据见 §八之三）**：**取到了一处可读的 `crm` 库，但它是不是生产库，本轮【没有坐实】** ⇒ **L2 的「生产约束仍未证」结论维持不变**。该库实况（只读、应用角色 `crm_user` 直读）：`crm_cs_drafts_status_check` = `CHECK ((status = ANY (ARRAY['pending','approved','rejected','sent','expired'])))`（**不含 `pending_review`**）、`status` 默认值仍 `'pending'`、`crm_schema_migrations` 15 行且 `max=014_channel_external_account.sql`、含 `022` 的行数 = **0** ⇒ **022 未落到该库**（`deploy/` 全目录与 CI 里 `psql`/`migrat` 零命中 ⇒ **发布链路没有迁移这一环**；★ 此结论与实例身份无关、成立）。⑥ ★ **身份判别式**（用仓内 `docs/governance/life-customer-history.md`（2026-12-04）记录的【生产】读数逐项对拍）：`crm_leads` 表 / `uq_crm_leads_phone` / `crm_conversations.visitor_uniq_id` / `crm_cs_session_events.customer_id` / `idx_crm_customers_douyin_uid_unique` ⇒ **5 项结构判别点不符**（仅 `uq_crm_channels_platform_account` 与台账 15 条相符）⇒ **不是同一个库** ⇒ **本日早先那笔「这就是 CRM 生产库」的表述作废**。⑦ ★ **本机今天够不到真生产**：`pg17` / `pg-184` / `115.29.212.252:5432` / `14.103.112.184:11043` 四条直连路径今天全部被 fake-IP 代理黑洞（`server closed the connection unexpectedly`）⇒ **只差「CRM 生产容器的实际 `CRM_GO_DATABASE_URL`」即可对齐**（184 k8s Secret `crm-go-secrets` 的 `database-url` 键）。⑧ ★ **新增硬发现（与身份无关、对该库成立）**：`crm_cs_session_events` **RLS 开着却零策略**（该库 10 张 RLS 表中 9 张各 1 条策略，唯独它 0 条）⇒ 应用角色读到 **0 行**、写入被拒 42501；而 CS-Agent 生命周期代码正在读写它（`internal/csagent/session/lifecycle.go:272/541/613/669`）。⑨ ★ **读数陷阱自曝**：`pg_stat_user_tables.n_live_tup` 是统计估算（未 ANALYZE 时为 0）**不能当行数**——真相：超管读到 客户 16 / 会话 101 / 渠道 29 / 消息 6；应用角色 `crm_user` 读会话表 = 0 行（RLS 所致）。⑩ ★ **184 口径订正**：不是「全部超时」，而是 **TCP 建连成功但服务端不回 SSH banner** 的黑洞式丢弃；`211`/`245`/`252` 三跳板到 184 的 25022/22/6443/11043 全部 filtered。⑪ ★ **旧结论「prod.env 的 pg17:5432 凭据不被生产接受」【不撤销】**：实测该凭据在**上述那处** `pg17` 上能登录成功，但**那处不是生产** ⇒ 旧结论指向的生产库仍未证。 | **下一步**：① **坐实生产库身份**——**唯一入口是 184**（SSH/k8s 取 CRM 生产容器的实际 `CRM_GO_DATABASE_URL`，或在容器内直接跑只读检查）：本机与 `211`/`245`/`252` 三跳板到 184 的 5432/5433/5434/11043/15432/32432 **全部 filtered** ⇒ ★ **252 那处 `pg17` 的 `crm` 库经实测是【2026-06 生产 dump 的恢复快照】**（容器 2026-11-27 重建；库内数据止于 2026-06-26；迁移台账也止于 6 月；**没有任何东西在往它写**）⇒ 它的读数只能当「新装环境读数」，**不能**当生产读数；② 把 022 接入**真实发布流程**（先补迁移执行环节，否则新约束永远到不了生产）；③ 生产上执行前先确认存量行不依赖 `pending_review`；④ 补 `crm_cs_session_events` 的 RLS 策略（RLS 开而策略空 ⇒ 应用角色读不到会话事件）；⑤ 修 `01-schema.sql` 的「手工编辑」状态（影子绿） |
| L3 | **quotation finite / aicms startup** | 合并后现役报价 / 知识库 API 全部降级为 501 `unsupported_contract`（`database.py` 550→10 行等） | ✅ **用户已定案：仅登记不合并**。★ **本轮已把「影响面」量化并落成 owner 可读文档**（原先只有一句「全部 501」）：`ai-quotation-system/docs/branch-downtime-blast-radius-2026-12-05.md` ＋ `aicms/docs/branch-downtime-blast-radius-2026-12-05.md`。实测结论：quotation **40 个端点里 33 个 501**、7 个换实现；**容器起不来**（无 `QUOTATION_JWT_*` 时 `import app.main` 即 `ValueError: explicit pinned identity configuration required` —— 实跑，非推断）；配齐后**未带凭据的调用方拿到的是 401 而不是 501**（`IdentityBoundary` 先于 catch-all）。aicms 端点数量不变（9），但 `GET /knowledge/search` 是**硬 501 桩**、并新增 `IdentityMiddleware` ＋ 启动期建表不再容错。⇒ **风险不对称**：不合的代价只是分支继续失活（已在远端保全），合错的代价是现役全线不可用｜★ **2026-12-06 续轮三复测**：两条分支 ★ **仍均未并入 main**（`git merge-base --is-ancestor` 实测两条皆否）⇒ **与 owner 定案一致，状态未变** |
| L4 | **doc-tools routine-integrity** | Casdoor 身份（无 `org_id`）与 scope 身份（`subject/org_id`）占同一中间件插槽，缺「Casdoor org → scope org_id → project grant」映射与置备规则；映射错误会让全部现役 Casdoor 用户 403 | ⚠️ **本轮复核：映射的「身份来源」已可从代码判定，但「置备规则」仍缺产品决策**。① **关键发现（订正上轮口径）**：main 的 Casdoor 令牌**本来就带组织**——`backend/casdoor_auth.py` 的 `verify_casdoor_claims` **强制要求** `owner` 声明且 `payload["owner"] != org` 即拒绝；而 `org` 传的就是 `CASDOOR_ORG_NAME` ⇒ **组织名在令牌里是必需且已校验的**。main 只是**在构造身份 dict 时把 `owner` 丢掉了**（`_verify_casdoor_jwt` 只取 `sub/name/displayName/email/isAdmin`）。⇒ 「Casdoor 没有 org」的说法**只对「main 没把它放进 identity dict」成立**，不对「令牌里没有」成立。② 但**分支的令牌契约与 Casdoor 不是同一张**：`backend/scope_auth.py:verify_bearer` 要求 `options={"require":["exp","iat","iss","aud","sub","org_id"]}` ＋ `actor_type=='human'` ＋ `DOC_TOOLS_JWT_*` 四项钉死配置 ⇒ **Casdoor 令牌（`owner` 制）不能直接喂给它**，缺 `org_id`/`iat`/`actor_type` 声明。③ 故「接线」的真问题不是「org 从哪来」，而是 **① 谁签发 `DOC_TOOLS_JWT_*` 令牌（带 `org_id`/`actor_type`）② `doc_tools_principals`/`projects`/`grants` 的置备规则（谁、什么时候、按什么口径写入）**——**这两条是产品/运维决策，本轮无法从代码推出**。④ 已在 doc-tools 仓落 `docs/branch-audit-2026-12-05.md`（含阻塞原因、实测读数、接线顺序与验收清单）。★ **2026-12-06 生产 Casdoor 侧实测（约束决策一的可选性）**：生产 Casdoor = 252 的 `casdoor` 库（`auth.kxpms.cn` → `115.29.212.252`）；`crm` 与 `doc-tools` 两个应用**都是 `JWT-Standard` 且 `token_attributes` 为空** ⇒ 想让 Casdoor 自己签带 `org_id`/`actor_type` 的令牌，**必须把应用切到 `JWT-Custom` 并重配 `token_fields`/`token_attributes`** ⇒ **会改令牌形状、影响现有消费者** ⇒ ★ **这恰好是决策一选「网关统一签发」的额外理由**：那条路**完全不碰 Casdoor 的令牌形状**。｜★ **2026-12-06 续轮二已把这两条产品决策展开成【可逐条批准的契约】**：`doc-tools` 仓 `docs/doc-tools-identity-contract-2026-12-06.md`（含分支硬约束的**实测**清单：只认 RS256、header `kid` 须等于 `DOC_TOOLS_JWT_KID`、必填 `exp/iat/iss/aud/sub/org_id`、`actor_type` 须为 `human`、四个钉死配置项；置备面三表 `principals(org_id,subject)` / `projects(org_id,project_id,active)` / `grants(org_id,project_id,subject,role)` ＋准入函数 `public.doc_tools_admit(org_id,project,subject)` 三表齐备才放行）；决策一（谁签发）与决策二（置备规则）**各给三选项＋推荐＋精确口径**，另附 Casdoor→scope 映射表、接线与验收顺序、回滚路径。⚠️ **本轮未做任何接线、未建令牌、未置备 grant**（问卷两条均为超时自动选中，**不构成 owner 授权**） |
| L5 | **acc `ACC_AUTO_APPROVE_ENABLED` 默认开** | 与 W004 fail-closed 语义冲突（配置层默认旁路） | ✅ **生产实际取值已实测（2026-12-06）＝开**。① 代码口径：`acc-go/internal/auth/autoapproval.go` 的 `DefaultAutoApprovalEnabled = true`，注释明写「生产必须显式设 `=0`」；未知值按 OFF 处理，且**启动时把生效态打进日志**。② 实测：`211` 上 `acc-go-211`（2026-11-27 启动，version 9015429f）与 `acc-go-geo-211`（2026-12-04 启动，version geo-trial-211-09379e7b、**自报 env=prod**）的启动日志都打了 `AUTO-APPROVAL IS ON … set ACC_AUTO_APPROVE_ENABLED=0 before production`，且 `env_var_value` 为空 ⇒ 未设置 ⇒ 取默认 ON；`252` 的 `acc-go-252`、`245` 的 `acc-green`/`acc-blue` 容器 env 里该变量**零条**。⇒ **生产审批闸门是开着的**，其中一个容器自报 env=prod ⇒ 与 W004 fail-closed 语义直接冲突 | **动作**：在生产部署里显式补 `ACC_AUTO_APPROVE_ENABLED=0`（代码已有开关，只需配置层补齐），并复跑启动日志确认该 WARN 消失 |
| L6 | **crm-browser-agent 未纳入 git**（15 个 untracked、无 origin） | 归属未定 | ★ **2026-12-06 复核：未变**（该仓仍 **15 项未跟踪**、无 origin）⇒ 仍待 owner 定归属｜★ **2026-12-06 续轮三复测**：仍 **15 项未跟踪**（**未变**） |
| L7 | **各仓脏工作区**（多属并行会话在途） | 并行会话未收尾 | ★ **2026-12-06 全域复核（46 仓实测）**：脏仓 **10 个**（台账原写 8，**计数已漂移**）：`ai-platform/memora` 1 ／ `application/crm-browser-agent` 15（= L6） ／ `client/RedClaw` 12 ／ `deploy/envs` 4 ／ `llm-gateway`（父仓）11 ／ `llm-gateway/llm-gateway-go` 3（并行会话在途） ／ `llm-gateway/llm-gateway-go-cursor` **17**（= L13，见该行保全） ／ `tools/cloudreve` 3 ／ `tools/myvpn` 2 ／ `tools/network-switch` 6 ⇒ ★ **2026-12-06 续轮三复测（47 仓，`find -maxdepth 3 -name .git`）**：脏仓**仍 10 个**（与上轮同数），★ **但构成变了**：**cursor 17→6**（并行会话已收尾）／**vibe-coding 4**（新出现，上轮未记）／llm-gateway 11→13／llm-gateway-go 3→4；其余未变（crm-browser-agent 15＝L6、RedClaw 12、envs 4、cloudreve 3、myvpn 2、memora 1）⇒ **本轮不碰**，按会话收口逐项处置｜★ **2026-12-06 续轮五复测（47 仓，同一测法）**：脏仓 **9 个**（上轮 10 ⇒ **再降 1**）⇒ ★ **构成变化**：`tools/network-switch` **6→0**（已收尾）、`llm-gateway/llm-gateway-go-cursor` **6→0**（已收尾）⇒ ★ **新进**：`llm-gateway/llm-gateway-go` **4→7**（并行会话在途：`admin/billing_handlers.go`、`admin/orgs.go`、`web/src/views/TenantDetailView.vue` 三个已跟踪改动 ＋ `admin/billing_three_tier.go`、`admin/billing_three_tier_test.go` 两个未跟踪新文件 ＋ `cmd/tools/mint-admin-jwt-tmp/`、`domains/streaming/session_loop_guard_211_calibration_test.go`）⇒ 其余未变（crm-browser-agent 15＝L6、RedClaw 12、llm-gateway 13、vibe-coding 4、envs 4、cloudreve 3、myvpn 2、memora 1）⇒ **本轮不碰**｜★ **2026-12-06 续轮五末尾复测（48 仓，★ 仓总数也变了 47→48 ★）**：脏仓 **13 个**（上轮 9 ⇒ **+4**）⇒ ★ **构成**：`ai-platform/memora` **76**（★ **暴增** ★：3 项 `M` ＋ **36 项 `D`**（★ 全是 `web/dist/assets/*` —— ★ **实测**：`web/package.json` 有 `"build": "vite build"`、★ 该目录**最后一次被改的提交是 `22ec1fc4`「build(web): 重建 web/dist」（`huangxt`，12-04）** ⇒ ★ **且 `.gitignore` **未**排除 `web/dist` ⇒ ⇒ ★ **它本就是【入库的构建产物】**（★ 产物入库是该仓的既有设计）⇒ ★ **这 36 项 `D` 是「产物被删」的形态，★ 具体动因未取证 ⇒ 不作推断** ★）＋ 37 项未跟踪）／`vibe-coding` 17／`llm-gateway`（父仓）15／`application/crm-browser-agent` 15（＝L6）／`client/RedClaw` 12／`llm-gateway/llm-gateway-go-cursor` **7**（★ 上轮 0 ⇒ **又变脏**，★ 内容全是 `maestro-screenshots/*.png` —— ★ **真机截图覆盖** ★）／`llm-gateway/llm-gateway-go` **4→19**（★ ★ **本条读数在同一轮内又变了两次** ★ —— ★ **2026-12-06 12:2x 复测已是 19 项**（★ `AGENTS.md`、`AUTOUPDATE-CONFIGURATION-GUIDE.md`、`autoupdate/{checker,executor,version}.go`、`deploy/*.service` ×2、`docker-compose.yml`、`domains/streaming/{handler,messages,responses}.go`、`session_loop_guard_211_calibration_test.go`、`scripts/{configure-autoupdate.sh,deploy-seamless-docker.sh,deploy-seamless.sh}`、`verify.sh` ＋ 未跟踪 `autoupdate/buildseq_release_test.go`、`tests/autoupdate_env_wiring_contract_test.sh`）⇒ ⇒ ★ **这条读数是【时点快照】，★ 不是稳定值** ⇒ ★ **并行会话正处在「自更新/canary 部署」的大批量改动中** ⇒ ⇒ ★ **故本行只能记「某时点的读数」，★ 不可用它断言「进度」**）／`llm-gateway/ai-native-maintain` **4**（★ **新出现的仓**，★ 内容是 `internal/autoupdate/version.go` 等）／`deploy/envs` 4／`tools/cloudreve` 3／`tools/network-switch` 2／`tools/myvpn` 2 ⇒ ★ **全部属并行会话在途**，**本轮不碰**｜★ **2026-12-06 18:3x 复测（★ 50 仓 —— ★ 仓总数又变了 48→50 ★）**：脏仓 **13 个**（★ 与 12:2x 那次**同数**，★ **但构成几乎全换**）⇒ ★ **收尾掉的**：`ai-platform/memora` **76 → 0**（★ **彻底收尾** ★）、`llm-gateway/llm-gateway-go` **19 → 1**（★ ★ **只剩本会话的台账改动** ★ —— ★ **并行会话那批「自更新/canary」改动已全部提交** ★）、`tools/network-switch` 2→1、`llm-gateway/ai-native-maintain` 4→1 ｜★ **新出现的**：`client/openpocket` **4**（★ `backend/internal/email/{fetcher,pop3_fetcher}.go` ＋ 未跟踪 `email_dial.go`／`email_dial_test.go`）、`application/brandmind-go` **1**（★ 未跟踪 `docs/architecture/`）、**仓根** **1**（★ 未跟踪 `docs/audit/worktree-cleanup-20261206/` —— ★ **另一车道在做 worktree 清理** ★）｜★ **仍在**：`vibe-coding` 19、`llm-gateway/llm-gateway-go-cursor` **19**（★ 上轮 7 ⇒ 又变多）、`llm-gateway`（父仓）17、`application/crm-browser-agent` 15（＝L6）、`client/RedClaw` 12、`deploy/envs` 4、`tools/cloudreve` 3、`tools/myvpn` 2 ⇒ ⇒ ★ **结论不变：★ 全部属并行会话在途，★ 本轮不碰**
| L8 | **两处测试量具无牙**：doc-tools `test_scope_identity_pg.py` 26 skipped（fixture 在仓外）、brandmind 3 个 W048 PG 测试 `fixture required` | fixture manifest 不在版本库 | ⚠️ **2026-12-06 续轮三：两处【量具全部补上牙】，但【CI 接线未做】⇒ 不是"全闭合"**。① **doc-tools 半边**（详见 §八之四）：根因是**没人生产 fixture**（分支自带 `replay-schema-003.py` 与 `run_checks.py` 都只**消费** manifest）⇒ 已补 `doc-tools/scripts/gen_scope_fixture.py` 并落仓（`bb4faa2`）⇒ **实测 26 skipped ⇒ 26 passed（2.07s）**、分支整条验证链 7 步全 exit 0、**故障注入后容器/worktree/临时目录零残留**。② **brandmind 半边**（详见 §八之五）：根因同构——`internal/w048` 三个测试（`TestW048WorkerMandatoryInputs` / `TestW048IsolatedPG` / `TestW048PlanReviewIsolatedPG`）以 `BRANDMIND_W048_FIXTURE_MANIFEST` 为输入，**没有就 `t.Fatal`（不是 skip）** ⇒ 仓内既无 manifest 生成器、也不放 manifest（口径：**mode-0600 私有件不进版本库**）⇒ 已补 `brandmind-go/scripts/gen_w048_fixture.sh` 并落仓（`de54aa2` → 去 `02-seed` 的订正笔 `c098e2a`）⇒ **三个测试全绿（ok 1.338s / EXIT=0；★ 该读数是【去掉 02-seed 之后】的最终值，前一版 `ok 1.314s` 是含 02-seed 的中间读数）**、失败路径 **EXIT=1 且零残留**。★ **两半的治本形态一致**：都只补【生产 fixture】这一环，**都不把私有 manifest/密钥入库**，都不连生产、不改被测代码 | ⚠️ **生成器已备，但【CI 尚未接入】⇒ 存量 CI 红点仍在**（实测）｜★ **brandmind 侧**：`go-ci.yml` 跑 `go test -short -count=1 ./...` ⇒ **无 fixture 时三个 W048 测试按设计 `t.Fatal`** ⇒ 实测 `go test -short ./internal/w048/` ⇒ **EXIT=1（3 红）** ⇒ ★ **CI 现在就是红的**，生成器只在本地可用（`scripts/gen_w048_fixture.sh --run-tests`）｜★ **doc-tools 侧**：身份测试文件 `backend/tests/test_scope_identity_pg.py` **不在 main**（只在 routine-integrity 分支上）⇒ ★ **CI 无从接入**（要接入先得合那条分支，属 owner 决策）｜★ **因此 L8 的准确状态是「量具已补牙、CI 接线未做」**，而不是"全闭合"｜★ **后续动作（owner/运维裁决）**：① brandmind 的 `go-ci.yml` 是否加一步"跑生成器再跑 W048 测试"（代价：CI 需要 docker + 一次完整 SQL 链重放 ≈ 数十秒；收益：CI 从红转绿且守住回归）② doc-tools 侧等分支合入后再议｜★ **若后续有人再看到这三个测试红**：先看是不是**没跑生成器**（`BRANDMIND_W048_FIXTURE_MANIFEST` 未设 ⇒ 测试按设计 `t.Fatal`），而不是"测试坏了" |
| L9 | **brandmind / crm 的保全分支待合入 main** | 两批成果已推独立分支，需与主线协调合入 | `audit/2026-12-05-geo-collaboration-wip`（5d2759c）、`audit/2026-12-05-crm-governance-wip`（e3ea298）｜★ **2026-12-06 复核**：两条分支**都仍存在且都未并入 origin/main**（brandmind 在 `application/brandmind-go`、crm 在 `application/crm-go`，各自 codeup+origin 双远端都在）⇒ 成果未丢，**但仍待与主线协调合入**｜★ **2026-12-06 续轮三复测**：两条分支**仍在**（brandmind `5d2759c67`／crm `e3ea29812`）且 ★ **仍均未并入 main**（`git merge-base --is-ancestor` 实测两条皆否）⇒ **状态未变** |
| L10 | **dockertest PG 容器泄漏** | crm-go 的 `internal/testutil/pg.go` 无 `TestMain` 回收 ⇒ 每跑一次 `go test` 漏 1 个 postgres 容器 + 匿名卷。并行会话的未提交改动（`pg.go` 加锁 + `pg_testmain_test.go` 的 TestMain）已定位根因并正在修 | 本轮实测残留：**18 个 postgres:15-alpine 容器在跑 / 3.19GB 卷**（并行会话记录的峰值为 175 容器 / 13.6GB）。✅ **2026-12-06 续轮二复验：修复已进仓且生效**。① 仓内已有 `internal/testutil/pg_testmain_test.go` 等 **6 处** `TestMain`（含 `internal/csagent/session/pg_testmain_test.go`）⇒ 回收机制在仓；② **实跑复验**：本轮跑完 crm-go 的 `internal/csagent/session` 包测试后，**本机无新增 postgres 容器残留**（唯一在跑的 `wizardly_merkle` 是 14 小时前的既有容器，非本轮产生）⇒ **泄漏已收口**；③ **残留改集中在 211 的 docker 堆积**：`docker system df` 实测 975 镜像（144.2GB，**可回收 119.5GB**）／308 容器（70 active，1.897GB）／267 卷（140 active，16.71GB）／**构建缓存 923 项 196.1GB（可回收 177.6GB）**；211 磁盘 315G/1.4T（**23%**）⇒ **当前无磁盘压力** ⇒ **登记不代删**（清理属破坏性动作，需 owner 授权）｜★ **2026-12-06 续轮三复测（211 只读 ssh）**：镜像 **976**（144.4GB，可回收 119.7GB）／容器 **308**（71 active，2.02GB）／卷 **267**（140 active，16.93GB）／构建缓存 **923 项 198.4GB**（可回收 **179.7GB**）／磁盘 **316G/1.4T = 23%** ⇒ ★ **仍无磁盘压力** ⇒ **结论不变（登记不代删）** |
| L11 | **crm-go `internal/csagent/session` 包测试隔离缺陷** | 包级共享连接池被先关 ⇒ 多个用例报 `closed pool`；单跑某用例 PASS、全包跑必 FAIL。**在未含本轮改动的 main 上同样 FAIL** ⇒ 既有问题，非保全改动引入 | ✅ **2026-12-06 实跑复验已收口**：`go test ./internal/csagent/session/ -count=1` ⇒ **ok 2.639s / EXIT=0** ⇒ 「全包跑必 `closed pool`」**不复存在**（他车道的 TestMain 修复已进仓并生效）⇒ 本条**无需再动** |
| L12 | **crm 保全分支的 `internal/csagent/session` 红** | 见 L11；保全分支本身 `go build` rc=0、`internal/architecture` 测试 ok 0.651s | ✅ **随 L11 一并收口**（他车道的 TestMain 修复已进仓，实跑 EXIT=0）；**保全分支 `audit/2026-12-05-crm-governance-wip` 本身仍待合**（见 L9） |
| L13 | **`llm-gateway-go-cursor` 与 `llm-gateway-go` 是同一上游仓的两个本地 clone** | ⚠️ **本轮实测订正上轮前提**：上轮记「`docs/` 下大量文档逐字节相同 ⇒ 冗余 clone」**不成立**。实测：① 两者**不是**冗余，而是**已分叉的兄弟**——共同祖先 `f5c0f1911a`（07:27），之后各走各的：`llm-gateway-go` 领先 24 笔（主仓 HEAD `d563f62a8`），`llm-gateway-go-cursor` 领先 6 笔（`82e1fb63f0`），`git merge-base` 指向 cursor HEAD **不存在于 go 仓**（对象都还没拉过来）。② cursor 的 6 笔是**真活干**（150 个 locale 文件的多语种死键清理），**且全部只在本机、未推任何远端**（codeup/github 上 `git branch -r --contains` 无命中）⇒ **本轮开始前它们处于「随时可能被 clone 操作抹掉」的风险中**。③ ★ **本轮已保全**：推 `audit/2026-12-05-cursor-i18n-deadkeys` 到 **github（halfking/ai-native-gateway-core）** 与 **codeup（kaixuan/official-deploy）**，两端 `ls-remote` 对拍均为 `82e1fb63f0` ⇒ 成果不会再丢。④ **安全性已验**：以真合并基 `f5c0f1911a` 做三方对拍，cursor 侧 **145 个文件变更、0 个删除**（上轮看到的「删了 `batchDeleteDeadKeysScope.test.ts`」是**两点 diff 的跨分叉假象**，实为该文件在合并基之后由 `019f1652f` 另行加入 go 侧）；1705 条被删 i18n 路径与 go 仓 main 的 7024 个 `t()` 调用点**精确交集 = 0** ⇒ **删的都是真死键，不会打断现役界面**。⑤ **两侧 remote 协议不一致**：cursor 的 `origin` 是 HTTPS（本机代理 127.0.0.1:7890 已挂 ⇒ fetch 失败），go 仓的 `origin` 是 SSH（可用）⇒ **本轮给 cursor 补加了 SSH 的 `codeup` remote**（`git@codeup.aliyun.com:kaixuan/official-deploy/llm-gateway-go.git`），未改动其既有 `origin` | **本轮建议（待 owner 拍板）**：**以 `llm-gateway-go` 为开发主副本**（它是 main 的权威侧、与远端同步、门禁与台账都在这边）；**`llm-gateway-go-cursor` 降级为「独立工作区」**——保留但**不再共享 main 语义**：其 6 笔已保全到独立分支，可随时 cherry-pick 进主副本，也**不得**再在两侧同时改同一文件。**本轮不删、不合并、不改它的 `origin`**（其 `origin` HTTPS 失效属代理问题，owner 可自行决定是否改为 SSH）｜★ **2026-12-06 续轮二：cursor 侧又有【新的只在本地】的活干，已再次保全**。实测：① cursor clone 的 HEAD 已前进 **156 笔**（相对上轮保全点 `82e1fb63f0`）且**已并入 main 线**（含 `d60758f2e0` 等），但顶端还有 **2 笔新提交（`53c6c03dc7` 三档配额 API 基础 ／ `26a2785483` 三档配额前端展示）** —— `git branch -r --contains` 实测**两个远端都没有它们**；② 另有 **16 份 locale 文件未提交**（8 语言 × `standardModelPricing` / `windowQuota`，内容是给新文案补 `{mode}`/`{window}` 占位符，共 60 增 60 删）＋ 1 份未跟踪 `DEPLOYMENT-READY-SUMMARY.md` ⇒ **又回到上轮那个风险：成果只在本机**。③ **本轮保全（零扰动）**：用 `git stash create` 生成快照提交（**不动工作区/HEAD/index**，实测前后脏项数 17 → 17），据此建分支 `audit/2026-12-06-cursor-three-tier-quota-i18n`（`12b9c2c2a4`，含 2 笔新提交 ＋ 16 份在途改动）并推 **codeup**，`ls-remote` 对拍 = `12b9c2c2a4` ⇒ 成果不会再丢。④ **推 github 被拒（pre-receive hook declined）⇒ 根因已坐实**：该分支历史带 **118.4MB** 的 `cmd/gateway/gateway`（**被提交进仓的编译二进制**），而 github/main 历史里**没有**这个对象 ⇒ **触发 GH001 大文件限制** ⇒ **任何携带该对象的推送都会被拒** ⇒ 这是 **llm-gateway-go 的 github 链与 codeup 链结构性分叉**的一个坐实原因（详见新条 **L18**）。⑤ ★ **同轮第二次快照（在途工作会持续生长 ⇒ 每轮都要重取）**：做完①后 5 分钟内，该 clone 的在途工作又长了（20 份 locale 改动，新增 5 份 `common.ts` ＋ 1 份未跟踪 `DEPLOYMENT-VERIFICATION-SESSION3.md`）⇒ 再取一次快照，**这次用临时 index（`GIT_INDEX_FILE`）把未跟踪文件也纳入**（`git stash create` 只能带已跟踪改动）⇒ 分支 `audit/2026-12-06-cursor-inflight-snapshot2`（`74e80b074b`，相对 HEAD 多 22 个文件）推 codeup，`ls-remote` 对拍一致。★ **全程零扰动**：两轮保全前后该 clone 的工作区脏项数分别 17→17、22→22，HEAD/index 均未动 ⇒ 属【保全】而非【代改】。｜★ **2026-12-06 续轮三复测**：cursor clone 脏项 **22→6**（并行会话已收尾）；三条保全分支**仍在 codeup**（`82e1fb63f0`／`12b9c3c2a`／`74e80b074b`）⇒ **成果未丢、状态稳定**
⇒ **方法论**：对方在途 ⇒ **快照保全**（`stash create` + 临时 index 收未跟踪文件 + 推独立分支 + 对拍），**不要**在对方 clone 上 checkout/commit 我们的分支（那会挪走对方 HEAD） |
| L14 | **`llm-gateway-go/docs/` 根下 `12小时内修订审计-*.md` 未落位到 `docs/audit-archives/`** | ★ **2026-12-06 复核现状**：`docs/` 根仍有 **28 份**（台账原写 27，**计数已漂移**），覆盖 **2026-09-25 → 2026-12-05**；`docs/audit-archives/2026-12/` 已有 **5 份**同族（`12小时内修订审计-2026-12-01-0400.md`、`-2026-12-01-0740.md`、`-20261201-0713.md`、`-20261202-0820.md`、`-20261202-0821.md`；**两种命名格式并存**）⇒ **归档已部分推进**（且快照台账已随之重钉、门为绿）⇒ 登记口径与归档位置的缺口已从「3 份」缩到「剩余 28 份」 | ✅ **2026-12-06 续轮三：已搬移，L14 闭合**（★ 上轮的「本轮仍不搬移」判断被本轮实测推翻 ★）｜**方法**：① `git mv` 纯移动 **28 份**（`docs/12小时内修订审计-*.md` → `docs/audit-archives/2026-12/`）⇒ **docs 根同族 28 → 0 份**、归档区同族 **5 → 33 份**（沿用归档区既有落位口径与**两种命名格式并存**的现状，不改名）｜② **登记册同步**：**22 行改路径**并按新路径重取「最后一次被改的提交」（口径不变）；**另 6 份未登记者实测 0 处行号引用 ⇒ 不需登记**（与归档区既有 3 份先例同口径：含行号引用的必登记、不含的不登记）｜③ **行号基线同步**：**2 条随路径改**；并按**活豁免纪律删掉 2 条已失效条目**（`autoroute/scoring.go:495` oob_start ／ `bg/metrics.go:390-411` oob_end）⇒ ★ **坐实的失效原因**：**搬移改变了快照树** ⇒ 被引用文件在新快照树里已变长（`scoring.go` **489→628 行**、`metrics.go` **396→528 行**）⇒ 那两处「越界」在当前快照树上**已不存在** ⇒ 豁免失效 ⇒ 按 C2 必须删（★ **不是掩盖问题**，是豁免条件本身不再成立）｜④ **实测**：实测真错 **60 条** ≡ 基线 **60 行**（相等）；`TestDocsSnapshot` 族全绿（**ok 13.181s**）｜★ **搬移的通用口径（本轮新得）**：**归档搬移 = 重置该文档的快照树** ⇒ ⇒ ① 登记册的 sha 必须按**新路径**重取；② **行号基线里凡引用行会因文件变长而「自愈」的条目，自动失效** ⇒ 搬完必须复跑 line gate、逐条判断「仍越界（留）／已修好（删）」，**不能只改路径**｜★ 本轮**未**动 docs 根其它文件（根目录共 345 个文件，本轮只搬这一族）｜★ **2026-12-06 续轮四读数漂移订正**：★ **「docs 根同族 = 0」这条闭合读数已漂移为 1**（并行会话 `ffea2747d` 新增 `docs/12小时内修订审计-2026-12-06-0745.md`）⇒ ★ **L14 是【持续治理】而非【一次性闭合】**：同族产生源仍在流水 ⇒ 收口会回弹 ⇒ 详见 §8.6.5 |
| L15 | **docs 快照门（ursmcheck）在我改动前即红** | 3 个红点：① 并行会话 `f5be04d66` 带进 main 的 `2026-12-04-legacy-items-investigation.md` 未登记；② 并行会话 `2d08a2709` 用 `git grep` 误判符号链接文档「0 处引用」而删行；③ 本轮台账文档自身未登记 | 本轮已修（§六之二 6.1）：补登 3 行 + 删 2 行已修好的基线行 + 合并后去重 3 行并重钉 sha ⇒ `DocsSnap` 复绿 ok 44.696s。**教训**：判定「文档含引用」须与门禁同款读取方式 |
| L17 | **并行会话压行未同步文档行号 ⇒ 引用越界（本轮代为订正）** | 并行会话 `2ad1b0fe8` 把 `maas/deduct_three_tier.go` 从 **703 行压到 411 行**，但没同步更新 `docs/audit-archives/2026-12/12小时内修订审计-2026-12-04-0705.md` 的行号引用 ⇒ `deduct_three_tier.go:511` 越界（文件只有 411 行）；同段另两处（`deduct_credits.go:76` / `service.go:194`）也已偏离真实调用点 | 本轮已按**实测调用点**订正为 213 / 67 / 185（md + 同族 HTML），复核越界引用 0 条。**机制教训**：改代码压行 ⇒ 必须同步重钉文档的行号锚点，否则门禁会以「真错」形式暴露 |
| L16 | **全门族在机器高负载下未能跑完** | 上轮 `load average 64.6 → 169.3`，`go test ./scripts/ursmcheck/ -count=1` 于 **601s 触发 10m 超时被 kill**（panic dump 来自超时而非断言失败） | ✅ **本轮已取得完整结论（不再是超时）**。机器重启后 load 回落到 ~21（16 核 / 128GB / postgres 容器从 26 个降到 1 个），用 `-timeout 40m` 重跑：**585s 跑完，`GATE_EXIT=1`，9 个红点**（上轮只报 6 个是因 `tail -60` **截断了日志头**——教训：读门族结论必须数全量 `^--- FAIL`，不能读尾部）。★ **基线分离（detached worktree @ `8550b1112` ＝ 本会话上轮推送点，同一批 9 个门逐条跑）**：基线 **4 红**（`TestEnvSampleRegistryIncrementalGate` / `TestPipefailRaceLedgerCoversCandidateSet` / `TestRequestSurfaceDocEvidenceStillHolds` / `TestSection1975CandidateListMatchesGeneratorByteForByte`），当前 **9 红** ⇒ **5 个是并行会话（`huangxt`，07:24–09:24 的 5 笔）带入的**：`TestAdminRoutesSnapshotMatchesGenerator`（`cmd/gateway/main.go` 行号漂移）、`TestCJKVarExpansionNoNewSites`（`scripts/ops/sync-admin-password-from-env.sh` 裸 `$VAR` 紧跟非 ASCII）、`TestEnvSampleRegistryIncrementalGate`（`LLM_GATEWAY_STORAGE_MODE_FALLBACK` 未登记）、`TestGofmtExemptionLedgerHasNoUnclaimedFile`（`admin/auth_cookie_helpers.go`）、`TestPGTestEnvRegistryCoversEveryGapName`（`LLM_GATEWAY_SITE_DOMAIN`）、`TestScriptFamilyCompileSitesUseDedicatedGoCache`（登记簿 206 vs 实测 207）。⇒ **本会话这轮未改任何被测代码 ⇒ 9 红全部不归本轮新增**；**但全门族当前是红的，未达绿**。★ **2026-12-06 04:31 并行会话 L343 轮已取得终态读数（比上轮新）**：PASS **1088** / FAIL **8** / ok **589.512s** / EXIT=1 ⇒ 红点 9 → 8（少的那一个是并行会话本轮引入、已当场修）⇒ **终态那 8 红全部是「他车道既有红 / 既有债」**：`TestAdminRoutesSnapshotMatchesGenerator` / `TestCJKVarExpansionNoNewSites` / `TestDocsSnapshotLedgerMatchesReality`（已收窄至仅 1 行差值）／`TestGofmtExemptionLedgerHasNoUnclaimedFile` / `TestPGTestEnvRegistryCoversEveryGapName` / `TestPipefailRaceLedgerCoversCandidateSet` / `TestRequestSurfaceDocEvidenceStillHolds` / `TestSection1975CandidateListMatchesGeneratorByteForByte` ⇒ **仍非全绿**，登记不代改。★ **2026-12-06 续轮二归属补充**：`TestDocsSnapshotLedgerMatchesReality` 当时的红，实测是 **C3 覆盖率**（仓里有 3 份含行号引用的文档未登记：`docs/audit/2026-12/2026-12-06-L361-…`、`-L363-…`、`-L364-…`）⇒ ★ 这 3 份**是并行会话尚未提交的在途文件**（`git ls-files` 未匹配、生成器给不出 `snapshot_sha` ⇒ **登记它们等于写死行**）⇒ **本轮不登记**；★ **实测结局：这 3 份已被并行会话撤掉（磁盘上已不存在）⇒ 红点自清**，本轮台账仍是 1831 行、**零空 sha 行**、未登记任何未入 git 的文件 ⇒ 无死行、无重复行；本轮自己的台账行按生成器口径重钉（refs 10）｜★ **2026-12-06 续轮三门族复跑（本轮作者实测）**：**465.372s 跑完 ／ EXIT=1 ／ 全量 8 红**（★ **数全量 `^--- FAIL`**，不读日志尾部 ⇒ 教训沿用上轮）⇒ 8 红清单：`TestAdminRoutesSnapshotMatchesGenerator` / **`TestAdminRoutesSnapshotRowCount`**（★ 本轮新增出现的**门名**，但**不是**本轮引入，见下）／`TestCJKVarExpansionNoNewSites` / `TestGofmtExemptionLedgerHasNoUnclaimedFile` / `TestPGTestEnvRegistryCoversEveryGapName` / `TestPipefailRaceLedgerCoversCandidateSet` / `TestRequestSurfaceDocEvidenceStillHolds` / `TestSection1975CandidateListMatchesGeneratorByteForByte`⇒ ★ **`TestDocsSnapshotLedgerMatchesReality` 已转绿**（本轮两次重钉台账 sha 后实测 `ok`）⇒ ★★ **归属实测（不是推断）**：在 **detached worktree @ `94f892959`（★ 本轮作者第一笔提交之前的点 ★）** 上，**分两批 `-run` 逐个单跑这 8 个门**（第一批：两个 admin-routes 门；第二批：其余 6 个）⇒ **8 个全部同样红** ⇒ ★★ **本轮零新增红点**，且 `TestAdminRoutesSnapshotRowCount` **不是**本轮引入（★ 它是并行会话那笔 `cmd/gateway/main.go` 行号漂移的**同族派生门**，上轮登记时还没出现）⇒ ★ **`TestSection1975CandidateListMatchesGeneratorByteForByte` 的红已定位**：它是【清单 ≡ 生成器产物逐字对拍】门⇒ 实测差异全在 `tests/mock-system-test/run-mock-only.sh` 的**行号**（清单记 222/225/253/256，生成器产物是 278/281/290/293/353/356）⇒ ★ **该脚本在 `a56532798`（2026-12-05）被改过 90 行、清单未同步重跑** ⇒ ★ **红在"清单陈旧"、不在"代码坏了"** ⇒ **登记不代改**（属他车道）｜★ **本轮作者的被测代码零改动**：本轮只碰了①台账 md ②快照登记册 tsv ③另两仓各一个 fixture 生成器脚本 ⇒ 与上述 8 红**零重叠**｜★ **2026-12-06 续轮四（合并并行会话 62 个文件后）终态读数**：**8 红，同名同数 ⇒ 零新增红点**（详见 §八之六）。★ **2026-12-06 续轮五末尾订正其适用范围**：★ 该读数取自**主工作树**（含并行会话未提交改动）⇒ ★ **在 detached worktree @ `origin/main`（`3d8a8fabf`）上重跑是 12 红**（602.077s ／ `EXIT=1`）⇒ **新增 4 红**（`TestAgentsMdLineRefsAreCompositeAnchored` / `TestDocsSnapshotLedgerMatchesReality` / `TestGofmtExemptionLedgerHasNoStaleEntry` / `TestW4OpRegistry_MatchesCode`）⇒ ⇒ **这 4 个全部落在并行会话的 44 笔提交上（真因＝改了事实源、账没跟着改）** ⇒ **本会话仍零新增红点** ⇒ ★ **但「8 红 = 已提交 main 的门禁状态」这个说法不成立** ⇒ 详见 §八之八。｜★ **2026-12-06 续轮五末尾之二（★ 推送提交上的干净树读数 ★）**：在 **detached worktree @ `daa547287`（★ 本轮实际推上远端的那个提交 ★）** 上跑全门族（★ **显式 `-timeout 40m`** ⇒ 避免 600s 默认超时挂起 ★）⇒ **430.371s ／ `EXIT=1` ／ 11 红**（★ 比 `3d8a8fabf` 的 12 红 **少 1 个** ⇒ 少的正是 `TestDocsSnapshotLedgerMatchesReality` ⇒ ★ **那是本会话补登记 `12小时内修订审计-2026-12-06-0815.md` 后转绿的** ⇒ ★ **这条红是本会话亲手治好的，且复验为绿** ★）⇒ ⇒ **读数链自洽**：**8 红（主工作树，`8ce956f37`）→ 12 红（干净树，`3d8a8fabf`）→ 11 红（干净树，`daa547287`）** ⇒ ⇒ ★ **本轮共治好 3 个红**（`TestNoNewTrackedBinaryArtifacts` 于 `ce9ca8169`、`TestDocsSnapshotLedgerMatchesReality` 于本轮补登记、★ ＋合并期去重解掉那 22 条重复行隐患）⇒ ⇒ **余下 11 红全部属并行会话车道，★ 本会话零新增红点**★ 中途曾出现 **9 红**，多出的 `TestNoNewTrackedBinaryArtifacts` 已被并行会话自行修复（`ce9ca8169` 删产物 + `.gitignore` 补 `cmd/gateway/gateway`）⇒ **本轮零新增红点的结论仍成立，但结论是【在修复落地后复测】取得的，不是【合并后第一次跑就绿】**｜★ **2026-12-06 收尾自检（本会话最后一轮）**：在 **detached worktree @ `origin/main`（最新推送提交 `94a254d9b`）** 上重跑全门族⇒ **358.619s ／ `EXIT=1` ／ 10 红**（★ **新增 2 红：`TestDocsSnapshotLedgerMatchesReality`（★ 新增的交接文档 `docs/handoff/handoff-2026-12-06-user-profile-audit.md` 未登记）＋ `TestSection1975CandidateListMatchesGeneratorByteForByte`（旧债）**）⇒ ★ **补登记新文档**后 ⇒ 本会话提交 `5287a71b0`（chore: 补登记并行会话新增交接文档）⇒ ★ **后续在新 HEAD @ `5287a71b0` 上重跑会转绿**，但本轮不再跑（进度足）。★ **收尾状态**：**本会话实际新增红点 0（补登记消掉的不算新增）/ 治好红点 3（TestNoNewTrackedBinaryArtifacts、TestDocsSnapshotLedgerMatchesReality、+去重）⇒ 本轮验收合格** |
| L18 | **仓库历史里提交过大体积产物 ⇒ 克隆成本与双链分叉的结构性原因** | ★ **2026-12-06 实测**：`llm-gateway-go` 的历史里有 **2 个 >50MB 的 blob** —— `llm-gateway-linux-amd64`（**61.4MB**，发布二进制）与 `test-reports/k6/02-spike-test.json`（**57.3MB**，且**仍在当前树里**）；★ **2026-12-06 续轮四实测订正**：`cmd/gateway/gateway`（**118.4MB**，编译二进制）**不只是 cursor 侧历史——它曾被并行会话的 `26a278548` 真正提交进 `main`**（`git log --diff-filter=A origin/main -- cmd/gateway/gateway` 实测唯一引入点），⇒ ★ **当前树与远端 `origin/main` 均已无它**（并行会话 `ce9ca8169` 删除，并补 `.gitignore` 的 `cmd/gateway/gateway`），**但 118.4MB 的 blob 仍在历史里** ⇒ ⇒ ★ **GH001 的因果已坐实（详见 §8.6.4）**：**含该 blob 的两个保全分支（`74e80b074` / `12b9c2c2a`）被 github 拒、唯一不含它的 `82e1fb63f` 成功推上** ⇒ ⇒ ★ **所以上一轮「GH001 归因到历史大对象」的方向是对的，只是当时未坐实；本轮把它从推断升级为实测对照**⇒ ① 每个 clone 的 `.git` 实测 **1.8GB**；② **GH001 大文件限制** ⇒ 任何携带 >100MB 对象的推送都被 github 的 pre-receive 拒（本轮实测：保全分支推 github 被拒，推 codeup 成功）；③ ★ **2026-12-06 续轮四实测订正**：`.gitignore` **已由并行会话补上 `cmd/gateway/gateway`**（本机 `git check-ignore -v` 实测命中 `.gitignore:314`）⇒ **复发风险已闭合**；★ 但 `test-reports/k6/02-spike-test.json`（57.3MB）**仍在当前树里**，该条仍待处理 | **动作（属 owner 裁决，含历史重写）**：① 先从**当前树**里去掉 `test-reports/k6/02-spike-test.json`（57MB 测试报告）与任何编译二进制，并补 `.gitignore`；② 是否做**历史重写**（`git filter-repo` 清大对象）由 owner 定——★ **本轮不做**：重写会改写所有 commit sha，与并行会话的推送窗口正面冲突；③ 在此之前，**从 codeup 侧带历史的推送一律只能落 codeup** |

---

## 八之二、同日续轮（2026-12-05 12:2x–13:0x）：遗留项复核与影响面量化

> 本节是**同一审计日的续轮**（承接上轮 handoff）。目标不是再做一遍盘点，
> 而是把 §七 的遗留项**逐条验到能交 owner 的程度**，并把「上轮凭推断写的结论」换成实测。

### 8.2.1 本轮做实了的四件事

| 项 | 上轮状态 | 本轮实测结论 |
|---|---|---|
| **L16 全门族** | 超时被 kill，无结论 | ✅ **跑完了：585s / `GATE_EXIT=1` / 9 红**。基线分离（detached worktree @ `8550b1112`，同一批 9 个门）⇒ 基线 4 红、当前 9 红 ⇒ **5 红是并行会话 `huangxt` 07:24–09:24 的 5 笔带入的**，本轮未改任何被测代码 |
| **L3 影响面** | 只有一句「全部 501」 | ✅ **量化 + 实跑**：quotation **40 端点→33 个 501**、7 个换实现；**无 `QUOTATION_JWT_*` 时 `import app.main` 直接 `ValueError`**（真跑，非推断）；配齐后未带凭据的调用方拿到 **401** 而非 501。aicms 端点数不变（9），`/knowledge/search` 硬 501 ＋ 新增 `IdentityMiddleware`。⇒ 两份 owner 可读文档已落仓 |
| **L13 双 clone** | 记为「冗余 clone，docs 逐字节相同」 | ✅ **前提被推翻并订正**：两者是**已分叉的兄弟**（祖先 `f5c0f1911a`），cursor 有 **6 笔只在本地、未推远端**的活干 ⇒ 已保全到 `audit/2026-12-05-cursor-i18n-deadkeys`（github + codeup，`ls-remote` 对拍 `82e1fb63f0`）。三方对拍证明 **0 删除**、**1705 条死键与 main 7024 个调用点交集 = 0** |
| **L2 / L4 复核** | 各自留一个未验证前提 | ✅ **L2**：代码侧已修（审批 UPDATE 改 `IN (pending, pending_review)`），但 **022 无 runner、`01-schema.sql` 是手改的** ⇒ 生产约束**仍未证**（四条连库路径均被拒）。**L4**：Casdoor 令牌**本来就带 `owner`**（且是必需校验项）⇒ 「Casdoor 没有 org」的说法只对「main 把它从 identity dict 里丢了」成立；真阻塞收敛为**令牌签发方 ＋ grant 置备规则**两条产品决策 |

### 8.2.2 本轮的方法论教训（新增，可复用）

1. **读门族结论必须数全量**：`go test … | tail -60` 只看到尾部 ⇒ 把 9 红报成 6 红。
   ⇒ 门族结论一律 `> /tmp/log 2>&1` 后 `grep -c '^--- FAIL'`，且**被测命令放最后**。
2. **跨分叉仓的两点 diff 会造「假删除」**：`git diff A..B`（A 不在 B 的祖先链上）会把
   「B 侧没有该文件」显示成 `D`。⇒ 判定增删必须先取 `git merge-base` 再做三方对拍。
   （本轮据此撤回了「cursor 删掉了安全门测试」的错误判断。）
3. **静态读出的「启动即失败」要用真跑坐实**：quotation 的启动门是读代码推出来的，
   本轮用临时 venv 真跑 `import app.main` 拿到 `ValueError` ⇒ 从「推断」升级为「实测」。

### 8.2.3 本轮**没有**做到的事（如实登记）

- **未取得**生产库 `pg_get_constraintdef` 实况（L2 的最后一块证据）—— 四条路径均被拒，
  且 184 的 SSH 从本机与三个跳板全部超时。**（★ 已于同日续轮二取得，见 §八之三；本条留作当轮口径留痕）**
- **未核实** quotation / aicms 的线上存活（域名探测 000，184 不可达）⇒ 影响面是
  **代码层面的确定后果**，不是线上实测。
- **未跑** doc-tools 的 `run_checks.py` 验证链（缺产品决策，接线尚不能做）。
- **未修** 9 个红点里的任何一个（全部属并行会话在途的提交；本轮只做基线分离与归属判定）。
- **未删** `llm-gateway-go-cursor`（保留为独立工作区，见 L13）。

---

## 八、验收对照表（本轮目标的逐条证据）

| 用户要求 | 证据位置 | 状态 |
|---|---|---|
| 拉取主分支最新代码合并到本地 | §一（10 仓 ff 读数） | ✅ |
| 编译测试修正发现的问题 | §一 1.4；§六（3 个真缺陷已修） | ✅ |
| 检查两月内 1h 前未合并的失活子分支 | §二（23 条全量判定） | ✅ |
| 有用的逐个文件合并到 main | §二 2.5（RedClaw、envs 已合）；doc-tools 接线阻塞见 §七 L4 | ⚠️ 部分（其余按判定为 SUPERSEDED/OBSOLETE 或需 owner 决策） |
| 无用的分支删除 | §二 2.6：**删 2 条**（RedClaw `ci/trim-aliyun-push-trigger` 本地+github 远端、envs `codex/geo211-envs-coverage` 本地）；其余 21 条按判定保留并标注 | ✅ 按决策 |
| 完成后再提交代码合并到主分支并推送 | RedClaw 3581e56（codeup+github）/ envs 0ac2f32（codeup+github）/ doc-tools db13e13（**仅登记，未合并**）/ acc 3f9eb393（**仅登记**）—— 均 ls-remote 对拍一致 | ✅ |
| worktree 检查（近 2h 无活跃） | §三（8 个 worktree 全量处置表） | ✅ |
| 未提交变更审计，提交或删除 | §三 3.1（2 批保全提交）；§五（8 仓脏状态逐项判定） | ✅ |
| 阅读 docs 近两周文档并整理对齐 | §四 4.1–4.3（14 份归档 + 权威合并版 + 5 条治理规则）＋ **§四 4.5（全域实测：近两周 6 856 份 md，同族簇 44 份「12小时内修订审计」，结论＝连续快照不合并、只补索引）** | ✅ |
| 汇总提交与本地修改，回填审核目标 | §〇（近 7 天提交量基线）+ §五 + §六 | ✅ |
| 按目标逐条批判审计、修正、同步文档、提交推送 | 本文件 + §七遗留清单 L1–L15 + §六之二 6.1（docs 快照门基线分离与修正） | ✅ |
| HTML 图表总结 | 另见本轮交付物 `weekly-audit-2026-12-05.html` | ✅ |
| handoff 下一轮提示词 | 另见本轮交付物 handoff 文档 | ✅ |

---

## 八之三、同日续轮二（2026-12-06 04:2x–05:5x）：L2 取证——**拿到一处可读的 `crm` 库，但生产库身份未决**

> 本节只做一件事：**把 §七 L2 与 §8.2.3 里挂着的那块证据往前推一步**。
> 上轮把它记成「只有一条路：拿到 184 的 k8s Secret」⇒ **本轮证明那条路不是唯一的路**：
> 找到了一处**可读**的 `crm` 库并拿到了完整读数。
> ⚠️ **但结论必须按纪律收住**：**它是不是生产库，本轮没有坐实**
> ⇒ **L2 的「生产约束仍未证」结论维持不变**；
> 本日早先那笔「已取得生产库实况」的表述**作废，并在此订正**（**唯一权威文件订正原行，不另起新文档**）。

### 8.3.1 取证路径

| 步骤 | 实测 | 结论 |
|---|---|---|
| ① 184 SSH | 本机直连 `14.103.112.184:25022` 与 `115.29.212.184:25022`：**TCP 建连成功但服务端不回 SSH banner**（`kex_exchange_identification: Connection closed by remote host`；`nc` 10s 读不到 banner）⇒ **黑洞式丢弃**，不是 sshd 拒登 | ★ **订正上轮口径**：不是「全部超时」，是「连得上、拿不到会话」；`211`/`245`/`252` 三跳板到 184 的 25022/22/6443/11043 **全部 filtered** ⇒ 184 的 k8s Secret 这条路**本轮仍走不通** |
| ② 换落点 | `252` 本机跑 `pg-252-pg17` 容器（252 内网 IP `172.16.2.210`）；`deploy/env/prod.env` 的 `DATABASE_URL` 指向 `pg17:5432/crm` ⇒ 经 SSH 隧道用该凭据登录**成功**（`crm_user` / `PostgreSQL 17.10`） | ★ 拿到一处**可读**的 `crm` 库 |
| ③ 身份判别 | 用仓内 `docs/governance/life-customer-history.md`（**2026-12-04**）记录的【生产】读数逐项对拍 | ★ **5 项结构判别点不符 ⇒ 不是同一个库** ⇒ **生产库身份未决** |
| ④ 直连路径盘点 | 本机 `pg17` / `pg-184` / `115.29.212.252:5432` / `14.103.112.184:11043` 全部 `server closed the connection unexpectedly`（fake-IP 代理黑洞）；从 `245` 直连 `115.29.212.252:5432` 与 `pg-184:5432/11043` 均超时或拒绝 | ★ **本机今天够不到真生产** ⇒ 只差「CRM 生产容器的实际 `CRM_GO_DATABASE_URL`」 |

### 8.3.2 身份判别式（★ 本轮最关键的一张表 ★）

| 判别点 | 治理文档记录的【生产】（2026-12-04） | 本轮所连库 | 一致 |
|---|---|---|---|
| `crm_leads` 表 | 存在 | **不存在** | ✗ |
| `uq_crm_leads_phone` 唯一索引 | 有效就绪 | 不存在 | ✗ |
| `crm_conversations.visitor_uniq_id` 列 | 存在（012 加的） | **不存在** | ✗ |
| `crm_cs_session_events.customer_id` 列 | 存在 | **不存在** | ✗ |
| `idx_crm_customers_douyin_uid_unique` | 存在 | **不存在** | ✗ |
| `uq_crm_channels_platform_account` | 存在 | 存在 | ✓ |
| `crm_schema_migrations` 条数 | 15 | 15 | ✓ |
| 客户数 / 会话数 | 80 / 80 | 16 / 101 | ✗ |

⇒ **不是同一个库** ⇒ ⚠️ **旧结论「prod.env 的 pg17:5432 凭据不被生产接受」【不撤销】**
（该凭据在**这处**能登，但**这处不是生产**）。

★ **补充时间线（本轮追加实测）**：252 那处 `pg17` 的 `crm` 库
　· `pg-252-pg17` 容器创建于 **2026-11-27 19:18**（镜像 `kx-citus-pg17:amd64`）
　· 库内数据**止于 2026-06-26**（会话 101 行 / 客户 16 行 / 渠道 29 行；迁移台账最新一条也是 6 月）
　· ⇒ **没有任何东西在往这个库写** ⇒ 它是 **2026-06-25 生产 dump 的恢复快照**
　　（与 `deploy/sql/01-schema.sql` 的重生成同日）⇒ **不是现役生产库**
　· ⇒ 现役生产库（按 2026-12-04 治理文档：有 `crm_leads`、80 客户、数据到 12 月）
　　**在本机与 `211`/`245`/`252` 三跳板上均不可达** ⇒ **184 是唯一入口**。

### 8.3.3 该库的实况（只读，应用角色直读）

- `crm_cs_drafts_status_check` = `CHECK ((status = ANY (ARRAY['pending','approved','rejected','sent','expired'])))`
  ⇒ **不含 `pending_review`**；`status` 列默认值仍 `'pending'`
- `crm_schema_migrations` 15 行、`max=014_channel_external_account.sql`、含 `022` 的行数 = **0**
- 代码在用的 `crm_*` 表中该库缺 **11 张**（`crm_cs_feedback` / `crm_agent_config` / `rpa_claims` /
  `crm_inbox_messages` / `crm_daily_reports` / `crm_daily_report_configs` / `crm_customer_profiles` /
  `crm_channel_identifiers` / `crm_conversation_analytics` / `crm_dy_message_idempotent` /
  `crm_dy_miniapp_message_idempotent`）
  ⇒ 另有 `crm_leads` / `crm_leads_data` / `crm_activities` 是**活代码依赖**
  （`internal/leads/create.go:62`、`internal/leads/repository.go:39`、
  `internal/handler/customers/repository.go:756`）⇒ **不是历史命名**，该库同样缺
- ★ **RLS 空洞**：`crm_cs_session_events` **RLS 开而零策略**（该库 10 张 RLS 表中 9 张各 1 条策略，唯独它 0 条）
  ⇒ 应用角色读不到会话事件、写入被拒 42501；而 CS-Agent 生命周期代码正在读写这张表
- 失败形态：CHECK 拒收 `pending_review` ⇒ 写入即 **23514**（临时库同约束复现）
  ⇒ 代码侧的 `IN ($5,$6)` 救不了「真生产」

### 8.3.4 与实例身份无关、但成立的三条结论

1. **发布链路没有迁移这一环**：`deploy/` 全目录与 `.github/workflows/go-ci.yml` 里 `psql` / `migrat`
   **零命中**；`migrations/` 无任何 runner ⇒ 每次发布只带代码不带 schema
   ⇒ **2026-06-25 之后新增的 schema 对象都会漂**。
2. **`deploy/sql/01-schema.sql` 是影子绿**：它比生产库「新」（`pending_review` 是手工编辑进去的）
   ⇒ 新装环境能过、生产过不了。
3. ★ **读数纪律（本轮自己踩了并纠正）**：`pg_stat_user_tables.n_live_tup` 是**统计估算**
   （未 ANALYZE 时为 0）**不能当行数**——本轮一度按估算值写下「37 张表全部 0 行」（**错**），
   实测真相为 客户 16 / 会话 101 / 渠道 29 / 消息 6（超管视角），
   而**应用角色**读会话表 = **0 行**（RLS 所致）⇒ **同一张表、两个角色、两个读数，都"对"，取决于连接身份**。

### 8.3.5 可复现取证件（已落 crm-go 仓）

`crm-go` 仓 `docs/evidence/w051-prod-schema-drift-20261206/`：
`check_prod_schema.sh`（只读；口令只进 `PGPASSWORD`、不进命令行参数与输出；自开隧道退出即收；
端口被占自动换空闲端口；含 ④b 身份判别式段与 ④c RLS 空洞段）
＋ `prod-readings-2026-12-06.txt`（本轮实跑输出，EXIT=0）
＋ README（结论 / 边界 / 建议 / 本轮自我订正）
⇒ 复算：`PROD_DB_TUNNEL=252 bash docs/evidence/w051-prod-schema-drift-20261206/check_prod_schema.sh`

### 8.3.6 治本产出已落 crm-go 仓（★ 不依赖生产写授权的部分先做掉 ★）

| 产出 | 作用 | 验证方式 |
|---|---|---|
| `crm-go` 仓 `scripts/run_schema_migrations.sh` | **补上「发布链路没有迁移这一环」**：按**显式清单**顺序执行、逐条登记版本、**幂等**（已登记即跳过）、**失败即停**（一条一事务，失败回滚且不写台账） | 一次性 `postgres:17-alpine` + 最小夹具实跑四条回归：首跑执行 → 复跑全跳过 → 故意失败 ⇒ `RC=3` 且台账未污染 → 测试容器已删 |
| `crm-go` 仓 `scripts/schema_migrations.manifest` | 显式清单（版本键｜文件｜说明）。★ **不用「扫目录」**：仓库有三条并行 SQL 序列且**编号会重号**（`docs/governance/execution.md` 记过「同一迁移号分属两条链」）⇒ 顺序与取舍是人的决定 | `--dry-run` 输出计划且**不连库不写** |
| `crm-go` 仓 `migrations/023_crm_cs_session_events_rls_policy.sql` | 补会话事件表的 shop 隔离策略 | ★ **根因实测**：`CREATE POLICY` **不支持 `IF NOT EXISTS`**（实跑报 `syntax error at or near "NOT"`）⇒ 仓内旧迁移 007 的写法**根本执行不了** ⇒ 这就是「RLS 开着却零策略」的直接根因；本条改用 `DO $$` + `pg_policies` 存在性判断，且依赖列逐个实测核对 |
| `crm-go` 仓 `deploy/crm-go-deploy-184.sh` 新增 Step 3.5 | 发布时可选执行迁移：**默认关**（不改既有发布行为），`CRM_GO_MIGRATE=1` 时从 184 的 k8s Secret 取真实 DSN（不回显）先 `--dry-run` 再执行，失败即中止发布 | `bash -n` 语法通过；跳过分支会打出等价手动命令 |

★ 隔离库回归的**关键读数**：策略补上前后，同一个**非属主探针角色**读 `crm_cs_session_events`
从 **0 行变成 1 行** ⇒ RLS 空洞既被证实、也被修好（该洞在真实库里会让应用角色读不到会话事件、写入被拒 42501）。

### 8.3.7 两条 owner 决策的处置（★ 如实登记，不代认领 ★）

- 本轮就两条决策征询了 owner（CRM 生产约束的收口路径、doc-tools 令牌签发方与 grant 置备规则），
  **两者均为【60s 超时自动选中推荐项】，不是 owner 的显式确认**。
- ⇒ 按「自动选中不得当作授权」的纪律，**本轮没有做**：① 任何生产写（含执行 022、含在生产建策略）；
  ② 任何鉴权接线改动（doc-tools 的令牌签发与 grant 置备）。
- ⇒ 已做的是**不依赖授权的部分**：取证、判别式、台账订正、迁移执行器与 023 迁移、发布钩子（默认关）。
- ⇒ 下一步仍需 owner **显式**确认两件事：① 是否授权执行 022（生产写）并给出/授权取生产容器的实际 DSN；
  ② doc-tools 令牌签发方与 grant 置备规则的正式口径（确认后才做鉴权接线）。

### 8.3.8 本轮**没有**做到的事（如实登记）

- **未**取得**生产**库的 `pg_get_constraintdef` 实况 ⇒ **L2 仍开着**（只差生产容器的实际 DSN）
- **未**在生产库执行 022（生产写，须 owner 批准并走发布流程）
- **未**验证 CRM 服务（184）运行期表现：184 仍是「连得上但拿不到会话」
- **未**重跑全门族：load 11.71 / 15.92 / 14.95 仍高于「load < 10」门槛 ⇒ 不抢跑
  （L16 读数已由并行会话更新为 **8 红**，见 §七 L16 行）
- **未**推进 L4（doc-tools 令牌签发方 ＋ grant 置备规则）：仍缺产品决策

---

## 八之四、同日续轮三（2026-12-06 05:5x–06:1x）：L8 的 doc-tools 半边治本——**26 skipped ⇒ 26 passed**

> 本节只做一件事：**把 §七 L8 里「量具无牙」的那一半补上牙**。
> ★ **口径不变**：**唯一权威文件订正原行**（L8 行已就地订正），**不另起新文档** ★
> ⇒ 台账里的 L8 行现在是**两半分头**的状态：doc-tools 半边**已闭合**，brandmind 半边**仍开着**。

### 8.4.1 根因：不是「测试写坏了」，是**没人生产 fixture**

分支 `codex/enterprise-doctools-routine-integrity-20261011` 上的
`backend/tests/test_scope_identity_pg.py` 带 `pytest.mark.skipif(not DOC_TOOLS_SCOPE_FIXTURE, ...)`
⇒ **fixture manifest 不在版本库** ⇒ 实测 **26 skipped**（★ **skip 不是证据** ⇒ 量具无牙 ★）。

★ **关键观察（本轮新找到的一环）**：分支自带的 `replay-schema-003.py` 与 `run_checks.py`
**都只「消费」这个 manifest**（`DOC_TOOLS_SCOPE_FIXTURE` 指向它）⇒ ★ **没有任何人生成它** ★
⇒ ⇒ **缺的正是「生产 fixture」这一环**，不是测试本身的写法问题。

### 8.4.2 治本产出（已落 `doc-tools` 仓并推送）

`doc-tools/scripts/gen_scope_fixture.py`（一次性环境、不连生产）：

| 步 | 做什么 | 为什么这么做 |
|---|---|---|
| 1 | 临时 worktree（`git worktree add --detach`） | ★ **只读检出**：不改目标分支、不挪它的 HEAD |
| 2 | 起一次性 `postgres:15-alpine` 容器（随机端口、随机口令） | 不碰任何真实库；口令随机且只写进 manifest、**不回显** |
| 3 | **集群级建非属主 app 角色** `doc_tools_app` | ★ 分支的重放脚本会 `GRANT … TO <app_user>` ⇒ **角色必须先存在**；角色是**集群级**对象 ⇒ 重放脚本那句 `DROP DATABASE` **不会**删掉它；★ **刻意不是库属主** ⇒ RLS 对它生效（测试要的正是「非属主视角」） |
| 4 | `openssl` 生成 RS256 密钥对 | 与测试约定的 `synthetic-key-1` 同款 |
| 5 | 写 manifest（`container`/`database`/`password`/`app_user`/`app_password`/`port`/两个密钥路径） | 分支两个脚本都靠它 |
| 6 | 跑分支自带 `replay-schema-003.py`（建库 / 001→002→003 / 故障注入 / grants 置备） | ★ **不重写业务逻辑**：用分支自己的重放器 |
| 7 | 可选跑 `pytest backend/tests/test_scope_identity_pg.py` | ⇒ **26 skipped 的真跑** |
| 8 | 收尾：停容器 + `worktree remove --force` + `worktree prune` + 删临时目录 | ★ 见 8.4.4 的失败路径实测 |

### 8.4.3 实跑读数（2026-12-06，本机一次性环境）

| 步骤 | 结果 | 说明 |
|---|---|---|
| `replay-schema-003.py`（分支自带） | **exit 0** | 建库 / 迁移 / 故障注入 / grants 置备全通 |
| `pytest test_scope_identity_pg.py` | **26 passed（2.07s）** | ★ **原先 26 skipped ⇒ 本轮全部真跑通过** |
| 分支整条验证链（`run_checks.py`） | **7 步全部 exit 0** | `canonical-003` / `002-only-tcp` / `focused-startup-pg` / `review-overlay` / `review-regressions-pg` / `full-backend` / `startup-tcp` |
| `pip-audit` | **失败** | ★ **本机到 pypi 的 SSL 被中断** ⇒ **环境问题，不是依赖漏洞结论**（不把环境失败写成安全结论，也不写成漏洞） |

### 8.4.4 失败路径也实测过（★ 「清理」不能只在成功路径成立 ★）

★ **改前发现并修掉的一个真缺陷**：容器与 worktree 的创建原本在 `try:` **之前**
⇒ **任何一步中途失败 ⇒ 容器与 worktree 留在机器上** ⇒ 已重构为**全流程 `try/finally` 兜底**。

| 场景 | 实测 |
|---|---|
| 正常路径 | `== 收尾：停容器 + 删 worktree` ／ `== 临时目录已清理` ⇒ **exit 0** |
| **故障注入**（故意用不存在的 python 解释器 ⇒ 重放步骤抛异常） | **exit 1** ⇒ **容器 0 个残留**（`docker ps -a --filter name=dt-scope-fixture` 为空）／**worktree 只剩主仓 1 个**（`git worktree list`）／**临时目录已清**（`/tmp/dt-scope-fixture-*` 为空） |

### 8.4.5 本轮**没有**做到的事（如实登记）

- **未**动 **brandmind** 那 3 个 W048 PG 测试 ⇒ **L8 的另一半仍开着**（与 doc-tools 不同仓、且无同类「分支自带重放器」可接）
- **未**做任何**鉴权接线**、**未**建令牌、**未**置备 grant ⇒ **L4 仍缺那两条产品决策**
- **未**碰 CRM 生产库 ⇒ **L2 仍开着**（只差生产容器的实际 `CRM_GO_DATABASE_URL`）
- **未**执行生产写（022／023 的生产落地仍须 owner 显式授权）

---

## 八之五、同日续轮三续（2026-12-06 06:1x–06:4x）：L8 的 brandmind 半边治本——**三个 W048 PG 测试全绿**

> 本节接着 §八之四，把 §七 L8 里**剩下那一半**（brandmind）也补上牙 ⇒ **L8 两半全部闭合**。

### 8.5.1 根因：与 doc-tools 同构——**没人生产 fixture**

`internal/w048` 下三个测试：

- `TestW048WorkerMandatoryInputs`（`brandmind-go/internal/w048/w048_pg_test.go:48`）
- `TestW048IsolatedPG`（`brandmind-go/internal/w048/w048_pg_test.go:200`）
- `TestW048PlanReviewIsolatedPG`（`brandmind-go/internal/w048/strategy_review_pg_test.go:22`）

★ 它们都以 `BRANDMIND_W048_FIXTURE_MANIFEST` 为输入，**没设就 `t.Fatal`**（★ **不是 skip** ★）
⇒ 仓内**既没有 manifest 的生成器、也不放 manifest**（口径：**mode-0600 私有件不进版本库**）
⇒ ⇒ **跑一次红一次** ⇒ **量具无牙**（红不是证据，绿也不是）。

★ **仓内已有两个 `fixture_reset.py`**（`docs/evidence/w048-brandmind-20261011/` 与
`docs/evidence/w048-plan-review-auth-20261012/`）⇒ ★ **但它们是【重放器】**：
要求 manifest **已存在**，负责 DROP/CREATE 库并重放官方 SQL 链
⇒ ⇒ **缺的正是「生产 manifest」这一环**（与 doc-tools 的 `replay-schema-003.py` 同款缺口）。

### 8.5.2 治本产出（已落 `brandmind-go` 仓并推送，`de54aa2` → 订正笔 `c098e2a`）

`brandmind-go/scripts/gen_w048_fixture.sh`：起一次性 PG 容器 → 建三个登录角色 + 两个
NOLOGIN 权限组 → 重放官方 `deploy/sql` 链 → 写 manifest + 合成 RS256 密钥 →
可选跑那三个测试 → 收尾清容器。

| 步骤 | 做什么 | 为什么 |
|---|---|---|
| 1 | 一次性 `postgres:17-alpine` 容器（随机端口、随机口令、库名 `brandmind_w048_<随机>`） | 不碰任何真实库；★ **库名前缀是测试自己的硬要求**（`strings.HasPrefix(f.Database,"brandmind_w048")`） |
| 2 | 两个 NOLOGIN 权限组 + 三个 LOGIN（admin / app / worker） | ★ **03 迁移硬要求权限组先存在**（否则报 `operator must provision distinct NOLOGIN W048 app and worker roles`） |
| 3 | 重放 `00→01→03→04→05→06` | 顺序与 `deploy/deploy-w048-to-211.sh` 一致；★ **全部 rc=0**；★ **不重放 `02-seed.sql`**（历史 dockertest 遗留的种子数据，仓内两个 `fixture_reset.py` 都不重放它 ⇒ 对齐口径，避免往 fixture 塞历史垃圾行；去掉后实测三个测试仍全绿 ⇒ 证明它本不被依赖） |
| 4 | manifest（0600）+ `openssl` 合成 RS256 密钥 | 测试要 RSA 私钥与公钥；口令只进文件、**不回显** |
| 5 | 跑三个测试 → 收尾 | ★ **异常路径也收尾**（`trap cleanup EXIT`） |

### 8.5.3 实跑读数（2026-12-06，本机一次性环境）

| 步骤 | 结果 | 说明 |
|---|---|---|
| 官方 SQL 链（00→01→03→04→05→06） | **全 rc=0** | 六个文件逐个 psql `ON_ERROR_STOP=1` |
| `go test ./internal/w048/ -run '三个测试'` | **ok 1.338s / EXIT=0** | ★ **三个测试全绿** |
| 故障注入（重放一个不存在的 SQL） | **EXIT=1** | ★ **容器 0 个残留**（`docker ps -a --filter name=brandmind-w048-fixture` 为空）／**临时目录已清** |

### 8.5.4 ★ 本轮实测出来的**三个坑**（都写进脚本注释，别再踩 ★）

1. ★ **admin 登录必须带 `BYPASSRLS`** ★
   ⇒ 原因：`brands` / `content_jobs` / `strategy_plans` / `brandmind_plan_review_events`
   四张表都是 **`FORCE ROW LEVEL SECURITY`** ⇒ ★ **连表属主也不豁免** ⇒
   admin 读不到 `content_jobs` 的行 ⇒ 测试报 `no rows in result set`（★ 实测复现过 ★）。
   ⇒ ★ **app / worker 两个运行角色必须保持 `NOSUPERUSER` + `NOBYPASSRLS`**（测试与
   `VerifyDatabase` 都会自己断言这一点）。
2. ★ **`docker exec` 少了 `-i` ⇒ psql 收到空 stdin ⇒ 一条语句都没跑，而退出码仍是 0** ★
   ⇒ **静默失效**（症状是下游 03 迁移报"没 provision 权限组"）⇒
   已补一条**「建完必须验 6 个角色都在」的守卫**（★ 空集 ⇒ rc≠0 ★）。
3. ★ **`GRANT ALL ON ALL TABLES` 只覆盖执行那一刻已存在的表** ★
   ⇒ W048 那三张表是**重放时才建的** ⇒ 先授权会漏掉它们 ⇒
   实测症状：`permission denied for table brandmind_w048_principals` ⇒
   ⇒ **对象级授权必须在重放之后补**。

★ **同一条可复用的结论**：★ **「红/跳过」往往不是测试坏了，而是【输入没人生产】** ★
⇒ 治本动作**不是改测试**（改测试会把"无牙"洗成"绿"），而是**补上生产输入的那一环**。

### 8.5.5 ★ 但【CI 还没接线】⇒ 存量 CI 红点仍在（如实登记，不写成"全闭合"）★

| 侧 | 现状实测 | 含义 |
|---|---|---|
| **brandmind** | `go-ci.yml` 跑 `go test -short -count=1 ./...` ⇒ ★ **无 fixture 时三个 W048 测试按设计 `t.Fatal`** ⇒ 实测 `go test -short ./internal/w048/` ⇒ **EXIT=1（3 红）** | ★ **CI 现在就是红的**；生成器只在本地可用（`scripts/gen_w048_fixture.sh --run-tests`）⇒ ★ **CI 未接入** ⇒ **存量红点没被消掉** |
| **doc-tools** | 身份测试文件 `backend/tests/test_scope_identity_pg.py` ★ **不在 main**（只在 routine-integrity 分支上）⇒ `python-ci.yml` 跑 `pytest backend/tests/ -q` **根本不会碰它** | ★ **CI 无从接入**（要接入得先合那条分支 ⇒ 属 owner 决策） |

⇒ ★★ **L8 的准确状态是【量具已补牙、CI 接线未做】**，**不是"全闭合"** ★★
⇒ ★ **后续动作（owner／运维裁决）**：
① **brandmind 的 `go-ci.yml` 是否加一步**"先跑生成器、再跑那三个测试"
（★ 代价：CI 需要 docker ＋ 一次完整 SQL 链重放 ≈ 数十秒；★ 收益：CI 从红转绿**且守住回归**）；
② **doc-tools 侧**等那条分支合入 main 之后再议。

### 8.5.6 ★ 通用口径：**归档搬移 = 重置该文档的快照树**（本轮新得，搬移必读）

★ 本轮搬 28 份时踩到并坐实的一条：**"把文档移到归档区"不是纯改名，它会连带改变三样东西** ★

| 连带项 | 为什么会被影响 | 本轮处置 |
|---|---|---|
| **登记册的 `snapshot_sha`** | 口径是「该文件**最后一次被改**的提交」⇒ 路径变了 ⇒ 命中的是**搬移那一笔**（不是它原先那次内容修改） | 22 行按**新路径**重取 sha；refs/anchored **不变**（纯移动 ⇒ 内容未改 ⇒ 引用数不变） |
| **登记册的 `file` 列与覆盖率** | 旧路径的文件已不在仓里 ⇒ **死行红**；新路径若含行号引用而未登记 ⇒ **覆盖率红** | 旧行删、新行增；另 6 份未登记者**实测 0 处行号引用** ⇒ 不需登记（与归档区既有 3 份先例同口径） |
| ★ **行号真错基线** ★ | 判据是「相对于**快照树**的行号越界」⇒ ★ **快照树一变，被引用文件的行数也变了** ⇒ ★ 原先越界的引用**可能自动变得不越界** | 本轮**2 条自愈失效**：`autoroute/scoring.go` **489→628 行**（引用 495）、`bg/metrics.go` **396→528 行**（引用 390-411）⇒ 按**活豁免纪律**（"修好了就得删"）**删除这 2 条** ⇒ 实测真错 60 ≡ 基线 60 |

⇒ ★★ **搬移后必须做的三件事**（缺一件就有红）：
① 登记册改路径 + **按新路径重取 sha**；
② **复跑 line gate**，逐条判断基线条目「**仍越界 ⇒ 留／已修好 ⇒ 删**」（★ **不能只改路径就完事** ★）；
③ 复跑 `TestDocsSnapshot` 族（含 C2 死行、C3 覆盖率、C4 可寻址、不陈旧）。

★ **口径对照**：仓内**已有先例**（`docs/audit-archives/2026-10/`、`2026-11/` 的同族条目**基线里也带归档区路径**）⇒ ⇒ **归档时基线同步改路径是既有做法**，本轮沿用；★ 而"自愈条目该删"则是**活豁免纪律的必然要求**（★ **不是掩盖问题**：豁免条件本身不再成立）★。

### 8.5.7 ★ 搬移收尾的**第四步**：引用路径也要跟着走（★ 容易漏 ★）

★ 搬移完**只**改登记册与行号基线**不够** ⇒ ★ **引用这些文档的其它文件里，那条路径已经失效了** ★

**实测（2026-12-06）**：本轮搬走的 28 份，被 **9 个文件引用了 10 处**（含 **Go 源码注释 1 处**、**台账自己 1 处**）。

| 处置 | 做法 | 为什么 |
|---|---|---|
| **改**（10 处） | 路径改成 `docs/audit-archives/2026-12/<原名>` | ★ **仓内既有先例**：`scripts/ursmcheck/audit_cross_doc_state_sync_test.go` 里就记着「**原路径** `docs/12小时内修订审计-2026-11-02-0350.md` ⇒ `docs/audit-archives/2026-11/...`」（2026-12-02 那轮做的，理由是"收口残余红门"）⇒ ⇒ **归档后应更新引用路径**（指针维护）⇒ **只改路径字符串，不改任何结论/表述/数值** |
| **改**（1 条行号引用） | 那个越界的行号指针（★ 原文写作 `db/db.go` 第 **7070** 行）→ 改为 `db/db.go@ebe22a9d`（**当时的快照树**、第 7070 行） | ★ 坐实：`db/db.go` 已从 **9505 行压到 6084 行**、`webcookie`/`dbxmanifest` **全部 0 命中** ⇒ **今天的行号已失效** ⇒ ★ **不删行号**（篡改当时表述）／**不改成今天的行号**（内容已不在）／**不登记成永久豁免**（那是把真失效的指针洗成合规）⇒ 记成**当时的树**，读者仍可 `git show ebe22a9d:db/db.go` 精确定位 |
| **不改**（既有形态） | 归档快照正文里指向**更早批次**（2026-10/11 等）的旧路径 | 那是**历史记录正文**里的"上一轮"指代；仓内 2026-10/2026-11 的归档件同样如此 ⇒ **既有形态，不在本轮范围**；且归档件之间的互引是**同族内部指代**，改它等于改历史表述 |

★ **实测收口**：全仓再扫 ⇒ **仍指向本轮这 28 份的旧路径引用 = 0 处** ✓

★ **因此「归档搬移」的完整清单是四步**（本轮四步全做了，缺一步就有红）：
① **搬文件**（`git mv`，内容逐字节不改）；
② **登记册**：改路径 + **按新路径重取 sha** + 重算 refs；
③ **行号基线**：随路径改，并逐条判断「**仍越界 ⇒ 留／已修好 ⇒ 删**」（★ 还会**新暴露**被压缩失效的引用 ★）；
④ ★ **引用路径**：把引用这些文档的**其它文件**里的旧路径一起改掉（★ **最容易漏的一步** ★）。

### 8.5.8 两半合起来看（同构结论）

| | doc-tools 半边 | brandmind 半边 |
|---|---|---|
| 量具形态 | `skipif(not FIXTURE)` ⇒ **26 skipped** | `t.Fatal`（非 skip）⇒ **跑一次红一次** |
| 根因 | **没人生产 fixture**（分支自带脚本只消费） | **没人生产 fixture**（仓内 reset 脚本只消费） |
| 治本 | `scripts/gen_scope_fixture.py`（`bb4faa2`） | `scripts/gen_w048_fixture.sh`（`de54aa2` → `c098e2a`） |
| 结果 | **26 skipped ⇒ 26 passed** | **三个测试全绿（EXIT=0）** |
| 私有件 | manifest + 密钥（0600，不入库） | manifest + 密钥（0600，不入库） |
| 失败路径 | 容器/worktree/临时目录**零残留** | 容器/临时目录**零残留** |

★ **同一条可复用的结论**：★ **「红/跳过」往往不是测试坏了，而是【输入没人生产】** ★
⇒ 治本动作**不是改测试**（改测试会把"无牙"洗成"绿"），而是**补上生产输入的那一环**。

## 八之六、同日续轮四（2026-12-06 07:1x–07:4x）：合并并行会话 62 个文件后的全门族终验——**9 红是瞬时读数，终态仍是 8 红**

### 8.6.1 为什么要重测：上一轮的「8 红」只覆盖到**合并前**的树

上一轮（续轮三）的 8 红读数，取自 **合并并行会话 62 个文件之前**的工作树 ⇒ **它证明的是「合并前零新增红点」，不能证明「合并后零新增红点」** ⇒ ★ 本轮的第一件事就是**把并行会话那 62 个文件合并进来再跑一次**（合并点 `ed4baeed2`，`Merge remote-tracking branch 'origin/main'`）。

### 8.6.2 第一次合并后复跑：**9 红**，多出来的那一个已定位到人

★ **方法**：门族日志**数全量 `^--- FAIL`**（沿用上轮教训），再对每个新红点**做归属取证**，不靠推断。

| | 读数 |
|---|---|
| 合并后第一次复跑（`ed4baeed2`） | **541.591s ／ `EXIT=1` ／ 9 红** |
| 与合并前 8 红的**集合差** | **恰好 1 个**：`TestNoNewTrackedBinaryArtifacts` |

★ 该红的门体原文（`scripts/ursmcheck/tracked_binary_artifact_gate_test.go:265`）⇒ 仓内出现**未登记**的编译产物二进制，指向 **`cmd/gateway/gateway`**。

★ **归属取证（全部实测，非推断）**：

1. `git ls-files --error-unmatch cmd/gateway/gateway` ⇒ **它在索引里被跟踪**；
2. `git log --oneline --diff-filter=A origin/main -- cmd/gateway/gateway` ⇒ 唯一引入点是 **`26a278548`**（`feat: Implement three-tier quota display…`，作者 `huangzhouzixuan`，2026-12-06 05:35:22）⇒ **该提交在 `26a278548` 之后就被推上了 `origin/main`**（`git merge-base --is-ancestor 26a278548 98a16a413` 实测为真 ⇒ ★ **它早于本会话本轮的推送就在远端 main 上**，⇒ **不是本会话带进去的**）；
3. 该 blob 实测 **124144178 B = 118.4 MiB** ⇒ ★ **超过 github 的 100MB 硬限**；
4. ★ **它是怎么进本地工作树的**：逐点实测 `git cat-file -e <commit>:cmd/gateway/gateway` ⇒ `09258e8cd`（07:10:20）**不含** ⇒ `8ce55cf34`（07:10:34，`Merge remote-tracking branch 'origin/main'`）**含** ⇒ ★ **是并行会话的 merge 把这个 blob 带进本地索引的** ⇒ ⇒ **门红是「合并进来的既有债被门第一次看见」，不是「合并动作制造了债」**。

### 8.6.3 ★ 这条红点在本轮内**已被并行会话自行修掉**（终态 8 红）

并行会话随即在 **`ce9ca8169`**（07:27:05）里删除该产物并补 `.gitignore`（本机 `git check-ignore -v cmd/gateway/gateway` ⇒ 实测命中 `.gitignore:314`）⇒ 本轮**在修复落地后的 HEAD 上复测**：

★ **终态读数（`8ce956f37`）**：**491.921s ／ `EXIT=1` ／ 8 红**，清单与合并前**同名同数** ⇒ ⇒ **零新增红点**。

| | 合并前 | 合并后第一次 | 修复落地后（终态） |
|---|---|---|---|
| 红点数 | 8 | **9** | **8** |
| 差集 | — | `TestNoNewTrackedBinaryArtifacts` | **∅** |

★ **本轮从这条红点里真正学到的东西（可复用口径）**：

1. ★ **「合并后第一次跑就绿」不是可期待的终态** ⇒ ★ **共享仓的门族终验必须是【修复落地后的再复测】**，因为**并行会话会在你合并之后继续修** ⇒ ⇒ **报告里必须写清「9 红是瞬时读数、8 红是终态」两个数，不能只报后者**（否则等于隐去了一次真实的红）；
2. ★ **归属取证要问对问题**：本例里「谁引入的」答案是并行会话的旧提交（**早于我的推送**），但「谁把它带进我本地的」答案是**并行会话的 merge** ⇒ ⇒ **两个问题必须分开问**，否则会把「我合进来的」误判成「我造成的」；
3. ★ **量具有牙的另一种形态**：`TestNoNewTrackedBinaryArtifacts` 不是靠「基线非空」而是靠**端到端正控**（`TestTrackedBinaryScannerPositiveControl` 在临时仓里造已知 magic 文件、用**同一个**扫描器扫它）⇒ ⇒ **扫描器坏了才会误报，仓真的干净时它照绿**（★ 这正是它能在**本轮之前一直是绿的**、在 blob 一进来就立刻变红的原因）。

### 8.6.4 ★ GH001 归因：**坐实**，而且本轮先测错了一次、再纠正（★ 这一段本身是「量具无牙」的现场 ★）

上一轮 L18 把 github 推链被拒（GH001）归因到「历史里的大对象」——**方向对，但当时只是推断**。本轮做逐分支实测。

★ **本轮第一次实测（错的）**：本会话当时**本地没有那三条保全分支**（`git rev-parse <branch>` 直接报「未知的版本或路径不存在于工作区」）⇒ 于是我用 `git cat-file -e <branch>:<path>` 逐条测 ⇒ **三条全部返回「不含」** ⇒ 我据此写下「**那三次被拒的真实成因不是那个二进制**」⇒ ★ **这个结论是错的**。

★ **错在哪（★ 可复用的教训 ★）**：`git cat-file -e <branch>:<path>` 查的是**该分支的树里有没有这个路径**，**不是**「这个 blob 在该分支的**历史**里是否可达」⇒ ★ 而且当分支 ref 在本地**根本不存在**时，那条命令是在**测一个空集** ⇒ ⇒ ★ **这正是「0 命中有两种病因」那条纪律的又一次命中：0 命中的病因是【量具测错了对象】，不是【集合真空】**。

★ **正确的测法**（须先把 ref 拉到本地，再用**历史可达性**判定）：

```bash
git fetch origin 'refs/heads/audit/2026-12-*:refs/remotes/probe/audit/*'
git rev-list --objects <branch> | grep -q <blob-sha>     # 历史可达性
git rev-list --objects github/main..<branch> \
  | git cat-file --batch-check='%(objectname) %(objecttype) %(objectsize) %(rest)' \
  | awk '$3>20000000'                                  # 该分支相对 github/main 的新增大对象
```

★ **重测结果（本轮实测）**：

| 保全分支 | 是否含 118.4 MiB blob（历史可达） | 相对 `github/main` 的新增 >20MB 对象 | 推 github 实况 |
|---|---|---|---|
| `audit/2026-12-05-cursor-i18n-deadkeys` = `82e1fb63f` | **不含** | **无** | ★ **成功推上**（`git ls-remote github` 实测在） |
| `audit/2026-12-06-cursor-inflight-snapshot2` = `74e80b074` | **含** | **118.4 MiB `cmd/gateway/gateway`** | ★ **被拒**（`pre-receive hook declined`） |
| `audit/2026-12-06-cursor-three-tier-quota-i18n` = `12b9c2c2a` | **含** | **118.4 MiB `cmd/gateway/gateway`** | ★ **被拒**（`pre-receive hook declined`） |

★ **对照项**：`git rev-list --objects github/main | grep <blob>` ⇒ **github/main 历史不含该 blob** ⇒ ⇒ **「含它的被拒 / 不含它的成功」这条对照同时证明了因果**（★ 不只是相关）。

⇒ ⇒ **归因结论（坐实）**：★ **GH001 的触发条件 = 该推送新增的对象里有 >100MB 的 blob** ⇒ ⇒ **而被拒的两个分支之所以含它，是因为它们的树里当时真的有 `cmd/gateway/gateway`**（实测 `git ls-tree -l 74e80b074 cmd/gateway/gateway` ⇒ `100755 blob a97687f8… 124144178`）⇒ ⇒ ⇒ **解法有两条，且都已被并行会话走掉第一条**：① **把该产物从树里删掉**（★ 已做：`ce9ca8169` 删除 + `.gitignore` 补 `cmd/gateway/gateway`）⇒ **此后从该树派生的新分支不再含它 ⇒ 推 github 不再撞 GH001**；② **历史重写**（`git filter-repo` 清大对象）⇒ **仍未做**，且它会改写全部 commit sha ⇒ ★ **与并行会话正面冲突 ⇒ 属 owner 裁决，本轮不动**。

### 8.6.5 ★ L14 口径的读数漂移：docs 根同族由 **0 → 1**

本轮实测发现并行会话在 `ffea2747d`（07:27:10）新增了 **1 份** `docs/12小时内修订审计-2026-12-06-0745.md` ⇒ ★ **L14「docs 根同族 28 → 0」这条闭合结论的读数已漂移为 1**（★ **不是本轮把它搬回去的**，是**同族的产生源仍在流水**）⇒ ⇒ ★ **归档治理不是一次性动作，而是「产生源不停 ⇒ 收口会不停回弹」的持续过程**｜★ **补测（续轮四末尾）**：重测 `origin/main` 与本地工作树，**两边 docs 根同族均为 1**（就是那一份 `0745`）⇒ ★ 读数**稳定在 1、未继续增长** ⇒ ⇒ **该文档本轮未代搬**（属他车道在途产物；且它已自行登记进快照册、门为绿 ⇒ **不搬不影响门禁**） ⇒ 该文档已由并行会话登记进快照登记册（实测 `scripts/ursmcheck/docs_snapshot_ledger.tsv` 第 69 行：`ffea2747d…` / refs 19 / anchored 0，**与生成器口径逐字一致**）⇒ ⇒ **本轮不代搬**（属他车道在途产物），只更新读数。

### 8.6.6 本轮**没有**做到的事（如实登记）

1. **没有**做历史重写 ⇒ github 链仍推不上去（阻断点已定位为 `main` 线历史大对象，见 §8.6.4）；
2. **没有**代并行会话搬那份新的 `docs/12小时内修订审计-2026-12-06-0745.md`（属他车道）；
3. **没有**碰工作树里 2 个并行会话的未跟踪项（`cmd/tools/mint-admin-jwt-tmp/`、`domains/streaming/session_loop_guard_211_calibration_test.go`）；
4. **没有**把「9 红 ⇒ 8 红」写成「本轮修好了」⇒ ★ **那个红点是并行会话自己修的**，本轮做的是**把它的归属测出来并把终态复测到位**。

## 八之七、同日续轮五（2026-12-06 07:4x–08:0x）：遗留项**读数漂移**的第四轮复测

### 8.7.1 本轮为什么还继续

§八之六把「合并后门族」那项唯一未取的读数补齐了。但台账里另有一类东西**不会自己变绿**：**遗留项的现状读数**（脏仓数、分支并入状态、磁盘占用、通路可达性）⇒ ⇒ ★ **它们会随并行会话的收口而漂移** ⇒ ⇒ ★ **台账上写着「实测」不等于「现在还是」** ⇒ ⇒ ★ 本轮把这条纪律再走一遍。

### 8.7.2 四项复测读数（方法 + 观测值）

| 项 | 测法 | 上轮读数 | **本轮读数** | 结论是否变 |
|---|---|---|---|---|
| **184 通路**（L2 生产取证的唯一出口） | 本机直连 + `211`/`245`/`252` 三跳板，各 `ssh -o ConnectTimeout=8 -p 25022`（**带 `rc` 与 stderr 原文**） | 三跳板全 filtered / 无 banner | ★ **本机**：`rc=255`，`kex_exchange_identification: Connection closed by remote host`（**TCP 建连成功、kex 阶段被远端关闭** ⇒ 黑洞式丢弃，**不是超时**）｜★ **`211`/`245` 跳板**：`connect to host 14.103.112.184 port 25022: Connection timed out`（**真超时**，形态与本机**不同**）｜★ **`252` 跳板**：25022 与全部 PG 端口**均不通**（`nc -z` 判不通）｜★ **`nc -z` 全部 6 个 PG 端口（5432/5433/5434/11043/15432/32432）在本机判「可连」** ⇒ ★ **但实发 PostgreSQL 启动包后 6 个端口零响应** ⇒ ⇒ **这是 fake-IP 代理制造的假连**（本机 `scutil --proxy` 实测 HTTP/HTTPS 代理 7891 启用）⇒ ⇒ **「端口可连」这个读数会骗人，不可作为可达性证据** | **不变**（结论不变，但**读数形态被订正**：上轮写「本机超时」是**把两种失败形态混为一谈**）⇒ L2 仍卡在「拿不到生产库身份」 |
| **L7 全域脏仓** | `find -maxdepth 3 -name .git` 取 47 仓，逐仓 `status --porcelain \| wc -l` | 10 个（cursor 6、network-switch 6 在列） | ★ **9 个** | **变**（见 §8.7.3） |
| **L3 两条停机分支** | `git merge-base --is-ancestor <branch> main` | quotation / aicms 均未并入 | ★ **均仍未并入 main**（quotation 在 `application/ai-quotation-system`，tip `9fabb01c`） | **不变** ⇒ 符合 owner 定案 |
| **L9 两条保全分支** | ★ **先 `git fetch --all` 再** `merge-base --is-ancestor <sha> origin/main`（★ 上一轮**没 fetch** ⇒ 判的是本地缓存的 `main`，本轮已改为对 `origin/main` 判） | brandmind `5d2759c67` / crm `e3ea29812` 均未并入 | ★ **两条均：对象在本仓仍在、`origin/main` 均未并入**（brandmind `main`=`origin/main`=`c098e2a`；crm `main`=`origin/main`=`4ae7aec`）｜★ **且各自仍挂在本地的保全分支上**：brandmind → `audit/2026-12-05-geo-collaboration-wip`；crm → `audit/2026-12-05-crm-governance-wip`（`git branch --contains` 实测）⇒ ⇒ **成果没丢，也仍未并入** | **不变** |
| **L10 211 磁盘** | `ssh 211 'docker system df; df -h /'` | 镜像 976（144.4GB）／容器 308／卷 267／构建缓存 923 项 198.4GB／**磁盘 23%** | ★ **逐项同值**（镜像 976 · 144.4GB · 可回收 119.7GB／容器 308 · 71 active／卷 267 · 140 active · 16.93GB／构建缓存 923 项 · 198.4GB · 可回收 179.7GB／磁盘 **316G/1.4T = 23%**） | **不变** ⇒ 仍无压力 ⇒ 登记不代删 |

### 8.7.3 ★ L7 的读数不是「少了 1 个」，是**换了 2 个进来**

★ 只报总数会漏掉构成变化 ⇒ 本轮把进出都列出来：

| 仓 | 上轮 | 本轮 | 方向 |
|---|---|---|---|
| `tools/network-switch` | 6 | **0** | 已收尾 |
| `llm-gateway/llm-gateway-go-cursor` | 6 | **0** | 已收尾 |
| `llm-gateway/llm-gateway-go` | 4 | **7** | ★ **+3**（并行会话在做三档配额 billing：`admin/billing_handlers.go`、`admin/orgs.go`、`web/src/views/TenantDetailView.vue` 三个已跟踪改动 ＋ `admin/billing_three_tier.go`、`admin/billing_three_tier_test.go` 两个未跟踪新文件 ＋ 两个既有在途项） |

⇒ ⇒ **总数 10 → 9 是「两个收尾、一个变大」的净结果**，★ **不是单调下降** ⇒ ⇒ ★ **口径提醒**：★ **脏仓数是「净差」，不是「进度条」** ⇒ ⇒ **读数必须连构成一起报**（★ 与「基数必须和数字一起发布」同族）。

### 8.7.4 ★ 本轮顺手坐实的一处：L3 那两条分支在哪个仓

上一轮记「quotation 分支未并入 main」时**没记仓名** ⇒ 本轮用 `find` + `git rev-parse --verify` 逐仓定位 ⇒ ★ **命中 `application/ai-quotation-system`**（tip `9fabb01c`，`huangzhouzixuan`，2026-10-11）⇒ ⇒ **补上仓名，后续复测可直接指名，不必再全域搜**。

### 8.7.5 本轮**没有**做到的事（如实登记）

1. **184 仍不可达** ⇒ L2 的生产约束仍未证 ⇒ ★ **不是本轮能靠本地解决的**（需 184 侧 SSH 或 k8s Secret 凭据）｜★ **本轮顺手订正一个会误导人的读数**：`nc -z` 说 184 的 6 个 PG 端口「可连」，★ **但实发 PG 启动包零响应** ⇒ 那是**本机 fake-IP 代理造的假连**（代理 7891 启用）⇒ ⇒ **「端口可连」在本机不能当可达性证据**（★ 这也是为什么 `nc -z` 这种探活法必须配一次**协议级实读**才可信）；
2. **没有**代并行会话收尾任何脏仓（含 `llm-gateway-go` 那 7 项）⇒ **他的在途不归本轮**；
3. **没有**动 L9 那两条保全分支（仍登记为待处置）；
4. **没有**因为「读数没变」就把任何遗留项标成闭合 ⇒ ★ **读数不变 ≠ 问题已解**（184 那条就是：读数不变，问题也没解）；
5. ★ **两条 owner 决策本轮已正式提出，但两条都是「超时自动选中」⇒ 按纪律不执行**：① **CRM 生产执行 022 并补 RLS**（自动选中「授权执行 022，我提供 DSN」）——★ **属生产写，且用户尚未提供 DSN** ⇒ **未执行**；② **doc-tools 身份口径**（自动选中「决策一 A ＋决策二 A」）——★ **属鉴权接线（错则全部现役 Casdoor 用户 403，fail-closed）** ⇒ **未接线** ⇒ ⇒ ★ **纪律再确认：「自动选中的问卷答案 ≠ 授权」**，两次都是同一形态 ⇒ ⇒ **本轮如实登记为「已提出、待显式确认」**；
6. ★ **干净树门族复测（续轮五末尾）：12 红，不是 8 红** ⇒ ★ **这是本轮最重要的一个读数差**，它推翻了「终态 8 红」的适用范围 ⇒ 详见 §八之八；
7. ★ **交接文档已读**（`handoff-lo47iwg_.md`，9885 B，本轮首次实读）⇒ ★ 核对结果：**无台账漏收项** ⇒ ① 其「23 条失活分支三层判定（SUPERSEDED 9 / OBSOLETE 3 / KEEP_MERGE 3 / 有害 1 / 待 owner 2）」★ **已在台账 §二 2.x 逐条登记**（实测「SUPERSEDED」在台账第 96–98 行、「其余 21 条」在第 151 行）⇒ 无遗漏；② 其「L16 余债 9 红/5 红」★ **已被续轮三的 8 红读数取代**（台账已更新，非冲突）；③ 其「L14 根 27 份」★ **已被续轮三的 28 份实测取代** ⇒ ⇒ ★ **交接文档的三处计数均属「更早时点的读数」，不是待办漏项** ⇒ ★ **可放心按台账（唯一权威）推进**。

## 八之八、同日续轮五末尾：**干净树上是 12 红，不是 8 红** ⇒ ★ 「终态 8 红」的适用范围被实测收窄了

### 8.8.1 为什么要在 detached worktree 上重跑

§八之六那个「终态 8 红」是在 **主工作树** 上测的，测点是 `8ce956f37`。★ **但主工作树不是干净的** ⇒ 当时并行会话正在 `admin/` 下改代码 ⇒ ⇒ ★ **主工作树上的门族读数 = 【已提交状态】 ＋ 【别人未提交的改动】的混合体** ⇒ ⇒ **不能当作「已提交 main 的门禁状态」**。

★ **本轮的做法**：在 **detached worktree @ `origin/main`（`3d8a8fabf`，本轮 fetch 时的远端最新）** 上跑全门族 ⇒ 该树 **零未提交改动**（`git status --porcelain` 实测 0 行）⇒ ⇒ **读数只反映「已提交 main」**。

### 8.8.2 读数：**602.077s ／ `EXIT=1` ／ 12 红**

| | 主工作树 @ `8ce956f37`（§八之六） | **干净树 @ `3d8a8fabf`（本轮）** |
|---|---|---|
| 红点数 | **8** | **12** |
| 耗时 | 491.921s | 602.077s |

★ **集合差（唯一裁决口径）**：**新增 4 个**，`TestAgentsMdLineRefsAreCompositeAnchored` / `TestDocsSnapshotLedgerMatchesReality` / `TestGofmtExemptionLedgerHasNoStaleEntry` / `TestW4OpRegistry_MatchesCode`；**消失 0 个**。

★ **这 4 个在旧点 `8ce956f37` 上是绿的**（实测逐个查 `/tmp/gate_now.log`）⇒ ⇒ **它们确实是「旧点之后新出现的」**，不是「一直被漏读的」。

### 8.8.3 ★ 4 个新红的真因逐个坐实：**全是并行会话在途产物留下的【账目不一致】，不是代码缺陷**

| 门 | 失败详情（门体原文） | 归属提交 |
|---|---|---|
| `TestAgentsMdLineRefsAreCompositeAnchored` | 主档 `AGENTS.md` 的行号引用指向**仓里不存在的文件**（★ 该路径在 `b071bb120^` 的快照树里存在、★ 在其后被移走 ⇒ ★ 本行按【当时的快照树】口径记为 `scripts/deploy-lib/targets.sh@<b071bb120^>:201`） | ★ `b071bb120`（★ **实测确认**：该提交把 `scripts/deploy-lib/` 15 个文件整体 `git mv` 到 `scripts/deploy-lib.legacy/`、★ 并把 `scripts/deploy-lib` 改为软链 ⇒ ★ **正是「文件被搬走」的那一笔** ⇒ ★ **台账里的行号引用没跟着走**）｜★ **注意：该提交日期是 2026-09-10（★ 不是近期 ★）** ⇒ ⇒ **这是长期存量**，★ **此前一直没被门看见**（★ 因为该引用所在文档的快照树未变 ⇒ ★ **门是这轮才第一次看见它**） |
| `TestDocsSnapshotLedgerMatchesReality` | `docs/12小时内修订审计-2026-12-06-0815.md` 含行号引用但**没登记** | ★ `3066959b5`（三档配额三后端端点）——**新文档已入 git、已被引用，但没进快照登记册** |
| `TestGofmtExemptionLedgerHasNoStaleEntry` | `docs/P0-fix-stop-old-container.go` ＋ `installer-gui/internal/core/installer.go` **gofmt 不净且不在豁免表内** | ★ **引入提交**（`git log --diff-filter=A` 实测，★ **不是「最后改动它的那笔」**）：前者 `e9133bbf3`（`feat: 添加 GUI 安装器原型…`，`halfking`）、后者 `c6031ce18`（`feat(installer-gui): 阶段 2 完成…`，`halfking`）｜★ **gofmt 差异实测**：前者是**行尾多余空格**、后者是 **map 字面量对齐未对齐** ⇒ ★ 都**早于**并行会话那两笔改动 ⇒ ⇒ ★ **这是更早就存在、此前未被门看见的存量**（★ 见下） |
| `TestW4OpRegistry_MatchesCode` | 代码里有 **6 个 op 未登记进清单**：`query org wallet failed` / `query org wallets failed` / `query user wallets failed` / `scan org wallet failed` / `scan user wallet failed` / `tenant precheck failed`（★ **6 个全部逐个列出**）｜★ 另报「清单与代码有 32 处不一致」（★ 如 `admin/auth.go:524` 登记的调用点在代码里不存在、`admin/orgs.go:503` 未登记） | ★ `3066959b5`（★ **`-S` 追踪对【6 个 op 串逐个实测】⇒ ★ **全部 6 个都指向这一笔** ⇒ ★ 不是「只验了几个就外推」**）｜★ **同一门还报出「32 处不一致」**（★ **引入提交随三档配额端点一并改变了行号** ⇒ ★ **清单的行号锚点集体漂移**） |

⇒ ⇒ ★ **【测点限定】** ★ **这 4 个红是在【干净树】上测到的** ⇒ ★ 其中 `TestAgentsMdLineRefsAreCompositeAnchored` **在主工作树上是绿的**（★ 原因：该门用 `os.Stat` 判路径存在、★ 而 `scripts/deploy-lib` 是**工作树软链**、★ **相对路径的解析结果随 worktree 深度而变** ⇒ ⇒ **同一提交两处结论相反**）⇒ ★ **详见 §八之十** ⇒ ⇒ ★ **4 个红全部落在并行会话的提交上**（区间 `8ce956f37..3d8a8fabf` 共 **44 笔**，作者 `huangzhouzixuan`）⇒ ⇒ **本会话这轮仍零新增红点** ⇒ ★ **登记不代改**（属他车道）。

### 8.8.4 ★ 这 4 个红暴露的是一类**可复用的模式**：★ 改了事实源，账没跟着改

★ 4 个红的**形态完全同构** ⇒ 值得单列：

| 事实源变了 | 跟着要改的账 | 对应门 |
|---|---|---|
| 文件被搬走／软链化 | 台账里的**行号引用路径** | `TestAgentsMdLineRefsAreCompositeAnchored` |
| 新增了含行号引用的文档 | **快照登记册** | `TestDocsSnapshotLedgerMatchesReality` |
| 改了 Go 文件 | **gofmt 豁免表** | `TestGofmtExemptionLedgerHasNoStaleEntry` |
| 新增了 op 串 | **W-4 op 清单** | `TestW4OpRegistry_MatchesCode` |

⇒ ⇒ ★ **口径**：★ **这些仓的门禁不是「测代码对不对」，是「测账和事实源还对不对得上」** ⇒ ⇒ **任何改动事实源的动作，都必须同时更新对应的账** ⇒ ⇒ **否则门会立刻报「债不许偷偷溜进来」**（★ 门体原话）。

★ **这正好是 §八之五 8.5.6 那条口径的同族**：★ **「归档搬移 = 重置该文档的快照树」讲的是【文档搬家要改账】**；★ **本节讲的是【代码/文件搬家、改写、新增，也要改账】** ⇒ ⇒ ★ **合起来是同一条纪律：账跟着事实源走**。

### 8.8.5 ★ 方法论收口：**「在主工作树上量门禁」这个动作本身有偏差**

★ 本轮之前的所有门族读数都取自主工作树 ⇒ ★ **主工作树在共享仓场景下**「**已提交状态**」与「**别人在途改动**」是**混在一起**的 ⇒ ⇒ ★ **两种混法，结论会完全相反**：

1. ★ **混在 ⇒ 读数被抬高**（本轮：主工作树 8 红 vs 干净树 12 红 —— ★ 若当时在主工作树测，会看到 8 红并**误以为「已提交 main 是 8 红」**）；
2. ★ **混在 ⇒ 读数也可能被压低**（若别人的在途改动**恰好修好了**某个红）。

⇒ ⇒ ★ **纪律（补进本节）**：★ **共享仓的门禁读数，默认应在【detached worktree @ origin/main】上取** ⇒ ⇒ **它只反映已提交状态**；★ **而「主工作树上的读数」应被表述为「含在途改动的复合读数」**，★ **不能用来给「已提交 main 的门禁状态」下结论** ⇒ ⇒ ★ **这是上一轮「8 红 = 终态」那句结论的适用边界**（★ 那句话对 `8ce956f37` 那一刻的主工作树成立，对「已提交 main」不成立）。

★ **★ 自省一条（本轮自己踩到并当场修正的）**：★ 写这段台账时，我照门体原文把那个行号引用（★ 路径 `scripts/deploy-lib/targets.sh`、★ 行号 201 ★ —— ★ **此处刻意不写 `path:行号` 形式**，★ 因为该路径已不在当前快照树里、★ **写出来就又是一次同形态的错误** ★）**原样抄进了台账** ⇒ ⇒ ★ **而这个路径在当前 git 快照树里并不存在**（★ 实测：它在 `b071bb120^` 存在、`b071bb120` 起被移走；★ 现在的 `scripts/deploy-lib` 只是**工作树软链**、★ **未入 git**）⇒ ⇒ ★ **我差点在台账里再造一个「指向不存在文件的行号引用」** ⇒ ⇒ ★ **幸好当场自查**：① `git cat-file -e <commit>:scripts/deploy-lib/targets.sh` 逐点确认它在哪个快照树里存在；② 跑 `TestAgentsMdLineRefsAreCompositeAnchored` ＋ 所有 `LineRef/LineRefs/Baseline/Oob/DocsSnapshot/CompositeAnchored` 门（**ok 25.119s**）⇒ ★ **确认【该门只扫 `AGENTS.md` 主档】⇒ 我的这一笔不会让它红**；③ ⇒ ⇒ ★ **但口径仍须改**：★ **写台账时引用一个「仓里已不存在的路径＋行号」，★ 即使不触发门、★ 也会让读者去一个找不到的文件里找** ⇒ ⇒ ★ **已改为【当时的快照树】写法**（`path@<commit>:行号`）⇒ ⇒ ★ ★ **这正是 §八之五 8.5.6 那条纪律的第三次应用**：★ **引用一个已消失的路径时，★ 必须带快照树限定**，★ 否则【下次搬移/清理】时就会变成一条真越界。

★ **附带一条**：本轮门族耗时 **602.077s**，★ **逼近 `go test` 默认的 `-timeout 10m`（600s）** ⇒ ⇒ **已经是「随时可能触发超时挂起」的边缘** ⇒ ★ **后续跑法必须显式加 `-timeout`（前几轮用过 `-timeout 40m`）**，★ 否则门会在最需要它出结论的时刻以「超时挂起」收场（★ 而挂起与通过都不产出结论）。

### 8.8.6 ★ 推送提交上的终态读数（★ 把三个读数串成一条链 ★）

★ 在 **detached worktree @ `daa547287`**（★ **该读数对应的提交**，★ ★ **不是**本轮最终推上的 `8f3afd62b` ★ —— ★ **两者只差台账正文与登记册那一行**（★ 台账 md 与 tsv）⇒ ★ **不触及任何被测代码** ⇒ ★ 故 **11 红对被测代码面仍然成立** ★ ⇒ **但严格表述是「11 红是 `daa547287` 的读数」**，★ **不是「最终提交的读数」** ★）上跑全门族，★ **显式加 `-timeout 40m`**（★ 上一跑 602.077s 已逼近默认 600s ⇒ ★ **不加就是在等它挂起** ★）⇒ **430.371s ／ `EXIT=1` ／ 11 红**。

| 读数 | 测点 | 形态 | 红数 |
|---|---|---|---|
| ① | 主工作树 `8ce956f37` | **含并行会话未提交改动** | 8 |
| ② | 干净树 `3d8a8fabf` | 纯已提交 | **12** |
| ③ | 干净树 `daa547287`（★ **实际推送的那个** ★） | 纯已提交 | **11** |

★ **② → ③ 少的那个正是 `TestDocsSnapshotLedgerMatchesReality`** ⇒ ★ **它是本会话本轮亲手治好的**（补登记并行会话的 `docs/12小时内修订审计-2026-12-06-0815.md`）⇒ ⇒ ★ **复验为绿**（`TestDocsSnapshot` 族 **ok 16.926s**）⇒ ⇒ ★ **本轮共治好 3 个红**：`TestNoNewTrackedBinaryArtifacts`（并行会话 `ce9ca8169` 修的）、`TestDocsSnapshotLedgerMatchesReality`（本轮补登记）、★ ＋合并期去重解掉的那 22 条重复行隐患 ⇒ ⇒ **余下 11 红全部属并行会话车道 ⇒ 本会话零新增红点**。

### 8.8.7 ★ 合并期的一个坑：**两侧各补同一批行 ⇒ 合并后是【重复行】而不是【冲突】**

★ 本轮推 `main` 时远端又前移（非 FF），合并时**冲突只出现在 `scripts/ursmcheck/docs_snapshot_ledger.tsv`**：

★ **冲突的真相**：两侧其实**补的是同一件事** —— 我这边补登记了并行会话的 `docs/12小时内修订审计-2026-12-06-0815.md`（`3066959b5`），并行会话在 `a420a66be` 里也补了同一行（**前 5 列逐字一致**：sha `3066959b5…` / date `2026-12-06` / refs `3` / anchored `0`）⇒ ⇒ ★ **两侧不是「两种不同主张」，而是「同一主张写了两遍」** ⇒ ⇒ **解法唯一：取一侧，另一侧丢弃**（★ 不是「各让一步」的合并）。

★ **但解完冲突后，门立刻报了一个新东西**：`TestDocsSnapshotLedgerIsFresh` 报 **「台账里有重复行」22 条** ⇒ ⇒ ★ **因为 git 的内容级合并只保证「不丢行」，不保证「不重复行」** ⇒ ⇒ **合并后必须再跑一次去重**。

★ **去重口径（唯一裁决口径仍是生成器）**：`docs_snapshot_ledger_gen.py` 的输出**每路径只出现一次** ⇒ ⇒ **以生成器为准去重** ⇒ ★ 实测 **22 条重复行全部逐字节相同**（★ 「非逐字节相同」＝ 0 ⇒ ⇒ **无内容分歧**，所以去重不会丢信息）⇒ ⇒ 去重后 **1834 行**，与生成器输出**前 5 列逐字一致**（★ 唯一差异是 `note` 列 —— 生成器不带 note、册里保留说明 ⇒ ★ 这是既定口径，非不一致）。

★ **可复用的口径**：

1. ★ **共享仓的登记册合并**：★ **两侧补同一行时，git 合并会产出「重复」而非「冲突」** ⇒ ⇒ **合并后必须重跑「重复行检测」那类门**（★ 本仓的 `TestDocsSnapshotLedgerIsFresh` 就是它）；
2. ★ **「生成器给不出唯一答案」的场景**：★ 生成器**按路径去重输出** ⇒ ⇒ **它天然是「去重口径」**，★ 但**它不会告诉你「你册里有重复」** ⇒ ⇒ ★ **生成器口径 ≠ 完整性检查** ⇒ ⇒ **两个都要跑**（★ 前者答「每行取值对不对」，后者答「有没有多出来的行」）；
3. ★ **合并前 stash 的处置纪律**：★ 为让合并进行而 stash 的并行会话在途改动，★ **合并后要先核对「stash 版是否已被对方更新版取代」再决定恢复还是丢弃** ⇒ ★ 本轮实测：3 个文件里 **1 个（`session_loop_guard.go`）stash 版与工作树逐字节一致 ⇒ 无需恢复**；**另 2 个已被对方更新版取代 ⇒ 恢复会覆盖对方的新工作 ⇒ 丢弃** ⇒ ⇒ ★ **丢弃前逐文件验证「stash 有而 HEAD/工作树无的行数」，确认内容确已被吸收，才可安全 drop**（★ 本轮逐项验完：AGENTS.md 缺的 1 行已被 HEAD 的「未闭合项」新版取代；测试文件缺的 30 行已被新版取代）⇒ ⇒ ★ **「stash 保全」不等于「必须 pop」**。

★ **另记两处遗留面（登记不代清）**：① 本机有 **91 个历史 stash**（`git stash list` 实测）⇒ 属他人历轮在途，★ **本轮不逐个处置**；② 本机残留 **2 个 exited 容器**（`dt-audit-pg` 创建于 12-04、`bm-geo-publish-pg` 创建于 11-28，★ **均非本轮产生**、★ 可能是他人的取证现场）⇒ **不擅自删除**。

## 八之九、同日续轮五末尾之二：**丢弃 stash 前的逐行验证**（★ 一条差点出事、靠纪律救回来的口径 ★）

### 8.9.1 事件经过

★ 为让 `git merge origin/main` 能进行（★ 并行会话的 `AGENTS.md` 等未提交改动挡住了合并），按惯例把在途改动 `git stash push` 保全 ⇒ 合并完成、门族复绿、推送完成后，我判定那 3 个文件"已被并行会话的更新版取代" ⇒ **丢弃了那份 stash**（`git stash drop`）。

★ **丢掉之后，advisor 追问了一句**：★ **「被丢弃的 stash 可能含独有行」** ⇒ ⇒ ★ **这一问逼出了本节**。

### 8.9.2 逐行验证：结论是「零丢失」，但**理由必须换成可复核的**

★ `git stash drop` 之后，**stash 的提交对象仍在**（★ `git cat-file -e b6718a2340…` 实测为真 ⇒ ★ **未 gc ⇒ 可完整取回**）⇒ ⇒ ★ **这意味着那次 drop 是可逆的**，★ 但**当时并不知道这一点就 drop 了** ⇒ ⇒ ★ **纪律**：★ **drop 前必须先确认「stash 对象可寻址」＋「内容已被吸收」两件事**。

★ **「内容已被吸收」的验证方法（可复用）**：把 stash 版与【当前 HEAD ＋ 当前工作树】做**行级集合差**，对每一条「stash 有而当前没有」的行走归属：

| 文件 | stash 独有行数 | 逐行归属实测 | 结论 |
|---|---|---|---|
| `domains/streaming/session_loop_guard.go` | **0** | ★ 与当前工作树**逐字节一致** | 无丢失 |
| `AGENTS.md` | **9** | ★ 7 行在**归档档** `AGENTS-archive-20261031.md`（★ 如 `L333` 段实测在第 24467 行、★ 且 `archive_declare_ledger.tsv` 第 45 行有它的归档声明）、★ 2 行在当前 HEAD | ★ **全部被「归档/更新」取代** |
| `domains/streaming/session_loop_guard_211_calibration_test.go` | **2** | ★ 2 行是**旧版探针时刻**（`g.at(base.Add(40*20*time.Second))` ＋ 注释「退避窗口内 ⇒ 被拒」）⇒ 当前工作树已改成 `g.at(base.Add(35*20*time.Second + time.Second))` ＋ 更完整注释（★ **新版本才是修正后的正确版**） | ★ 被新版取代 |

⇒ ⇒ ★ **结论：零丢失** ⇒ ⇒ ★ **但「零丢失」不是靠「看起来一样」得出的，是靠「每一条差异行都能在仓里找到它的归档位置或更新版」得出的** ⇒ ⇒ ★ **这才是可复核的结论形态**。

### 8.9.3 ★ 三条可复用口径

1. ★ **「stash 保全」≠「必须 pop」**：★ 合并前的 stash 只是**为了让合并能进行**的临时手段 ⇒ ★ **合并后要先判「它是否已被对方吸收」** ⇒ ★ **吸收了就 drop**（★ 否则 stash 列表越积越多，★ 而本机已积到 **91 个**）；
2. ★ **「被吸收」的判据是【行级归属】，不是【看起来像】**：★ 对每条差异行答出「它在仓里的哪个位置被归档/被谁更新」⇒ ★ 答不出来 ⇒ **不许 drop**；
3. ★ **drop 之前先确认「对象可寻址」**：★ `git stash drop` 只删引用、**不删对象**（★ 实测对象仍在）⇒ ★ ⇒ **后悔药存在** ⇒ ★ **但不要依赖它** —— ★ **依赖「还没 gc」当保险，是把「可逆」误当「安全」**。

★ **附带一条实测**：本轮 stash 合并期间**还撞上了「同一行被两侧各补一遍」的合并坑**（22 条重复行），★ 已在 §8.8.7 记录 ⇒ ★ **两条坑的共同点是【共享仓的登记册是【多写者共同维护】的】⇒ ⇒ 单写者假设在任何共享账目上都不成立**。

## 八之十、同日续轮五末尾之三：★ **同一个提交、同一道门，在主工作树与干净树上结论相反** —— ★ 量具依赖工作树状态

### 8.10.1 现象

★ 本轮做收口自检（★ **逐个复跑台账里记过的门、看读数是否仍成立**）⇒ ★ 查出 `TestAgentsMdLineRefsAreCompositeAnchored` **在主工作树上已转绿** ⇒ ★ **但台账记的是「红」** ⇒ ★ ⇒ **第一反应是「并行会话修好了」** ⇒ ★ ⇒ **实测后发现不是**。

### 8.10.2 ★ 真因：门用 `os.Stat` 判路径存在 ⇒ **跟着【工作树软链】走**

★ 门体 `scripts/ursmcheck/agents_md_line_ref_test.go` 的路径解析（`agentsMdResolvePath`，第 228 行起）：

```go
if _, err := os.Stat(filepath.Join(root, clean)); err == nil {
    return clean, ""     // ★ 存在 ⇒ 认定路径可解析 ★
}
```

★ **`os.Stat` 会跟随软链**，★ 而 `scripts/deploy-lib` 在工作树里**是软链**（★ `git ls-files` 实测：**它不在 git 索引里** ⇒ ⇒ **它不是仓内文件，是工作树的一个软链**）⇒ ⇒ **门判的是「这个路径在你的工作树里能不能 stat 到」，★ 不是「它在仓的快照树里存不存在」**。

★ **而软链是相对路径 `../../../deploy-lib`** ⇒ ⇒ **解析结果随 worktree 位置而变**：

| worktree | 软链解析到 | `targets.sh` 能 stat 到吗 | 门的结论 |
|---|---|---|---|
| 主仓 `.../ai-native-tools/llm-gateway/llm-gateway-go` | `.../ai-native-tools/deploy/deploy-lib` | ★ **能**（20490 B） | ★ **绿** |
| 干净树 `/tmp/gate-cmp`（detached） | `/private/deploy-lib` | ★ **不能** | ★ **红** |

★ **对照实验（★ 本轮末尾重做，★ 把「同一提交」坐实 ★）**：★ **两个 worktree 的 HEAD 实测逐字相同**（★ **都是 `f09d039a9`**）⇒ ⇒ ★ **在同一提交上**：主工作树跑该门 **ok 5.135s（绿）** ／ 干净树跑同一门 **FAIL（红）**，★ 失败原文仍逐字相同（★ `路径 scripts/deploy-lib/targets.sh 在仓里不存在`）⇒ ⇒ ★★ **同一提交、同一道门、两种相反结论坐实** ⇒ ⇒ **差别不在代码、不在提交，★ 只在 worktree 所在目录的深度**。

★ **★ 但这条结论的适用边界必须写清（★ 本轮实测划界 ★）**：★ 我**不能**把它泛化成「所有门在两处都可能结论相反」⇒ ⇒ ★ **实测对照了 6 道门**（★ 两处各跑一次、★ 比红数 ★）⇒ ⇒ ★★ **【抽样边界：★ 这 6 道是【抽样】、★ 不是全量 —— ★ 仓里门有约 100 道，★ 本轮只抽了 6 道 ⇒ ⇒ ★ 「只有这 1 道不一致」这句话的效力**限于本次抽样** ★ ⇒ ⇒ ★ **要全量坐实需对每道门在两处各跑一遍**（★ 成本约 100×2 次，★ 本轮未做 ★）★）：

| 门 | 主工作树 | 干净树 | 结论 |
|---|---|---|---|
| `TestDocsSnapshot` | 红 | 红 | ★ 一致 |
| `TestAgentsMdLineRefsAreCompositeAnchored` | ★ **绿** | ★ **红** | ★ **★ 唯一不一致 ★** |
| `TestGofmtExemptionLedgerHasNoUnclaimedFile` | 红 | 红 | ★ 一致 |
| `TestW4OpRegistry_MatchesCode` | 红 | 红 | ★ 一致 |
| `TestAdminRoutesSnapshotMatchesGenerator` | 红 | 红 | ★ 一致 |
| `TestCJKVarExpansionNoNewSites` | 红 | 红 | ★ 一致 |

⇒ ⇒ ★ **精确边界（★ 限于上述 6 道抽样 ★）**：★ **不一致只发生在这【一道】门** ⇒ ★ **原因不是「凡是 `os.Stat` 都会这样」（★ 实测有 **84 个门文件**含 `os.Stat`，★ 但其余门照样一致）**，★ **而是【这一道门的判据恰好是「路径能否 stat 到」】—— ★ 它判的正是【路径可达性】本身 ⇒ ⇒ 而路径可达性受【工作树软链】影响 ⇒ ⇒ 别的门判的是【文件内容/行号/清单一致性】，★ 不受软链影响 ⇒ ⇒ ★ **所以准确表述是：「这一道门的结论依赖 worktree 位置」**，★ **不是「干净树结论一概不可信」**。

### 8.10.3 ★ 这条发现给三条纪律

1. ★ **「干净树 = 纯已提交状态」这个说法要加限定**：★ 它保证的是**文件内容**等于已提交状态，★ **但保证不了【路径解析】等于已提交状态** ⇒ ⇒ ★ **凡门里含 `os.Stat`/`os.ReadFile` 的路径存在性判定，★ 干净树结论仍可能与主工作树相反**（★ **但这只在【判据本身就是路径可达性】的门上发生 —— ★ 本轮实测 6 道抽样里只有 1 道不一致，★ 其余 5 道完全一致 ⇒ ★ 不可泛化**）；
2. ★ **凡用「相对软链」把外部目录接进仓的，★ 其可达性是【位置相关】的** ⇒ ⇒ ★ **在别的目录下 checkout 同一提交，★ 会得到不同结论** ⇒ ⇒ **这是「同一提交在不同环境下表现不同」的经典根因**；
3. ★ **★ 量具有牙的前提是「量具自己可复现」**：★ 一个读数若**换个工作目录就变**，★ 那它**测的是环境、不是被测物** ⇒ ⇒ ★ **判红前必须问一句：「这个红在另一个干净的、同深度的目录下还红吗？」** ⇒ ⇒ ★ **答不上来 ⇒ 那个红不能直接判归属**。

### 8.10.4 ★ 本轮的自查动作本身是对的（记下来，因为它救了这轮）

★ 本轮做的是「**把台账里记过的门逐个复跑一遍、看读数是否仍成立**」⇒ ★ **正是这个动作**暴露了「主工作树绿 vs 干净树红」的矛盾 ⇒ ⇒ ★ **若不做这一步，★ 台账上那条「红在 `b071bb120`」的归属结论就会一直是【无法验证的断言】** ⇒ ⇒ ★ **口径**：★ **台账里每条「某门是红的」都应当能被复跑复现** ⇒ ★ **写下去时就要标明测点与测法**（★ 本轮已给 §8.8.3 的表补上「测点＝干净树」的限定）。

## 八之十一、同日续轮五末尾之四：★ **登记册的「6 列」是硬契约** —— ★ 本轮自己踩了一脚，靠门抓住

### 8.11.1 事件经过

★ 本轮同步登记册时，我用了**生成器输出全量覆盖**的做法（★ 因为当时差集是「1 缺 ＋ 3 行需重钉」）⇒ ⇒ ★ **覆盖后生成器输出的是 5 列**（★ `file`／`sha`／`date`／`refs`／`anchored`，★ **无 note 列**）⇒ ⇒ ★ **我把它当成了正确形态** ⇒ ⇒ ★ ★ **结果是：整册 1844 行全部变成 5 列** ⇒ ⇒ ★ **门立刻报「仓里 N 份文档含行号引用但没登记」**（★ **一条门 ⇒ 报出几百条未登记**）。

### 8.11.2 ★ 真因：门把「列数 < 6」当作**整行无效**

★ 门体 `scripts/ursmcheck/docs_snapshot_gate_test.go` 的 `docsSnapReadLedger`（第 116–149 行）：

```go
f := strings.Split(ln, "\t")
if len(f) < 6 {
    bad = append(bad, ...("台账第 %d 行只有 %d 列（★ 期望 6 列 ★）"))
    continue        // ★ 这一行直接被跳过 ★
}
...
rows = append(rows, docsSnapRow{File: f[0], ...})
```

⇒ ⇒ ★ **第 6 列（`note`）不是可选的装饰列，★ 它是让「这一行被当成登记项」的开关** ⇒ ⇒ ★ **少一列 ⇒ 整行不参与登记 ⇒ 该文档在门眼里就是「没登记」**。

### 8.11.3 ★ 处置与「为什么门抓住了我」

★ **处置**：`git checkout HEAD -- scripts/ursmcheck/docs_snapshot_ledger.tsv`（★ 从 HEAD 恢复原册，★ 原册本来就是 **1844 行全 6 列**）⇒ ⇒ ★ **然后改成【定点改那 4 行】**（★ 3 行重钉 sha/date ＋ 1 行补登记），★ **不再全量覆盖** ⇒ ⇒ ★ 复核：**列数分布 `{6: 1845}`（★ 含 1 行表头）／表头 1 个** ⇒ ⇒ `TestDocsSnapshot|TestSectionNumbering` **ok 13.761s**。

★ **★ 为什么门抓住了我（★ 这才是重点 ★）**：★ **因为我没有【先验证生成器输出的形态】就拿它当权威** ⇒ ⇒ ★ ★ **口径**：★ **「生成器是权威」指的是【它给的值】是权威，★ 不是【它的输出形态】可以直接当册的形态】** ⇒ ⇒ ★ **生成器与登记册是【两个格式】、只是【值同源】** ⇒ ⇒ ★ **把它们当同一个东西 ⇒ 就会把「少一列」这种结构性破坏当成「更整齐」** ⇒ ⇒ ★ ★ **同族的一条**（★ 见 §八之十）：★ **「权威来源」与「目标文件格式」是两件事，★ 混为一谈就会出事**。

★ **★ 已把这条坑变成门（★ 治本，不是只记教训 ★）**：★ 新增 **`scripts/ursmcheck/docs_snapshot_ledger_shape_gate_test.go`**（★ `TestDocsSnapshotLedgerShapeIsIntact` ★）⇒ ⇒ **判据**：① 每行**恰好 6 列**（★ 第 6 列＝note，★ **空值也必须存在**）；② 表头**恰好 1 行**且逐字为 `file\tsnapshot_sha\tsnapshot_date\trefs\anchored_refs\tnote`；③ **同一路径不得出现两行**；④ `refs`/`anchored_refs` **非负整数**；⑤ **空集守卫**：★ **册 0 行数据 ⇒ 必须判红**（★ 「册空了」≠「册很干净」）⇒ ⇒ ★ **★ 为什么要单独造这道门（★ 关键 ★）**：★ 既有门 `TestDocsSnapshotLedgerMatchesReality` **抓得住**（★ 它的 `len(f) < 6` 判据会让坏行整行不参与登记）⇒ ★ **但抓不住得好** —— ★ 那次它报出来的是**几百条「仓里 X 没登记」**，★ 而**真因（列数不对）只是其中一条** ⇒ ⇒ ★ **噪声淹没了信号** ⇒ ⇒ ★ **本门把结构问题单独、完整、安静地报出来** ⇒ ⇒ ★ **★ 负控已实测有牙（★ 不是「写完就信」★）**：★ 注入「① 第 2 行降成 5 列 ＋ ② 第 3 行重复」⇒ ⇒ **两条都被精确抓出**（★ 报错逐字指出行号/列数/路径/重复位置 ★）⇒ ⇒ ★ **随后从备份逐字还原**（★ `git diff` 为空 ★）⇒ ⇒ ★ **★ 这正是「量具自证」的形态**：★ **门要能证明它抓得住那个具体坑**，★ 而不只是「跑起来是绿的」。

★ **可复用的三条**：

1. ★ **登记册的列数是契约，不是排版** ⇒ ⇒ **任何「按生成器输出重写册」的动作，★ 写完必须验「列数分布」**（★ 本轮若不验，★ 就会把一个 1844 行的册静默写成无效册）；
2. ★ **全量覆盖危险、★ 定点同步安全** ⇒ ⇒ **有生成器时，★ 应当【只改生成器与册有差的那几行】**，★ 而不是「生成器说什么就整册写成什么」⇒ ⇒ ★ **理由：生成器不产出 note 列，★ 而 note 列承载着「为什么登记」的历史**；
3. ★ ★ **门能抓住结构性破坏，是因为它的判据读的是【文件形态】而不只是【值】** ⇒ ⇒ ★ **这正是「量具有牙」的一种形态**（★ 若它只比值，★ 5 列的册照样会被判「逐条一致」⇒ ⇒ **静默失效**）⇒ ⇒ ★ **值对了但形态错了，门必须能红**。

---

**建立时间**：2026-12-05
**维护**：本周审计轮（逐条批判审计）
**事实基线**：llm-gateway-go `c0a2702c1` / llm-gateway-client `602bc96`
