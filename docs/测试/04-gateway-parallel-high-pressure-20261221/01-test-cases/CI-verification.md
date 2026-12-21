# CI 式交付最终验证模式

目标：每次大版本更新后，用同一套命令完成「预检 → 环境层（需审批）→ 校准/压测 → 报告」，
把结果作为交付的最终验证证据。当前 L0 已 PASS；任何环境层动作仍需要 owner 审批。

## 模式

| 模式 | 命令 | 是否触达远端 | 用途 |
|---|---|---|---|
| preflight | `bash scripts/gateway-parallel-verify.sh preflight --write-evidence` | 否 | 校验 L0 gate、模型/身份/隔离 compose、无占位符；产出 `05-reports/preflight.json` |
| plan | `bash scripts/gateway-parallel-verify.sh plan --mode smoke` | 否 | 输出阶段计划 JSON（不执行） |
| 单测 | `python3 -m unittest .../runner/test_campaign.py` | 否 | 17 条离线单测 |
| smoke / verify | `bash scripts/gateway-parallel-verify.sh verify` | 需审批 | `preflight` + 120s 压缩校准（healthy → 500 故障 → 恢复）→ `report` |
| full | `... campaign_ctl.py run --mode full`（前置 env-up/seed） | 需审批 | 方案 L1–L7 默认时长 |
| report | `bash scripts/gateway-parallel-verify.sh report` | 否 | 汇总 `run-summary.json` 生成 `05-reports/campaign-summary.md` |

## 审批闸门

- 环境层统一要求 `GWLOAD_ENV_APPROVED=1` 与 `GWLOAD_ENV_FILE`（受保护文件，权限 0600）。
- 未设置审批时：
  - `campaign.sh verify` 在 preflight 通过后输出 `PENDING_ENV_APPROVAL` 并以退出码 **10** 结束，
    **不会**启动 mock、compose、POSTGRES 或发出任何模型请求。
  - `env-up / seed / run / env-down` 直接以 10 退出。
  - `mock_pool.py up|profile|reset` 以 3 退出。
- 审批通过后 `ci` 流程在 `finally` 中执行 `env-down`（停容器、停 mock、删除 `.32` 上的 key 文件）。

## 建议的大版本发布链路

1. 合并/构建完成，在控制机执行 `preflight` + `plan`（永远可跑，无副作用）。
2. 取得环境层审批后，配置受保护 env 文件，执行 `verify`（smoke，约 2–4 分钟）。
3. 发布候选需要容量/账务结论时，执行 `env-up → seed → run --mode full → report → env-down`；
   L7 对账与 J4 容量结论需另行签署。
4. 把 `05-reports/preflight.json`、`run-summary.json`、`campaign-summary.md` 与各 round 的
   `summary.json` 作为交付证据归档。

## 本地已验证 / 未验证

已执行：
- `python3 -m py_compile .../runner/*.py`
- 17 条 `unittest` 全绿（guard、会话计划、payload/header、错误分类、汇总/退出码、种子计划、
  离线 CLI 与审批闸门）
- `campaign_ctl.py preflight --write-evidence`：`PASS`（7 项检查全部通过，无任何远端操作）
- `campaign_ctl.py plan --mode smoke`：3 步 / 120s
- `seed_campaign.py plan`：3 租户 / 6 组织 / 30 用户 / 60 key / 72 模型 offer

未执行（需环境层审批）：
- 启动 mock 池、211 独立 compose 栈、SQL 种子、admin API 种子、真实 smoke/full 压测
