# L0 隔离检查与测试准备报告

## 结论

L0 只读检查和测试准备已经执行完毕，当前状态是 **`ISOLATION_REMEDIATION_REQUIRED`**。三主机角色、全部 campaign 端口、模型命名守卫和独立 compose 结构均已取证。两条网络隔离补救仍未闭合，因此没有启动 mock、gateway、PostgreSQL、Redis、客户端 runner 或压力流量。

## 执行信息

- campaign `gateway-parallel-high-pressure-20261221`
- 检查时间 `2026-12-21T08:10:19Z`
- 代码基线 `ce9d891ae2ae540cf9914e71267768910872ce62`
- 请求客户端 `192.168.31.32`
- mock 供应商端 `192.168.31.30`
- 独立 Docker 网关与测试数据服务 `192.168.31.211`
- 模型名前缀 `__gwload_20261221__`
- 压力请求数 `0`
- 真实供应商调用 `0`
- 生产写入 `0`

## 已通过

| 检查 | 结果 | 证据 |
|---|---|---|
| 三台主机 ping 和 SSH | PASS | `l0-inventory.json` 中三角色均成功 |
| campaign 端口预留 | PASS | `16/16` 个 211/30 campaign listener 均关闭 |
| 211 现有栈识别 | PASS | 443、8783、8784 正在监听，8781 作为关闭的保留禁止端口记录 |
| campaign 容器和 Docker network | PASS | 211 上 `gw-loadtest-*` 容器和 network 均为空 |
| 模型命名正控 | PASS | 6 个模型均以 `__gwload_20261221__` 开头且无重复 |
| 正常模型负控 | PASS | `gpt-4o` 被 `model_guard.py` 在发送前拒绝，退出码 1 |
| compose 结构解析 | PASS | `docker compose config` 退出码 0，gateway context 为仓库根目录，PG/Redis/gateway 仅在 core network，mock base 只指向 egress proxy；不依赖仓库内缺失的 secrets env 文件 |
| 客户端不绕过 mock | PASS | 32→30:19080–19091 全部关闭 |
| gateway 不直连 mock | PASS | 211→30:19080–19091 全部关闭 |
| 副作用约束 | PASS | inventory 记录压力、真实供应商调用、生产写入均为 0 |

## 阻塞项

| 检查 | 结果 | 现场读数 | 处理要求 |
|---|---|---|---|
| L0-ISO-05 客户端出口 | BLOCKED | 192.168.31.32 仍可达 `192.168.31.211:443, 192.168.31.211:8783, 192.168.31.211:8784` | 先应用只允许 `192.168.31.32 -> 211:18881` 的 host firewall allowlist，再复核所有现有端口均不可达 |
| L0-ISO-04 gateway egress | BLOCKED | 211 仍可达 `192.168.31.30:8086` | 阻断 211 到 192.168.31.30:8086/8090/8899 等现有服务，只允许 egress proxy 的 19080–19091 |

`192.168.31.30` 的 Docker CLI 对 SSH 用户不可用，mock 仍按方案采用 host Python 进程。此事实不构成启动授权。211 的现有栈端口 443、8783、8784 只能用于独立的只读健康检查或后续脱敏样本流程，不得作为模型请求目标；8781 虽关闭仍保留为禁止目标。

防火墙状态也已只读取证，见 `05-reports/l0-firewall-state.txt`。211 以 root 登录，`DOCKER-USER` 链当前为空，且没有针对这些目标端口的 host INPUT/OUTPUT 拒绝规则。32 和 30 的 SSH 用户均为非 root，macOS `pfctl -sr` 返回 `/dev/pf: Permission denied`，因此本轮没有擅自写入生产主机网络策略。

## 已修正的方案问题

1. 统一三主机拓扑。32 只做请求客户端，30 只做 mock，211 只承载独立 Docker gateway、独立 PG 和独立 Redis。
2. 将 PG 和 Redis 从未定义的 `gw-loadtest-net-20261221` 修正到 `gw-loadtest-core-20261221`。
3. 将 compose build context 从 `docs` 修正到仓库根目录。
4. 移除对未落地的 `isolated-stack.env` 文件的隐式依赖，把必需环境变量显式绑定到 compose，继续只在 protected env 中注入值。
5. 将 gateway 的 mock base URL 固定为 `http://gw-loadtest-egress-proxy:19080`，禁止 gateway 直连 192.168.31.30。
6. 将所有测试模型改为唯一特殊标记 `__gwload_20261221__`，manifest 与 guard 均执行精确前缀和成员校验。
7. L0 inventory 扩展到 19080–19091 全部端口，并纳入当前 8783 生产槽识别。
8. 修正 L0-ISO-01 gate 语义，只要求 443/8781/8783/8784 四个禁止端口均有可判定状态，活跃与关闭端口分别记录，不再因生产槽轮换造成误阻塞。

## 证据索引

- `05-reports/l0-inventory.json`
- `05-reports/l0-gate.json`
- `05-reports/l0-command-log.txt`
- `05-reports/l0-compose-config.txt`
- `05-reports/model-guard-positive.json`
- `05-reports/model-guard-negative.txt`
- `05-reports/l0-firewall-state.txt`
- `03-env-deploy/compose.gateway-isolated.yml`
- `03-env-deploy/firewall-check.md`

## 下一道门

在不启动业务模型请求的前提下完成两条 allowlist 补救，重新运行 inventory 和 gate。只有 gate 状态变为 `PASS`，并且 211 只读角色得到独立证据，才可以进入 L1 健康 mock 校准。当前不得启动任何压力流量。
