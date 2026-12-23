# 权限层级 / 组织成员 / 三级额度用量 —— 端到端模拟套件

日期：2026-12-23（L470／第 339 轮）

本目录是本轮「租户管理员 / 组织管理员 / 普通用户 + 组织成员管理 + 用户组织归属 + 三级钱包与周期额度 + 用量统计」的端到端验证脚本，覆盖需求 §1–§6 的整条链路（管理面 API + 数据面 `/v1/chat/completions` 周期额度预检）。

## 一、隔离边界

全部运行在本机隔离环境，**绝不触碰 211 生产**：

| 组件 | 地址 / 名称 | 说明 |
|---|---|---|
| PostgreSQL 测试库 | `llmgw_tier3_sim_test`（`*_test` 结尾） | 脚本拒绝非 `_test` 库名；使用前应用迁移 1018 |
| Redis | 容器 `llmgw-sim-redis`（127.0.0.1:16400，db 2） | 每次运行 `FLUSHDB` |
| mock 上游 | 127.0.0.1:18999 | 复用 `../three-tier-simulation/mock_upstream.py` |
| 网关 | 127.0.0.1:18784，pid `/tmp/simacc-gateway.pid` | 当前工作树编译的 `/tmp/llm-gateway-sim` |
| 夹具 | `sim3t-*` / `simacc-*` 前缀 | 复用 `../three-tier-simulation/seed_fixtures.py` 并追加本套件用户与 API key |

## 二、运行

```bash
# 重建二进制 + 完整重跑（约 1–2 分钟）
SIM_REBUILD=1 bash scripts/e2e/org-user-quota-simulation/run.sh
```

可选环境变量（默认值见 `run.sh`）：`SIM_DB_URL`、`SIM_GATEWAY_URL`、`SIM_ADMIN_TOKEN`、`SIM_GATEWAY_BIN`、`SIM_REDIS_PORT`、`SIM_MOCK_PORT`、`SIM_RESULT_JSON`。

结果写入 `result-org-user-quota-20261223.json`（`pass` / `fail` / `sections` / `failures`）。

## 三、覆盖章节（共 142 条断言）

| 章节 | 条数 | 覆盖内容 |
|---|---|---|
| P1-permissions | 21 | super_admin / tenant_admin / org_admin / user 四级权限矩阵（组织 CRUD、成员、用户、钱包、周期额度、usage-stats 的允许与 403/404） |
| P2-org-crud | 7 | 组织创建 / 列表 / 详情 / 改名 / 删除 + 越权拒绝 |
| P3-org-members | 30 | 添加成员 / 设为 org_admin / 重新登录后生效 / 降级 / 移出（回默认组织且降级）/ 负控（跨租户、跨组织、最后一个管理员等） |
| P4-user-crud-org | 13 | 创建用户选组织、更新用户组织、改密、删除、org_admin 作用域限制、详情返回 org 对象 |
| P5-wallets | 11 | 租户 / 组织 / 用户三级钱包调整 + 余额与限额校验 + 越权拒绝 |
| P6-period-quota | 42 | 租户 / 组织 / 用户三级周期额度 CRUD；数据面预检 `warn` 放行 / `block` 返回 402 `billing_insufficient_balance` 且 `details.policy=block`；规则删除后恢复 200；super_admin 跨租户 |
| P7-usage-stats | 13 | `scope=tenant|org|user` 权限（org_admin 仅本组织、tenant_admin 仅本租户、普通用户 403）+ 与 SQL 汇总对账 |
| P8-quota-usage-crosscheck | 5 | 周期额度 `used_credits` 与 SQL 当日 / 当月合计对账、周期起止字段、组织详情成员钱包字段 |

## 四、测试夹具角色

- `simacc-tadmin`：`tenant_admin`，租户 `tenant-a`，默认组织 `a-main`
- `simacc-badmin`：`tenant_admin`，租户 `tenant-b`，默认组织 `b-main`
- `simacc-oadmin`：`org_admin`，租户 `tenant-a`，组织 `a-side`（另在 `a-main` 为普通成员）
- `simacc-user1`：`user`，`a-main`（后续被移出）
- `simacc-user2`：`user`，`a-side`
- `simacc-plain`：`user`，`a-main`

密码与 `admin` 相同（`sim3t-admin-pass`）；data-plane key 为 `simacc-user1` / `simacc-user2` 各自 API key。

## 五、本轮暴露并修复的真实缺陷

**首跑读数：PASS=97 / FAIL=45** —— 全部 `org_admin` 请求返回 `401 authentication required`（登录本身 200）。

- 根因：`pkg/identity/verifier.go` 的 `supportedRole` 仅允许 `user / tenant_admin / super_admin`，缺 `org_admin` ⇒ `AdminMiddleware` 的 `identity.Verify` 判「unsupported role」。
- 修复：`supportedRole` 加入 `org_admin`；`pkg/identity/verifier_policy_test.go` 合法角色列表补 `org_admin`；`admin/auth_identity_test.go` 新增 `AdminMiddleware` 放行 `org_admin` 的回归用例。
- 复跑读数：**PASS=142 / FAIL=0**（`result-org-user-quota-20261223.json`）。

## 六、注意

- 脚本会改写隔离测试库数据；重跑前 `run.sh` 会自动重新 seed 夹具。
- 网关端口 18784 与 `three-tier-simulation` 使用的 18782 相互独立；停止进程请用 pid 文件，不要按端口 `head -1` 取 PID。
- 本套件不在 211 上运行，也不做部署。
