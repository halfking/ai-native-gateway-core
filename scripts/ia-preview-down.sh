#!/usr/bin/env bash
set -euo pipefail
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"
DATA_ROOT="${IA_PREVIEW_DATA_ROOT:-$HOME/Downloads/kaixuan/llm-gateway-ia-preview}"
docker compose -f docker-compose.ia-preview.yml --env-file .env.ia-preview down || true
if [ -f "$DATA_ROOT/ssh-pg-tunnel.pid" ]; then
  pid=$(cat "$DATA_ROOT/ssh-pg-tunnel.pid" || true)
  if [ -n "${pid:-}" ] && ps -p "$pid" >/dev/null 2>&1; then
    kill "$pid" || true
    echo "已关闭 Postgres SSH 隧道 pid=$pid"
  fi
  rm -f "$DATA_ROOT/ssh-pg-tunnel.pid"
fi
# 若 pid 文件缺失，只关掉本机 25432 上由 ssh 开的转发
if lsof -nP -iTCP:25432 -sTCP:LISTEN >/dev/null 2>&1; then
  pids=$(lsof -nP -iTCP:25432 -sTCP:LISTEN -t || true)
  if [ -n "$pids" ]; then
    # shellcheck disable=SC2086
    kill $pids || true
    echo "已关闭监听 25432 的进程: $pids"
  fi
fi
echo "本地预览已停止"
