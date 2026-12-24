#!/usr/bin/env bash
# 权限层级（租户管理员/组织管理员/普通用户）＋ 组织成员/用户组织归属 ＋ 三级额度与用量
# 端到端模拟编排脚本（2026-12-23）。
#
# 全部运行在本机隔离环境：
#   - PostgreSQL 测试库（库名必须以 _test 结尾，默认 llmgw_tier3_sim_test）
#   - 本地 Redis 容器 llmgw-sim-redis（127.0.0.1:16400）
#   - 本地 mock 上游（127.0.0.1:18999，复用 ../three-tier-simulation/mock_upstream.py）
#   - 本地网关二进制（127.0.0.1:18784，当前工作树编译）
# 绝不触碰 211 生产；库名不满足 *_test 时拒绝执行。
#
# 用法：
#   SIM_DB_URL='postgres://xutaohuang@127.0.0.1:5432/llmgw_tier3_sim_test?sslmode=disable' \
#     bash scripts/e2e/org-user-quota-simulation/run.sh
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
TIER3_DIR="$ROOT/scripts/e2e/three-tier-simulation"

SIM_DB_URL="${SIM_DB_URL:-postgres://xutaohuang@127.0.0.1:5432/llmgw_tier3_sim_test?sslmode=disable}"
SIM_GATEWAY_URL="${SIM_GATEWAY_URL:-http://127.0.0.1:18784}"
SIM_ADMIN_TOKEN="${SIM_ADMIN_TOKEN:-sim3t-admin-token}"
SIM_GATEWAY_BIN="${SIM_GATEWAY_BIN:-/tmp/llm-gateway-sim}"
SIM_REDIS_CONTAINER="${SIM_REDIS_CONTAINER:-llmgw-sim-redis}"
SIM_REDIS_PORT="${SIM_REDIS_PORT:-16400}"
SIM_MOCK_PORT="${SIM_MOCK_PORT:-18999}"
GATEWAY_PID_FILE="/tmp/simacc-gateway.pid"
GATEWAY_LOG="/tmp/simacc-gateway.log"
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

echo "== [2/7] 应用迁移 1018（隔离测试库，幂等） =="
psql "$SIM_DB_URL" -v ON_ERROR_STOP=1 -q -X \
  -f "$ROOT/sql/migrations/startup/1018_period_quota_policies.sql" >/dev/null

echo "== [3/7] 准备本地 Redis 容器 与 mock 上游 =="
if ! docker ps -a --format '{{.Names}}' | grep -Fx -- "$SIM_REDIS_CONTAINER" >/dev/null; then
  docker run -d --name "$SIM_REDIS_CONTAINER" -p "$SIM_REDIS_PORT:6379" redis:7-alpine >/dev/null
else
  docker start "$SIM_REDIS_CONTAINER" >/dev/null 2>&1 || true
fi
for _ in $(seq 1 30); do
  if docker exec "$SIM_REDIS_CONTAINER" redis-cli ping 2>/dev/null | grep -Fx PONG >/dev/null; then break; fi
  sleep 0.5
done
if [ "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:${SIM_MOCK_PORT}/" || true)" = "000" ]; then
  nohup python3 "$TIER3_DIR/mock_upstream.py" --port "$SIM_MOCK_PORT" >"$MOCK_LOG" 2>&1 &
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
SIM_DB_URL="$SIM_DB_URL" python3 "$TIER3_DIR/seed_fixtures.py"
docker exec "$SIM_REDIS_CONTAINER" redis-cli -n 2 FLUSHDB >/dev/null

echo "== [5/7] 重启本地网关并等待 /healthz =="
if [ -f "$GATEWAY_PID_FILE" ]; then
  kill "$(cat "$GATEWAY_PID_FILE")" 2>/dev/null || true
  sleep 0.5
fi
nohup env -i PATH="$PATH" HOME="$HOME" GOCACHE="$GOCACHE" \
  LLM_GATEWAY_DATABASE_URL="$SIM_DB_URL" \
  LLM_GATEWAY_REDIS_ADDR="127.0.0.1:${SIM_REDIS_PORT}" LLM_GATEWAY_REDIS_DB=2 \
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

echo "== [6/7] 执行权限层级 / 组织成员 / 用户组织 / 三级额度模拟套件 =="
SIM_DB_URL="$SIM_DB_URL" \
SIM_GATEWAY_URL="$SIM_GATEWAY_URL" \
SIM_ADMIN_TOKEN="$SIM_ADMIN_TOKEN" \
SIM_RESULT_JSON="${SIM_RESULT_JSON:-$HERE/result-org-user-quota-20261223.json}" \
  python3 "$HERE/run_simulation.py"
