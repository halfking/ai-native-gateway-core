# L434／第 305 轮 —— pipefail 量具的 value 桶假前提：根因修 ＋ 受影响行专项重裁

> ★ 快照：2026-12-15 22:2x–23:0x（+08）｜★ 本轮生产侧动作＝零（零部署／零重启／零生产写／零 schema 变更）
> ★ 承接：L419 §8 ⑩③（★ 「存量 6 条 pipefail 行的 value 桶假前提 ⇒ 待专项重裁」★）＋ L419 §7 ③（★ 实测推翻 ★）
> ★ ★ **替代关系**：★ 本轮**没有**做 L418 接班清单的 ①（★ 366 族 owner 裁决 ★）——★ 那是**产品决策**、★ 本轮**不代改** ★；
> ★ ★ 本轮做的是 **L419 §8 ⑩③ 登记的专项债** ⇒ ⇒ **接班清单三件现状**：★ ② docs 快照册全库重钉＝**本轮实测已闭合**
> （★ 1,880 行、★ 逐文件权威口径补齐 2 个、★ **仍不匹配 0 个** ★）；★ ③ 轮号连续性 ＋ 小节完整性判据＝**L418 轮已落门**
> （★ `scripts/ursmcheck/agents_md_round_integrity_gate_test.go` ★）；★ ① 366 族＝**仍属 owner 裁决**（★ 对侧已落出路 A 的 `1015` ALTER、★ 但写入面仍坏 ★）★

## 1. 本轮要解决什么

L419 轮把一条**量具级**的假前提挖了出来，并把它登记为本车道唯一未闭合的专项债：

> 量具的 `usage` 分类里，「赋值上下文 ⇒ `value`」这条规则**排在**「② 管道尾部 `&&`/`||`」**之前**
> ⇒ `x=$(… | cmd && echo A || echo B)` 这类形态被判成 `value`
> ⇒ 自动初稿给出「**管道退出码被命令替换丢弃**」这个**假前提**。

L419 同时实测了两件事：

1. `&& echo "true" || echo "false"` 写在 `$( )` **内部** ⇒ **管道码参与取值**；
2. `x=$(false | true)` ⇒ **退出码 1** ⇒ **命令替换继承 pipefail** ⇒ 管道码**没有被丢弃**。

本轮把这条债**连根拔掉**：改量具（根因）、逐条重裁受影响行（判定）、订正存量 reason 里的假前提（文本）。

## 2. 根因：两处，不在 176 行文本里

### 2.1 分类优先级（主根因）

`scripts/audit/measure-pipefail-race-surface.py:339#classify_usage` 的规则顺序原来是：

```
RE_IF_PIPE → if/while/until → 【赋值上下文 ⇒ value】 → ① 管道前缀 → ② 管道尾部 → ③ 续行 → bare
```

⇒ 「② 管道尾部」与「③ 续行」**恰恰是**「管道码决定分支 ⇒ 管道码参与取值」的那两处，
⇒ 它们被排在「赋值上下文」**之后** ⇒ 赋值形态永远先命中 `value` ⇒ **假前提由此产生**。

### 2.2 自动初稿的硬编码 reason

`scripts/audit/measure-pipefail-race-surface.py:921#auto_verdict` 的 value 桶**逐字**返回：

```
("benign-value", "取值用：管道退出码被命令替换丢弃", "用途判据（与写端体量无关）")
```

⇒ 旧台账 **176 行** `benign-value` 里 **141 行**带这句（71 行**逐字等于**模板、70 行人工改写后仍含）。

### 2.3 裁决词表里的同一句

`scripts/audit/measure-pipefail-race-surface.py:902#VALID_VERDICTS` 把 `benign-value` 的定义写成
「退出码被命令替换丢弃」⇒ **假前提被写进了裁决词表**（比行文本更坏：它会被当成口径本身）。

### 2.4 实测（macOS/darwin25.2.0）

| 形态 | 实测读数 |
|---|---|
| `set -o pipefail; x=$(false \| true); echo $?` | **退出码 1**（不是 0）⇒ 命令替换**继承** pipefail |
| `x=$( (head -c 100000 /dev/zero) \| head -c 200 \|\| echo DOWN )` | 退出码 0、**取值不翻** |
| `x=$( (head -c 1000000 /dev/zero) \| head -c 200 \|\| echo DOWN )` | **管道码 141、取值翻成 "DOWN"** |

⇒ 「命令替换丢弃退出码」是假的：管道码**会成为赋值语句的退出状态**，并在 `$( )` 内**决定分支**。

## 3. 修法：只动规则顺序

把 **②（管道尾部 `&&`/`||`）与 ③（续行）提到「赋值上下文」之前**；①（管道**前**的前缀）**留在原位**。

### 3.1 为什么 ① 不提前（实测干跑对照）

两种顺序各跑一次全仓量具（干跑副本、不改仓）：

| 顺序 | 待裁决行数 |
|---|---|
| ① 也提前 | 44（多翻 4 行） |
| **本轮（① 留在原位）** | **40** |

多翻的 4 行是 `docs/archive/process/comprehensive-testing/scenarios/S20_auto_title.sh:161#CHECK_20_2`、
`localtest/casdoor-e2e/run-e2e-tests.sh:125#token_source`、`maestro/run-users-role-governance.sh:83#ADMIN_USER`、
`scripts/run-realdb-gate.sh:232#REPO_ROOT` —— 而这 4 行的 `&&`/`||` 属**外层命令**
（例：`[ -n "$X" ] || X="$(grep … | head -1)"` ⇒ `||` 的左操作数是 `[ … ]`、**不是**这条管道）
⇒ 提前 ① 会把**外层**运算符算到这条管道头上 ⇒ **假阳性**。

⇒ ⇒ 判定口径统一为「**管道码是否决定分支**」：只有 ②③ 能用「这条管道的退出码」做判据。

## 4. 40 行逐条重裁

### 4.1 台账读数

量具按新口径重生成：**627 行**（沿用人工裁决 587 ＋ 其中重锚 1 ＋ 新增 4 ＋ 口径漂移作废 36 ＋ 同形组位移 3）
⇒ **待裁决 40 行**（33 漂移 ＋ 3 位移 ＋ 4 新增）⇒ 本轮逐条重裁 ⇒ 终态 **0 pending**。

### 4.2 本轮定的四档映射

| 档 | 判据 | 本轮命中 |
|---|---|---|
| `benign-bounded` | 被杀段的输出**由构造有界**（★ grep 对静态文件的单行匹配 ★）⇒ 管道码不会变 141 | **19** |
| `benign-if-bounded` | 写端／被杀段的输入是**运行时变量**、★ 且兜底分支**会改取值** ⇒ 条件性 benign | **20** |
| `conditional` | 兜底分支是 `\|\| true`（★ **无输出** ★）⇒ **取值恒不翻转**，★ 但**形态一变即翻转** | 1 |
| `risk-*` | 实测确定性／概率性翻转 | 0 |

### 4.3 两条留痕

1. L419 §7 ③ 把 maestro 那 4 行判成 `benign-if-bounded`；本轮**维持该档** —— 它们被杀段（★ `grep -o` ★）的输入是
   **运行时变量**（★ `$body` ★）⇒ **匹配条数是运行时事实** ⇒ **不在缺实测的情况下升级**为 `benign-bounded`。
   同口径**改回**的还有 **8 行**（★ `scripts/f3-verification-suite.sh:197#REQUEST_ID`、
   ★ `scripts/deploy-local-frontend_test.sh:95#log_path`、★ `scripts/deploy-local-frontend_test.sh:150#mob_log`、
   ★ `scripts/observe-magpie-p0-postdeploy.sh:114#active_ready_port`、
   ★ `docs/audit/evidence/2026-11-27-billing-deploy-superseded/deploy-154-final.sh:72#PORT` ★）
   ⇒ ⇒ **`benign-bounded` 只留给「输出由构造有界」的行**。
2. L419 §8 ⑩③ 把 `tests/_deprecated_local_poc_2026-07-12/scenarios/01-baseline.sh:27#HEALTH` 记成「确定性翻转」；
   本轮按 §6 的实测把「确定性」**限定**为「给定写端总量 ≥200 KB 时（30 次采样 30/30）」⇒ 改判 `benign-if-bounded`。
   ★ **本轮再订正**：初稿写「超过管道容量时」⇒ **越线只是进概率带、不等于会翻**（见 §6.2）。

### 4.4 一条先例佐证

台账里**已有**同形态先例：`scripts/diag/245-minimax-m3-requestlog-investigation.sh:243#head`
早就是 `conditional`、reason 写「当前无害：`|| true` 吞掉 141 … 形态一变即翻转」
⇒ 本轮给 hotzone 那行的 `conditional` **不是新发明**，而是**与既有实践同构**。

## 5. 141 行存量 reason 的假前提订正

### 5.1 改法

**只换掉那一句假前提**，其余读数（★ 判据量句、★ 实测字节、★ 平台标注 ★）**一字不动**
⇒ 措辞门要求的「判据量 = **…**」不会因此丢失。

### 5.2 一个真实踩坑（如实登记）

第一版脚本对「以假前提句开头」的 reason 做**整句替换** ⇒ **把后面的判据量句一起吞了**
⇒ 措辞门当场抓出 **4 条红**（`tests/deploy_stop_budget_test.sh:52#TimeoutStopSec`、`tests/deploy_stop_budget_test.sh:67#DD_STOP_TIMEOUT`、
`tests/push_ff_guard_test.sh:238#CALL_LINE`、`tests/push_ff_guard_test.sh:239#EARLY_LINE`）⇒ **门有牙**（零假绿）
⇒ 改成「只换前缀、保留其余」后复跑绿。

### 5.3 门外的自查

本轮在落盘脚本里**本地复刻**了措辞门三条判据（含「跨行管道/未知」那一支）⇒ 落盘前 0 红。

### 5.4 终态（★ 本轮末笔订正 ★）

台账 627 行、**0 pending**、形状零坏行、reason/evidence 零空。

★ **原写「仍在断言假前提的行＝0」不准确 ⇒ 本轮末笔订正**：

- ★ 事实：★ 首轮订正**只改了 reason 列**、★ **evidence 列漏了两行**
  （★ `tests/push_ff_guard_test.sh:238#CALL_LINE`、★ `:239#EARLY_LINE` ★）
  ⇒ ★ 那两行的 evidence 仍以**活跃断言**形式写着「★ 管道退出码被命令替换丢弃 ★」
  ⇒ ★ **两个门都没抓出来**：★ `pipefail_race_threshold_wording_test.go` 只校验**判据量／形态**、
    ★ **不查这句短语**；★ 当轮的自检脚本只扫「100,000 B 不翻」「≳100 KB」两类模式、★ **也没覆盖** ★
- ★ 修法：★ 那两行 evidence 换成实测真相（★ 「★ 管道码**不被**命令替换丢弃、★ 取值不随管道码翻转 ★」）
  ＋ 补「★ 原 evidence 写「…」⇒ ★ 假前提 ⇒ ★ 本轮订正 ★」留痕
- ★ 终态复核（★ 逐列、★ reason ＋ evidence 都扫 ★）：★ 该短语共 **163 处**命中、
  ★ **全部**落在留痕标记 **15 字**之内（★ 引述语境 ★）⇒ ★ **活跃断言 0** ★

### 5.5 新增一道门（★ 补上这个盲区 ★）

★ 仓内新增 `scripts/ursmcheck/pipefail_race_false_premise_gate_test.go`
（★ 门名 `TestPipefailRaceNoActiveFalsePremise` ★）：

- ★ **判据**：★ 台账每行的 **reason ／ evidence 两列**里若出现「★ 退出码被（命令替换）丢弃 ★」，
  ★ 它**必须**处在**留痕引述**语境里（★ 短语之前 60 字内出现「留痕／原写／原 reason 写／
    原 evidence 写／原裁决／原口径／假前提」之一 ★）★ 否则 ⇒ ★ 判红 ★
- ★ **为什么允许引述**：★ 台账纪律要求「★ 就地订正并保留『原写 X』留痕 ★」⇒ ★ 引述是纪律要求的、
  ★ 断言是要拔除的 ⇒ ★ 两者必须**分开判** ★
- ★ **正控**：★ 当前台账 **0 处**活跃断言（★ 163 处命中全部在留痕语境 ★）★
- ★ **负控三条**（★ 证明判据真有牙 ★）：★ ① 活跃断言 ⇒ **必红**；★ ② 留痕引述 ⇒ **必不红**；
  ★ ③ 短变体「★ 退出码被丢弃 ★」（★ 实测台账里 **0 处** ⇒ ★ 查变体不产生假阳 ★）⇒ **必红** ★
- ★ 本门**自己**读台账、★ 自己判 ⇒ ★ 不调用量具、★ 不复用别门解析器 ⇒ ★ 零漂移 ★

### 5.6 分布计数也订正了（★ 同一批订正 ★）

★ §4.2 表原先写 20／19／1 ⇒ ★ 那是「★ 改回 9 行之前 ★」的旧读数 ⇒ ★ 已按台账本体复算
（★ 详见 §4.2 表下的复算留痕 ★）⇒ ★ 声明改为 **19／20／1**（★ 40 行重裁集合 ★）
（★ 另 1 行主键未变但 verdict 变化 ⇒ 计入则 20／20／1 ★）★。

## 6. 三条实测 ＋ 一条新缺口

### 6.1 命令替换继承 pipefail

`x=$(false | true)` ⇒ **退出码 1**。

### 6.2 新缺口：翻转不是阈值、而是概率带

「管道容量 64 KiB ⇒ 超过就阻塞 ⇒ 阈值 = 管道容量」这个口径**不成立**（翻转是**竞态 ⇒ 概率型**）。

本轮**30 次采样复测**（平台 macOS/darwin25.2.0、**两个 bash 版本各跑一遍**）：

| 写端形态 | 总量 | 实测（30 次采样） |
|---|---|---|
| 块写（`head -c N /dev/zero`） | 65,536 B | **0/30 翻**（`PIPESTATUS = 0 0`） |
| 块写 | 100,000 B | **6/30～9/30 翻**（bash 3.2.57 ⇒ 6/30；bash 5.3.20 ⇒ 9/30） |
| 块写 | 200,000 B | **30/30 翻**（141） |
| 块写 | 1,000,000 B | **30/30 翻**（141） |
| 小块写（`dd bs=4096`） | 65,536 B | **0/30 翻** |
| 小块写 | 100,000 B | **10/30～16/30 翻**（bash 3.2.57 ⇒ 10/30；bash 5.3.20 ⇒ 16/30） |
| 小块写 | 200,000 B | **30/30 翻**（141） |

⇒ **机制**：读端先退出、而写端尚未把数据全部交给管道 ⇒ 写端挨 EPIPE/SIGPIPE（141）；
  写端抢在读端退出前写完 ⇒ 不翻 ⇒ **翻转率取决于写端粒度与调度**
⇒ **无单一字节阈值**：≤64 KiB 实测不翻（0/30）、≥200 KB 实测 30/30 翻、
  中间 64 KiB–200 KB 是**概率带**（100 KB 实测 6/30～16/30，**两个 bash 版本都翻**）
⇒ 与 L419 轮的「行形态同量对照」同族 ⇒ 涉及**阈值档位**的整体口径
⇒ **属需拍板项、本轮只登记不改**。

★ **本轮再订正（分布计数）**：★ 上表两处命中数原先写 20／19／1 ⇒
  那是「★ 改回 9 行之前 ★」的旧读数、★ 未随之刷新 ⇒ ★ 现按**台账本体**复算：
  ★ 用起手树 `0d31fb0657` 与当前台账**按主键**（★ `file` ＋ `fingerprint` ＋ `occ` ★）比对 ⇒
    ★ **40 行主键变化**（★ ＝ 33 漂移 ＋ 3 位移 ＋ 4 新增 ★）⇒ 其当前 verdict 分布＝
    **benign-bounded 19 ／ benign-if-bounded 20 ／ conditional 1**（★ 共 40 行 ★）；
  ★ 另有 **1 行主键未变但 verdict 变化**（★ `scripts/user/client-deploy.sh:1133#POSTGRES_PASSWORD`、★
    benign-if-bounded → benign-bounded ★）⇒ 计入则 **20／20／1** ⇒ ⇒ **两种口径都不是 20／19／1** ★。

★ **留痕（本轮自我订正）**：本轮初稿写「块写 100,000 B **不翻**、200,000 B 翻」
  ⇒ **那是单次采样、不可复现**（30 次采样下 100,000 B 块写翻 **9/30**）
  ⇒ 台账 40 行、AGENTS.md §⑥ 与量具 docstring 已**同步就地订正**。

★ **另一条自我订正**：本轮初稿把这次复测标成「bash 3.2.57」——
  而初稿的 9/30 实际来自 PATH 上的 **bash 5.3.20** ⇒ **版本与数据配错**；
  两个版本各跑一遍后的读数是 3.2.57 ⇒ 6/30、5.3.20 ⇒ 9/30（块写）⇒ 本表并列列出。

### 6.3 非阻塞写容量

实测 **65,536 B**（与量具 docstring 的 64 KiB 一致）、30 次采样 **0/30** 翻 ——
它是**不翻上界**，而**不是**翻转阈值（越过之后是概率带，见 6.2）。

### 6.4 gunzip 形态（`conditional` 档的实测依据）

| 形态 | 实测 |
|---|---|
| `first_char=$(gunzip -c 小.gz \| head -c 1 \|\| true)` | 退出码 0、取值 = 首字节**正确** |
| 同上、**去掉** `\|\| true`、写端 1,000,000 B | **退出码 141** |
| 同上、**去掉** `\|\| true`、小文件 | 退出码 0（★ 写端一次写完、没有 EPIPE ★） |

⇒ 「**当前无害**（`|| true` 吸收）⇒ **形态一变即翻转**」有实测支撑。

## 7. 终态读数与既有债归属

| 项 | 读数 |
|---|---|
| `go build ./...` | **EXIT=0** |
| `go vet ./...` | **EXIT=0** |
| `cd web && npx vitest run` | **416 文件 / 4,107 用例**；★ **4 文件 4 用例红**（★ `src/config/navCoverage.test.ts`、★ `src/lib/liveTopologyLayout.test.ts`、★ `src/i18n/hardcoded_cjk.baseline.test.ts`、★ `src/views/LiveTopologyView.filters.test.ts` ★）⇒ ★ 本轮**零 web 改动** ⇒ **零新增** |
| `go test ./scripts/ursmcheck/ -run 'TestPipefailRace'` | **ok**（19.8s） |
| 台账族门片（`TestAgentsMd\|TestArchive\|TestArchiveDeclare\|TestLedger\|TestRound\|TestDocsSnapshot\|TestLedgerArtifact`） | **2 条红**（★ `TestAgentsMdLineRefsAreCompositeAnchored` 的两条失效锚 ⇒ **纯树同红** ⇒ 既有债、★ **不代改** ★） |
| 台账 | 627 行、0 pending、形状零坏行 |

### 7.1 全量基线的 4 个红包（与本轮无关）

| 包 | 归属 |
|---|---|
| `domains/approval`（TestPerformance） | **负载敏感偶发** ⇒ 单跑**绿** ⇒ 零新增 |
| `internal/billguard`（TestMonthBucketSurfaceCoverage） | 纯树（★ 本轮改动前的 `0d31fb0657` ★）**同红** ⇒ 既有债 |
| `internal/sqlguard`（TestApiLayerEndpointShapeParity ＋ TestOperatorFacingEnvFileClaimsAreReal） | 纯树**同红** ⇒ 既有债 |
| `internal/lineanchorguard`（TestUnjudgedLedgerKindMatchesScanner） | 纯树**同红**（★ 89.2s ★）⇒ 既有债 |
| `sql/migrations/startup`（TestHeavyDDLModernMigrationsDeclareMeasuredBudget） | 纯树**同红** ⇒ 既有债 |
| `scripts/ursmcheck`（4 条：★ 两条失效锚（★ 在对侧 L384 块里 ★）＋ `llm_requests` 悬空引用（★ L419 刻意留红 ★）＋ 对侧 `1015` 迁移的 sha 不一致 ＋ 一份生成物陈旧 ★） | **纯树全部同红** ⇒ 既有债 |

### 7.2 体积终态

落笔前主档实测 **523,570 B**（★ 对 524,288 B 上限**余量仅 718 B** ★）
⇒ 归档本车道已闭合的 **L431／L430／L429** 三块（★ 四查零占用、★ 搬运前后 sha256 逐字一致 ★）
⇒ 归档后 **488,016 B**（★ 余量 **36,272 B** ★）。

### 7.3 归档协议

**声明笔先于归档笔到达 origin/main**（声明笔 `cdbfd1e850c`、归档笔 `f479fbed04`）；
三块搬运前后 sha256 逐字一致（L431 `37601404…24fe` ／ L430 `87abfc3d…878e` ／ L429 `42e9510c…0d33`）。

## 8. 边界与不确定性

1. 本轮**生产侧零动作**（零部署／零容器重启／零生产写／零 schema 变更）。
2. 「阈值不是单一字节数」是**本机（macOS/darwin25.2.0）**的实测；**生产 211 是 Linux**、平台不同
   ⇒ **本机读数不能直接判生产**。
3. §4.3 的两处「改判」是**口径收紧**（条件性 benign ＋ 限定确定性翻转的前提），**不是**把风险行降级。
4. §6.2 的阈值档位问题**只登记、未实施**（改它会动全表口径 ⇒ 属拍板项）。
5. 本轮**未**实跑生产侧任何流量。
6. `llm_requests` 悬空引用、53 个同类遍历器、对侧既有债 —— **一条不代改**。

## 9. 一条可推广的纪律

**「量具给了自动初稿」不等于「自动初稿的前提是对的」**
⇒ **自动初稿的每个前提都要单独实测一次** ——
本轮实测推翻的正是**自动初稿的前提**，而不是自动初稿的取值。
