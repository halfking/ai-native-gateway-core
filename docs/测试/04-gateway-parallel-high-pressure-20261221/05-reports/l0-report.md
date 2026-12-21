# L0 隔离检查与测试准备报告

## 结论

L0 只读检查、三主机拓扑修正和测试准备已经完成，当前 machine gate 为 **`ISOLATION_REMEDIATION_REQUIRED`**。
本轮没有启动 mock、gateway、PostgreSQL、Redis、客户端 runner 或压力流量，也没有调用真实供应商。
L0 未通过，不能进入独立栈启动、L1 或任何高压阶段。

## 执行信息

- campaign `gateway-parallel-high-pressure-20261221`
- 检查时间以 `05-reports/l0-inventory.json` 的 `checked_at_utc` 为准
- 请求客户端 `192.168.31.32`
- mock 供应商端 `192.168.31.30`
- 独立 Docker 网关与测试数据服务 `192.168.31.211`
- 模型名前缀 `__gwload_20261221__`
- 压力请求数 `0`
- 真实供应商调用 `0`
- 生产写入 `0`

## L0 machine gate

`l0_gate.py` 返回退出码 `2`，状态为 `ISOLATION_REMEDIATION_REQUIRED`，阻塞项为 `L0-ISO-06-LEGACY`。

| 检查 | 结果 | 现场证据 |
|---|---|---|
| 三台主机 ping 和 SSH | PASS | `l0-inventory.json` 中三角色均成功 |
| 211 现有栈监听识别 | PASS | 211 本机 `ss` 记录 443、8783、8784 监听，8781 未监听 |
| 32 到现有 211 模型端口 | PASS | `443/8781/8783/8784` 全部被 211 campaign 拒绝规则阻断 |
| 211 到现有 30 legacy 服务 | PASS | `8086/8090/8899` 主机出站探针均被拒绝，DOCKER-USER 同时有同一拒绝链 |
| campaign firewall allowlist | PASS | 211 自有链在 INPUT/OUTPUT/DOCKER-USER 生效，匹配 DNAT 前端口，未来 18881 仅允许 32 |
| campaign 端口预留 | PASS | 211:18881/18883/15434/16384 和 30:19080–19091 共 16 个端口均关闭 |
| 客户端不绕过 mock | PASS | 32→30:19080–19091 全部关闭 |
| 客户端不直连现有 mock/provider | BLOCKED | 32→30:8086/8090/8899 仍可达，32 侧 macOS PF 未获特权会话 |
| gateway 不直连 mock | PASS | 211→30:19080–19091 全部关闭 |
| campaign 容器和网络 | PASS | 211 上 `gw-loadtest-*` 容器和 network 均为空 |
| 模型命名正控 | PASS | 6 个模型均以 `__gwload_20261221__` 开头且无重复 |
| 正常模型负控 | PASS | `gpt-4o` 被 `model_guard.py` 在发送前拒绝，退出码 1 |
| compose 结构解析 | PASS | `docker compose config` 退出码 0，gateway 仅在 core network，mock base 仅指向 egress proxy |
| 副作用约束 | PASS | inventory 记录压力、真实供应商调用和生产写入均为 0 |

## 隔离规则变更

211 上执行了 `03-env-deploy/firewall-allowlist.sh apply`。脚本只创建
`GWLOAD_L0_20261221` 自有链，并在 `INPUT`、`OUTPUT` 和 `DOCKER-USER` 各增加一个带
`GWLOAD-L0-20261221` 标签的跳转。

- 阻断 `192.168.31.32 -> 192.168.31.211:443,8781,8783,8784`。
- 阻断 `192.168.31.211 -> 192.168.31.30:8086,8090,8899`，覆盖主机出站和 Docker 转发路径。
- 不停止或重配 211 现有 nginx、gateway、数据库、Redis 或生产 listener。
- 规则可用 `firewall-allowlist.sh rollback` 一行回滚。应用前后 `iptables-save`、规则内容和脚本校验值见 `05-reports/l0-firewall-allowlist.txt`。

32 和 30 的 macOS PF 没有改动，原因是 SSH 用户没有特权会话。211 的其他 firewall、路由和 Docker 链也没有改动。

## 已修正的方案问题

1. 固定三主机拓扑。32 只做请求客户端，30 只做 mock，211 只承载独立 Docker gateway、独立 PG 和独立 Redis。
2. 将 PG 和 Redis 从未定义的 `gw-loadtest-net-20261221` 修正到 `gw-loadtest-core-20261221`。
3. 将 compose build context 从 `docs` 修正到仓库根目录。
4. 移除对未落地的 `isolated-stack.env` 文件的隐式依赖，把必需环境变量显式绑定到 compose，继续只在 protected env 中注入值。
5. 将 gateway 的 mock base URL 固定为 `http://gw-loadtest-egress-proxy:19080`，禁止 gateway 直连 192.168.31.30。
6. 将所有测试模型改为唯一特殊标记 `__gwload_20261221__`，manifest 与 guard 均执行精确前缀和成员校验。
7. L0 inventory 扩展到 19080–19091 全部端口，并从 211 本机读取生产 listener，避免把防火墙拒绝误判为服务未监听。
8. 新增可回滚 host allowlist 脚本，使用 DNAT 前的原始目标端口匹配，避免阻断未来的 `18881` campaign gateway，并用真实 32→211、211→30 探针复核阻断效果。
9. 将 30:8086/8090/8899 纳入 client direct-path 门禁。当前 32 侧 PF 无特权不可修改，故 L0 gate 保持阻塞。

## 证据索引

- `05-reports/l0-inventory.json`
- `05-reports/l0-gate.json`
- `05-reports/l0-command-log.txt`
- `05-reports/l0-compose-config.txt`
- `05-reports/l0-firewall-state.txt`
- `05-reports/l0-firewall-allowlist.txt`
- `05-reports/model-guard-positive.json`
- `05-reports/model-guard-negative.txt`
- `03-env-deploy/firewall-allowlist.sh`
- `03-env-deploy/compose.gateway-isolated.yml`
- `03-env-deploy/firewall-check.md`

## 下一道门

修复 32→30:8086/8090/8899 的 direct path 后，必须重新运行 inventory 和 gate，状态为 `PASS` 后才可记录独立 mock、独立 gateway、独立 PG 和独立 Redis 的启动证据。当前没有发送任何模型请求，所有真实 provider、正常模型名、生产 DSN、凭据和原始 prompt 仍被禁止进入 campaign。
