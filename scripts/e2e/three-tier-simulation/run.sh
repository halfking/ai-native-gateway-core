#!/usr/bin/env bash
# 三级钱包（租户→组织→用户）端到端模拟测试编排脚本。
#
# 全部运行在本机隔离环境：
#   - PostgreSQL 测试库（库名必须以 _test 结尾，默认 llmgw_tier3_sim_test）
#   - 本地 Redis 容器 llmgw-sim-redis（127.0.0.1:16400）
#   - 本地 mock 上游（127.0.0.1:18999）
#   - 本地网关二进制（127.0.0.1:18782，当前工作树编译）
# 绝不触碰 211 生产；库名不满足 *_test 时拒绝执行。
#
# 前置：测试库已由 scripts/init-local-db.sh 初始化（本机初始化缺陷与修补见 README.md）。
#
# 用法：
#   SIM_DB_URL='postgres://xutaohuang@127.0.0.1:5432/llmgw_tier3_sim_test?sslmode=disable' \
#     bash scripts/e2e/three-tier-simulation/run.sh
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"

SIM_DB_URL="${SIM_DB_URL:-postgres://xutaohuang@127.0.0.1:5432/llmgw_tier3_sim_test?sslmode=disable}"
SIM_GATEWAY_URL="${SIM_GATEWAY_URL:-http://127.0.0.1:18782}"
SIM_ADMIN_TOKEN="${SIM_ADMIN_TOKEN:-sim3t-admin-token}"
SIM_GATEWAY_BIN="${SIM_GATEWAY_BIN:-/tmp/llm-gateway-sim}"
SIM_REDIS_CONTAINER="${SIM_REDIS_CONTAINER:-llmgw-sim-redis}"
SIM_REDIS_PORT="${SIM_REDIS_PORT:-16400}"
SIM_MOCK_PORT="${SIM_MOCK_PORT:-18999}"
GATEWAY_PID_FILE="/tmp/sim3t-gateway.pid"
GATEWAY_LOG="/tmp/sim3t-gateway.log"
MOCK_LOG="/tmp/sim3t-mock.log"
MOCK_PID_FILE="/tmp/sim3t-mock.pid"

dbname="$(python3 -c 'import sys; u=sys.argv[1]; print(u.rsplit("/",1)[-1].split("?")[0])' "$SIM_DB_URL")"
case "$dbname" in
  *_test) ;;
  *) echo "refusing to run against non-test database: $dbname (must end with _test)" >&2; exit 2 ;;
esac

gw_port="$(python3 -c 'import sys,urllib.parse as u; p=u.urlparse(sys.argv[1]); print(p.port or 80)' "$SIM_GATEWAY_URL")"

GOCACHE="$(cd "$ROOT" && bash scripts/lib/gocache.sh simulation)"
export GOCACHE
echo "== [1/7] 编译网关二进制（当前工作树） =="
if [ ! -x "$SIM_GATEWAY_BIN" ] || [ "${SIM_REBUILD:-0}" = "1" ]; then
  (cd "$ROOT" && go build -mod=vendor -o "$SIM_GATEWAY_BIN" ./cmd/gateway)
fi

echo "== [2/7] 准备本地 Redis 容器 =="
if ! docker ps -a --format '{{.Names}}' | grep -Fx -- "$SIM_REDIS_CONTAINER" >/dev/null; then
  docker run -d --name "$SIM_REDIS_CONTAINER" -p "$SIM_REDIS_PORT:6379" redis:7-alpine >/dev/null
else
  docker start "$SIM_REDIS_CONTAINER" >/dev/null 2>&1 || true
fi
for _ in $(seq 1 30); do
  if docker exec "$SIM_REDIS_CONTAINER" redis-cli ping 2>/dev/null | grep -Fx PONG >/dev/null; then break; fi
  sleep 0.5
done

echo "== [3/7] 准备 mock 上游 =="
if [ "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:${SIM_MOCK_PORT}/" || true)" = "000" ]; then
  nohup python3 "$HERE/mock_upstream.py" --port "$SIM_MOCK_PORT" >"$MOCK_LOG" 2>&1 &
  echo $! > "$MOCK_PID_FILE"
  for _ in $(seq 1 30); do
    if [ "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:${SIM_MOCK_PORT}/" || true)" != "000" ]; then break; fi
    sleep 0.2
  done
fi
if [ "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:${SIM_MOCK_PORT}/" || true)" = "000" ]; then
  echo "mock upstream failed to start on port ${SIM_MOCK_PORT}" >&2
  exit 1
fi

echo "== [4/7] 重置夹具（仅 sim3t- 前缀）并清空 Redis =="
SIM_DB_URL="$SIM_DB_URL" python3 "$HERE/seed_fixtures.py"
docker exec "$SIM_REDIS_CONTAINER" redis-cli FLUSHALL >/dev/null

echo "== [5/7] 重启本地网关并等待 /healthz =="
if [ -f "$GATEWAY_PID_FILE" ]; then
  kill "$(cat "$GATEWAY_PID_FILE")" 2>/dev/null || true
  sleep 0.5
fi
nohup env -i PATH="$PATH" HOME="$HOME" GOCACHE="$GOCACHE" \
  LLM_GATEWAY_DATABASE_URL="$SIM_DB_URL" \
  LLM_GATEWAY_REDIS_ADDR="127.0.0.1:${SIM_REDIS_PORT}" LLM_GATEWAY_REDIS_DB=0 \
  LLM_GATEWAY_LISTEN="127.0.0.1:${gw_port}" \
  LLM_GATEWAY_CORS_ORIGINS='*' \
  LLM_GATEWAY_SECRET_KEY='sim3t-secret-key-2026' \
  LLM_GATEWAY_JWT_SECRET='sim3t-jwt-secret-2026' \
  LLM_GATEWAY_ADMIN_API_KEY="$SIM_ADMIN_TOKEN" \
  LLM_GATEWAY_SEED_ADMIN_PASSWORD='sim3t-admin-pass' \
  LLM_GATEWAY_BG_MODE='data-plane' \
  URSM_V2_MODE='off' \
  LLM_GATEWAY_SESSIONS_V2_ENABLED='true' \
  LLM_GATEWAY_SESSIONS_V2_SHADOW_WRITE='true' \
  LLM_GATEWAY_SYSTEM_MONITOR_ENABLED='false' \
  LLM_GATEWAY_ANOMALY_DETECTOR_ENABLED='false' \
  LLM_GATEWAY_ENV='development' \
  LLM_GATEWAY_SITE_DOMAIN='localhost' \
  LLM_GATEWAY_UPDATE_SOURCE_URL='' \
  LLM_GATEWAY_STATIC_DIR='/tmp/nonexistent-static' \
  "$SIM_GATEWAY_BIN" > "$GATEWAY_LOG" 2>&1 &
echo $! > "$GATEWAY_PID_FILE"

ready=0
for _ in $(seq 1 60); do
  if [ "$(curl -s -o /dev/null -w '%{http_code}' "${SIM_GATEWAY_URL}/healthz" || true)" = "200" ]; then
    ready=1
    break
  fi
  sleep 1
done
if [ "$ready" != "1" ]; then
  echo "gateway failed to become healthy; last log lines:" >&2
  tail -20 "$GATEWAY_LOG" >&2
  exit 1
fi

echo "== [6/7] 执行完整模拟套件（18 条请求 + 全量断言） =="
SIM_DB_URL="$SIM_DB_URL" \
SIM_GATEWAY_URL="$SIM_GATEWAY_URL" \
SIM_ADMIN_TOKEN="$SIM_ADMIN_TOKEN" \
SIM_RESULT_JSON="${SIM_RESULT_JSON:-/tmp/sim3t-result.json}" \
  python3 "$HERE/run_simulation.py"

echo "== [7/7] 统一台账与逐层下钻自动化验证（钱包流水 + 期初/充值/调整/消耗/期末 + 逐请求） =="
SIM_DB_URL="$SIM_DB_URL" \
SIM_GATEWAY_URL="$SIM_GATEWAY_URL" \
LEDGER_RESULT_JSON="${LEDGER_RESULT_JSON:-/tmp/ledger-verify-result.json}" \
  python3 "$HERE/run_ledger_verification.py"
