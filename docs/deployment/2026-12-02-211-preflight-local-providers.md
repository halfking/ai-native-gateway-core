# 部署 211 前只读预检记录 —— 本地 provider 风险下修

**日期**: 2026-12-02 23:2x–23:4x
**性质**: 只读预检（零变更、零部署、零生产写）
**采集人**: MCode 审计会话（目标 tg_sqxes8rzmpmx69undx）
**前置**: 交接文档 handoff-bk6isq7m.md；审计修正已推送（79c0cbfd99）；清单订正 v1.1 已推送（2eaad3d586）

---

## 1. 结论（一句话）

交接文档的风险评估「llamacpp(:8082)/lmstudio(:1234)/mlx(:8086) enabled 但服务未启动，会导致路由失败（用户请求 500）」**经路由暴露面实测不成立**：这 4 个 provider 是**死配置**（无凭据绑定、无模型目录、零历史路由流量），既不产生 500，也不被任何请求触达。部署 211 的真实前置是蓝绿流程的常规门禁，与本机本地服务无关。

---

## 2. 本机（30 机）实测证据链

### 2.1 服务层（check-local-providers.sh 实跑）

| 端口 | providers 表登记 | 实际占用者 | 结论 |
|---|---|---|---|
| 8082 | `llamacpp`（migration 671 默认端口） | whisper-server `whisper-cpp-large`（migration 911 也定 8082） | **catalog 级端口撞车**；`llama-server` 二进制不存在 |
| 8086 | `mlx`（当前 base_url） | modelhub-tts-server.py（`macos-say` TTS 垫片） | mlx 配错端口；真实默认端口 8080（migration 671）；`mlx_lm.server` 在但未运行 |
| 1234 | `lmstudio` | 无监听 | LM Studio 应用未安装 |
| 8000 | `vllm` | 无监听 | vllm 二进制不存在（交接未收录） |
| 11434 | `ollama` | ✅ 8 模型在线 | 正常 |

**根因订正**: 8082/8086 不是「服务未启动」，是两个 catalog 条目撞同一端口。whisper 与 macos-say 是 migration 911 **有意登记**的音频服务（`sql/migrations/startup/911_local_audio_catalog.sql`），不属故障、不杀进程。

### 2.2 路由暴露面（决定性证据，本地库）

| 查询 | 结果 |
|---|---|
| `credential_model_bindings`（4 provider，credential 21/22/23/25） | **0 条绑定**（仅 mlx 有 1 条：tts-macos-say，weight=100，tier=2） |
| `local_runtimes` / `local_models` | **0 行**（本地模型发现从未落库） |
| `credential_model_index`（credential 21/22/23/25） | **0 行** |
| `v_routable_credential_models` 4 provider 可路由数 | **1**（mlx/tts-macos-say） |
| `routing_decision_log` 中 chosen_credential_id ∈ (21,22,23,25) | **0 次命中** |
| `routing_decision_log` 中 model ≈ whisper/llamacpp/lmstudio | **0 条** |

**推论**: 路由器经 `credential_model_bindings` 选候选；绑定面为 0 ⇒ llamacpp/lmstudio/vllm 永远不会被选中 ⇒ enabled=true 也不产生 500。mlx 唯一绑定 tts-macos-say 且零历史调用。

### 2.3 migration 行为确认

`671_local_provider_catalog.sql` 只 UPDATE catalog capabilities 与 providers base_url（占位符渲染），**不写 credential_model_bindings**；`911_local_audio_catalog.sql` INSERT catalog 条目（whisper-cpp/whisper-cpp-large/macos-say），**不写绑定表**。⇒ 部署新版本不会让 211 突然产生对这些 provider 的路由。

---

## 3. 211 生产库（252 的 acc-pg17）只读实测

| 查询 | 结果 |
|---|---|
| `schema_migrations` 含 671/911 | **均已安装** |
| providers 表 4 条本地 provider | 全部 enabled=t；mlx base_url 已是正确的 `127.0.0.1:8080/v1` |
| 4 provider 的 `credential_model_bindings` | **0 条** |
| 4 provider 的 `provider_models` | **0 行** |
| `routing_decision_log`（411,172 行）中 4 provider 凭据命中 | **0 次** |
| 211 凭据行数（4 provider） | 4（active/trusted，同本地） |

**211 当前容器形态**（实测 23:3x）:

| 容器 | 状态 | 端口 | 角色/版本 |
|---|---|---|---|
| `llm-gateway-211-b` | Up ~1h (healthy) | 8783→8781 | active，`2.6.4-7154193d-dirty`/seq 3378，readyz 全连（DB 107µs / Redis 100µs） |
| `llm-gateway-211-a` | Exited (0) ~1h | — | 蓝绿待命槽 |
| `llm-gateway-211-s` | Exited (0) ~14h | — | 副节点待命 |

DB 指向 `acc-pg17:5432/llm_gateway`（252），与 runbook 一致。

---

## 4. 风险口径修正（供 owner 授权决策）

| 交接文档原口径 | 实测修正 |
|---|---|
| 3 个服务未启动会导致用户请求 500 | **不成立**：绑定面 0、路由命中 0，属于死配置，不触达 |
| mlx 配置疑似不一致需确认端口 | 已实锤：撞 macos-say TTS 端口 8086；211 侧已是正确 8080 |
| PG 采样器 23:37 到期需重启 | **不成立**：v2 是常驻 30s 循环（PID 13768），无到期机制 |
| 部署前未验证 enabled provider 服务已启动，可能引入生产故障 | 已验证：211 库 4 provider 绑定 0/模型行 0/命中 0；migration 671/911 不写绑定 |

**剩余真实风险**（蓝绿流程常规门禁，runbook 已覆盖）:
1. 迁移向前兼容（binary rollback ≠ schema rollback）——部署前按 BLUE-GREEN-2S 门禁走；
2. 候选槽 `/readyz` + DB/API 门禁通过后才原子替换 nginx fragment；
3. 双活常态下需先 `--stop-secondary`（当前 -s 已停，形态简单）。

---

## 5. 待 owner 明示的两项 gated 动作

1. **禁用清理**（可选、卫生性质）: `UPDATE providers SET enabled=false WHERE code IN ('llamacpp','lmstudio','mlx','vllm');` —— 本地与 211 各一行；不做也不影响部署安全。
2. **部署 211**: `scripts/deploy-211.sh` 蓝绿（当前单活 b 槽形态，a 槽即候选槽）。154 需合规 gate artifact（否则 manual_required/NO-GO）；**245 禁止自动化执行**（BLUE-GREEN-2S.md 明文）。

问卷于 23:27 超时自动选中（方案B禁用 + 暂缓部署），非用户明示，两项均未执行。

---

## 6. 本轮已交付

- `docs/runbooks/local-providers-startup-checklist.md` v1.1（端口撞车根因订正），提交 `2eaad3d586` 已推 origin/main（`git ls-remote` 对拍一致）
- 合并上游两笔：`1c787817a6`（migration 1011 改号）、`b17d7f4110`（Maestro 测试记录）
- 本文件（预检记录）
- docs 快照门族现有 1 条红：`docs/handoff/HANDOFF-claude-sonnet-5-5-fix-audit.md`（并发车道未跟踪在途文件，23:17 交接快照已存在，未代处置）

## 7. 诚实边界

- 本机 `local_runtimes`/`local_models` 为 0 行：本地模型发现链路从未在本机落库，「四段目标」验收时看到的 ollama 8 模型来自 discovery 探活而非 `local_models` 表——该差异未深挖，登记待查。
- `v_routable_credential_models` 只读了 LIMIT 1 样本行验证列语义，全表语义未逐列核对。
- 211 侧凭据只核了计数与状态（4 条 active/trusted），未逐条解密验证占位密钥。
