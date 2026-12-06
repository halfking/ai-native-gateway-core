#!/usr/bin/env bash
# =====================================================================
# run-mock-only.sh — mock-only stress stack lifecycle (runs ON the host)
# =====================================================================
# Works on the local Docker host and on 211 unchanged: base images are
# probed from what actually exists locally (211 has no docker.io egress,
# so registry-pinned images are used when present).
#
# Usage:
#   bash tests/mock-system-test/run-mock-only.sh up          # build + start + gates
#   bash tests/mock-system-test/run-mock-only.sh gate        # post-boot assertions only
#   bash tests/mock-system-test/run-mock-only.sh load [--quick] [--scenarios S01,...]
#   bash tests/mock-system-test/run-mock-only.sh smoke       # one E2E request
#   bash tests/mock-system-test/run-mock-only.sh down        # stop (keep volumes)
#   bash tests/mock-system-test/run-mock-only.sh destroy     # stop + delete volumes
#   bash tests/mock-system-test/run-mock-only.sh status
#
# Post-boot gates (all must pass before `load` runs):
#   G1 gateway /healthz 200
#   G2 DB: every provider with code NOT LIKE 'mock-vendor-%' is disabled
#   G3 DB: exactly 4 mock vendors, 12 bindings, all routable
#   G4 static-key E2E: /v1/chat/completions returns a mock vendor reply
#   G5 admin login returns a token (the admin-dependent levers are usable)
#   G6 daily-reconciliation terminal-report contract (L354 round)
# =====================================================================
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
COMPOSE_FILE="$SCRIPT_DIR/docker-compose.mock-only.yml"
PROJECT="lgw-mock-only"
GATEWAY_HOST_PORT="${MOCK_GATEWAY_PORT:-18781}"
GATEWAY_URL="http://127.0.0.1:${GATEWAY_HOST_PORT}"
STATIC_KEY="mock-only-gateway-key"

# ★ L354 轮：★ 基础镜像守卫（★ 起栈前拦「传错镜像」★）。
#   ★ MOCK_GO_IMAGE / MOCK_RUNTIME_IMAGE / MOCK_PG_IMAGE 名字像「产物镜像」、
#   ★ 实则是「**构建基础镜像**」★ ⇒ ★ 本轮实测：★ 把产物镜像当基础镜像传进去 ⇒
#   ★ mock-upstream 构建报 exit 127（★ ＝ 容器里没有 go ★）★ 而报错完全看不出是传错了镜像 ★
# shellcheck source=/dev/null
source "$SCRIPT_DIR/base-image-guard.sh"

if docker compose version >/dev/null 2>&1; then
  COMPOSE=(docker compose -p "$PROJECT" -f "$COMPOSE_FILE")
else
  COMPOSE=(docker-compose -p "$PROJECT" -f "$COMPOSE_FILE")
fi

c_red=$'\033[0;31m'; c_grn=$'\033[0;32m'; c_yel=$'\033[0;33m'; c_off=$'\033[0m'
say() { printf '%s[stack]%s %s\n' "$c_yel" "$c_off" "$*"; }
ok()  { printf '%s[ok]%s %s\n' "$c_grn" "$c_off" "$*"; }
die() { printf '%s[fatal]%s %s\n' "$c_red" "$c_off" "$*" >&2; exit 1; }

# ── per-host image probing (the 211-safe part) ──────────────────────
image_exists() { docker image inspect "$1" >/dev/null 2>&1; }

pick_env() {
  # A .env file next to the compose file wins: compose feeds it to ${VAR}
  # interpolation itself, so probing must not export overriding shell vars.
  if [[ -f "$SCRIPT_DIR/.env" ]]; then
    say "using $SCRIPT_DIR/.env (host-pinned images)"
    grep -v '^#' "$SCRIPT_DIR/.env" | grep -q '^MOCK_GATEWAY_PORT=' || export MOCK_GATEWAY_PORT="$GATEWAY_HOST_PORT"
    return 0
  fi
  # Only export what is not already set — caller overrides win.
  if [[ -z "${MOCK_PG_IMAGE:-}" ]]; then
    # Order matters: a citus-capable base MUST win over plain pgvector.
    # The kx-citus base images bake `shared_preload_libraries = 'citus'`
    # into postgresql.conf (line 850). Once a data volume has been
    # initialized by such a base, that line is persisted in the volume —
    # and a later boot on a base WITHOUT citus.so dies at startup with
    #   FATAL: could not access file "citus": No such file or directory
    # before the entrypoint ever reaches the init scripts. So probe the
    # citus images (they also ship vector.so) first and keep plain
    # pgvector as the last resort.
    for cand in kx-citus-pg17-vector:arm64 kx-citus-pg17-vector:amd64 \
                kx-citus-pg17:offline-arm64 kx-citus-pg17:offline-amd64 \
                kx-citus-pg17:13.3.0-vector-arm64 kx-citus-pg17:13.3.0-vector-amd64 \
                kx-citus-pg17:amd64 \
                registry.kxpms.cn/kx-citus-pg17:13.3.0-vector-amd64 \
                pgvector/pgvector:pg17; do
      if image_exists "$cand"; then export MOCK_PG_IMAGE="$cand"; break; fi
    done
  fi
  if [[ -z "${MOCK_REDIS_IMAGE:-}" ]]; then
    for cand in redis:7-alpine kx-redis:7.4.9-amd64 redis:7.4.11-alpine; do
      if image_exists "$cand"; then export MOCK_REDIS_IMAGE="$cand"; break; fi
    done
  fi
  if [[ -z "${MOCK_CLIENTS_IMAGE:-}" ]]; then
    for cand in python:3.12-alpine python:3.14-slim python:3.11-slim; do
      if image_exists "$cand"; then export MOCK_CLIENTS_IMAGE="$cand"; break; fi
    done
  fi
  if [[ -z "${MOCK_GO_IMAGE:-}" ]]; then
    for cand in kx-base/golang:1.27.4-alpine-arm64 kx-base/golang:1.27.4-alpine-amd64 \
                registry-211.itestu.cn/lang-base/kx-base-golang:1.27.4-alpine-amd64 \
                golang:1.27.4-alpine; do
      if image_exists "$cand"; then export MOCK_GO_IMAGE="$cand"; break; fi
    done
  fi
  if [[ -z "${MOCK_RUNTIME_IMAGE:-}" ]]; then
    for cand in registry-211.itestu.cn/lang-base/alpine:3.22-amd64 alpine:3.22 alpine:3.20 alpine:latest; do
      if image_exists "$cand"; then export MOCK_RUNTIME_IMAGE="$cand"; break; fi
    done
  fi
  for v in MOCK_PG_IMAGE MOCK_REDIS_IMAGE MOCK_CLIENTS_IMAGE MOCK_GO_IMAGE MOCK_RUNTIME_IMAGE; do
    [[ -n "${!v:-}" ]] || die "$v could not be resolved: no candidate base image present locally. Export it explicitly."
    say "$v=${!v}"
  done
  [[ -n "${MOCK_GATEWAY_PORT:-}" ]] || export MOCK_GATEWAY_PORT="$GATEWAY_HOST_PORT"
}

# ★ L354 轮：★ 基础镜像的**有效取值**（★ shell 优先、★ 其次 .env、★ 最后 compose 默认 ★）。
#   ★ 为什么要这一层：★ `.env` 分支里 pick_env **不导出**任何变量（★ 那是 compose 自己读的 ★）
#   ⇒ ★ 守卫若只看 shell 变量、★ 在 .env 分支就会拿到空串 ⇒ ★ 守卫形同虚设 ★
mock_base_image_value() {
  local var="$1" v="${!1:-}"
  if [[ -z "$v" && -f "$SCRIPT_DIR/.env" ]]; then
    v=$(sed -n "s/^${var}=//p" "$SCRIPT_DIR/.env" | tail -1)
    v="${v%\"}"; v="${v#\"}"
    v="${v%\'}"; v="${v#\'}"
  fi
  printf '%s' "$v"
}

# ★ L354 轮：★ 起栈前把三个**构建基础镜像**逐个验一遍 ★
assert_base_images() {
  local go_img rt_img pg_img
  go_img="$(mock_base_image_value MOCK_GO_IMAGE)"
  rt_img="$(mock_base_image_value MOCK_RUNTIME_IMAGE)"
  pg_img="$(mock_base_image_value MOCK_PG_IMAGE)"
  [[ -n "$go_img" ]] || go_img="golang:1.27.4-alpine"
  [[ -n "$rt_img" ]] || rt_img="alpine:3.22"
  [[ -n "$pg_img" ]] || pg_img="pgvector/pgvector:pg17"
  # ★ 构建阶段必须有 go；★ 运行时/PG 基础镜像至少有 sh（★ 跑 shell 形态的探针 ★）
  assert_base_image_has_cmd MOCK_GO_IMAGE     "$go_img" go golang:1.27.4-alpine || return 1
  assert_base_image_has_cmd MOCK_RUNTIME_IMAGE "$rt_img" sh alpine:3.22          || return 1
  assert_base_image_has_cmd MOCK_PG_IMAGE      "$pg_img" sh pgvector/pgvector:pg17 || return 1
  return 0
}

stack_up() {
  pick_env
  # ★ L354 轮：★ 基础镜像守卫必须在**起栈之前** ★
  #   ★ 刻意**不**放在 pick_env 里：★ pick_env 在 `.env` 存在时会提前 return 0
  #   （★ 那是宿主机钉镜像的分支 ★）⇒ ★ 守卫写在 pick_env 里会被那条分支绕过去 ★
  assert_base_images || die "基础镜像守卫没过（★ 看上面那条 fatal 的替代值 ★）"
  say "building + starting mock-only stack (project=$PROJECT)..."
  # Tolerate compose's dependency-failure exit: the PG init and gateway
  # ensure chain both converge across restarts, so up failing on first
  # pass must not abort before wait_gateway's self-heal can run.
  "${COMPOSE[@]}" up -d --build || say "compose up returned nonzero — continuing to self-heal loop"
  wait_gateway
}

wait_gateway() {
  say "waiting for gateway (max 300s)..."
  local i
  for i in $(seq 1 60); do
    # Self-heal: the gateway fail-closes at boot when it races the PG
    # init→final-server switch; a restart re-runs its resumable ensure
    # chain now that PG is stable.
    local state
    state=$(docker inspect -f '{{.State.Status}}' lgw-mock-only-gateway 2>/dev/null || echo unknown)
    if [[ "$state" == "exited" ]]; then
      say "gateway exited — restarting (ensure chain is resumable)"
      docker start lgw-mock-only-gateway >/dev/null 2>&1 || true
    fi
    if curl -sf --max-time 3 "$GATEWAY_URL/healthz" >/dev/null 2>&1; then
      ok "gateway healthy (after ~$((i * 5))s)"
      return 0
    fi
    sleep 5
  done
  echo "---- gateway logs (tail) ----"
  docker logs --tail 60 lgw-mock-only-gateway 2>&1 || true
  die "gateway not healthy after 300s"
}

pg_sql() {
  docker exec lgw-mock-only-pg psql -U mocktest -d llm_gateway_mock -tAc "$1"
}

# ★ 2026-12-05（实测取证）：补「租户默认组织」——fresh 卷上 seed admin 必然失败的根因。
#   · 迁移 1004A_default_org_support.sql 只给**当时已存在**的租户建默认组织；
#     而 default 租户是网关**运行时**才建的（init 脚本跑迁移时 tenants 表还是空的）
#     ⇒ default 租户永远没有默认组织；
#   · 触发器 ensure_user_has_org（sql/migrations/startup/1004B_enforce_org_not_null.sql）
#     在用户没有 org_id 且租户无默认组织时抛
#     「Cannot create user: tenant default has no default organization」；
#   · ⇒ admin.EnsureSeedAdmin 的插入失败 ⇒ **users 表永远是空的** ⇒ admin 登录
#     永远 401 ⇒ 压测里所有 admin 依赖的杠杆（reset-availability / recover /
#     reset providers）全部拿不到 ⇒ S05/S07 这类场景的红是「量具没有杠杆」，
#     不是产品行为问题（实测 S05 在干净栈态下即转绿）。
#   · 生产安装器（installer/internal/dbinit）会提供这一步；mock 栈绕过安装器
#     ⇒ 这里补上与 1004A 同形的一条 insert（幂等）。
ensure_default_org() {
  docker exec -i lgw-mock-only-pg psql -U mocktest -d llm_gateway_mock -v ON_ERROR_STOP=1 <<'EOSQL'
INSERT INTO organizations (tenant_id, code, name, description, is_default, enabled, created_at, updated_at)
SELECT t.code, 'default', t.code || '_default_org',
       'Default organization for mock-only tenant ' || t.code,
       true, true, now(), now()
FROM tenants t
WHERE NOT EXISTS (SELECT 1 FROM organizations o WHERE o.tenant_id = t.code AND o.is_default = true)
ON CONFLICT (tenant_id, code) DO NOTHING;
EOSQL
}

# seed admin 只在**users 表为空时**跑（admin/users.go 的 EnsureSeedAdmin）
# ⇒ 首次插入失败后不会自动重试 ⇒ 需要一次重启让 EnsureSeedAdmin 再跑一遍。
ensure_seed_admin() {
  local n
  n=$(pg_sql "SELECT count(*) FROM users WHERE username='admin';")
  if [[ "$n" == "0" ]]; then
    say "no admin user yet — restarting gateway so EnsureSeedAdmin can run"
    "${COMPOSE[@]}" restart gateway >/dev/null 2>&1 || docker restart lgw-mock-only-gateway >/dev/null 2>&1 || true
    wait_gateway
    n=$(pg_sql "SELECT count(*) FROM users WHERE username='admin';")
    [[ "$n" != "0" ]] && ok "seed admin created after default-org fix (users.admin=1)" \
                       || say "WARN seed admin still absent (users.admin=0) —— admin 依赖的场景将无法取到杠杆"
  fi
}

# normalize_after_boot: the gateway re-seeds catalog-provided LOCAL
# providers (whisper-cpp / macos-say …) with placeholder URLs on every
# boot — they are not part of the mock topology and must be disabled.
# Also re-asserts the mock canonical linkage. Idempotent; safe to run
# before every gate/load.
normalize_after_boot() {
  # -i is mandatory: without it the heredoc never reaches psql and the
  # whole normalization silently no-ops (verified live on 211).
  docker exec -i lgw-mock-only-pg psql -U mocktest -d llm_gateway_mock -v ON_ERROR_STOP=1 <<'EOSQL'
UPDATE providers SET enabled = false, manual_disabled = true, updated_at = now()
WHERE code NOT LIKE 'mock-vendor-%'
  AND (enabled = true OR COALESCE(manual_disabled, false) = false);
UPDATE credentials SET status = 'disabled', manual_disabled = true, updated_at = now()
WHERE provider_id NOT IN (SELECT id FROM providers WHERE code LIKE 'mock-vendor-%')
  AND (status <> 'disabled' OR COALESCE(manual_disabled, false) = false);
INSERT INTO models_canonical (canonical_name, display_name, family, modality, context_window, status, source)
SELECT m.name, m.disp, 'mock', 'text', 131072, 'active', 'db'
FROM (VALUES ('mock-model-fast','Mock Fast'),('mock-model-long','Mock Long'),('mock-model-stream','Mock Stream')) AS m(name, disp)
WHERE NOT EXISTS (SELECT 1 FROM models_canonical mc WHERE mc.canonical_name = m.name);
UPDATE provider_models pm SET canonical_id = mc.id
FROM models_canonical mc
WHERE pm.provider_id BETWEEN 95001 AND 95004
  AND pm.raw_model_name = mc.canonical_name
  AND pm.canonical_id IS DISTINCT FROM mc.id;
-- ★ mock 栈的 seed 管理员口令是**一次性**的 ⇒ 不该被「首次登录必须改密」门卡住。
--   admin.EnsureSeedAdmin 无条件写 must_change_password=TRUE（生产正确：首登改密），
--   而 admin/auth.go 的 errPasswordChangeRequired 会把**其余管理 API 全拒**
--   ⇒ 浏览器登录后被「修改密码」弹窗接管，供应商/租户/密钥三个详情页全部加载失败
--   （实测报错：password change required before accessing other APIs）。
UPDATE users SET must_change_password = FALSE, updated_at = now()
WHERE username = 'admin' AND must_change_password = TRUE;
EOSQL

  # ★ mock 栈的种子**不建用户密钥**（api_keys 表是空的）⇒ 密钥详情页 /keys/{id}
  #   打不开（flow 06 断言「密钥信息」）。
  #   ⇒ 用**管理 API** 建一把：key_hash 是 HMAC-SHA256(secret, raw)，服务端才有那个
  #   secret ⇒ SQL 手插算不出来（手插的 hash 验签必失败）。
  local admin_token key_count
  admin_token="$(curl -s -X POST -H 'Content-Type: application/json' \
    -d "{\"username\":\"admin\",\"password\":\"mock-only-admin-password\"}" \
    --max-time 5 "${GATEWAY_URL}/api/auth/token" 2>/dev/null | jq -r '.access_token // empty' 2>/dev/null || true)"
  if [[ -n "${admin_token:-}" ]]; then
    key_count="$(curl -s -H "Authorization: Bearer ${admin_token}" --max-time 5 "${GATEWAY_URL}/api/keys" 2>/dev/null | jq 'length' 2>/dev/null || echo 0)"
    if [[ "${key_count}" == "0" ]]; then
      curl -s -X POST -H "Authorization: Bearer ${admin_token}" -H 'Content-Type: application/json' \
        -d '{"application_code":"mock-vendor-alpha","tenant_id":"default","key_alias":"mock-only-key"}' \
        --max-time 8 "${GATEWAY_URL}/api/keys" >/dev/null 2>&1 || true
      say "seeded 1 个 mock API key（密钥详情页需要；幂等）"
    fi
  fi
}

run_gates() {
  wait_gateway
  ensure_default_org
  ensure_seed_admin
  normalize_after_boot
  local fails=0

  # G1 health + ready
  if curl -sf --max-time 5 "$GATEWAY_URL/healthz" | grep -q ok; then
    ok "G1 /healthz ok"
  else
    echo "G1 FAILED"; fails=$((fails+1))
  fi

  # G2 non-mock providers disabled
  local nonmock_bad
  nonmock_bad=$(pg_sql "SELECT count(*) FROM providers WHERE code NOT LIKE 'mock-vendor-%' AND (enabled = true OR COALESCE(manual_disabled,false) = false);")
  local nonmock_cred_bad
  nonmock_cred_bad=$(pg_sql "SELECT count(*) FROM credentials WHERE provider_id NOT IN (SELECT id FROM providers WHERE code LIKE 'mock-vendor-%') AND (status <> 'disabled' OR COALESCE(manual_disabled,false) = false);")
  if [[ "$nonmock_bad" == "0" && "$nonmock_cred_bad" == "0" ]]; then
    ok "G2 all non-mock providers/credentials disabled (providers_bad=$nonmock_bad creds_bad=$nonmock_cred_bad)"
  else
    echo "G2 FAILED: nonmock providers enabled=$nonmock_bad credentials active=$nonmock_cred_bad"
    fails=$((fails+1))
  fi

  # G3 mock topology counts
  local prov cred bind routable
  prov=$(pg_sql "SELECT count(*) FROM providers WHERE code LIKE 'mock-vendor-%';")
  cred=$(pg_sql "SELECT count(*) FROM credentials WHERE id BETWEEN 95001 AND 95004;")
  bind=$(pg_sql "SELECT count(*) FROM credential_model_bindings WHERE credential_id BETWEEN 95001 AND 95004;")
  routable=$(pg_sql "SELECT count(*) FROM v_routable_credential_models WHERE credential_id BETWEEN 95001 AND 95004 AND is_routable;")
  if [[ "$prov" == "4" && "$cred" == "4" && "$bind" == "12" && "$routable" == "12" ]]; then
    ok "G3 mock topology: providers=4 credentials=4 bindings=12 routable=12"
  else
    echo "G3 FAILED: providers=$prov credentials=$cred bindings=$bind routable=$routable"
    fails=$((fails+1))
  fi

  # G4 static-key E2E
  local body
  body=$(curl -sf --max-time 30 -X POST "$GATEWAY_URL/v1/chat/completions" \
    -H "Authorization: Bearer $STATIC_KEY" -H 'Content-Type: application/json' \
    -d '{"model":"mock-model-fast","messages":[{"role":"user","content":"gate-g4"}],"max_tokens":32}' || true)
  if echo "$body" | grep -q 'mock-vendor-'; then
    ok "G4 static-key E2E: $(echo "$body" | jq -r '._mock_identity // .id' 2>/dev/null || echo vendor-ok)"
  else
    echo "G4 FAILED: body=$(echo "$body" | head -c 400)"
    fails=$((fails+1))
  fi

  # G5 admin 通道可用（seed admin 能登录 ⇒ admin 依赖的杠杆真的可用）
  local admin_body
  admin_body=$(curl -s --max-time 8 -X POST -H 'Content-Type: application/json' \
    -d "{\"username\":\"${MOCK_ADMIN_USER:-admin}\",\"password\":\"${MOCK_ADMIN_PASSWORD:-mock-only-admin-password}\"}" \
    "$GATEWAY_URL/api/auth/token" 2>/dev/null || true)
  if echo "$admin_body" | grep -qE '"(access_token|token)"[[:space:]]*:[[:space:]]*"[^"]+"'; then
    ok "G5 admin login ok（admin 依赖的杠杆可用）"
  else
    echo "G5 FAILED: admin login 没拿到 token: $(echo "$admin_body" | head -c 300)"
    fails=$((fails+1))
  fi

  # ── G6 日报终版口径（★ L354 轮新增 ★）──────────────────────────────
  # ★ 为什么要有这道门：★ maestro 的 08 flow 里有一条**硬断言**
  #   「日终来源徽标可见」（data-testid=daily-terminal-source）★
  #   而那个徽标由 report.projection 决定 ★
  #   ⇒ ★ 日报端点对**当天**按口径拒绝（★ 实测："daily reconciliation requires a
  #      completed calendar day" ★）⇒ ★ 再加上 mock 栈的 capabilities 里没有
  #      daily_reconciliation_default（★ 日对账面板压根不渲染 ★）
  #   ⇒ ★ 那条 DOM 断言在 mock 栈里**不可达**（★ 也不该由 DOM 断言来守 ★）
  # ⇒ ★ 所以把「日终来源」这条产品口径搬到这里、★ 做成**确定性**的门 ★
  #   断言一：★ 对**已结束的日** ★ 返回 version=request-reconciliation-v2 ★
  #           且 projection.source=request_metrics（★ 与前端 dailyVersion 一致 ★）
  #   断言二：★ 对**当天** ★ 不得返回终版日报（★ 口径就是「只有结束的日才有终版」★）
  local g6_token g6_yesterday g6_today g6_raw g6_code g6_body g6_ver g6_src
  g6_token=$(echo "$admin_body" | jq -r '.access_token // empty' 2>/dev/null || true)
  g6_yesterday=$(python3 -c 'import datetime,zoneinfo;print((datetime.datetime.now(zoneinfo.ZoneInfo("Asia/Shanghai")).date()-datetime.timedelta(days=1)).isoformat())' 2>/dev/null || true)
  g6_today=$(python3 -c 'import datetime,zoneinfo;print(datetime.datetime.now(zoneinfo.ZoneInfo("Asia/Shanghai")).date().isoformat())' 2>/dev/null || true)
  [[ -n "$g6_yesterday" ]] || g6_yesterday="$(date -v-1d +%F 2>/dev/null || date -d 'yesterday' +%F 2>/dev/null || true)"
  [[ -n "$g6_today" ]] || g6_today="$(date +%F)"
  if [[ -z "$g6_token" || -z "$g6_yesterday" ]]; then
    echo "G6 FAILED: 拿不到 admin token 或算不出日期（token_len=${#g6_token} yesterday=${g6_yesterday}）"
    fails=$((fails+1))
  else
    g6_raw=$(curl -s -w '\n%{http_code}' --max-time 20 -H "Authorization: Bearer ${g6_token}" \
      "${GATEWAY_URL}/api/admin/usage/v2/request-reconciliation?day=${g6_yesterday}&timezone=Asia%2FShanghai&section=requests&limit=50&offset=0" || true)
    g6_code=$(echo "$g6_raw" | tail -1)
    g6_body=$(echo "$g6_raw" | sed '$d')
    g6_ver=$(echo "$g6_body" | jq -r '.version // empty' 2>/dev/null || true)
    g6_src=$(echo "$g6_body" | jq -r '.projection.source // empty' 2>/dev/null || true)
    if [[ "$g6_code" == "200" && "$g6_ver" == "request-reconciliation-v2" && "$g6_src" == "request_metrics" ]]; then
      # ★ 2026-12-06 订正：$g6_src 后紧跟全角「）」⇒ bash 把多字节字符切进
      #   变量名（g6_src） ⇒ set -u 报 unbound variable，G6 恒死在这一行。
      #   花括号定界（${g6_src}）修复；与本文件其他多字节相邻变量的写法对齐。
      ok "G6 日报终版口径 ok（day=${g6_yesterday} version=${g6_ver} projection.source=${g6_src}）"
    else
      echo "G6 FAILED: day=$g6_yesterday 的日报口径不对 code=$g6_code version='$g6_ver' projection.source='$g6_src' body=$(echo "$g6_body" | head -c 300)"
      fails=$((fails+1))
    fi
    # ★ 当天：★ 口径上**不得**出现终版日报 ★
    g6_raw=$(curl -s -w '\n%{http_code}' --max-time 20 -H "Authorization: Bearer ${g6_token}" \
      "${GATEWAY_URL}/api/admin/usage/v2/request-reconciliation?day=${g6_today}&timezone=Asia%2FShanghai&section=requests&limit=50&offset=0" || true)
    g6_code=$(echo "$g6_raw" | tail -1)
    g6_body=$(echo "$g6_raw" | sed '$d')
    g6_ver=$(echo "$g6_body" | jq -r '.version // empty' 2>/dev/null || true)
    if [[ "$g6_code" != "200" || "$g6_ver" != "request-reconciliation-v2" ]]; then
      ok "G6 当天（${g6_today}）不出终版日报（★ 口径：只有结束的日才有终版 ★ code=${g6_code}）"
    else
      echo "G6 FAILED: 当天（${g6_today}）竟返回了终版日报（★ 与口径不符 ★）"
      fails=$((fails+1))
    fi
  fi

  # migration failure ledger surfaced (non-fatal, recorded)
  #
  # ★ L353 轮订正（★ 量具自身缺陷、★ **假绿** ★）：★
  # ★ 原写法＝`docker exec pg cat /tmp/mock-only-migration-failures.txt || true`
  # ★ ⇒ ★ **读不到时 `|| true` 把失败吞掉** ⇒ ★ 条数算成 0 ⇒ ★
  # ★ 于是打印**绿色**的 `ok "migration ledger: 0 failures"` ★
  # ★ ⇒ ★ 而实际有 **22 条**迁移失败 ⇒ ★ ⇒ ★ **假绿** ★
  # ★ ⇒ ★ 触发路径＝`down`（★ 保留卷 ★）后再 `up` ⇒ ★ PG 容器被重建 ⇒ ★
  # ★ 容器可写层里的 `/tmp/...` 随之消失 ⇒ ★ 而 init **只在全新卷上跑一次** ★
  # ★ ⇒ ★ 那条绿线**必现** ⇒ ★ 而压测脚本读**宿主落盘副本** ⇒ ★
  # ★ ⇒ ★ **闸门说 0、报告说 22** ⇒ ★ 两份读数打架 ★
  #
  # ★ 修法（★ 三态口径、★ 判定收在共享 helper 里 ★）：★
  # ★   ① pg-init      ＝ 容器副本在（★ 本轮 init 采集到 ★）★ ⇒ ★ 权威 ★
  # ★   ② host-copy    ＝ 容器副本没了、★ 落盘副本在（★ 容器已重建、★ 本轮 init 未重跑 ★）
  # ★   ③ not-collected＝ 两边都没有 ⇒ ★ **「未采集」**（★ 不是 0 条 ★）★
  # ★ ★★ 且「0 failures」那行**必须带来源**（★ 不许无条件打绿 ★）★★
  local ledger_tmp="$SCRIPT_DIR/reports/.migration-ledger.container.tmp"
  mkdir -p "$SCRIPT_DIR/reports" 2>/dev/null || true
  rm -f "$ledger_tmp"
  if docker exec lgw-mock-only-pg sh -c 'test -f /tmp/mock-only-migration-failures.txt' >/dev/null 2>&1; then
    docker exec lgw-mock-only-pg sh -c 'cat /tmp/mock-only-migration-failures.txt' \
      > "$ledger_tmp" 2>/dev/null || : > "$ledger_tmp"
  fi
  local volume_id
  volume_id=$(docker volume inspect lgw_mock_only_pg --format '{{.Name}}@{{.CreatedAt}}' 2>/dev/null \
    || echo "lgw_mock_only_pg@unknown")
  # shellcheck source=/dev/null
  source "$SCRIPT_DIR/migration-ledger.sh"
  resolve_migration_ledger "$ledger_tmp" \
    "$SCRIPT_DIR/reports/migration-failures.txt" \
    "$SCRIPT_DIR/reports/migration-failures.meta" \
    "$volume_id"
  rm -f "$ledger_tmp"
  if [[ "$LEDGER_PRESENT" == "1" ]]; then
    if [[ "$LEDGER_COUNT" -gt 0 ]]; then
      say "migration failure ledger: $LEDGER_COUNT entries (source: $LEDGER_SOURCE; volume: $volume_id)"
    else
      ok "migration ledger: 0 failures (source: $LEDGER_SOURCE; volume: $volume_id)"
    fi
  else
    # ★ 「未采集」**不许**写成「0 条」、★ 也**不许**打绿 ★
    echo "!! migration ledger: 未采集（★ 既无本轮 init 记录、★ 也无落盘副本 ★）⇒ ★ 这不是「0 条」★"
  fi

  if [[ "$fails" -gt 0 ]]; then
    die "$fails gate(s) failed"
  fi
  ok "all gates passed"
}

stack_smoke() {
  local body
  body=$(curl -sf --max-time 30 -X POST "$GATEWAY_URL/v1/chat/completions" \
    -H "Authorization: Bearer $STATIC_KEY" -H 'Content-Type: application/json' \
    -d '{"model":"mock-model-stream","messages":[{"role":"user","content":"smoke"}],"max_tokens":48,"stream":true}' || true)
  if echo "$body" | grep -q 'data: \[DONE\]'; then
    ok "stream smoke: [DONE] received"
  else
    die "stream smoke failed: $(echo "$body" | head -c 300)"
  fi
}

stack_load() {
  wait_gateway >/dev/null 2>&1 || true
  normalize_after_boot
  local -a args=()
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --quick) args+=(--quick); shift ;;
      --scenarios) args+=(--scenarios "$2"); shift 2 ;;
      *) die "unknown load arg: $1" ;;
    esac
  done
  say "running load test inside clients container..."
  docker exec lgw-mock-only-clients python3 /workspace/mock_only_loadtest.py "${args[@]+"${args[@]}"}"
}

stack_down() { "${COMPOSE[@]}" down --remove-orphans; ok "stack down (volumes kept)"; }
stack_destroy() { "${COMPOSE[@]}" down -v --remove-orphans; ok "stack destroyed (volumes removed)"; }
stack_status() { "${COMPOSE[@]}" ps; }

case "${1:-status}" in
  up)      stack_up; run_gates; stack_smoke ;;
  gate)    run_gates ;;
  smoke)   stack_smoke ;;
  load)    shift; stack_load "$@" ;;
  down)    stack_down ;;
  destroy) stack_destroy ;;
  status)  stack_status ;;
  *)
    sed -n '2,30p' "$0"; exit 1 ;;
esac
