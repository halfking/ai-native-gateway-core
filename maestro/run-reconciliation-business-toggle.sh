#!/usr/bin/env bash
# maestro/run-reconciliation-business-toggle.sh —— 对账页「仅业务流量」按钮状态切换测试（两层）。
#
# 用法：
#   BASE_URL=https://llm.itestu.cn ADMIN_USER=admin ADMIN_PASSWORD='...' \
#     bash maestro/run-reconciliation-business-toggle.sh [报告根目录]
#
# ★ 口令只从环境变量读，不进仓内文件。
#
# ★ 2026-12-07（Maestro 全量轮实测改写）：本脚本原先只跑第一层 flow，而且直接调 `maestro test`。
#   实测那个 flow 在 Maestro 2.11 下**从未跑起来过**（`wait` 不是这个版本的命令 ⇒ Invalid Command），
#   它后 3 个「验证点」是驱动侧求不了值的表达式（`window` / `document` 不存在 ⇒ 整轮静默中止）。
#   按钮真正的状态语义（aria-pressed / primary 样式 / URL 参数 / 页面发出的对账请求带不带参）
#   只能靠 CDP 读 ⇒ 现在两层都跑：
#     第一层  maestro/flows/22-reconciliation-business-traffic-toggle.yaml（驱动可见性 ＋ 真实指针点击）
#     第二层  maestro/tools/assert-reconciliation-business-toggle.mjs（CDP：四组互为对照的状态语义）
#   两层由通用 runner maestro/run-local.sh 串起来（它的 CDP 探针登记表 ⇒ 跑完第一层自动接第二层），
#   退出码沿用它的口径：0 = 两层全绿；1 = 有红**或**量具失效（没测到）——
#   哪一种看产物目录里 summary.txt 的 `cdp-probe rc=` 行（1 红 / 2 量具失效）。
#   ⇒ 本脚本只做一件事：把调用方惯用的 ADMIN_USER / ADMIN_PASSWORD 映射成 run-local.sh 认的变量名。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
REPORT_ROOT="${1:-}"

: "${BASE_URL:?需要 BASE_URL，例如 https://llm.itestu.cn}"
: "${ADMIN_USER:?需要 ADMIN_USER}"
: "${ADMIN_PASSWORD:?需要 ADMIN_PASSWORD（只从环境变量读，不进仓内文件）}"

export BASE_URL
export LLM_GATEWAY_ADMIN_USER="${LLM_GATEWAY_ADMIN_USER:-${ADMIN_USER}}"
export LLM_GATEWAY_ADMIN_PASSWORD="${LLM_GATEWAY_ADMIN_PASSWORD:-${ADMIN_PASSWORD}}"
if [ -n "${REPORT_ROOT}" ]; then
  mkdir -p "${REPORT_ROOT}"
  export MAESTRO_REPORT_ROOT="${REPORT_ROOT}"
fi

echo "▶ 测试 flow：22-reconciliation-business-traffic-toggle.yaml（第一层）＋ assert-reconciliation-business-toggle.mjs（第二层）"
exec bash "${ROOT}/maestro/run-local.sh" "${ROOT}/maestro/flows/22-reconciliation-business-traffic-toggle.yaml"
