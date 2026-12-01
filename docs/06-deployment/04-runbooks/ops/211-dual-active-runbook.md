# 211 多节点（双活 + 副节点）Runbook

> 最后核对：2026-12-01（211 真机双活恢复轮）。
> 本文描述 211 的**现役多节点形态**：蓝绿双槽（a/b）＋ 双活副节点（-s），
> 三者共用 252 的 PG17（`acc-pg17` 库 `llm_gateway`）与 Redis（`wm-acc-chain-redis` db5）。
> 蓝绿单活的切流语义见 [BLUE-GREEN-2S.md](BLUE-GREEN-2S.md)（154/245 同族）；
> 本文只写 211 特有的双活面。

## 形态与端口

| 节点 | 容器 | 端口 | 角色 | 数据卷 |
| --- | --- | --- | --- | --- |
| 主槽（蓝绿活跃槽） | `llm-gateway-211-a` / `-b` | 8781 / 8783 | `active`（全部后台循环归属） | `data/` `logs/` |
| 副节点 | `llm-gateway-211-s` | 8784 | `traffic-only`（只接流量） | `data-s/` `logs-s/`（独立卷） |

- nginx upstream `ns_llm_gateway_upstream` 双行轮询：主行 = 蓝绿活跃槽端口，副行 = 8784。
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
| 会话/限流/任务队列 | PG / Redis 共享 | 无节点差异 |
| 凭据熔断 `circuit_state` | PG 共享列 | 多实例下是 last-writer-wins **近似信号**（`domains/credential/state_sync.go` 注释明示）；以此做自动决策前先对两节点 `/version` 与凭据健康端点交叉核对 |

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

## 容量口径

- PG 连接：主槽池按 `clamp(instance/8,4,32)` 自动下调（`db/db.go`）；副节点显式 `LLM_GATEWAY_DB_MAX_CONNS=10`。双节点 idle 合计约 24 槽，给同机 acc-pg17 上其它产品留窗口。
- Redis：会话/限流/任务队列全共享；副节点不加写入面（traffic-only 跳过数据面专属循环；物化视图刷新**有意**双实例共存，由 advisory lock/distlock 去重，2026-09-01 设计口径）。
