#!/usr/bin/env bash
# ---------------------------------------------------------------------------
# File:          scripts/ops/nginx-exposure-audit.sh
# Purpose:       审计 nginx 的「请求体必落盘 ⇒ 缺 proxy_request_buffering off
#                ⇒ 磁盘/inode 一坏就吐 500 HTML」这一暴露面（★ 只读 ★）。
# Status:        active
# Idempotent:    YES（★ 只读：★ 不写任何文件、★ 不 reload nginx ★）
# Changelog:
#   2026-12-09  v1.0  初始版本（L422／第 293 轮收口）
#                 - 判定器：scripts/tools/nginx_exposure_audit.py
#                 - 本地口径与远端口径同款（★ 远端把判定器从 stdin 喂进去 ★）
# ---------------------------------------------------------------------------
# 用法：
#   # 审计本机 nginx 配置树（★ 跟随 nginx.conf 的 include ★）
#   bash scripts/ops/nginx-exposure-audit.sh --conf /etc/nginx/nginx.conf
#
#   # 审计一台远端机器（★ 判定器走 stdin、★ 远端**不落盘** ★）
#   bash scripts/ops/nginx-exposure-audit.sh --host 245 --conf /etc/nginx/nginx.conf
#
#   # 只审某个目录里的 vhost（★ 逐个 conf ★）
#   bash scripts/ops/nginx-exposure-audit.sh --host 245 --conf-dir /etc/nginx/conf.d
#
# 退出码：0 = 无暴露面；1 = 有暴露面；2 = 用法/IO 错误。
#
# ★★ 为什么远端要走 stdin（★ 2026-12-09 245 实测 ★）★★
#
# ★ 245 的 ext4 **inode 分配已失效**（★ `df -i /` = 0 free ★）⇒ ★ 远端**落不下任何新文件** ★
# ★ ⇒ ★ 所以判定器**不能** scp 过去、★ 只能 `python3 -` 从 stdin 读 ★（★ 解释器从 stdin 读脚本、★ 不建临时文件 ★）
#
# ★★ 判定公式（★ 与 scripts/tools/nginx_exposure_audit.py 同款 ★）★★
#
#   暴露 ⇔ 有 proxy_pass ∧ 有效 client_max_body_size > 1 MiB
#          ∧ 有效 proxy_request_buffering ≠ off
#
# ★ ★ 「★ 允许收大请求 ★」＋「★ 还要把请求体落盘 ★」＝ 活的 500 HTML 面 ★ ★
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TOOL="${REPO_ROOT}/scripts/tools/nginx_exposure_audit.py"

HOST=""
CONF=""
CONF_DIR=""
JSON=0
THRESHOLD=""
EXCLUDE=()
INCLUDE_GLOB=()

usage() {
    sed -n '2,40p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
    exit 2
}

while [[ $# -gt 0 ]]; do
    case "$1" in
        --host) HOST="$2"; shift 2 ;;
        --conf) CONF="$2"; shift 2 ;;
        --conf-dir) CONF_DIR="$2"; shift 2 ;;
        --buffer-threshold) THRESHOLD="$2"; shift 2 ;;
        --exclude) EXCLUDE+=("$2"); shift 2 ;;
        --include-glob) INCLUDE_GLOB+=("$2"); shift 2 ;;
        --json) JSON=1; shift ;;
        -h|--help) usage ;;
        *) echo "nginx-exposure-audit: 未知参数 $1" >&2; usage ;;
    esac
done

[[ -f "$TOOL" ]] || { echo "nginx-exposure-audit: 找不到判定器 $TOOL" >&2; exit 2; }
if [[ -z "$CONF" && -z "$CONF_DIR" ]]; then
    echo "nginx-exposure-audit: 必须给 --conf 或 --conf-dir" >&2
    usage
fi

# ★ 组装判定器参数（★ 本地与远端同款 ★）
args=()
[[ -n "$CONF" ]] && args+=(--main "$CONF")
[[ -n "$CONF_DIR" ]] && args+=(--conf "$CONF_DIR")
[[ -n "$THRESHOLD" ]] && args+=(--buffer-threshold "$THRESHOLD")
for e in "${EXCLUDE[@]:-}"; do [[ -n "$e" ]] && args+=(--exclude "$e"); done
for g in "${INCLUDE_GLOB[@]:-}"; do [[ -n "$g" ]] && args+=(--include-glob "$g"); done
[[ "$JSON" == "1" ]] && args+=(--json)

# ★ 远端：★ 判定器从 stdin 进（★ 远端零落盘 ★）
if [[ -n "$HOST" ]]; then
    # ★ 参数逐个 shell 引用（★ 否则带空格的路径会被拆开 ★）
    remote_cmd="python3 -"
    for a in "${args[@]}"; do
        remote_cmd+=" $(printf '%q' "$a")"
    done
    # ★ 注意：★ 退出码由远端 python 决定（★ 1 = 有暴露面 ★）★
    ssh "$HOST" "$remote_cmd" < "$TOOL"
    exit $?
fi

# ★ 本地 ★
python3 "$TOOL" "${args[@]}"
exit $?
