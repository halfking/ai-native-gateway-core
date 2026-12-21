# L0 环境记录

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
