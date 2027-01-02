# llm-gateway-go Makefile
#
# 日常开发与 CI 流水线的入口。包含三类目标：
#   1. test - 单元/集成测试
#   2. build - 编译（包含新模块 cmd/sessionforensics）
#   3. lint - 静态检查
#   4. sessionforensics-* - 会话调试专项工具
#
# Usage:
#   make test                    # 全量单元测试（跟 CI 等价）
#   make test-short              # 短模式，跳过慢测试
#   make test-sessionforensics   # 仅 sessionforensics（含真实生产数据回放）
#   make build                   # 编译 + 产出 binaries
#   make lint                    # golangci-lint run
#   make sessionforensics-download ID=gw_xxx  # 从生产 admin 下载会话

GO ?= go
GOFLAGS ?= -trimpath
BIN_DIR := bin

# ─────────────────────────────────────────────────────────────────────────
# ★ 2026-11-09：**门文件数实时取，绝不写死**。
#
#   ★ 起因：本文件此前把「166 个门文件」写死在**两处**（一行注释 + 一行
#     `##` 帮助文本）⇒ ⇒ 实测当日已是 **180** ⇒ ★★ 写死的数字**不会自己过期**。
#   ★★ 而本仓**自己**已经判过这个死（r1050 轮，2026-10-30，§7.3 与 lesson #8）：
#     「**注释里的读数漂移**在结构上无法被自动发现 ⇒ 最好的修法不是「定期回填」
#      而是「**让数字不可能过期**」⇒ ★ 把 `guards-sync.sh` 那句 `echo "它有 94
#      个门文件"` 改成 `find` **实时数** ⇒ ★ **数字从此不可能过期**」。
#   ⇒ ★★ r1050 轮**只**修了 `scripts/checks/guards-sync.sh`（运行期 echo），
#     **漏了**本文件这两处 ⇒ ⇒ 本轮补齐，且用**同一套办法**（实时数）而不是
#     「把 166 改成 180」（★ 回填一次就会再过期一次）。
#
#   ★ `##` 帮助文本是**面向人的输出**（`make help` 可见）⇒ ★★ r1050 lesson #9：
#     「注释假话与运行期假话，价钱不同 ⇒ **活的假话比注释假话更贵**」
#     ⇒ ⇒ 所以下面用 `@URSMCK_GATE_COUNT@` 占位符 + `make help` 里的 `sed`
#     **实时替换** ⇒ ⇒ `make help` 打印的门文件数**永远是真的**。
#
#   ★ 口径：门文件 = `scripts/ursmcheck/` 下的 `*_test.go`（与
#     `scripts/checks/guards-sync.sh:55` 的实时数**同一口径** ⇒ 两处数字同源）。
#     ★ 实测该目录下**无**非测试 `.go` 文件 ⇒ 两种口径当前都等于 180。
# ─────────────────────────────────────────────────────────────────────────
URSMCHECK_GATE_COUNT := $(shell find scripts/ursmcheck -maxdepth 1 -name '*_test.go' -type f 2>/dev/null | wc -l | tr -d ' ')

# 把 /tmp/session_export/sessions 设进 ABS_SESSIONS_DIR 以便真实数据回放
ABS_SESSIONS_DIR ?= $(CURDIR)/tests/session_replay/sessions

# ── Default target ────────────────────────────────────────────────────────
.DEFAULT_GOAL := help

.PHONY: help
help: ## 显示帮助
	@grep -hE '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | \
	  sed 's|@URSMCK_GATE_COUNT@|$(URSMCHECK_GATE_COUNT)|g' | \
	  awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-26s\033[0m %s\n", $$1, $$2}'

# ── 测试 ──────────────────────────────────────────────────────────────────

CORE_GO_PACKAGES := ./internal/ir ./domains/dispatch ./domains/streaming/...

.PHONY: test
test: test-plugin-runtime-modules ## 全量单元测试（CI 默认入口）
	$(GO) test ./... -count=1 -timeout=3600s

.PHONY: test-plugin-runtime-modules
test-plugin-runtime-modules: ## 验证独立运行时模块和生产接入
	@set -e; for module in config discovery eventbus ipc reconciler supervisor; do \
		(cd plugin-runtime/$$module && $(GO) test -count=1 ./... && $(GO) vet ./...); \
	done
	$(GO) test -count=1 ./plugin-runtime/controller ./cmd/gateway -run 'TestController|TestPluginController|TestConfigManaged'
# ★★ 2026-11-09 r1050 轮复核：本 target 的每包预算 **300s → 1800s**。
#   ★ 起因（★ 实测 + 推理）：★ 本 target 跑的是 `go test ./...` ⇒ ★★ **它包含
#   ★★ `./scripts/ursmcheck`**（★ 慢门那 180 个门文件所在包）⇒ ★★★ 而该包实测
#   ★★★ **1122.817s**（★ r1050 轮 run2，★ HEAD 5a4150440，★ 低负载档）⇒ ★★★
#   ★★★ **⇒ 300s 的预算对它必然腰斩** ⇒ ★★★ **本 target 一直是红的**（★ 红在
#   ★★★ `panic: test timed out`，★ 不是判据红）。
#   ★★★ 而**官方门 `verify.sh` 的全量腿早就是 `-timeout=1800s`**（★ r1044 轮
#   ★★★ 把它从 900s 提到 1800s）⇒ ★★★★ **⇒ 同一批包在两个入口上预算不同
#   ★★★★ ⇒ 正是本轮新立通用式「同一道门在不同通道上有不同预算」⇒ ⇒ ★★ 必须同档**。
#   ⚠ 提高的仍只是**每包**预算，不是总时长（★ 各包并行 ⇒ 墙钟由最慢的包决定）。
#
# ★★ 2026-11-13（全面审计v3 53 增量移交轮）：1800s → **3600s**。
#   ★ 起因（★ 新实测，全在**冷构建图**上）：★ 掏空门（tsv_hollowout_gate）为每个
#   ★★ 读方包**现编译**测试二进制（隔离 GOCACHE ⇒ 用户缓存帮不上忙）⇒ 树一变
#   ★★（合并 23 笔）⇒ 单门就 **36min+**（★ Slice-2 轮三跑实证：30m 全量撞死 /
#   ★★ 45m×2 单包通过）⇒ ⇒ **1800s 在冷图上必然腰斩**（腰斩 = alarm panic ⇒
#   ★★ defer 不执行 ⇒ 台账静默留空 —— R87 为此建了自愈，但**预算给足仍是第一道防线**）。
#   ★★ 按 r1050 的同一条规则（预算 = 最慢包的实际代价）三处同档：
#   ★★ `make test` / `verify.sh` 全量腿 / `make guards-ursmcheck` —— 一处改三处不改
#   ★★ ⇒ 慢门与官方门会给出不同结论（r1050 通用式）。
#   ⚠★ 2026-11-13 拆通道轮终态：7200s → **3600s**。当日三起悬崖
#   ⚠★ （solo 25m panic / 满套件 3600s 杀掏空门于 51m15s / 满套件 7200s 杀掏空门于
#   ⚠★ 1h50m32s）⇒ §648 翻转条件触发 ⇒ 掏空门家族拆 `guards-hollowout` 专用通道
#   ⚠★ （`ursmhollowout` build tag，14400s 预算）⇒ 本通道不再包含那个
#   ⚠★ 「最坏情形越过任何固定预算」的门 ⇒ 回 3600s（ursmcheck 静态门 ≈900-1100s ⇒ 3x 余量）。
#   ⚠ 3600s 覆盖 45m 实证上界 + 余量；**不是**「调大阈值让检测变松」——
#   ⚠ 超时是 harness 杀开关，它只会让健康但慢的包不被腰斩。
#   ⚠ 裸跑 `go test ./...`（默认 600s/包）对 ursmcheck 恒为超时伪影 —— 判读时
#   ⚠ 先看 FAIL 行时长是否 ≈600s（53 增量登记的判读法），全量请走本 target。
#   ⚠ 2026-11-13 实测补第三维度：并行会话同 checkout 的 solo 掏空跑 25m 预算
#   ⚠ panic（1500.707s）＝25m 不够的实锤；并发下全包 2400s 实测 user CPU 仅 234s
#   ⚠ ⇒ 95% 在等整仓掏空锁与 CPU 排队 ⇒ 预算上界 = 自身一轮 + 锁排队(≤15min) + 冷图编译。

.PHONY: test-short
test-short: ## 短模式，跳过 -short=false 的测试（scripts/ursmcheck 静态门包已超出本通道预算，走 guards-ursmcheck / verify.sh）
	$(GO) test $$( $(GO) list ./... | grep -v '^github.com/kaixuan/llm-gateway-go/scripts/ursmcheck$$' ) -count=1 -short -timeout=1800s
# ★★ 2026-11-09 r1050 轮复核：**本 target 的每包预算 120s → 1800s**（★ 与 `test` /
#   ★ `guards` / `guards-fast` / `.githooks/pre-push` **五处同档** ⇒ ★★ 见 `guards`
#   ★★ target 上方那段预算依据）。
#   ★ 起因（★ 实测）：★ 本轮跑 `make test-short` ⇒ ★★★ **`admin` FAIL 120.552s**，
#   ★★★ 日志是 `panic: test timed out after 2m0s` ⇒ ★★★★ **又是腰斩、不是判据红**
#   ★★★ ⇒ ★★★ **⇒ 这是同一个预算失配的载体之一** ⇒ ⇒ ★★ 必须一起改。
#   ★★ **它不是「短模式所以一定快」**：★ `-short` 只跳过显式声明 `testing.Short()` 的用例；
#   ★★ 而 `internal/sqlguard` **一个 `testing.Short()` 都没有**（★ 实测 grep 零命中）
#   ★★ ⇒ ★★ **它在 `-short` 通道里照样要跑满 ~269s** ⇒ ⇒ ★★ **「短」是作者的意图，
#   ★★ 不是包的实际代价** ⇒ ★★ **预算必须按实际代价定**。
#   ★★ **为什么定 1800s 而不是 600s**：★ 本通道虽排除了 `scripts/ursmcheck`，★ 但
#   ★★ **它含 `admin`**（★ 481 个测试文件）⇒ ★★ 而 `admin` 在**慢门**里就是按
#   ★★ **1800s** 预算的 ⇒ ★★★★ **同一个包在两条通道上必须是同一个预算** ⇒ ★★★
#   ★★★ （★ 本轮 600s 那一次在**极端负载**（load 371）下仍被腰斩于 601.588s，
#   ★★★ ★ 腰斩点定位到单个重测试 `TestEveryV1ReaderIsAnalyzedByExtractor`（已跑 2m50s）
#   ★★★ ★ ⇒ ★★★ **⇒ 600s 在争用机器上并不够 ⇒ 直接对齐慢门的 1800s**）。
#   ★★ 另有既存登记（★ `LESSONS.md` §611 记「admin ~104s vs 120s 只剩 16s 余量」）
#   ★★ ⇒ ★★★ **该登记已过期**：★ 本轮实测 admin 在慢门里需 **162.700s**、在本通道
#   ★★★ 里被腰斩于 120.552s ⇒ ★★★ **⇒ 「余量 16s」的说法必须作废**。

# ── 审计守卫（R69）────────────────────────────────────────────────────
#
# 这些包是**静态审计门**，不是普通单元测试：它们在真实 DB / 供应商都不可用
# 的情况下也必须能跑（实测四个合计约 6s，无任何外部依赖），因此可以被放进
# pre-push 这类每次都执行的路径。
#
# R69 的发现：它们此前**没有被任何强制路径执行**——pre-push 的 Go 测试是
# opt-in（RUN_GO_TESTS=1）且只跑 licensing + envinjector，CI 各 workflow
# 也没有覆盖。于是「守卫」当时只是文档，不是门。
#
# 维护纪律：新增审计守卫包时必须同时登记到 GUARD_PACKAGES。`guards-sync`
# 门会检查有没有漏登记——否则「加了个守卫但没人跑」会再次悄悄发生。
# 单行定义：scripts/checks/guards-sync.sh 用 sed 取这一行，多行续行会让它
# 只读到前半段（这正是本脚本第一次跑就误报的原因）。
# R89-DY（211 号）：补登记 ./sql/schema。
#
# ★ 2026-10-24 magpie 对齐轮补登记 5 个包（实测撞到「门写了没人跑」）：
#   ./internal/rewrite ./internal/routeorder ./internal/requestobserver
#   ./domains/credential ./domains/authentication ./domains/ursm/v2
#   —— 这五个包的契约门（magpie 对齐轮新增）**原先一个都不在表里**
#   ⇒ CI 的 `make guards` 从不执行它们 ⇒「门是绿的」在 CI 上是空转。
#   ⇒ 判据见 scripts/ursmcheck/audit_guard_registration_test.go：
#      **门文件自己声明**（文件头 `AUDIT-GUARD:`）⇒ 其所在包必须被登记。
#   ⇒ 实测（干净环境，无 DB/Redis）：五包全绿，合计 15.7s（每包远低于 120s 上限）。
#   ⇒ 前三个包名不以 guard 结尾 ⇒ guards-sync.sh 的命名检查会**告警**（不拦），
#      那是因为它们是**契约包**（被生产代码引用）而不是守卫包。
#
# ★ 2026-10-24 P2-2 再补 3 个包：./internal/extpointledger（扩展点台账）、
#   ./domains/hooks/response（响应拦截链 —— 台账的接线证明在那儿）、
#   与 ./middleware（主链记账 —— 口径门在那儿）。
#   ⇒ 实测（干净环境）：0.4s / 0.9s / 0.9s，绿。
#   ⚠ ★ **admin 包故意不进本快门**：★ 它的测试套件有 **481 个测试文件**且大量
#   ★ 触碰 DB/集成路径（★ 实测 `admin/*_test.go` 里命中 redis/sql.Open/
#   ★ testcontainers/integration 的有数十个）⇒ ⇒ **CI 的 Linux 4 核容器里直接跑
#   ★ 它有外部依赖风险** ⇒ ⇒ 它的门**故意不带** `AUDIT-GUARD` 标记（主要判据放在
#   ★ internal/extpointledger 与 scripts/ursmcheck）。
#   ⚠ ★ **2026-11-09 r1050 轮复核更正**：★ 这条登记原先的理由是「实测 65.8s 逼近
#   ★ `-timeout=120s`」⇒ ★★★ **而快门预算本轮已提到 600s** ⇒ ★★★ **原理由已失效**
#   ★★★ （★ 600s 下 65.8s 有 ~9x 余量 ⇒ **根本不是超时问题了**）⇒ ★★★ **但结论
#   ★★★ 不变、理由换了**：★ **换成「有外部依赖」这条更强、与预算无关的理由** ⇒
#   ★★★ **登记不放进「因预算而排除」那一类**（★ 那类会随预算变化而失效 ⇒ ★★★
#   ★★★ **写下来的理由会过期，而结论被继承** ⇒ ★★★ 这正是「数字/理由不可能过期」
#   ★★★ 的同款问题）。
#   ★ ★ 注：admin 并**不是**没人跑 ⇒ ★ 它登记在 `GUARD_PACKAGES_SLOW`（★ 1800s
#   ★ 预算）⇒ ★ `make guards` 的 `guards-ursmcheck` 会跑它（★ 本轮慢门实测
#   ★ admin **162.700s**）⇒ ★★ **排除的只是「进 CI 快门」，不是「执行」**。
#
# 为什么要补：这个包里的门（208 号 storage_reclaim_guard_test.go、209/210 号
# handrun_sql_inventory_test.go、objects_registry_test.go）在**任何 CI job 里都不会跑** ——
#   ① `make guards` 只跑本行登记的包，而本行原先只有 ./internal/*；
#   ② 仓库里**没有**任何 workflow 跑裸 `go test ./...`；
#   ③ 唯一跑全仓的是 integration job 的 `go test -tags=integration ./...`，而它的
#      包清单是用「有 integration-tagged 测试文件」做集合差**推导**出来的
#      （integration-testcontainers-ci.yml:210-218 写明了推导规则）⇒ 按构造就排除了
#      没有 integration 标签的 ./sql/schema。
# ⇒ 四个门只在本机 `go test ./sql/schema` 时才跑过；**兜底机制存在却不在任何流水线上**。
# 本机实测（含 -count=1 -timeout=120s，与 make guards 同一预算）：sql/schema 25.3s、
# 全 11 包墙钟 27s ⇒ `-timeout` 是**每个测试二进制**各自计时，25s 远低于 120s。
# ⚠️ scripts/checks/guards-sync.sh 用 `grep '^\./internal/'` 过滤已登记项，
#   所以加这一条**不会**让 guards-sync 误判。
# R89-EH（218 号）：补登记 ./internal/ingressguard。
# 为什么不直接给 domains/streaming 加门：它全量测试实测 ok 106.471s（墙钟 110s），
# 而本 target 是 -timeout=120s ⇒ 余量只有 13.5s，而 sql/schema 同机已在 25s~83s
# 之间波动（216 号）⇒ 登记它等于给 CI 埋一个「只在慢机器上炸」的雷。
# ingressguard 刻意**不导入** domains/streaming，只做静态文本判据，实测 0.4~0.7s。
# ⚠️ 本条**必须**登记：guards-sync.sh 是按磁盘上 `find internal -name '*guard'`
#   **发现式**枚举的（CI 的 audit-guards-ci.yml 第 87 步会跑它）⇒ 漏登记直接让 CI 转红。
# R89-EJ（219 号）：补登记 ./internal/healthstateguard。
# 它钉住「admin 恢复入口的状态层覆盖」：DB 四张表 + 路由缓存 + key 缓存 +
# key rotator + 进程内熔断器/fpslot + URSM v2，共 9 层，逐层必须表态。
# 存在理由：219 号查出「按供应商批量修复」入口只清 DB 侧、不清进程/Redis 侧，
# 却照样返回 HTTP 200 与「已恢复」语义（待裁决 85）。
# ⚠️ 同样**必须**登记：guards-sync.sh 按磁盘 `find internal -name '*guard'`
#   **发现式**枚举 ⇒ 漏登记直接让 CI 转红。
# ★★★ 2026-10-22 12h 审计轮：补登 **3 个从未被执行**的守卫包。
#
#   internal/clockguard（R68 轮：判别型下界「已分析、未实测」的余量棘轮门）
#   internal/stopguard （R71 轮：关闭序列永久卡死 ⇒ 僵尸进程）
#   internal/testguard （R87 轮：破坏性腿 × 目标库守卫线）
#
#   这三个包**在磁盘上存在**（最早的已存在数日），却**从未写进 GUARD_PACKAGES**
#   ⇒ ⇒ `make guards` 从不执行它们 ⇒ **CI 从未跑过这三道门**。
#   ⇒ ⇒ 更糟：`scripts/checks/guards-sync.sh`（CI 的第 1 步，无 continue-on-error）
#   因此**一直是红的** ⇒ 整个 audit-guards-ci 专用 job 一直是失败的
#   ⇒ ⇒ 仓库里一直没有任何人真正看到过绿色的审计门。
#   ⇒ ⇒ 这是本轮挖到的最刺眼的一条**流程闭环**断裂：**门写了、没接线，
#      而接线的那道门自己也是红的 ⇒ 没人发现。**
# ★★★ 2026-10-28（R175 轮）★★ 补登 **`./sql/migrations/startup`**。
#
#   背景：★ 该包有 **~160 个迁移契约测试文件**（migration_NNN_test.go 一族），
#   ★ 而它此前**不在** GUARD_PACKAGES / GUARD_PACKAGES_SLOW **任何一栏** ⇒
#   ⇒ `make guards-fast`（★ CI 的 audit-guards job 跑的就是它）**从不执行它** ⇒
#   ⇒ **本轮新增的 914 门（10 道断言）在 CI 上一次都不会跑** ⇒
#   ⇒ ★★ **「一门没人跑的守卫是文档，不是门」**（★ 本文件上方 R69 的判词，★ 原话）。
#
#   ★ 为什么此前一直没人发现：★ 仓内**有**一道门在管这件事
#   （scripts/ursmcheck/audit_guard_registration_test.go，★ 「门写了却没人跑 ⇒ CI 红」）
#   —— ★ 但它的判据是**显式标记**：★ 门文件自己声明 `AUDIT-GUARD:` ⇒
#   ⇒ **它所在的包必须被登记进 GUARD_PACKAGES / GUARD_PACKAGES_SLOW** ⇒
#   ⇒ ★★ 未经声明的门**连「我该被登记」这件事都不知道** ⇒ ⇒ 只能靠**人**发现。
#
#   ★ 本轮处置（两处缺一不可）：★ ① 门文件头加 `AUDIT-GUARD:` 声明；
#   ★ ② 此处补登该包 ⇒ ★★ 让那句承诺**可被机器验证**。
#
#   ★ 成本：★ 本地实测该包 **11.5s** 全绿 ⇒ ★ 在快门 120s/包的预算内 ⇒ ★ **净收益**。
# ★★★ 2026-11-30 双周审计轮：★ 新登记 **./internal/lineanchorguard**（★ 复合锚行号锚门）★★★
#
#   ★ **为什么这道门必须在 Go 侧（★ 而不只是改前端那道 vitest 门）★★：
#     · 本仓远端是 **codeup** ⇒ ★ **唯一在跑的载体**是 `.workflow/main-verify.yml`
#       ⇒ ★ 该载体里**没有 node** ⇒ ★ ⇒ **前端侧的 vitest 门在 CI 上一次都没跑过**
#       ⇒ ⇒ 「门是绿的」在 CI 上是**空转**（★ 同 L202 轮那条纪律：
#       ★ **读数必须来自在跑的载体**，★ 否则它只是一段本地日志）。
#     · ⇒ ★★ 所以同口径的门必须有一份**在载体上真跑**的实现 ★★
#       ⇒ ★ 本包就是那一份（★ `go test $(GUARD_PACKAGES)` ⇒ 进 `guards-fast` ⇒ 进载体）。
#   ★ **这道门判什么**：★ 前端注释里的「Go 行号锚」★ **主锚是符号（复合锚）**、
#     ★ **行号降级为提示** ⇒ ★ ⇒ 上游合并推大 Go 文件**不再产生红灯**
#     ⇒ ⇒ 旧口径那笔「每次合并都要人工逐条订正」的债（★ 账本一度 56 条）**从根上消失**。
#   ★ **零外部依赖**（★ 纯 Go、★ 只读文件、★ 不连库）⇒ ★ 进快门不增预算压力。
# ★★★ 2026-12-01 12h 审计轮：★ 新登记 **./cmd/tools/anchor-backfill**（★ 补锚器的「静默失败」门 ★）★★★
#
#   ★ **为什么必须登记（★ 否则这批判据在 CI 上是死的 ★）**：
#     · 本仓唯一在跑的载体是 `.workflow/main-verify.yml` ⇒ ★ 它跑的是 `make guards-fast`
#       ⇒ ★ 而 `guards-fast` ＝ `go test $(GUARD_PACKAGES)` ⇒ ★
#       ⇒ ★ **没登记的包，它的测试在 CI 上一次都没跑过**（★ 同 R69 那条判词：
#         ★ **一门没人跑的守卫是文档，不是门** ★）。
#     · ★ 本轮给补锚器加的判据（★ 「跳过的编辑必须被计数」＋ ★ 「`--route=R1/R2/R3`
#       必须真的跑阶段 ②」★）**若不登记** ⇒ ★ 它们只在本地跑 ⇒ ★ **在载体上是空转** ★。
#   ★ **成本**：★ 本地实测该包 **0.4s** 全绿 ⇒ ★ 远在快门 120s/包的预算内 ⇒ ★ **净收益**。
#   ★ **无副作用**：★ 判据全部用 `t.TempDir()` 造夹具 ⇒ ★ **不写仓内任何文件** ★。
# ★★ 2026-12-01 L235 轮：★ 补登记 `./internal/vitestfastguard`（★ 前端 vitest 快门子集 ★）
#
#   ★ 这道门管的是**审计档 §6.3 三件套的第 ② 件**：「守清单」——
#     断言 `web/vitest.fast-gate.include.txt` ＋ `web-mobile/vitest.fast-gate.include.txt`
#     **== 规则（`internal/vitestfastguard`）当前算出的集合** ★
#   ★ 为什么它必须在**快门**（★ 而不是慢门 `scripts/ursmcheck` ★）：
#     ★ 本仓唯一在跑的载体 `.workflow/main-verify.yml` 跑的是 **`make guards-fast`** ★
#     ⇒ ⇒ 门若只落在慢门 ⇒ ⇒ **载体上永远跑不到** ⇒ ⇒ 清单腐化无人知 ★
#     ⇒ ⇒ 「门写了却没人跑」＝「门是文档，不是门」⇒ ⇒ 进快门 ★
#   ★ 成本：★ 实测 **0.9–5.1s**（★ 扫 649 个测试文件 + 读清单 + 比对 ★）⇒ 远在快门预算内 ★
#   ★ 无副作用：★ 判据只读扫描；★ 只有 `-vitest-fast-gate-update` 才写清单 ★
#
# ★★ 2026-12-21 L455／第 324 轮：★ 补登记 `./domains/nodestatecache` ★★
#
#   ★ 为什么补登记（R4 遗留的由来）★
#   —— 该包有 **1629 行测试**（14 个测试文件），其中含两个**性能门**：
#      · TestSelectP99Under1ms（UT-NS-12）：4096 次采样、p99 < 1ms
#      · TestSelectAllocationsBounded（UT-NS-12b）：≤ 6 allocs/op
#   —— 而它此前**不在任何一栏** ⇒ ⇒ `make guards` / `make guards-fast`
#      **从不执行它** ⇒ ⇒ 「1629 行测试在 CI 里从不跑」
#      ⇒ ★ 这是「门写了却没人跑」的老形态（与 internal/* 的登记门同源）。
#
#   ★ 为什么它**不进快门**而是进**慢门**（GUARD_PACKAGES_SLOW）★
#   —— ★ **P99 性能门对宿主负载敏感** ⇒ ★ 进快门就等于把「宿主当时忙不忙」
#      变成 CI 的**随机失败源** ⇒ ★ 那不是门，是定时炸弹。
#   —— 实测证据（LESSONS.md:3187 / :18469）：★ 同一份代码上 p99 读数漂移
#      **3.97ms → 34.79ms**（8.8 倍），而 p50 恒为 ~60–66µs
#      ⇒ 归因是**宿主调度延迟**（慢样本 CPU 仅占墙钟 1%），不是计算变慢。
#   —— ⇒ **口径定为**：★ 性能门**只在慢门跑**（3600s 预算、专机/低负载时段）★
#      ⇒ ⇒ 它的红是「真性能退化」，不是「当时机器忙」。
#   —— ★ 而它的**功能门**（bitmap / registry / selector / reconcile / stats …）
#      全部是纯内存、毫秒级 ⇒ ★ 与宿主负载无关 ⇒ ★ 本就该随时跑。
#      ⇒ ★ **拆开**：功能门进快门（新增一个包别名），性能门留在慢门。
#
#   ★ 拆分的做法 ★
#   —— `go test` 支持 `-run` 正则 ⇒ ★ 用 `-run` 把性能门**排除**在快门外 ★
#   —— ⇒ 快门跑 `./domains/nodestatecache -run '^Test'`？★ 不行：
#      那会把性能门也跑上（它也叫 Test*）⇒ ★ 必须**按名字精确排除**。
#   —— ⇒ 本仓已有的做法是**用 build tag / 环境变量**跳过性能门 ⇒
#      ★ 而该包的性能门**已经**有 skip 条件：
#      `if testing.Short() || raceEnabled { t.Skip(...) }` ★
#      ⇒ ⇒ ★ **快门用 `-short`** ⇒ 性能门自动 skip ⇒ 功能门照跑 ★
#      ⇒ ⇒ ★ 慢门**不带** `-short` ⇒ 性能门照跑 ★
#
#   ★ 结论 ★
#   —— `./domains/nodestatecache` 进 **GUARD_PACKAGES_SLOW**（3600s 预算）
#   —— 快门**暂不**纳入（性能门与快门的宿主负载口径冲突）
#   —— ★ 但功能门要随时跑 ⇒ ★ 单独给一条**只跑功能门**的快门腿 ★
#     （见下方 `nodestatecache-fast` target：`-short` ⇒ 性能门自动 skip）
#
# ★★ 2026-12-21 L456／第 325 轮：★ 补登记 `./domains/ursm/v2` ★★
#
#   ★ 为什么补登记 ★
#   —— 方案《会话优化v4/分层端会话续接设计.md:733》给 T10（`domains/nodestatecache`
#      接线）写的前置门禁原文是：「必须先通过 **P0 的 URSM Ready/Redis failure
#      contract 测试**；在 mirror-first 矛盾修复前不得接入生产路由。」
#   —— ★ 该契约的**代码**已由 2026-08-18 的 §14.3 双齿轮契约落地
#      （`manager.go:463-484`：目标档＝全镜像命中前先 PING 验证 Redis 可达、
#      不可达则**保护性拒绝**；宽限档＝软 TTL 内可降级只读）
#   —— ★★ 但**此前没有任何测试钉住它** ★★ ⇒ ⇒ ★ 一旦有人把「保护性拒绝」
#      改回 fail-open（★ **正是 P0-1 那个缺陷形态** ★），现有门**全绿** ★
#   —— ★ 本轮补 `domains/ursm/v2/manager_mirror_gear_contract_test.go`（4 条）
#      把这道契约钉住（★ 负控实测：撤掉 PING 验证 ⇒ 立刻判红 ★）
#
#   ★ 为什么它进**快门** ★
#   —— 该包**无性能门**（★ 无 p99/alloc 上界类断言、★ 无 `testing.Short()` 跳过条件 ★）
#      ⇒ ★ 与宿主负载无关 ⇒ ★ 与 nodestatecache 的情形**不同**（★ 那个是性能门进慢门 ★）
#   —— 实测该包 **6.17s**（★ 快门预算 600s、★ 单二进制 600s ★）⇒ ★ 远在预算内 ★
#   —— ★ **不进快门 ⇒ 这道契约门在 CI 载体（`.workflow/main-verify.yml` 跑
#      `make guards-fast`）上永远跑不到** ⇒ ⇒ **门是文档，不是门** ★
#
GUARD_PACKAGES := ./internal/lineanchorguard ./internal/frontendcacheguard ./internal/frontendcontractguard ./internal/frontendrequestguard ./internal/frontendinflightguard ./internal/sessionid ./internal/rowsguard ./internal/errdiscard ./internal/dbrows ./internal/jsoncol ./internal/paramguard ./internal/sqlguard ./internal/sqlreadguard ./internal/metricguard ./internal/partguard ./internal/routeguard ./internal/ingressguard ./internal/healthstateguard ./internal/billguard ./internal/jsonbguard ./internal/clockguard ./internal/stopguard ./internal/testguard ./sql/schema ./sql/migrations/startup ./internal/rewrite ./internal/routeorder ./internal/requestobserver ./domains/credential ./domains/authentication ./internal/extpointledger ./domains/hooks/response ./middleware ./cmd/tools/anchor-backfill ./internal/vitestfastguard ./internal/navcountguard ./internal/stdlibguard

# ★★★ 2026-10-22 12h 审计轮：./scripts/ursmcheck 此前**不在任何强制执行路径**上。
#
#   它有一批门文件（CJK 变量名棘轮、R75 巡检基线快路门、pipefail 台账门、
#   cron 注册门、投递门、变更点门…）⇒ 这些门在 CI 上**一次都没跑过**。
#   ⇒ 一门没人跑的守卫是文档，不是门（这正是本文件上方 R69 的判词）。
#   ⇒ 单独一个 target：它比主门慢一个量级（实测 ~5~6 分钟 vs 主门 120s 上限），
#     挂在 `guards` 的依赖里 ⇒ CI 现有的 `make guards` 一步自动覆盖它，
#     不需要改 workflow。
#   ⇒ 登记进 GUARD_PACKAGES_SLOW ⇒ scripts/checks/guards-sync.sh 的双向检查
#     同样覆盖它（漏登记/登记错了会红）。
# ★★ 2026-10-30 r1050 轮：**「94 个」是 2026-10-22 那轮的历史读数**（★ 当时确实
#   是 94 个）⇒ ★★ **它早已不是当前值**：★ 当时实测 `scripts/ursmcheck/*.go`
#   = 165 个（★ 磁盘与 `git ls-files` 逐项一致 ⇒ 口径确定）⇒ ★★ **2026-11-09 再量
#   ★★ 已是 180 个** ⇒ ★★★ **⇒ 这条注释就是「写死的读数会漂」的活样本** ⇒
#   ★★★ **★ 故本文件里不再复述当前值**（★ 当前值由 `scripts/checks/guards-sync.sh`
#   ★★★ 的 `find` **实时数**给出 ⇒ ★★★ **不可能过期** ⇒ ★★ 每次要数就跑它）。
#   ⇒ ★★★ 2026-11-09 补（并行会话各自独立收敛到同一结论 ⇒ 记此以免后人重复推演）：
#     ★ 上游把「165」手改成「166」⇒ ★★ 而当时的真值是 **180** ⇒ ★★★ **写死的数字必漂**
#     ★★★ （★ 手改的那个数**当场就是错的** ⇒ ★★ 比不改更坏：★ 它看起来是「核对过的」）。
#     ★ 本仓另有一路独立做法：★ **在 Makefile 内部自己实时取**（文件头的
#     ★ `URSMCHECK_GATE_COUNT` ⇒ `$(shell find …)`）⇒ ★★ 于是 `make help` 打印的
#     ★★ 门文件数**永远是活的**（★ 2026-11-09 实测：加删一个门文件 ⇒ 181/180 互变）
#     ★★ ⇒ ★★ 两个实时源（guards-sync.sh 的 find + 本文件的 $(shell)）**口径同源**
#     ★★ ⇒ ★★ 互相印证。
#   ⇒ ★★ **同一个 165 与 r1049 轮的「165」是不同集合**：★ 那 165 指
#   ★ 「调用编译型 go 子命令的 `.sh`/`.py` 脚本数」，★ 这 165 指「门文件数」
#   ⇒ ★★ **撞号不是同一件事** ⇒ ★★ 引用时必须写清口径，否则会互串。
# ★★★ 2026-10-24 magpie 对齐轮 §3.17：**补登记 `./admin`**（P2-2 薄壳门所在包）。
#
#   为什么此前不登记：★ 原判断是「admin 套件 65.8s ⇒ 逼近快门 120s 上限 ⇒
#   拖进来会把 CI 拖到超时」。那个顾虑**仍然成立** ⇒ 所以进**慢门**（900s）。
#
#   ★ 订正（原审计档 §3.16.3 的结论，勿回退）：
#   原写「⇒ ★★ 结构性缺口：`admin` 包的测试**没有任何 CI 路径** ⇒ 它的红没人看见」
#   ——★ **错**。实测：官方门 `verify.sh` 跑 `go test ./... -count=1 -timeout=900s`
#   ⇒ **`./admin` 在其中** ⇒ 它的红**会被官方门看见**（实测：红过的那条
#   `TestTurnsSessionSQLHasNoFormatArtifacts` 在 `-short` 下同样复现）。
#   ⇒ ★ 真正缺的是「**审计守卫体系整体在 CI 上空转**」⇒ 已由
#   `.workflow/main-verify.yml` 接 `make guards-fast` 修复。
#   ⇒ 本次补登记的**真实收益** = 让 admin 在**审计守卫这条专用路径**上也有位置
#   （登记门的 G2 判据要求：带 AUDIT-GUARD 标记的门文件，其包必须被登记）。
#
#   ⚠ 实测：4 核 Linux 容器内 `go test ./admin` ≈ 66s（本地 macOS 64.6s）
#   ⇒ ⇒ 它**不能**进快门（120s/包上限，余量太悬）⇒ 进慢门是对的。
GUARD_PACKAGES_SLOW := ./scripts/ursmcheck ./admin ./domains/nodestatecache

.PHONY: guards
guards: guards-archive-tool guards-installer guards-ursmcheck guards-hollowout guards-shell guards-script-refs guards-deploy-health-assert guards-deploy guards-deploy-state-machine guards-fresh-install guards-deploy-ledger guards-select-star-order guards-audit-ledger guards-gate-scripts guards-baseline-copies guards-ir-conversion guards-candidate-cache-sync guards-maestro-flow-anchor guards-maestro-flow-asset guards-sa-front-end-contracts guards-worktree-rollback ## 运行全部审计守卫（快速、无外部依赖；含 **工作树回滚探测门（★ L509 轮接进快门 ⇒ 守「索引/工作树整体回退到旧快照 + 版本回退」那个形态 ★）**；含 **Maestro flow 锚点存在性门**；含 installer 跨模块门 + ursmcheck 全量门 + 掏空门专用通道 + shell 全角变量门 + 切流锁两门 + 切流状态机慢门 + **空库新装烟测慢门** + **部署通道投递面↔权威账覆盖慢门（方案 C）** + 跨文档登记册门 + 门脚本接线门 + **归档工具自测门（★ 全量 selftest 样例、★ 条数运行时数出 ★）** + 基线副本一致性门 + IR 协议转换层门 + 跨实例候选缓存同步门）
	$(GO) test $(GUARD_PACKAGES) -count=1 -timeout=600s

# ★★ 2026-11-09 r1050 轮复核：**快门预算由 120s 提到 600s**（★ `guards` 与
#   ★ `guards-fast` **两个 target 同档** ⇒ ★★ CI 跑的那条也一起提）。
#   ★ 起因（★ 实测，非推断）：★ 复核跑 `make guards-fast` ⇒ `internal/sqlguard`
#   ★★ **FAIL 120.029s**，日志里是 `panic: test timed out after 2m0s` ⇒ ★★ **是腰斩、
#   ★★ 不是判据红**（★ 隔离重跑 `-timeout=600s` ⇒ **ok 170.156s** ⇒ ★★ 绿但慢）。
#   ★★★ **而 170.156s > 120s ⇒ ★★★ 它本来就跑不完自己的预算** ⇒ ★★★ **任何稍慢的机器
#   ★★★ 上 CI 主门都会腰斩** ⇒ ⇒ ★★ **这不是「并发噪声」，是预算失配**。
#   ★★ 而腰斩**不是「一个红包」**（★ r1044 轮 §5.2.2 同款机理）：★ `testing` 的超时是
#   ★★ **alarm goroutine 里的 panic** ⇒ ★★ 其它 goroutine 的 `defer` 不执行 ⇒ ★★ 而
#   ★★ `internal/sqlguard/sql_literal_guard_selftest_test.go` **确实有写仓内文件的操作**
#   ★★ ⇒ ⇒ ★★ **被跟踪的台账可能静默留空** ⇒ ⇒ ★★ 预算必须给足。
#
#   ⇒ ★★★★ **★★ 预算必须按「在门里跑」的读数定，不是按「隔离跑」的读数定 ★★**
#   ★★ 这是本轮最贵的一条教训（★ 三次读数给出三个不同的数）：
#   ★★   ① 隔离跑（低负载）：**170.156s**
#   ★★   ② 隔离跑（有负载档，★ 用 `/usr/bin/time -l` 取 CPU）：**189.16s**
#   ★★      ⇒ 而 **CPU 仅 44.15s**（11.34 user + 32.81 sys）⇒ ★★★★ **慢在 I/O 与
#   ★★★      调度争用，不在 CPU** ⇒ ★★★ **墙钟读数受负载支配，CPU 读数不受**
#   ★★   ③ **在门里跑**（★ 29 个包并行，★ `go test` 默认 GOMAXPROCS 并行度，
#   ★★      ★ 同一台机器、同一外部负载档）：**268.823s** ← ★★★★ **门内的真实成本**
#   ★★★ ⇒ ★★ ① 与 ③ 差 **1.58x** ⇒ ★★★★ **⇒ 按隔离读数定预算 ⇒ 门里必腰斩**
#   ★★★★ ⇒ ★★ 取 **600s**（★ 对 268.823s 留 **~2.23x** 余量；★ 对门内次慢的
#   ★★★ `sql/migrations/startup` 237.521s 留 ~2.5x）。
#   ★★★★ **为什么不能只按「本机实测 + 小余量」定**：★ CI 是 **4 核 Linux 容器**
#   ★★★★ （★ 本机 10 核 + 外部负载 250~345）⇒ ★★★ **CI 的单核速度、磁盘与并行度
#   ★★★★ 都可能更慢** ⇒ ★★ **在没有 CI 复测读数之前，预算必须按上界定**。
#   ★★ 慢用例是**分散**的（★ sqlguard 本轮 per-test 实测：64.40s + 32.35s +
#   ★★ 30.27s + 27.05s + 21.89s + 8.41s，其余 < 3s）⇒ ★★ **拆用例不如提预算**
#   ★★ （★ 拆了还要逐个重估，风险更高；★ 且这些是**读仓内文件**的门，拆了也快不了）。
#   ★★ 门内其余各包实测：★ partguard 160.477s · sql/schema 139.837s ·
#   ★★ billguard 113.030s · rowsguard 94.549s · domains/credential 77.618s ⇒ ★★ 600s
#   ★★ 对它们都有 **≥2.2x** 余量。
#   ⚠ 提高的仍只是**每包**预算，不是总时长：各包并行执行，★ 总墙钟由最慢的包决定
#   ⚠ ⇒ ★★ **不会**让 CI 墙钟翻倍（★ 实测：改预算前后 CI 侧墙钟由「脚本门主导」
#   ⚠ 决定，★ Go 段本来就由最慢的 sqlguard 决定）。
#   ⚠ 这**不是**「把阈值调大以让检测变松」：★ 超时是 harness 的**杀开关**，★ ★ 调大它
#   ★ ★ 不会让任何一道门从红变绿 ⇒ ★★ 它只会让一个**健康但慢**的包不被腰斩。
#   ⚠ 反过来**也不能小**：★ 腰斩会把「绿」变成「红」，★ 且**破坏被跟踪台账的落盘**
#   ⚠ ⇒ ★★ 一个**假红**比一个**慢门**贵得多。

# ── 切流锁契约门 + 跨仓对拍门 ───────────────────────────────────────────────
#
# ★ 2026-10-28（r1039 后续轮 · 第三轮）：★ §507 的教训「**门没有调用方 = 声明
#   不是门**」—— tests/deploy_switch_lock_contract_test.sh（20 条不变量）与
#   tests/deploy_switch_lock_parity_test.sh（跨仓对拍）自 2026-10-27 起
#   **没有任何 Make / CI 调用方** ⇒ ⇒ 只有「人恰好记得跑」时它们才跑。
#   ⇒ ⇒ 这里给它们一个调用方（★ 前两轮的判据成果由此才真正【承重】）。
# ★ 缺件时的行为（★ 两条门都遵守「本次没跑」纪律，**不**伪装成通过）：
#   · 跨仓对拍门缺仓外共享部署库 ⇒ 明确 SKIP（不输出 ALL PASS）；
#   · 契约门的 flock 形态臂缺 python3（真语义假 flock 需要 fcntl）⇒ 明确 SKIP 那一段。
.PHONY: guards-deploy
guards-deploy: ## 切流锁契约门 + 跨仓对拍门（缺件时明确 SKIP，不伪装成通过）
	@bash tests/deploy_switch_lock_contract_test.sh
	@bash tests/deploy_switch_lock_parity_test.sh
	@bash tests/deploy_test_gate_contract_test.sh
	@bash tests/deploy_force_lock_recovery_test.sh

# ── 门脚本接线门（把「从未被运行过」的门接进强制路径）──────────────────
#
# ★ 2026-11-02 第二十四轮：★ 实测全仓门脚本（tests/*.sh + scripts/checks/*.sh +
#   scripts/guards/*.sh）**接线前 56** 个，其中：
#     · 32 个有**可执行**调用方；
#     · 20 个**只在文档里被提及**（人工触发）⇒ 按「门没有调用方 = 声明不是门」，
#       它们不是门；
#     · ★ **4 个连文档都没有** ⇒ 完全隐形 ⇒ 其中两条**已经坏掉/红着**：
#         · tests/session_storage_audit_gate_test.sh 依赖 ripgrep
#           （CI 精简镜像没有）⇒ verify.sh **一直是红的**；
#         · tests/deploy_seamless_state_machine_test.sh 间接需要 bash ≥ 4
#           ⇒ macOS 自带 bash 3.2 下 cryptic 崩。
# ⇒ 本轮把其中 **13 条**接进强制路径：
#   · **12 条快的**（实测单条 0–14s、零外部依赖）⇒ verify.sh **与**本 target；
#   · **1 条慢的**（tests/deploy_seamless_state_machine_test.sh，实测 **≈270s**）
#     ⇒ 单列一个 target（见下），进 `make guards` 与 verify.sh，
#     ★ **不进 guards-fast** ⇒ 理由见该 target 的注释。
# ⇒ 余下未接线的**逐条登记**在 tests/gate_scripts_caller_registry.tsv
#   （含原因）⇒ 由 tests/gate_scripts_caller_registry_test.sh 守住：
#   新增的门若没有调用方 ⇒ 门红；已接线的必须从登记表里删掉 ⇒ 棘轮。
# ⇒ ★ 接线后再测：57 个门（+1 = 登记册门自己）⇒ 44 个有调用方、13 个没有
#   ⇒ 这 13 个**全部已登记** ⇒ **0 个隐形**。
#
# ★ 2026-11-04 审计轮（F-15）：★ 又接进 **1 条**快门
#   （tests/shared_lib_resolution_contract_test.sh）⇒ 该 target 的快门数 12 → **13**。
#   ★ 起因：★ `_resolve_aian_deploy_lib` 此前**没有任何机器覆盖**
#   （兄弟解析器 deploy-lib-resolve.sh 有 .verify-deploy-lib-resolution.sh）
#   ⇒ ★ 护栏不对称；且旧实现对**显式** AIAN_DEPLOY_LIB **不校验** ⇒ 无效值要到
#   source prereqs 才炸出 `No such file or directory`（rc=1），
#   而兄弟解析器对同一输入给 rc=64 + 可执行提示 ⇒ ★ 两条解析路径语义不一致。
#
# ★ 2026-11-04 审计轮（F-18 / F-22）：★ 再接进 **1 条**快门
#   （tests/scan_secrets_enumeration_contract_test.sh）⇒ 该 target 的快门数 13 → **14**。
#   ★ 起因：★ `scripts/scan-secrets.sh` 的 `--tracked-only` 枚举分支有【★ 覆盖洞 ★】——
#     ★ ① `git ls-files` 吃 `core.quotePath=true` ⇒ 非 ASCII 文件名被转义后丢弃（F-18）；
#     ★ ② `xargs` 按空白切分 ⇒ 含空格的文件名被切成不存在的路径（F-22）；
#   ⇒ ★ 两者都是【★ 静默少读、★ 不报错、★ 不计数、★ 不让任何门变红 ★】★
#   ⇒ ★ 而这条枚举分支正是【★ 两道公开仓闸门 ★】（`.githooks/pre-push` ＋
#     ★ `scripts/sync-to-github.sh`）★ 用的那一条 ⇒ ⇒ ★ 它失明 = 公开仓闸门失明 ★★。
# ★ 2026-11-05（211 蓝绿并发事故轮 + 同步效率轮）：★ 再接进 **2 条**快门
#   （tests/deploy_target_lock_concurrency_test.sh、tests/deploy_sync_prune_contract_test.sh）
#   ⇒ 门脚本门 14 → **16** 条。
#   · 实测耗时 **3s / 21s**（合计 ≈24s），★ **bash 3.2 可跑**（无 bash4 特性）、
#     零外部依赖：目标锁门用 **PATH 垫片**把 ssh/scp 换成本机执行（真引擎、真远端命令
#     形态，但不碰真目标机）；剪枝门执行**引擎里那条真实的 find + tar 命令**。
#   · ★ **接线是硬要求，不是形式**：新增门若没有可执行调用方 ⇒
#     tests/gate_scripts_caller_registry_test.sh（登记册门）当场报红
#     ⇒ 「门没有调用方 = 声明不是门」（LESSONS §507）⇒ ★ **本仓的红有时是「门本身红了」，
#     有时是「门没接线」** —— 两者的修法完全不同，别混。
#   · ★★ **位置有意排在 tests/deploy_local_contract_test.sh 之前**：
#     `make` 遇红即中止 ⇒ 排在后面的门在**前面那条红着**时**根本跑不到**
#     ⇒ ★ 「接线了却跑不到」＝ **门自称有牙实则没牙**（比没接线更坏：它让人以为被守住了）。
#     ⇒ ★ 排位本身就是门的一部分：**先保证每条门都真的被执行过一次**。
#     （本机实测：deploy_local_contract_test 因 agent PATH 上的 `rm` 是可恢复删除
#      包装器、拒绝 /var/folders 沙箱外路径而红 ⇒ 换真 /bin/rm 即绿 ⇒ **量具失真**，
#      非仓内缺陷；详见 LESSONS §633。）
#
# ★ 2026-11-05（245/154 部署断链轮）：★ 再接进 **1 条**快门
#   （tests/envs_resolution_contract_test.sh）⇒ 该 target 的快门数 16 → **17**。
#   ★ 起因：★ 工作区 2026-11-04 重组（根仓 85faac2a）把 envs 仓落到
#     ai-native-tools/deploy/envs ⇒ 245/154 部署脚本里的**两候选链**
#     （ai-native-workspace/envs → ai-native-tools/envs）**两个都落空**
#     ⇒ 每次部署第一步就退出（`envs SSOT loader not found: …/ai-native-workspace/
#       envs/loader.sh` —— ★ 一条本机**从来不存在**的死路径 ⇒ 看起来像「envs 丢了」★
#       ⇒ 实际是「默认值没跟着迁移改」）⇒ ⇒ 解析收口到 scripts/envs-resolve.sh，
#     并给它配一道**行为门**（★ 夹具由**实现自己的候选链**推导 ⇒ 布局改名不假红 ★；
#     ★ 变异臂已实测：旧实现 14 红 / 显式值不校验 7 红 / 文案漂移 1 红 ★）。
#   ★ ★ 计数订正：★ 本 target 的 @bash 行实测 **19 条快门 + 1 条登记册门**（=20 行）
#     ⇒ ★ 上面那句「16 → 17」只记**本轮增量**；★ 历史计数（12→13→14→16）漏记了
#     后加的门 ⇒ ★ **以行数为准** ★（计数类结论：口径必须和数字一起发布）。
#   ★ ★ **排位**：★ 本轮这条门有意排在 **tests/deploy_local_contract_test.sh 之前**
#     ⇒ `make` 遇红即中止 ⇒ 排在后面的门在前面红着时**根本跑不到**
#     ⇒ ★「接线了却跑不到」＝ 门自称有牙实则没牙（比没接线更坏）★。
#     （本机实测：deploy_local_contract_test 在 agent PATH 的 `rm` 包装器下红、
#       换真 /bin/rm 即绿 ⇒ **量具失真**、非仓内缺陷 ⇒ §633。）
#
# ★ 2026-11-05（245/154 部署断链轮 · 第二处）：★ 再接进 **1 条**快门
#   （tests/migration_retired_marker_contract_test.sh）⇒ 该 target 的快门数 17 → **18**。
#   ★ 起因：★ 部署推进到「切换前 pending 迁移」这步时**中止**：
#     946_sales_quote_items.sql → ERROR: relation "public.sales_quote_versions" does not exist
#     ⇒ 根因＝共享部署库的**退役判据**是「前 15 行出现 superseded/deprecated 就跳过」
#       ⇒ 944/945 的**表头业务词汇**把这两条迁移**静默丢弃** ⇒ 两张表从未建出来。
#   ★ 修法在共享 SSOT（deploy-lib/db-changelog.sh）：退役判据收口为【★ 单点真源 ★】
#     helper（**标记词必须是注释行的第一个词** ⇒ 区分「标记」与「提及」）
#     ＋ 跳过**可见**（打日志）＋ 本仓配一道行为门（用**共享库的真实现**做判据 ⇒ 有牙齿）。
#
# ★ 2026-11-09（第十三轮 · 扫描器正则口径确定性轮）：★ 再接进 **1 条**快门
#   （tests/scan_secrets_regex_determinism_test.sh）⇒ 该 target 的快门数 19 → **20**。
#   ★ 起因：★ 同一棵扫描器在【★ 不同平台 ＋ 不同 locale ★】下给出不同读数 ★
#     ⇒ ★ 实测（★ 树态 `2f26e91eb` ★、★ 扫描面 **18211 个文件** ★、★ find 枚举 ★）：
#     ★ macOS(C.UTF-8) **180** 条 ／ macOS(C) **185** 条 ／
#     ★ glibc(C.UTF-8) **1325** 条 ／ glibc(POSIX) **1332** 条
#     ⇒ ★ 平台差 **1145 条、★ 100% 落在 INTERNAL_IP 一族 ★】⇒ ★ 根因是【★ libc 正则引擎 ★】
#     ★ 而 locale 差只有 **5～7 条** ★。
#   ★ 本门钉三条不变量：
#     ① 规则里【★ 不得出现不可移植的词边界 ★】（★ `\b` 在 BSD libc 的 regcomp 里
#       【不是词边界】⇒ ★ 那让 INTERNAL_IP 三条规则在 macOS 上【★ 整族失效 ★】★）
#     ｜② 发现阶段（★ `grep -niE` ★）与归因阶段（★ `[[ =~ ]]` ★）必须【★ 同口径 ★】
#       ⇒ ★ 否则大写形态的凭据【★ 候选命中却被静默丢弃 ★】⇒ ★ BLOCK 级假阴性 ★
#     ｜③ 词边界语义不得被"过度修法"抹掉（★ 粘连形态必须不命中 ★）。
#   ★ 变异臂已实测：★ 旧实现 **11 红** ／ 撤掉大小写折叠 **2 红** ／ 删掉词边界 **2 红** ★
#     ⇒ ★ 每条不变量都有牙 ★。
#   ★ 实测耗时 ≈2s、★ **bash 3.2 可跑**（★ 门内自己找 bash ≥ 4 去调扫描器 ★）、
#     ★ 零外部依赖、★ 全部在 mktemp 里 ⇒ 可进 CI 快门 ★。
# ★ 2026-11-09（第五十轮续记之三 · 白名单豁免面）：★ 再接进 **1 条**快门
#   （tests/scan_secrets_placeholder_privilege_test.sh）⇒ 该 target 的快门数 20 → **21**。
#   ★ 起因：★ 扫描器的白名单是【★ 按值豁免 ★】的 ⇒ ★ 一旦某批占位符形态的口令值
#     进了白名单、★ 【★ 同一个值哪天出现在生产代码里、★ 也一样会被豁免 ★】
#     ⇒ ⇒ ★ 那一类问题会【★ 永久变成不可见 ★】★★ ★
#   ★ 而【★ 白名单本身还没有落地 ★】⇒ ★ 那批值【★ 现在就已经在生产代码路径上 ★】零命中
#     ⇒ ★ 一旦落地、★ 这条「★ 当时是零 ★」的读数【★ 就不再被任何人守着 ★】
#   ★ 所以本门【★ 不依赖扫描器的白名单 ★】、★ 而是【★ 自己独立扫一遍 ★】
#     ⇒ ★ 白名单落地之后、★ 它【★ 依然有牙 ★】★★ ★
#   ★ 门的判据面【★ 直接取自扫描器的规则表 ★】（DB_CONNSTRING ／ CRED_ASSIGN）
#     ⇒ ★ 零漂移 ⇒ ★ 【★ 门不会比扫描器更宽 ★】★★ ★
#   ★ 三条量具自校准：★ ① 【★ 生产代码路径文件数下限 ★】（★ 防「清单空了」假绿 ★）
#     ｜② 【★ 判别力夹具走【★ 同一条管线 ★】 ★】（★ 走另一条管线则门坏掉而门照样绿 ★）
#     ｜③ 【★ 门自身不得成为处置面的一条命中 ★】（★ 形态一律运行时拼出 ★）
#   ★ ★ ★ 2026-11-09（第五十轮续记之四 · 豁免面泛化）：★ 本门【★ 新增三条断言 ★】★★ ★
#     ｜④ 【★ 白名单在生产代码路径上的【★ 凭据族豁免面 ★】== 已知清单 ★】（★ 19 条键、
#     ★   **棘轮** ★）⇒ ★ 白名单一改、★ 豁免面就【★ 静默地 ★】变掉 ★ ★ ★
#     ｜⑤ 【★ 豁免面里【★ 凭据位上是字面量 ★】的【★ 只许那已知的一条 ★】★★ ★
#       ⇒ ★ ★ 而那已知的一条【★ 正是那处生产代码硬编码 DSN ★】★★ ★
#       ⇒ ★ ★ 它【★ 今天对扫描器完全不可见 ★】★★ ★（★ 因为整行被白名单豁免 ★）
#     ｜⑥ 【★ 白名单在生产代码路径上的【★ 地址族豁免面 ★】== 已知清单 ★】
#       （★ 20 个键、★ **棘轮** ★）⇒ ★ ★ 而它的键【★ 刻意不用地址值 ★】★★ ★
#       ⇒ ★ ★ 否则【★ 内网地址一改、★ 门就红 ★】⇒ ★ ★ 而【★ 地址变更【★ 是日常运维动作 ★】★★ ★
#       ⇒ ★ ★ ⇒ ★ ★ 而【★ 它守的是【★ 读数失真 ★】而不是【★ 凭据泄露 ★】★★ ★
#     ⇒ ★ ★ 而【★ 这三条对【★ 将来新增的任何白名单条目 ★】都有效 ★】★★ ★
#   ★ 实测耗时 ≈38s、★ **bash 3.2 可跑**、★ 零外部依赖 ⇒ 可进 CI 快门 ★。
# ★ ★ ★ 2026-11-09（第五十轮续记之五 · 枚举面契约）：★ 再接进 **1 条**快门
#   （tests/git_enumeration_quote_path_contract_test.sh）⇒ 该 target 的快门数 21 → **22**。
#   ★ 起因：★ F-18 修的是【★ 扫描器自己 ★】那一处枚举点、★ 而【★ 别的消费点 ★】至今【★ 零覆盖 ★】
#     ⇒ ★ ★ 而【★ `git ls-files` 默认 `core.quotePath=true` ★】⇒ ★ 非 ASCII 路径被转义成八进制
#       ＋ 外层双引号 ⇒ ★ 而【★ 下游的 `^前缀` 锚点【★ 会落空 ★】★★ ★
#     ⇒ ★ ⇒ ★ **⇒ 【★ 而【★ 这一类问题【★ 不报错、★ 不计数、★ 不让任何门变红 ★】★★ ★**
#   ★ 本门钉的是【★ 全仓枚举面消费点 ★】：
#     ｜① 消费点【★ 必须被清点出来 ★】（★ 剔注释与字符串常量 ★）
#     ｜② 不带 `-z` 的消费点【★ 必须逐条登记在豁免清单里 ★】（★ 双向棘轮 ★）
#     ｜③ 每条豁免【★ 必须用差分探针证明「★ 转义不改变它的判定 ★】★★ ★
#     ｜④ 门自己有牙（★ 非 ASCII 探针 ＋ 前缀锚点探针 ★）
#   ★ 实测：★ 清点 35 处（★ 带 -z 27 ／ 不带 -z 8 ★）｜★ 豁免 8 条【★ 逐条差分成立 ★】｜★ **PASS=14 FAIL=0** ★
# ★ ★ ★ 2026-11-09（第五十轮续记之六 · metricguard 既有红修复）：★ 再接进 **1 条**快门
#   （tests/mcp_metrics_scrape_wiring_test.sh）⇒ 该 target 的快门数 22 → **23**。
#   ★ 起因：★ internal/metricguard 那道门判的是「生产代码里有没有记录调用」（令牌级
#     「标识符.记录方法」形态）⇒ ★ 它【★ 看不见「记录调用挂在哪个抓取面上」★★ ★
#     ⇒ ★ 而 mcp_gateway_uptime_seconds【★ 只有抓取时刻才有意义 ★】★★ ★
#     ⇒ ★ 记录调用挂在包里、而 /metrics 抓取面没接 ⇒ 指标恒为 ABSENT ★★
#   ★ ⇒ ★ ★ 而【★ 这两件事之间那道缝、★ 没有任何既有门覆盖 ★】★★★ ★
#   ★ 本门钉的是【★ 暴露 mcp_gateway_* 指标族的 /metrics 抓取面 ★】：
#     ｜① 「服务 mcp 指标」的二进制集合【★ 必须被清点出来 ★】★（★ 双向棘轮 ★）
#     ｜② 每个这样的二进制【★ 必须有 ≥1 个 /metrics 抓取面 ★】、
#       【★ 且抓取面数 ≤ ScrapeHandler 包装调用数 ★】★★ ★
#     ｜③ 反向不变量：★ ScrapeHandler 只许出现在 ① 的集合里 ★
#     ｜④ 门自己有牙（★ 合成树差分探针：★ 已接线臂判绿、未接线臂判红 ★）★★ ★
#   ★ ★ ★ 而【★ 这道门【★ 自己的差分探针 ★】在第一版就抓出了【★ 它自己抽取器的一个 bug ★】★★ ★
#     ★ ⇒ ★ BSD grep（macOS 自带）与 GNU grep 在【★ ERE 的转义括号 ★】上不一致
#       ⇒ ★ 而抽取面【★ 看着有、★ 其实一条都抽不到 ★】★★ ★
#     ⇒ ★ ⇒ ★ 路径判定改成【★ 先抽路由字面量、★ 再精确比对 ★】★★ ★
#   ★ 实测：★ **PASS=5 FAIL=0** ★｜★ 零外部依赖 ⇒ 可进 CI 快门 ★。
#
#   ★ 2026-11-25 第 28 轮（代上游收口）：★ 上游新增的两条门此前既没有按名调用方、也没有登记豁免
#   ⇒ tests/gate_scripts_caller_registry_test.sh 报「只是脚本、不是门」（PASS=228 FAIL=2）。
#   两条都零外部依赖、单独跑 PASS ⇒ 按惯例接进本快门，而不是登记成「接不上线」：
#     · tests/deploy_stop_budget_test.sh —— 停机预算两侧对拍（部署侧强杀线 ≥ 应用侧最坏预算）；
#     · scripts/checks/unified-ledger-contract-test.sh —— 账本统一（方案 A）契约测试；
#     · tests/deploy_ssh_retry_test.sh —— ssh 重试库的单元测试（假 ssh 桩；夹具补上临时密钥文件后
#       完全离线可跑，⇒ 同时从豁免表里删掉它的旧行「需 ssh（真实重试退避）」，棘轮）。
.PHONY: guards-gate-scripts
guards-gate-scripts: ## 门脚本接线门（快门 + 登记册门，防新增隐形门；★ 条数由运行时实时数出，★ 不写死）
	@echo "ℹ️ 门脚本接线门：$$(sed -n '/^guards-gate-scripts:/,/^$$/p' $(MAKEFILE_LIST) | grep -cE '^[[:space:]]*@bash') 条（★ 实时数出）"
	@bash tests/guards_shell_pass_line_test.sh
	@bash tests/guards_shell_syntax_sweep_test.sh
	@bash tests/audit_154_wrapper_test.sh
	@bash tests/credential_script_contract_test.sh
	# ★ 2026-12-23 L468 12h 审计轮补接线（★ 三条门此前既没有按名调用方、★ 也没有登记豁免 ★）：
	#   ⇒ ★ 门脚本接线门报「只是脚本、不是门」（★ PASS=299 FAIL=5 ★★）
	#   ⇒ ★ 三条都零外部依赖、★ 单独跑 PASS（★ ≤1s ★）⇒ ★ 按 2026-11-25 第 28 轮的惯例
	#     接进本快门、★ 而不是登记成「接不上线」★★
	#   · tests/admin_credential_drift_preflight_test.sh —— 凭据漂移预检（★ 12 项 ★）
	@bash tests/admin_credential_drift_preflight_test.sh
	@bash tests/deploy_seamless_mobile_surface_test.sh
	@bash tests/selfcheck_diagnostics_contract_test.sh
	@bash tests/bump_version_collision_test.sh
	@bash tests/deploy_blue_green_contract_test.sh
	#   · tests/deploy_build_tags_contract_test.sh —— 部署构建必须带 storage tag 的契约门
	@bash tests/deploy_build_tags_contract_test.sh
	#   · tests/deploy_target_identity_gate_test.sh —— 部署目标身份对拍门（★ 18 项 ★）
	@bash tests/deploy_target_identity_gate_test.sh
	@bash tests/deploy_target_lock_concurrency_test.sh
	@bash tests/deploy_sync_prune_contract_test.sh
	@bash tests/deploy_local_image_contract_test.sh
	@bash tests/deploy_deployer_public_entry_test.sh
	@bash tests/deploy_resilience_contract_test.sh
	@bash tests/deploy_clean_worktree_test.sh
	@bash tests/deploy_speedup_contract_test.sh
	@bash tests/deploy_lock_test.sh
	@bash tests/deploy_port_rotation_test.sh
	@bash tests/deploy_promotion_test.sh
	@bash tests/deploy_readiness_contract_test.sh
	@bash tests/deploy_sops_test.sh
	@bash tests/envs_resolution_contract_test.sh
	@bash tests/migration_retired_marker_contract_test.sh
	@bash tests/migration_version_prefix_unique_test.sh
	@bash scripts/deploy-local-lib-project_env_test.sh
	@bash tests/deploy_local_contract_test.sh
	@bash tests/shared_lib_resolution_contract_test.sh
	@bash tests/deploy_lib_candidate_chain_single_source_test.sh
	@bash tests/scan_secrets_enumeration_contract_test.sh
	@bash tests/scan_secrets_whitelist_regex_portability_test.sh
	@bash tests/scan_secrets_regex_determinism_test.sh
	# ★ 2026-12-07 L409 审计轮补接线（取号四查的段头探测命令可检出性门）：
	#   · tests/round_label_probe_detectability_test.sh —— 守「★ 人手敲的段头探测命令
	#     在本平台上必须有检出能力 ★」。★ 起因（★ 实测、非推断 ★）：★ BSD grep 的方括号
	#     表达式内不做反斜杠转义解释 ⇒ 形如 [★\s] 的写法【★ 不含空格 ★】⇒ ⇒ 段头行里
	#     `**` 与轮号之间的空格永远匹配不上 ⇒ ⇒ 对任何轮号都返回 0 ⇒ ⇒ 「四查全 0」
	#     变成恒真的假阴性。★ 实测：★ BSD 版式对主档与归档档的【★ 全部段头 ★】
	#     【★ 全部匹配 0 ★】⇒ ⇒ 本门守的是「★ 规范处登记的写法 ★」本身 ⇒ 规范回退即红。
	#   ★ ★ 而【★ 上面那两处段头数、★ 由门在【★ 运行时数出 ★】★★ —— ★ 不写死、★ 免得树变了就过期 ★。
	#   ★ 该门自身：★ 纯 bash＋grep、★ 零外部依赖、★ 不写仓内文件（★ 只用 mktemp 临时目录 ★）。
	@bash tests/round_label_probe_detectability_test.sh
	@bash tests/scan_secrets_placeholder_privilege_test.sh
	@bash tests/git_enumeration_quote_path_contract_test.sh
	@bash tests/mcp_metrics_scrape_wiring_test.sh
	@bash tests/deploy_stop_budget_test.sh
	@bash scripts/checks/unified-ledger-contract-test.sh
	@bash tests/deploy_ssh_retry_test.sh
	# ★ 2026-11-30 L199 轮补接线：双活副节点离线门（★ 上游 047a03d003 新增，
	#   ★ 但**从未被任何调用方调用** ⇒ ⇒ 登记册门当场报红：「它只是一段脚本，
	#   ★ 不是门」⇒ ⇒ ★★ 连带**快门族**（guards-gate-scripts）⇒ ⇒ ★★ 载体那一步
	#   ★★ `make guards-fast` 也会红 ⇒ ⇒ ⇒ ★★ **本轮新加的 compile-gate 步永远
	#   ★★ 轮不到跑**（★ 载体 step 顺序：audit-guards 在前）★★ ⇒ ⇒ ⇒ ★★ 这不是
	#   ★★ 洁癖问题，★ 是「我这一步在 CI 上到底会不会被跑到」的前置条件 ★★。
	#   ★ 该门自身：★ 纯 bash＋python3、★ 零外部依赖、★ 实测 34 项检查 / 2.2s。
	@bash tests/deploy_dual_active_test.sh
	# ★ 2026-12-05 L341 审计轮补接线（两条 admin 口令同步腿的离线契约门）：
	#   · tests/deploy_211_admin_password_sync_test.sh —— 211 引擎 dd_sync_admin_password
	#     的门（L328 轮 12-04 新增，但从未接进任何调用方 ⇒ 登记册门自那时起在 main 上
	#     报「只是一段脚本，不是门」）。
	#   · tests/sync_admin_password_from_env_test.sh —— 154/245 腿远端 python 主体的门
	#     （该主体此前零覆盖：状态机门的假 ssh 不转发 stdin ⇒ 远端脚本被整个丢弃）。
	#     桩腿必跑；真库腿需 docker + postgres:15-alpine，缺件时明确 SKIP、不伪装成通过。
	#   ★ 两条都只打离线桩，不碰任何主机。
	@bash tests/deploy_211_admin_password_sync_test.sh
	@if command -v python3 >/dev/null 2>&1; then \
		bash tests/sync_admin_password_from_env_test.sh; \
	else \
		echo "⚠️ 跳过 sync_admin_password_from_env_test.sh：本机无 python3（★ 不因缺解释器让整门红）"; \
	fi
	# ★ 2026-12-27 L526 审计轮补接线（★ 此前无调用方且未登记豁免 ⇒ 门脚本接线门报红）：
	#   · tests/deploy_security_kernel_env_test.sh —— 守「security kernel／bank profile 开关
	#     在 Docker --env-file 与原生 dl_load_env_file 两种部署形态下都原样透出」。
	#   ★ 该脚本零外部依赖（纯 bash＋mktemp）、单独跑 PASS（20 项断言、≤1s）
	#   ⇒ 按 2026-11-25 第 28 轮惯例接进本快门、不登记进豁免表（豁免表已到上限 15 条）。
	@bash tests/deploy_security_kernel_env_test.sh
	@bash tests/gate_scripts_caller_registry_test.sh
	@bash tests/anthropic_reasoning_trace_contract_test.sh
	@bash tests/rate_limit_body_attribution_contract_test.sh
	@bash tests/ci_carrier_ir_conversion_wiring_test.sh
	@bash tests/daily_regression_wiring_test.sh
	@bash tests/cross_doc_registry_collision_test.sh
	@bash tests/market_price_sync_contract_test.sh
	@bash tests/migration_delivery_boundary_convergence_test.sh
	@bash tests/scan_secrets_reading_set_parity_test.sh
	@if command -v python3 >/dev/null 2>&1; then \
		python3 tests/market_price_sync_accounting_test.py; \
	else \
		echo "⚠️ 跳过 market_price_sync_accounting_test.py：本机无 python3（★ 不因缺解释器让整门红）"; \
	fi

# ── 切流状态机门（★ 慢门：实测 ≈270s ⇒ 不进 CI 快门）─────────────────────
#
# ★ 2026-11-02 第二十四轮：这条门是本轮抓到的**第二条「从未被运行过」的门**。
#   它自己不用 bash4 特性，但 source 的 tests/lib/fake-remote-host.sh 用
#   `declare -A` ⇒ **间接**需要 bash ≥ 4 ⇒ macOS 自带 bash 3.2 下 cryptic 崩
#   （`declare: -A: invalid option`）⇒ ★ 加上「它没有任何调用方」⇒ 坏了没人知道。
# ⇒ 本轮给它补了**可执行守卫**（读 BASH_VERSINFO + 明确指引 + exit 64）
#   ⇒ macOS 上从 cryptic 崩变成可执行地拒绝。
#
# ★ ★ 为什么**单独成一个 target**，且**不进 guards-fast**：
#   实测（macOS，含 bash5 包装器）**≈270s**（265s / 272s 两次）⇒ 而 CI 快门的预算是 **116s**
#   （见 .workflow/main-verify.yml 的实测注释）⇒ ⇒ 把它塞进 guards-fast
#   会把 CI 预算撑到 **3 倍以上** ⇒ ⇒ **不进快门**。
#   ⇒ 这与仓里既有的慢门处理**完全一致**（guards-ursmcheck 实测 1122s，
#     同样只进 `make guards` 与 verify.sh，不进 guards-fast）。
#   ⇒ ★ 它**有**可执行调用方（make guards / verify.sh）⇒ 按本仓纪律
#     「门没有调用方 = 声明不是门」，它**是门**，不是文件。
#   ⇒ 包装器 scripts/run-bash4-gate.sh：找得到 bash ≥ 4 ⇒ 真跑；
#     找不到 ⇒ **显式 SKIP**（rc=0，不伪装成通过）。
.PHONY: guards-deploy-state-machine
guards-deploy-state-machine: ## 切流状态机门（慢门，实测 ≈270s ⇒ 只进 make guards 与 verify.sh）
	@bash scripts/run-bash4-gate.sh tests/deploy_seamless_state_machine_test.sh

# ── 空库新装烟测门（L29 轮新增）──────────────────────────────────────────
#
# ★ 2026-11-23 L29 轮：**「新装会炸」这件事此前没有任何一道门能红**。
#
# ★ 起因（★ 真库空库实测）：★ 用**安装器真实路径**在全新空库上装，
#   ★ 第 1 轮止步于 `956`（★ 数据依赖守卫），★ 旁路后再止步于 `981`
#   （★ 迁移集内部顺序倒置）⇒ ★★ 而**生产好好的**（★ 历史顺序巧合）
#   ⇒ ★★ ⇒ 仓里必须有门**自己跑空库安装**。
#
# ★ 为什么是**慢门**、不进 `guards-fast`：★ 本门要起一次性 PG 容器 ＋ 真装
#   392 条迁移（★ 本机实测 **36.8s**（★ 2026-11-23，★ `real 0m36.787s`），★ CI 4 核上更慢）
#   ⇒ ★★ 进快门族会撑爆
#   codeup 载体的 4 核预算（★ 同族先例：`guards-deploy-state-machine` 慢门）
#   ⇒ ★★ **⇒ 它进 `make guards` 与官方门 `verify.sh`，★ 不进 `guards-fast`。**
#
# ★ 为什么**不**接进 `.workflow/main-verify.yml`（★ 真载体）：★ 真载体是
#   codeup Flow 的**托管构建容器**（`public/cn-eastwood2_4c8g_linux_x86_64`），
#   ★★ **仓内没有任何证据表明它有 docker 守护进程** ⇒ ★★ 若接进去却只能 SKIP，
#   ★ 那就是「★ 门自称有牙、实则恒绿 ★」⇒ ★★ **⇒ 接入真载体的前提是
#   ★ 「给 codeup 载体一个能起 PG 的执行环境」，★ 那是环境/成本决策、★ 不是代码问题。**
#
# ★ ★★ **本门在有 docker 的机器上是**真门**：★ 真起容器、★ 真跑安装器真实路径、
#   ★ 真断言装出来的东西对不对（★ 会话分析 4 个物化视图 / total_credits_charged 列 /
#   ★ minimax-m3.1-flash 在位且 featured）⇒ ★★ **⇒ 任何新迁移再引入数据依赖或
#   ★ 顺序倒置，★ 这道门当场红。**
.PHONY: guards-fresh-install
guards-fresh-install: ## 空库新装烟测门（慢门：起一次性 PG ＋ 真装 392 条迁移 ⇒ 只进 make guards 与 verify.sh）
	@bash scripts/checks/fresh-install-smoke.sh

# ── 「部署通道投递面 ↔ 权威账」覆盖门（★ 方案 C · L35）──────────────────
#
# ★ 2026-11-23 L34 续轮新增：★ 这是 owner 待决清单里**唯一可在本仓自主落地**
#   的一项（★ 方案 C：★ **只加前置断言门**、★ **不改任何投递行为** ★★）。
#   ★ 起因：★ 报告 §7.31 实测「新装库 ⇒ 直接交给部署通道」断在两处 ⇒ ★ 而断点
#     **只在跑到一半时**才暴露（★ 臂 D：★ 第 13 个文件炸 ★）⇒ ★ ⇒ 「断层」
#     **没有可观测信号** ⇒ ★ ⇒ 本门把断层变成**跑之前就能看出的、可判定的红**。
#   ★ 本门**只读**：★ 只 SELECT、★ **绝不写**；★ **不调用**部署通道 ⇒ ★
#     ⇒ **零生产写 / 零 schema 变更 / 零在役切换 / 零迁移字节变更** ★★
#   ★ 三态：★ 没给 DB 地址 ⇒ **显式 SKIP**（rc=0、★ 不伪装成通过 ★）；
#     ★ 量具自身坏了 ⇒ **ABORT**（rc=2、★ 与判据红分得开 ★）；
#     ★ 投递面有文件在权威账里**没有记录** ⇒ FAIL（rc=1）；★ 无断层 ⇒ PASS（rc=0）。
#   ★ 进 `make guards` **慢门族**（★ 不进快门族：★ 它需要一个可读的 PG 地址 ★★）。
.PHONY: guards-deploy-ledger
guards-deploy-ledger: guards-deploy-ledger-selftest ## 部署通道投递面 ↔ 权威账覆盖门（★ 方案 C · 只读前置断言 · 慢门：需要一个可读的 PG 地址）
	@bash scripts/checks/deploy-ledger-coverage-gate.sh

# ★★ 覆盖门**自身**的夹具测试（★ 七臂：★ 缺表 / 空表 / 全覆盖 / 部分覆盖 /
# ★★ legacy 行 / 连不上 / 无地址 ★★）★★
# ★ ★★ 它是**快门**（★ 纯 shell、★ 零编译、★ 零外部依赖 ★★）⇒ ★ ⇒ ★ **进
# ★★ CI 快门族**（★ `make guards-fast` ★★）⇒ ★ ⇒ ★ ★★ 覆盖门的判据逻辑
# ★★ 因此**每天**都被验证一次、★ 而不必等一台 PG ★★。
.PHONY: guards-deploy-ledger-selftest
guards-deploy-ledger-selftest: ## 部署通道覆盖门的夹具测试（★ 七臂 · 快门 · 零外部依赖 · 进 CI 快门族）
	@bash scripts/checks/deploy-ledger-coverage-gate.test.sh

# ── legacy 跨面 SELECT * 视图的**运行时列序对拍门** ──────────────────────
#
# ★ 2026-11-24 L34 五轮新增：★ 补的是 **L32 那道缺口的【运行时那半】** ★
#   ★ 仓里**早有静态那半**：★ `sql/migrations/startup/hot_surface_select_star_contract_test.go`
#     ★ 它禁止**新建**跨面 `SELECT * UNION ALL` 视图、★ 并把**历史写法**登记进
#     ★ `legacyCrossSurfaceSelectStar`（★ ★★ L34 八轮起＝**语句级台账**（★ 30 条 ★★）★★）
#   ★ ⇒ ★★ **但那只是【静态那半】：★ 「登记表里那些跨面视图的各个分支、★ 在今天这台库上
#     ★★ 列序是否仍然对齐」从来没人核对过** ★★ ⇒ ★★ ⇒ ★★ **那才是会炸的那一半** ★★
#   ★ ★★ L34 八轮：★ 台账升级为**语句级**（★ 分支序列直接取自台账、★ 本门不再自己解析 SQL ★★）
#     ★   ⇒ ★★ **与静态门共用同一张表** ⇒ ★★ **两张门在结构上不可能分叉** ★★
#     ★ 比对从**两路**扩到 **N 路**（★ `340` 那一族是三路：父表 ∪ 月分区 ∪ default ★★）
#   ★ 机制：★ `UNION ALL` **逐位置比类型** ⇒ ★★ 两侧列数相同但顺序不同 ⇒ 视图重建必炸 ★★
#   ★ 三态：★ 没给 DB 地址 ⇒ **显式 SKIP**（rc=0、★ 不伪装成通过 ★）；
#     ★ 量具自身坏了 ⇒ **ABORT**（rc=2）；★ 有列序漂移 ⇒ FAIL（rc=1）；★ 否则 PASS（rc=0）。
#   ★ 进 `make guards` **慢门族**（★ 不进快门族：★ 它需要一个可读的 PG 地址 ★★）。
.PHONY: guards-select-star-order
guards-select-star-order: guards-select-star-order-selftest ## legacy 跨面 SELECT * 视图的运行时列序对拍门（★ 只读 · 慢门：需要一个可读的 PG 地址）
	@bash scripts/checks/legacy-select-star-column-order-gate.sh

# ★★ 列序对拍门**自身**的夹具测试（★ ★★ 十二臂 · 快门 · 纯 shell · 零外部依赖 ★★）★★
# ★ ★★ 它的判据是【两串列序的比对】⇒ ★★ **不需要真的连上 PG** ⇒ ★★ ⇒ ★ ⇒
# ★★ **判据逻辑可以在没有 docker 的机器上验证** ⇒ ★★ ⇒ ★ ⇒ 进 **CI 快门族** ★★
# ★ 十二臂：★ 无地址（⇒ SKIP ★ 不伪装成通过 ★）/ 全对齐 / 列序漂移 / 列数不同 /
# ★ ★ 各分支都不在场（⇒ 绿 ★ 不恒红 ★）/ 只有部分分支在场 / 登记表解析面坏（⇒ ABORT ★）/
# ★ ★ **查询面坏（⇒ ABORT ★）★ ＝ 本轮真跑时撞到的那类恒绿形态** ★★。
.PHONY: guards-select-star-order-selftest
guards-select-star-order-selftest: ## 列序对拍门的夹具测试（★ 十二臂 · 快门 · 零外部依赖 · 进 CI 快门族）
	@bash scripts/checks/legacy-select-star-column-order-gate.test.sh

# ── Maestro flow 锚点存在性门（★ L34 九轮新增 · 快门 · 纯 python3 · 零外部依赖）──
#
# ★ 为什么这道门存在：★ **会话分析 E2E 的「离线半」今天在 CI 上是零覆盖** ★
#   · E2E 的**在线半**（真机跑 flow）要 node + 浏览器 + 在跑的网关 ⇒ 进不了 codeup 载体；
#   · E2E 的**离线半**（flow 与前端源码的静态契约）⇒ ★ **只要 python3 ⇒ 能进载体** ★
#   · ★ 而现状是：★ 锚点存在性判据**只以 vitest 钉测的形式存在两份**
#     （`saTestIds.contract.spec.ts` / `statsRangeTestIds.contract.spec.ts`）
#     ⇒ ★★ ① 只覆盖 **2 个 flow**；★★ ② 要 node ⇒ **codeup 载体里没有 node**
#     ⇒ ★★ ⇒ **在 CI 上等于零覆盖** ⇒ ★★ 而且两份 vitest 钉测是**手挑前端文件清单**的
#     ⇒ ⇒ **flow 加了新锚点、前端改了名，两边都可能对不上而没人红** ★
#   · ★★ 实测坐实的缺陷：`maestro/flows/17-live-gateway-core-display.yaml` 断言
#     `id: "gateway-core-canvas"` ⇒ ★ 该锚点**在前端树上不存在**（真实锚点是
#     `gateway-core-box`）⇒ 且那条带 `optional: true` ⇒ ⇒ **断言恒真**（静默）。
#
# ★ 本门判的是【存在性】⇒ ★ 与既有那道**遮蔽门**（`maestro-id-selector-shadow-gate.sh`
#   判【可命中性】）**是两件事**：★ 本轮实测——★ 把幽灵锚点换成真实存在的
#   `gateway-core-box` 之后，★ **遮蔽门当场红了**（那个 `<section>` 带
#   `:aria-label` ⇒ `id:` 选不到）⇒ ★★ ⇒ **一个静默故障被换成了另一个静默故障**
#   ⇒ ⇒ 两道门必须**同轮一起跑** ★★（⇒ 本轮锚点最终选 `gw-flow-in`：存在且不被遮蔽）。
#
# ★ 运行时依赖：**只有 python3** ⇒ 进 **CI 快门族**（`make guards-fast` ⇒ 真载体在跑）。
.PHONY: guards-maestro-flow-anchor
guards-maestro-flow-anchor: ## Maestro flow 锚点存在性门（★ 快门 · 纯 python3 · 零外部依赖 · 进 CI 快门族）
	@bash scripts/checks/maestro-flow-anchor-gate.sh

# ── Maestro flow **资产存在性**门（★ 2026-12-08 12h 审计轮 P2-13 新增 · 快门 · 纯 shell · 零外部依赖）──
#
# ★★ 为什么要有这道门（★ 与上面那道**判的不是一件事** ★★）：
#   ★ maestro-flow-anchor-gate.sh 判【flow **里面**的锚点是否存在于前端】；
#   ★ maestro-id-selector-shadow-gate.sh 判【锚点是否**可命中**】；
#   ★ ★★ 而本门判【**脚本引用的 flow 文件本身在不在仓里**】★★
#   ⇒ ★ 实测：★ maestro/run-auth-seamless-switch-test.sh 引用
#     `maestro/flows/27-auth-mode-switch.yaml`，★ 而它**在全谱系历史里
#     从未被添加过** ⇒ ★ 脚本 `if [ -f ... ]` 一包 ⇒ **静默跳过**
#     ⇒ ★★ 「认证模式切换的 UI 流程」这条测试**从未真正跑过** ★★
#     ⇒ ★ 而**没有任何东西会红** ⇒ ★⇒ 这一类缺口**天然静默** ★★
#
# ★ 判据：★ 脚本引用的 flow 要么在仓里、★ 要么在门的**已知缺口登记册**里
#   （★ 登记时必须写清理由 ★）⇒ ★ 已知缺口不判红（★ 恒红的门等于没有门 ★）
#   但**新的**缺口当场判红 ⇒ ★ 这一类静默跳过不会再无声扩散。
#
# ★ 运行时依赖：**只有 bash + grep + find + sed** ⇒ 进 CI 快门族。
.PHONY: guards-maestro-flow-asset
guards-maestro-flow-asset: guards-maestro-flow-asset-selftest ## Maestro flow 资产存在性门（★ 快门 · 纯 shell · 零外部依赖 · 进 CI 快门族）
	@bash scripts/checks/maestro-flow-asset-gate.sh

# ★★ 本门**自身**的夹具测试（★ 六臂 · 快门 · 纯 shell · 零外部依赖 ★★）
# ★ 六臂：① 新缺口⇒红 ② 在册缺口⇒绿（★ 不恒红 ★）③ 全对得上⇒绿
#        ④ 扫描面为空⇒ABORT ⑤ 登记册过期⇒红（★ 台账不许空转 ★）
#        ⑥ 形态 B（`${SCRIPT_DIR}/x.yaml`）⇒红（★ 只抓一种形态会漏 ★）
.PHONY: guards-maestro-flow-asset-selftest
guards-maestro-flow-asset-selftest: ## flow 资产存在性门的夹具测试（★ 六臂 · 快门 · 零外部依赖 · 进 CI 快门族）
	@bash scripts/checks/maestro-flow-asset-gate.test.sh

# ── 会话分析「前端 API 路径 × 后端真实路由」交叉对拍门（L34 十轮新增）────
#
# ★ 这是**会话分析 E2E 离线半的第二层**（★ 第一层＝L34 九轮的锚点存在性 ★★）：
#   ★ 前端实际发出的每条会话分析 API 路径 ⇒ 必须在**生产同形 mux**上真的被路由到 ★
#
# ★ 为什么必须有它（★ 实测查清的两处结构性缺口 ★）：
#   ① 前端侧：★ `web/src/api/sessionAnalytics.test.ts` 是一份**很认真**的 URL 契约锁
#      （★ 它写着「这些断言派生自 Go handlers」 ★★）⇒ ★★ 但它断言的是**手抄的 URL 字面量**
#      ⇒ ★★ 抄错了没有任何东西会红 ⇒ ★★ 而「抄」本身就是漂移源 ★★；
#   ② 后端侧：★ `RoutePaths` 只有 **6 条静态路由** ⇒ ★★ 而前端实际调用 **20 条**
#      （★ 含 5 条**动态子路由** ★★）⇒ ★★ 那 5 条子路由**没有任何可达性钉测** ★★。
#   ⇒ ★★ 两边都绿、★ 而它们之间**没有交集校验** ⇒ ★★ 任一侧改路径 ⇒ 另一侧不红
#      ⇒ ★★ 运行时 404 ⇒ ★★ **只有真机 E2E 才能发现**（★ 而真机 E2E 不在 CI 里 ★★）。
#
# ★ 为什么不用「再抄一份清单对一次」：★ 那只会多一份会漂移的清单。
#   本门**从两个源头各自抽事实**、再求交集：
#     · 前端：**实际发出的 URL 模板**（★ 从 TS 源码里抽、★ 不是手挑 ★★）
#     · 后端：**生产同形 mux**（★ 仓内真实注册路径逐条注册进去 ★★）
#   ⇒ ★★ 读数直接来自**真实 mux 的路由结果**、★ 不是文本比对 ★★
#   ⇒ ★★ 归属判定用 Go 的 `ServeMux.Handler(req)`（★ 直接返回**匹配到的模式串** ★★）
#      ⇒ ⇒ 「这条路径归不归会话分析包管」是**运行时的既成事实** ★★
#
# ★ 判据的三个事实：★ ① 谁接住了（pattern 串）★ ② 本包自己能不能接住 ★ ③ 真发的状态码
#   ⇒ ★★ **不看状态码是不够的**：★ 家族里有一条**兜底子树** `/api/admin/session-analytics/`
#     （★ main.go 注册 ★★）⇒ ★★ **它让 404 检测失效**（★ 任何多段路径都能落进它 ★★）
#     ⇒ ⇒ 必须直接看「谁接住了」 ★★
#
# ★ 运行时依赖：**只有 Go**（★ 零外部依赖、★ 不连任何数据库 ★★）
#   ⇒ 实测墙钟 **≈7s**（★ 缓存热；★ 冷编译另计 ★★）
.PHONY: guards-sa-front-end-contracts
guards-sa-front-end-contracts: ## 会话分析前端 API 路径 × 后端路由 交叉对拍门（★ 慢门 · 纯 Go · 不连库）
	@$(GO) test ./cmd/gateway/ -run 'TestSessionAnalyticsFrontEndPath' -count=1 -timeout=600s

# ── 跨文档登记册一致性门 ─────────────────────────────────────────────────
#
# ★ 2026-11-02 第二十二轮：仓里有**两份**审计档，各带一份**登记册**：
#   · docs/audit/2026-11-02-上游4xx被记成节点不健康-下一轮修复项.md（主档）
#   · docs/12小时内修订审计-2026-11-02-0350.md（兄弟档）
#   ⇒ **一份更新了、另一份没更新** = **静默分叉**：后来者照着旧登记册会把
#     **已闭合**的项重新开一遍（而那项的「重新实现」往往会把后来者引回
#     被否过的方向）⇒ ⇒ 两份登记册必须在**状态**上互相对拍。
# ★ 本门判据：主档标闭合 ⇒ 兄弟档不得仍写「❌ 登记」、该行必须带闭合标记、
#   该行不得整行消失；兄弟档 §六 每项必须带状态标记、头部声明项数不得与
#   §六 脱节、条目数不得少于棘轮下限；「仍开」集合两档必须**双向等价**。
# ★ **有调用方**：挂在 `guards` 与 `guards-fast` 两处 —— `guards-fast` 是
#   codeup Flow（.workflow/main-verify.yml）里**唯一**被调用的守卫入口 ⇒
#   本门因此在真正在跑的 CI 里会被执行（§507「门没有调用方 = 声明不是门」）。
#   实测约 0.1s、零外部依赖、bash 3.2 可跑（无 bash4 特性）。
.PHONY: guards-audit-ledger
guards-audit-ledger: ## 跨文档登记册一致性门（两份审计档的登记项状态必须一致）
	@bash tests/audit_ledger_consistency_test.sh
	@if command -v python3 >/dev/null 2>&1; then \
		python3 scripts/audit/registered-items-balance-2026-11-11.py; \
	else \
		echo "⚠️ 跳过登记项计数守恒门：本机无 python3（★ 不因缺解释器让整门红）"; \
	fi

# ── 基线副本一致性门 ───────────────────────────────────────────────────────
#
# ★ 2026-11-09（第 0 批零风险清理 · 项2）：基线 SQL（00-prereqs / 01-schema /
#   02-seed）在仓内各有**三处**副本：
#     sql/schema/（SSOT 正典）/ installer/.../embeddata/（新装库 //go:embed）/
#     deploy/sql/schemas/baseline/（随包分发基线）
#   ⇒ 9 个实体必须**逐字节相同**，否则新装库与存量库的形状分叉。
#
# ★ 为什么**又**有一道 shell 门（Go 门已在 ./sql/schema 里，见
#   sql/schema/baseline_copies_identity_test.go）：
#   ① Go 门**只报红不修** ⇒ ★ 人需要一条**能修**的命令 ⇒ 本脚本的 --apply
#      就是那条命令（从 SSOT 同步两份副本）⇒ ⇒ 「手改三处」这个动作消失了；
#   ② Go 门住在 GUARD_PACKAGES（快门），本门**额外**把同一不变量落成
#      「一条可执行的、任何人可跑的」检查（★ 排查时不用先会 go test）。
#
# ★ 实测：9 次 cmp（合计 ~1.2MB）⇒ **毫秒级**、零外部依赖、bash 3.2 可跑
#   ⇒ ⇒ **进 guards-fast**（codeup Flow 的唯一守卫入口 ⇒ 真正在 CI 上跑）。
#
# ★ **有调用方**（make guards / make guards-fast）⇒ 按本仓纪律
#   「门没有调用方 = 声明不是门」，它**是门**，不是文件。
.PHONY: guards-baseline-copies
guards-baseline-copies: ## 基线副本一致性门（三份基线 × 三处副本，逐字节；漂移即红，--apply 可修）
	@bash scripts/checks/sync-baseline-copies.sh --check

.PHONY: guards-win-baseline
guards-win-baseline: ## Windows 全量测试基线门（bash scripts/guards/check-win-test-baseline.sh <日志>；无参=自跑全量，约 10 分钟）
	@bash scripts/guards/check-win-test-baseline.sh $(WIN_TEST_LOG)

# ★★★ 2026-10-24 magpie 对齐轮 §3.17：**在跑的 CI 载体专用 target**。
#
#   起因（★ 本轮实测推翻了自己审计档 §3.16.3 的结论）：
#     ① 本仓远端是 codeup.aliyun.com（`git remote -v` 实测）⇒ **`.github/workflows/`
#        里的 9 个 workflow 在本仓从来不在任何在跑的 CI 里**。
#     ② ⇒ `make guards` 的**唯一**调用方（`.github/workflows/audit-guards-ci.yml`）
#        **不在执行路径上** ⇒ ★★ **整个审计守卫体系在 CI 上是空转的**。
#     ③ 而 `guards-sync.sh` 的「专用门还在」判据只 grep `.github/workflows/`
#        ⇒ 它证明的是「**文件还在**」，不是「**门在跑**」⇒ ★ 自证型门的第四形态。
#     ④ ⇒ 本仓**真正在跑的**流水线载体是 codeup Flow（`.workflow/main-verify.yml`）。
#
#   本 target 的定位：**只跑 CI 预算内的部分**。
#     · 快门（GUARD_PACKAGES）—— ★ **2026-10 月的 4 核 Linux 读数**：116s 墙钟、
#       最慢单包 14.3s（★ 该读数**已过期**：★ 期间上游新增了大量门文件与重测试 ⇒
#       ★ ★ 本轮 2026-11-09 本机**门内**实测最慢单包已是 **268.823s**（★ 隔离跑只有
#       ★ ★ 170~189s ⇒ ★★ **门内才是要用的那一档**）⇒ ★★★ ★ ★ **预算同步由 120s 提到
#       ★ ★ 600s**，★ 理由与数据见 `guards` target 上方那段注释）
#       ⇒ ★★★ **预算上限只放宽「不腰斩」，不放宽任何判据**。
#     · ★ **慢门（scripts/ursmcheck）不进 CI**：4 核 Linux 实测 **767s（13 分钟）**
#       ⇒ codeup Flow 的常规 job 预算装不下；且它依赖 `python3` 与 bash 工具链
#       （alpine 实测因缺 python3 而红——那是**环境缺件**，不是代码缺陷）。
#       ⇒ 慢门留在本地 `make guards` 与官方门 `verify.sh` 的 `go test ./...` 里。
#     · installer 跨模块门：实测 ~20~30s，同样零外部依赖 ⇒ 一并接进 CI。
#
#   ⇒ 新增这个 target 的意义：让「登记进 GUARD_PACKAGES」这件事**真的有 CI 在跑**。
.PHONY: guards-fast
# scripts/tools/archive_block.py —— 仓内**唯一**的台账块归档实现（★ L253 轮落仓 ★）。
#
# ★ 2026-12-01 L271 轮接线：★ 此前这个工具的 16 个 selftest 样例**没有任何门或 CI 调用** ★
#   ⇒ ⇒ ★ 全仓检索（★ `.go` / `.sh` / `.yml` / `Makefile` ★）⇒ ★ 引用数 0（★ 只有 Go 侧门**注释**里提到它 ★）★★
#   ⇒ ⇒ ★ ⇒ ★ L258 轮修掉的那 5 条缺陷、★ 以及钉住它们的 16 个负控 ★
#   ⇒ ⇒ ★ ⇒ ★ **在 CI 上一次都不会跑** ⇒ ⇒ ★ **负控形同虚设** ★
#   ⇒ ⇒ ★ ⇒ ★ 而它是**唯一**能搬归档块的工具 ⇒ ★ 它坏了没人知道 ⇒ ★ 直到下次归档出事 ★★
#   ⇒ ⇒ ★ ⇒ ★ 故本轮把它接成**快门**：★ CI 的 `audit-guards` job 跑 `make guards-fast` ★
#   ⇒ ⇒ ★ ⇒ ★ ⇒ ★ ⇒ ⇒ **门 ＝ 「跑它的 selftest」** ⇒ ★ ⇒ ★ **自带自证**（★ 文件不在 ⇒ ★ 门红 ★）
#   ⇒ ⇒ ★ ⇒ ★ ⇒ ★ ⇒ ⇒ **零新依赖**：★ CI 镜像**已有** `python3`（★ 既有先例：★
#   ⇒ ⇒ ★ ⇒ ★ ⇒ ★ ⇒ ⇒ `market_price_sync_accounting_test.py` ★）⇒ ★ ⇒ ★ 且**不新增 git 依赖**（★ CI 必有 git ★）★★
#   ⇒ ⇒ ★ ⇒ ★ ⇒ ★ ⇒ ⇒ **★ 本门在 `guards-fast` 里 ⇒ ★ 所以它**进载体** ★（★ 沿 L199 轮那条教训：★
#   ⇒ ⇒ ★ ⇒ ★ ⇒ ★ ⇒ ⇒ 「★ 新加的步永远轮不到跑 ★」★）★★
.PHONY: guards-archive-tool
guards-archive-tool: ## 归档工具自测门（快门 · 跑 `scripts/tools/archive_block.py selftest` 的全量样例（★ 条数运行时数出 ★）＋ **归档车道可用性门** ＋ **段头形态归属门** ＋ **声明提交路径门（★ L369 轮接进 ⇒ 此前无调用方从未自动跑 ★）** ＋ **本门自己的 CI 接线自证**）
	@python3 $(CURDIR)/scripts/tools/archive_block.py selftest
	@bash $(CURDIR)/tests/archive_tool_liveness_test.sh
	@bash $(CURDIR)/tests/archive_tool_forms_test.sh
	@bash $(CURDIR)/scripts/tools/test_archive_declare_commit.sh
	@bash $(CURDIR)/tests/archive_tool_ci_wiring_test.sh

guards-fast: guards-archive-tool guards-installer guards-shell guards-script-refs guards-deploy-health-assert guards-audit-ledger guards-gate-scripts guards-baseline-copies guards-ir-conversion guards-candidate-cache-sync guards-deploy-ledger-selftest guards-select-star-order-selftest guards-maestro-flow-anchor guards-maestro-flow-asset guards-deploy-site-domain guards-freellm-landing guards-trusted-proxy-cidrs guards-push-ff-guard guards-worktree-rollback nodestatecache-fast ## 运行**CI 预算内**的审计守卫（快门 + **Maestro flow 锚点存在性门** + installer 跨模块门 + shell 门 + 跨文档登记册门 + 门脚本接线门 + **工作树回滚探测门（★ L509 轮接进快门 ⇒ 守「索引/工作树整体回退到旧快照 + 版本回退」那个形态 ★）** + **归档工具自测门（★ 全量 selftest 样例、★ 条数运行时数出 ★）** + 基线副本一致性门 + IR 协议转换层门 + 跨实例候选缓存同步门 + **部署通道覆盖门的夹具测试（方案 C · 七臂 · 纯 shell 零依赖）** + **站点域声明门（★ L357 轮接进快门 ⇒ 此前无调用方从未自动跑 ★）** + **FreeLLM 落点单一真源门（★ L361 轮接进快门 ⇒ 守「启动期与请求期不共用解析」那个形态 ★）** + **推送快进前置检查门（★ L384 轮接进快门 ⇒ 守「强推会覆盖对侧提交」那个形态 ★）** + **nodestatecache 功能门（★ L455 轮接进快门 ⇒ 该包 1629 行测试此前在 CI 从不跑 ★）**；不含 ursmcheck 慢门）
	$(GO) test $(GUARD_PACKAGES) -count=1 -timeout=600s

# nodestatecache-fast —— domains/nodestatecache 的**功能门**快门腿
# （★ 2026-12-21 L455／第 324 轮 · R4 ★）。
#
# ★★ 为什么单独一条腿（★ 而不是直接把它塞进 GUARD_PACKAGES）★★
#
#	★ 该包有 1629 行测试，分两类：
#	  · **功能门**（bitmap / registry / selector / reconcile / stats / record …）
#	    ⇒ 纯内存、毫秒级 ⇒ 与宿主负载**无关** ⇒ ★ 该随时跑
#	  · **性能门**（TestSelectP99Under1ms / TestSelectAllocationsBounded）
#	    ⇒ 墙钟口径 ⇒ ★ 对宿主负载**敏感**
#
#	★ 为什么性能门不能进快门 ★
#
#	—— 实测（LESSONS.md:3187 / :18469）：★ 同一份代码上 p99 读数漂移
#	  **3.97ms → 34.79ms**（8.8 倍），而 p50 恒为 ~60–66µs
#	  ⇒ 归因是**宿主调度延迟**（慢样本 CPU 仅占墙钟 1%），不是计算变慢。
#	—— ⇒ 进快门 ⇒ 「宿主当时忙不忙」变成 CI 的**随机失败源**
#	—— ⇒ ★ 那不是门，是定时炸弹 ⇒ ★ 性能门留在**慢门**（3600s 预算、专机/低负载）
#	—— ⇒ ★ 慢门的红才是「真性能退化」，而不是「当时机器忙」
#
#	★ 怎么只跑功能门 ★
#
#	—— 该包的性能门**自带 skip 条件**：
#	  `if testing.Short() || raceEnabled { t.Skip(...) }`
#	—— ⇒ ★ 快门用 `-short` ⇒ ★ 性能门自动 skip、功能门照跑
#	—— ⇒ ★ **零代码改动**就完成了拆分（不新增 build tag、不改门文件）
#	—— ⇒ ★ 慢门**不带** `-short` ⇒ 性能门照跑 ⇒ 性能门仍有牙齿
nodestatecache-fast: ## domains/nodestatecache 的功能门（-short ⇒ 性能门自动 skip）
	$(GO) test ./domains/nodestatecache -short -count=1 -timeout=120s

# scripts/deploy-seamless-site_domain_test.sh —— 站点域声明门（★ 2026-12-04 落仓、
# ★ 2026-12-05 L357 轮接线进快门 ★）。
#
# ★★ 为什么必须接进 guards-fast（★ 否则这批判据在 CI 上是死的 ★）：
#   · 本仓唯一在跑的载体是 `.workflow/main-verify.yml` ⇒ ★ 它跑的是 `make guards-fast`
#   ⇒ ★ 而 guards-fast 此前**只跑 `go test $(GUARD_PACKAGES)` + 若干 target** ⇒
#   ⇒ ★ **这个 shell 门没有任何调用方** ⇒ ⇒ **在 CI 上一次都没跑过**
#   （★ 同 R69 那条判词：**「一门没人跑的守卫是文档，不是门」** ★）。
#   · ★ 实测成本：**6 项检查 / <1s**（★ 纯 bash3.2、★ 零编译、★ 零外部依赖、
#     ★ 只 grep 两个部署脚本 ★）⇒ ⇒ 远在快门预算内。
#   · ★ 门判什么：★ seamless 部署路径必须检查「站点域/显式兄弟 URL 已声明」、
#     ★ 告警必须含可操作手工命令、★ 告警指向 SSOT、★ 绝不覆盖运维已有声明、
#     ★ 不得凭猜测注入域值（★ 共 6 项 ★）。
.PHONY: guards-deploy-site-domain
guards-deploy-site-domain: ## 站点域声明门（快门 · 纯 bash3.2 · 零依赖 · L357 轮接进 CI 快门族）
	@bash $(CURDIR)/scripts/deploy-seamless-site_domain_test.sh

# scripts/freellm-landing-single-source_test.sh —— 「FreeLLM 落点单一真源」门
# （★ 2026-12-06 L361 轮落仓并接线 ★）。
#
# ★★ 为什么必须接进 guards-fast（★ 否则这批判据在 CI 上是死的 ★）：
#   · 本仓唯一在跑的载体是 `.workflow/main-verify.yml` ⇒ ★ 它跑的是 `make guards-fast`
#   ⇒ ★ 而此前**没有**任何门看守「启动期与请求期是否共用同一套落点解析」★
#   ⇒ ★ ★ 而这正是 L361 轮实测坐实的那个真缺陷的**形态** ★
#   ⇒ ★ ⇒ 本门就是那道缺陷的**形态守卫**（★ L358轮那条教训：**「一门没人跑的
#   ★   守卫是文档，不是门」** ★）。
#
# ★ 实测成本：**7 项检查 / <1s**（★ 纯 bash3.2、★ 零编译、★ 零外部依赖 ★）
#   ⇒ ⇒ 远在快门预算内。
#
# ★ 门判什么（★ 共 7 项 ★）：
#   ① 启动侧不许自己读 env（★ 否则它就是第二套解析 ★）
#   ② 启动侧必须消费 admin包的单一真源
#   ③ 请求期与启动期必须指向同一个函数（★ 同构由构造保证 ★）
#   ④ 共享真源必须真的做形态校验（★ 不许退化成原样透传 ★）
#   ⑤ 共享真源必须真的做站点域归一化
#   ⑥ 请求期不许保留用不到的 *http.Request 参数（★ 那会误导读者 ★）
#   ⑦ 负控自证（★ 变异 ⇒ 本门自己必须红 ★）
#
# ★★ 与钉测的边界（★ 说清 ★）：★ 本门守**形态**（★ 有没有两份解析 ★）、
# ★ 而「落点算得对不对」由 `cmd/gateway/freellm_visibility_init_test.go` 的
# ★ 逐形态钉测守（★ 13 形态 × 独立硬编码期望值 ★）⇒ ★ 两者互补 ★
.PHONY: guards-freellm-landing
guards-freellm-landing: ## FreeLLM 落点单一真源门（快门 · 纯 bash3.2 · 零依赖 · L361 轮接进 CI 快门族）
	@bash $(CURDIR)/scripts/freellm-landing-single-source_test.sh

# tests/freellm_trusted_proxy_cidrs_test.sh —— 「trusted-proxy 白名单」配置契约门
# （★ 2026-12-06 L361 轮落仓并接线 ★）。
#
# ★★ 为什么必须接进 guards-fast（★ 否则这批判据在 CI 上是死的 ★）★★
#   · 本仓唯一在跑的载体是 `.workflow/main-verify.yml` ⇒ ★ 它跑的是 `make guards-fast`
#   · ★ 而这条门守的正是【L361 轮实测出来的一个真实配置缺陷】★★
#
# ★★ 那条缺陷（★ 逐条实测 ★）★★
#   ★ 内置默认表（★ `config/config.go#defaultTrustedProxyCIDRs` ★）＝
#   ★ `127.0.0.1/32,::1/128`（★ loopback ★）
#   ★ 而【本仓三台的 nginx 与网关【都同机】】（★ 实测：★ upstream 逐字是
#   ★ `127.0.0.1:8781` ★）⇒ ★ **nginx 转发时的直接对端就是 loopback** ★
#   ★ ⇒ ★ ⇒ **⇒ 白名单不含 loopback ⇒ nginx 设的 `X-Real-IP $remote_addr`
#   ★   （★ 真实客户端 IP ★）永远不被采信** ★
#   ★ ⇒ ★ ⇒ 而【L361 轮之前、★ 仓内 env 样例给的正是
#   ★ `10.0.0.0/8,192.168.0.0/16`】★ ⇒ ★ ★ **照样例部署、★ 就【必然】
#   ★   拿不到真实客户端 IP** ★ ★
#
# ★ 门判什么（★ 4 项 ★）：★ ① 样例不得设成不含 loopback 的宽泛网段 ★
# ★ ② 样例不得设成宽泛内网段（★ 会让该网段内任何主机都能伪造 XFF ★）
# ★ ③ 内置默认表必须覆盖 loopback ★ ④ 负控自证（★ 改回宽泛网段 ⇒ 本门红 ★）
.PHONY: guards-trusted-proxy-cidrs
guards-trusted-proxy-cidrs: ## trusted-proxy 白名单配置契约门（快门 · 纯 bash3.2 · 零依赖 · L361 轮接进 CI 快门族）
	@bash $(CURDIR)/tests/freellm_trusted_proxy_cidrs_test.sh

# scripts/checks/push-ff-guard.sh —— 「推送必须快进」的可执行前置检查
# （★ 2026-12-06 L384 轮落仓并接线 ★）。
#
# ★★ 为什么这道门必须存在（★ 一条我自己实测出来的事故机制 ★★）★★
#   ★ 本仓是**多车道共享仓**（origin=codeup 部署链 ＋ github 本车道链 ＋
#   ★ codeup 与 origin 同 URL）⇒ ★ **同一个 main 上有并发车道在推** ★
#   ★ ⇒ ★ 推之前必须确认「我这次推是快进」⇒ ★ 否则会覆盖对侧提交 ★
#
#   ★★★ 而【实测坐实的三件事】★★★（★ 不是推断 ★）：
#   ① 普通 `git push`（非快进）⇒ **git 自己会拦**（rc=1、报
#      `! [rejected] ... (non-fast-forward)`）⇒ ★ ⇒ **普通 push 不需要这道门**
#   ② `git push --force` ⇒ **git 不会拦**（rc=0、报 `(forced update)`）
#      ⇒ ★ ★ 远端 tip 被直接改写、★ 对侧提交无声消失 ★ ★
#   ③ `git push --force-with-lease` ⇒ **同样不会拦**（rc=0）⇒ ★ ★ 而它的
#      「lease」拿的是【本地陈旧的 remote-tracking ref】⇒ ★ **对侧刚推的
#      提交、★ 只要本机还没 fetch、★ lease 就认为「没人动过」** ⇒ ★ ⇒
#      **它给人「我加了保护」的安全感、★ 而实际保护的是陈旧状态** ★ ★
#
#   ★★ ⇒ ★ **真正的洞**＝「我以为加了 lease 就安全了」＋「本机没先 fetch」
#   ★★ ⇒ ★★ **两个条件同时成立 ⇒ 对侧提交被覆盖、★ 而没有任何门会红** ★★
#   ★★ ⇒ ★★ 而【我自己就是这么出的事故】（★ 2026-12-06 那次强推覆盖了对侧
#   ★★   的 README 压缩更新 ★★ ⇒ ★★ 事后靠 `git show <sha>:README.md` 手工恢复 ★）
#
#   ★★ ⇒ ★★ 而【本仓现有的一切守卫都拦不住它】★★：
#   ★   · `.githooks/pre-push` ⇒ ★ **实测未安装**（★ 全部 4 个 worktree 的
#   ★     `core.hooksPath` 都未设、★ `.git/hooks/pre-push` 都不存在 ★）
#   ★   · 且它第 45–46 行 `if [[ "$remote_url" != *"github.com"* ]]; then exit 0`
#   ★     ⇒ ★ ★ **推 origin/codeup（★ 部署链 ★）时全部守卫早退** ★
#   ★   · `scripts/dual-remote-check.sh` ⇒ ★ 实测**只报告不拦**、★ 且**无任何
#   ★     调用方** ⇒ ★ 连「报告」都不在执行路径上 ★
#   ★ ⇒ ★★ ⇒ **一道门都没有** ★★
#
# ★★ 而【本门的设计要点】★★（★ 每条都是实测逼出来的 ★）：
#   ① **用 `git ls-remote` 拿远端真值**、★ **不用** remote-tracking
#      ⇒ ★ 因为 remote-tracking 陈旧**正是那个洞的成因**
#   ② **只拦非快进覆盖**、★ 不拦正常 FF 推送 ⇒ ★ 零误报
#   ③ **只对【已存在的远端 ref】裁决**；★ 新分支首推不拦
#   ④ **对侧车道（github）不在裁决面内** ⇒ ★ 推它与推 origin 互不覆盖
#   ⑤ **只读**：★ 全程不写远端、★ 不 merge、★ 不改工作树 ⇒ ★ 零风险
#
# ★★ 而【为什么这个 target 【只提供检查、★ 不自动改任何东西】】★★
#   ★ 它是一个**前置检查**（★ 人或 CI 在推之前调用 ★）⇒ ★ 它**报告并给出
#   ★   正确动作**、★ **绝不代替人去 merge** ★ ⇒ ★ 合并策略属 owner 裁决 ★
#
# ★ 门判什么（★ 12 条判据、★ 含真负控 ★）：★ ① 被验脚本存在可执行 ★
# ★ ② 行为臂三形态（★ 落后/分叉 ⇒ rc=1；★ 真快进 ⇒ rc=0；★ 新分支 ⇒ rc=0 ★）
# ★ ③ **远端真值臂**（★ tracking 故意陈旧时仍必须判红 ⇒ ★ 若实现改用
# ★   tracking、★ 这一臂就假绿 ★）★ ④ 载体臂（★ 本门在真载体里有非注释行
# ★   调用方 ★）★ ⑤ 恒绿护栏 ★ ⑥ **负控自证**（★ 把被测对象换成「恒放行」
# ★   变异体、★ 用同一组判据重跑本门 ⇒ ★ 本门必须整体红 ★）★
.PHONY: guards-push-ff-guard
guards-push-ff-guard: ## 推送快进前置检查门（快门 · 纯 bash3.2 + git · 零外部依赖 · L384 轮接进 CI 快门族）
	@bash $(CURDIR)/tests/push_ff_guard_test.sh

# scripts/checks/worktree-rollback-guard.sh —— 「工作树/索引整体回滚 + 版本回退」探测门。
#
# ★ L509／第 377 轮（12h 修订审计 F6，P3 收口）接线：
#   · 被验对象 scripts/checks/worktree-rollback-guard.sh（纯 bash3.2 + git、零外部依赖）：
#     ① 整树快照回退（git write-tree 逐字等于祖先提交树）⇒ BLOCKED；
#     ② 部分回退（checkout <old> -- . 形态、近窗祖先扫描）⇒ BLOCKED；
#     ③ 版本单调性（VERSION/version.json 的 build_seq 在工作树与索引中都只许前进）⇒ BLOCKED。
#   · 本门 tests/worktree_rollback_guard_test.sh：10 个行为形态 + 载体臂 + 恒绿护栏 + 负控自证。
#   · 载体：本目标同时挂 guards 与 guards-fast（CI audit-guards 跑 make guards-fast）。
#   · 部署前置检查接入：scripts/deploy-pre-gate.sh 的 G0（非 git 工作树 ⇒ 显式 SKIP）。
.PHONY: guards-worktree-rollback
guards-worktree-rollback: ## 工作树回滚探测门（快门 · 纯 bash3.2 + git · 零外部依赖 · L509 轮接进 CI 快门族）
	@bash $(CURDIR)/tests/worktree_rollback_guard_test.sh

# scripts/guards/check-shell-fullwidth-var.sh —— 「裸 $VAR 紧跟非 ASCII 字节」门。
#
# ★ 2026-10-22 R107 轮（12h 审计 C5）接线：此前这个 shell 门**没有任何调用方**
#   （全仓检索排除 docs/ ⇒ 引用数 0：无 CI workflow、无 Makefile 目标、无脚本调用）
#   ⇒ CI 真正执行的是 Go 门（scripts/ursmcheck/cjk_var_expansion_test.go），
#     而这个 shell 版覆盖 703 个 .sh + .bash（含未跟踪文件）却**无人运行**
#     ⇒ 它的枚举面/判据会**静默腐坏**，而既往审计的修复表把它列为「门（已修）」。
#   ⇒ 两个门判据同源、扫描面已对齐（vendor 等跳过集逐项一致）⇒ 现在可以安全接线。
#   ⇒ 约 1~2s，无外部依赖。
#
# ★★ 2026-10-24 R147 轮（12h 审计）：★ **上面那句「判据同源」曾经变成假话**。
#   · 接线那天（10-22 12:55）两门确实同口径；
#   · 但 Go 门在 3c9e42d41（10-23 07:21）**升级了扫描器**
#     （加了「尾随注释」与「`\$` 转义」两条口径）⇒ **shell 门没跟着升**
#     ⇒ 两门判据漂移 ⇒ 976a2b8de（10-24 01:32，窗口内）声称
#       「收口【origin/main 上就红】的 CJK 门」时**只收了 Go 侧**
#       ⇒ shell 侧一直红 ⇒ **origin/main 上 `make guards` 就是红的**
#       （pristine 对拍实测 rc=1，报 5 处，**全是假阳性**：
#         2 处尾随注释 + 3 处转义美元 `\$remote_addr`）。
#   ⇒ 本轮把 shell 门的判据**对齐到 Go 门**（改门不改那 5 处代码 ——
#     那 5 处的写法是对的，改代码会破坏断言语义），
#     并新增 scripts/ursmcheck/shell_fullwidth_var_gate_test.go
#     **把「两门同源」钉成可执行断言**（同一个合成语料喂两门 ⇒ 比对命中集合；
#       变异台实测：把旧门换回去 ⇒ 3 条测试全红）。
#   ⇒ ★ 扫描面**故意**仍比 Go 门宽：Go 门只扫 git 追踪的文件（它要拿读数
#     对棘轮登记册 ⇒ 读数必须确定）；shell 门扫「已跟踪 ∪ 未跟踪未忽略」
#     ⇒ 新写好还没 git add 的脚本也在视野里 ⇒ 本门无登记册 ⇒ 宽面不引入不确定性。
.PHONY: guards-shell guards-shell-vacuous guards-shell-syntax
guards-shell: guards-shell-vacuous guards-shell-mktemp guards-shell-backtick guards-shell-syntax ## 全角变量 shell 门（判据与 Go 门逐字一致；扫描面含未跟踪文件，比 Go 门宽）＋ **判据恒真 shell 门**（★ 2026-11-23 L33 二轮新增）＋ **反引号命令替换门**（★ 2026-11-24 L34 四轮新增）＋ **shell 语法解析全仓门**（★ 2026-12-01 新增）
# ★★ 2026-12-01 L228 轮：★ 退出码 3 ＝ **「本机不适用」**（★ 不是「通过」★）
#   ⇒ ★ 该门现在有**三种结论**：0 绿／1 红／2 门自己不可信／3 本机无适用对象
#   ⇒ ⇒ ★ 「不适用」必须**显式打印**（★ 不许静默 ⇒ 更不许被读成绿 ★）
	@bash scripts/guards/check-shell-fullwidth-var.sh || { rc=$$?; \
	  if [ $$rc -eq 3 ]; then \
	    echo "★ shell 全角变量门：本机**不适用**（★ 不是「通过」、★ 也不是「红」 ★）—— ★ 本机没有具备「全角标点并入变量名」形态的解释器（★ 例如只有 bash 5 的 Linux 载体 ★）"; \
	    exit 0; \
	  fi; \
	  exit $$rc; \
	}
# ★★ 2026-11-23 L33 二轮新增：★ 「判据恒真」shell 门 ★★
#   ★ 起因：★ 本轮给「空库新装烟测门」扩第三阶段时，★ 写出了
#     `if (grep -q "…" "$LOG" || true); then` ⇒ ★★ **`if` 条件恒为真** ⇒ ★★
#     ★★ 「跳过」恒判绿、★ 「重放」恒判红 ⇒ ★★ 门输出**自相矛盾**
#     （★ 「✔ 被跳过」与「✘ 被重放」同时出现）★★。
#   ★ ⇒ ★ 「判据恒真」是**门自己发现不了**的缺陷类别（★ 门不会知道自己恒真）★★
#     ⇒ ⇒ 必须由**另一道门**盯 ⇒ ★ 本门专盯这一类。
#   ★ 纯静态（★ 只用 git ＋ awk ＋ grep）⇒ ★ 约 1~2s、★ 无外部依赖
#     ⇒ ⇒ 与全角变量门**同族**（★ 同在 `guards-shell` 目标、★ 同进 CI 快门族）。
#   ★ 变异自证（★ 本轮实测）：★ 注入 `if (grep -q … || true); then` ⇒
#     ★★ 门红（★ 精确到 文件:行）★★；★ 移除 ⇒ ★★ 绿（★ 868 个脚本 0 命中）★★。
guards-shell-vacuous: ## 「判据恒真」shell 门（★ `|| true` 落在 if/elif/while 条件位 ⇒ 判据永远成立）
	@bash scripts/guards/check-shell-vacuous-assertion.sh

# ★★ 「mktemp 模板」跨平台门（★ 2026-11-24 新增 ★★）
# ★ 起因：★ **在生产 Linux 上真跑一道 macOS 上跑过的门** ⇒ ★ 实测发现
# ★   `mktemp -t <模板>` 在 **GNU coreutils（Linux）要求模板含 ≥3 个 X**、
# ★   而 **macOS 容忍没有 X** ⇒ ★ ⇒ **同一道门在生产 Linux 上会直接坏掉** ★
# ★ ⇒ ★ 而本轮实测这类写法在仓里有 **5 处**（★ 含「空库新装烟测门」的 4 处 ★）
# ★ ⇒ ★ ⇒ **在 macOS 上永远暴露不出、★ 只在生产上炸** ★★
# ★ ⇒ ★ ⇒ 本门把「模板必须含 ≥3 个 X」钉成断言 ⇒ ★ 纯静态、★ 约 1~2s
# ── G8 脚本引用存在性契约门（2027-01-02 新增 · 纯 python3 · 快门）────────────
# 判据见 scripts/checks/script-ref-contract-gate.sh：Makefile / 根级 *.mk / 根级 *.sh /
# scripts/**/*.sh 非注释行引用的 scripts|tools 路径与 Makefile.<name> 必须存在；缺失项
# 逐条登记在 script-ref-contract.allowlist（原因必填、只降不升——修好即删）。
.PHONY: guards-script-refs
guards-script-refs: ## G8 脚本引用存在性契约门（Makefile/脚本引用的 scripts 路径与 Makefile.* 必须存在，白名单只降不升）
	@bash scripts/checks/script-ref-contract-gate.sh
	@bash scripts/checks/script-ref-contract-gate.test.sh

# ── G5/G6 部署健康断言自测（2027-01-02 新增 · 纯 python3 · 快门）────────────
# 断言脚本：scripts/checks/deploy-health-assert.sh（部署后 healthz git_sha 非 -dirty 且
# 等于本次构建 SHA、status ok、ready true）；本目标只跑夹具自测，不访问网络。
.PHONY: guards-deploy-health-assert
guards-deploy-health-assert: ## G5/G6 部署健康断言夹具自测（healthz git_sha 非 -dirty 且等于构建 SHA）
	@bash scripts/checks/deploy-health-assert.test.sh

.PHONY: guards-shell-mktemp
guards-shell-mktemp: ## 「mktemp 模板」跨平台门（★ GNU coreutils 要求 ≥3 个 X、★ macOS 不要求 ⇒ 只在 Linux 上暴露）
	@bash scripts/guards/check-shell-mktemp-template.sh

# ★★ 2026-11-24 L34 四轮新增：★ 「反引号命令替换」shell 门 ★★
#   ★ 起因：★ **双引号串里的反引号会被 shell 真执行** ⇒ ★★ 报错文案里随手写一个
#   ★   反引号包裹的标识符 ⇒ ★★ **它会被真的执行**（★ 本轮实测：★ 在生产 211 上
#   ★   报 `sha256_file: command not found` ★★）⇒ ★ ⇒ 同一类缺陷连着两轮踩到 ⇒ 本门钉住
#   ★ 与「mktemp 模板」门**同族**：★ 同在 `guards-shell` 目标、★ 同进 CI 快门族 ★
#   ★ 纯 awk 实现（★ **不依赖 python3** ★★）⇒ codeup 载体（★ alpine、★ 无 python3 ★★）也能跑 ★
.PHONY: guards-shell-backtick
guards-shell-backtick: ## 「反引号命令替换」shell 门（★ 双引号串里的反引号会被 shell 真执行 ⇒ 报错文案里踩过两次）
	@bash scripts/guards/check-shell-backtick-substitution.sh

# ★★ 2026-12-01 新增：★ 「shell 语法解析」全仓门 ★★
#   ★ 起因：★ §17.8 那条真缺陷（★ `scripts/local-dev/apply-routing-mv-fixup.sh`
#     ★★ **bash 3.2 整份解析不过** ⇒ ★★ macOS 上它给出的「手动执行」指引**自己就是死的** ★★）
#     ⇒ ★★ 而当时**没有任何机器能拦它**（★ `guards-shell` 只有四道门、★ **没有一道看「能不能解析」** ★★；
#     ★★ 仓内唯一的 `bash -n` 扫**只覆盖 `scripts/user/` 的 5 个文件** ⇒ ★★ 缺陷本体在扫描面之外 ★★）★★
#   ★ 扫描面 = **第一行是 shell shebang** ∪ **`.sh`/`.bash` 扩展名**（★ 两个口径的并集 ★★
#     ⇒ ★★ 只按扩展名漏 7 个（★ `.githooks/pre-push`、`scripts/ssh`… ★★）；
#     ⇒ ★★ 只按 shebang 漏 9 个（★ 无 shebang 的 `.sh`/`.bash` ★★）★★
#   ★ 判据 = 逐文件 `bash -n`（★ **只能逐文件** ⇒ ★ `bash -n a b c` 只解析第一个 ★★）
#     ⇒ ★★ 并行用 `xargs -P`（★ 实测 -P 8 ⇒ 18s vs 串行 42s ★★）★★
#   ★★ **版本档口径（★ 如实登记 ★★）★★：★★ 载体只有 **bash 5.3** ⇒ ★★ **CI 上只覆盖 5.x 档** ★★
#     ⇒ ★★ **bash 3.2 档（★ §17.8 那个家族 ★★）在 CI 上跑不了** ⇒ ★★ 靠**宿主侧**跑 ★★
#     ⇒ ★★ 本门对**当前可用的每个 bash** 各跑一遍 ⇒ ★★ 宿主上自动覆盖 3.2 档 ★★
#   ★ 墙钟（★ 宿主负载下实测 ★★）：★ 单档 ≈18~25s ／ ★ 双档 ≈37~53s
#     ⇒ ★★ 载体上单档 ⇒ ★★ 预算影响在既有门的量级内（★ 对照 `deploy_prune_contract_test.sh` ≈21s ★★）★★
.PHONY: guards-shell-syntax
guards-shell-syntax: ## 「shell 语法解析」全仓门（★ 逐文件 `bash -n`；★ 载体覆盖 5.x 档、★ 宿主自动覆盖 3.2 档 ★★）
	@bash scripts/guards/check-shell-syntax-sweep.sh

# scripts/ursmcheck 的门文件（**数量实时取**，见文件头 URSMCHECK_GATE_COUNT；
# 比主门慢一个量级 ⇒ 独立 timeout）
# ★★ 2026-10-31 r1050 轮补记：★ 本行原本写死「165 个门文件」⇒ ★★ 上游 2026-11-09
#   ★★ 把它手改成「166 个」⇒ ★★★ **而当时的真值是 180** ⇒ ★★★ **写死的数字必漂**
#   ★★★ （★ 手改的那个数**当场就是错的** ⇒ ★★ 比不改更坏：★ 它看起来是「核对过的」）
#   ⇒ ⇒ ★★ 改为**不写死**：★ 门文件数由 `scripts/checks/guards-sync.sh` 的
#   ★★ `find` **实时数**给出（★ `make guards-sync` 可见）⇒ ★★ **数字从此不可能过期**。
# ★★ 2026-10-28 r1044 轮：慢门预算由 900s 提到 **1800s**（★ 与 verify.sh 的
#   ★ 全量测试腿**同一档** ⇒ ★★ 两处必须同步改）。
#   依据：★ 仓内自记该包实测 **840.111s / timeout 900s**（⇒ 当时余量只剩 ~60s，
#   ★ 见 scripts/ursmcheck/shell_fullwidth_var_gate_test.go）；★ 该轮隔离实测
#   ★ **1011.711s**（★ load 26.8/30.2/36.4 ⇒ 上界）⇒ ★★ **越过了 900s** ⇒ ⇒
#   ★★ 超时被 SIGKILL ⇒ ★★ `testing` 的 panic 在 alarm goroutine 里 ⇒ 其它 goroutine
#   ★★ 的 `defer` 不执行 ⇒ ★★ **被跟踪的台账静默留空** ⇒ ⇒ 预算必须给足。
# ★★ 2026-10-30 r1050 轮：**回填当前实测数**（★ r1044 轮 §六-⑤ 登记的
#   「每轮结束前重新量一次慢门包的耗时并更新预算注释里的实测数」⇒ ★★ 预算与实测
#   的差就是余量 ⇒ ★★ **注释里的读数会自己过期** ⇒ 必须有人回填）。
#   本轮实测（`make guards-ursmcheck`，HEAD 5a4150440）：★ **1122.817s**
#   （load 6.32/5.12/3.47 ⇒ ★ 负载远低于 1011.711s 那次的 26.8/30.2/36.4）
#   ⇒ ★★★ **在更轻的负载下反而更慢** ⇒ ⇒ **不是负载抬高的上界，是包真的变重了**
#   （★ 上游 10 个提交里 `installer/internal/dbinit/runner.go` 改 194 行、
#   ★ 多个台账 TSV 大改 ⇒ 门要重算的比值更大）。
#   ⇒ ★★ 余量由「~1.8x」收窄到 **1800/1122.817 ≈ 1.60x** ⇒ ★★ **仍然够用**
#   （⇒ 预算不必再提；★ 但余量已非「宽松」，下一轮若继续变重需重新评估）。
.PHONY: guards-ursmcheck
.PHONY: guards-ursmcheck-isolated
guards-ursmcheck-isolated: ## PostgreSQL 17 + Docker 隔离全量检查，任何跳过或失败均阻断
	python3 -B -m unittest discover -s tests -p test_ursm_isolated.py
	python3 -B scripts/run-ursm-isolated.py

guards-ursmcheck: ## scripts/ursmcheck 全量门（@URSMCK_GATE_COUNT@ 个门文件；★ 实时数，与 scripts/checks/guards-sync.sh 的 find 同源；★ 2026-11-13 起**不含**掏空门家族——那批门拆到 guards-hollowout 专用通道）
	$(GO) test $(GUARD_PACKAGES_SLOW) -count=1 -timeout=3600s
# ★★ 2026-11-13 拆通道轮：7200s → **3600s**。掏空门家族（tsv_hollowout_gate /
#   structured_registry_hollowout / 两个 negative_control）已挂 `ursmhollowout`
#   build tag ⇒ 不再进默认构建 ⇒ 本通道的包重回到静态门口径（历史上带掏空门
#   实测 1122.817s；拆出后 ≈900-1100s）⇒ 3600s ≈ 3x 余量。
#   ★ 掏空门家族的去处 = 下面的 guards-hollowout（★ 门没有调用方 = 不是门）。
# ★★ 2026-11-13（53 增量移交轮）：1800s → **3600s**（与 `make test` / `verify.sh`
#   # 全量腿**三处同档**，依据见 make test 上方的 2026-11-13 段：掏空门在冷构建图上
#   # 单门 36min+、45m×2 单包实证 ⇒ 1800s 冷图必腰斩）。上一段 r1050 的
#   # 「余量已非宽松，下一轮若继续变重需重新评估」由本轮兑现（新实测数回填在 make test 注释）。

# ★★★ 2026-11-30 L198 轮（编译门接进**真正在跑的载体**）：`guards-compile-gate` ★★★
#
#   ★ 起因（★ 本轮实测坐实，★ 不是推断）：★ 编译门
#     （`scripts/ursmcheck/compile_gate_test.go`）住在**门套件**里 ⇒ ⇒ 它在
#     `make guards` / 官方门 `verify.sh` 上跑 ⇒ ★★ 但 **codeup 载体的快门只跑
#     `make guards-fast`**（★ 慢门不进快门）⇒ ⇒ ⇒ ★ **编译门在 codeup 流水线上
#     仍然不在执行路径上**（★ 这正是该门文件头「诚实边界①」**自陈**的那一条）⇒ ⇒
#     ⇒ 载体面上真正跑的编译检查只有 `go build ./...` 一步（★ **不含测试文件**、
#     ★ **不含搜索面自检**、★ **不含负控**）⇒ ⇒ ⇒ 「门读数含编译面」这句话
#     ★★ **只覆盖本地/官方门**，★ **不覆盖流水线** ⇒ ⇒ ★★ 这是执行面缺口。
#
#   ★ 本 target 的定位：**给编译门在真正在跑的载体上留一处调用点** ⇒
#     `.workflow/main-verify.yml` 里一条**非注释行**调 `make guards-compile-gate`
#     ⇒ ⇒ ★★ 「文件在、门绿、CI 根本不跑它」（★ 自证型门第四形态）**就此闭合**。
#
#   ★ 预算（★ 必须 > 门内总预算，★ 否则腰斩比没有门更坏）：★ 编译门**自带整门
#     总预算 25 min**（★ `compileGateTotalBudget`，★ 锚在测试二进制启动）⇒ ⇒ ★★ ⇒
#     ★★ 本行的 `-timeout=` 必须 **大于 25 min** ⇒ ⇒ 否则包的 `testing` 超时 panic
#     ★★ 会**先**发作（★ panic 不跑其它 goroutine 的 defer ⇒ ★ 腰斩 ⇒ ★ 假红）⇒ ⇒
#     ★★ 取 **1800s（30 min）** ⇒ ⇒ 余量 5 min。★ ★★ 这条关系**不写在注释里**
#     ★★（★ 注释约束不了任何人）⇒ ⇒ ★★ 由
#     ★★ `scripts/ursmcheck/compile_gate_carrier_wiring_test.go` 做成**会红的判据**。
#
#   ★ 诚实边界：★ ★ 本行的 `-timeout=` 只约束**本 target 单跑**这一路；★
#     ★ `make guards` 那条腿仍以 `GUARD_PACKAGES_SLOW` 的 **3600s** 为包预算
#     ★ ⇒ ⇒ 两处预算**不同档是刻意的**（★ 载体单跑这一门 ⇒ 预算按**这一门**定；
#     ★     ★ 整包跑 ⇒ 预算按**整包**定）★ ⇒ ★★ 两处口径各自成对，**不倒挂**。
.PHONY: guards-compile-gate
guards-compile-gate: ## 编译门（★ 慢门：搜索面自检 ＋ go build ＋ go vet（含测试文件）＋ 负控；★ 已接进真正在跑的 codeup 载体 .workflow/main-verify.yml）
	$(GO) test ./scripts/ursmcheck/ -run 'TestCompileGate' -count=1 -timeout=1800s

# R48-B1 后续（R48 报告 §五-3）：installer 是独立 go.mod，根目录
# `go test ./...` 永远不跑它的门——tsv 派生清单缺 831 的红因此在
# 「根目录全绿」下潜伏了一个月量级。挂进 guards 主门闭合跨模块盲区。
# 嵌套模块必须 cd 进去跑（R45 教训）。约 20~30s。
.PHONY: guards-installer
guards-installer: ## installer 子模块全量测试（独立 go.mod，跨模块门禁）
	cd installer && $(GO) test ./... -count=1 -timeout=300s

.PHONY: guards-hollowout
guards-hollowout: ## 掏空门家族专用通道（build tag ursmhollowout；★ 会【真掏空】仓内登记册 ⇒ 整仓锁互斥 ⇒ 不要与会话并发跑同一棵树；★ 逐条目现编译读方二进制 ⇒ 冷图最坏情形越过任何中等固定预算）
	$(GO) test -tags ursmhollowout ./scripts/ursmcheck/ -run 'Hollow|Tsv|Structured' -count=1 -timeout=14400s
# ★ 2026-11-13（53 增量移交轮 §714 的翻转兑现）：当日三起预算悬崖
#   （并行 solo 25m panic 1500.707s / 满套件 3600s 在掏空门 51m15s 被杀 /
#   满套件 7200s 在掏空门 1h50m32s 被杀——第 25 条目处）⇒ §648「分包 vs 大预算」
#   的翻转条件（7200s 仍越线）已触发 ⇒ **拆独立通道**。
#   ★ 预算 14400s（4h）：观测上界 = 掏空门 1h50m（并发日、未跑完）+ 完成余量；
#     掏空门单条目自带 600s×2 探针预算 × ~30 条目 ⇒ 理论最坏可达 10h ⇒
#     14400s 是「覆盖观测 + 有界」的折中，若仍越线 ⇒ 下一层是给掏空门内部
#     逐条目预算/并发化（需先废掉 R87 整仓锁，另立项）。
#   ★ 通道内跑的是 tag 后的全部掏空家族（含 gocache 卫生门与 lock 自证的重复执行，
#     代价 ~2min，换来「-run 过滤不会漏新成员」的鲁棒性）。

.PHONY: guards-sync
guards-sync: ## 校验：internal/ 下每个 *guard 包都已被登记进 GUARD_PACKAGES
	@bash scripts/checks/guards-sync.sh

.PHONY: test-race-core
test-race-core: ## 核心 IR/调度/流式包的 race 检测（不含外部依赖集成测试）
	$(GO) test -race $(CORE_GO_PACKAGES) -count=1 -timeout=600s

.PHONY: vet-core
vet-core: ## 核心 IR/调度/流式包的 go vet 检查
	$(GO) vet $(CORE_GO_PACKAGES)

.PHONY: bench-core
bench-core: ## 核心 IR/调度/流式包的 benchmark（不运行普通测试）
	$(GO) test $(CORE_GO_PACKAGES) -run '^$$' -bench . -benchmem -count=1 -timeout=600s

# fuzz 失败样本回归流程（见 scripts/fuzz/README.md）
FUZZTIME ?= 5s

.PHONY: fuzz-smoke
fuzz-smoke: ## 对全部 IR fuzz 目标限时运行（FUZZTIME=5s 可调）
	bash scripts/fuzz/fuzz-regress.sh run $(FUZZTIME)

.PHONY: fuzz-corpus-lint
fuzz-corpus-lint: ## 对已入库 fuzz 语料做脱敏门禁
	bash scripts/fuzz/sanitize_corpus.sh --all

.PHONY: bench-baseline
bench-baseline: ## 运行 bench-core 并更新基线文件（docs/perf/bench-baseline.txt）
	bash scripts/perf/bench_compare.sh --update

.PHONY: bench-check
bench-check: ## 对照基线检查 benchmark 回归（阈值见 scripts/perf/README.md）
	bash scripts/perf/bench_compare.sh --check

.PHONY: integrity-smoke
integrity-smoke: ## model integrity + durable queue planner smoke (requires PG*)
	bash scripts/integrity_smoke_test.sh

.PHONY: test-rls
test-rls: ## 使用 TEST_DATABASE_URL 运行真实 PostgreSQL RLS 门禁
	@test -n "$(TEST_DATABASE_URL)" || (echo "TEST_DATABASE_URL is required; source .env.local first" && exit 1)
	$(GO) test ./admin -run "^Test(RLS_|AssertSessionOwnerAccessInTx_RealDB)" -count=1 -v

.PHONY: test-pg-contracts
test-pg-contracts: ## 隔离 PostgreSQL 合约门禁（需要两个专用、低权限 DSN）
	@test -n "$${TEST_DATABASE_URL}" || (echo "TEST_DATABASE_URL is required" && exit 1)
	@test -n "$${TEST_TENANT_DATABASE_URL}" || (echo "TEST_TENANT_DATABASE_URL is required" && exit 1)
	@test "$${TEST_DATABASE_URL}" != "$${TEST_TENANT_DATABASE_URL}" || (echo "separate writer and tenant DSNs are required" && exit 1)
	TEST_PG_CONTRACTS_ISOLATED=1 $(GO) test -tags=integration ./bg -run '^TestProviderErrorAggregatorRealPG$$' -count=1 -v -timeout=90s
	TEST_PG_CONTRACTS_ISOLATED=1 $(GO) test -tags=integration ./domains/requestjourney -run '^TestJournalSnapshotReceiptRealPG$$' -count=1 -v -timeout=90s
	# ★ 2026-11-01（12h 审计轮）：modelcredibility 的 rollup 真库契约腿
	#   （分数与结论必须取自同一行 —— 纯单测拼不出 SQL 聚合行为）。
	#   ★ 这条腿此前**没有任何入口** ⇒ 按本仓自己的纪律（「写了脚本」不等于
	#   「门在那里」——一个没人知道的命令等于没有命令」）等于门不存在。
	#   ★ 用**专用变量**（已登记 scripts/audit/dsn_exclusive_registry.tsv）：
	#   事实源统一下发的 TEST_DATABASE_URL 指向产品库，这条腿的 `_test` 后缀
	#   守卫必然 Fatal ⇒ 必须指向一次性 *_test 库。
	@test -n "$${TEST_MODELCREDIBILITY_ROLLUP_DATABASE_URL}" || (echo "TEST_MODELCREDIBILITY_ROLLUP_DATABASE_URL is required (dedicated *_test database)" && exit 1)
	TEST_PG_CONTRACTS_ISOLATED=1 $(GO) test -tags=integration ./domains/modelcredibility -run '^Test(RollupProviderModelRealPG|ConsensusStreakSurvivesPersistence)$$' -count=1 -v -timeout=90s
	# ★ 2026-11-09（模型指纹验证增强轮）：modelcredibility 的被动指纹基线腿
	#   （迁移 955 passive_model_fingerprints 的 Upsert/Load 往返 + 幂等覆盖 +
	#   Collector→Flush 端到端 —— jsonb 绑定与 ON CONFLICT 语义纯单测拼不出）。
	#   ★ 专用变量同款（已登记 scripts/audit/dsn_exclusive_registry.tsv）。
	@test -n "$${TEST_MODELCREDIBILITY_PASSIVE_DATABASE_URL}" || (echo "TEST_MODELCREDIBILITY_PASSIVE_DATABASE_URL is required (dedicated *_test database)" && exit 1)
	TEST_PG_CONTRACTS_ISOLATED=1 $(GO) test -tags=integration ./domains/modelcredibility -run '^TestPassiveBaselineRealPG$$' -count=1 -v -timeout=90s

# 真库判据（bg/*_realdb_test.go 一族）的显式运行入口，与 test-rls 同族。
#
# ★ 登记在这里的理由（2026-10-07）：该脚本一度只存在于文件系统里，
#   全仓 grep 除它自身外**零命中** ⇒ 没有任何入口提到它 ⇒ 它不会有人跑。
#   「写了脚本」不等于「门在那里」——一个没人知道的命令等于没有命令。
#
# 为什么不并进 pre-commit-check.sh：它连的是真生产库，
# 让每次提交都能打生产库是**权限问题**，不是门禁松紧问题。
# 所以它是显式登记的独立命令，形态与 test-rls 一致。
#
# 用法：
#   make test-realdb-gate
#   TEST_DATABASE_URL='postgres://...' make test-realdb-gate
#   scripts/run-realdb-gate.sh --list      # 只列登记了哪些，不连库
#
# ⚠ 无 DSN 时脚本退出码是 **2**，不是 0 ⇒ 「没跑成」与「跑了且通过」
#   在 make 层也可区分（不要只看 make 成功与否，先看退出码）。
.PHONY: test-realdb-gate
test-realdb-gate: ## 运行 bg 真库判据（需 TEST_DATABASE_URL/TEST_DB_URL；缺 DSN 退出码 2）
	@bash scripts/run-realdb-gate.sh

# maas/billing 包的**真库**判据专用入口（2026-12-05 L343 轮新增）。
#
# ★ 为什么必须独立于 test-realdb-gate ★：
#   那支脚本的名单、存在性自检、反向自检、分母统计**全部绑定在 ./bg/ 包**
#   ⇒ ⇒ 把 maas/billing 的门塞进去会**破坏它的分母语义**（★ 那正是它全部读数
#   可信的基础 ★）⇒ ★ ⇒ 而两条通道的 DSN 变量也不同（★ bg/ 用
#   TEST_DATABASE_URL、★ 这里用 LLM_GATEWAY_BILLING_TEST_DSN ★）⇒ ★ ⇒
#   **两条通道必须各自独立** ★
#
# ★ 为什么它必须存在（★ 它治的是哪个病 ★）：★ maas/billing 的真库门在裸
#   `go test ./maas/billing/` 下**静默 t.Skip**（★ DSN 未设时 ★）⇒ ★ ⇒ 而
#   「折叠掉的 SKIP」与「通过」在输出上无法区分 ⇒ ★ ⇒ 2026-12-05 L343 轮
#   实测就撞到了这个病：★ **那道门独自抓出了上游 loader 的剥层口径缺陷**、
#   ★ 而它在本地一直是 SKIP、★ 从未提供过任何证据 ★ ⇒ ★ ⇒ **所以它必须有
#   一个能被主动调用的入口** ★
#
# 用法：
#   LLM_GATEWAY_BILLING_TEST_DSN='postgres://...' make test-billing-realdb-gate
#   scripts/run-billing-realdb-gate.sh --list   # 只列登记了哪些，不连库
#
# ⚠ 退出码（★ 2026-12-06 订正 ★）：脚本层 **0 全过／1 有 FAIL／2 缺 DSN**（★ 三态可区分 ★）
#   ⇒ ★ 而【★ make 层【区分不了】★】★：★ GNU make 对 recipe 失败**一律**退出 2
#   ⇒ ★ ⇒ 「缺 DSN（脚本退 2）」与「有判据红（脚本退 1）」在 make 层**都是 2**
#   ⇒ ★ ⇒ **要区分请直接调脚本、看它的退出码与输出**（★ 别只看 make 成功与否 ★）。
# ⚠ maas/billing 的真库门会 **INSERT** ⇒ ⇒ **请把 DSN 指向一次性库**
#   （★ 库名须含 _it 或 scratch/e2e/tmp/bench/itgate、★ 否则那条腿会被
#   internal/testguard 的隔离库守卫挡下而 SKIP ★）。
.PHONY: test-billing-realdb-gate
test-billing-realdb-gate: ## 运行 maas/billing 真库判据（需 LLM_GATEWAY_BILLING_TEST_DSN；缺 DSN 退出码 2）
	@bash scripts/run-billing-realdb-gate.sh

.PHONY: test-sessionforensics
test-sessionforensics: ## sessionforensics 全套（含真实数据回放）
	ABS_SESSIONS_DIR="$(ABS_SESSIONS_DIR)" $(GO) test ./domains/sessionforensics/... ./tests/session_replay/... -count=1 -v

.PHONY: audit-sessionforensics
audit-sessionforensics: ## 会话回放与六类场景审计（合成数据 + 本地导出数据）
	ABS_SESSIONS_DIR="$(ABS_SESSIONS_DIR)" $(GO) test ./domains/sessionforensics/... ./domains/hooks/outputcompliance/... ./domains/security/plugins/... ./domains/analysis/... ./admin/... ./bg/... ./tests/session_replay/... -count=1 -v

.PHONY: test-replay
test-replay: ## tests/session_replay 数据回放（依赖 ABS_SESSIONS_DIR）
	ABS_SESSIONS_DIR="$(ABS_SESSIONS_DIR)" $(GO) test ./tests/session_replay/... -count=1 -v

.PHONY: test-coverage
test-coverage: ## 跑测试并输出覆盖率（HTML）
	$(GO) test ./... -count=1 -coverprofile=coverage.out -timeout=300s
	$(GO) tool cover -html=coverage.out -o coverage.html
	@echo "coverage: coverage.html"

# ── Build ─────────────────────────────────────────────────────────────────

.PHONY: build
build: ## 编译全部（含 cmd/sessionforensics）
	mkdir -p $(BIN_DIR)
	$(GO) build -o $(BIN_DIR)/sessionforensics ./cmd/sessionforensics
	$(GO) build ./...

.PHONY: build-only
build-only: ## 只编译 gateway 主二进制
	$(GO) build ./cmd/...

# ── Lint ──────────────────────────────────────────────────────────────────

.PHONY: lint
lint: ## golangci-lint run
	golangci-lint run --timeout=5m

# ── SessionForensics 专用 ─────────────────────────────────────────────────

.PHONY: sessionforensics-build
sessionforensics-build: ## 编译 cmd/sessionforensics CLI
	mkdir -p $(BIN_DIR)
	$(GO) build -o $(BIN_DIR)/sessionforensics ./cmd/sessionforensics

.PHONY: sessionforensics-help
sessionforensics-help: ## 显示 CLI 用法
	$(BIN_DIR)/sessionforensics help

.PHONY: sessionforensics-list
sessionforensics-list: ## 列最近活跃 session（需要 --from / --bearer 或 env）
	@echo "usage: $(BIN_DIR)/sessionforensics list --from=<URL> --bearer=<TOKEN> --limit=20"

.PHONY: sessionforensics-download
sessionforensics-download: ## 下载指定会话到本地（需要 --from / --bearer 或 env）
	@test -n "$(ID)" || (echo "ID=<gw_session_id> is required" && exit 1)
	$(BIN_DIR)/sessionforensics download \
	  --id="$(ID)" \
	  --out="$(ABS_SESSIONS_DIR)"

.PHONY: sessionforensics-replay
sessionforensics-replay: ## 本地回放某个会话（默认 128K window）
	@test -n "$(IN)" || (echo "IN=<file> is required" && exit 1)
	$(BIN_DIR)/sessionforensics replay --in="$(IN)" \
	  --model="$(or $(MODEL),gpt-4o)" \
	  --window="$(or $(WINDOW),128000)"

.PHONY: sessionforensics-summarize
sessionforensics-summarize: ## 生成摘要 + 标题（fallback 链）
	@test -n "$(IN)" || (echo "IN=<file> is required" && exit 1)
	$(BIN_DIR)/sessionforensics summarize --in="$(IN)"

.PHONY: sessionforensics-migrate
sessionforensics-migrate: ## 跨主机迁移：host A → host B
	@test -n "$(ID)" && test -n "$(FROM)" && test -n "$(TO)" || \
	  (echo "ID=, FROM=, TO= are required" && exit 1)
	$(BIN_DIR)/sessionforensics migrate \
	  --id="$(ID)" \
	  --from="$(FROM)" \
	  --to="$(TO)" \
	  --bearer="$(or $(BEARER),$$SESSION_FORENSICS_BEARER)"

# ── Data refresh ───────────────────────────────────────────────────────────

.PHONY: refresh-sessions
refresh-sessions: ## 从 252 生产 admin 重新拉取会话（需要 SSH 凭据）
	@echo "运行 extract.py → tests/session_replay/sessions/"
	@command -v python3 >/dev/null || (echo "python3 not found" && exit 1)
	python3 scripts/extract_sessions_from_prod.py \
	  --ssh-host 115.29.212.252 --ssh-port 25022 \
	  --pg-host 172.16.2.210 --pg-port 5432 \
	  --out "$(ABS_SESSIONS_DIR)"

.PHONY: report-mutations
report-mutations: ## 生成 7 种 mutation 的 Markdown + HTML 对比报告
	@echo "1) 跑 mutation_report_test.go 生成 7 份 JSON"
	ABS_SESSIONS_DIR="$(ABS_SESSIONS_DIR)" $(GO) test ./domains/sessionforensics/ -run "TestMutationReport_AutoGenerate" -count=1 -v
	@echo ""
	@echo "2) 渲染 Markdown + HTML index"
	python3 scripts/generate_mutation_report.py
	@echo ""
	@echo "✓ Done. Open tests/session_replay/sessions/reports/mutation/index.html"

.PHONY: open-mutation-report
open-mutation-report: ## 在浏览器打开 mutation 报告
	@command -v open >/dev/null && open "tests/session_replay/sessions/reports/mutation/index.html" || \
	  echo "Open tests/session_replay/sessions/reports/mutation/index.html manually"

# ── Helpers ──────────────────────────────────────────────────────────────

.PHONY: clean
clean: ## 清理 bin/、coverage.* 与根目录构建产物
	rm -rf $(BIN_DIR) coverage.out coverage.html coverage.ir.out
	rm -f gateway llm-gateway llm-gateway-linux-amd64 migrate-ursm-v2 routing-test-client
	rm -f *.test

# ── IR 协议转换层专用门（2026-11-11 审计轮）────────────────────────────
#
# ★★ 为什么**接进 guards-fast**（codeup Flow 的唯一守卫入口 ⇒ 真正在 CI 上跑）：
#
#   ★ 起因：★ 这三个变异 harness 与「覆盖率门禁」原先**只有**
#     `.github/workflows/ir-protocol-conversion-ci.yml` 这一个调用方
#     ⇒ ★★ 而本仓远端是 codeup.aliyun.com ⇒ **`.github/workflows/` 从来不在
#     任何在跑的 CI 里**（`.workflow/main-verify.yml` 第 64–70 行与
#     `scripts/ursmcheck/ci_carrier_truth_test.go` 的 C3 判据都写明了这件事：
#     「往那个目录里加 step **不会**让门在 CI 上跑起来」）
#     ⇒ ⇒ **接线了却跑不到** ⇒ ★★ 按仓内纪律「门没有调用方 = 声明不是门」，
#     它们此前**不是门，是文件**。
#   ★ 修法：★ 挂到 `guards` 与 `guards-fast` 两个 target
#     （⇒ `.workflow/main-verify.yml` 里 `make guards-fast` 的**非注释行**会执行到）
#
# ★ 为什么三个 harness 值得占 CI 预算：它们是**变异 harness**——改工作树文件、
#   跑目标测试、要求门变红、再还原并复核 SHA ⇒ 比普通单测贵，但信号强得多：
#   普通单测只证明「现在是绿的」，变异证明「**守卫有牙**」。
#   「一个永远绿的断言」与「一个没牙的守卫」是同一种失效 ⇒ 只有变异能区分。
#   三个 harness 各带三件套纪律：① 变异生效有独立证据（SHA 变化）
#   ② 门必须变红 ③ 还原后 SHA 复核 + 正向复跑。
#
# ★ 预算（按「在门里跑」的读数定，不是按隔离跑的读数定 —— 见本仓 sqlguard 先例）：
#   · 三个 harness（macOS / darwin-arm64 / go1.27.2 / 干净 worktree 对齐远端提交）：
#     8s + 8s + 8s = 24s（热缓存）；IR 包测试 + 覆盖率 2s；覆盖率门禁 <1s
#     ⇒ 合计 ≈ **26s（热）**
#   · 冷缓存单包 `go test ./internal/ir/...` 实测 **6.7s 墙钟**（27.7s user CPU）
#     ⇒ 冷态上界 ≈ 3×13s + 7s ≈ **46s**
#   ⇒ ⚠ 4 核 Linux 容器的**实测**读数待 CI 复测后回填（本仓既有做法同款：
#     `.workflow/main-verify.yml` 里多处「4 核 Linux 的新读数待 CI 复测」）。
#   ⇒ 本门**不是**慢门那一档（仓内慢门是 270s / 1122s）⇒ 26–46s 量级可接受。
#
# ★★ 2026-11-11（协议转换审计轮）：**第 4 个 harness** = ★ Python 版的通用
#   变异验证器（`scripts/audit/mutation-verify-2026-11-11.py`）**按组调用**
#   `--group toolcall-canonical`（★ 10 臂，守 D1–D5 的「工具调用规范视图」族）
#   ⇒ ★★ 为什么用「按组」而不是「整文件跑」：★ 那份文件还含**其它轮**的 14 臂
#   ⇒ ★★ 整文件跑会把别的包的测试也拖进 IR 门的预算 ⇒ ★★ 而「组」是**按关注点**
#   ⇒ ★★ 新增关注点只需新增一组 ⇒ ★★ **不需要把臂名单手抄进 Makefile**
#   ⇒ ★★（★★ 手抄名单 = 必然漂移 = LESSONS 同款坑 ★★）。
#   ⇒ ★★ 与前三者同款纪律：① 变异生效 = 目标文件 SHA 变化 ② 门必须变红
#     **且定位精确**（输出须含期望串）③ 还原后 SHA 复核 + 正向复跑。
#   ⇒ ★★ 实测增量：★ 10 臂 × (1 正向基线 + 1 变异 + 1 还原后正向) = **30 次
#     `go test ./internal/ir`** ⇒ ★★ **实测 41.6s**（本机 macOS / darwin-arm64 /
#     ★★ go1.27.2 / 热缓存，2026-11-11）★★ ⇒ ★★ ⇒ 本 target 合计
#     **实测 66.3s**（`time make guards-ir-conversion`）★★ ⇒ ⇒ 仍在慢门之下 ★★。
#
# ★★ 2026-11-11（附件域审计轮）：**第 5 个 harness** = ★ 同一份 Python 变异
#   验证器的**第 2 个组** `--group attachments`（★ 10 臂，守「多模态附件的
#   ★ 上传缓存 + 转发」族：IRTransformer 落盘四类、共享字段表、字段精确
#   ★ 替换、类型闸、落盘 Type 标注、去重键含种类 ★）★★
#   ⇒ ★★ 仍然是「按组调用」⇒ ★★ **不需要把臂名单手抄进 Makefile** ★★
#   ⇒ ★★ 并且它守的包（domains/attachments）**就在** IR 影响面闭包里 ⇒
#   ★★ 每日回归也会跑到它 ★★。
#   ⇒ ★★ 实测增量：★ **实测 23.8s**（10 臂 × 3 次 `go test ./domains/attachments/`，
#     ★★ 本机 macOS / darwin-arm64 / 热缓存，2026-11-11）★★。
#
# ★ 顺序：★ 本 target 挂在 `guards` / `guards-fast` 的**最后一个**前置
#   ⇒ 变异 harness 若中途失败，make 会中止（前置失败 ⇒ 配方不执行）
#   ⇒ 绝不会带着「被变异过的 internal/ir」去跑后续 `go test $(GUARD_PACKAGES)`。
.PHONY: guards-ir-conversion
guards-ir-conversion: ## IR 协议转换层守卫（9 个变异 harness ＋ 覆盖率门禁 75%）—— CI 载体入口
	@bash scripts/audit/ir-client-error-fix-mutation.sh
	@bash scripts/audit/ir-gemini-only-loss-mutation.sh
	@bash scripts/audit/ir-coerce-numeric-mutation.sh
	@bash scripts/audit/ir-round2-clientfix-mutation.sh
	@bash scripts/audit/ir-round2-extrestore-mutation.sh
	@bash scripts/audit/ir-round2-pattern-mutation.sh
	@bash scripts/audit/ir-round2-responses-migration-mutation.sh
	@python3 scripts/audit/mutation-verify-2026-11-11.py --group toolcall-canonical
	@python3 scripts/audit/mutation-verify-2026-11-11.py --group attachments
	$(GO) test ./internal/ir/... -count=1 -timeout=600s \
	  -coverprofile=coverage.ir.out -covermode=atomic
	@COV=$$($(GO) tool cover -func=coverage.ir.out | awk '/^total:/ {gsub("%","",$$3); print $$3}'); \
	 echo "ir coverage: $$COV%"; \
	 awk -v c="$$COV" 'BEGIN { if (c+0 < 75) { printf "coverage %.2f%% < 75%% gate\n", c; exit 1 } }'

# ── 跨实例候选缓存同步门（2026-11-11 缓存与路由状态即时同步轮）────────────
#
# ★ 它守的是什么：★ 候选计划（Provider.Client.candCache）的**内容取决于
#   跨进程的共享事实**（探测判定：availability_state / broken_confirmed 裁剪，
#   见 provider/client.go 的 brokenPairExcludeSQL）⇒ ⇒ 而缓存是**进程内**的
#   ⇒ ⇒ 判定在别的进程翻时，本进程的缓存里那条「已被别处判死的桶」还能再活
#   candidateCacheTTL（30s）⇒ ⇒ 表现就是「路由总是命中不可用或失败的供应商桶」。
#   ⇒ 修法 = 跨实例失效广播（provider/candidate_cache_invalidation.go）。
#
# ★ 为什么**必须做变异验证**（而不是「测试绿了就算数」）：★ 这类守卫钉的是
#   **跨进程语义**（A 翻判定 ⇒ B 的缓存自己被清掉）⇒ ⇒ 最常见的退化形态是
#   「测的其实是自己那一半」（断言只覆盖本地失效、广播那一半压根没执行）
#   ⇒ ⇒ 测试照样绿 ⇒ ⇒ 只有「把广播掐掉 ⇒ 门必须红」才能证明它真跨了进程。
#   ⇒ 同款纪律：① 变异生效 = 目标文件 SHA 变化 ② 门必须变红**且定位精确**
#     ③ 还原后 SHA 复核 + 正向复跑。
#
# ★ 实测增量：★ 8 臂 × 3 次 `go test ./provider ./bg`（★ 每臂都跑**两个包**
#   ⇒ ⇒ 变异命中 bg 侧时也能被定位到）★★ ⇒ ★★ **实测墙钟 1m55.8s**
#   （本机 macOS / darwin-arm64 / go1.27.2 / 热缓存，2026-11-11）★★
#   ⇒ ⇒ 在快门预算（600s/包）之下 ★。
#
# ★ 顺序：★ 本 target 挂在 `guards` / `guards-fast` 的**最后一个**前置
#   ⇒ 变异 harness 若中途失败，make 会中止（前置失败 ⇒ 配方不执行）
#   ⇒ 绝不会带着「被变异过的 provider」去跑后续 `go test $(GUARD_PACKAGES)`。
.PHONY: guards-candidate-cache-sync
guards-candidate-cache-sync: ## 跨实例候选缓存同步守卫（1 个变异 harness 8 臂）—— CI 载体入口
	@bash scripts/audit/provider-candidate-cache-invalidation-mutation.sh

# ── 每日回归（2026-11-11 协议转换审计轮 · 剩余任务②）──────────────────
#
# ★ 为什么要有它：★ 仓内的门**全部**挂在 push/PR 上 ⇒ ⇒ 「每日」才会暴露的
#   那类回归（时间相关漂移、偶发失败、外部依赖变化）**没有任何机制在跑**。
#
# ★ ★ 为什么**包集合是机器派生**的 ★：
#   ★ 派生口径 = 「传递依赖闭包里含 internal/ir 的包」⇒ ⇒ 新增一个
#   ★★ import internal/ir 的包**自动**进每日回归 ⇒ ⇒ 不需要改任何清单 ★★
#   ⇒ ★★ 手抄清单 = 必然漂移 = 仓内 LESSONS 同款坑 ★★。
#   ⇒ ★★ 这条性质由 tests/daily_regression_wiring_test.sh 的**判据④**
#   ★★ （PATH shim 让派生源失效 ⇒ 脚本必须 fail-closed）钉住 ★★。
#
# ★ ★ 节奏（每日触发）在平台侧 ★★：
#   ★ codeup Flow 的「定时触发」是**控制台（UI）侧**配置，★ **YAML 表达不了**
#   ★（官方 YAML schema 顶层只有 name/sources/stages；sources 侧是代码源事件）
#   ⇒ ⇒ 仓内能做的只有「内容做实 + 接线门禁化 + 节奏规格写清」
#   ⇒ ⇒ 一次人工配置（cron）见 docs/audit/2026-11-11-每日回归机制.md §4
#   ⇒ ⇒ ★ 另：★ 本脚本是**纯 bash + go** ⇒ 不依赖云效 ⇒ 任何能跑 cron 的机器
#   ⇒ ⇒ ★★ 都能直接排（见该文档 §4.3）⇒ ⇒ ★★ 当天就能生效 ★★。
.PHONY: daily-regression
daily-regression: ## 每日回归（IR 影响面套件【机器派生】+ IR 变异门 ×4 + 载体接线门）—— 供 CI 定时触发与本地每日跑
	@bash scripts/audit/daily_regression.sh

# ����������������������������������������������������������������������������������������������������������������������������������
# ���������Զ�����2026-12-05 ������
# ����������������������������������������������������������������������������������������������������������������������������������
#
# �����������̣����� �� ���� �� ���� �� ���� �� ��װ �� ����
#
# �÷���
#   make build-installer          # �����밲װ������ƽ̨��
#   make build-release            # �����������Զ������汾��
#   make release-publish          # ������ ai-native-maintain
#   make release-all              # �����������̣�����+������
#
# ����������
#   RELEASE_TOKEN    - ai-native-maintain ��֤ token������ʱ��Ҫ��
#   MAINTAIN_URL     - ai-native-maintain URL��Ĭ��: https://maintain.kxpms.cn��
#
# �����
#   installer/dist/              - ��װ�������ƣ���ƽ̨��
#   dist/release/                - ���������
#   dist/offline/                - Docker ���߰�װ��
#
# ����������������������������������������������������������������������������������������������������������������������������������

.PHONY: build-installer
build-installer: ## ���밲װ������ƽ̨��Linux/macOS/Windows/����ƽ̨��
	@echo "���밲װ��..."
	@bash scripts/build-installer.sh

.PHONY: build-release
build-release: ## �������湹�����Զ������汾 + ���������� + ���밲װ�� + Docker ���� + ���߰���
	@echo "��ʼ�������湹��..."
	@bash scripts/build-release.sh

.PHONY: build-release-skip-bump
build-release-skip-bump: ## �������湹���������汾������
	@echo "��ʼ�������湹���������汾������..."
	@bash scripts/build-release.sh --skip-version-bump

.PHONY: release-publish
release-publish: ## ������ ai-native-maintain����Ҫ RELEASE_TOKEN ����������
	@echo "������ ai-native-maintain..."
	@if [ -z "\$\" ]; then \
		echo "����: δ���� RELEASE_TOKEN ��������"; \
		echo "�÷�: export RELEASE_TOKEN=your-token-here"; \
		exit 1; \
	fi
	@bash scripts/release-publish.sh

.PHONY: release-all
release-all: build-release release-publish ## �����������̣����� + ������
	@echo ""
	@echo "? �����������"
	@echo ""

.PHONY: upgrade
upgrade: ## ���������°汾���� ai-native-maintain ���ز��Զ�������
	@echo "��ʼ��������..."
	@bash scripts/upgrade.sh

.PHONY: upgrade-check
upgrade-check: ## ����Ƿ����°汾���ã���ִ��������
	@bash scripts/upgrade.sh --check-only

.PHONY: release-help
release-help: ## ��ʾ�������̰�����Ϣ
	@echo ""
	@echo "==================== LLM Gateway Go �������� ===================="
	@echo ""
	@echo "�����������̣�"
	@echo "  1. �������ύ����"
	@echo "  2. ���� make release-all���Զ������汾��������������"
	@echo "  3. ai-native-maintain �ַ����������Դ"
	@echo "  4. �û����ذ�װ�������� make upgrade �Զ�����"
	@echo ""
	@echo "�������"
	@echo "  make build-installer          - �����밲װ������ƽ̨��"
	@echo "  make build-release            - �������������汾������"
	@echo "  make build-release-skip-bump  - �����������������汾��"
	@echo "  make release-publish          - ������ ai-native-maintain"
	@echo "  make release-all              - ������������"
	@echo "  make upgrade-check            - ����°汾"
	@echo "  make upgrade                  - �Զ�����"
	@echo ""
	@echo "����������"
	@echo "  RELEASE_TOKEN                 - ������֤ token"
	@echo "  MAINTAIN_URL                  - ai-native-maintain URL"
	@echo ""
	@echo "��ϸ�ĵ�: RELEASE-WORKFLOW-DESIGN.md"
	@echo "=================================================================="
	@echo ""
