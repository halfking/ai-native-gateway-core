# 211 生产基线（L204 两处修正已在役后的状态）

- **取数时刻**：2026-12-01 01:30–01:35（Asia/Shanghai）；数据面最新时间戳 `2026-12-01 01:33:55+08`
- **取数方式**：`ssh 211` → `docker exec acc-pg17 psql -U acc_super -d llm_gateway`（只读）；运行中实例版本取 `GET /api/system/version` 与 `/healthz`
- **范围**：本文件只记录**实测读数**；「事实」与「归因」分开写，未独立验证的因果一律标注为待验

---

## 0. 一条必须先说的事实：L204 两处修正**已在生产在役**

| 项 | 读数 |
|---|---|
| 在役 `git_sha` | `aa982fca4b`（`/api/system/version`：`build_seq=3358`、`build_date=20261130`、`version=2.6.4-aa982fca-20261130-211`、`git_tag=v2.6.4`） |
| 在役提交是否含本轮提交 | **是** —— `git merge-base --is-ancestor 968d28beb3 aa982fca` 通过 ⇒ 本轮提交 `968d28beb3` 在在役提交的祖先链内 |
| 在役的作用域 SQL | `bg/probe_model_scope.go` 已是 `SELECT DISTINCT COALESCE(rl.raw_model_name,''), COALESCE(rl.outbound_model,''), COALESCE(rl.canonical_model,'')` |
| 在役的计费缺口谓词 | `domains/errorplaybook/data_quality_source.go` 已是 `AND s.credits_charged IS NOT NULL`（旧写法的 `COALESCE(s.credits_charged, 0) = 0` 只剩注释里的对照） |
| 槽位启动时刻（北京时间） | a：`22:11:59`（容器 created `19:50:49`）／b：`22:08:29`／s：`22:09:51` ⇒ **本轮修正上线时刻 ≈ 2026-11-30 22:08–22:12** |

⇒ 这修正了上一轮台账里「本轮未部署 ⇒ 线上仍是旧行为」的判断：**并行车道已把本轮提交带上 211**，故本文档是**修正后基线**，不是「部署前基线」。
⇒ 旁证：三个槽位近 24h 日志中 `cannot scan NULL into` 计数**均为 0**（容器仅 3 小时历史 ⇒ 只能证明**上线后**无该告警，不能反推上线前的频次）。

---

## 1. build_seq 与在役版本

| 项 | 读数 |
|---|---|
| `build_seq` | **3358** |
| `build_date` | `20261130` |
| `git_sha` | `aa982fca4b` |
| 版本串 | `2.6.4-aa982fca-20261130-211` |
| `/healthz` | `{"status":"ok","ready":true}` |
| 容器 | `llm-gateway-211-a`（8781）、`-b`（8783）、`-s`（8784），三者 `Up 3 hours (healthy)` |

## 2. 探测出网量

口径：`request_metrics.traffic_class`（`probe` = 探针族、`business` = 业务族、`self_check` = 自检族）。

| 窗口 | probe | business | self_check | 合计 |
|---|---|---|---|---|
| 近 24h | **2,120**（19.0%） | 9,059 | 0 | 11,179 |
| 近 7d | **104,890**（30.2%） | 239,326 | 3,466 | 347,682 |

按小时（近 24h，北京时间）：probe 量在 `13:00` 之后从 **9–21/小时** 升到 **81–465/小时**（`16:00=186`、`20:00=264`、`12-01 00:00=465`、`12-01 01:00=10`）。

> **事实**：`13:00`–`21:00`（**上线前**）已是 102–264/小时量级；上线后（`22:00` 起的 122/111/465/10）与上线前**同量级**，**未见阶跃上升**。
> **不做的归因**：不能据此说「修正对出网量无影响」—— 上线前的同量级上升另有来源（并行车道的其他活动/其他部署），两者**未做对照实验**。

探测打向的目标（近 24h，按 provider）：`95302` 816 次为主；`traffic_class='probe'` 命中 `provider_id=95302` 816、`probe` 合计 2,120（其余 provider 零散）。

## 3. 上游调用量

| 口径 | 近 24h | 近 7d |
|---|---|---|
| `request_metrics` 总行数（= 出网请求口径） | **11,179** | **347,682** |
| `routing_decision_log` ∪ `_hot` 出站决策行数 | **12,369** | 181,901 |
| 其中 `success=false` | 1,292 | 53,402 |
| 出站协议泄漏 `egress_protocol='adaptive'` | **0** | — |

> **口径差说明（事实）**：`routing_decision_log_hot` 只覆盖 `11-30 17:12 → 12-01 01:33`（8.4 小时滚动窗口，4,238 行），父表覆盖 `11-16 20:22 → 11-30 17:12`（373,323 行）；`request_metrics` 覆盖 `11-10 13:38` 起（累计 1,013,848 行）。⇒ 两张表的「7d」不可直接互换，24h 差异属窗口口径而非量纲差。

## 4. billing_credit_gap 计数

计数 SQL 与产品侧一致（`session_turns_hot ∪ session_turns`，24h 窗）：

| 语义 | 近 24h | 近 7d |
|---|---|---|
| **修正后语义**（`credits_charged IS NOT NULL AND = 0`） | **0** | **0** |
| 旧语义（`COALESCE(credits_charged,0) = 0`，即恒真来源） | **8,596** | 112,668 |
| `credits_charged > 0` 的行数 | — | **3** |

> **注**：旧语义 24h 读数本轮实测 **8,596**（上一轮台账记的是 12,494）⇒ 24h 窗口随时刻滑动，**两个数不矛盾**，引用时须带取数时刻。

告警事件面（`error_playbook_executions`，`error_type LIKE 'data_maintenance%'`）：

| error_type | 近 24h | 近 7d | 最后命中 |
|---|---|---|---|
| `data_maintenance:billing_credit_gap` | 12 | 119 | **11-30 18:53:33** |
| `data_maintenance:session_summary_dim_missing` | 9 | 107 | 11-30 16:06:21 |
| `data_maintenance:model_attribution_missing` | 0 | 58 | 11-29 21:47:54 |

> **事实与边界**：最后一次命中 `11-30 18:53`，**早于上线时刻（22:08）** ⇒ 上线后 6.7 小时（至 01:33）**零命中**。
> **不能下的结论**：不能断言「停报由本次部署造成」—— 修前最后一命中已在部署前 3.2 小时。
> **为什么事件条数（12/24h）远小于轮次**：告警事件侧存在去重/抑制 ⇒ **「恒真」的口径是「检查项计数恒超门槛」，不是「事件条数每轮都涨」**；判定恒真是否消失**以计数口径为准**（旧 8,596 ⇒ 新 0）。

## 5. 两处修正的生效量化（旁证）

### 5.1 探测面宽度：修前 68 → 修后 200 个模型三元组

口径：会话族（hot ∪ parent）、7 天窗、`partition_date` 下界、排除探针族（`origin_stage='business'` ∧ `task_type<>'probe_triggered'`）。

| 指标 | 读数 |
|---|---|
| 作用域内行数 | 157,465 |
| 其中含任一 NULL 的行 | **81,834（52.0%）** |
| **修后**口径 distinct 三元组（`COALESCE` 后） | **200** |
| **修前**口径 distinct 三元组（模拟丢行：三列均 NOT NULL） | **68** |
| ⇒ 探测面实际放大 | **68 → 200（≈2.94 倍，+132 个三元组）** |

修前被整行丢弃的模型（`canonical_model IS NULL` 且 `raw_model_name` 非空）**distinct 114 个**，样例：`<unknown>`、`MiniMax-M3`、`MiniMax-M3.1-Flash`、`claude-haiku-5-5`、`claude-opus-4-7`、`claude-opus-4-8`、`abab5.5-chat`、`agnes-2.5-pro`、`alibaba-qwen3.8-omni-flash`。
⇒ **这些是真实在用的业务模型名** ⇒ 修正前它们确实不进自动探测作用域。

### 5.2 恒真告警消失

新语义下 24h 与 7d 计数**均为 0** ⇒ 该检查项在积分面启用前恒不报；这正是「恒真告警把真漏计盖住」被解除后的状态。

---

## 6. 一次性取证件的卫生

- 本轮基线采集**只读**：未做任何生产写、未改 schema、未重启容器。
- 本轮无 scratch 库（基线采集不建 fixture）。
