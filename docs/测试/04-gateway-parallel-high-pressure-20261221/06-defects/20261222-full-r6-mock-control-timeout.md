# 2026-12-22 full 第 6/8 轮 —— mock 控制通道超时（逐端口 SSH）与 macOS /proc 判据

本文件记录 full 第 6 轮（`run_id=20261222T054237-524633000`）与第 8 轮
（`run_id=20261222T060737-485391000`）在 `mock_pool.py` 控制通道出现的 infra 失败。
所有 211 取证均为只读；mock 主机 30 仅操作 `19080–19091`。该缺陷已修复并实机验证。

## 失败事实

### full #6

- `00-L1-healthy` PASS：12849/12849/0，p95=1545.5ms，mock_totals `12867/12867/0`；
  但步骤内 `mock_snapshot_error`（`mock_pool.py snapshot --out ''` 超时）。
- `01-L2-healthy` FAIL `infra_error`：
  `mock_pool profile --role all ... failed rc=1: MOCK_POOL_ERROR RuntimeError: mock profile update failed on p...`
  日志 `/tmp/gwload-ci-full6.log`。
- L2–L7 未执行，`reconciliation_status=NOT_EXECUTED`。

### full #8

- `00-L1-healthy` PASS：12502/12502/0，p95=1626.8ms，p99=2038.5ms；
  `mock_snapshot_error`：`Command '[... mock_pool.py snapshot --out '' ]' timed out after 180 seconds`。
- `01-L2-healthy` FAIL `infra_error`：
  `TimeoutExpired: Command '[... mock_pool.py profile --role all ...]'`（180s 超时）。
  日志 `/tmp/gwload-ci-full8.log`。

## 根因

1. **逐端口 SSH**：`mock_pool.py` 的 `profile`/`reset`/`snapshot` 对每个端口分别建立一次 SSH
   连接（profile 12 次、reset 12 次、snapshot 12×3 个端点 = 36 次）。mock 主机 30 为 macOS，
   实测单次 SSH 建连耗时曾升高至约 5–9 秒；累计超过 `campaign_ctl.mock_pool()` 的 180s 超时，
   导致 snapshot/profile 超时或中途失败（full #6 的 profile 报错即逐端口调用中的一次失败）。
2. **启动判据假设 Linux `/proc`**：`mock_start_command` 读取 `/proc/<pid>/environ` 与
   `/proc/<pid>/cmdline` 核对运行中 mock 的 `MOCK_MODELS`；主机 30 是 macOS（Darwin）没有
   `/proc` ⇒ 报错输出混入批量 stdout，且核对恒失效（无法识别进程复用/模型目录变化）。
3. **先前修复不充分**：提交 `95c272e973` 只加了单端口 HTTP 3 次重试；仍未改变逐端口 SSH 的
   总量，SSH 慢时仍会超时，且未处理 `/proc` 在 macOS 上不存在的问题。

## 修复

改动文件：`docs/测试/04-gateway-parallel-high-pressure-20261221/runner/mock_pool.py`。

1. **单 SSH 批量 admin HTTP**：新增 `_REMOTE_HTTP_PY`（远端 Python `http.client`）、
   `_remote_http_batch`（一次 SSH 执行一批请求，返回逐项 `rc/response`）、
   `_http_batch_with_retry`（最多 3 轮，仅重试失败项，失败详情截断 600 字符）。
   `_post_profile`、`action_reset`、`action_snapshot`、`action_status` 全部改为批量调用。
2. **批量 up/down**：
   - `action_up` 在单次 SSH 内启动全部 12 个 mock（`PORT:<port> <status>` 标记），用正则解析
     `started/restarted/already`；健康检查复用批量 `action_status`。
   - `action_down` 在单次 SSH 内按 pid 文件逐个确认命令行仍为 `server-v3.py` 后 `kill`，
     等待进程退出（最多 2s）并清理 pid 文件，只停认领过的进程。
3. **macOS 兼容判据**：`mock_start_command` 优先读取 `/proc/<pid>/environ`（Linux），否则使用
   `ps eww -p <pid> -o command=` 读取 `MOCK_MODELS`；命令行认领统一用 `ps -p <pid> -o command=`，
   消除 `/proc` 报错污染与核对失效。
4. **测试**：`test_campaign.py` 更新启动判据断言并新增批量 down / 批量 up 解析测试；
   `PYTHONDONTWRITEBYTECODE=1 python3 -B -m unittest .../test_campaign.py` ⇒ **Ran 61 tests OK**
   （13.5s）；`py_compile` 通过。

## 实机验证（mock 主机 30，端口 19080–19091）

| 动作 | 耗时 | 结果 |
|---|---:|---|
| `status`（12 端口） | 6.4s | up_count=12 |
| `down` | 3.9s | stopped_ports 12 个全停 |
| `up` | 12.1s | started_ports 12 个，healthy_ports=12 |
| `up` 幂等重跑 | 7.0s | started_ports=[]，pid 文件逐项不变 |
| `reset` | 1.6s | 12/12 rc=0 |
| `profile --role all`（healthy） | 1.4s | 12/12 rc=0 |
| `snapshot` | 1.7s | 12 端口，metrics 12/12 正常 |

- 注：`env-up` 守卫要求 mock 端口 `up_count=0`；验证后将执行 `mock_pool.py down` 清理，
  再启动 full。
- 证据日志：`/tmp/gwload-ci-full6.log`、`/tmp/gwload-ci-full8.log`、
  `/tmp/gwload-mock-snapshot-test.json`。
