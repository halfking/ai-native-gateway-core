# L0 网络隔离检查

## 当前读数

- 复核时间 `2026-12-21T08:10:22Z`。完整主机防火墙只读输出见 `../05-reports/l0-firewall-state.txt`。
- 192.168.31.32 可以 SSH 到 211，现有 443、8783、8784 仍可达。allowlist 尚未应用，不能进入 L1。
- 211:18881、18883、15434、16384 当前没有监听。
- 192.168.31.30:19080–19091 当前没有监听。
- 211 当前已有 8783 和 8784，8781 当前未监听但仍列为保留禁止目标，三个生产槽端口都禁止作为测试目标。
- 192.168.31.32→192.168.31.30:8086 和 211→192.168.31.30:8086 当前可达。8086 属于现有服务，不能用于本 campaign，且该可达性必须在 L0 出口前由 allowlist 或路由隔离消除。

## 尚未应用

211 的精确 host firewall allowlist 还没有应用。应用前必须保留现有 443、8781、8783、8784 的规则，并只增加 campaign 端口的来源限制。当前不得启动独立 gateway，也不得把 18881 暴露给非 192.168.31.32 的来源。

只读防火墙核对结果如下。

- 211 以 root 读取，`iptables -S DOCKER-USER` 只有空链声明，INPUT/OUTPUT 没有本 campaign 目标端口的拒绝规则。
- 192.168.31.32 和 192.168.31.30 的 SSH 用户不是 root，macOS `pfctl -sr` 均返回 `/dev/pf: Permission denied`。
- 因此本轮只保存规则状态和网络探针结果，没有改动生产主机的 firewall 或路由。

独立 gateway 采用双网络方案降低误连风险。gateway、PG 和 Redis 只加入 `gw-loadtest-core-20261221`。只有 egress proxy 同时加入 `gw-loadtest-core-20261221` 与 `gw-loadtest-egress-20261221`。gateway 的 provider base URL 只能写 `gw-loadtest-egress-proxy`，不能写 192.168.31.30。proxy 只配置 19080–19091 到 192.168.31.30 的固定转发，8086、8090 和 8899 没有转发条目。

## 出口条件

在 firewall allowlist 和 proxy 配置通过只读复核前，L0 状态保持 `ISOLATION_REMEDIATION_REQUIRED`。当前阻塞项已由 `05-reports/l0-gate.json` 固化。
