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
#   bash tests/mock-system-test/run-mock-only.sh catchup    # re-run the init-failed migrations after boot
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
# ★ 2026-12-07：栈的**身份**参数化 ⇒ 可以在共享栈旁边再起一套**完全隔离**的私有实例
#   （并行的几条车道不该共用同一个网关 / PG / Redis）。默认值＝原来的字面名 ⇒ 共享栈零变化。
#   配套的 compose 侧变量（MOCK_PG_VOLUME / MOCK_NETWORK / MOCK_GATEWAY_IMAGE / MOCK_PG_DERIVED_IMAGE）
#   由 compose 自己从环境变量读；本脚本只认下面这几个：
#     MOCK_PROJECT     项目名 ＋ 容器名前缀（默认 lgw-mock-only）
#     MOCK_PG_VOLUME   PG 卷名（默认 lgw_mock_only_pg）
#     MOCK_NO_BUILD=1  不重建镜像（私有实例复用已构建好的产物镜像时用）
#   例：MOCK_PROJECT=lgw-maestro MOCK_GATEWAY_PORT=18791 MOCK_PG_VOLUME=lgw_maestro_pg \
#         MOCK_NETWORK=lgw_maestro MOCK_NO_BUILD=1 bash tests/mock-system-test/run-mock-only.sh up
PROJECT="${MOCK_PROJECT:-lgw-mock-only}"
PG_C="${PROJECT}-pg"; GW_C="${PROJECT}-gateway"; CLIENTS_C="${PROJECT}-clients"
PG_VOLUME="${MOCK_PG_VOLUME:-lgw_mock_only_pg}"
ROOT_DIR="$(cd "$SCRIPT_DIR/../.." && pwd)"
GATEWAY_HOST_PORT="${MOCK_GATEWAY_PORT:-18781}"
GATEWAY_URL="http://127.0.0.1:${GATEWAY_HOST_PORT}"
STATIC_KEY="${MOCK_STATIC_KEY:-mock-only-gateway-key}"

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
  local -a up_flags=(-d)
  # 私有实例复用已构建好的产物镜像时不必（本机容器出网不稳时也不能）重建 ⇒ MOCK_NO_BUILD=1
  [[ "${MOCK_NO_BUILD:-0}" == "1" ]] || up_flags+=(--build)
  "${COMPOSE[@]}" up "${up_flags[@]}" || say "compose up returned nonzero — continuing to self-heal loop"
  wait_gateway
  # ★ 2026-12-07（全新卷上从零起栈实测）：首趟 `up` 必然撞上面那场「网关抢在 PG init 前启动」的竞态
  #   ⇒ compose 以非零退出 ⇒ 依赖 gateway(healthy) 的 **clients 容器停在 Created、从没被启动**
  #   ⇒ 自愈循环只把网关拉起来 ⇒ 随后 `load` 报 "container … is not running"。
  #   ⇒ 网关健康之后再 up 一次（幂等）：把剩下没起的服务补起来。
  "${COMPOSE[@]}" up "${up_flags[@]}" >/dev/null 2>&1 || say "second compose up returned nonzero — continuing"
}

wait_gateway() {
  say "waiting for gateway (max 300s)..."
  local i
  for i in $(seq 1 60); do
    # Self-heal: the gateway fail-closes at boot when it races the PG
    # init→final-server switch; a restart re-runs its resumable ensure
    # chain now that PG is stable.
    local state
    state=$(docker inspect -f '{{.State.Status}}' "${GW_C}" 2>/dev/null || echo unknown)
    if [[ "$state" == "exited" ]]; then
      say "gateway exited — restarting (ensure chain is resumable)"
      docker start "${GW_C}" >/dev/null 2>&1 || true
    fi
    if curl -sf --max-time 3 "$GATEWAY_URL/healthz" >/dev/null 2>&1; then
      ok "gateway healthy (after ~$((i * 5))s)"
      return 0
    fi
    sleep 5
  done
  echo "---- gateway logs (tail) ----"
  docker logs --tail 60 "${GW_C}" 2>&1 || true
  die "gateway not healthy after 300s"
}

pg_sql() {
  docker exec "${PG_C}" psql -U mocktest -d llm_gateway_mock -tAc "$1"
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
  docker exec -i "${PG_C}" psql -U mocktest -d llm_gateway_mock -v ON_ERROR_STOP=1 <<'EOSQL'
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
    "${COMPOSE[@]}" restart gateway >/dev/null 2>&1 || docker restart "${GW_C}" >/dev/null 2>&1 || true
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
  docker exec -i "${PG_C}" psql -U mocktest -d llm_gateway_mock -v ON_ERROR_STOP=1 <<'EOSQL'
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
  ensure_static_system_key
}

# ★ 2026-12-07：身份模式（MOCK_SECRET_KEY 非空）——把栈自己的静态数据面键登记成库里的一把系统键。
#   为什么需要：不配 SecretKey 时密钥验证器整体禁用（任何 sk-* 令牌都放行、密钥身份不落库）；
#   一旦配上，验证器只认「sk- 前缀 ＋ 库里有行（key_hash = HMAC-SHA256(secret, raw)）」的键
#   ⇒ 静态键若还是老的 mock-only-gateway-key（非 sk、不在库），数据面直接 401、G4 必红。
#   ⇒ 调用方给一个 sk- 前缀的 MOCK_STATIC_KEY，这里按验证器同一口径算哈希并落一行（幂等）。
#   建键走 SQL 而不是管理 API：管理 API 的 key 明文是它自己生成的，没法指定成这把静态键。
#   ★ 三条实测出来的约束：
#     ① 模板行必须是 mock-only-key（有真实的 application）：验证器的查询
#        `JOIN applications app ON app.id = ak.application_id` ⇒ 复制自检系统键
#        （application_id=0）的行永远 join 不上 ⇒「key verify: rejected」。
#     ② 模板只能取**一行**（ORDER BY id LIMIT 1）：同名 key 可能有多行（换过 SecretKey 的旧哈希
#        行被吊销后仍在库里）⇒ 子查询出两行 ⇒ 一条 INSERT…SELECT 插两行同哈希 ⇒ 唯一约束冲突。
#     ③ 按键**哈希** upsert、不按 alias 判存在：幂等判据是「这个哈希的行能不能过验证器」。
#   ★ 与非身份模式保持一致的两处取值（否则压测语义会变）：
#     · rate_limit_rpm / rate_limit_concurrent = 0（显式不限）：非身份模式下静态键根本没有 KeyInfo、
#       不受按 key 的限流；落库后若留 NULL，default 档会把它帽在 12 RPM / tier 默认并发 ⇒ 压测全红。
#     · owner_user = NULL、is_system = false：栈自带流量不归属任何人（owner 只来自 key 属主），
#       也不走系统键的可信平台归因 ⇒ 「用户归属的会话流量」只来自 fixture 账号自己的 key。
ensure_static_system_key() {
  if [[ -z "${MOCK_SECRET_KEY:-}" ]]; then return 0; fi
  case "$STATIC_KEY" in
    sk-*) ;;
    *) die "MOCK_SECRET_KEY 已设置（身份模式），但 MOCK_STATIC_KEY 不是 sk- 前缀（当前：${STATIC_KEY}）⇒ 数据面会 401。请设 MOCK_STATIC_KEY=sk-mock-only-gateway-key" ;;
  esac
  docker exec -i "$PG_C" psql -U mocktest -d llm_gateway_mock -v ON_ERROR_STOP=1 -q \
    -v static_key="$STATIC_KEY" -v secret_key="$MOCK_SECRET_KEY" >/dev/null <<'EOSQL' || die "登记静态系统键失败"
INSERT INTO public.api_keys
  (application_id, tenant_id, owner_user, key_hash, key_prefix, key_alias, remark,
   data_sensitivity, enabled, status, is_system, key_tier, capabilities,
   rate_limit_rpm, rate_limit_concurrent)
SELECT t.application_id, 'default', NULL,
       encode(hmac(:'static_key', :'secret_key', 'sha256'), 'hex'),
       left(:'static_key', 10) || '****', 'mock-only-static',
       'mock-only static data-plane key (identity mode; no per-key cap, no owner)',
       t.data_sensitivity, true, 'active', false, t.key_tier, t.capabilities,
       0, 0
FROM (
  SELECT application_id, data_sensitivity, key_tier, capabilities
  FROM public.api_keys
  WHERE key_alias = 'mock-only-key' AND status = 'active' AND enabled
  ORDER BY id DESC
  LIMIT 1
) t
ON CONFLICT (key_hash) DO UPDATE SET
  application_id = EXCLUDED.application_id,
  data_sensitivity = EXCLUDED.data_sensitivity,
  key_tier = EXCLUDED.key_tier,
  capabilities = EXCLUDED.capabilities,
  key_alias = EXCLUDED.key_alias,
  owner_user = NULL,
  is_system = false,
  enabled = true,
  status = 'active',
  rate_limit_rpm = 0,
  rate_limit_concurrent = 0;
EOSQL
  # 判据＝验证器同一条谓词（能 join 上 application ＋ 在用），而不是「有一行叫这个名字」。
  local registered
  registered=$(docker exec -i "$PG_C" psql -U mocktest -d llm_gateway_mock -tAq \
    -v static_key="$STATIC_KEY" -v secret_key="$MOCK_SECRET_KEY" <<'EOSQL'
SELECT count(*)
FROM public.api_keys ak
JOIN public.applications app ON app.id = ak.application_id
WHERE ak.key_hash = encode(hmac(:'static_key', :'secret_key', 'sha256'), 'hex')
  AND ak.enabled = TRUE
  AND COALESCE(ak.status, 'active') NOT IN ('revoked', 'disabled');
EOSQL
  )
  if [[ "${registered:-0}" == "1" ]]; then
    say "static system key registered (identity mode: API key verifier enabled)"
  else
    die "身份模式：静态系统键没登记上（库里还没有在用的 mock-only-key 行可当模板？先让 normalize_after_boot 把它建出来）"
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
  if docker exec "${PG_C}" sh -c 'test -f /tmp/mock-only-migration-failures.txt' >/dev/null 2>&1; then
    docker exec "${PG_C}" sh -c 'cat /tmp/mock-only-migration-failures.txt' \
      > "$ledger_tmp" 2>/dev/null || : > "$ledger_tmp"
  fi
  local volume_id
  volume_id=$(docker volume inspect "$PG_VOLUME" --format '{{.Name}}@{{.CreatedAt}}' 2>/dev/null \
    || echo "${PG_VOLUME}@unknown")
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

# ── 网关启动之后的迁移补跑（post-boot catch-up）────────────────────────
# ★ 2026-12-07（Maestro 全量轮实测）：init 的收敛循环**靠自己到不了终态**，而且不是它自己的错：
#   基线转储里缺「规范视图 request_logs_with_current_month 的会话两臂体」和几张热表，而它们是由
#   **网关启动时的自愈 / ensure 链**建的（boot 日志逐字：「request_logs_with_current_month missing;
#   self-healing the session-only view」）。⇒ 981/984/994（会话分析地基）这一族迁移在 init 阶段
#   必然红在「规范视图不存在」，而网关一起来它们的前置条件就齐了。
#   实测（citus 基础镜像 ＋ 修后的 init）：init 后 35 条失败 ⇒ 网关启动 ⇒ 原样再跑一遍 ⇒
#   8 条转绿（696/700/710/716/815/981/984/994），27 条仍失败（已退役的 v1 族 / 与转储状态互斥的老迁移，
#   各自有 Go 侧 ensure 镜像或在转储里已是终态）。
#   · 只重放**失败台账里**的文件；归类口径与 init 相同（只看 ERROR 行）。
#   · 只在没跑过的时候自动跑（库里留一行标记）；要再跑一次用 `catchup` 子命令（MOCK_CATCHUP_FORCE=1）。
#   · 713 这类「基线已含终态、文件体会先删后败」的迁移，与 mock-only-init.sh#precheck_skip 同判据 ⇒ 不重放。
catchup_precheck_skip() {  # <文件名> ⇒ 0 = 跳过（与 mock-only-init.sh#precheck_skip 保持同步）
  case "$1" in
    713_session_turns_cost_precision.sql)
      [[ "$(pg_sql "SELECT count(*) FROM information_schema.columns WHERE table_schema='public'
        AND table_name IN ('session_turns','session_turns_hot') AND column_name='cost_usd'
        AND data_type='numeric' AND numeric_precision=14 AND numeric_scale=8" 2>/dev/null)" == "2" ]] && return 0
      ;;
  esac
  return 1
}

catchup_migrations() {
  local marker
  marker=$(pg_sql "SELECT EXISTS (SELECT 1 FROM public._mock_only_migration_catchup)" 2>/dev/null || true)
  if [[ "$marker" == "t" && "${MOCK_CATCHUP_FORCE:-0}" != "1" ]]; then
    say "migration catch-up: already done on this volume (MOCK_CATCHUP_FORCE=1 to redo)"
    return 0
  fi
  local tmp src=""
  tmp="$SCRIPT_DIR/reports/.migration-ledger.catchup.tmp"
  mkdir -p "$SCRIPT_DIR/reports" 2>/dev/null || true
  rm -f "$tmp"
  if docker exec "$PG_C" sh -c 'test -f /tmp/mock-only-migration-failures.txt' >/dev/null 2>&1; then
    docker exec "$PG_C" sh -c 'cat /tmp/mock-only-migration-failures.txt' > "$tmp" 2>/dev/null || : > "$tmp"; src="pg-init"
  elif [[ -s "$SCRIPT_DIR/reports/migration-failures.txt" ]]; then
    cp "$SCRIPT_DIR/reports/migration-failures.txt" "$tmp"; src="host-copy"
  else
    say "migration catch-up: no failure ledger to replay (source: not-collected) — nothing to do"
    return 0
  fi
  local mig_dir="$ROOT_DIR/sql/migrations/startup" name out
  local applied=0 skipped=0 failed=0 replayed=0 idx
  local -a still=() still_detail=()
  say "migration catch-up: replaying the init failure ledger (source: $src) now that the gateway is up..."
  while IFS= read -r name; do
    [[ -f "$mig_dir/$name" ]] || { say "  ? $name — file no longer exists, dropped from the ledger"; continue; }
    if catchup_precheck_skip "$name"; then skipped=$((skipped+1)); continue; fi
    replayed=$((replayed+1))
    out=$(mktemp)
    # ★ stdin 必须是迁移文件本身：这里**不能**再跟一个 </dev/null（它会盖掉前面的重定向 ⇒ psql 读到空输入
    #   并以 0 退出 ⇒ 每个文件都「applied」而实际一条语句都没跑——本函数第一版就栽在这里）。
    if docker exec -i "$PG_C" psql -U mocktest -d llm_gateway_mock -v ON_ERROR_STOP=1 -q -f - < "$mig_dir/$name" > "$out" 2>&1; then
      applied=$((applied+1)); ok "catch-up applied: $name"
    elif grep -E '^psql:.*ERROR: ' "$out" | grep -qE 'already exists|duplicate key value violates unique constraint|multiple primary keys'; then
      skipped=$((skipped+1))
    else
      failed=$((failed+1)); still+=("$name"); still_detail+=("$(tail -5 "$out")")
    fi
    rm -f "$out"
  done < <(grep '^=== ' "$tmp" | sed -E 's/^=== (.*) ===$/\1/')
  rm -f "$tmp"
  # init 时的原件留档（容器副本与宿主落盘副本各留一份），补跑后的余量另写 ⇒ 两份读数不打架。
  [[ "$src" == "host-copy" && ! -s "$SCRIPT_DIR/reports/migration-failures.init.txt" ]] \
    && cp "$SCRIPT_DIR/reports/migration-failures.txt" "$SCRIPT_DIR/reports/migration-failures.init.txt"
  # 失败台账改写成补跑后的真实余量（容器副本 ＋ 宿主落盘副本），init 时的原件另存备查。
  # （只在该文件不存在时留档：第一版每次都覆盖 ⇒ 第二次补跑就把 init 时的原件冲掉了。）
  docker exec "$PG_C" sh -c 'test -f /tmp/mock-only-migration-failures.init.txt || cp /tmp/mock-only-migration-failures.txt /tmp/mock-only-migration-failures.init.txt' >/dev/null 2>&1 || true
  [[ -s "$SCRIPT_DIR/reports/migration-failures.init.txt" ]] \
    || docker cp "$PG_C:/tmp/mock-only-migration-failures.init.txt" "$SCRIPT_DIR/reports/migration-failures.init.txt" >/dev/null 2>&1 || true
  # （bash 3.2 ＋ set -u 下空数组不能直接展开 ⇒ 用下标循环，failed=0 时循环体不执行。）
  {
    for idx in $(seq 0 $((failed - 1))); do
      echo "=== ${still[$idx]} ==="
      printf '%s\n' "${still_detail[$idx]}"
    done
  } > "$SCRIPT_DIR/reports/migration-failures.txt"
  if [[ -n "$src" ]]; then docker cp "$SCRIPT_DIR/reports/migration-failures.txt" "$PG_C:/tmp/mock-only-migration-failures.txt" >/dev/null 2>&1 || true; fi
  # ★ 这段 heredoc 的定界符**不能加引号**：要往里代 ${replayed} 等计数（加引号 ⇒ 变量不展开 ⇒ SQL 报列不存在
  #   ⇒ 标记写不进去；本函数第一版就是这样，日志里只剩一句「marker not written」）。段内没有别的 $。
  docker exec -i "$PG_C" psql -U mocktest -d llm_gateway_mock -v ON_ERROR_STOP=1 -q >"$SCRIPT_DIR/reports/.catchup-marker.log" 2>&1 <<EOSQL || { say "  (catch-up marker not written)"; sed 's/^/    /' "$SCRIPT_DIR/reports/.catchup-marker.log" >&2; }
CREATE TABLE IF NOT EXISTS public._mock_only_migration_catchup (
  singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
  done_at timestamptz NOT NULL DEFAULT now(),
  source text NOT NULL,
  replayed int NOT NULL, applied int NOT NULL, skipped int NOT NULL, failed int NOT NULL
);
INSERT INTO public._mock_only_migration_catchup (source, replayed, applied, skipped, failed)
VALUES ('catchup', ${replayed}, ${applied}, ${skipped}, ${failed});
EOSQL
  say "migration catch-up: replayed=$replayed applied=$applied skipped=$skipped still_failed=$failed"
  # 补跑真的落了迁移 ⇒ 重启网关，让它的 ensure 链在收敛后的 schema 上再跑一遍。
  if [[ "$applied" -gt 0 ]]; then
    say "restart gateway so its ensure chain runs on the converged schema"
    "${COMPOSE[@]}" restart gateway >/dev/null 2>&1 || docker restart "$GW_C" >/dev/null 2>&1 || true
    wait_gateway
  fi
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
  docker exec "${CLIENTS_C}" python3 /workspace/mock_only_loadtest.py "${args[@]+"${args[@]}"}"
}

stack_down() { "${COMPOSE[@]}" down --remove-orphans; ok "stack down (volumes kept)"; }
stack_destroy() { "${COMPOSE[@]}" down -v --remove-orphans; ok "stack destroyed (volumes removed)"; }
stack_status() { "${COMPOSE[@]}" ps; }

case "${1:-status}" in
  up)      stack_up; catchup_migrations; run_gates; stack_smoke ;;
  catchup) catchup_migrations ;;
  gate)    run_gates ;;
  smoke)   stack_smoke ;;
  load)    shift; stack_load "$@" ;;
  down)    stack_down ;;
  destroy) stack_destroy ;;
  status)  stack_status ;;
  *)
    sed -n '2,30p' "$0"; exit 1 ;;
esac
