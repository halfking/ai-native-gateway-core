# L432 补丁集 —— 落地方案（★ 2026-12-15 20:3x 实测后更新 ★）

> ★★ **owner 若要落补丁、★ 用 `L432-all5-merged.patch` 这一个即可**（★ 它含下面四份的全部内容 ＋ 本轮补的三处修复 ★★）
> ⇒ ★★ **旧的四份仍保留在同目录、★ 作为分项来源可查；★ 但它们**不含**本轮补的三处修复 ⇒ ★ **直接用旧的四份会漏掉那三处** ★★

## 一、补丁清单

| 补丁 | 内容 | 改动面 | ★ 状态 ★ |
|---|---|---|---|
| ★ **`L432-all5-merged.patch`** ★ | ★ **四份的合并 ＋ 本轮三处修复** ★ | ★ **25 文件／＋819／−34** ★ | ★ ★★ **推荐用这份** ★★（★ 已实测：在干净 `origin/main` 上 `git apply` **零冲突** ★；★ **但补丁自带的快照登记册在别人的树上必然陈旧 ⇒ 落完必须执行 §三③ 重钉** ★）★★ |
| `L432-366-delivery-outA.patch` | 366 出路 A：新增 `1015_subscription_plans_commerce_columns.sql`（对在役表做 ALTER）＋ 六点同步 ＋ 派生台账 ＋ 棘轮基线 ＋ 审计档 |15 文件 | ★ 已被合并补丁吸收 ★ |
| `L432-measure-fix-quantity-gate.patch` | 量具修法（主体）：给 .py 的「编译型」判定加「**进程调用入口**」必要条件 ＋ 跨行列表形态 ＋ A 级门同源 | 4 文件 | ★ 已被合并补丁吸收 ★ |
| `L432-measure-fix-new-pins.patch` | 量具修法的配套钉测（`gocache_script_family_process_entry_test.go`） | 1 文件 | ★ 已被合并补丁吸收 ★ |
| `L432-ext-family-release.patch` | provider-specific 能力位放行（`mcp`／`file_search`／`code_interpreter` 三族） | 2 文件 | ★ 已被合并补丁吸收 ★ |

## 二、★ 本轮补的三处修复（★ 2026-12-15 20:0x–20:3x 实测发现 ★）★★

★ ★★ **这三处是「★ 基线前移后跑完整闸门 ★」才暴露出来的** —— ★ 上一版预演用的基线不同、★ **没有跑到 installer 包** ⇒ ⇒ ★★ **⇒教训：★ 「闸门全绿」是**某个基线**下的读数、★ 换个基线就可能翻出别的东西 ★★

| # | 缺口 | ★ 实测报错（逐字）★ | 修法 | ★ 修后读数 ★ |
|---|---|---|---|---|
| ★ **①** ★ | ★ **`1015` 是 4 位号 ⇒ 对两道「靠文件名解析」的门**完全隐形** ★（★ embed 门 ＋ 投递路径契约门 ★）★ | ★ 「★ canonical/1015_subscription_plans_commerce_columns.sql 的文件名解析不出纯三位数字前缀 ⇒ ★ 它对**强制 embed 门**与**投递路径契约门**都完全隐形 ★（★ 两道门都靠文件名解析判视野 ★）⇒ ★ **它既不在 embeddata/StartupFiles、也不在通道 files=() ⇒ 新装库与升级库都拿不到** ★」★ | ★ ★★ 登记进 `sql/schema/startup_migration_nonplain.tsv`（★ 1011／1012／1013／1014 同款 ★★）★★ | ★ `TestCanonicalNonPlainMigrationsHaveDeclaredDeliveryLeg` **PASS** ★ |
| ★ **②** ★ | ★ **`1015` 含强锁 DDL（★ `ADD COLUMN` ★）但**没有 `lock_timeout`** ⇒ ★ 等锁期间可能堵住全库 ★ | ★ 「★ 迁移 1015_subscription_plans_commerce_columns.sql（#1015）：含强锁 DDL 但没有 lock_timeout —— ★ 它可能在等锁期间堵住全库（★ 参见 §44 ★）」★ | ★ ★★ 按 1011／1012／1014 口径加 `SET LOCAL lock_timeout='5s'` ＋ `statement_timeout='10min'`（★ **不走** `lockGuardAllowlist` 豁免 ★★）★★ ⇒ ★ **canonical 与 embeddata 两份重算后逐字节相同**（★ sha256 `e0926355…` ★）★★ | ★ `TestStartupMigrationsAboveCutoffHaveLockGuard` **PASS** ★ |
| ★ **③** ★ | ★ **通道文件集合基线变了**（★ 交集 378 vs 期望 377 ★） | ★ 「★ 两条投递通道的文件集合变了：★ 交集 378（期望 377）★」★ | ★ ★★ 更新 `installer/internal/dbinit/runner_channel_ledger_test.go` 的 `wantBoth` 377→378（★ **并写明依据**：★ 1015 双腿齐、★ 独有清单一字未动、★ 1015 是新增迁移 ⇒ 零已应用字节变更 ★★）★★ | ★ `TestChannelFileSetBaseline` **PASS** ★ |

★ ⇒ ★★★ **⇒ 三处的共同点（★ 一条可复用的观察 ★★★）**：★★

> ★ ★★ **★ 「★ 新增一条编号 > 999 的迁移 ★」会连锁触发**至少三道门**：★★ ★★ **① 文件名解析类门（★ 它对它隐形 ★）② 锁守卫门（★ 新迁移必须自带 `lock_timeout` ★）③ 通道集合基线（★ 双腿齐 ⇒ 交集 +1 ★）★★** ⇒ ⇒ ★★ **★ 而这三条**都不在**「迁移文件本身写对了吗 ★」的检查面上** ⇒ ⇒ ★★ **★ ⇒结论：★ 新增 startup迁移时、★ 必须连带核这三道门、★ 而不只是「文件写对了」★★ ★★

## 三、★ 落法（★ 实测可用的序列 ★）★★

```bash
# ── ① 在干净树上落（★ 共享工作树禁止直接落 ★）──
git worktree add --detach /tmp/lgw-apply origin/main
cd /tmp/lgw-apply
git apply --check /path/to/L432-all5-merged.patch   # ★ 先 check ★
git apply /path/to/L432-all5-merged.patch

# ── ② 编译面（★ installer 是独立 module、★ 主模块覆盖不到 ★）──
go build ./... && go vet ./...
cd installer && go build ./... && go vet ./...

# ── ③ 重钉快照登记册（★ **必须在提交之后** ★；★ **补丁自带的登记册必然陈旧** ★）──
git add -A && git commit -m "fix: 落 L432 补丁集"
python3 scripts/tools/docs_snapshot_ledger_gen.py --out scripts/ursmcheck/docs_snapshot_ledger.tsv
git add scripts/ursmcheck/docs_snapshot_ledger.tsv && git commit -m "fix(gates): 重钉快照登记册"

# ── ④ 闸门（★ 基线＝origin/main、★ 部署流程实际用法 ★）──
bash scripts/deploy-test-gate.sh
```

★ ★★ **★ 为什么 ③ 不是可选项而是硬步骤（★ 2026-12-15 21:4x 实测复现 ★）★★**：

- **机制**：`docs_snapshot_ledger.tsv` 的 `snapshot_sha` 记的是「**最后修改该文件的提交 SHA**」，不是文件 blob hash。补丁是在**本车道历史**上生成的 ⇒ 它自带的登记册行里写的是本车道那笔提交的 SHA。
- **换一棵树落补丁**（不含本车道历史、从 `origin/main` 起的新提交）⇒ 同一个文件「最后修改它的提交」变成了**新 commit** ⇒ 补丁自带的那行**必然陈旧**。
- **实测红灯原文**（在不含本车道历史的树 `8ca5e4fd42` 上 apply 合并补丁并提交 `bc667f0719`，未跑 ③）：

  > `docs/audit/2026-12/2026-12-15-L432-node_probe闸瞬时永久分族-实现与遗留项定性订正.md：登记的 sha 90f5b0d344… 所在树里该文件的 blob 是 2ab082c5…、★ 而当前工作树里是 109514d3… ⇒ ★ 登记册陈旧了`
  > `★ 登记册有 1 条陈旧（★ 登记的快照内容 ≠ 当前内容 ★）`

- **跑 ③ 之后**：`TestDocsSnapshot*` 全绿（★ 实测 11.8s ★）。
- **顺序不可颠倒**：生成器按**已提交的 git 历史**取 SHA ⇒ 必须在 `git commit -m "落 L432 补丁集"` **之后**再跑；提交前跑会记下旧 SHA，仍然陈旧。

★ ⇒ ★★★ **⇒ 而「★ 落 main 之后 ★」的收益（★ 本轮实测四次 ★）★★★**：★★

★ ★★ **闸门基线 ＝ `merge-base(HEAD, origin/main)` ⇒ ★ 补丁合入 `origin/main` 之后、★ 基线自然前移** ⇒ ⇒ ★★ **⇒ 基线红清单自动收缩 ⇒ ⇒ ★★ **零新增豁免认领** ★★ ★★

★ ★★ **★ 而本轮实测的四次对照（★ 同一棵补丁树、★ 只改 `BASE_REF` 与 `HEAD` ★）★★：

| 场景（★ `BASE_REF` ／ `HEAD` ★） | ★ 选中的包 ★ | ★ 闸门读数 ★ | ★ 它证明了什么 ★ |
|---|---|---|---|
| ★ 基线＝**未含补丁**的 `origin/main` ／ HEAD 含补丁 | ★ diff 触及的包（★ 含 `installer` ★）★ | ★ ★★ **FAIL ⇒ 拒绝上线**（★ 拦路＝量具门 ★）★★ | ★ ★★ **★ 不先落补丁 ⇒ 闸门拒绝上线 ★** ★★ |
| ★ 基线＝**未含补丁**的 `origin/main` ／ HEAD 含补丁（★ 另一轮、★ 三处修复已修 ★）★ | ★ diff 触及的包 ★ | ★ ★★ **FAIL**（★ 但 `installer` 两包**全绿**、★ `startup` 全绿 ★）★★ | ★ ★★ **★ 补丁本身零编译错、★ 唯一拦路的红属**基线** ★★ ★★ |
| ★ 基线＝**含补丁**（★ 模拟已合入 main ★）／ HEAD 含补丁 ＋ 合法触发改动（★ diff 非空 ★）★ | ★ diff 触及的包（★ `./internal/contextbudget` ★）★ | ★ ★★ **PASS：「闸门通过：./internal/contextbudget 全绿」★★ ★★ | ★ ★★ **★ 落 main 后基线前移 ⇒ 闸门通过、★ 零新增认领 ★** ★★ |
| ★ 基线＝补丁自身 ／ HEAD 含补丁 | ★ **回落核心包清单**（★ diff 为空 ★）★ | ★ PASS（★ 8 包全绿 ★）★ | ★ ★★ **★ 但它**没跑**补丁触及的包 ⇒ **不能**当「补丁安全」的证据 ★** ★★ |

⇒ ⇒ ★★ **⇒ 结论：★ 「★ 先落补丁、★ 再部署 ★」是**唯一**的零豁免路径** ★★（★ **不是**「直接部署」★★）★ —— ★ 场景①证明「不先落 ⇒ 拒绝上线」★ ★ 场景②证明「补丁本身零编译错、installer 三包全绿」★ ★ 场景③证明「落 main 后基线前移 ⇒ 闸门通过、零新增认领」★★ ★★

## 四、★ 落完之后**仍然**坏的东西（★ 别把「门全绿」读成「功能全好」★）★★

★ ★★ **admin 面的写入面（★ 9 个端点 ★）仍然坏**：★★

- ★ 落 1015 之后、★ `admin/subscription_plans.go:512` 的 INSERT **仍会 23502**（★ 它只写 admin 那 14 列、★ 不写在役表那 5 个 NOT NULL 列 ★）；
- ★ ⇒ ★★ **修法已实测到可拍板的粒度**（★ 211 真库、★ 事务内 ＋ ROLLBACK、★ 零生产写 ★）★★：
  - ★ **丙方案（★ admin 侧补齐 5 列 ★）** ⇒ ★ **可用**（★ 两条 INSERT 成功、★ 现网 3 行逐字未变、★ 无 UNIQUE 冲突 ★）★ ★★ 且 `maas/marketing_admin.go#PlanUpsert` 已有同款先例 ★★；
  - ★ **甲方案（★ 给 NOT NULL 列加默认值 ★）** ⇒ **不可用**（★ 第二条 INSERT 必撞 UNIQUE ★）；
  - ★ **乙方案（★ `code` 改生成列 ★）** ⇒ **不可用**（★ 会改写现网 3 行的 `code` ★）；
- ★ ⇒ ★★ **⇒ 三个语义点待 owner 定**：★ ① `tier` ← 从 `code` 前缀派生（★ 现网 3 行已证明该对应关系成立 ★）② `monthly_credits` ← **积分额、★ 与 `monthly_quota` 是两个独立的量**（★ 真库三行读数证明不成比例 ★）★ **且 admin 请求体里没有它** ③ `name` ← 取 `display_name` 的哪种语言；
- ★ ⇒ ★★ **⇒ 而「合并 or 不合并」的两个选项**也都实测可行**（★ 「不合并」只需两侧各加一个筛选条件、★ 双向隔离真库实测成立 ★）★★

★ ⇒ ★★ **★ 详见 `docs/audit/2026-12/2026-12-15-L432-node_probe闸瞬时永久分族-实现与遗留项定性订正.md` 的 §5.3「本轮续」三小节 ★★ ★★
