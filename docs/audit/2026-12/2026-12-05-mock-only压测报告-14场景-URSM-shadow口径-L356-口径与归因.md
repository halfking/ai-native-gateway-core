# L356／第 227 轮 —— 模拟供应商腿 14 场景压测（新口径基线）口径与归因

**本文件是证据，不是结论复述。** 全部读数为实测值，取证命令随每条给出。
对照基线：L353 终版报告 `2026-12-05-mock-only压测报告-14场景终版-L353.{json,md}`（同目录，已在仓内）。

---

## 一、本轮口径（★ 为什么这轮读数与 L353 可比 ★）

| 项 | 实测值 | 取证 |
|---|---|---|
| URSM v2 模式 | **shadow**（逐字） | 网关启动日志：`"msg":"ursm.v2 manager constructed","mode":"shadow"` |
| URSM authoritative 路由拒绝 | **全程 0 次** | `docker logs lgw-mock-only-gateway \| grep -c "FilterAndScore failed, rejecting authoritative route"` ⇒ `0` |
| 请求租户 | `tenant_id: ""`（静态键天生无租户） | 日志 `"msg":"routing_resolve"` 的 `tenant_id` 字段 |
| 空租户下的候选数 | **4（正常解析）** | 同上 `candidates_count: 4` ⇒ 空租户**未**被整批拒 |
| 镜像构建时刻 | `2026-12-05T09:32:26.394623882Z`（＝17:32 CST） | `docker inspect lgw-mock-only-gateway:local --format '{{.Created}}'` |
| 镜像内含的最近产品代码 | `ae9f195de2`（14:07:59，`fix(provider): 零候选归因的租户口径与候选 SQL 对齐`） | `git log -- internal domains pkg cmd provider middleware admin security` |
| 镜像版本自证 | **不能自证**（`git_sha: unknown`、`build_date: unknown`） | `/healthz` 响应体 ⇒ 只能用构建时刻晚于提交时刻**间接**说明 |
| 口径钉死位置 | `tests/mock-system-test/docker-compose.mock-only.yml:193#URSM_V2_MODE` | 文件内容 |

**★ 一条边界（★ 必须写明 ★）**：镜像 `git_sha=unknown` ⇒ **镜像本身无法自证含哪些代码**，
「含 `ae9f195de2`」是「构建时刻 17:32 晚于该提交 14:07」这一**推断**，不是镜像自报。

**★ 空租户没被拒的机制（★ 支撑「本轮与 L353 同路径」 ★）**：
L354 轮在 authoritative 模式下实测到 4 个候选被**整批**拒（`seed_count=4`、`tenant_id is required`）、
G4 直连得 503；本轮 shadow 模式下同一现象不再出现（`candidates_count: 4`）⇒
**本轮的路由行为与 L354 轮的 authoritative 场景不同、与 L353 轮相同**。

---

## 二、宿主负载读数（★ 性能读数的可比性前提 ★）

| 时点 | load average | 取证 |
|---|---|---|
| 压测起点（09:46Z 前） | **15.98 → 12.88** | 压测启动前采样的 `uptime` |
| 压测终点（10:05Z 后） | **14.06 / 14.87 / 16.63** | `uptime` |
| 结论 | 压测窗口内宿主负载 **14–16** 区间，**未出现 L355 轮那种 31.63 的争用尖峰** | |

**★ 诚实边界（★ 关键 ★）**：**L353 轮没有留下宿主负载读数**（逐字核对 L353 台账段 ⑥，零命中）
⇒ **跨轮的 p50/p95 只能作定性参考，不能当严格可比基线**。
L353 台账自身已写明同一条纪律：「**性能读数**和**正确性读数**的**可比性**要求不同：
后者只要同一棵树，前者还要求**同一台机器的同一负载**」。

---

## 三、逐场景对照（L353 终版 vs 本轮）

判定一致 **14/14**；通过数 **12/14 → 12/14**；两条红仍是 **S01** 与 **S12**。

| 场景 | L353 | 本轮 | L353 p50/p95 (ms) | 本轮 p50/p95 (ms) | 变化 |
|---|---|---|---|---|---|
| S01_baseline | ❌ | ❌ | 3929.5 / 5280.7 | 4468.5 / 5582.4 | ＝ |
| S02_single_5xx_failover | ✅ | ✅ | 2017.7 / 3392.1 | 2172.2 / 3622.0 | ＝ |
| S03_consecutive_5xx_demotion | ✅ | ✅ | 2315.4 / 2947.2 | 2101.0 / 2900.8 | ＝ |
| S04_slow_vendor | ✅ | ✅ | 1684.3 / 24258.2 | 1449.8 / 24428.0 | ＝ |
| S05_rate_limit_429 | ✅ | ✅ | 2389.5 / 3349.7 | 1992.2 / 3518.9 | ＝ |
| S06_all_down_graceful | ✅ | ✅ | 516.7 / 17562.5 | 409.3 / 16753.6 | ＝ |
| S07_recovery | ✅ | ✅ | 1414.1 / 1965.0 | 1550.2 / 1856.4 | ＝ |
| S08_stream_integrity | ✅ | ✅ | 2926.7 / 3806.3 | 2467.8 / 3320.2 | ＝ |
| S09_broken_stream | ✅ | ✅ | 1409.3 / 1805.1 | 1124.5 / 1372.9 | ＝ |
| S10_flaky_vendor | ✅ | ✅ | 2337.1 / 3397.3 | 2827.5 / 4804.4 | ＝ |
| S11_chaos_mixed | ✅ | ✅ | 5684.2 / 27286.4 | 1763.3 / 28829.4 | ＝ |
| S12_burst_high_concurrency | ❌ | ❌ | 15313.1 / 20472.7 | 11949.8 / 16108.0 | ＝ |
| S13_long_session_multiturn | ✅ | ✅ | 1808.2 / 2891.0 | 1541.4 / 2239.2 | ＝ |
| S14_sustained_soak | ✅ | ✅ | 7540.4 / 10421.9 | 6063.6 / 8333.7 | ＝ |

### 两条红的定性（★ 沿用 L353 已定的性、★ 本轮读数复现 ★）

**S01（❌）＝ 判据与量具实际能力不匹配，★ 不是功能退化 ★**：
成功率 **200/200（100%）**、四家 mock 全命中、错误类为空、状态码全 `200` ⇒ 功能面无红；
判据 `tests/mock-system-test/mock_only_loadtest.py:791#passed` 要求 **p95 < 5000ms**，本轮实测 **p95 = 5582.4ms** ⇒ 越线。
L353 轮同场景两次跑也越线（暖卷 5280.7ms、全新卷 7337.2ms）⇒ **同一结论跨轮复现**。

**S12（❌）＝ 已知真缺陷（★ 候选缓存代次失效致 500 ★）**：
本轮 2000 请求 / **1984 成功 / 16 个 500**（成功率 99.2%），判据
`tests/mock-system-test/mock_only_loadtest.py:1061#passed` 要求成功率 ≥99% **且** p95 < 5000ms。
**注意 p95 本轮比 L353 更低（16108.0 vs 20472.7）⇒ 500 变多不是因为变慢。**

---

## 四、★ 500 的逐字归因（★ 本轮零新缺陷的决定性证据 ★）

**全程 21 个 500（16 个在 S12、5 个在 S14）⇒ 21/21 全部同一根因。**

单个请求的完整链路（`request_id` 已被产品 REDACTED）：

```
{"msg":"candidates_resolved","elapsed_ms":1051,"candidates_count":0,
 "err":"candidate lookup invalidated after 3 attempts: candidate cache invalidated during lookup: queried generation 878, current generation 879"}
{"msg":"failed to get candidates from provider",
 "error":"candidate lookup invalidated after 3 attempts: candidate cache invalidated during lookup: queried generation 878, current generation 879",
 "code":"routing_database_error","model":"mock-model-fast"}
{"msg":"http_request","path":"/v1/chat/completions","status":500,"status_text":"Internal Server Error",
 "duration_ms":1840,"response_bytes":157,"error.kind":"server_error"}
```

⇒ **与 L349／L350／L353 轮登记的 S12 真缺陷完全同源**（候选缓存代次在查询中被并发失效 ⇒ 3 次重试耗尽 ⇒ 500 回给客户端）。
⇒ **本轮未出现任何新缺陷。**

计数取证：
- `docker logs lgw-mock-only-gateway \| grep -c '"status":500'` ⇒ **21**
- `docker logs lgw-mock-only-gateway \| grep '"msg":"failed to get candidates from provider"'` ⇒ 全部 21 条的 `code` 均为 **`routing_database_error`**、`error` 均含 `candidate lookup invalidated after 3 attempts`
- `docker logs lgw-mock-only-gateway \| grep -c '"status":503'` ⇒ **15**（全部属 S06「四家全倒」场景的预期 503）

**★ S12 的 500 计数跨轮波动（★ 如实登记、★ 不夸大 ★）**：L353 终版 **5 个**、本轮 **16 个**。
两轮**宿主负载不可比**（L353 侧无负载读数）⇒ **不能据此断言「缺陷变严重」**；
但**计数本身不稳定**这一事实值得登记（可能是竞态窗口宽度随并发时序变化）。
⇒ **S12 仍是 owner 裁决项（本车道不代改路由核心路径）**。

---

## 五、压测后的活栈门（★ 证明压测没把栈跑坏 ★）

`bash tests/mock-system-test/run-mock-only.sh gate` ⇒ **G1–G6 全绿、EXIT=0**：

```
[ok] G1 /healthz ok
[ok] G2 all non-mock providers/credentials disabled (providers_bad=0 creds_bad=0)
[ok] G3 mock topology: providers=4 credentials=4 bindings=12 routable=12
[ok] G4 static-key E2E: mock-vendor-delta
[ok] G5 admin login ok（admin 依赖的杠杆可用）
[ok] G6 日报终版口径 ok（day=2026-12-04 version=request-reconciliation-v2 projection.source=request_metrics）
[ok] G6 当天（2026-12-05）不出终版日报（★ 口径：只有结束的日才有终版 ★ code=400）
[stack] migration failure ledger: 22 entries (source: host-copy; volume: lgw_mock_only_pg@2026-12-05T07:11:14Z)
[ok] all gates passed
```

★ 台账行（**22 条**、来源 `host-copy`、卷标识与 L353 同）与压测报告 `env` 里的
`migration_failures: 22`／`migration_ledger_origin: "host-copy"`／同卷标识 **三面一致** ★

---

## 六、复现命令

```bash
# 起栈（★ 免 --build；★ 不要导出 MOCK_GO_IMAGE 之类变量 ★）
docker compose -p lgw-mock-only -f tests/mock-system-test/docker-compose.mock-only.yml up -d
bash tests/mock-system-test/run-mock-only.sh load     # 14 场景全量
bash tests/mock-system-test/run-mock-only.sh gate     # G1–G6
```

本轮原始报告（**被 `.gitignore` 忽略、★ 证据不进仓等于没有 ★**）：
`tests/mock-system-test/reports/mock-only-20261205T100526Z.{json,md}`（已复制进本目录）。

---

## 七、★ 候选诊断类日志的定性（★ 受控复现、★ 顾问复核点名的第三处 ★）

全量跑日志里除 500 之外还有两类诊断，顾问复核点名为「未分类」：

- `[candidate_diag] cache_empty` **9** 条 ＋ `[candidate_diag] db_empty` **1** 条
- `router: all candidates unavailable` **13** 条（`reasons={"state:rate_limit":3}`）

**受控复现**（★ 单场景开关：★ `mock_only_loadtest.py --scenarios S05,S06` ★）：

```bash
docker exec lgw-mock-only-clients python3 /workspace/mock_only_loadtest.py --scenarios S05,S06
# ⇒ [10:16:44] ⇒ S05_rate_limit_429: ✅ PASS
# ⇒ [10:17:05] ⇒ S06_all_down_graceful: ✅ PASS
# ⇒ 测试完成: 2/2 通过
```

| 观测项 | 全量跑 | 受控复跑（S05+S06） |
|---|---|---|
| `candidate_diag` cache_empty / db_empty | 9 / 1 | **9 / 1**（计数完全对上） |
| `router: all candidates unavailable` | 13 | **13**（计数完全对上） |
| 落点时刻 | 09:51:40–09:51:53 | 10:16:48–10:17:05（**S06 窗口 10:16:46–10:17:05**） |
| 窗口内 `status:500` | — | **0** |
| 窗口内 `status:503` | — | **15** |
| S06 判据读数 | — | 15 请求**全部 503**、0% 成功（不伪成功）、p95 16,838.2ms（<90s）⇒ **PASS** |
| S05 判据读数 | — | 120/120 全绿、alpha 恒 429 被网关吸收 ⇒ **PASS** |

**定性**：这两类诊断**全部落在 S06「四家全倒」的注入窗口内**，
**与请求失败无因果关系**（复跑窗口内 **500 = 0**，S06 的 15 个请求**全部**拿到 503）⇒
**是 S06 的预期诊断输出、不是新缺陷、也不是裁决项 A 的「模型零 offer」第三类**。

**★ 但如实登记**：S06 判据「必须 5xx」与产品「永久性原因用 4xx」的**口径冲突仍未裁决**（★ 沿用既有 owner 裁决项、★ 本轮不代改 ★）。

**★ 一条取证说明**：★ 本轮全量跑结束后 mock 栈被停（★ 容器移除 ⇒ 日志随容器消失 ★）★
⇒ ★ 上表的「全量跑」列是**停栈前**采到的读数、★ 「受控复跑」列是**重新起栈后**（★ 免 `--build`、★ 同一镜像 ★）实测 ⇒ ★ **两列的计数完全对上** ★
