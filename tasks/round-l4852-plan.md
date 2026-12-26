# R-L485-2 实施计划 —— e2e 沙箱迁移清单自动派生 ＋ 漂移门

## 起点基线

- `HEAD` ＝ `4656352756`（＝ `origin/main`，ahead/behind = 0/0）
- 工作树干净
- 目标：把 `scripts/e2e/scope-usage/sandbox.py` 的**手写**启动迁移清单
  （1018／1019／1021／1022）改成**从 `sql/schema/installed_startup_migrations.tsv`
  自动派生**，并加一道「沙箱清单 ⊇ 安装器启动迁移集」的**漂移门**。

## 事实（已实测）

| 事实 | 证据 |
|---|---|
| 沙箱的迁移清单是**手写枚举** | `sandbox.py:92-95` 四条 `-f` 硬编码 |
| 登记表 447 条、**已注册顺序≠数字序** | `installed_startup_migrations.tsv`（由 `StartupFiles` 生成） |
| 登记表本身已有对拍门 | `installer/internal/dbinit/startup_manifest_test.go` 比对 TSV ↔ `StartupFiles` |
| 沙箱源库 `schema_migrations` 记了 1018/1019，**1019 记的却是 Scoped MCP 语义** | 实测 `select version,description from schema_migrations where version='1019'` → 「Scoped MCP service blocks…」 |
| 源库 `models_canonical.residency` **不存在** | `information_schema.columns` 计数 0 |
| 漂移后果已实证 | 第五轮补 1019 前：e2e protocols 首跑 HTTP 500 `routing_database_error` ＋ 日志 `column mc.residency does not exist (SQLSTATE 42703)` |

## 设计口径（★ 关键决策 ★）

★ **不按「文件名/数字序」派生，按「登记表里的注册序」派生** ——
理由：登记表就是为了解决「号序≠注册序」而存在的（713 在 704 前）。

★ **派生规则（可判据、可复现）**：
沙箱源库是**结构克隆**（`pg_dump --schema-only`）⇒ 它带的是**源库当时的结构**，
但**不带**源库的 `schema_migrations` 行 ⇒ ⇒ 沙箱要重放的是
「**登记表里、且源库结构里还没体现**」的那一段。

★ **判据必须落在「同一层」**（AGENTS.md 判据纪律第 1 条）：
e2e 缺不缺某个迁移 ⇒ 答案在**源库的真实结构**里 ⇒ ⇒ 判据要问真库，
不能静态解析 SQL 文本（`fresh_install_column_gaps_test.go` 记了这条教训：
静态解析只抓到 220/271 张表 ⇒ 差集全是假阳性）。

### ★★★ 实测结论（本轮探针，2026-12-26）★★★

**① 「按版本号前缀配对 `schema_migrations`」是错的 —— 有 2 处版本撞号。**

用**迁移文件自己的自登记描述**（`INSERT INTO public.schema_migrations (version, description)`）
跟源库的行逐条对拍，真撞号只有 2 处：

| 登记表位 | 仓内迁移 | 源库那一行其实是谁 |
|---|---|---|
| idx=248 | `848_billing_unit_and_audio_seconds.sql` | 「cmb.billing_unit **for media duration billing** (v1 audio_seconds)」⇒ 描述不同，但**功能重叠**（仓内那句更长，含 `+ request_logs.audio_seconds`）⇒ 撞号但**不影响 848 的对象在场** |
| idx=444 | `1019_model_residency.sql` | 「**Scoped MCP** service blocks, explicit shared key access and call accounting」⇒ ★ **完全不同的迁移** ★ ⇒ 源库的 1019 行是**另一条迁移**占了这个号 |

⇒ ★★ **1019 是本轮全部缺口的根** ★★：
源库把 Scoped MCP 记在了 **1019** 这个号上（仓内 Scoped MCP 是 **1021**）
⇒ ⇒ 「按版本号找最后一条」会得出「1019 已应用 ⇒ 不用重放」
⇒ ⇒ **但 1019 真正要做的事（给 `models_canonical` 加 `residency` 列）源库里根本没有**
⇒ ⇒ 实测 `information_schema.columns` 里 `models_canonical.residency` 计数 **0**
⇒ ⇒ 这正是第五轮那次 HTTP 500 `column mc.residency does not exist (SQLSTATE 42703)` 的根。

**② 因此派生判据不能看 `schema_migrations`，要看「结构」。**

用**真库结构**当 oracle（`information_schema` + `pg_indexes`）逐条对拍 447 条登记表：
⇒ 真差集 **59** 条 ⇒ 其中 **57 条是解析器假阳性**（`CREATE INDEX CONCURRENTLY`、
动态表名、`PARTITION OF` 等）⇒ ⇒ **真正的结构缺口只有 1019 一条**
（`models_canonical.residency`）。

★ 解析器假阳性的成因（★ 记下来，因为本轮自己踩了两次 ★）：
- 第一次：`ALTER TABLE users` 与 `ADD COLUMN` **跨行** ⇒ 正则没加 `re.S` ⇒ 假报 `users.org_id` 缺
- 第二次：列集合用 **tuple**、库里是 **string** ⇒ 假报 166 条缺 ⇒ 改后才见 59
⇒ ⇒ ⇒ ★ **这正是 `fresh_install_column_gaps_test.go` 记的那条教训**：
★ 静态解析 SQL 文本 ⇒ 假阳性满天飞 ⇒ 判据必须落在真库上。

**③ 那为什么沙箱要重放 1018／1021／1022（它们的对象源库里都有）？**

因为**沙箱要的是「源库克隆 + 这几条迁移的重放」这个整体形态**：
- 1018/1021/1022 都是纯 DDL ＋ **自登记**（`INSERT INTO public.schema_migrations`）
- 源库克隆带的是**源库当时的结构**，而**源库的 `schema_migrations` 行不跟着克隆**
  （`pg_dump --schema-only` 只导出结构 ⇒ 数据行全丢）
⇒ ⇒ 沙箱必须自己重放这几条，**才能既拿到结构、又能把台账行补回来**
⇒ ⇒ 且这四条重放是**幂等**的（`IF NOT EXISTS` ＋ `ON CONFLICT DO UPDATE`）
⇒ ⇒ 重放「结构已在」的那几条**无害**，漏掉「结构不在」的那条 ⇒ **致命**（实测 500）。

## ★★★ 派生规则（★ 本轮实测定案 ★）★★★

★ **判据＝「迁移的自登记 (version, description) 配对」是否出现在来源库台账里** ★

- ★ **为什么不能用 version 单独判**＝来源库的 1019 记的是 Scoped MCP 的描述，
  仓内 1019 却是 model-residency（两处撞号）⇒ 按号判会误判「已应用」。
- ★ **为什么不能用 description 单独判**＝description 不是主键，且 848 那条
  源库描述与仓内描述**文字不同但功能重叠** ⇒ 单独判会漏判。
- ★ **配对判**＝只有 (version, description) 同时相等才算「已应用」。
- ★ **重放集合＝清单的后缀**＝从「最后一个被证明已应用」的清单位置**起**
  （含该位置）到清单末尾 ⇒ 顺序即安装器顺序。

★ **实测读数（来源库 llmgw_scope_1224_test，201 行台账）** ★
＝ 证明已应用 **147** 条 ／ 水位线 **443**（1018_period_quota_policies）
⇒ 重放集合＝ **1018 / 1019 / 1021 / 1022**（与原手写清单逐条一致，但现在是派生的）

### ★ 被否掉的方案（★ 留档，因为它们看起来都对 ★）★

★ **方案甲：按「登记表里、且来源库结构里还没体现」逐条判定** ★
＝ 静态解析 SQL 文本 ⇒ 447 条里解析出 60 条「缺结构」，其中 57 条是解析器假阳性
（`CREATE INDEX CONCURRENTLY`、动态表名、`PARTITION OF`、跨行 `ADD COLUMN`）
⇒ ⇒ 静态解析不可作判据（与 `fresh_install_column_gaps_test.go` 记的教训同族）。

★ **方案乙：按「version 在台账里」判** ★
＝ 来源库台账**只到 999e、共 201 行**，是**滞后且只写不读**的账本
（实测：`schema_migrations` 在产品 Go 代码里**只有 INSERT、零 SELECT**）
⇒ ⇒ 台账回答不了「装没装」⇒ 只能当**身份信号**，不能当**事实来源**。

★ **方案丙（★ 本轮实际实现 ★）＝台账配对 + 清单后缀** ★
＝ 台账只用来**证明身份**（这条迁移是不是这条迁移），
   「装没装」由**清单后缀**回答 ⇒ ⇒ 不需要静态解析、不需要结构推断。

★ **★ 另一条更重要的取舍：为什么不采用「结构探测」当判据 ★** ★
＝ 结构探测（问真库「这个对象在不在」）在**语义上**更准，
   但**边界不可判**：来源库里有 392 重命名了 candidate_failure_logs、
   860 重命名了 request_logs 族、890 删了 v1 族 ⇒
   「对象不在」既可能是「没装」也可能是「被后续迁移删掉/改名」
⇒ ⇒ 要判准就得把**改名链 + 退役链 + 分区派生**全部建模
⇒ ⇒ 那是**另一套解析器**，而仓内已有 `scripts/audit/db-object-census.py`
   （★ 已被 `scripts/ursmcheck/db_object_census_gate_test.go` 双向对拍、★ 有 50 条自证 ★）
   ⇒ ⇒ **不重复造轮子**：本轮改用「台账配对 + 清单后缀」，
   把「结构事实」那一层留给既有 census 工具。

### ★ 三条安全属性（★ 派生不是万能的，所以要有护栏 ★）★

★ **① 空清单 ⇒ 拒绝启动**（fail-closed）：台账证明不了任何一条 ⇒ 不跑。
★ **② 破坏性迁移 ⇒ 拒绝启动**：重放集合里出现 `DROP TABLE` / `RENAME TO` /
   `DROP COLUMN` ⇒ 不跑（★ 860/890 属此类，仓内 `startup_rerun_known_gaps.tsv`
   已有棘轮登记 ★）。
★ **③ 编号撞号 ⇒ 配对判**：来源库 1019/1020 被别的迁移占了号 ⇒ 不误判。

## 本轮待办

- [x] T1：定出派生规则并写成**可判据**的形式
- [x] T2：实现派生（`sandbox.py` 从登记表派生，不再手写枚举）
- [x] T3：实现漂移门（Go 侧：`sql/schema/e2e_sandbox_migration_list_gate_test.go`，4 道门）
- [x] T4：负控实跑（4 组实跑变红 ⇒ 还原后 sha256 逐字节一致）
- [x] T5：读数（build / vet / gofmt / go test / e2e 三套）
- [ ] T6：文档同步 ＋ 台账落笔
- [ ] T7：task-stop-audit ＋ 提交/合并/推送

## 负控读数（★ 变红才是证据 ★）

| 负控 | 手法 | 读数 |
|---|---|---|
| NC-1 | 把沙箱的手写清单放回去 | `TestE2ESandboxHasNoHandWrittenMigrationList` **变红** |
| NC-2 | 把配对判改成「只比 version」（★ 撞号 bug 的本体 ★） | `TestE2ESandboxReplaySurvivesVersionCollision` **变红** |
| NC-3 | 把后缀起点挪到水位线**之后**（少放一条） | `TestE2ESandboxReplayCoversManifestTail` **变红** |
| NC-4 | 关掉破坏性检测 | `TestE2ESandboxReplayRefusesDestructiveMigrations` **变红** |
| NC-5 | ★ 从重放集合里删掉 1019（★ 复现原缺陷 ★） | ★ e2e protocols **变红**：<br>`ERROR: column mc.residency does not exist (SQLSTATE 42703)`<br>★ 还原后同命令**变绿** ★ |

★ **NC-2 的坑（★ 本轮踩了，记下来 ★）**＝
最初以为「1019 被占号」就能让版本单判出错 ⇒ 实测**不会**：
重放范围**含水位线本身** ⇒ 1019 仍被重放 ⇒ 门不红
⇒ ⇒ ★ **能区分的形状是「占号点在【真正需要的条目】之上」**（如 1022 占号 ⇒
水位线被推到清单末尾 ⇒ 1019/1021 被一并吞掉）★ ⇒ 门改用该 fixture。

## 边界

- 零生产写／零 schema 变更／零凭据轮换／不部署 211
- 不动 `installed_startup_migrations.tsv`（它由 `StartupFiles` 生成，有自己的门）
- 不改 `domains/secretmask`／不碰 MCP 审计面（那是并行车道的领域）

## 边界

- 零生产写／零 schema 变更／零凭据轮换／不部署 211
- 不动 `installed_startup_migrations.tsv`（它由 `StartupFiles` 生成，有自己的门）
- 不改 `domains/secretmask`／不碰 MCP 审计面（那是并行车道的领域）
