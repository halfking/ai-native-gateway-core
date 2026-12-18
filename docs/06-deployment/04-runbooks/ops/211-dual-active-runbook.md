# 211 多节点（双活 + 副节点）Runbook

> 最后核对：2026-12-18（补 P1-3 连接池分摊与 P1-1 请求体镜像多副本默认关闭的 211 实测读数，部署 build 3477 / `3d72d605`）；
> 2026-12-17（补「请求体镜像（hotzone requests）的取数路径」、upstream `least_conn` 与 k6 容量基线）；
> 2026-12-02 为双主处置轮（旧槽停用复核）。
> 本文描述 211 的**现役多节点形态**：蓝绿双槽（a/b）＋ 双活副节点（-s），
> 三者共用 252 的 PG17（`acc-pg17` 库 `llm_gateway`）与 Redis（`salesdecorate-redis` db5，2026-12-17 实测）。
> 蓝绿单活的切流语义见 [BLUE-GREEN-2S.md](BLUE-GREEN-2S.md)（154/245 同族）；
> 本文只写 211 特有的双活面。

## 形态与端口

| 节点 | 容器 | 端口 | 角色 | 数据卷 |
| --- | --- | --- | --- | --- |
| 主槽（蓝绿活跃槽） | `llm-gateway-211-a` / `-b` | 8781 / 8783 | `active`（全部后台循环归属） | `data/` `logs/` |
| 副节点 | `llm-gateway-211-s` | 8784 | `traffic-only`（只接流量） | `data-s/` `logs-s/`（独立卷） |

- nginx upstream `ns_llm_gateway_upstream` 双行 `least_conn`（2026-12-17 起；此前为默认轮询）：主行 = 蓝绿活跃槽端口，副行 = 8784。
- `least_conn;` 于 2026-12-17 加入（改前备份 `/etc/nginx/conf.d/ns-gateway-211.conf.bak-least-conn-20261217`）；`scripts/ops/nginx-upstream-port.py` 的 `--add-server` / `--remove-server` / `--switch` 实测均保留该行。
- 副节点镜像/env 复用在役主槽（`--start-secondary` 派生），与在役二进制零漂移。
- 副节点 env：`/opt/llm-gateway-go-211/env/secondary.env`（600），显式覆盖
  `LLM_GATEWAY_RUNTIME_ROLE=traffic-only`、`LLM_GATEWAY_DB_MAX_CONNS=10`、
  `LLM_GATEWAY_LOG_INDEX_DIR/SESSION_RAW_DIR`（独立卷）。

## 日常操作（全部走标准脚本，不手拼 docker）

```bash
bash scripts/deploy-211.sh --status            # 槽位 + 副节点健康 + 双活形态
bash scripts/deploy-211.sh --start-secondary   # 起副节点 + nginx 追加 8784 行
bash scripts/deploy-211.sh --stop-secondary    # 停副节点 + 收缩回单活（常规部署前必做）
bash scripts/deploy-211.sh                     # 常规蓝绿部署（双活常态下会被守卫拦下）
```

常规部署顺序：`--stop-secondary` → 部署 → `--start-secondary`。
引擎在双活常态下会自动收挂（2026-11-30 起），但显式两步仍是推荐路径。

## 按节点排查（日志/归档为什么只在一台机器上）

节点本地状态**有意分卷**，跨节点查询默认只命中一个节点：

| 数据 | 落点 | 影响与处置 |
| --- | --- | --- |
| Bleve 全文索引 | 各自 `data*/bleve-index/` | `/api/admin/logs/search` 只搜**本节点**日志。查另一节点：对 8781/8784 分别调用同一端点再人工合并 |
| 请求原始归档 | 各自 `data*/session-archive/` | 请求详情按节点落盘。查某条请求先看 `request_id` 被哪个节点接流（nginx access log 或两侧日志各 grep 一次） |
| 请求体镜像（hotzone `requests/`） | 各自 `data*/hotzone/requests/` | 仅灾备人工取数、**不参与任何读路径**；**多副本（`LLM_GATEWAY_REPLICA_COUNT>1`）默认关闭**（P1-1）；opt-in / 单实例时 DB 无节点列 ⇒ 逐副本卷查找，见下节「请求体镜像（hotzone requests）的取数路径」 |
| 附件（`LLM_GATEWAY_STORAGE_TYPE=local`） | 各自 `data*/attachments/`（容器 `/app/data/attachments/`） | **多副本下不跨副本可见**：上传落 A 副本的文件在 B 副本读不到。当前保持 **local**（未切对象存储）；211 存量约 388 文件 / 47M，切 S3/OSS 需 owner 提供对象存储凭证与迁移窗口（切换前先做存量迁移） |
| 会话/限流/任务队列 | PG / Redis 共享 | 无节点差异 |
| 凭据熔断 `circuit_state` | PG 共享列 | 多实例下是 last-writer-wins **近似信号**（`domains/credential/state_sync.go` 注释明示）；以此做自动决策前先对两节点 `/version` 与凭据健康端点交叉核对 |

## 请求体镜像（hotzone requests）的取数路径

> 2026-12-18 P1-1 收口：**多副本（`LLM_GATEWAY_REPLICA_COUNT>1`）默认显式关闭**
> 请求体镜像（`HotZone.RequestMirror` 默认 false，启动日志记录「请求体镜像未装配」）；
> 单实例（未设或 ≤1）保持默认开启。确需在多副本写入可设
> `LLM_GATEWAY_HOTZONE_REQUEST_MIRROR=true` 显式 opt-in。
> 2026-12-17 的「保持现状 + 文档化取数路径」只适用于 opt-in / 单实例场景——镜像不参与
> 任何读路径、只是 7h / 1GB 短期热区、落共享对象存储需新写后端且会把敏感正文搬上共享存储。

**定位与写入语义**

- 镜像**不参与任何读路径**：admin 请求详情查 PG（避免文件缺失导致详情 404 的语义分裂）；
  镜像只服务**灾备人工取数** + G2「文件命中」观察。
- 写入 **fail-open**：写失败仅记监控计数，绝不阻断主链路（`storage/file/request_mirror.go`）。
- 路径布局（`{HotZone.Dir}` 下，按 UTC 日期分桶）：

  ```
  {HotZone.Dir}/requests/{tenantID}/{YYYY-MM-DD}/{requestID}.{req|resp|out}.json.gz
  ```

  `req` = 上行请求 body；`resp` = 非流式下行响应；`out` = 流式终态。
- **按节点分片**：主槽与副节点热区物理隔离（主槽 `data/`、副节点 `data-s/`），
  跨节点**不共享、不可见**。

**磁盘落点（211，容器内 `/app/data/hotzone` = 宿主 bind mount）**

| 节点 | 宿主路径 | 容器内路径 |
| --- | --- | --- |
| 主槽（蓝绿活跃槽） | `/opt/kaixuan/data/llm-gateway/data/hotzone/requests/` | `/app/data/hotzone/requests/` |
| 副节点（`-s`） | `/opt/kaixuan/data/llm-gateway/data-s/hotzone/requests/` | `/app/data/hotzone/requests/` |

**取数命令（按 requestID 逐副本卷找）**

`request_logs` **没有**节点/实例列，镜像写失败的 Warn 走默认 `slog`（不带 `gateway_node`）
⇒ **无法从 DB 定位这条请求落在哪个副本**。要么看 nginx access log / 两侧日志 grep `request_id`
判断落点（与「请求原始归档」同一做法），要么直接两个副本卷都找：

```bash
# 211 上执行：两个副本卷都查（命中即为落盘节点）
for root in /opt/kaixuan/data/llm-gateway/data /opt/kaixuan/data/llm-gateway/data-s; do
  find "$root/hotzone/requests" -name '<requestID>.*.json.gz' -print 2>/dev/null
done

# 解压预览（gzip 压缩的 JSON）
gzip -dc /opt/kaixuan/data/llm-gateway/data/hotzone/requests/<tenantID>/<YYYY-MM-DD>/<requestID>.req.json.gz | head -c 2000
```

目录按 `{tenantID}/{UTC 日期}` 两级分桶 ⇒ 已知道租户与日期时可直接缩小查找面。

**保留窗口（不是归档）**

| 旋钮 | 默认 | 范围 | 说明 |
| --- | --- | --- | --- |
| `LLM_GATEWAY_HOTZONE_RETENTION_HOURS` | 7 | 1–168 | trimmer 按小时阈值删文件（保留日期目录） |
| `LLM_GATEWAY_HOTZONE_MAX_SIZE_GB` | 1 | 1–100 | `requests/` `cache/` `session_bodies/` 三子树**共享**的硬上限 |
| `LLM_GATEWAY_HOTZONE_ENABLED` | true | — | 热区总开关 |
| `LLM_GATEWAY_HOTZONE_DIR` | `./data/hotzone` | — | 容器 WORKDIR=`/app` ⇒ `/app/data/hotzone` |
| `LLM_GATEWAY_HOTZONE_REQUEST_MIRROR` | 单实例 true / 多副本（`REPLICA_COUNT>1`）false | — | lite 模式不装配镜像；opt-in 设 `true`，关闭设 `false` |

- 默认值来源：`config/storage.go` 的 `ApplyHotZoneDefaults()`（`RequestMirror` 默认值按 `LLM_GATEWAY_REPLICA_COUNT` 区分：单实例 true / 多副本 false）与 `cmd/gateway/storage_mode_init.go` 的 full 分支。
- **211 实测（2026-12-18，只读）**：部署 build 3477 后两副本启动日志均为「请求体镜像未装配（RequestMirror=false…）」且 `replica_count_env=2` ⇒ 多副本默认关闭已生效。
- **211 实测（2026-12-17，只读）**：`/opt/kaixuan/data/llm-gateway/data/hotzone/requests/` 约 650M / 18441 个文件；
  超 24 小时的 0 个、最近 1 小时新增约 2350 个 ⇒ **有效窗口仅约 7 小时**（trimmer 按 7h 阈值删除）。
  主机 `rpool/docker-data` 可用 969G（两副本各几百 MB 无容量压力）。

## 常见症状 → 首查项 → 修正动作

- **症状：`/api/system/version` 一半新一半旧（前端更新横幅常驻）**
  首查：`--status` 的副节点版本行与主槽是否一致。
  修正：`--stop-secondary && --start-secondary`（副节点重建时重新复用在役主槽镜像与 web 种子；r9 真机缺陷已修为按在役槽选种）。
- **症状：公网 502 且 `--status` 显示 upstream 端口无监听**
  首查：`docker ps` 两槽容器状态 vs `grep -A3 ns_llm_gateway_upstream /etc/nginx/conf.d/ns-gateway-211.conf`。
  修正：upstream 指到的槽没起 ⇒ 按蓝绿回滚（`deploy-211.sh` 部署段自带 abort 回切）；副节点行悬挂 ⇒ `--stop-secondary` 摘行。
- **症状：副节点 unhealthy / exited**
  首查：`docker logs llm-gateway-211-s --tail 50`；`secondary.env` 键数（应 ~49 键）。
  修正：env 派生缺陷（缺 DATABASE_URL 等）⇒ 重新 `--start-secondary`（会从 gateway.env 重新派生）；容器被部署自动停掉属正常（自动收挂语义），部署完成后补 `--start-secondary`。
- **症状：日志搜索结果缺另一节点的记录**
  首查：确认请求落在哪个节点（两节点 logs 各 grep request_id）。
  修正：属形态限制非故障；跨节点合并搜索是已登记缺口（P1），当前人工两侧查询。
- **症状：`docker ps` 看到三个 `llm-gateway-211-*` 容器 / 两槽 `/version` 都是 `active`**
  首查：双主形态（旧槽被手工 `docker start` 复活成第二个 `active`）。
  修正：见「异常形态：双主（三容器并存）的识别与处置」——停掉不在 upstream 的旧槽并复核四项。

## 异常形态：双主（三容器并存）的识别与处置

2026-12-01 22:39 复查在 211 真实出现过一次，成因与处置如下。

### 成因

蓝绿部署会把旧槽停掉并在日志里留下回滚提示（形如「b 已停，可 docker start 回滚」）。
**手工 `docker start` 旧槽会复用旧容器**：容器不重建、镜像层不刷新、`env` 不重派生，
于是它跑的是**上一次的二进制**、且**没有 `LLM_GATEWAY_RUNTIME_ROLE` 键** ⇒ 角色回落成 `active`
⇒ 与在役主槽形成**两个 active**（双主）。

> **坑：`docker ps` 看着三容器镜像一样，代码却不一样。** 三个槽的 image tag 都是
> `llm-gateway-211`，但 `docker inspect` 的 image id 相同**不代表容器内二进制相同**。
> 判定版本要看槽自己的 `/version`（`git_sha` / `build_seq`），不要看 `docker ps` 的 IMAGE 列。

### 识别（三条判定，任一成立即双主）

1. **容器数**：`docker ps --filter 'name=llm-gateway-211-'` 出三个（`-a` / `-b` / `-s`）。
2. **角色数**：逐槽读 `/version` 的 `runtime_role`。规范态**恰好一个 `active`**（在役主槽）
   + 一个 `traffic-only`（副节点）；**出现两个 `active` 即双主**。
   ```bash
   for p in 8781 8783 8784; do
     printf '%s -> ' "$p"
     curl -s -m 5 "http://127.0.0.1:$p/version" \
       | python3 -c "import sys,json;d=json.load(sys.stdin);print(d.get('runtime_role'),d.get('git_sha'),'seq='+str(d.get('build_seq')))"
   done
   ```
3. **PG 客户端数**：双活规范态是**两**个客户端 IP（旧槽的 IP 会消失）：
   ```bash
   docker exec acc-pg17 psql -U postgres -d llm_gateway -tAc \
     "select client_addr::text||' = '||count(*) from pg_stat_activity where datname='llm_gateway' group by client_addr"
   ```
   槽 IP 对照：`docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' llm-gateway-211-<slot>`

### 处置

停掉**不在 upstream 里**的那个旧槽（容器保留、`docker start` 可回滚）：

```bash
docker stop llm-gateway-211-b
```

停完必须复核四项，任一不符说明没收干净：

| 复核项 | 期望 |
| --- | --- |
| `docker ps -a --filter 'name=llm-gateway-211-'` | 旧槽 `Exited (0)`，在役槽仍 `healthy` |
| `grep -A4 'upstream ns_llm_gateway_upstream' /etc/nginx/conf.d/ns-gateway-211.conf` | **仍是双行**（8781 主行 + 8784 副行），旧槽端口不在其中 |
| 两槽 `/readyz` | 均为 `{"status":"ready"}`（database + redis connected） |
| PG 客户端来源 | 收敛为**两**个 IP（旧槽 IP 消失） |

### 禁忌

- **不要 `docker start` 旧槽**（除非明确要走蓝绿回滚）——它会复活一份旧二进制并成为第二个 `active`。
- **不要往 upstream 加第三个端口**——双活的语义就是「一 active + 一 traffic-only」。
- **不要 `docker rm` 旧槽**——停掉即可，保留回滚路径；删容器连回滚路径一起没了。

### 双主期间的实际影响（2026-12-01 实测）

旧槽不在 upstream ⇒ **无公网流量**，影响面限于后台独占循环：实测两侧同时在跑
`active` 独占循环（在役槽 `GenerateSummary failed` 461 条、旧槽 `summary generated` 74 条），
`ursm.v2` persist 两侧各 committed 10 次 ⇒ **PG 存在双写**。压力面：PG 连接被第三客户端分食，
后台写被放大。处置优先级：高于任何新功能，低于回滚与切流操作。

## 排查时的三个环境坑（2026-12-01 实测）

- **SSH 别名**：`ssh 211` = `192.168.31.211`（内网直连）；`ssh 211-mesh` = `100.106.67.198`（mesh 侧）。
  用错地址会超时，别据此判断「211 不可达」。
- **nginx Host 头**：直连 mesh 入口 `http://100.106.67.198:8000/...` 会命中 `server_name _` 默认块
  ⇒ 被 SSO 302 到登录页。**带 `Host: gateway.msgw-internal.itestu.cn`** 才命中网关 server 块
  （该块 `location /` 全量直通 `ns_llm_gateway_upstream`，无 `auth_request`）。
- **公网入口**：`https://gateway.msgw-internal.itestu.cn/`（HTTP 会 301 跳 HTTPS）。

## 压测后的 PG/Redis 判读口径（2026-12-02 实测补入）

> **先记住这一条：任何「计数型」健康指标，用前先问它【有没有上限】。**
> 有上限的容器里，计数恒定 ≠ 没有变化。

### Redis slowlog：`len` 不是增量指标

Redis slowlog 是**定长环形缓冲**，`max-slowlog-entries` 默认 **128**。满了以后：

- `slowlog len` **恒为 128**，新条目挤掉旧条目 ⇒ **「len 没变」不构成任何证据**
- 判据必须用 **ID 区间 ＋ 时间分布**（ID 单调递增）
- 本实例 `slowlog-log-slower-than = 10000`（10ms 阈值）

服务端统计（**只取命令名、避开命令参数里的非 UTF-8 字节**；2026-12-17 复核容器为 `salesdecorate-redis`，需先从 gateway.env 导出 `REDISCLI_AUTH`）：

```bash
docker exec -e REDISCLI_AUTH salesdecorate-redis redis-cli -n 5 EVAL "
local e = redis.call('SLOWLOG','GET',200)
local base=tonumber(ARGV[1]); local winend=tonumber(ARGV[2])
local cnt={}; local total=0; local sumdur=0; local maxdur=0
for i=1,#e do
  local ts=tonumber(e[i][2]); local dur=tonumber(e[i][3])
  if ts>=base and ts<=winend then
    local cmd=e[i][4][1]; cnt[cmd]=(cnt[cmd] or 0)+1
    total=total+1; sumdur=sumdur+dur; if dur>maxdur then maxdur=dur end
  end
end
local keys={}; for k in pairs(cnt) do keys[#keys+1]=k end; table.sort(keys)
local out={}; for i=1,#keys do out[#out+1]=keys[i]..'='..cnt[keys[i]] end
out[#out+1]='__TOTAL__'..total
out[#out+1]='__AVG_US__'..(total>0 and math.floor(sumdur/total) or 0)
out[#out+1]='__MAX_US__'..maxdur
return out" 0 "$BASE" "$WINEND"
```

**判读口径**：拿「压测窗口内」与「窗口后常态」两段**同口径**对照
（条数、平均耗时、最大耗时）⇒ 只有量级出现差异才叫压测压出了问题。
2026-12-01 压测实测：压测期 31 条 / avg 25.8ms / max 72ms，窗口后 17 条 / avg 16.7ms / max 30ms
⇒ **同量级，无压测诱发的慢查询劣化**。

### PG：三处口径陷阱

| 读数 | 陷阱 | 正确口径 |
| --- | --- | --- |
| `pg_stat_database` 累计量 | 起点是 `stats_reset`，**压测后仍有自然流量** ⇒ 不可整体归因给压测 | 先读 `stats_reset` 明确增量窗口；能按时间窗切分的才算干净归因 |
| `pg_stat_statements` | 本实例**扩展在、但未真正加载**（`must be loaded via "shared_preload_libraries"`）⇒ 慢查询 Top 与 temp spill 归因**都读不到** | 别把它当「无慢查询」；是**读数盲区** |
| `pg_stat_checkpointer` | PG17 已把 checkpoint 统计拆出（列名是 `num_timed` / `num_requested`，旧名 `checkpoints_timed` 已不存在）；且该表**独立重置**（本实例起点 2026-10-24）⇒ 其计数**不是压测窗口** | 只把它当长期健康参考，不当压测期读数 |

**并发面是「双活有无结构性损伤」的真判据**（这几项应逐项为零）：
`conflicts` / `deadlocks` / `waiting_locks` / `xact_age>60s` / `idle in transaction>30s`，
再加缓存命中率与 `max_connections` 余量。

**连接面读数**（双活规范态应恰为**两**个客户端 IP）：

```bash
docker exec acc-pg17 psql -U postgres -d llm_gateway -tAc \
 "select client_addr::text||' = '||count(*) from pg_stat_activity where datname='llm_gateway' group by client_addr"
```

### 既有运维缺口（非压测所致、待 owner 裁决）

2026-12-01 实测发现三张高膨胀表 **`autovacuum_count = 0`**（从未跑过 autovacuum）：
`request_state_transitions` 死元组率 66.2%、`credential_probe_queue` 95.7%、`outbox_events` 50.2%。
⇒ 压测验收不覆盖此项；清理与调参属 owner 口径，本 runbook 只登记事实。

## 容量口径

- PG 连接：主槽池按 `clamp(instance/8,4,32)` 自动下调（`db/db.go`），再按 `LLM_GATEWAY_REPLICA_COUNT` 分摊（2026-12-18 实测：211 主槽 `REPLICA_COUNT=2` ⇒ 上限 32→16，日志 `postgres: pool cap divided across replicas`；副节点显式 `LLM_GATEWAY_DB_MAX_CONNS=10`）⇒ 双节点池上限合计 26 槽，给同机 acc-pg17 上其它产品留窗口。
- 2026-12-18 部署（build 3477 / `3d72d605`）后形态：主槽 `llm-gateway-211-b`@8783（active）＋副节点 `llm-gateway-211-s`@8784（traffic-only），nginx upstream 保留 `least_conn`；副节点启动日志确认 `LLM_GATEWAY_DB_MIGRATIONS_MODE=off`（跳过 DDL，仅做 schema 兼容性校验）。
- Redis：会话/限流/任务队列全共享；副节点不加写入面（traffic-only 跳过数据面专属循环；物化视图刷新**有意**双实例共存，由 advisory lock/distlock 去重，2026-09-01 设计口径）。
- 连接池按副本分摊：`deploy-211.sh` 默认 `DD_REPLICA_COUNT=2`；引擎把 `LLM_GATEWAY_REPLICA_COUNT` 写入主槽 `gateway.env` 与 `GW_ENV`（跨部署保留，手改主槽 env 优先于 `DD_REPLICA_COUNT`），副节点从主槽 env 继承同一值（2026-12-18 起）。

## 容量基线（k6，2026-12-17 实测）

- 场景脚本：`tests/k6/scenarios/04-211-dual-baseline.js`（零副作用健康面：交替 `/readyz` 与 `/healthz`；每个请求都会让网关 Ping PG + Redis）。
- 运行方式（在 211 本机、经 nginx 的 mesh 入口，不经公网/TLS；目标 `http://100.106.67.198:8000` + `Host: llm.itestu.cn`）：

```bash
k6 run --summary-export=/tmp/k6-211-summary.json tests/k6/scenarios/04-211-dual-baseline.js
```

- 负载模型：`ramping-arrival-rate`，20（起始 5s）→ 50 → 100 → 200 → 400 req/s（每档 10s 爬升 + 15s 平台，末尾 5s 降载，总 1m50s）。
- 结果（k6 v1.4.0，`k6_rc=0`，全部 threshold 通过）：

| 指标 | 实测 |
| --- | --- |
| 总请求 / 失败 | 17,950 / 0（失败率 0.00%） |
| 平均吞吐（含爬升） | 163.17 req/s；最高档 400 req/s 平台无错误 |
| 延迟 avg / med | 1.25 ms / 0.64 ms |
| p90 / p95 / p99 | 1.79 ms / 4.93 ms / 10.96 ms |
| max | 68.07 ms |
| 最大并发 VU | 3（`preAllocatedVUs=50` 未打满） |

- 双节点分布（网关 `http_request` 日志按 UA `k6-211-dual-baseline/2026-12-17` 计数；`/healthz` 不入网关访问日志，故按 `/readyz` 半量统计）：主槽 `llm-gateway-211-a` **4,560** / 副节点 `llm-gateway-211-s` **4,436** ⇒ **50.7% / 49.3%**（`least_conn` 生效）。
- 压测前后 PG（`acc-pg17` / `llm_gateway`）：`max_connections=500`，总会话 113 → 111；按客户端连接数逐项不变；`conflicts=0→0`、`deadlocks=0→0`、锁等待 0、idle in transaction >30s 0、事务年龄 >60s 0。
- 压测前后 Redis（`salesdecorate-redis` db5）：slowlog `len=9→9`，最新条目 ID 仍为 8（ts=1797495990），**无新增慢查询**（slowlog 阈值 10ms）。
- 口径边界：本基线覆盖的是 **nginx → 网关 HTTP 控制面 + PG/Redis Ping 路径**；未压 `/v1/chat/completions`（需要有效 `sk-*` key 且会触发上游 LLM 计费）与 `/v1/models`（211 现有 env API key 实测 401）。模型推理链路容量需另配测试 key 后单独测。
