# L0 网络隔离检查

## 当前读数

- 复核时间以 `../05-reports/l0-inventory.json` 的 `checked_at_utc` 为准。完整主机防火墙输出见 `../05-reports/l0-firewall-state.txt`，allowlist 前后对拍见 `../05-reports/l0-firewall-allowlist.txt`。
- 192.168.31.32 可以 SSH 到 211，但现有 443、8783、8784 已被 211 上的 campaign 拒绝规则阻断。211 本机 `ss` 仍如实记录 443、8783、8784 在监听，8781 未监听。
- 211:18881、18883、15434、16384 当前没有监听。
- 192.168.31.30:19080–19091 当前没有监听。
- 211 当前已有 8783 和 8784，8781 当前未监听但仍列为保留禁止目标，三个生产槽端口都禁止作为测试目标。
- 192.168.31.32→192.168.31.30:8086/8090/8899 当前可达。211→192.168.31.30:8086/8090/8899 已由 campaign 链阻断。30 的三个端口属于现有服务，不能用于本 campaign，32 侧可达性必须在 L0 出口前由特权 PF 或等价路由隔离消除。

## 可逆 allowlist

211 上的补救规则由 `firewall-allowlist.sh` 管理。脚本只创建
`GWLOAD_L0_20261221` 自有链，并在 `INPUT`、`OUTPUT` 和 `DOCKER-USER` 各增加一个带
`GWLOAD-L0-20261221` 标签的跳转。`apply` 会拒绝改写已存在的同名链，`rollback` 只删除
这三个带相同标签的跳转和自有链，不会 flush 或替换系统、Docker、NetBird 规则。

规则边界如下。

- 192.168.31.32 到 211 的 443、8781、8783、8784 被拒绝。规则匹配 Docker DNAT 前的原始目标端口，不会误伤未来的 campaign `18881`。
- 未来 `18881` 启动后，只允许 192.168.31.32 作为来源，其它来源由同一条 campaign 链拒绝。
- 211 到 192.168.31.30:8086/8090/8899 被拒绝，覆盖主机出站和 Docker 转发路径。
- 192.168.31.32 到 211:18881 仍由后续独立 gateway 的端口绑定控制。
- 211 到 192.168.31.30:19080–19091 不在拒绝规则内，后续只允许 egress proxy 使用。

已执行 `firewall-allowlist.sh apply`，随后用 `firewall-allowlist.sh reconcile` 补齐
8090 和 8899。应用前的 `iptables-save`、自有链内容、三处跳转、脚本校验值和应用后的状态
均保存在 `l0-firewall-allowlist.txt`。应用后从 32 和 211 复核了所有禁止端口，并保留
`firewall-allowlist.sh rollback` 作为一行回滚入口。

## 已应用结果

- `192.168.31.32 -> 192.168.31.211:443,8781,8783,8784`：拒绝。
- `192.168.31.211 -> 192.168.31.30:8086/8090/8899`：拒绝，覆盖主机出站和 Docker 转发路径。
- `192.168.31.32 -> 192.168.31.30:19080–19091`：仍关闭，且客户端绕过路径保持拒绝。
- `192.168.31.211:18881,18883,15434,16384`：仍关闭，独立栈未启动。
- 211 现有的 443、8783、8784 监听没有被停止或重配，规则只按 campaign 来源/目标拒绝测试路径。
- 生产容器、nginx、数据库、Redis、凭据和 schema 均未改动。

只读防火墙核对结果如下。

- 211 以 root 读取，应用前 `iptables -S DOCKER-USER` 只有空链声明，应用后仅新增 `GWLOAD_L0_20261221` 自有链和带标签的跳转。
- 192.168.31.32 和 192.168.31.30 的 SSH 用户不是 root，macOS `pfctl -sr` 均返回 `/dev/pf: Permission denied`。
- 因此本轮只在 211 上应用 campaign 自有、可回滚的拒绝链。32 和 30 的 macOS PF 没有改动，211 的其他 firewall、路由和 Docker 链没有改动。

独立 gateway 采用双网络方案降低误连风险。gateway、PG 和 Redis 只加入 `gw-loadtest-core-20261221`。只有 egress proxy 同时加入 `gw-loadtest-core-20261221` 与 `gw-loadtest-egress-20261221`。gateway 的 provider base URL 只能写 `gw-loadtest-egress-proxy`，不能写 192.168.31.30。proxy 只配置 19080–19091 到 192.168.31.30 的固定转发，8086、8090 和 8899 没有转发条目。

## 出口条件

211 firewall allowlist 已通过只读复核，但 `05-reports/l0-gate.json` 仍为 `ISOLATION_REMEDIATION_REQUIRED`，因为 32 直连 30 的 legacy 端口仍可达。进入 L1 前必须由 32 主机 owner 以特权会话闭合客户端出口并补跑 L0。本轮不启动服务，也不发送任何模型请求。
