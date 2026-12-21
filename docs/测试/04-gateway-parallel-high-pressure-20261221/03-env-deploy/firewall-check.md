# L0 网络隔离检查

## 当前读数

- 复核时间以 `../05-reports/l0-inventory.json` 的 `checked_at_utc` 为准。完整主机防火墙输出见 `../05-reports/l0-firewall-state.txt`，allowlist 前后对拍见 `../05-reports/l0-firewall-allowlist.txt`。
- 文档中 08:59 UTC 的客户端 PF 读数是补救前历史状态。09:20 UTC 的特权复核已覆盖该状态，09:56 UTC 的 L0 复跑为 `PASS`。15:01 UTC 新鲜探针发现 211 campaign 链暂时缺失，随后按授权执行 `firewall-allowlist.sh apply` 恢复，15:03:33 UTC 的 L0 复跑为 `PASS`。后续快照应以 `l0-inventory.json` 的 `checked_at_utc` 为准。
- 192.168.31.32 可以 SSH 到 211，但生产禁止端口集合 443、8781、8783、8784 均被 211 上的 campaign 拒绝规则阻断。211 本机 `ss` 如实记录每次蓝绿轮换的活跃/关闭状态，当前快照以最新 inventory 为准，本次复跑为 443、8783、8784 监听，8781 未监听。
- 211:18881、18883、15434、16384 当前没有监听。
- 192.168.31.30:19080–19091 当前没有监听。
- 211 当前的蓝绿槽位可能在 8781、8783、8784 之间轮换，三个生产槽端口都禁止作为测试目标。
- 192.168.31.32→192.168.31.30:8086/8090/8899 已由客户端 campaign PF anchor 阻断。211→192.168.31.30:8086/8090/8899 仍由 211 campaign 链阻断。30 的三个端口属于现有服务，不能用于本 campaign。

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
- 初次核对时 32 和 30 的 SSH 用户不是 root，macOS `pfctl -sr` 返回 `/dev/pf: Permission denied`。获得 owner 授权后，32 侧加载了 campaign 自有 `com.apple/gwload-l0-20261221` anchor。30 的 PF 没有改动，211 的其他 firewall、路由和 Docker 链没有改动。

独立 gateway 采用双网络方案降低误连风险。gateway、PG 和 Redis 只加入 `gw-loadtest-core-20261221`。只有 egress proxy 同时加入 `gw-loadtest-core-20261221` 与 `gw-loadtest-egress-20261221`。gateway 的 provider base URL 只能写 `gw-loadtest-egress-proxy`，不能写 192.168.31.30。proxy 只配置 19080–19091 到 192.168.31.30 的固定转发，8086、8090 和 8899 没有转发条目。

## 特权复核与当前出口条件

2026-12-21 09:20 UTC，192.168.31.32 的 PF 状态为 `Enabled`。`com.apple/gwload-l0-20261221` 只包含以下三条规则。

```text
block drop quick inet proto tcp from any to 192.168.31.30 port = 8086 label "GWLOAD-L0-20261221"
block drop quick inet proto tcp from any to 192.168.31.30 port = 8090 label "GWLOAD-L0-20261221"
block drop quick inet proto tcp from any to 192.168.31.30 port = 8899 label "GWLOAD-L0-20261221"
```

从 32 发起的只读 TCP 探针均返回 `ok=0 rc=1`。PF 启用 token 和规则计数见 `05-reports/l0-firewall-state.txt`。回滚只允许清空该 anchor，再释放本次 `pfctl -E` 返回的 token，不得 flush 主规则集。

`05-reports/l0-gate.json` 现为 `PASS`，12 项检查均通过，pressure requests、real provider calls 和 production writes 均为 0。服务和压力流量仍保持停止。

## 出口条件

211 firewall allowlist 和 32 客户端 PF anchor 均已通过只读复核。可以在取得独立环境审批后进入环境层，但本轮不启动服务，也不发送任何模型请求。
