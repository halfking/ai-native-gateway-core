# L0 环境记录

## 当前执行模式：existing211（2026-12-22 06:00 起）

用户明确取消 gwload 环境隔离：直接使用 211 现有测试网关与现有 `llm_gateway` 数据库，在库中写入
campaign 前缀测试数据后压测。本文件下方的 `18881` 隔离栈、独立 PG/Redis、egress proxy 与防火墙
说明仅作 L0 历史证据保留，**不用于 06:00 定时任务**。

- 目标网关：`http://192.168.31.211:<活跃端口>`，活跃端口**动态探测** nginx
  `/etc/nginx/conf.d/ns-gateway-211.conf` 的 `upstream ns_llm_gateway_upstream`（仅接受
  8781/8783/8784）并从 32 做 `/healthz` 复核，不写死端口。
- 数据库：211 容器 `acc-pg17`，库 `llm_gateway`，SQL 用户 `postgres`（经
  `ssh 211 docker exec -i acc-pg17 psql ...` 写入/只读查询）。
- 管理面认证：读取本地 `~/.llm-gateway-211.env`（0600、非 symlink）的 `DD_ADMIN_PASSWORD`，
  `POST /api/auth/token` 换 JWT；密码/token 不打印、不写入证据文件。
- mock provider：`gwload-mock-00..11` 的 `base_url` 为 `http://192.168.31.30:<19080..19091>`，
  凭据与 6 个 campaign 模型 offer 继续通过管理面创建/复用校验。
- `env-up` 只启动 30 的 mock 池（19080–19091），并校验 211 健康、20 个 schema 对象、管理员登录、
  30/32 python3 与 32 curl；启动 mock 前先在 30 做 `server-v3.py` 模块导入自检，并回收 campaign 自有
  残留 mock（仅认领 pid 文件中命令行仍为 `server-v3.py` 的进程；端口仍被非 campaign 进程占用则 fail-closed）。
  `env-down` 只停 mock（停后批量核验端口并报告 `still_up_ports`，有存活则 rc=1）并删除 32 的
  `/tmp/gwload-runner-20261221/api_keys.json`，不执行 compose down、不删除 211 配置/源码、不删除库内
  `gwload-*` 测试数据。
- `preflight --live` 只读检查上述 211 活跃端口/schema、30/32 前置；不启动服务、不写库。

## Fixed endpoints

- client host `192.168.31.32`
- mock host `192.168.31.30`
- isolated gateway host `192.168.31.211`
- isolated gateway port `18881`
- optional blue-green candidate `18883`
- isolated PostgreSQL host port `15434`, database `llm_gateway_loadtest_20261221_test`
- isolated Redis host port `16384`, database index `0`
- mock ports `19080` through `19091`

## Separation rules

- The isolated gateway, PostgreSQL and Redis use the dedicated internal Docker network
  `gw-loadtest-core-20261221`.
- The egress proxy also joins `gw-loadtest-egress-20261221`; no other service joins that
  network.
- The isolated gateway must not join `llm-gateway-net`, `acc-net`, `freellmapi_default` or any existing production network.
- The isolated gateway must not reference `acc-pg17`, `salesdecorate-redis`, `llm-gateway-211-a` or `llm-gateway-211-s`.
- The gateway's mock base URL must use `http://gw-loadtest-egress-proxy:<port>`. Direct gateway-to-`192.168.31.30` access is forbidden so the egress allowlist remains auditable.
- Database and Redis credentials come from a protected environment file. This directory contains placeholders only.
- The gateway image must be built from the approved commit and tagged with the campaign ID.

## Resource limits

The gateway container starts with a conservative limit and is raised only after L1 calibration. The client and mock hosts are monitored independently because both are macOS and do not provide Linux cgroup semantics.

## 受保护 env 文件与启动方式

- `isolated-stack.env.example` 只有占位符；真实文件放在仓库外并 `chmod 0600`，通过
  `GWLOAD_ENV_FILE` 指向。
- `campaign_ctl.py env-up` 会校验：campaign_id、模型前缀、`_test` 数据库名、固定端口、
  egress proxy base URL、所有密钥非占位符、文件无组/其他权限。缺任一项即拒绝。
- 211 侧 compose 文件复制到 `/tmp/gwload-config-20261221/03-env-deploy/`，env 复制为
  `/tmp/gwload-config-20261221/isolated-stack.env`（0600）。
- 默认 `up -d --no-build` 使用 211 上已加载的 `gw-loadtest-gateway:20261221` 镜像；
  `GWLOAD_SYNC_SOURCE=1` 时先将当前源码同步到 `/tmp/gwload-src-20261221` 再 `up -d --build`。
- `campaign_ctl.py preflight --live` 可只读检查 211 镜像/Compose、30 python3、32 python3/curl；
  `env-up` 在启动 mock 前还会刷新 L0 gate 并重跑同一组前置检查，缺镜像时提示
  `GWLOAD_SYNC_SOURCE=1` 或预加载镜像。
- 任何启动/停止/调 profile/种子/压测/对账动作都要求 `GWLOAD_ENV_APPROVED=1`；未批准时
  `campaign.sh verify` 以退出码 10 结束且不写任何文件（preflight/plan 仅在内存中执行）。
