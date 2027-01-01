# 三级额度与用量的本地验收

真实网关接收 HTTP 请求并写入 PostgreSQL。Maestro Web 驱动管理台，独立客户端发起并发请求，模型与 MCP 供应商运行在本机。语音转写使用模拟响应与占位上传体，全程不需要音频素材、真实模型或线上密钥。

## 运行前

在仓库根目录执行。需要项目指定的 Go 和 Node 版本、pnpm、Python 3 与 openpyxl、Redis Server、PostgreSQL 客户端工具、Chrome 和支持 Web 的 Maestro CLI。将 JAVA_HOME 指向 Maestro 支持的 JDK。本次使用 JDK 17。

准备已经迁移的本机网关测试库，至少包含 1018 之前的完整表结构。连接用户需要读取结构和创建本地测试库的权限。SIM_DB_URL 仅接受主机为 127.0.0.1、库名以 _test 结尾、不含密码的 PostgreSQL URL。用本机 PostgreSQL 身份验证。

```bash
set -eu
export SIM_DB_URL="postgresql://127.0.0.1:5432/llmgw_scope_1224_test?sslmode=disable"
work="$(mktemp -d)"
export SIM_GATEWAY_BIN="$work/gateway"
go build -o "$SIM_GATEWAY_BIN" ./cmd/gateway
(cd web && pnpm install --frozen-lockfile && pnpm build)
python3 -c 'import openpyxl'
maestro --version
for suite in tier admin funds pressure wallet-pressure protocols access peers metering quota-alerts scope members
do
  export SCOPE_EVIDENCE="$work/$suite"
  python3 -u scripts/e2e/scope-usage/sandbox.py "$suite"
done
printf '验收文件保存在 %s\n' "$work"
```

### 单独验证租户月度额度告警

准备上述本机测试库、网关二进制、Python 依赖和 Redis 即可，无需启动管理台。仅在沙箱网关中启用通用 Webhook，接收器绑定 127.0.0.1，去重窗口为 5 分钟。另一个真库测试会在指定的专用测试库写入和清理临时租户预算及消费桶，缺少连接串时会跳过。

```bash
TEST_MAAS_BUDGET_GATE_DATABASE_URL="${SIM_DB_URL:?}" go test -count=1 -v ./maas -run '^TestTenantBudgetGate_RealDB$'
SCOPE_EVIDENCE="$work/quota-alerts" python3 -u scripts/e2e/scope-usage/sandbox.py quota-alerts
```

沙箱设定 1 积分折合 1 分，每次成功的模拟模型调用扣 25 分。预算门在请求发往上游之前读取已结算的本月累计消费。达到阈值后，下一次请求触发告警。测试核对三个租户的未配置、零预算、零阈值、阈值边界、warn 放行、hard 429、提额恢复和按租户去重。每步校验回环 Webhook、路由计数、模拟上游调用数及数据库消费桶。结果保存在证据目录的 `quota-alerts.json`，失败即停止，后续场景标记为 `NOT_RUN`。

每套流程使用独立且此前不存在的证据目录。脚本只从来源库导出结构，不复制用户数据。每次随机新建一个 llmgw_scope_qa_*_test 数据库，载入结构、来源库尚未应用的启动迁移和专用夹具，在退出时停止本套子进程并删除该临时库。启动迁移清单由 sql/schema/installed_startup_migrations.tsv（安装器登记的有序清单）对照来源库的 schema_migrations 台账自动派生，见 startup_migrations.py。新登记的启动迁移会自动进入沙箱，不需要改动脚本；若派生出的清单包含会删表或改名的迁移，脚本拒绝启动。测试环境通过白名单传递给子进程，网关和供应商仅监听回环地址。不要给子脚本直接传入业务库。不能用 Python 的优化模式运行，断言是验收条件。

Maestro 流程启动 Vite，代理指向本套真实网关。仅本机测试跳过站点激活引导，登录、角色、策略、请求转发、余额变更和报表仍走真实接口。原始日志、浏览器层级、临时密钥和截图只保留在本地，分享前检查内容。

重放前检查会跳过注释、普通字符串和 DO 块中由字面量 TRUE / FALSE 确定不可达的 IF 分支，并递归检查 CREATE FUNCTION / CREATE PROCEDURE 的字符串（含 E'' 转义串）或美元引号本体。未知条件两侧都检查，遇到可达的 EXECUTE 保守拒绝。检查范围为 DROP TABLE、DROP SCHEMA、DROP COLUMN、RENAME TO，不推演被调用函数的副作用。可运行 `python3 tasks/nc_round_l4852.py --only NC-6` 验证不可达分支判定，`--only NC-7` 验证函数体递归检查。

每个网关最多使用 10 个数据库连接，启动连接重试预算为 100 秒。双节点套件由第一台执行启动迁移，第二台使用项目的副本模式校验数据库结构，避免重复建表锁住正在运行的服务。启动失败会中止该次测试。

## 验收内容

| 套件 | 主要断言 |
| --- | --- |
| tier | 三级扣减、消费归属、降级与回放，另跑账本核验 |
| admin | 管理角色、用户归属、成员操作、三层钱包和周期策略、用量及越权拒绝 |
| funds | 预付余额、信用额度、重复充值、订阅生效和换期、订阅与钱包分摊，核对每日首尾及总额 |
| pressure | 两个网关共用同一 PostgreSQL，用不同密钥竞争租户日限额、组织周限额、用户月限额 |
| wallet-pressure | 同样的双进程顺序与并发请求，改为每级钱包只够一笔，独立核对所属人员、组织和资金池 |
| protocols | Chat、Messages、Responses、转写四种入口。核对周期拒绝、错误消息、无效输入释放、流式错误及按时长计费 |
| access | 先使用密钥预热缓存，再停用和恢复用户或组织。核对两份模型目录、四种协议、上游调用次数、终态与流水 |
| peers | 双节点共用 Redis 和 PostgreSQL。在一台修改三级模型规则、停用和恢复账号与组织，在另一台检查列表、真实调用和扣款 |
| metering | 实测费用超出预估后，核对欠款、下一次拒绝、单独充值、调整周期限额和恢复的先后关系 |
| scope | Maestro 展开目录、三级充值与周期限额、模型和 MCP 开关、分析与对账。验证明细、会话归并、筛选、矩阵和 Excel |
| members | Maestro 创建组织、改资料、升降角色、移入移出。核对历史组织归属及原会话分析中的两种交叉表 |

## 如何读数

- 账本按租户资金池、组织钱包、用户钱包分别对账。同一笔消费在三个层级均可见，不能把三层相加。订阅消费会减少订阅剩余额度，预付余额只随钱包流水变化。
- scope、protocols、peers 和两种 pressure 套件从本机网关的 /metrics 读取真实 Prometheus 计数器，按实例合计成功扣减笔数、各层积分和预检拒绝次数。钱包拦截可能先走订阅闸，wallet-pressure 只对账扣款指标，拒绝数以 HTTP 结果和零流水为准。
- 日、周、月额度在 UTC 自然边界重置，周一开始新一周。报表日期使用网关配置时区。终态按事件指针及最新修订取值。报表中的周期已用积分不包含临时预占。
- 设有上限的钱包和拦截型周期规则在请求前按估算值预占。实际费用按供应商返回的用量入账。超过预估可能造成负余额，后续请求需要通过钱包和周期两项检查。充值不会清空周期用量。
- 预占按主体和请求去重。未扣费拒绝释放预占，成功消费由实际流水或终态用量替换预估，异常遗留项有效期 15 分钟。缺失迁移或存储故障时兼容既有降级行为，不能将并发用例外推为故障期间的绝对硬上限。
- MCP 矩阵按工具调用计数，区分成功、拒绝、错误。模型与 MCP 的交叉表分别按成员和资源聚合。计费差额按终态消耗减去已入账消费核查，异步投影到齐前可能暂时有差额。
- 模型策略和归属变更在写入节点清除缓存，其他节点通过同一 Redis 库异步接收失效通知。断连或通知失败时仍有最长 60 秒的原缓存有效期。双节点测试只允许轮询模型目录，每次验证只提交一次计费请求。
- 每个 Excel 文件都用 openpyxl 打开，检查行数、列、数据类型与数值，并用网关终态和积分流水核对关键合计。大表触发服务限制时应缩小日期或主体范围，不能把截断结果当成全量。

## 回退

验收脚本退出时会清理本套临时服务和数据库。保留证据目录以便查看各套日志、JSON 与工作簿。向其他环境部署前应备份 MCP 授权和历史调用记录，停发新请求并排空在途请求，先切回兼容版本。新增表的回退顺序为 1022 再 1021，执行对应 down 文件会删除相关表。仅在已经备份且确认要撤销迁移的目标环境执行。

```bash
psql -X -v ON_ERROR_STOP=1 "$ROLLBACK_TEST_DB" -f sql/migrations/startup/1022_period_quota_reservations.down.sql -f sql/migrations/startup/1021_scoped_mcp.down.sql
```
