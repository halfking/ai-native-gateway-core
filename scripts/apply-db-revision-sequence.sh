#!/usr/bin/env bash
# Apply the small, ordered database repair set shipped with the gateway.
# This is intentionally not a historical migration replay.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
: "${DATABASE_URL:?DATABASE_URL must be explicitly set}"

# ★★ 2026-10-27（R165 轮）★★ psql 通道的【客户端可信度】判据（★ 事实先于修法）：
#
#   ★ 事实一（实测）：★ 本机 PATH 上有两个叫 psql 的东西，★ 它们**都不是原生客户端**：
#     ① ~/.local/bin/psql（★ openpocket 夹具用）★ **故意丢掉 host/port** ⇒
#        ⇒ docker exec 进容器走**容器内默认 socket** ⇒ ⇒ **连的是另一个集群**
#        ⇒ ⇒ ⇒ 报 `FATAL: database "llm_gateway" does not exist`（★ 极具误导性）
#        ⇒ ⇒ ⇒ 真因是「连到了另一个集群」，★ 不是「库不存在」。
#     ② ~/kaixuan/pg18/bin/psql（★ 部署库探针用）★ 把 DSN 的 host:port **改写**成
#        127.0.0.1:5432 ⇒ ⇒ 连的是**真集群** ✔（★ 但依赖 docker 在 PATH）
#   ★ ⇒ ⇒⇒ 「是不是 shim」不是判据；★ 判据是【**它连的是不是真集群**】。
#
#   ★ 事实二：★ 本机**没有**原生 psql 二进制（★ pg18/bin 下只有那个 shim）
#     ⇒ ⇒⇒ 宿主通道永远只能经由 shim ⇒ ⇒⇒ 唯一可控的口径是【连接参数】。
#
# ⇒ ⇒ 通道优先级（★ 保持既有语义在前，★ 免得打碎测试夹具的封闭 PATH）：
#   ① $LLM_GATEWAY_PSQL / $GUARD_PSQL（★ 显式指定 ⇒ 逃生口）
#   ② command -v psql（★ ★ 原语义 ⇒ ★ 仓内测试夹具的 psql double 仍被选中）
#   ③ ~/kaixuan/pg18/bin/psql（★ 无 PATH 客户端时的兜底）
#   ④ 容器通道（docker exec + **显式 TCP** + DATABASE_URL 里的真口令）
#   Docker 部署显式选择 container 通道，避免宿主 DNS 将容器名解析到其它服务器。
dl_psql_bin() {
  local p
  # Docker deployments must resolve the database inside its container, not
  # through host DNS (which may map the container name to another server).
  if [[ "${LLM_GATEWAY_PSQL_TRANSPORT:-}" == container ]]; then
    dl_psql_container_available || { echo 'error: requested PostgreSQL container is unavailable' >&2; return 1; }
    return 0
  fi
  for p in "${LLM_GATEWAY_PSQL:-}" "${GUARD_PSQL:-}"; do
    [[ -n "$p" && -x "$p" ]] && { printf '%s\n' "$p"; return 0; }
  done
  command -v psql 2>/dev/null && return 0
  if [[ -x "$HOME/kaixuan/pg18/bin/psql" ]]; then printf '%s\n' "$HOME/kaixuan/pg18/bin/psql"; return 0; fi
  return 0
}

# ★★ 2026-10-27（R165 轮）★★ 口令的 SSOT = DATABASE_URL。
#   ★ 容器 env 的 POSTGRES_PASSWORD 实测**已与库内真实口令漂移**（sha256 前缀
#   ★ 93ae1c75… vs ad865f11…）⇒ ⇒ 用它连库只会得到认证失败。
dl_dsn_pg_creds() {
  DL_DSN_PG_USER=""; DL_DSN_PG_PASS=""; DL_DSN_PG_DB=""
  DL_DSN_PG_HOST=""; DL_DSN_PG_PORT=""
  local url="${DATABASE_URL:-}"
  [[ -n "$url" ]] || return 1
  local rest="${url#*://}"
  # ★★ 凭据段 = 【最后一个 '@' 之前】，★ host 段 = 【最后一个 '@' 之后】
  #   （★ 用 `%%/*` 取 creds 会把 host:port 一起吞进来 ⇒ ⇒ 口令变成 `pass@host:port`）
  [[ "$rest" == *@* ]] || return 1
  local creds="${rest%@*}" hostport="${rest##*@}"
  DL_DSN_PG_USER="${creds%%:*}"
  if [[ "$creds" == *:* ]]; then DL_DSN_PG_PASS="${creds#*:}"; else DL_DSN_PG_PASS=""; fi
  # ★ percent-decode（口令里的 %40/%3A/%2F 必须还原）
  DL_DSN_PG_PASS="${DL_DSN_PG_PASS//%40/@}"
  DL_DSN_PG_PASS="${DL_DSN_PG_PASS//%3A/:}"
  DL_DSN_PG_PASS="${DL_DSN_PG_PASS//%2F//}"
  DL_DSN_PG_PASS="${DL_DSN_PG_PASS//%25/%}"
  local dbpart="${hostport#*/}"
  dbpart="${dbpart%%\?*}"
  [[ "$dbpart" == "$hostport" ]] && dbpart=""
  DL_DSN_PG_DB="${dbpart%%/*}"
  local hp="${hostport%%/*}"
  if [[ "$hp" == *:* ]]; then
    DL_DSN_PG_HOST="${hp%%:*}"
    DL_DSN_PG_PORT="${hp##*:}"
  else
    DL_DSN_PG_HOST="$hp"
    DL_DSN_PG_PORT=""
  fi
  [[ -n "$DL_DSN_PG_USER" ]] || return 1
  return 0
}

dl_dsn_pg_creds || true

# ★ 容器通道可用性（★ 降级目标）
dl_psql_container_available() {
  [[ -n "${LLM_GATEWAY_PG_CONTAINER:-}" ]] || return 1
  command -v docker >/dev/null 2>&1 || return 1
  docker ps --format '{{.Names}}' 2>/dev/null | grep -Fxq "$LLM_GATEWAY_PG_CONTAINER"
}

# ★ 容器通道：★ 必须显式 TCP（★ -h 127.0.0.1 -p 5432）—— 容器内**默认 socket** 指向的是
#   ★ 镜像自带的初始化集群，★ 不是挂载的共享集群 ⇒ ⇒ 不加 -h/-p 会连错库
#   ★ （本轮实测：走 socket 连的是另一个集群，★ 连 `postgres` 角色都没有）。
_dl_container_psql() {
  local pw="${DL_DSN_PG_PASS:-${LLM_GATEWAY_PG_PASSWORD:-}}"
  local u="${DL_DSN_PG_USER:-${LLM_GATEWAY_PG_USER:-llm_gateway}}"
  local d="${DL_DSN_PG_DB:-${LLM_GATEWAY_PG_DATABASE:-llm_gateway}}"
  # ★ -i 不可省（2026-10-29 审计第 5 轮实锤）：psql_stream 走 `-f -`（stdin 流），
  #   docker exec 不带 -i ⇒ stdin 不接通 ⇒ psql 读到立即 EOF ⇒ **一条语句都不执行
  #   却 exit 0** ⇒ 下面的台账 INSERT 照写 ⇒ 「台账有行、产物缺席」——912/913
  #   （10-28 08:49）与 919/920（10-29 09:58）两次整批失踪的同一个根。
  #   有宿主 psql shim 的机器走宿主通道不受影响 ⇒ 缺陷只在「无宿主 psql 的机器
  #   部署」时显形（211 宿主无任何 psql，ssh 直跑必中）。
  docker exec -i -e PGPASSWORD="$pw" "$LLM_GATEWAY_PG_CONTAINER" \
    psql -X -v ON_ERROR_STOP=1 -h 127.0.0.1 -p 5432 -U "$u" -d "$d" "$@"
}

PSQL_BIN="$(dl_psql_bin)"
if [[ -n "$PSQL_BIN" ]]; then
  psql_query() { "$PSQL_BIN" -X -v ON_ERROR_STOP=1 -Atqc "$1" "$DATABASE_URL"; }
  psql_stream() { "$PSQL_BIN" -X -v ON_ERROR_STOP=1 "$DATABASE_URL" -f -; }
else
  : "${LLM_GATEWAY_PG_CONTAINER:?psql is unavailable; set LLM_GATEWAY_PG_CONTAINER for Docker execution}"
  psql_query() { _dl_container_psql -Atqc "$1"; }
  psql_stream() { _dl_container_psql -f -; }
fi

# Historical SQL bytes (and content_sha256) remain immutable. After 860,
# translate only the six exact physical-name tokens, including SQL literals
# and dollar-quoted bodies. This is a bounded lexical adapter, NOT a SQL parser:
# comments/prose with exact tokens also change; computed identifiers are not
# generally inferred (811's exact derived INSERT target is handled explicitly).
# Functions, views, indexes and monthly/prefix names remain unchanged. 708 has
# a separate locked zero-work backfill guard; nonempty historical work remains
# original SQL and is NOT silently skipped on unsupported storage engines.
# Never adapt 860 itself: its old/new probes and rename statements must survive.
# Both transports consume the SAME adapted stream, without copying files into
# a Docker container or temporarily renaming live tables back.
request_logs_generation() {
  psql_query "
WITH family(name) AS (VALUES ('request_logs'), ('request_logs_hot'),
  ('request_logs_bodies'), ('request_logs_bodies_hot'),
  ('request_logs_archive'), ('request_logs_id_seq'))
SELECT CASE
  WHEN EXISTS (SELECT 1 FROM family WHERE to_regclass('public.' || name) IS NOT NULL
    AND to_regclass('public._' || name) IS NOT NULL) THEN 'ambiguous'
  WHEN to_regclass('public._request_logs') IS NOT NULL THEN
    CASE WHEN EXISTS (SELECT 1 FROM family WHERE to_regclass('public.' || name) IS NOT NULL)
      THEN 'mixed' ELSE 'renamed' END
  ELSE 'legacy' END"
}
request_logs_sql() {
  local file="$1"
  if [[ "$runtime_adaptation" == none ]]; then
    cat "$file"
    return
  fi
  command -v python3 >/dev/null 2>&1 || {
    printf 'error: python3 required for post-860 historical SQL adaptation\n' >&2
    return 4
  }
  python3 - "$file" "$runtime_adaptation" <<'PY'
import re
import sys
from pathlib import Path
# SQL identifiers may contain $, non-ASCII letters and underscores. Do not
# rewrite a substring of one, nor double-prefix already-renamed identifiers.
names = r'request_logs(?:_bodies_hot|_bodies|_hot|_archive|_id_seq)?'
pattern = re.compile(r'(?<![\w$])(' + names + r')(?![\w$])')
source = Path(sys.argv[1]).read_bytes()
text = source.decode('utf-8')
if sys.argv[2].startswith('request-logs-physical-v1'):
    text = pattern.sub(lambda m: '_' + m.group(0), text)
if Path(sys.argv[1]).name == '708_session_bodies_s1a.sql':
    # ColumnarScan rejects even zero-row UPDATE. Preserve the original UPDATE
    # for partitions with candidates; only avoid provably empty work. The lock
    # excludes concurrent DML between the predicate check and the original DML.
    anchor = """    LOOP
        EXECUTE format(
            'UPDATE public.%I SET kind = %L WHERE turn_no > 0 AND kind = %L',"""
    replacement = """    LOOP
        EXECUTE format('LOCK TABLE public.%I IN SHARE ROW EXCLUSIVE MODE', part.partition_name);
        EXECUTE format('SELECT EXISTS (SELECT 1 FROM public.%I WHERE turn_no > 0 AND kind = %L)',
            part.partition_name, 'final_full') INTO part_needs_backfill;
        IF NOT part_needs_backfill THEN CONTINUE; END IF;
        EXECUTE format(
            'UPDATE public.%I SET kind = %L WHERE turn_no > 0 AND kind = %L',"""
    declaration = '    part RECORD;\n'
    if text.count(anchor) != 1 or text.count(declaration) != 1:
        raise SystemExit('708 runtime adaptation: historical anchors drifted; review required')
    text = text.replace(declaration, declaration + '    part_needs_backfill boolean;\n', 1)
    text = text.replace(anchor, replacement, 1)
if Path(sys.argv[1]).name == '811_partition_bounds_shanghai_midnight_repair.sql' and sys.argv[2].startswith('request-logs-physical-v1'):
    # Children intentionally keep old names. 811 derives the parent from a
    # backup child's name, so token replacement cannot see that runtime value.
    # Map ONLY its INSERT target, never the next-month child existence probe.
    derived = """regexp_replace(regexp_replace(r.bak, '_bounds_repair_bak$', ''),
                                      '_[0-9]{4}_[0-9]{2}$', '')"""
    anchor = derived + ', r.bak);'
    replacement = "CASE " + derived + " WHEN 'request' || '_logs' THEN '_request_logs' ELSE " + derived + " END, r.bak);"
    if text.count(anchor) != 1:
        raise SystemExit('811 runtime adaptation: historical anchor drifted; review required')
    text = text.replace(anchor, replacement, 1)
sys.stdout.buffer.write(text.encode('utf-8'))
PY
}
prepare_runtime_sql() {
  local state
  state="$(request_logs_generation)"
  case "$state" in
    legacy) runtime_adaptation=none ;;
    renamed) runtime_adaptation=request-logs-physical-v1 ;;
    *) printf 'error: request_logs family generation is %s; resolve manually (no rename-back)\n' "$state" >&2; return 4 ;;
  esac
  if [[ "$(basename "$1")" == 860_rename_request_logs_family_pending_delete.sql ]]; then
    runtime_adaptation=none
  elif [[ "$(basename "$1")" == 708_session_bodies_s1a.sql ]]; then
    runtime_adaptation="${runtime_adaptation}+708-empty-backfill-v1"
  elif [[ "$(basename "$1")" == 811_partition_bounds_shanghai_midnight_repair.sql && "$runtime_adaptation" != none ]]; then
    runtime_adaptation="${runtime_adaptation}+811-derived-parent-v1"
  fi
}
psql_file() {
  prepare_runtime_sql "$1"
  # Track delivered bytes separately; never put the adapted hash in the source
  # content ledger. Existing source-matched markers retain their skip semantics;
  # NULL execution provenance honestly means the old delivery is unverified.
  if command -v sha256sum >/dev/null 2>&1; then
    execution_sha="$(request_logs_sql "$1" | sha256sum | cut -d' ' -f1)"
  else
    execution_sha="$(request_logs_sql "$1" | shasum -a 256 | cut -d' ' -f1)"
  fi
  printf 'runtime SQL: %s (source %.12s, execution %.12s)\n' "$runtime_adaptation" "$(sha256_file "$1")" "$execution_sha"
  request_logs_sql "$1" | psql_stream
}
# Detect ambiguity before any runner-owned ledger/bootstrap mutation.
prepare_runtime_sql "$ROOT_DIR/sql/migrations/startup/860_rename_request_logs_family_pending_delete.sql"

# Do not mutate a database whose required base relation is absent. In
# particular, never rename/drop a same-named table from another product.
#
# 2026-09-07: shared PG instances (llm-gateway-pg with memora/kxmemory as
# sibling products) routinely reach this gate with public.session_summaries
# ABSENT — neither the gateway snapshot (skipped because the DB already
# holds 700+ sibling tables) nor memora (which only overwrites the table
# when it exists with a minimal shape) creates it. Instead of refusing,
# bootstrap the canonical table via the dedicated 677 migration and let the
# rest of the sequence proceed. After bootstrap the gate re-classifies the
# state as 'canonical' so downstream migrations see a stable relation.
base_state=$(psql_query "
SELECT CASE
  WHEN to_regclass('public.session_summaries') IS NULL THEN 'missing'
  WHEN EXISTS (
    SELECT 1 FROM information_schema.columns
    WHERE table_schema='public' AND table_name='session_summaries'
      AND column_name='session_id'
  ) AND NOT EXISTS (
    SELECT 1 FROM information_schema.columns
    WHERE table_schema='public' AND table_name='session_summaries'
      AND column_name='session_key'
  ) THEN 'reconcile'
  ELSE 'canonical'
END")
if [[ "$base_state" == missing ]]; then
  printf 'database schema state: missing (public.session_summaries absent; will bootstrap via 677)\n'
else
  printf 'database schema state: %s\n' "$base_state"
fi

sequence_name="session-summary-and-integrity-2026-09"
# deploy-local.sh already serializes deployments with its build lock. Markers
# are recorded PER FILE ("<sequence>:<basename>") so appending a new migration
# to an already-applied sequence still runs it — a single sequence-wide marker
# silently skipped 656 after it was added to the list (2026-09-05 PG log audit:
# ensure/promote auto_route_selections functions missing on every boot). Each
# underlying migration is idempotent, so re-running is safe.
sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | cut -d' ' -f1
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | cut -d' ' -f1
  else
    printf 'error: no sha256sum/shasum available for content fingerprinting\n' >&2
    exit 1
  fi
}

# ── 迁移版本键提取（★ 与安装器 `dbinit.migrationVersionOf` **严格同口径** ★）──
# ★★ 口径来源（★ installer/internal/dbinit/runner.go:2787 ★★）：
#     idx := strings.Index(base, "_"); v, err := strconv.Atoi(base[:idx])
#     ⇒ ★ **纯数字前缀才成立**；★ 字母后缀件（"983b_"、"361b_"、"999a_"）⇒
#       Atoi 失败 ⇒ **无版本键** ⇒ ★★ **不折叠回主号** ★★
# ★★ **为什么「不折叠」是硬要求（★ 仓内既有实测结论 ★★）★★：
#     installer/internal/dbinit/migration_version_identity_test.go 与
#     installer/internal/upgrader/migration_order_suffix_test.go 都明写：
#     「台账跳过口径**必须不折叠** ⇒ 折叠后 983b 会去查台账 '983' ⇒ 而 '983'
#       行是 request_metrics 建表件写的 ⇒ 983b 被**假跳过** ⇒ 补列件永不落地」
#     ⇒ ★★ 本函数**曾经**写成 `^([0-9]+)[a-z]?_`（折叠）⇒ ★ 与安装器口径相反
#       ⇒ 本轮已订正（★ 见 AGENTS.md L121 轮块 ★）
# ★★ 前导零按 Atoi 归一（"00001_x.sql" ⇒ "1"）★★：安装器用 %d 写台账 ⇒
#     台账里存的是归一后的十进制 ⇒ 推断查询必须用同一形态才查得到。
extract_migration_version() {
  local filename="$1" prefix
  prefix="${filename%%_*}"
  # ★ 纯数字前缀才成立（Atoi 可解析）⇒ 字母后缀件返回空串（★ 不折叠 ★）
  [[ "$prefix" =~ ^[0-9]+$ ]] || { printf ''; return 0; }
  # ★ 归一（去前导零）★："00001" ⇒ "1"（★ 与安装器写台账的形态一致 ★）
  printf '%s' "$((10#$prefix))"
}

# ── 版本键冲突计数（★ 推断「安装器台账已应用」的**唯一性前提** ★）──────────
# ★ 为什么要这道闸：★ schema_migrations.version 是 **text**、**一行只能属于一个
#   version** ⇒ ★ 若投递面里有两个文件共用同一个版本键 ⇒ 台账那一行**无法证明**
#   是哪一个文件写的 ⇒ ★★ 用它推断「本文件已被应用」＝**假跳过** ⇒ 产物永不落地 ★★
# ★ 用法：migration_version_conflict_count "<version>" <basename...>
#   ⇒ 打印同键的**不同文件**数（★ 1 ⇒ 键在本投递面内唯一 ⇒ 推断成立 ★；
#     ★ ≥2 ⇒ 拒绝推断 ★）
# ★ 实测（★ 2026-11-26 L121 轮 ★）：★ 投递面 369 条内部 = 0 组冲突；
#   ★ 投递面 ∪ 安装器清单（407 条）= 0 组冲突 ⇒ ★ 当前唯一性成立 ★★
#   ⇒ 但这是**实测读数、不是恒真** ⇒ ⇒ 运行时必须每次现查、★ 不能写死 ★
#
# ★★ 2026-11-26 12h 审计轮订正（★ **计数口径** ★）：★★
#   原实现按**数组条目**计数 ⇒ 而投递面 files=() 里**同一个文件被登记了两次**
#   （800_provider_endpoint_protocols.sql / 856_usage_ledger_ts_cover_agg_idx.sql
#   —— 两处都是不同轮次的**重复登记**，不是两个不同文件）⇒ 该版本的「同键文件数」
#   被算成 2 ⇒ ★ 唯一性闸对这两个版本**误判为冲突** ⇒ 方案A 的推断被**误关**
#   ⇒ 这两个文件在历史库上会被**重放**（而不是被识别为「安装器已应用」）。
#   ⇒ ★⇒ 闸要问的是「**几个不同的文件**共用这个版本键」⇒ ⇒ **按不同文件计数** ★
#   ⇒ ★ 这与仓内**唯一真源**的口径一致：scripts/lib/deploy-surface.sh 的
#     deploy_surface_extract **本来就去重**（★ 「去重且保留首次位置」★）⇒
#     ★ 本函数若不按不同文件计数，★ **同一口径就分叉成了两份** ★（★ 仓内既有教训 ★）。
migration_version_conflict_count() {
  local version="$1" base count=0 seen=" "
  shift
  for base in "$@"; do
    [[ "$(extract_migration_version "$base")" == "$version" ]] || continue
    # ★ 同一 basename 只计一次（★ 「几个不同的文件」而不是「几个条目」★）
    case "$seen" in
      *" $base "*) continue ;;
    esac
    seen="$seen$base "
    count=$((count + 1))
  done
  printf '%s' "$count"
}

# Fixed order: 655 restores the canonical session_summaries columns; 560
# supplies the tenant uniqueness guard; 572 must replace the bounded token
# ratio before 563 performs its backfill; 563/564 then restore the hot trigger
# and safe aggregate backfill; 644/645 finish the independent repairs; 650
# adds the treatment-attribution columns that 656's promote/ensure functions
# and all-view require on the parent; 656 creates the auto_route_selections
# hot heap (no db.go ensure covers it).
#
# 2026-09-05 migration-completion audit (P1): 651/652/653/654 had no Go
# ensure equivalent in db/db.go and were not covered by any track on
# upgraded deployments (only the installer's fresh-install path ran them,
# installer/internal/dbinit/runner.go). 647 and 649 do have Go equivalents
# (db.ensureGoalClientSignalSchema at db/db.go:350 and
# db.ensureRoutingAnalyticsMaterializedViews + routingAnalyticsMVSQL at
# db/db.go:1081/937 respectively), so they stay out of this list.
# 651 (_request_logs_hot contract columns + minute-aggregator index),
# 652 (system_monitor_fallback_queue table) and 653/654
# (archive_credential_model_index canonical tuple + DETACH/DROP rewrite)
# are mutually independent of the session_summaries/auto_route_selections
# chain above, so they append safely after 656. 653 precedes 654 because
# 654 supersedes 653's DELETE-based function body with the columnar-safe
# DETACH PARTITION + DROP path (matching the installer's runner order);
# all four are idempotent (IF NOT EXISTS / DROP FUNCTION IF EXISTS +
# CREATE OR REPLACE).
#
# 2026-09-05 PG log audit (deploy gap): V371 (deploy/sql/migrations —
# supplier_errors_hot + monthly columnar partitions + promote/ensure
# functions + unified view + supplier_error_stats) and the
# credential_model_weekly_peak unique bucket index were shipped as repo
# files but no deployment track applied them on upgraded databases, so the
# gateway logged 42P01/42883 on every insert / rollup / partition cron
# (supplier_errors family) and 42P10 on the weekly peak rollup
# (ON CONFLICT target missing). Both are idempotent and safe to re-run;
# they append after 654 like the other independent repairs.
#
# 2026-09-05 evening audit (22003 numeric field overflow): the sequence
# order runs 572 (token-ratio fix) BEFORE 563, but both CREATE OR REPLACE
# the same update_session_summary() — 563's older body re-clobbered the
# fix one second after 572 applied, so every ≥10K-token request failed its
# request-log persist with 22003 (insert + RowsAffected==0 update
# fallback). 661 re-asserts the fixed body AFTER 563 and validates the
# function source; 563's file was also corrected for fresh installs.
# (2026-09-05 evening renumber: the first-cut 657/658 prefixes collided
# with origin/main's 657_durable_llm_tasks / 658_auto_route_structured_features,
# so the weekly-peak repair moved to 660 and the reassert to 661.)
files=(
  # ── 2026-10-16 通道缺口审计（admin 端点 500 + 写侧故障）─────────────────
  #
  # 缺口性质：下面四个 startup 文件**已**登记在 installer's
  # sql/schema/installed_startup_migrations.tsv（456→index 6、351→index 8、
  # 629→index 84、632→index 87），但**从未**进入本通道的 files=()，
  # 所以部署库上它们一个对象都没有。逐 API 扫描 416 个 admin 端点得到 12 个
  # 500，其中 7 个由本块解释，证据见 docs/db-changelog.md 的同名小节。
  #
  # 为什么本块排在数组**最前**：四条迁移各自自包含（无外键、无跨表 JOIN、
  # 无依赖本通道其它文件创建的表），且全部幂等（CREATE TABLE/INDEX/POLICY
  # IF NOT EXISTS、DROP POLICY IF EXISTS + CREATE、ADD COLUMN IF NOT EXISTS）。
  # 放在最前既不改动既有 677→655→… 的依赖顺序，也让这批修复先于任何会读
  # public.sessions / session_turns 的后续文件落地。
  #
  # 456（7 端点共用）：public.sessions 的整组显示列（title/summary/
  # summary_model/summary_generated_at/summary_quality/last_full_*）。
  #   缺它时 admin/turns_sessions.go:152 的 s.title 与
  #   admin/annotation_handler.go:706 的 sc.title 报 42703；
  #   **更严重的是写侧** —— internal/titlestore/store.go:268/333 每次标题提交
  #   都 UPDATE public.sessions SET title=…，该列不存在时整条提交路径报错。
  # 351（session-clusters 端点）：session_clusters / session_cluster_members
  #   等聚类表 + pgvector 维度列，admin/session_clusters_handler.go:97/130/163
  #   读它们，缺失即 42P01。
  # 629/632（attachments/cleanup/execute）：audit_attachments_cleanup 与
  #   audit_attachments_filesystem_cleanup，admin/data_lifecycle_attachments.go:499
  #   的 INSERT 目标，缺失即 42P01。
  #
  # ★ 排除项（**不要**照抄登记）：315 / 364 无法登记，原因是文件自身与
  #   sql/schema/01-schema.sql 对同一张表给出互斥定义，且非幂等：
  #   - sql/schema/01-schema.sql:11398 把 prompt_injection_detections.risk_level
  #     定为 integer + CHECK(1..10)，315:135 把它定为 VARCHAR(20)；
  #   - 315 的 CREATE TABLE IF NOT EXISTS 在基线已建表时**整段跳过**，于是
  #     detection_score / matched_rules / matched_rules_count 永远不会被加上，
  #     而 364 的 prompt_injection_stats_enhanced 视图正是按这些列建的；
  #   - 315 的 4 个 CREATE INDEX 与 4 个 CREATE POLICY 均无 IF NOT EXISTS，
  #     316 基线已建的库上直接 42P07/42710 中断；
  #   - 315 自己的 prompt_injection_stats_today 视图按 risk_level='critical'
  #     过滤，在 integer 列上 22P02。
  #   本通道用 psql -v ON_ERROR_STOP=1 流式执行，登记 315 会**中断整条腿**并让
  #   台账停在它之前的文件上。需单独一条编号更高的增量迁移解决基线冲突，
  #   不在本轮范围。详见 docs/db-changelog.md「通道缺口审计」小节。
  "$ROOT_DIR/sql/migrations/startup/456_session_v2_display_columns.sql"
  "$ROOT_DIR/sql/migrations/startup/351_session_analytics_tables.sql"
  "$ROOT_DIR/sql/migrations/startup/629_audit_attachments_cleanup.sql"
  "$ROOT_DIR/sql/migrations/startup/632_audit_attachments_filesystem_cleanup.sql"
  # 567（2026-10-16，与上面同族的第二层缺口）：session_analysis_metadata。
  # admin/session_meta_view.go:90 的 sessionAnalysisJoinSQL 用 LEFT JOIN LATERAL
  # 读它，而 admin/turns_sessions.go:173 把该 LATERAL 拼进列表主查询，所以缺它
  # 时 /api/admin/turns/sessions 是 42P01。
  #
  # 归到本块的理由：它与 456 是**同一次修复暴露出的两层缺口**——456 落地后
  # turns/sessions 的第一个缺失对象消失，第二个（567 的表）才浮上来。两者都是
  # 「文件存在 + 已登记在 installed_startup_migrations.tsv + 从未进入通道」。
  # 567 自包含（DO 块内 information_schema 守卫、无外键、无跨表依赖）且幂等。
  "$ROOT_DIR/sql/migrations/startup/567_session_analysis_metadata.sql"
  # 470/472（2026-10-16，同一缺口族的第三个实例）：cache_metrics 族。
  # 470 建分区父表 + 两个聚合索引 + 两枚 CHECK，472 建 default 与 2026_08/2026_09
  # 月分区并补分区级索引。admin/cache_metrics_handler.go:69/97/198 的三个查询
  # （/api/admin/cache-metrics/{summary,timeline,top-layers}）都读它，父表缺失
  # 时一律 42P01 —— 端点返回 "query failed"。
  # 两条同样已登记在 installed_startup_migrations.tsv（index 4 / index 5）却从未
  # 进入通道。两条都用 pg_tables / pg_inherits 存在性守卫包住，幂等；
  # **470 必须排在 472 之前**（472 要 PARTITION OF 一个已存在的父表）。
  "$ROOT_DIR/sql/migrations/startup/470_cache_metrics.sql"
  "$ROOT_DIR/sql/migrations/startup/472_cache_metrics_partitions.sql"
  # 2026-09-07 deploy-gap audit (P0): on shared PG instances where neither
  # the gateway snapshot nor memora created public.session_summaries, the
  # base_state=='missing' gate previously refused the whole sequence. 677
  # bootstraps the canonical table with CREATE TABLE IF NOT EXISTS (no-op
  # when memora already covers it) and MUST run before 655, which is the
  # first migration that ALTERs the table — otherwise 655 fails with
  # 'relation public.session_summaries does not exist' and the deploy aborts
  # before any of the integrity / hot-heap / treatment-attribution chain
  # below gets a chance to run. Idempotent; safe to re-run.
  "$ROOT_DIR/sql/migrations/startup/677_session_summaries_canonical_bootstrap.sql"
  "$ROOT_DIR/sql/migrations/startup/655_session_summaries_schema_reconcile.sql"
  "$ROOT_DIR/sql/migrations/startup/560_session_summaries_tenant_uniqueness.sql"
  "$ROOT_DIR/sql/migrations/startup/572_session_summary_large_token_ratio.sql"
  "$ROOT_DIR/sql/migrations/startup/606_session_summaries_agent_expert_tags.sql"
  "$ROOT_DIR/sql/migrations/startup/563_session_summary_trigger_on_hot.sql"
  "$ROOT_DIR/sql/migrations/startup/564_session_summary_backfill_safe.sql"
  # 2026-10-12 host-first PG/gateway log audit: 357/358 (session analytics
  # aggregation MVs + session_ownership) and 394 (request_stats_minute family
  # + the single rollup-cursor seed row) were never registered, so fresh
  # host-first databases miss every MV in the refresh worker's list (logged
  # hourly as "materialized view does not exist, skipping refresh") and the
  # stats minute rollup dead-loops: the cursor table has no row, QueryRow
  # returns ErrNoRows and the worker warns + returns every tick. All three
  # are idempotent (CREATE MATERIALIZED VIEW IF NOT EXISTS / ON CONFLICT
  # DO NOTHING); 357 precedes 358 (session_owner_stats reads its shapes).
  #
  # 2026-10-16: 683b must run BEFORE 357, not after it. 357 does
  #   LEFT JOIN session_dim sd ON ss.session_key = sd.gw_session_id ...
  # but session_dim is absent from the baseline schema (01-schema.sql has zero
  # CREATE TABLE for it) — it is created only by 350 / 683b / 805, and 350 is
  # deliberately NOT in this leg (it drops update_session_summary(), which 563
  # has already wired a trigger to — see 683b's header). So on any database
  # built from the baseline rather than carried forward from an older install,
  # 357 aborted with
  #   ERROR:  relation "session_dim" does not exist
  # and, because the ledger stops advancing on the first failure, every later
  # file in the leg was blocked behind it. 683b is the minimal, self-contained
  # creator (CREATE TABLE/INDEX IF NOT EXISTS plus an RLS block guarded on
  # policy absence) and depends on nothing 357 or 358 do, so ordering it first
  # is safe and is the same fix 683b already performed for 683.
  "$ROOT_DIR/sql/migrations/startup/683b_session_dim_table_prelude.sql"
  "$ROOT_DIR/sql/migrations/startup/357_session_analytics_aggregation_views.sql"
  "$ROOT_DIR/sql/migrations/startup/358_session_ownership.sql"
  # 2026-10-12: 855 puts a 30-day window on the three session-analytics MVs.
  # Measured on 154 production: the trio rewrites ~169.3 MB of WAL per cycle,
  # 62%~75% of cluster-wide WAL, and the driver is output group count — the
  # task dimension carries 104,299 long-tail historical task_ids while only
  # 1,832 combinations saw activity in the last 30 days. Windowing collapses
  # that to 1,832 (-98.2%) for ~8% CPU. Must run after 357 (creates the views)
  # and 358 (session_dim, the join target); the views are dropped and rebuilt,
  # so the unique indexes REFRESH CONCURRENTLY needs are recreated here too.
  "$ROOT_DIR/sql/migrations/startup/855_session_analytics_time_window.sql"
  # 859（2026-10-13 Vapeur 全量测试轮；原编号 857 与并行会话的 analyze_columnar_staleness_gate 撞车改号）：收窄 316 播种的 pii_patterns.phone_intl
  # ——原正则把算术式 `+100` 当国际电话在输出侧遮成 [REDACTED:phone]（tool 参数
  # 被改坏的实测现场：`（23*47[REDACTED:phone])/3`）。被叫号码下限 1 位 → 7 位
  # （E.164 现实区间）。与 851 同族：UPDATE 存活幂等重放，全通道必须应用。
  # 856（2026-10-13，b3cbd3462 提交时漏登记，本轮补齐五点同步的另一腿）：
  # usage_ledger(+hot) 时间窗聚合覆盖索引（/api/usage/summary 5s 预算超时修复）。
  "$ROOT_DIR/sql/migrations/startup/856_usage_ledger_ts_cover_agg_idx.sql"
  "$ROOT_DIR/sql/migrations/startup/859_tighten_pii_phone_intl_regex.sql"
  # 860（2026-10-14 S4 退役轮）：request_logs 族 `_` 前缀改名（待删除标志）。
  # 静态可解析的 EXECUTE 字面量改名（liveRelations 文本重放依赖此形态）+
  # 26 个 plpgsql 函数体改写 + 幂等守卫。视图按 OID 跟随，不需重建。
  "$ROOT_DIR/sql/migrations/startup/860_rename_request_logs_family_pending_delete.sql"
  # 861（2026-10-14）：重建 candidate_failure_logs_with_current_month 吸收
  # session_id 列（SELECT * 视图不跟随后续 ALTER；42703 修复）。
  # 2026-10-16: 392 moved up here from below 532. It creates
  # candidate_failure_logs_hot (the base candidate_failure_logs IS in the
  # baseline schema, the hot sibling is not), and 861 reads that hot table — so
  # on a database built from the baseline the sequence aborted at 861 with
  #   ERROR:  relation "candidate_failure_logs_hot" does not exist
  # and the ledger stopped advancing, blocking every later file. 392 is
  # idempotent (23x on live databases) and depends on nothing earlier in this
  # leg: the only relation it reads is the baseline one. It still precedes
  # 694/698/705, which its own promote/ensure function bodies must be clobbered
  # by, so the intentional_function_chains ordering is preserved.
  "$ROOT_DIR/sql/migrations/startup/392_candidate_failure_logs_monthly_partition.sql"
  # 862（2026-10-14）：session_turns / _request_logs 两分区父表无谓词 (ts)
  # 前导索引（canonical 视图窗口臂 + V1FreezeCutoffSQL 母表臂；842/846/858
  # 普通父表级联先例）。request_logs 腿引用 860 后的 `_` 前缀名。
  "$ROOT_DIR/sql/migrations/startup/862_partition_family_leading_ts_idx.sql"
  # ── 2026-10-21（R74）：sql/migrations/domain/032 从本通道**退役** ──────────
  #
  # 退役理由（生产实测，不是推断）：
  #   · 032 建 `session_tenant_binding` + `update_session_tenant_binding()`
  #     触发器函数；触发器挂在 **v1 `request_logs`** 上，是那张表**唯一**的
  #     写入者。v1 族真删（迁移 890）后触发器随表消失 ⇒ 表永远不会再被写入
  #     ⇒ 这张表就是 v1 族的**侧效应垃圾**。
  #   · 它在生产 252 上**从来没建过**：部署台账
  #     `gateway_db_revision_sequences` 里没有 032 的记录（同一张表里
  #     860/862/864 也没有 —— 那批是 installer 跑的，不是本通道），
  #     `to_regclass('public.session_tenant_binding')` = NULL
  #     ⇒ `/api/admin/session-crosstalk` 长期 **HTTP 500（42P01）**。
  #   · **更要紧的是：它现在必然失败** —— 032:80 的
  #     `DROP TRIGGER IF EXISTS … ON request_logs` 会被本通道的 token 机制
  #     改写成 `_request_logs`，而该表已被 890 DROP ⇒ 42P01 ⇒ 在
  #     `set -euo pipefail` + `ON_ERROR_STOP=1` 下**整条迁移腿就此中断**
  #     ⇒ 032 之后的每一条迁移都不会被投递。
  #
  # ⇒ 因此**不能靠「把它跑通」来解决**：那张表一旦建成也是**永远为空**
  #   （唯一写入者已随 v1 一起消失）⇒ 端点会静默返回 0 条串话
  #   ⇒ 对一个安全控制来说，「静默失效」比「显式 500」更危险。
  # ⇒ 正确形态 = **端点换源**：`/api/admin/session-crosstalk` 改为从会话族
  #   `session_turns`（每行带 session_id + tenant_id）**派生**「同一 session
  #   出现在多个 tenant 下」⇒ 零 DDL、零迁移，且真的在检测。
  #   判据见 admin/admin_500_channel_gap_realdb_test.go 的
  #   TestCrosstalkEndpointIsSourcedFromSessionFamily（静态，CI 可跑）。
  #
  # ⚠ 文件本身保留在 sql/migrations/domain/032_session_tenant_binding.sql：
  #   历史字节不可变（sha256 登记在 docs/db-changelog.md），且它是
  #   「032 建过什么」的唯一凭证。**本通道不再投递它。**
  # 864（2026-10-15）：model_aliases 裸列 (raw_name, canonical_id) WHERE active
  # 部分索引 —— S3 波 3 alias 链（raw_name = lower(外列)）在全部生产读点
  # 无法用 lower(raw_name) 表达式索引与 uq 第二列，CMI rollup 68/h 被 30s
  # 击杀（2026-10-15 252 审计轮实测）。2,744 行构建毫秒级。
  "$ROOT_DIR/sql/migrations/startup/864_model_aliases_bare_raw_name_active_idx.sql"
  "$ROOT_DIR/sql/migrations/startup/866_sanitize_rule_management.sql"
  # 867（2026-10-16）：session_summaries (last_request_at DESC, session_key DESC)
  # WHERE last_request_at IS NOT NULL —— 在线会话超管路径（无 tenant_id 等值）
  # 的承重索引。生产大表须先 CONCURRENTLY 同名预建；本文件判存在后整段跳过。
  "$ROOT_DIR/sql/migrations/startup/867_session_summaries_last_request_at_idx.sql"
  # 868（2026-10-16）：凭据×模型级通讯模式，默认 both；Vapeur Claude
  # 精确限定 non_stream_only，路由可按请求 stream 标志过滤候选。
  "$ROOT_DIR/sql/migrations/startup/868_credential_model_stream_mode.sql"
  "$ROOT_DIR/sql/migrations/startup/394_request_stats_minute.sql"
  # 2026-10-12 host-first PG/gateway log audit: the candidate-binding scope
  # revision chain (541 raw_model table → 569 canonical table + cmb triggers →
  # 571 priority_hash → 578 filter-disabled reconciliation) was never
  # registered. admin/routing.go queries both tables by name, so mirror-lineage
  # databases logged 42P01 continuously (438 hits within minutes on the local
  # host). 571/578 carry their own fail-fast guards requiring 569/541; all are
  # idempotent (IF NOT EXISTS / DROP+CREATE TRIGGER / guarded DO blocks).
  "$ROOT_DIR/sql/migrations/startup/541_candidate_binding_scope_revision.sql"
  "$ROOT_DIR/sql/migrations/startup/569_candidate_binding_scope_revision_canonical.sql"
  "$ROOT_DIR/sql/migrations/startup/571_candidate_binding_scope_revision_canonical_priority_hash.sql"
  "$ROOT_DIR/sql/migrations/startup/578_candidate_binding_scope_filter_disabled.sql"
  # 2026-10-12 host-first PG/gateway log audit: 543 (streaming observability's
  # discard_events on _request_logs{,_hot}, 4x IF NOT EXISTS) was never
  # registered. Must precede 695: its promote column list selects
  # discard_events, so every promote_request_logs_hot_to_partition cycle
  # died with 42703 on hosts where 543 never ran.
  "$ROOT_DIR/sql/migrations/startup/543_request_logs_discard_events.sql"
  # 2026-10-12 host-first PG/gateway log audit: the provider-error aggregation
  # chain was never registered. 617 aligns candidate_failure_logs{,_hot} with
  # the writer's session_id/per_attempt_latency_ms columns (803's own header
  # names it as a dependency; without it 627's unified view dies on 42703
  # because 392's CREATE TABLE predates both columns). 622 seeds
  # provider_error_aggregator_state (42P01 on every aggregator tick) plus the
  # hot aggregation_id column and its sequence; 627 adds the parent column,
  # creates the candidate_failure_logs_unified view the runtime actually reads
  # (bg/provider_error_aggregator.go) and seeds the watermark; 628 rewrites
  # the promote so partitioned rows carry real aggregation_ids. 617 must
  # precede 627 (its view selects those columns); 627/628 must precede 644
  # (its section D re-creates the same view when present) and 639/698/803,
  # which also reference the view/column. All idempotent.
  "$ROOT_DIR/sql/migrations/startup/617_candidate_failure_logs_hot_contract.sql"
  "$ROOT_DIR/sql/migrations/startup/622_provider_error_aggregator_state.sql"
  # Fresh 392 hot shape lacks the two diagnosis columns explicitly selected
  # by 627. 803's header names this prerequisite; run it before that view.
  "$ROOT_DIR/sql/migrations/startup/803_candidate_failure_logs_hot_column_reconcile.sql"
  "$ROOT_DIR/sql/migrations/startup/627_candidate_failure_logs_aggregation_id_unified.sql"
  "$ROOT_DIR/sql/migrations/startup/628_candidate_failure_logs_promote_atomic_v3.sql"
  "$ROOT_DIR/sql/migrations/startup/644_tuning_views_selfcheck_and_candidate_failure_cache.sql"
  "$ROOT_DIR/sql/migrations/startup/645_session_bodies_hot_request_unique_repair.sql"
  # 2026-10-10 host-first deploy: 650/656 ALTER public.auto_route_selections,
  # which on a normal host is created by the gateway's own ensure chain during
  # startup. On a docker-less host-first deploy the sequence runs BEFORE that
  # chain has ever booted, so the table did not exist yet and 650 aborted with
  # 42P01 'relation public.auto_route_selections does not exist'. 478 is the
  # migration that creates it; it is idempotent (DO block guarded by an
  # existence check plus 6x IF NOT EXISTS) and must run before 650.
  "$ROOT_DIR/sql/migrations/startup/478_auto_route_affinity.sql"
  "$ROOT_DIR/sql/migrations/startup/650_auto_route_selection_treatment_attribution.sql"
  "$ROOT_DIR/sql/migrations/startup/656_auto_route_selections_hot.sql"
  # 2026-09-06 deploy-gap audit: 658 (structured feature columns on the
  # auto_route_selections PARENT) has only its hot-table half mirrored by the
  # Go ensure (db.ensureAutoRouteSelectionsHotSchema adds columns to _hot, then
  # builds auto_route_selections_all referencing the parent's 658 columns), so
  # on upgraded databases every boot fails 42703 (detected_language) and the
  # deploy aborts at gateway migrate. Must run after 656 (hot heap + the
  # promote function it redefines) and before the Go ensure chain.
  "$ROOT_DIR/sql/migrations/startup/658_auto_route_structured_features.sql"
  "$ROOT_DIR/sql/migrations/startup/659_legacy_promote_atomic_cte.sql"
  "$ROOT_DIR/sql/migrations/startup/651_provider_quality_hot_rollup.sql"
  "$ROOT_DIR/sql/migrations/startup/652_system_monitor_fallback_queue.sql"
  "$ROOT_DIR/sql/migrations/startup/653_archive_credential_model_index_canonical_return.sql"
  "$ROOT_DIR/sql/migrations/startup/654_archive_credential_model_index_detach_drop.sql"
  "$ROOT_DIR/sql/migrations/startup/660_credential_model_weekly_peak_unique.sql"
  "$ROOT_DIR/sql/migrations/startup/661_session_summary_token_ratio_reassert.sql"
  # 2026-10-10 host-first deploy: same class of gap as 478 above. 664 dedups
  # provider_error_details on a fingerprint that includes credential_id, but
  # that column is added by 639 (migration 435 creates the table without it).
  # On a host where the Go ensure chain has not booted yet, 664 aborted with
  # 42703 'column "credential_id" does not exist'. 639 is idempotent (6x
  # IF [NOT] EXISTS guards) and must run before 664.
  #
  # 620 is 639's own prerequisite: it adds provider_error_details
  # .aggregation_bucket, which 639's duplicate-detection guard groups by.
  # Registering 639 alone aborted with 42703 on that column instead, so both
  # are needed, in this order.
  "$ROOT_DIR/sql/migrations/startup/620_provider_error_details_tenant_scope.sql"
  "$ROOT_DIR/sql/migrations/startup/639_provider_error_details_credential.sql"
  # 2026-09-06 PG log audit: bg/feature_stats_worker.go computes daily feature
  # distributions and dedup rates for AUTO route ML training quality monitoring,
  # but 662 (feature_distribution_stats + dedup_stats tables) had no deployment
  # track and was missing on upgraded databases, causing 42P01 on every hourly
  # worker tick. Must run before the bg worker starts.
  "$ROOT_DIR/sql/migrations/startup/662_feature_distribution_stats.sql"
  "$ROOT_DIR/sql/migrations/startup/663_training_export.sql"
  "$ROOT_DIR/sql/migrations/startup/664_provider_error_details_agg_key_dedup.sql"
  # 2026-09-07 24h-audit P0 adjudication: 665 is RETIRED from this track.
  # It was written against the pre-664 world (639/V368 9-part fingerprint)
  # and rebuilds the index WITH LEFT(error_message,200), while 664 (E-#3)
  # plus the current Go upsert (bg/provider_error_aggregator.go) use the
  # 8-part shape — running 665 after 664 makes every aggregator tick fail
  # 42P10 and provider_error_details stops updating. 681 (appended below)
  # converges databases that already ran 665 back to the 8-part shape.
  # The 665 file itself stays in the repo untouched (checksum ledgers of
  # databases that already applied it keep validating).
  # 2026-09-06 PG log audit: external orchestration services and statistics
  # collectors attempt to INSERT into orchestration_runtime_instances and
  # llm_hourly_stats, but these tables were never deployed (42P01 errors every
  # 30s). Create them to support external integrations; the gateway itself does
  # not write to these tables. The llm_hourly_stats hour column accepts only
  # properly formatted TIMESTAMPTZ (YYYY-MM-DD HH:00:00+00); callers sending
  # truncated formats like "2026-09-06T01" will fail (22007 invalid timestamp).
  "$ROOT_DIR/sql/migrations/startup/666_orchestration_and_stats_tables.sql"
  # 2026-09-06 PG log audit follow-up: external redclaw services send truncated
  # timestamps like "2026-09-05T23" to llm_hourly_stats causing 22007 errors
  # every hour. 665 provides 3 compatibility layers: (1) normalize_hour_timestamp()
  # function to parse flexible formats, (2) upsert_llm_hourly_stats() stored
  # procedure for safe insertion, (3) llm_hourly_stats_flexible view with INSTEAD
  # OF trigger for zero-code-change compatibility. External services can choose any
  # layer; the base table stays TIMESTAMPTZ for data integrity. Query
  # llm_hourly_stats_usage_guide for integration examples.
  "$ROOT_DIR/sql/migrations/startup/667_llm_hourly_stats_timestamp_fix.sql"
  # 2026-09-06 PG log audit follow-up: 666 attempted BEFORE trigger but PG validates
  # types before triggers run. Abandoned in favor of 667.
  # 2026-09-06 PG log audit final fix: 667 clarifies that external services must
  # wrap their hour parameter in normalize_hour_timestamp() to use truncated formats.
  # The recommended pattern is:
  #   INSERT INTO llm_hourly_stats (hour, ...) VALUES (normalize_hour_timestamp($1), ...)
  #   ON CONFLICT (hour) DO UPDATE ...
  # This preserves ON CONFLICT support while accepting "2026-09-06T11" input.
  # Alternative: call upsert_llm_hourly_stats(hour_text, ...) helper function.
  "$ROOT_DIR/sql/migrations/startup/668_llm_hourly_stats_final_fix.sql"
  "$ROOT_DIR/deploy/sql/migrations/V371__supplier_errors_hot_and_stats.sql"
  # 2026-09-07 PG log audit: migration 455 已声明把 _request_logs_bodies_hot
  # 唯一索引从 (request_id, ts) 切到 (request_id),但实测库上索引仍是
  # (request_id, ts);每个 telemetry 写入触发 42P10。同时 model_offers 视图
  # 缺 priority / unavailable_recover_at 列,provider/client.go 历史 mo.priority
  # 引用与 bg/credential_recovery 冷却写入都失败 42703。
  # 编号 678:原编号 676,与远端 676_routing_opt_active_fix.sql 撞号,重编号到 678。
  "$ROOT_DIR/sql/migrations/startup/678_request_logs_bodies_hot_unique_repair_and_model_offers_columns.sql"
  # 2026-09-07 24h-audit (P0 deploy-gap): 669~676 were missing from this
  # track entirely while their Go code is already on hot paths — annotation
  # pages (training_human_annotations, 669/673/674), routing optimizer
  # (routing_optimization_*, 670/676) and local-provider title/summary
  # routing (671/672/675). On upgraded databases every request through
  # those paths fails 42P01. All idempotent; numeric order; 676 is the
  # renumbered (ex-671) single-active-state fix and must stay after 670.
  "$ROOT_DIR/sql/migrations/startup/669_training_human_annotations.sql"
  "$ROOT_DIR/sql/migrations/startup/670_routing_optimization.sql"
  "$ROOT_DIR/sql/migrations/startup/671_local_provider_catalog.sql"
  "$ROOT_DIR/sql/migrations/startup/672_local_first_title_summary_routing.sql"
  "$ROOT_DIR/sql/migrations/startup/673_annotation_stats_empty_table_fix.sql"
  "$ROOT_DIR/sql/migrations/startup/674_annotation_request_id_unique.sql"
  "$ROOT_DIR/sql/migrations/startup/675_qwen38_family_vendor.sql"
  "$ROOT_DIR/sql/migrations/startup/676_routing_opt_active_fix.sql"
  # 681 converges the provider_error_details fingerprint index back to the
  # 8-part shape (664/E-#3 authoritative, matches the Go ON CONFLICT target)
  # on databases that already ran the retired 665. See the 665 note above.
  # (原编号 678，与 678_request_logs_bodies_hot_unique_repair 撞号，重编号至 681。)
  "$ROOT_DIR/sql/migrations/startup/681_provider_error_details_fingerprint_restore_8part.sql"
  # 679: at most one live local placeholder credential per provider —
  # closes ensureLocalCredential's check-then-act race (duplicate
  # placeholder credentials doubled the local concurrency budget); folds
  # existing duplicates (keeps min id) before creating the partial unique
  # index. Idempotent.
  "$ROOT_DIR/sql/migrations/startup/679_local_credential_unique.sql"
  # 2026-09-07 incident (P0): the canonical query view
  # request_logs_with_current_month was found dropped out-of-band on the
  # shared local PG (wrapper views …_without_customer_id and
  # …_without_request_class_due_at present, canonical absent), breaking every
  # /api/logs request with 42P01. 680 is a staged, purely-additive rebuild of
  # the 577+610 wrapper chain; db.ensureRequestLogsCurrentMonthView mirrors it
  # at every boot. Idempotent no-op on a healthy database.
  # 2026-10-10 host-first deploy: 680 rebuilds
  # request_logs_with_current_month with request_class / due_at selected from
  # _request_logs_hot and request_logs. Those two columns are added by 610,
  # which was never registered, so on a host where the Go ensure chain had not
  # booted the rebuild failed with 42703 'column h.request_class does not
  # exist'. 610 is idempotent (6x ADD COLUMN IF NOT EXISTS) and must run
  # before 680.
  "$ROOT_DIR/sql/migrations/startup/610_request_class_due_at.sql"
  "$ROOT_DIR/sql/migrations/startup/680_request_logs_current_month_view_bootstrap.sql"
  # 2026-09-07 网关日志审计 (42703 x 92+): 469 只给 models_canonical 加了
  # context_window_override 三列,provider_models 有同名列,但 model_offers
  # 视图从未透出 —— provider/client.go:1507 的候选查询每个请求 42703
  # "column mo.context_window_override does not exist"。682 按 678 的
  # DROP+重建+重挂触发器模式给视图追加三列。独立、幂等,顺序仅要求在 678
  # 之后(同为视图重建,后写者胜,两者追加的列互不重叠)。
  # 2026-10-10 host-first deploy: 682 rebuilds the model_offers view to expose
  # credential_model_bindings.context_window_source/_updated_at, which the
  # schema snapshot does not create. On a host where the Go ensure chain has
  # not booted yet, 682 aborted with 42703.
  #
  # Note: 523_credential_model_context_window_override.sql also adds these
  # columns, but it additionally rebuilds the model_offers view in a shape
  # that conflicts with the snapshot's (42701 "cannot change name of view
  # column raw_model_name to canonical_raw_name"), so it is NOT used here.
  # A minimal, idempotent column-only prelude is the safe prerequisite.
  "$ROOT_DIR/sql/migrations/startup/682b_model_offers_context_window_columns_prelude.sql"
  "$ROOT_DIR/sql/migrations/startup/682_model_offers_context_window_columns.sql"
  # 2026-09-07 网关日志审计 (42703 x ~19/min): internal/sessionv2mirror 的
  # session_dim upsert 引用 api_key_id/application_*/owner_*/end_user_id/
  # client_id 七列,但本库 session_dim 停留在 350 的窄形状,358 的 ALTER
  # 从未落地。683 只取 358:25-45 的列+索引段(定义完全一致) —— 不能整
  # 文件重放 358,其 update_session_summary() 体会覆盖 572|563|661 链的
  # 661 终版(clobber guard 有意维护)。幂等,独立,顺序无要求。
  # 2026-10-10 host-first deploy: 683 ALTERs session_dim, which is created by
  # 350 and widened by 358. Neither was registered, so on a host where the Go
  # ensure chain has not booted the sequence aborted with 42P01
  # 'relation "session_dim" does not exist'.
  #
  # Registering 350/358 themselves is NOT viable: 350 does
  # DROP FUNCTION update_session_summary() (needed to re-attach its trigger)
  # and that aborts with 2BP01 once 563 has already created the trigger on the
  # function — a dependency 350 cannot satisfy. 683b creates just the table
  # 683 needs, guarded and idempotent.
  #
  # 2026-10-16: 683b moved up to just before 357 — 357 also reads session_dim,
  # and on a baseline-built database it is created by neither this file's
  # neighbours nor 01-schema.sql. It is deliberately applied ONCE, at the
  # earlier position, not in both places.
  "$ROOT_DIR/sql/migrations/startup/683_session_dim_ownership_columns.sql"
  # 2026-09-07 部署后观察 (聚合器 tick 23505 间歇复现): 坏 665 残留的
  # idx_provider_error_details_tenant_fingerprint(键含 LEFT(error_message,200)、
  # 无 credential_id)与 664/E-#3 权威的 tenant_cred_fingerprint 语义打架 ——
  # 同桶不同凭据+消息样例相同时,cred 仲裁者放行的 INSERT 撞 tenant 指纹。
  # 681 只收敛了 cred 指纹;684 按守卫 DROP 残留(cred 指纹在位且为 8 段才删)。
  "$ROOT_DIR/sql/migrations/startup/684_drop_stale_provider_error_tenant_fingerprint.sql"
  # 2026-09-07 部署后观察 (22P02 x ~9/25min): task_default_routing(_audit)
  # 是 421 的 bigint 租户形状(与 388 text 形状竞争),Go 全线按 text 扫描/
  # 比较(*string、tenant_id = $2 OR 'default'),$2 被推断 bigint 后
  # pgx 传 "default" → 22P02,每个无候选请求的 alternatives 兜底查询失败。
  # 685 按守卫把两表 tenant_id 转 text,并按 388 的 '' 哨兵重建唯一索引。
  "$ROOT_DIR/sql/migrations/startup/685_task_default_routing_tenant_text.sql"
  # 2026-09-07 部署后观察 (ensure tick 42P17 每次复现): 本库
  # session_module_executions_2026_10 上界被写成 '2026-11-01 08:00:00+08'
  # (+08 字面量污染,多 8 小时),ensure 建 2026_11 必然 overlap。686 按守卫
  # DETACH+重建为正确的 00:00:00+08 上界,含 default 分区行搬回兜底。
  "$ROOT_DIR/sql/migrations/startup/686_fix_session_module_executions_2026_10_bounds.sql"
  # 2026-09-11 部署缺口审计（本机实测）：693 只进了仓库文件与 installer
  # 全新安装路径，升级库无任何通道应用它（本序列止于 686，db.go 也无 ensure
  # 镜像），新二进制的 clear_canonical / discovery upsert /
  # routing_health_checker 每个周期报 42703 column does not exist。文件幂等
  # （IF NOT EXISTS 守卫 + DO 块），db.go 侧另有 ensureProviderModelsCanonicalClearedAt
  # 自愈镜像兜底。
  "$ROOT_DIR/sql/migrations/startup/693_provider_models_canonical_cleared_at.sql"
  # 2026-09-12 通道同步：694 把 13 个 ensure_* 分区函数的边界计算固定在
  # Asia/Shanghai（SET LOCAL），消除 UTC 会话下月初边界偏移 8h 的 473 类
  # 缝隙复发面。共享 252 PG 的迁移账本已于 2026-09-11 21:28 记录 applied
  # （695 重编号时确认 690-694 已占用），升级库按账本跳过、其余环境正常
  # 应用；纯 CREATE OR REPLACE FUNCTION，幂等收敛，序列内无同名函数冲突
  # （各 ensure_* 的更早定义文件均不在本序列），故无需 clobber chain 登记。
  # 2026-10-11 host-first deploy: 532（is_final_success，hot+parent 双侧
  # ADD COLUMN IF NOT EXISTS ×10 幂等）是 734 的 113 列契约成员且从未登记，
  # host-first 库双侧皆缺。它同时重定义 ensure_request_logs_partition 的
  # 2026-08-18 旧体，必须置于 694/705 之前，保证链尾（活库最终体）仍是
  # 705 的重挂分支版（clobber chain 见 intentional_function_chains）。
  # 同轮登记 392（candidate_failure_logs 月分区族，幂等 ×23）：843 引用
  # 其 hot 表；392 也带旧版 promote/ensure 函数体，同样必须置于 694/698
  # 之前让链尾保持时区钉扎版（链序见 intentional_function_chains）。
  "$ROOT_DIR/sql/migrations/startup/532_request_logs_final_success.sql"
  "$ROOT_DIR/sql/migrations/startup/694_partition_ensure_timezone.sql"
  # 2026-09-12 同款升级通道缺口：695 promote final-success 冲突自愈（P2
  # 冷迁移停滞根因的数据面修复）同样只存在于仓库文件，db.go 无 ensure 镜像、
  # 本序列此前止于 693。原编号 694 在共享 252 PG 的迁移账本里已被其他项目
  # 的 694_partition_ensure_timezone.sql 占用（2026-09-11 21:28），deploy
  # pending 判定按账本记录跳过、自愈永不生效，故 2026-09-12 重编号为 695。
  # 纯 CREATE OR REPLACE promote_request_logs_hot_to_partition
  # （688 体 + demote 步骤），幂等收敛，down 无。必须在 693 之后（无依赖，
  # 顺序仅为序列递增约定）。
  "$ROOT_DIR/sql/migrations/startup/695_request_logs_promote_final_success_self_heal.sql"
  # 2026-09-12 视图列缺口：696 给 request_logs_with_current_month 追加
  # system_fingerprint lateral 阶段（487 加父表列、603 补 hot 列，但视图基础
  # 包装的列交集在 603 之前冻结，链上从未重建）。integrity_fingerprint_drift
  # 的 7 天窗口读者因此一直钉在裸父表（近期窗口失明教义的有意排除项）。
  # 纯 CREATE OR REPLACE VIEW（尾部追加列，无 DROP），幂等收敛，down 无。
  # 编号前已查生产双账本：696 在 gateway_db_revision_sequences 与
  # schema_migrations 均未被本库或其他项目占用。
  # 2026-10-12 host-first PG/gateway log audit: the probe pipeline set was
  # never registered, so the gateway logged errors continuously: 484
  # (request_logs_hot.status_code — credential selfcheck's LATERAL reads it
  # every 5min, 42703), 489/490 (credential_probe_queue + runtime columns —
  # ProbeQueueWorker requeue ~4x/sec, 42P01) and 538 (extends the queue source
  # CHECK with 'selfcheck', which the 489/490 shape lacks, and aligns
  # node_probe_runs.trigger_kind). All four are idempotent; both 484 and 489
  # carry headers recording the same error classes previously fixed on
  # production 154. 489 precedes 490 then 538; the whole group must precede
  # 835, which references the queue. (486 is registered once at the tail of
  # the array — see its own comment there; deduped 2026-10-12.)
  "$ROOT_DIR/sql/migrations/startup/484_request_logs_hot_add_status_code.sql"
  "$ROOT_DIR/sql/migrations/startup/489_credential_probe_queue_startup_backfill.sql"
  "$ROOT_DIR/sql/migrations/startup/490_credential_probe_queue_runtime_columns.sql"
  # 2026-10-12 host-first PG/gateway log audit: 526's
  # session_turns_advisory_lock_key is required by the sessionv2mirror shadow
  # write, but 526 itself is un-registrable wholesale on mirror-lineage
  # databases: its session_turns_with_current_month view definition predates
  # the applied shape and CREATE OR REPLACE VIEW cannot drop columns
  # (42603), the same reason 523 was reconciled as 804 instead of being
  # registered. 854 reconciles the missing function alone (853 pattern).
  "$ROOT_DIR/sql/migrations/startup/854_session_turns_advisory_lock_key.sql"
  "$ROOT_DIR/sql/migrations/startup/538_node_probe_runs_trigger_kind_unified_queue.sql"
  # 853 (2026-10-12): deploy-chain V360's automatic column on the queue, never
  # mirrored into any startup/domain migration although bg/probe_queue.go's
  # enqueue/claim reference it by name. Must follow 489/490 (table creator);
  # see the file header for the full reconciliation rationale.
  "$ROOT_DIR/sql/migrations/startup/853_credential_probe_queue_automatic.sql"
  # 2026-10-10 host-first deploy: 696 rebuilds the _request_logs views to also
  # expose system_fingerprint, which 487 adds to _request_logs / _hot. It was
  # never registered, so on a host where the Go ensure chain had not booted
  # the rebuild failed with 42703 'column h.system_fingerprint does not exist'.
  # 487 is idempotent (3x ADD COLUMN IF NOT EXISTS) and must run before 696.
  # 2026-10-10 host-first deploy: 700 rebuilds the same view family as 696 but
  # additionally selects raw_model_name from both relations. 485 introduces it
  # on the partitioned parent; it was not registered, so the rebuild failed
  # with 42703 on p.raw_model_name. Idempotent; must run before 700.
  "$ROOT_DIR/sql/migrations/startup/485_request_logs_add_raw_model_name.sql"
  "$ROOT_DIR/sql/migrations/startup/487_request_logs_add_system_fingerprint.sql"
  # 487 only alters the partitioned parent; 696's LATERAL also reads
  # _request_logs_hot, which the snapshot creates with an independent column
  # list. 487b/487c add the same columns (485/487 pairs) to the hot heap.
  "$ROOT_DIR/sql/migrations/startup/487b_request_logs_hot_system_fingerprint.sql"
  "$ROOT_DIR/sql/migrations/startup/487c_request_logs_hot_raw_model_name.sql"
  "$ROOT_DIR/sql/migrations/startup/696_request_logs_view_system_fingerprint.sql"
  # 2026-09-12 指纹写路径贯通:697 把 system_fingerprint 追加进 promote 的
  # RETURNING/INSERT/SELECT 三列清单尾部(695 体),使 telemetry 新落的
  # request_logs_hot.system_fingerprint 列随晋升进月度分区——否则 8h 窗口外
  # 漂移检测即失明(晋升行丢列,父表默认 NULL)。列在 hot(603)/parent(487)
  # 均已存在,纯 CREATE OR REPLACE,幂等收敛,down 无。697 已查生产双账本空闲。
  "$ROOT_DIR/sql/migrations/startup/697_request_logs_promote_system_fingerprint.sql"
  # 2026-09-12 promote 月份路由会话时区钉扎（694 的 promote 侧补全）：9 个
  # promote_*_hot_to_partition 函数体在调用 ensure_* 之前先用 date_trunc 按
  # 会话时区分组,694 只钉了 ensure 的边界计算——UTC 会话下 [月初 00:00,08:00)
  # +08 窗口的行落入上一月分组,ensure 按 694 钉扎的上海边界建的分区不含该行,
  # INSERT 23514 整批卡死（cfl 表的 TTL trim 随即开数据丢失窗口,657828114 的
  # 预建只救了 cfl 一张表）。生产集群 default TZ=Asia/Shanghai 故潜伏;
  # 新宿主机/维护 psql/裸 pgx 任一 UTC 会话即触发。_request_logs 体 = 697 体
  # （含 695 自愈与 system_fingerprint 三列）加钉扎,其余 8 个 = objects/ 规范
  # 体加钉扎,迁移文件由 objects/ 机械变换生成。纯 CREATE OR REPLACE,幂等
  # 收敛,down 无。698 已查生产双账本空闲（seq/schema_migrations 均 0 命中）。
  "$ROOT_DIR/sql/migrations/startup/698_promote_hot_partition_timezone_pin.sql"
  # 2026-09-12 接线补齐:699 supplier_errors ensure 钉扎(531ea1a86)交付时只接了
  # installer embeddata/dbinit 路径,漏了本通道——升级型数据库(共享 252 生产 PG
  # 即是)经通道升级将永远轮不到该迁移,正是 693 类缺口。文件自带 schema_migrations
  # INSERT(ON CONFLICT DO UPDATE)与 down 镜像,通道补条目即闭环。升级库 V371 已装
  # 该函数(签名一致,纯函数体重定义),幂等收敛。
  "$ROOT_DIR/sql/migrations/startup/699_supplier_errors_ensure_timezone_pin.sql"
  # 2026-09-12 视图列缺口第二起:700 给 request_logs_with_current_month 追加
  # raw_model_name lateral 阶段(485 加父表列、603 补 hot 列,但视图基础包装的
  # 列交集在 485 之前冻结、链上从未重建)——integrity_fingerprint_drift 自
  # 83bf582dd 起按近期窗口教义读视图并 SELECT raw_model_name,每周期 42703:
  # 本机 2089 部署即时炸出,生产 252 视图同构(112 列、无 raw_model_name),
  # 携带 83bf582dd 的下一个生产二进制上线即复现。696 的 system_fingerprint
  # 在同一 select list 保留。纯 CREATE OR REPLACE VIEW(尾部追加列,无 DROP),
  # 幂等收敛,down 无。编号注记:本轮先按当时双账本核查取 699,与并行线
  # (698 promote 钉扎 / 699 supplier_errors 钉扎)撞号——两线均先入 origin,
  # 本迁移重编号 699→700;重编号前已复核生产双账本 698-702 均 0 命中
  # (schema_migrations 无 698/699/700/701,sequences 无 :69[89]/:70[0-2])。
  "$ROOT_DIR/sql/migrations/startup/700_request_logs_view_raw_model_name.sql"
  # 2026-09-13 balance-floor guard: carry the schema migration through the
  # upgrade channel as well as Go startup ensure, keeping both ledgers aligned.
  "$ROOT_DIR/sql/migrations/startup/701_credential_balance_floor.sql"
  # 2026-09-13 接线补齐:703 supplier_errors promote 钉扎(703 文件注释引 r20 §二.4)
  # 交付时只落了 startup 文件 + 01-schema baseline + Go ensure 面,漏了本通道——
  # 升级型数据库(共享 252 生产 PG 即是)经通道升级将永远轮不到它,693/699/701
  # 同款缺口。文件自带 schema_migrations INSERT(695-699 先例),通道补条目即闭环。
  "$ROOT_DIR/sql/migrations/startup/703_supplier_errors_promote_timezone_pin.sql"
  # 2026-09-14 P0 存储治理:_request_logs promote 断链修复。337 曾 DETACH
  # 2026_07..2026_12 月分区,而 ensure_request_logs_partition(694 体)只查
  # pg_class relname——DETACH 后的空壳仍存在,ensure 永远跳过,promote
  # (602/688)INSERT INTO 父表全路由进 request_logs_default(本机实测
  # 609MB/255,084 行积压,月分区 0 行空壳)。705 重写 ensure(attached-aware
  # + 空壳重挂 + default 缝隙自愈),并用 repair_request_logs_detached_partitions()
  # 一次性补列重挂空壳、把 default 积压按月搬回分区。文件自带双账本
  # schema_migrations INSERT(695-704 定式)。
  "$ROOT_DIR/sql/migrations/startup/705_request_logs_reattach_detached_partitions.sql"
  # 2026-09-14 存储优化方案 v2 S1a(docs/03-design/04-data-design/
  # storage-optimization-plan.md §4):六表族补全。706 建 session_memora/
  # session_censors/session_tools 三新表族(hot+ensure_session_family_partitions
  # +promote,430/614/638 惯例)+ sessions 访问维度补列;707 session_turns 宽表化
  # (D1 五类补采+正文列+is_final_success 部分唯一索引)并把
  # promote_session_turns_hot_to_partition 重写为有序列契约校验+SELECT * 形态
  # (显式列清单会在加列后 promote 静默丢新列);708 session_bodies kind 列
  # (final_full/turn_delta pivot 前置)+旧行回填+final_full 部分唯一索引+
  # DROP sessions.last_full_* 456 死列(零读写,本机审计 100% NULL)+
  # promote_session_bodies_hot_to_partition 同款重写。三文件均自带双账本
  # schema_migrations INSERT(695-705 定式)。707/708 内为对应 promote 函数在
  # 本通道清单内的唯一定义者,无 chain 登记需求(526/615/626/636/638/640/688
  # 不在本清单)。
  "$ROOT_DIR/sql/migrations/startup/706_session_family_s1a.sql"
  # 2026-10-10 host-first deploy: 707 ALTERs public.session_turns_hot, which
  # 526 creates — and 526 is deliberately absent from this list because on a
  # normal host the Go ensure chain creates that table during first boot. This
  # sequence runs before that chain has ever booted on a host-first deploy, so
  # 707 aborted with 42P01 and blocked every later file. 706b creates the table
  # from the live session_turns catalog with 526's exact constraint names, so
  # 526's own post-condition still passes when the chain gets there.
  "$ROOT_DIR/sql/migrations/startup/706b_session_turns_hot_prelude.sql"
  "$ROOT_DIR/sql/migrations/startup/707_session_turns_s1a.sql"
  # Same class of gap as 706b: 708 ALTERs session_bodies_hot, created by 614
  # (absent from this list by design). 707b creates it from the live parent.
  "$ROOT_DIR/sql/migrations/startup/707b_session_bodies_hot_prelude.sql"
  "$ROOT_DIR/sql/migrations/startup/708_session_bodies_s1a.sql"
  # 2026-09-15 存储优化方案 v2 S4 前置（plan §4-S4 / §4.2-10，观察台账
  # Round 1b）：713 turns cost_usd numeric(12,6)→(14,8)（E5 G1-cost 舍入
  # 对齐 v1；cost_display 为 double precision 无需动）+712
  # session_mirror_outbox（spec §12 GAP-2 闭环：mirror 失败行持久登记，
  # payload=完整 entry JSON，internal/sessionv2mirror replay.go 重放器消化；
  # 历史回填脚本 scripts/audit/mirror_outbox_backfill.sql 灌同表）。均自带
  # schema_migrations INSERT(695-705 定式)；两者不定义函数，无 chain 登记。
  # 编号注记(R29 审计)：turns cost 精度迁移原编号 711 与并行线
  # 711_hosted_tasks 撞号(双账本 '711' 同号异文件歧义)，按 699→700/709→710
  # 先例重编号 713；重编号前已核远端 main(7ffcddaee) 双账本 713 零命中。
  # 存量库若已按旧 '711' 应用过同体，重放 713 幂等(ALTER TYPE 同精度无害)。
  "$ROOT_DIR/sql/migrations/startup/712_session_mirror_outbox.sql"
  # 2026-10-10 host-first deploy: 713 ALTERs session_turns / _hot and touches
  # client_protocol, which 640 adds. It was never registered, so on a host
  # where the Go ensure chain had not booted the sequence aborted with 42703
  # 'column "client_protocol" does not exist'. 640 is idempotent (10x
  # ADD COLUMN IF NOT EXISTS) and must run before 713.
  "$ROOT_DIR/sql/migrations/startup/640_session_turns_protocol_fields.sql"
  "$ROOT_DIR/sql/migrations/startup/713_session_turns_cost_precision.sql"
  # 2026-09-15 R29 审计：hostedtask P0(711_hosted_tasks)此前只进 installer
  # 全新安装通道，存量库(seq 通道)永远没有三表——功能开关一旦打开即每 5s
  # reconciler Error×3 + 首请求 500。文件幂等(全 IF NOT EXISTS)、纯建表、
  # 无函数定义，无 chain 登记需求；不自登记 schema_migrations(installer
  # 通道惯例，账本由 installer 侧维护)。
  "$ROOT_DIR/sql/migrations/startup/711_hosted_tasks.sql"
  # 2026-09-14 存储优化方案 v2 S2（docs/03-design/04-data-design/
  # storage-optimization-plan.md §3 D6/§4）：request_logs_with_current_month
  # 同名视图体重建为 session 家族拼装体——session_turns(_hot) 113 列会话投影
  # （缺源列 NULL 补位，列映射契约登记在文件头）UNION ALL v1 体（700 形态
  # 冻结）× 反连接（request_id 已入 turns 的 v1 行不再输出，双写期不重复
  # 计数）。约 40 个读方零改动切到会话族读路径。纯 CREATE OR REPLACE VIEW
  # （113 列名称/顺序/类型逐一保持，显式 CAST 钉类型），幂等收敛（viewdef
  # 含 session_turns 即跳过；session_turns 缺表保留 v1 体由 db.ensure 兜底），
  # down 恢复 700 双形态体。文件自带 schema_migrations INSERT(695-705 定式)。
  # 编号注记:方案原文编号 709 已被共享账本占用(2026-09-14 14:19 并行线
  # work_type route coverage,裸 '709'),按 699→700 先例重编号 710;编号前已
  # 查本机双账本 710 空闲(schema_migrations/sequences 均 0 命中)。
  # Go 镜像体:db/request_logs_view_schema.go canonicalV2DDL(启动自愈/升级
  # 同体),等价性由 db/view_schema_v2_contract_test.go 校验。
  # 2026-10-10 host-first deploy: 710 rebuilds the _request_logs view family
  # over the queue-timing columns (t0_arrived_at … t9_response_end_at), which
  # 491 adds to _request_logs / _hot. It was never registered, so on a host
  # where the Go ensure chain had not booted the sequence aborted with 42703
  # 'column "t0_arrived_at" does not exist'. 491 is idempotent (23x
  # ADD COLUMN IF NOT EXISTS) and must run before 710.
  "$ROOT_DIR/sql/migrations/startup/491_request_logs_queue_timestamps.sql"
  "$ROOT_DIR/sql/migrations/startup/710_request_logs_view_session_family_v2.sql"
  # 2026-09-16 R30 审计（时区钉扎波收尾）：694/698 漏网的 6 个分区函数统一
  # 钉扎 Asia/Shanghai——4 个 ensure（session_module_executions/
  # dashboard_access_events/cache_metrics 为 475 date 签名体，handoff_logs
  # 为 534 columnar 体，其 DECLARE 初始化器先于 BEGIN 求值，已移入函数体）
  # + 579/580 两个 promote 的 date_trunc 月份分组。686 已在
  # session_module_executions 实际复发一次 473 类边界漂移（42P17），本迁移
  # 除根。纯 CREATE OR REPLACE FUNCTION + 账本 upsert，幂等收敛；714 编号
  # 已核对本机与 origin/main 双侧空闲。
  # 2026-10-02 24h 审计第二十八轮（534 canonical 收编）：handoff_logs_hot 列存
  # 改造此前只进 installer StartupFiles（fresh 链 baseline-gap 簇），存量库的
  # sequence 通道断链——809 触发「最高编号必须在 files 数组」预提交门红 60 提交
  # 时才现形（该守卫只盯最高编号，534 静默漏网）。头注明示 legacy heap/已升级
  # 252/fresh baseline 三形态 safe to replay。位置硬约束（clobber guard 实证）：
  # 其 ensure_handoff_logs_partition 与 714 同名异体，必须先于 714——714 的
  # handoff_logs 腿本就是 534 columnar 体的时区钉扎版，倒序会让 534 旧体覆盖
  # 714 钉扎体（deploy exit 5）。
  "$ROOT_DIR/sql/migrations/startup/534_handoff_logs_hot_columnar.sql"
  "$ROOT_DIR/sql/migrations/startup/714_partition_timezone_pin_remaining.sql"
  # 863（2026-10-14 211 日志审计轮）：ensure_handoff_logs_partition 存储形态
  # 自适应——挂对父表即合法（columnar 只是优化）；无 pgcolumnar 环境
  # （restore 血统，211 acc-pg17）建 heap 分区。位置硬约束：必须在 714
  # 之后（clobber chain 终态项），否则 714 钉扎体覆盖 863 自适应体。
  "$ROOT_DIR/sql/migrations/startup/863_handoff_partition_am_aware.sql"
  # 2026-09-17 R33 审计（通道登记补齐）：715 route_incidents pending state。
  # bba08b922 引入 StatePending、6f3d03073 接线 Go-ensure（ensure 的 CHECK/
  # 索引重建幂等），但 sql/migrations/startup/715_*.sql 未登记任何投递通道，
  # 通道门禁红灯（693/699/701/703 复发形态）。按 701 定式双通道登记：
  # sequence 管存量库升级（共享 PG 预升级不启动新二进制的路径），
  # ensure 管全新安装与启动自愈（db.go ensureRouteIncidentPendingState）。
  "$ROOT_DIR/sql/migrations/startup/715_route_incidents_pending_state.sql"
  # 2026-09-17 R34 审计（通道登记补齐）：716 统一探测健康视图族到
  # node_probe_state 单一事实源。SQL 体与 db.ensureProbeHealthDashboardViews
  # 幂等同构（网关启动亦重建），但未登记任何投递通道——R34 新装的
  # TestCanonicalStartupMigrationsAtOrAbove704AreRegistered 守卫与通道门禁
  # 双双红灯。按 701 定式登记 sequence 管存量库升级。
  "$ROOT_DIR/sql/migrations/startup/716_unify_probe_health_views.sql"
  # 2026-09-17 R36 审计（新迁移登记）：717 _request_logs_hot 列型对齐母表
  # （10 列，6 列硬不兼容）——闭合 R34 遗留#2 全新安装 42804 启动链阻断
  # 与 602 promote 批次失败。三份 01-schema baseline 已同步对齐并由
  # TestBaselineRequestLogsHotColumnTypesMatchMother 守卫。sequence 管存量
  # 库升级（hot 仅 8h 数据，ALTER 重写秒级）。
  "$ROOT_DIR/sql/migrations/startup/717_request_logs_hot_column_alignment.sql"
  # 2026-09-17 R37 SQL 专项审计（新迁移登记）：718 冗余索引清理 + TTL/claim
  # 缺失索引补齐（42 个函数等价冗余索引 drop，全部亲核无约束支撑、无 ensure
  # 创建者；request_envelope/sticky_sessions 补 expires_at 索引、
  # session_aggregate_outbox 补 claimable partial 索引）。非分区表 CONCURRENTLY；
  # 父表 idx_request_logs_ts_desc 级联清 attached 叶子副本。生产低峰执行。
  # 2026-10-10 host-first deploy: 718 touches session_aggregate_outbox, which
  # 630 creates and which the schema snapshot does not ship. Not registered,
  # so on a host where the Go ensure chain had not booted the sequence aborted
  # with 42P01. 630 is idempotent (4x IF NOT EXISTS); must run before 718.
  "$ROOT_DIR/sql/migrations/startup/630_session_aggregate_outbox.sql"
  "$ROOT_DIR/sql/migrations/startup/718_drop_redundant_indexes_and_add_ttl_indexes.sql"
  # 2026-09-17 R38 审计（新迁移登记）：719 ensure 约束影蔽索引根治 + _request_logs
  # 父索引跨通道所有权归一（drop idx_request_logs_parent_request_id，canonical
  # 归 parent_ts）+ tool_usage_stats_hot ASC/DESC 三对收敛（保 348 显式 DESC）。
  # 与 db.go/db_omnifree.go 同 commit 删除 ensure 创建者联动，drop 后不再复活。
  "$ROOT_DIR/sql/migrations/startup/719_unify_ensure_shadowed_indexes_and_parent_index_owner.sql"
  # 2026-09-18 R40 审计（新迁移登记）：720 RLS policy 词汇统一（设计
  # docs/design/rls-tenant-isolation-architecture.md §五 Phase1#1）——
  # app.tenant_id 57 条 → get_current_tenant()、app.is_super_admin 残留 2 条
  # → 标准旁路形；superuser 时期零行为变化（llm_gateway 仍 SUPERUSER+BYPASSRLS）。
  # f5328e13c 仅落 embeddata 单点（TestStartupFilesAreAllEmbedded 在 main 上红），
  # 本轮补齐五点同步后登记存量库升级通道。
  "$ROOT_DIR/sql/migrations/startup/720_rls_policy_vocabulary_unification.sql"
  # 2026-09-18 R40 审计（通道登记补齐）：721 credentials 余额来源/错误列
  # （507d78cff）仅落 canonical+embeddata 文件副本，四处代码登记全缺——
  # 与 720 同款不完整五点同步，R40 补登记。纯 ADD COLUMN IF NOT EXISTS +
  # 幂等约束补挂，存量库重放零风险。
  "$ROOT_DIR/sql/migrations/startup/721_credential_balance_source_and_error.sql"
  # 2026-09-18 R40 审计（新迁移登记）：722 durable 家族 schema 收敛——把 516
  # 最终形态的幂等体（durable_llm_task_events / durable_pending_outbox 两表
  # + RLS 政策 + durable_llm_tasks.checkpoint_payload）重放到应用过 516 中间
  # 形态的存量库（本机真库取证：中间形态从未入 git，marker 已锁死 516、
  # ensure 链无 durable 条目，代码引用缺失表/列 = 首次事件写入即运行时失败）。
  # 全语句幂等，全新安装零变化。
  # 2026-10-11 host-first deploy: 722 的登记假设存量库至少带着 516 中间形态
  # （durable_llm_tasks 已建）。host-first 部署的库只有 schema 快照 + 已登记
  # 迁移，Go ensure 链从未启动，722 第 50 行 events 表的外键引用
  # durable_llm_tasks 直接 42P01。516 全语句幂等（20 处 IF [NOT] EXISTS /
  # DROP POLICY IF EXISTS），登记在 722 之前兜底建表；中间形态库上零变化。
  "$ROOT_DIR/sql/migrations/startup/516_durable_llm_tasks.sql"
  # 2026-10-11 R36 五点登记补漏：517_handoff_pending_confirmations。h36
  # 引入的「半确认 handoff 中间表」在原始交付时漏登记到本脚本（仅做了
  # installer 五点同步 + 通道腿登记的另一支），h39 才补通道；本机 schema 快照
  # 不含该表，导致 722/738/815 的列族视图与 handoff_logs FK 引用悬空。
  # 全语句 IF NOT EXISTS 幂等；handoff_logs 在 534 已建。
  "$ROOT_DIR/sql/migrations/startup/517_handoff_pending_confirmations.sql"
  # 2026-10-11 R36 五点登记补漏：547_session_project_attribution。
  # session_dim 在 407 已建，session_project_attribution 通过 IF NOT EXISTS
  # 幂等补建（项目归属打点用）。原交付漏登记，host-first 部署走 schema 快照
  # + 已登记迁移时直接缺失。
  "$ROOT_DIR/sql/migrations/startup/547_session_project_attribution.sql"
  "$ROOT_DIR/sql/migrations/startup/722_durable_family_schema_convergence.sql"
  # 2026-09-18 R40 审计（新迁移登记）：723 RLS Phase1#3 空 RLS 补 ENABLE——
  # attachments / candidate_failure_logs_columnar_old 两表 policy 已在且词汇
  # 标准形，但 relrowsecurity=false 沦为摆设；ENABLE（不 FORCE）superuser
  # 时期零行为变化，为 Phase 2 降权作准备（设计 §五 Phase1#3）。原编 721 与
  # 507d78cff 余额元数据迁移撞号，重编 723。
  "$ROOT_DIR/sql/migrations/startup/723_rls_enable_attachments_and_cfl_old.sql"
  # 2026-09-18 taskprofile 插件模块（新迁移登记）：724 task_type_corrections
  # 独立新表（auto 任务类型逐请求人工修正），无既有对象改动、IF NOT EXISTS 幂等。
  # 原编 721 与 R40 余额元数据迁移撞号，重编 724。
  "$ROOT_DIR/sql/migrations/startup/724_task_type_corrections.sql"
  # 2026-09-18 R41 修复轮前置（并行会话交付，R42 补五点登记）：725
  # _request_logs + tenant_model_policies 补 super_admin_bypass policy,
  # 全语句 DROP POLICY IF EXISTS + CREATE POLICY 幂等。
  "$ROOT_DIR/sql/migrations/startup/725_r41_request_logs_and_tmp_super_admin_bypass.sql"
  # 2026-09-18 auto route rollup 42P10 修复（58384b0d8，R43 补五点登记）：726
  # 恢复 718 误删的 credential_model_index_hot 唯一索引——154 生产事故
  # （rollup ON CONFLICT 42P10 全失败）在存量库的标准修复通道。
  # ctid 去重 + CREATE UNIQUE INDEX IF NOT EXISTS 幂等。
  "$ROOT_DIR/sql/migrations/startup/726_restore_credential_model_index_hot_unique.sql"
  # 2026-09-20 252 PG SQL 日志审计轮（本轮交付）：727 慢查询索引三连——
  # request_stage_events 保留清理 DELETE 补 created_at 索引（9 天均值 10.5s
  # 撞 30s 批超时，retention 文件头 2026-09-05 预登记条件达成）；
  # session_turns 父表 + session_turns_hot 独立表补 CASE 表达式索引
  # （会话存在性 EXISTS 视图查询 P50 687ms→1.1ms，真库 A/B 实证）。
  # CREATE INDEX CONCURRENTLY IF NOT EXISTS 幂等；2026-09-20 已在 252
  # 存量真库实跑验证。
  "$ROOT_DIR/sql/migrations/startup/727_sql_audit_slow_query_indexes.sql"
  # 2026-09-21 252 PG SQL 日志审计复核轮：728 _request_logs 分区侧
  # credential+model 表达式索引（父表 + 存量月分区三段式，hot 侧
  # sql/objects 已有）——provider-model 抽屉轮询查询窗口跨入月分区时
  # Parallel Seq Scan（pss 10 天 184,620 次/累计 8.6h 全库第一；
  # 72h 窗 EXPLAIN ANALYZE 实测 105s）。CREATE INDEX CONCURRENTLY
  # IF NOT EXISTS 幂等；本日已在 252 存量真库实跑验证。
  "$ROOT_DIR/sql/migrations/startup/728_sql_audit_request_logs_credential_model_index.sql"
  # 2026-09-20 R48（ec605014c 交付本体，本条目为门禁收口补登记）：730
  # session role hierarchy——会话角色识别 + role_task_llm_mapping 配置表
  # （按角色×任务类型自动选 LLM）。CREATE TABLE IF NOT EXISTS 幂等。
  # R48 提交时漏登记致契约门禁红（R33 期 715 同款缺口），补录于此。
  "$ROOT_DIR/sql/migrations/startup/730_session_role_hierarchy.sql"
  # 2026-09-21 R50 审计轮：731 auto_route_selections 角色路由归因三列
  # （agent_role/task_kind/routing_source，父表+hot 双表 ADD COLUMN IF NOT
  # EXISTS 幂等）——亲和学习剔除 role 强制选型行的数据基础。
  "$ROOT_DIR/sql/migrations/startup/731_auto_route_selection_role_attribution.sql"
  # 2026-09-20 会话存储解耦 v3（六点同步登记：db.Open ensure 链不扫 SQL
  # 文件，新迁移必须进本清单才会在存量库应用）：原编 727/728 与 origin
  # 上 R46/R48 撞号，重编 733/734。733 建 session_turn_details 特征层
  # 表族（hot + 月分区 + RLS + promote + _request_logs 反向回填）；
  # 734 把 canonical 视图 session 分支 30 个 NULL 占位换成 details
  # LEFT JOIN。Go 侧 ensure（ensureRequestLogsCurrentMonthView）在表族
  # 缺席时自动回退 710 形态，双形态兼容。
  # 2026-10-11 host-first deploy: 733 的 _request_logs 反向回填 SELECT 了
  # request_type 列（510 加的）。host-first 库上 Go ensure 链未启动、510
  # 从未登记，第 558 行 42703 'column "request_type" does not exist'。510
  # 全幂等（ADD COLUMN IF NOT EXISTS ×5），登记在 733 之前兜底。
  "$ROOT_DIR/sql/migrations/startup/510_request_type.sql"
  "$ROOT_DIR/sql/migrations/startup/733_session_turn_details.sql"
  # 2026-10-11 host-first deploy: 734 的 canonical 视图 details JOIN 读了
  # request_logs.t0_arrived_at（491 加的 T0–T9 列，已在 710 前登记）并 JOIN
  # session_turns（513 建表）。host-first 库 session_turns 缺失，734 第 234
  # 行 42703。513（IF [NOT] EXISTS ×21，自述"重复跑安全"）全幂等，登记在
  # 734 之前兜底。
  "$ROOT_DIR/sql/migrations/startup/513_schema_unification_and_session_turns_dual_write.sql"
  # 2026-10-11 host-first deploy: 610 的 helper 视图在"已扩展"分支直接 RETURN，
  # 列集冻结在其首次应用时刻（当时 491 的 t0–t9 尚未进库），734 读该视图
  # 42703。680b 按当前 catalog 重建 helper（规则=610 冷启动分支），canonical
  # 视图随 CASCADE 丢弃后由紧随其后的 734 立即重建。健康库零变化。
  #（532 补挂的 is_final_success 列在 694 之前登记应用，见该处注释。）
  "$ROOT_DIR/sql/migrations/startup/680b_request_logs_helper_view_column_resync.sql"
  "$ROOT_DIR/sql/migrations/startup/734_request_logs_view_details_join.sql"
  # 2026-09-21 252 部署验证轮：729 session_turns credential+ts 表达式索引
  # （父表 + 存量月分区三段式 + session_turns_hot 独立表）——抽屉轮询查询
  # 72h 长窗的 session_turns 分支裸 ts 范围扫 + 逐行 CASE 过滤（252 分支
  # cost 60650/总 71260，实测残余 10.9s）。CREATE INDEX CONCURRENTLY
  # IF NOT EXISTS 幂等；本日已在 252 与本机存量真库实跑验证。
  "$ROOT_DIR/sql/migrations/startup/729_sql_audit_session_turns_credential_ts_index.sql"
  # 2026-09-21 R51 审计轮：735 models_canonical active 折叠名表达式唯一索引
  # （R50 F19 对账收口，表达式与 modelname.DedupCanonicalNameSQL run-collapse
  # 臂逐字一致）。fail-closed 守卫：active 折叠重复对未清零时拒绝执行并指路
  # cleanup 脚本（CASCADE 引用族的裁决不进启动迁移）。守卫+IF NOT EXISTS 幂等；
  # 本轮已在本机存量真库先跑对账脚本后验证通过。
  "$ROOT_DIR/sql/migrations/startup/735_models_canonical_active_folded_unique.sql"
  # 2026-09-22 Wave 3 B1：736 峰谷倍率 —— usage_ledger[_hot].rate_multiplier
  # / _request_logs[_hot].credits_rate_multiplier 四列（ADD COLUMN IF NOT
  # EXISTS，分区族自动级联）+ maas_resolve_rate_multiplier() 共享取档函数
  # （与 maas.ResolveRateMultiplier 同规则，配置 maas.rate_periods）。
  # 幂等，默认 enabled=false 行为零漂移。
  "$ROOT_DIR/sql/migrations/startup/736_maas_rate_multiplier.sql"
  # 2026-09-22 Wave 3 B8：737 内部对账落表 —— maas_reconciliation_findings
  # （CREATE TABLE IF NOT EXISTS，幂等），bg.LedgerReconciler 差异落表。
  "$ROOT_DIR/sql/migrations/startup/737_maas_reconciliation_findings.sql"
  # 2026-09-22 764d2514b：738 view 链补 credits_rate_multiplier 列（B1
  # follow-up：680/717/734 冻结体不自动补列，bg/stats_minute_rollup 每分钟
  # INSERT 抛 column does not exist）。幂等；R56 补登——该提交当时漏了本
  # 通道登记（693/699/701/703 同型复发形态）。
  "$ROOT_DIR/sql/migrations/startup/738_view_chain_credits_rate_multiplier.sql"
  # 2026-09-23 R56：739 promote 函数补倍率列（698 的两个 promote 显式列
  # 清单止于 system_fingerprint/error_kind，736 加列后热窗转移把倍率证据
  # 落 NULL/DEFAULT 1.0）。幂等（CREATE OR REPLACE FUNCTION）。
  "$ROOT_DIR/sql/migrations/startup/739_promote_functions_rate_multiplier.sql"
  # 2026-09-23 R57 B7：740 view 链补投影真实 client_ip——virtual_ip 是
  # identity 派生假名 10.x，GeoIP 归类对它不可达；rollup/看板切真源
  # client_ip（341 列经 740 投影进链）。regexp 补列 + 顶层全量重建 +
  # 列数守卫 fail-closed（738 惯用法）。幂等。
  "$ROOT_DIR/sql/migrations/startup/740_view_chain_client_ip.sql"
  # 2026-09-23 R65：742 hosted_task_events 类型 CHECK 扩容新增 'recalled'，
  # 供 POST /v1/hosted-tasks/{id}/recall（§3.3 轻量快照路径）追加召回事件
  # （711 白名单不含 recalled；741 已被 B11 申领故跳号）。经 sequence 通道
  # 升级的存量库不下发此行则 recall 写事件违反约束。幂等（约束重建）。
  "$ROOT_DIR/sql/migrations/startup/742_hosted_task_recalled_event.sql"
  # 2026-09-24 R60 S3-F4：743 存量 providers/provider_catalog.protocol 归一
  # 清洗（vapeur 类脏值，如 openai-response→openai-responses）——映射与
  # provider/catalog NormalizeProviderProtocol 别名表逐条对齐；未知值保持
  # 原样（与 Go 侧语义一致）。幂等；R59 已封三个写边界，本迁移清洗存量。
  # 经 sequence 通道升级的存量库不下发则管理面（健康检查/探针）对脏行
  # 持续误判（读面归一为防御层，非替代）。
  "$ROOT_DIR/sql/migrations/startup/743_normalize_provider_protocol.sql"
  # 2026-09-24 252 SQL 日志审计第六轮：744 部分索引补课
  # （A: session_aggregate_outbox done 行 TTL 清理缺 (status='done',
  # completed_at) 组合，645MB 全表扫 ×255 次/45min 是整库背景噪音主源；
  # B: session_turns digest 回填 WHERE digest IS NULL 无索引，backlog=0
  # 仍空扫 68 万行。分区父表三段式，与 727/728/729 同法）。c2f78d1c0
  # 重编号交付时漏登此条，门禁必需项已由 aa1160746 上账，此处补齐尾巴。
  # 经 sequence 通道升级的存量库不下发则两处全表扫噪音在升级库原样保留。
  "$ROOT_DIR/sql/migrations/startup/744_sql_audit_partial_indexes.sql"
  # 2026-09-24 对账报表设计切片（R63 收口）：745 report_snapshots 日报快照
  # 表（scope×model×day 粒度，UNIQUE 四键）。原文件曾死放 migrations/ 顶层
  # （无任何投递通道，五点同步全缺），本轮修正表结构后投递 startup 通道；
  # 消费方 worker 尚未实现，属设计预埋（幂等 CREATE TABLE IF NOT EXISTS）。
  "$ROOT_DIR/sql/migrations/startup/745_report_snapshots.sql"
  # 2026-09-25 R65 补登：746 report_snapshots internal dims（tenant_id
  # bigint→text + credits/latency 三列 + scope 枚举扩员）。9635b9b17 交付
  # 时走了 dbinit + boot ensure 双臂但漏登本 sequence 通道（744/745 先例
  # 均三臂齐备）；ALTER TYPE text::text 与 ADD COLUMN IF NOT EXISTS 均
  # 可重入，boot ensure 已升级过的库重跑本迁移体无副作用。
  "$ROOT_DIR/sql/migrations/startup/746_report_snapshots_internal_dims.sql"
  # 2026-09-26 R67 24h 审计轮：749 usage_facts occurred_at 前导索引——
  # 每日 rollup 五查询 + stats 对账全是纯 occurred_at 范围条件，537 的
  # 4 个二级索引全部非 occurred_at 前导，无索引可用即全表顺序扫，线性
  # 退化至被共享 PG 30s statement_timeout 成批击杀。分区父表三段式
  # （逐分区 CONCURRENTLY → ONLY 壳 → ATTACH，744 同法），不经 installer
  # （psql --single-transaction 容不下 CONCURRENTLY）；存量库由本通道 +
  # db.ensureUsageFactsOccurredAtIndex 双臂收敛（真库 ensure 回归 +
  # EXPLAIN 实证走索引）。
  # 2026-10-11 host-first deploy: 749 探测 usage_facts 分区族，该表由 537
  # 建且从未登记——host-first 库（Go ensure 链未启动过）42P01。537 全幂等
  #（IF NOT EXISTS ×6），登记在 749 之前兜底建表。
  "$ROOT_DIR/sql/migrations/startup/537_usage_facts.sql"
  "$ROOT_DIR/sql/migrations/startup/749_usage_facts_occurred_at_index.sql"
  # 2026-09-26 R68 24h 审计轮：750 usage_facts 按日分区函数 + 当日/次日
  # 预建——749 仅解决索引，partition pruning 仍不可用（无具体分区则 PG
  # 只能扫 DEFAULT 全表）；DEFAULT 保留作历史 catch-all，新一日数据走
  # 日分区。function 安装可走 installer（CREATE TABLE PARTITION OF 不需
  # 事务），同时由 db.ensureUsageFactsDailyPartition 在 boot 链兜底
  # （与 749 双通道收敛同款）。
  "$ROOT_DIR/sql/migrations/startup/750_usage_facts_daily_partition.sql"
  # 2026-09-26 R69 12h 审计轮：751 ensure_usage_facts_daily_partition
  # 时区钉扎（ALTER FUNCTION SET timezone）——750 的 DECLARE 初始化器
  # 边界转换 p_date::timestamptz 随会话时区求值，UTC 会话产出与
  # Shanghai 日边界错位 8h 的分区窗口；函数级 GUC 在函数入口生效、
  # 覆盖初始器（694 先例的对偶）。幂等 ALTER；boot 链
  # db.ensureUsageFactsDailyPartition 同语句双通道收敛。
  "$ROOT_DIR/sql/migrations/startup/751_usage_facts_partition_tz_pin.sql"
  # 2026-09-27 mock probe 生产入口收口轮：752 mock_probe_history 历史表 +
  # 按日分区函数——DDL 原死放 migrations/ 顶层（036）无投递通道（745 同款
  # 病），仅 252 被手工跑过，收编正典通道。相对 036 加固：函数级 SET
  # timezone 钉扎（751 对偶）+ move-then-attach（750 同款）。幂等，252
  # 存量库重放安全。Go 侧 ensure 点在 internal/mockprobe HistoryStore
  # （启动 bootstrap + writeLoop 每日 tick），无 db.go boot ensure。
  "$ROOT_DIR/sql/migrations/startup/752_mock_probe_history.sql"
  # 2026-09-24 supplier-protocol-optimization §3.2：800 provider_endpoint_
  # protocols 每 provider 多端点表 + 从 providers 旧行回填（ON CONFLICT
  # DO NOTHING 幂等）。原 deploy/sql/migrations/V800__*.sql 从未进任何
  # 存量库投递通道，本轮移入 startup 目录并在此登记（文件移动由并行代理
  # 完成，登记先行；无 Go boot ensure，本通道是升级库唯一投递路径）。
  # 2026-10-11 host-first deploy: 800 的回填 WHERE p.deleted_at IS NULL
  # 引用 providers.deleted_at（631 加的列）。host-first 库 631 未登记，
  # 42703。631 幂等（DO 守卫 + IF NOT EXISTS），登记在 800 之前兜底。
  "$ROOT_DIR/sql/migrations/startup/631_provider_credential_soft_delete.sql"
  "$ROOT_DIR/sql/migrations/startup/800_provider_endpoint_protocols.sql"
  # 2026-09-27 R67 session-storage 审计子任务 2：753 session_turn_logs
  # 可配 TTL——保留期在写入方（turn_logs_writer.go）按 settings_kv 的
  # lifecycle.session_turn_logs_ttl_hours 烘焙进 expires_at；清理函数
  # cleanup_session_turn_logs_by_ttl(p_ttl_hours, p_batch_size) 只做
  # 「到期即删」（expires_at < NOW()），每调用删一有界批（LIMIT 主键选批），
  # bg 侧循环消化积压（R72 审计轮修订；p_ttl_hours 是 [1,168] 越界 RAISE
  # 的 fail-closed 联锁，不参与谓词；不建任何索引——430:275 已有同列索引，
  # 初稿的重复索引已被批判式审计移除）。430 定义的旧清理函数全仓无调用方，
  # 本迁移是首次真正接上清扫，不是参数化既有行为。
  # 编号：模板原写 745，但 745/750/751/752 已被 report_snapshots /
  # usage_facts_daily_partition / usage_facts_partition_tz_pin（已 applied
  # 到 245 库）/ mock_probe_history 依次占用，故取当时首个空闲号 753。
  # 无 CONCURRENTLY（普通堆表，走 installer 单事务通道）；Go 侧调用点在
  # bg.PartitionManager.cleanupSessionTurnLogsByTTL（跑在 24h 的
  # archiveOldPartitionsIfNeeded tick 上），支持热重载。
  "$ROOT_DIR/sql/migrations/startup/753_session_turn_logs_ttl.sql"
  # 2026-09-27 R67 session-storage 审计子任务 7：754 _request_logs 主表
  # archive 流水线——331 移除 archive_request_logs 整族后主表月分区一直
  # 只保留不归档；本迁移按 lifecycle.request_logs_ttl_days 把超出窗口的
  # 月分区摘要字段落进 request_logs_archive_YYYY_MM（丢弃 18 个大 JSONB
  # 列）。源分区不 DROP（R68 move-then-attach 纪律）。逐分区建表用
  # CREATE TABLE IF NOT EXISTS，函数 CREATE OR REPLACE，天然幂等；小批量
  # 1000 行 + 主键游标，无 CONCURRENTLY（走 installer 单事务通道）。
  # 编号：模板原写 746，已被 report_snapshots_internal_dims 占用；750~753
  # 亦已占用，故取复核时的首个空闲号 754。
  "$ROOT_DIR/sql/migrations/startup/754_archive_request_logs_default.sql"
  # 756 makes 754's id cursor index-backed on upgraded databases. Build at
  # a controlled migration window because the non-concurrent index takes a
  # write-blocking lock on existing _request_logs partitions.
  "$ROOT_DIR/sql/migrations/startup/756_request_logs_id_index.sql"
  # 757/758 repair production read/write contracts. Both are idempotent and
  # also registered in the installer for fresh databases.
  "$ROOT_DIR/sql/migrations/startup/757_session_turns_origin_actor_projection.sql"
  "$ROOT_DIR/sql/migrations/startup/758_routeincident_missing_columns.sql"
  # 760/761/762 (2026-09-29/30 审计 R27/R28/R33，此前只在 installer 新库通道
  # 登记、漏掉本升级序列——R63 "迁移双轨制死区"教训的补登)：760 给
  # analysis_events / stats_event_inbox 补 TTL 部分索引；761 回填 stats inbox
  # processing_status（R28 HC-10 收口）；762 项目维度回填链（resolve/sync
  # 函数 + session_dim 双触发器 + 回填扫描部分索引，R33 P-3）。三者均幂等，
  # 且已在 installer embeddata 完成五点同步。
  # 2026-10-11 host-first deploy: 760-762 引用 stats_event_inbox /
  # analysis_events（536 建，幂等 ×18）、stats_event_inbox.processing_status
  #（540 加列+CHECK，幂等 ×14）与 session_dim.project_id（407 加列，
  # 幂等 ×11）——host-first 库三件都未走过 installer 通道也从未进本序列，
  # 42P01/42703。登记在 760 之前兜底。
  "$ROOT_DIR/sql/migrations/startup/536_stats_analytics_foundation.sql"
  "$ROOT_DIR/sql/migrations/startup/540_stats_event_inbox_consumer.sql"
  "$ROOT_DIR/sql/migrations/startup/407_request_context_attrs.sql"
  "$ROOT_DIR/sql/migrations/startup/760_analysis_events_inbox_ttl_indexes.sql"
  "$ROOT_DIR/sql/migrations/startup/761_stats_inbox_sync_status_backfill.sql"
  "$ROOT_DIR/sql/migrations/startup/762_session_project_backfill_chain.sql"
  # 2026-09-30 R14 批判式复审轮：763 provider_events 契约对齐收编正典通道
  # （round11 D16 登记 → round14 部署窗手工执行的 parity 文件
  # deploy/sql/migrations/2026-07-26-provider-events-local.sql 从未进任何
  # 投递通道，752 收编 036 同款病）。幂等：CREATE IF NOT EXISTS ×3 + 幂等
  # ALTER + conname 守卫 PK + is_called 感知防回退 setval；存量 id 有重复时
  # PK 显式失败（fail-closed）。252/本机已手工修复，重放为 no-op 并补台账。
  "$ROOT_DIR/sql/migrations/startup/763_provider_events_contract.sql"
  # 2026-09-30 三十六轮 R36-B3：_request_logs 分区家族补 (tenant_id, ts DESC)
  # 索引——341 只索引 hot 侧，分区父表从未有 tenant 前导索引，tenant 维度
  # days>7 聚合对每分区全表扫（252-dev 实测 3 行租户 6.5s / default 21.5s）。
  # 父表 CREATE INDEX IF NOT EXISTS 级联全部分区，重放 no-op 并补台账。
  "$ROOT_DIR/sql/migrations/startup/764_request_logs_tenant_ts_index.sql"
  # 765 (2026-09-30, R16 存储轮): bodies 月分区列存化 + lz4 TOAST +
  # request_stage_events 三死索引（pss 19 天 0 扫描）。
  "$ROOT_DIR/sql/migrations/startup/765_bodies_columnar_storage.sql"
  # 2026-09-30 补登 800/801 升级通道（ec5edcfd7 只落了 installer StartupFiles，
  # 序列通道缺席 → 目录驱动门报「startup migration 801 exists but is missing
  # from the channel files=(...) array」，正是该门注释里点名的 693/699/701/703
  # 复发形态：fresh install 有、存量库升级永远不落地）。
  # 801（原 759，撞号让位后改号）：只 CREATE OR REPLACE 733 建的
  # promote_session_turn_details_hot_to_partition，不跑批量 DELETE、不改
  # 存量分区，重放安全。位置约束同 StartupFiles：必须晚于 733（其目标函数
  # 依赖 733 建的 session_turn_details 表与 hot 表），故排在序列末尾。
  # ★ 2026-11-26 12h 审计轮：★ 800 在本数组里**被登记了两次**（一次在 631 之后
  # ★ —— 那里它的回填依赖 631 加的 providers.deleted_at；★ 一次在这里）★★
  #   ⇒ 按仓内唯一真源 scripts/lib/deploy-surface.sh 的口径（★ 「去重且保留
  #   首次位置」★）★ 生效位置一直是**首次登记处**（631 之后）★ ⇒ ★ 这一处是
  #   **重复登记**、删除它**不改变投递顺序与投递内容**（★ 第二次走到时早已被
  #   台账指纹判为已应用 ★）⇒ 删除，避免「同一文件两个条目」被误读成
  #   「版本键冲突」（★ 唯一性闸按条目计数时会把 800 误判为冲突 ★）。
  "$ROOT_DIR/sql/migrations/startup/801_session_turn_details_duplicate_drain.sql"
  # 2026-09-30 会话存储解耦 v3 S4 前置（802）：session_turn_details 族补
  # (tenant_id, gw_task_id) 部分索引（母表 + hot）。跨租户访问门
  # assertTaskInTenant 的 session 族腿依赖它——缺索引时 EXISTS 判定会对
  # 167 万行母表做顺序扫描。幂等：CREATE INDEX IF NOT EXISTS ×2 + 两条
  # COMMENT ON（重复执行覆盖注释，无副作用）。位置约束同 StartupFiles：
  # 必须晚于 733（建表与分区）与 801（同族），故排在序列末尾。
  "$ROOT_DIR/sql/migrations/startup/802_session_turn_details_gw_task_id_index.sql"
  # 2026-10-01 fresh-install e2e 轮（803-806，canonical 收编四件）：首批登
  # 记进本清单——本轮实证它们此前只进 installer StartupFiles，存量库的
  # sequence 通道是断链的（fresh-install e2e 轮 §五.1「跑脚本会顺带应用 803-806」与当时
  # 的清单不符）。
  #   803 candidate_failure_logs hot 列对账 / 804 credential_model_bindings
  #   context_window 列：均 ALTER TABLE IF EXISTS + ADD COLUMN IF NOT
  #   EXISTS，存量库 no-op。
  #   805 session_dim 全形：CREATE TABLE IF NOT EXISTS + 索引 IF NOT EXISTS
  #   + RLS policy DROP IF EXISTS+CREATE（按生产真库 2026-10-01 实测形态
  #   重建，存量库语义不变）。位置约束（fresh 链内须先于 683）只约束
  #   installer 通道；本清单的服务对象是存量库，session_dim 皆已存在。
  #   806 session_bodies columnar 分区转 heap：仅对「非 heap 且为空」分区
  #   动手；生产/本机 session_bodies 分区全 heap，循环为空集零动作。位置
  #   约束：晚于 708（其 S1A 结构），已满足。
  "$ROOT_DIR/sql/migrations/startup/804_credential_model_context_window_columns.sql"
  "$ROOT_DIR/sql/migrations/startup/805_session_dim_reconcile.sql"
  "$ROOT_DIR/sql/migrations/startup/806_session_bodies_partitions_heap.sql"
  # 2026-10-01 审计十七轮（807）：_request_logs_bodies_hot 删除被同列 UNIQUE
  # 索引 idx_request_logs_bodies_hot_request_id（455/678 建，承重
  # ON CONFLICT (request_id) upsert）全量影蔽的冗余普通索引。DROP INDEX
  # CONCURRENTLY 不允许在事务块内执行——文件带 dbinit:no-transaction 标记
  # 走非事务通道；幂等（IF EXISTS + NOTICE skipping）。位置约束：晚于
  # 455/678（保留侧创建者），排在序列末尾。
  "$ROOT_DIR/sql/migrations/startup/807_request_logs_bodies_hot_drop_duplicate_request_id_index.sql"
  # 2026-10-02 24h 审计第二十八轮（612/808/809，canonical 收编三件）：
  # 本轮独立复审发现 809 接线时未登记本清单——预提交门「最高编号必须在
  # files 数组」红了 60 个提交（提交方绕过）；且该守卫只盯最高编号，
  # 612/808 两条静默漏网（同 803-806 批注的断链形态：只进 installer
  # StartupFiles，存量库的 sequence 通道拿不到）。三条对存量库均可重放：
  #   612 native_responses_capability：CREATE TABLE IF NOT EXISTS 幂等。
  #   808 _request_logs DEFAULT 分区兜底：存在性检查 + NOTICE skipping。
  #   809 instance_release_status nullable release_id：DROP NOT NULL +
  #     偏索引 IF NOT EXISTS，重放 no-op。
  # 534 亦同批收编但位次受 clobber guard 约束——其 ensure_handoff_logs_partition
  # 与 714 同名异体，必须先于 714（见 714 条目上方）；见 710/714 之间。
  "$ROOT_DIR/sql/migrations/startup/612_native_responses_capability.sql"
  "$ROOT_DIR/sql/migrations/startup/808_request_logs_default_partition.sql"
  "$ROOT_DIR/sql/migrations/startup/809_instance_release_status_nullable_release_id.sql"


  # 2026-10-02 SQL 日志审计二十轮（810）：治愈「heap 但无 TOAST 表」的空分区
  # （10-01 列存事故回退/并行轨道往返实验遗留；session_bodies_2026_10 上
  # promote row-too-big ×59/14h 实证）。仅动空分区（count=0），非空分区
  # NOTICE 跳过指路 806/562 通道；幂等（治愈后扫描为空集）。
  "$ROOT_DIR/sql/migrations/startup/810_heap_partitions_toastless_heal.sql"

  # 2026-10-02 SQL 日志审计二十轮（811）：_request_logs / routing_decision_log
  # 分区边界 473 型 UTC 零点污染重建为正典 +08 零点网格（687 姊妹篇；
  # 252 生产 overlap ×8、ensure 2026_11 永远建不出来、11-01 写入时间炸弹
  # 实证）。存储引擎跟随原分区（rdl=columnar 单族）；bak 两遍回灌计数
  # 守恒；幂等（干净边界跳过）。位置约束：晚于 694（时区钉扎正典）。
  "$ROOT_DIR/sql/migrations/startup/811_partition_bounds_shanghai_midnight_repair.sql"

  # 2026-10-02 SQL 日志审计二十轮（812）：model_probe_runs 空列存分区转
  # heap——探针状态更新器 CTID ×114 家族真根因（UPDATE 计划含 ColumnarScan
  # 即被 citus 拒绝，与目标表 AM 无关；R19 归因补全）。三个月分区全 0 行
  # 空壳（活数据在 model_probe_runs_hot=heap），806 同款仅动空分区；幂等。
  "$ROOT_DIR/sql/migrations/startup/812_model_probe_runs_partitions_heap.sql"

  # 2026-10-02 SQL 日志审计二十一轮（813）：supplier_errors 族 AM 归一
  # heap——R20 §五.2「Row-level DELETE 11-06 必炸」经复核为误登记（TTL
  # 实为 689 helper 整分区 DROP，列存安全），但列存残留仍是正典单族之外
  # 的漂移：UPDATE/DELETE/tableoid 读毒面 + ensure 函数 ELSE 分支每小时
  # enforce_columnar_partition 自愈反噬环。两步齐做（689 同款）：先换
  # ensure 函数为 heap 版，再转四分区（空壳 812 通道 / 带数据 689 通道，
  # 2026_09=124,846 行实测）；幂等。三基线函数体同步（新环境从源头 heap）。
  "$ROOT_DIR/sql/migrations/startup/813_supplier_errors_partitions_heap.sql"

  # 2026-10-02 SQL 日志审计二十一轮（814）：v_adaptive_probe_targets
  # recent_passive_failures 死列修复（R21 N2 拍板）——子查询改读
  # candidate_failure_logs_hot（5min 窗 ⊂ 8h promote 保留窗 ⇒ hot 是
  # 精确源且走复合索引；分区父表侧行集恒空=该列自 038 起恒 0）。
  # CREATE OR REPLACE VIEW 列集不变；幂等。三基线+objects 视图同步。
  "$ROOT_DIR/sql/migrations/startup/814_adaptive_probe_targets_hot_subquery.sql"

  # 2026-10-02 s4-audit §9.22（815）：canonical 视图补 origin_stage /
  # token_band / client_forwarded_for 三尾列——token_band 是
  # admin/compression_stats.go 分带聚合的既有读点（此前每调 42703 被
  # 吞掉、仪表盘静默为空）。顶层 view 全量重建为 118 列契约；幂等。
  # 三基线+installer 五点同步（815 曾漏登本通道=守卫红，见 f7f1c97f4）。
  # 2026-10-11 host-first deploy: 815 的重建前置探测要求 _request_logs(_hot)
  # 三列齐备，缺列时静默 skip 但尾部列数对账仍 fail-closed（内部不一致）。
  # token_band 由 542 加列（幂等 ×7）且从未进本序列，host-first 库上必缺
  # ⇒ 登记在 815 之前兜底，消除 skip/对账互斥。
  "$ROOT_DIR/sql/migrations/startup/542_request_logs_token_band.sql"
  "$ROOT_DIR/sql/migrations/startup/815_request_logs_view_stage_band_cff.sql"

  # 2026-10-02 s4-audit §9.46（816）：canonical 视图 client_ip 从 NULL
  # 补位改为 session 侧有源投影（§9.60.6.1 裁决更正落地；252 生产复测
  # 826/826 同值）。【注释订正 R33 域A P3-1：本条原写「CASE 守卫 ::inet 转换
  # 防畸形值打挂全读方」——已被同日 817（§9.64）证伪：字符类
  # ^[0-9a-fA-F:.]+$ 放行 192.168.1/deadbeef 等合法字符集、非法语义值，
  # ::inet 22P02 照打挂全读方；真守卫是 817 的 pg_input_is_valid，816 在
  # 视图链上只是中间形态】幂等。
  # 三基线+installer 五点同步（816 又漏登本通道=探门红，本轮补齐）。
  "$ROOT_DIR/sql/migrations/startup/816_request_logs_view_client_ip_projection.sql"

  # 2026-10-02 s4-audit §9.64（817）：canonical 视图 client_ip 守卫从字符类
  # 正则换语义守卫 pg_input_is_valid(v,'inet')——816 的 ^[0-9a-fA-F:.]+$ 放行
  # 192.168.1/deadbeef/::: 等「合法字符集、非法语义」值，::inet 22P02 打挂
  # 整条视图每读方（恰是 816 声称要防的事故形态）。写侧 ParseIP 门只保新行。
  # 幂等；三基线+installer 同步（817 又漏登本通道=第五次同类遗漏，本轮补齐）。
  "$ROOT_DIR/sql/migrations/startup/817_request_logs_view_client_ip_semantic_guard.sql"

  # 2026-10-02（818）：ursm_node_snapshot_min payload 字段拆分——31 个 hash 键
  # 提升为 typed 列（编号 817→818 避让并行会话迁移撞车，见 7fc0fb879）。幂等
  # 守卫形态；installer 五点已同步（597f65032）但通道腿漏登=第六次同类遗漏
  # （R35 审计 B-F1 实证：本通道数组止于 817，已升级库永远收不到 818/819）。
  "$ROOT_DIR/sql/migrations/startup/818_ursm_snapshot_typed_columns.sql"

  # 2026-10-05 补登 820（与末尾 825-833 一批补登同轮发现）：存量音频模型
  # （ASR/TTS）modality 回填 audio。四个 UPDATE 分别覆盖后缀形态（*-asr /
  # *-tts）、包含形态（*-asr-* / *-tts-* / *-stt-*）、whisper 家族、transcribe
  # 家族。
  #
  # 为什么必须进通道而不只是留在台账：本迁移是**纯数据回填**，只把
  # models_canonical 里 modality='text' 的行升级成 'audio'。已跑过的库不需要
  # 再跑，但**任何从更早快照升级上来的库都需要它**——否则 audio 请求会被
  # 候选过滤（COALESCE(mc.modality,'text') IN ('audio','multimodal')）挡掉，
  # 表现为 503 no_candidate，而上游本身完全健康（小米端点 chat+input_audio
  # 实测可用）。这是纯粹的标注错误，不是能力缺失。
  # 幂等：四段都是 `WHERE modality='text'` 收敛式 UPDATE，重复执行不改变结果。
  "$ROOT_DIR/sql/migrations/startup/820_audio_modality_backfill.sql"

  # 2026-10-03（821）：session_turns 补 is_abandoned 标记列——「开始了却没终态」
  # 在**会话族内**的落点（审计 §9.92，取代被推翻的 819 独立表方案）。
  # 252 实测遗弃率 0.047%/天，丢的是已发生的上游消耗。
  # 不变式：is_abandoned=TRUE ⇔ 这是终态 turn，而其请求在 v1 侧无 t0。
  # 写方（telemetry markAbandonedTurn）fail-open，故本迁移未应用时只是标记缺失。
  # 幂等（ADD COLUMN IF NOT EXISTS + 列集守卫）；母表与 hot 两面都要有。
  "$ROOT_DIR/sql/migrations/startup/821_session_turns_abandoned_marker.sql"

  # ⚠ 本条注释原先写作「（820）」，是 819→820→821 重编号时漏改的错标：820 是
  # 上面的 audio_modality_backfill，与本条无关。2026-10-05 订正。

  # 2026-10-04（822）：session_summaries 健康分待评分捞取查询的部分索引
  # （252 SQL 日志审计 R23）。bg/session_health_worker（10-02 ece68f148 接入
  # 生产）每 60min/实例 tick，无索引支撑时对 58.6 万行表 Parallel Seq Scan
  # +Sort，252 真库实测 25.8-29.4s/次（>1s 慢日志 24h 28 条）。
  # 带 dbinit:no-transaction 标记（CREATE INDEX CONCURRENTLY）；幂等。
  # ⚠ 失败恢复（R41 审计 F7 订正，2026-10-04）：CONCURRENTLY 中断留下 INVALID
  #   索引时，CREATE INDEX CONCURRENTLY IF NOT EXISTS 只会对同名关系发 NOTICE
  #   跳过，**复跑不会清掉 INVALID**。恢复步骤是先
  #   DROP INDEX CONCURRENTLY IF EXISTS idx_session_summaries_health_pending
  #   再重放本迁移（迁移头注释同步口径）。
  "$ROOT_DIR/sql/migrations/startup/822_session_summaries_health_pending_index.sql"

  # 2026-10-04（823）：session_turns/session_turns_hot 两侧同名加 request_status
  # 列——把网关已算好的生命周期标签（success|failure|rate_limited|in_progress）
  # 落进会话族；rate_limited 不可由 success/error_kind 推导（立项理由见迁移头
  # ）。幂等（ADD COLUMN IF NOT EXISTS + hot/parent 列集全等自检）。存量回填
  # 由后台作业（session_request_status_backfill）负责，不在本通道。
  "$ROOT_DIR/sql/migrations/startup/823_session_turns_request_status.sql"

  # 2026-10-04（824）：canonical 视图会话腿 request_status 改由 error_kind
  # 判定——status_code=429 臂在 session_turns 上是死代码（0 行），437,402 条
  # 真限流被报成 failure（§9.160）。幂等判据：viewdef 含 rate_limit_exceeded
  # 字面量即 no-op（R41 冻结前订正：判定臂为 IN ('rate_limit_exceeded',
  # 'key_throttled')，两字面量都来自写侧 EmitRateLimited，见 R41 审计 F1）。
  # 依赖 817 链形与 session_turn_details 族，缺链时 NOTICE 跳过由 db.ensure 重建。
  "$ROOT_DIR/sql/migrations/startup/824_request_status_rate_limited_projection.sql"

  # 2026-10-05（829，Owner 拍板登记）：_request_logs_bodies 从 Citus columnar
  # 退回全 heap 的止血迁移。此前它是「有文件、无通道」——startup 通道数组里
  # 没有它，`apply-db-revision-sequence_test.sh` 的目录驱动不变式因此常驻红
  # （R44 移交第 2 项）。三臂里只有 embeddata/startup 副本是齐的，通道腿缺失。
  #
  # 为什么必须走通道而不是继续挂着：829 的头号作用是把
  # ensure_request_logs_bodies_partition 重定义为**纯 heap**。只要这行改动不
  # 下发，**新建的月分区就继续被建成列存**，而 §9.197.4 实测过 9 个列存分区
  # 的 UNION ALL 子查询计划 **7/7 全部失败**（invalid perminfoindex 0 in RTE
  # with relid 0），同形状的全 heap _request_logs 正常返回 218 万行。也就是说
  # 「不登记」不是一个中性的等待态，它是在持续生产新的故障面。
  #
  # 为什么这条可以安全进通道：幂等（CREATE OR REPLACE / IF EXISTS / DO 守卫，
  # 可安全重放）；**不重写任何数据**——只转换**空**分区，非空分区一律
  # `RAISE NOTICE` 保留并交给 TTL 按月 DROP 消化；锁在 ACCESS EXCLUSIVE 下
  # 复核空值，避免与 promote 并发窗口互踩。代价是 _request_logs_bodies 放弃
  # 列存压缩、新分区按 heap 建，存储占用会上升——这是已知的、被接受的代价。
  #
  # ⚠ 与 830 的 manual-by-design **不是同一类**（R44 明确区分）：830 之所以不
  # 登记，是因为它的 RENAME + CREATE PARENT TABLE 那一半会原地改名一张 10GB+
  # 的活表，**无人值守的升级不该跑它**。829 不改名、不搬数据，所以不具备
  # 「无人值守不可跑」的性质。不要拿 830 的理由来推迟 829。
  # ── 2026-10-05：825-828 补登通道腿（R33 复发族的下一次实例）──
  #
  # 这四条带着**完整的 installer 腿**（go:embed + StartupFiles map，
  # installer/cmd/llm-gw-installer/main.go:765-774 / 1008-1011）落地，却
  # **没有通道腿**。后果不是报错，是静默不投递：**全新安装会拿到它们，
  # 任何在它们之前安装的库永远拿不到**——新装与升级从此分叉。
  #
  # 这正是 R33 在本文件里点名并要求「deliberate, commented edit」的那一类
  # （693/699/701/703 → 815/816 → 817 → 现在 825-828）。R44 记的「通道门
  # 只红在 829 一条」是**首个失败点**，不是**唯一问题**：门在第一个失败处
  # exit 1，829 挡住了 819，819 挡住了 830，830 挡住了 825-828。一次修一个
  # 只会一层层揭开。
  #
  # 为什么可以安全进通道：它们跑的就是 installer 今天在全新安装时已经跑过的
  # 同一批 SQL——不是新的代码路径，只是把同一条路径接到升级上，让升级库与
  # 新装库对齐。这正是通道存在的意义。
  "$ROOT_DIR/sql/migrations/startup/825_modality_graded_verification.sql"
  "$ROOT_DIR/sql/migrations/startup/826_model_baseline_price.sql"
  "$ROOT_DIR/sql/migrations/startup/827_modality_verification_progress_view.sql"
  # 2026-10-06（834）：把 supplier_errors 族三张基表纳入受追踪链。
  # 编号在 828 之后但**位置在它之前**——这个数组按书写顺序执行，而 828 的
  # CREATE VIEW 是真校验（plpgsql 函数体才被 check_function_bodies=off 放过），
  # 缺表即硬失败。实测：缺本条时 828 报
  # `relation "public.supplier_errors_hot" does not exist`。
  # 补迁移而不是登记 startup_known_gaps.tsv 豁免：那份文件的头记录了上一轮
  # 19 条缺口的修法正是「把缺失的迁移加进受追踪链」，豁免只是记欠条。
  "$ROOT_DIR/sql/migrations/startup/834_supplier_errors_base_tables.sql"
  "$ROOT_DIR/sql/migrations/startup/828_supplier_errors_unified_tracked.sql"

  # 2026-10-05：831 补登通道腿（本轮合并期间由并行线落地，第 N 次同型）
  #
  # 与 825-828 完全同型：work_type_model_route.source 列（区分 ACC 拥有与运维
  # 拥有，让 ACC 同步不再抹掉运维在 UI 配的模型路由）带着完整 installer 腿落地
  # （embeddata 副本 + StartupFiles map），却没有通道腿 ⇒ 全新安装拿得到，
  # 在它之前装的库永远拿不到。而这列存在的**全部意义**就是让同步不再抹掉运维
  # 配置，缺了投递腿等于这个修复对老库不生效。
  #
  # 可安全进通道的依据：纯 ADD COLUMN IF NOT EXISTS + CHECK 重建 + CREATE INDEX
  # IF NOT EXISTS + 双账本自登记（ON CONFLICT DO UPDATE），幂等可重放；表只有
  # 22 行；不定义任何函数（无 clobber 链问题）、不 RENAME、不重写大表。
  # 文件自带 BEGIN/COMMIT 与通道内 71 个同类文件一致，psql --single-transaction
  # 下只发 WARNING，不致命。
  "$ROOT_DIR/sql/migrations/startup/831_work_type_route_source.sql"

  "$ROOT_DIR/sql/migrations/startup/829_bodies_columnar_rollback.sql"

  # 2026-10-04（832）：基准价观察源健康台账
  # model_baseline_price_observation_health（连续失败数 / 观察到的模型数）。
  # 缺失时 bg 的 baseline_observation_stale 检查报 42P01。
  # 编号注：本文件落地时占用 830，与并行线的 830_ursm_node_snapshot_min_
  # partitioned 撞号；编号是身份键（de7656806），2026-10-05 合并收口时重排
  # 为 832。幂等：CREATE TABLE IF NOT EXISTS。
  "$ROOT_DIR/sql/migrations/startup/832_model_baseline_observation_health.sql"

  # 2026-10-04（833）：供应商侧四个价格列加非负 CHECK，关掉「负价录入」这个
  # 入口（负价进 v_supplier_price_vs_baseline 会被读成「比原厂便宜 100%」）。
  # 编号注：原占 831，与并行线的 831_work_type_route_source 撞号，同批重排
  # 为 833。幂等 DROP + ADD。
  "$ROOT_DIR/sql/migrations/startup/833_supplier_price_nonneg_check.sql"

  # 2026-10-06（835）：把 system_probe_runs 的 task_type 词表放宽一个值
  # （modality_verify），让多模态定时核实的每一次尝试进自检台账。在它之前，
  # 核实循环是唯一一条「在跑但运维查不到」的链路：语义探针经
  # internal/upstreamurl 直连上游、不产生 _request_logs，进程内尝试台账又随
  # 重启清零。编号注：834 悬空 —— 828（supplier_errors_unified 视图）的底表
  # 只在未受追踪的 deploy/sql/migrations/V371 里定义，受追踪链与基线都不建，
  # 而 828 排在 834 之前 ⇒ 一条编号在后的迁移救不了它。修法待裁决，故 835
  # 取下一个可用号。幂等：DROP CONSTRAINT IF EXISTS + ADD。
  "$ROOT_DIR/sql/migrations/startup/835_modality_verify_probe_ledger.sql"
  # 2026-10-06（836）：重新断言 supplier_errors 族的最终形态（813 的 re-assert）。
  # 根因：813 的文件 sha 与台账存的完全一致 ⇒ 幂等通道每次都跳过它，活库的
  # 列存漂移（3 个分区 + ensure 函数 + 盲掉的 columnar_healthcheck）永远没人修。
  # 本条无台账行 ⇒ 每次部署都跑；自身幂等。必须排在 813 之后。
  "$ROOT_DIR/sql/migrations/startup/836_supplier_errors_heap_reassert.sql"

  # ── 2026-10-07：837-841 补登升级通道腿（R33 同型第 7 次）──
  #
  # 这五条带着完整的 installer 腿落地，却没有通道腿 ⇒ 全新安装拿得到，
  # 在它们之前装的库永远拿不到。契约门连续报红（6 条：5 个迁移各报
  # 「有 installer 腿无升级路径」+ 841 额外触发「最高编号必须在 files 数组」）。
  #
  # ★ 为什么这五条**不是** installer-only by design（因此不进 channel_gap_allowlist）：
  # 上一轮刻意留红，理由是「选哪个取决于设计意图，无从判断」。本轮查证结论是
  # **它们早已在生产 applied 并验证过**，不是「只在新装库跑过」：
  #   · 838  analyze_llm_gateway_table_stats 函数体 2142 B（838 前值 1490）
  #   · 839-B 库函数含 opts_sql_base 与 0.005；当月 11 族分区 heap 5 个 @0.005
  #   · 840  llm_gateway_task_state 存在，最早一行 last_started_at=2026-10-07 15:22:57
  #   · 841  两个函数与两张表均存在；retention 表 0 行、drop_log 0 行、
  #          expired_month_partitions() 返回 0 行 ⇒ 未删任何分区或数据
  #   证据：docs/db-changelog.md「2026-10-07T09:52Z 更正」节（17:52 只读核验）。
  # ⇒ 手动部署已经发生，登记通道只是把**已经生效**的形态补成无人值守可达，
  #   不是新增风险面。这正是通道存在的意义（825-828 / 831 同型）。
  #
  # ⚠ 判据与 830 的区别：830 之所以不登记，是因为它的 RENAME + CREATE PARENT TABLE
  # 会原地改名一张 10GB+ 活表，**无人值守升级不该跑它**。这五条全部不满足那一条：
  # 837 只重建两个 7 天窗口的物化视图（且 db.go 的 Go-ensure 已在每次启动用
  # 「refreshed_at 不得存在」这条负控强制收敛，SQL 腿只是把同一形态补到新装库）；
  # 838/839 只 CREATE OR REPLACE 一个函数体；840/841 只建表与函数，均不重写业务数据。
  "$ROOT_DIR/sql/migrations/startup/837_routing_mv_refresh_state.sql"
  # 838 → 839 必须成对且有序：839 重建的正是 838 那个函数体（839 把当月**堆**分区
  # 交回 autovacuum），两者都要在通道里，否则升级库会停在中间形态。
  "$ROOT_DIR/sql/migrations/startup/838_analyze_skip_frozen_month.sql"
  "$ROOT_DIR/sql/migrations/startup/839_autovac_current_month_heap_handoff.sql"
  # 840：跨实例共享的 analyze 节流槽。与 §10.53 的 advisory 锁正交，删掉这两个函数
  # 后 Go 侧对 42P01 做降级 ⇒ 行为退化为「两台各跑一遍」（回到 10-07 上线前）。
  "$ROOT_DIR/sql/migrations/startup/840_analyze_stats_throttle_slot.sql"
  # 841：月度分区族的分区级 DROP 保留。**建表即为空 ⇒ 迁移应用后行为与今天完全一致**，
  # 真正启用需按族 INSERT 保留月数（业务决定，不在本迁移内）。
  "$ROOT_DIR/sql/migrations/startup/841_monthly_partition_retention.sql"
  # 842（2026-10-07 审计轮补登，837-841 同族复发后一小时）：给 autoroute
  # latest_bucket 聚合补 (credential_id, raw_model, bucket) 索引（runbook
  # §10.106.26）。正常升级通道：落 main 时未登记，最高编号守卫按设计拦下。
  "$ROOT_DIR/sql/migrations/startup/842_credential_model_index_latest_bucket_idx.sql"
  # 856（2026-10-13 随 origin/main 引入，升级腿在本合并轮补登）：给
  # usage_ledger / usage_ledger_hot 建 (ts, tenant_id) INCLUDE(prompt_tokens,
  # completion_tokens, cost_usd, latency_ms, success) 覆盖索引。存量库同样需要它——
  # 缺陷是 iPhone 6s 真机上 /api/usage/summary 与 /api/usage/by-model **任何窗口都 500**
  # （handler 5s 预算掐掉，空载 EXPLAIN ANALYZE 已 2.28s）。现有索引只有 (ts)，
  # 服务过滤不服务取列 ⇒ 6.6 万行全部回堆。
  # 与 842 同款取舍：不加 CONCURRENTLY（分区父表上会被拒），窗口内写被阻塞、
  # 读不受影响，逐分区合计 <900 MB，实测窗口秒级，建议低峰应用。
  # 两条 CREATE INDEX IF NOT EXISTS 均幂等；无表依赖，可放链尾。
  # ★ 2026-11-26 12h 审计轮：★ 856 在本数组里**被登记了两次**（★ 一次在上面
  # ★ 「856（2026-10-13 …本轮补齐五点同步的另一腿）」那一组 ★）★★
  #   ⇒ 按唯一真源 deploy-surface.sh 的口径（★ 「去重且保留首次位置」★）
  #   ★ 生效位置一直是**首次登记处** ★ ⇒ ★ 这一处是重复登记、删除它不改变
  #   投递顺序与投递内容 ★ ⇒ 删除（同 800，★ 避免被误读成版本键冲突 ★）。
  # 2026-10-07 §10.106.28：candidate_failure_logs 两臂补 (ts DESC) 索引。
  # 该族无任何 ts 打头的索引 ⇒ 无过滤的 max(ts) 只能全量扫索引条目
  # （父表 cost 4566 / hot 171，26 倍差），而告警语句 58,001 次调用。
  # 本地同形状实测：加索引前读 55,000 行 2.736ms，加后读 1 行 0.036ms。
  # 2026-10-11 host-first deploy: 843 引用 candidate_failure_logs_hot——
  # 该族由 392 建（幂等 ×23，函数体为旧版，已置于 694/698 之前登记，
  # 见该处注释与 intentional_function_chains 的链序登记）。
  "$ROOT_DIR/sql/migrations/startup/843_candidate_failure_logs_ts_desc_idx.sql"
  # 2026-10-11 host-first deploy: 361b 补 provider_models.source（domain/361
  # 的防御性 ALTER，原通道是 init-local-db/installer，startup 通道从未投递）。
  # 缺列时 gateway 启动 ensure 链在 db open 即 42703（ensure asr catalog seed）。
  "$ROOT_DIR/sql/migrations/startup/361b_provider_models_source_prelude.sql"
  # 2026-10-21（R60 轮，属主拍板「登记 5 个」）：同一族的另外 4 条**也从未被投递**
  # ⇒ 全新安装的库缺 5 个列 ⇒ provider_models.source 缺了 ⇒ **db.Open 的 ensure 链
  # 直接 42703** ⇒ 「全新安装 = 装完即炸」（已实测复现两条真库门）。
  # 全部是 ADD COLUMN IF NOT EXISTS ⇒ 幂等；目标表都由 01-schema 基线建好
  # （或由 351/426 建好）⇒ 放在这里即可，不依赖 374（374 同样未登记，但不需要）。
  #   375/376  offline_activation_requests 补 status / reject_reason / activation_code
  #            （375 自述是「修复 P0: store_pgx.go RejectOfflineRequest() 用了这两个字段，
  #              但 374 迁移文件中漏掉了」⇒ 本条是 374 的补漏）
  #   387     session_embeddings 补 embedding_v2
  #   427     task_type_centroids 补 embedding_model
  "$ROOT_DIR/sql/migrations/startup/375_offline_requests_status.sql"
  "$ROOT_DIR/sql/migrations/startup/376_offline_activation_code.sql"
  "$ROOT_DIR/sql/migrations/startup/387_session_analysis_inference.sql"
  "$ROOT_DIR/sql/migrations/startup/427_task_type_centroids_model.sql"
  "$ROOT_DIR/sql/migrations/startup/893_fresh_install_partition_prereq.sql"
  # 2026-10-21（R72 轮）：把 v_candidate_failure_logs_diagnosis **重新绑回活表**
  # public.candidate_failure_logs。
  #
  # 机制：**视图绑的是关系 OID，不是名字** ⇒ 392 把老堆表改名成
  # candidate_failure_logs_columnar_archive（保留旧数据）并新建同名空分区表时，
  # **既有视图不会跟着换表** ⇒ 它仍绑在老表 OID 上，而 pg_get_viewdef 打印的是
  # 那个 OID 的**当前名字** ⇒ 视图的 FROM 变成 archive 表 ⇒ **新形态的数据对它不可见**。
  #
  # 实测（2026-10-21，只读）：
  #   · 211：视图读 archive ⇒ 0 行，而活表 91,935 行（2026-10-12~10-20）⇒ 恒空；
  #   · 252：392 走「已分区则跳过」分支（从未改名）⇒ 视图读活表 ⇒ 187,907 行；
  #   · 一次性库（基线 + 392）复现：392 之前读 LIVE，392 之后自动变 ARCHIVE。
  # ⇒ **同一个视图在两个生产实例返回不同数据集**。
  #
  # 本条只做 CREATE OR REPLACE VIEW（视图体与仓内两处真相源逐字同形：
  # sql/schema/01-schema.sql 与 sql/objects/views/v_candidate_failure_logs_diagnosis.sql），
  # **不改表、不动数据、不删 archive 表**；archive 表实测三处皆 0 行 ⇒ 重绑不丢历史。
  # 幂等：可重复应用；252 上是同体替换（no-op 语义）。
  "$ROOT_DIR/sql/migrations/startup/894_rebind_candidate_failure_logs_diagnosis_view.sql"

  # 2026-10-21（895，252 PG 日志审计轮）：把 375/376 的三列（status / reject_reason /
  # activation_code）+ 两索引重新交付到升级通道维护的存量库。生产通道
  # deploy-lib/db-changelog.sh 只把 version >= 412 当 pending ⇒ 375/376 永远到不了
  # 252（实测缺列 ⇒ licensing 离线激活管理 SQL 42703）。IF NOT EXISTS 幂等，
  # 新装库（375/376 已应用）上是 no-op；表不存在时 NOTICE 跳过。
  "$ROOT_DIR/sql/migrations/startup/896_offline_activation_requests_columns_reassert.sql"

  # 2026-10-07（844）：给 v_supplier_price_vs_baseline 补两个缓存基准价的投影。
  #
  # 编号注（**本条让位两次**，最终 844）：
  #   · 先占 842，落地前撞上并行线的 842_credential_model_index_latest_bucket_idx
  #     （该条 19:25 先落 origin/main）⇒ 重排为 843；
  #   · 重排后再次撞上并行线的 843_candidate_failure_logs_ts_desc_idx
  #     （该条 20:05 先落 origin/main）⇒ **再**重排为 844。
  # 两次都按同一惯例：**已落 origin/main 者保留原号，后来者让位。**
  # 编号是身份键，同号两迁移会让契约门与台账同时指错对象。
  #
  # ⚠ 教训：本条从落地到推送**一直没上远端**，所以两次撞号都是「本地撞远端」。
  #   ⇒ 判别动作：新建迁移时先 `git fetch && git ls-tree origin/main -- sql/migrations/startup`
  #   看下一个空号，而不是看本地 `ls`。
  #
  # 缺口：826 建的视图只投影 in/out 两个基准价，cache 列只出现在 ADD COLUMN
  # 与 CHECK 段，连 LATERAL 子查询的 SELECT 列表里都没有 ⇒ 缓存基准价即使在库
  # 里非空，也永远进不了 supplier_price_drift。
  # ⇒ 这不是中性的「只写不读」观察缺口，而是功能缺失：2026-10-07 人工拍板把
  #   基准价定为「合理性下限」告警的依据，被指定的四个价里有两个没接进通路。
  #
  # 为什么可以安全进通道：CREATE OR REPLACE VIEW **只在末尾追加 4 列**，
  # 既有列位置/类型/顺序逐字不变（8 个消费文件，无 SELECT * ⇒ 不受影响）；
  # LATERAL 的 JOIN 条件、ORDER BY、LIMIT 1 一字未改 ⇒ 行数与去重行为不变；
  # 幂等（可重放）。⚠ 它会先 ADD COLUMN IF NOT EXISTS 补 credential_model_bindings
  # 的两个 cache 列——实测视图不能引用不存在的列（42703），而全仓没有任何迁移
  # 建过它们（398 只是 SELECT 过，不建列）。
  "$ROOT_DIR/sql/migrations/startup/844_supplier_view_cache_baseline_columns.sql"

  # 2026-10-11（845-851 补登通道腿，本仓审计轮）：这七条此前只做了 installer
  # 五点同步（8429b1524 补 845-848；e47c1102b 落 851），通道腿整段漏登——
  # apply-db-revision-sequence_test.sh 八连红（[1] 最高编号守卫 + [2]-[8]
  # installer-leg-no-upgrade-path）。按 842 先例补登：部署扫描腿本就会按
  # 目录+台账投递它们，登记是元数据补全（顺序/重放/归属的显式记录），
  # 不是新增投递。全部幂等（IF NOT EXISTS / UPDATE...WHERE），可重放。
  # 845：stats 事件 dedup JOIN 补索引。
  "$ROOT_DIR/sql/migrations/startup/845_stats_event_dedup_join_index.sql"
  # 846：session_turns (id) 部分索引 WHERE request_status IS NULL——分区父表
  # 不能 CONCURRENTLY（R46/843 先例），普通 CREATE INDEX，ShareLock 随部署窗口。
  "$ROOT_DIR/sql/migrations/startup/846_session_turns_req_status_backfill_idx.sql"
  # 847（multimedia）：credentials 加 routing_scope（all|text_only|media_only），
  # 多模态路由隔离的候选闸。
  "$ROOT_DIR/sql/migrations/startup/847_credential_routing_scope.sql"
  # 848（multimedia）：billing_unit（token|image|audio_second）与 audio_second
  # 计费列骨架。
  "$ROOT_DIR/sql/migrations/startup/848_billing_unit_and_audio_seconds.sql"
  # 849：session_turns (request_id) 覆盖式部分索引，remaining-count gauge 的
  # t 侧走 index-only；文件自带 BEGIN / SET LOCAL statement_timeout='10min' /
  # COMMIT 防部署期 57014（e3e2b4ef5）。通道按 psql -f 逐文件执行，与
  # 836/837 同形，有先例。
  "$ROOT_DIR/sql/migrations/startup/849_session_turns_req_status_backfill_cover_idx.sql"
  # 850：session_summaries (created_at, session_key) 部分索引 WHERE
  # gw_project_id IS NULL，project_backfill 候选捞取 48h 滚动窗的索引腿，
  # 消除每日 ~6,700s 的「证明无事」空扫。
  "$ROOT_DIR/sql/migrations/startup/850_session_summaries_project_backfill_recent_idx.sql"
  # 851：停用 316 播种的 pii_patterns.ip_address 规则（UPDATE...WHERE 按行名，
  # 幂等）。升级库上 316 早已应用，通道投递有意义；全新安装走安装器通道时
  # pii_patterns 只有空表（316 不在 StartupFiles，是刻意的），兜底是
  # db.go 的 ensurePIIIPAddressRuleDisabled（重启即收敛）。
  "$ROOT_DIR/sql/migrations/startup/851_disable_overbroad_pii_ip_address_rule.sql"
  # 852：models_canonical 列集收编——469 的 context_window 三列 + 478 的
  # reasoning_caps（列/部分索引/列注释），全部 IF NOT EXISTS 幂等。两条迁移
  # 都从未注册进 installer，fresh-install 链静默缺列，admin provider/credential
  # 模型清单的三级覆盖链查询与能力列段 42703 → 500（2026-10-12 llm.itestu.cn
  # 实测）。804 收编了 523 在 cmb 的同款缺口，本条补 models_canonical 半边；
  # 部署链存量库 469/478 早已应用，投递零行为变化。
  "$ROOT_DIR/sql/migrations/startup/852_models_canonical_column_set_reconcile.sql"
  # 486（补登，2026-10-12）：credential_model_bindings.probe_revert_at——486 本身
  # 就是 2026-08-13 为 154 同款 42703 而生的修复，却从未登记进任何通道，
  # fresh-install 链每 ~30s 重演同一报错（本机 host-first 1088 次实测）。
  # ADD COLUMN IF NOT EXISTS 幂等；部署链存量库早已应用，投递零行为变化。
  "$ROOT_DIR/sql/migrations/startup/486_credential_model_bindings_add_probe_revert_at.sql"
  # 857（2026-10-13）：analyze_llm_gateway_table_stats 的「当月列存分区」分支
  # 增加陈旧度闸门。原谓词只看「是不是列存」，不看统计是否新鲜，于是三张当月
  # 列存分区（request_logs_bodies_2026_10 529 MB / 666,124 行等）每轮都被无差别
  # 重扫：实测 40 次调用 mean 256.82 s / max 582.30 s ≈ 171 分钟/天，
  # 且它持有的长快照会让每个 REFRESH MATERIALIZED VIEW CONCURRENTLY 等它。
  # CREATE OR REPLACE FUNCTION 幂等；「从未分析过」那条判据不变。
  "$ROOT_DIR/sql/migrations/startup/857_analyze_columnar_staleness_gate.sql"
  # 858（2026-10-13）：给「会话终态晋级」（claimSessionFinalSuccess）补
  # is_final_success 存在性索引，缺口本体是 **hot 侧有、月度分区侧没有**，
  # 而该语句要逐个探测 4 个月度分区 ⇒ 每次调用摸约 5.1 万索引条目且逐条回堆。
  # 生产实测（62h 窗口）：mean 987.3 ms / 每次 114,159 buffer 页 /
  # 占 llm_gateway 全库数据库时间 4.06%。无表依赖，可放链尾；CREATE INDEX IF NOT EXISTS 幂等。
  "$ROOT_DIR/sql/migrations/startup/858_request_logs_final_success_gsid_idx.sql"
  # Physical body-writer repair, independent of the historical 708 ledger.
  "$ROOT_DIR/sql/migrations/startup/865_session_bodies_kind_reconcile.sql"
  # 861 requires both the hot table (392) and its later aggregation/session
  # columns (617/627/803). Rebuild the view only after those repairs, not at
  # the front of the sequence where a fresh baseline lacks those columns.
  "$ROOT_DIR/sql/migrations/startup/861_candidate_failure_view_absorb_session_id.sql"
  # 869（2026-10-16 retire 轮）：把目录派生列清单**重新确立**为本通道终态体。
  # 缺陷本体：promote_session_turns_hot_to_partition 的硬编码 54 列清单相对
  # hot 的 106 列会静默丢弃 52 列（trace_events / is_final_success /
  # request_delta / identity_hash / system_fingerprint / upstream_* / stream_* …），
  # 每次晋级都丢且不报错、moved 计数照常递增。本机存量已可见：session_turns
  # 229 行 count(trace_events)=0，session_turns_hot 264 行 264 行全带 trace。
  #
  # 排在本数组**末尾**（而非 707 旁边）是关键：本清单里 707 在前、640 在后，
  # 640 为 713 的 client_protocol 前置而登记，却带着旧的硬编码函数体，每次重放
  # 都把 707 的目录派生体覆盖掉。869 落在 640 之后，才不会被同一次重放顶掉。
  "$ROOT_DIR/sql/migrations/startup/869_promote_session_turns_trace_events.sql"

  # ── 870（2026-10-17 24h 审计轮慢 SQL）：usage_ledger 月度对账覆盖索引 ──
  #
  # (request_id, ts DESC) INCLUDE (provider_id, prompt_tokens,
  # completion_tokens, total_tokens, cost_usd)，**建在父表上**。
  #
  # 为什么必须父表 + 不能 ON ONLY：分区是用 `CREATE TABLE ... PARTITION OF
  # usage_ledger` 建的，普通 CREATE INDEX 会级联到现存分区，且未来分区自动继承。
  # 父表上那个既有的 usage_ledger_ts_tenant_cover_agg_idx 是 `ON ONLY` ⇒ 0 字节、
  # 无分区携带；`ON ONLY` 恰好抑制级联，别照抄那个形态。
  #
  # 收益是实测的（同库事务内建索引后 ROLLBACK）：10 月分区 313,546 行
  # 36,480.768ms → 10,082.199ms（−72%），缓冲 355,257 → 66,964（−81%），
  # 转 Index Only Scan；建索引 406,160 行 / 74MB heap 仅 2.693s。
  # PG 不支持在分区父表上 CREATE INDEX CONCURRENTLY，故本文件走普通构建 +
  # lock_timeout=2s（抢不到锁快速失败），建议低峰窗口执行。
  "$ROOT_DIR/sql/migrations/startup/870_usage_ledger_recon_cover_idx.sql"

  # ── 871（2026-10-17/18 轮）：route_incident_events 的 created_at 首列索引 ──
  # 交付时只做了 installer 腿、漏了本通道与台账（apply-db-revision-sequence_test
  # 报「871 exists but is missing from the channel files=() array」实证）——
  # 845-851 八连红的同型缺口，2026-10-18 252 SQL 审计轮补登。
  "$ROOT_DIR/sql/migrations/startup/871_route_incident_events_created_at_idx.sql"

  # ── 872（2026-10-18 252 SQL 审计轮）：credential_model_index 月分区转回 heap ──
  # 白名单已摘（{routing_decision_log}）、ensure 已建 heap 分区（694）、
  # columnar_healthcheck 已报 non-compliant，唯独存量分区从未转换：
  # 5 分钟增量小批量写把列存打成海量微小 stripe（2026_10 121k 行 16308 buffer
  # hits vs 2026_09 301k 行 660 hits），autoroute 刷新语句实测 mean 2310ms
  # （in-repo 第一名），其中 89% 在两个月分区 423k 行的列存扫描。
  # 806/812/813/836 同族先例；详证见迁移文件头。
  "$ROOT_DIR/sql/migrations/startup/872_credential_model_index_partitions_heap.sql"
  "$ROOT_DIR/sql/migrations/startup/873_usage_ledger_ts_cover_cache_agg_idx.sql"

  # ── 874（2026-10-18 S4 停写回归轮）：session_turns(client_request_id) 部分索引 ──
  # 停写后新请求只落 session 家族，getLog 旧的 OR 谓词让 planner 放弃
  # request_id 索引、对全部月分区顺序扫描（154 实测 ~100 万行/3.8GB >30s），
  # /api/logs/:id 超时 500、request-detail 页核心数据全空。代码侧已把 OR 拆成
  # 两段顺序查询；本索引补齐 client_request_id 兜底腿在 session 家族上的
  # 索引（部分索引，实测仅 10.9% 行带值）。详证见迁移文件头。
  "$ROOT_DIR/sql/migrations/startup/874_session_turns_client_request_id_idx.sql"

  # ── 875（2026-10-18）：empty_response_rate_5m 补齐为 typed 列 ─────────────
  # 818 把 31 个 hash 键提升为 typed 列时漏了它，而 store/pipeline.go:132 一直
  # 在读 —— 于是这个被生产代码读取的字段在快照表里只能靠 payload->>'...' 取。
  # 可空无默认值 ⇒ ADD COLUMN 只改目录；lock_timeout=2s 抢不到锁就快速失败，
  # 未拿到锁时事务回滚、什么都没发生，稍后重跑即可。详证见迁移文件头。
  "$ROOT_DIR/sql/migrations/startup/875_ursm_snapshot_empty_response_rate_5m.sql"
  # ── 2026-10-18（§78）前缀覆盖窄索引：三条声明在**分区父表**上的冗余索引 ──
  #
  # usage_ledger 的 (request_id) / (ts) 与 sessions 的 (session_id)，
  # 每一列都是同表更宽索引的前缀（分别被 870 的 recon_cover + 873 的
  # ts_tenant_cache_agg_idx + 两个 UNIQUE 覆盖）。
  # ★ 必须在**父表**上删：ensure_usage_ledger_partition 用
  #   CREATE TABLE … PARTITION OF，会克隆父表声明的每个索引；
  #   只删分区实例的话，下个月建分区时原样长回来（实测每月约 243 MiB）。
  # 守卫在迁移文件内现算覆盖关系，证不出来整条回滚、不删任何索引。
  "$ROOT_DIR/sql/migrations/startup/876_drop_prefix_covered_parent_indexes.sql"

  # ── 877（2026-10-19）：session_turns search_text GIN trigram 索引 ─────────
  # S4 停写后新请求只落 session 家族，而 request_logs_with_current_month
  # 的前两条 UNION ALL 臂就是 session_turns(_hot)。admin/logs.go:540 的搜索
  # 过滤是 `search_text ILIKE '%'||$n||'%'`——**前导通配符**，btree 无法服务；
  # session 族又没有任何 search_text 索引（v1 族有：ensure_request_logs_
  # partition 每个分区建 gin_trgm_ops，本次只是补齐到 session 族）。
  # ⇒ 该谓词退化为对每个 6.4GB 级月分区顺序扫描。
  # 上线代价见迁移文件头（父表上不支持 CREATE INDEX CONCURRENTLY；
  # GIN trigram 构建分钟级，故 statement_timeout 放宽到 10min）。
  "$ROOT_DIR/sql/migrations/startup/877_session_turns_search_text_trgm.sql"

  # ── 878（2026-10-19）：supplier_errors 分区父表 5 条 btree 索引 ─────────
  # supplier_errors_unified 是 admin 错误分析的唯一读入口（hot UNION ALL 历史）。
  # 两臂索引配置完全不对称：hot 有 5 条 btree，月分区一条都没有
  # ⇒ 同一批查询热侧走索引、历史侧对 54MB 分区顺序扫描
  # （211 acc-pg17 实测：1 小时窗查询读满 75,329 行、13.1ms；
  #   凭据列表查询读满 75,329 行出 200 行、60.2ms；
  #   累计 seq_tup_read=69,873,160 而 idx_scan 为空）。
  # 形状照抄 hot 侧同名索引，不重新设计；建在父表上，未来月分区自动继承。
  "$ROOT_DIR/sql/migrations/startup/878_supplier_errors_partition_indexes.sql"

  # ── 879（2026-10-21）：删掉 session_summaries 的重复裸唯一索引 ─────────
  # session_summaries_pkey(PRIMARY KEY(session_key)) 与
  # session_summaries_session_key_uidx(UNIQUE(session_key)) 的 pg_index.indkey
  # 都是 1 ⇒ 键集逐字重复；生产两份各 ~67MiB，而该表持续写入
  # ⇒ 每次写多维护一份 B-tree（写放大翻倍），且点查计划器**优先选裸的那条**。
  # 守卫：只有当**还存在别的**可仲裁唯一索引时才删 —— 表没有主键时
  # 裸 uidx 是 ON CONFLICT (session_key) 唯一的仲裁器，删了写入直接失败。
  "$ROOT_DIR/sql/migrations/startup/879_drop_session_summaries_redundant_session_key_uidx.sql"

  # ── 881（2026-10-20，§144 审计轮补登）：删掉 injection_attack_vectors 上
  # 只写不读的 ivfflat 索引 ──────────────────────────────────────────────
  # 本迁移 2026-10-20 落地时只做了 installer 五点同步、漏了本通道腿
  # （apply-db-revision-sequence_test 对账门实测红：
  #   "startup migration 881 exists but is missing from the channel files=(...) array"）。
  # 生产 schema_migrations 已有 881（部署链 runner 应用），本条目补齐的是
  # 升级通道形态本身，让全新环境与已应用环境的投递路径一致。
  "$ROOT_DIR/sql/migrations/startup/881_drop_attack_vectors_embedding_index.sql"

  # ── 882（2026-10-20，§144 审计轮）：`_request_logs` 负成本部分索引 ──────
  # 根修 bg/routing_health_checks.go recorded_cost_is_negative 的重扫浪费
  # （R51 §3.5 登记的方案 (a)）。252 生产 24h 日志窗实测：该检查每 ~8-9 分钟
  # 顺序扫一遍 43 万行、158 次慢查 / 2,010s（较 R51 轮再 +31%，连续第二轮
  # 抬头）+ 34 次/天被 statement_timeout 击杀；而源已停写（10-13 起）、
  # 全表负成本行 = 0（2026-10-20 实测，10-06 时代的 1,628 条已随退役分区
  # 消失）。部分索引 0 条目、构建秒级；检查变索引探针，canary 语义保留。
  # 建在父表上让未来月分区自动继承（877 台账口径）；fresh-install 月分区
  # 全 heap（01-schema ensure 不带 USING columnar），无列存拒绝面。
  "$ROOT_DIR/sql/migrations/startup/882_request_logs_cost_negative_partial_idx.sql"

  # ── 2026-10-20 auto-route 成本仪表盘的两个活指标切到会话族 ──────────────
  #
  # customer_cost_view.active_concurrent（5 分钟窗）与
  # model_cost_per_task_view.avg_latency_ms（7 天窗）原先读 v1 母表；
  # 860 改名后是 `_request_logs`，而 v1 自 S4 起停写 ⇒ 该族冻结 ⇒
  #   · active_concurrent 是 5 分钟窗 ⇒ 冻结族里没有「最近 5 分钟」的行
  #     ⇒ 任何环境都**恒 0**（活指标恒 0，且无任何错误信号）；
  #   · avg_latency_ms 的 7 天窗只能读到停写那一刻的快照值。
  # 两张视图都只由 baseline 建（startup 迁移里没有），所以存量环境必须靠
  # 这条迁移换定义体；列名/列序/列类型不变 ⇒ CREATE OR REPLACE 可用。
  # ⚠ 会话族 api_key_id 是 text、api_key_model_cost.api_key_id 是 integer
  #   ⇒ 比较必须显式 ::text（否则建视图时报 text = integer）。
  "$ROOT_DIR/sql/migrations/startup/883_session_family_cost_view_metrics.sql"
  # 884：3 张 v_* 分析视图（v_continuation_effectiveness / v_node_switch_analysis /
  # v_timeout_effectiveness）从 v1 裸母表改读会话族。它们读 `_request_logs`
  # （v1 停写且历史已清空 ⇒ 真库恒 0 行、无错误信号），同时是「后期删除
  # _request_logs」的依赖阻塞项；这 3 张是唯一没有任何 API/Go 代码消费的 v1 读面。
  # 会话族 `session_turn_details` 上有全部 6 个细节语义列（真库 1:1 填满）
  # ⇒ 能改读且不丢能力；canonical 视图不投影这 6 列 ⇒ 只能用会话族直连形态。
  # 两条腿 hot ∪ parent UNION ALL（前提：hot ∩ parent 实测无重叠）。
  "$ROOT_DIR/sql/migrations/startup/884_session_family_v_analytics_views.sql"
  # 885：session_turns 父表与 hot 表各加 host（网关实例身份）+ tags（轮次级
  # 标签数组）两列（审计 A5 缺口：全族此前无任何主机/实例列；标签只到 session 级）。
  # ★ 两侧必须同形：迁移 707 的 promote 契约校验比较父表与 hot 的列集合，
  #   只加一侧会让 promote 当场报错、热表永远排不进月分区。
  "$ROOT_DIR/sql/migrations/startup/885_session_turns_host_tags.sql"
  # 886：订正 public.session_bodies 的表注释 —— 430 写下的「使用 columnar
  # 存储格式，配合 zstd 压缩，可省 60-80% 磁盘」是**假注释**：该族自建表起
  # 就是 heap + lz4 TOAST（765:13-21 记录了原因：唯一约束 + ON CONFLICT +
  # UNION ALL 视图族三重互斥 ⇒ 列存不可行；829 记录了列存方案被整体回滚）。
  # 只改 pg_description 一行 ⇒ 零锁零 IO；不改 430 本体（已 applied + 已记账）。
  "$ROOT_DIR/sql/migrations/startup/886_session_bodies_storage_comment.sql"
  # 887：给会话族的 search_text 建**全文检索**腿 —— 表达式 GIN 索引
  # `USING gin (to_tsvector('simple', search_text))`。
  # ★ **不得改用生成列**：promote_session_turns_hot_to_partition 会报
  #   "cannot insert into a generated column" ⇒ 热表永远排不进月分区。
  # ★ 走三段式 CONCURRENTLY（逐分区建 → 建父壳 → ATTACH），与 877 同款。
  # ★ 只给会话族建，不给 v1 族建（v1 族 _request_logs 2026-10-20 实测 0 行
  #   ⇒ 代价为零；且顶层 OR 要求每条参与扫描的关系两条腿都有索引）。
  "$ROOT_DIR/sql/migrations/startup/887_session_turns_search_text_fts.sql"
  # 888：补会话族的 join 索引缺口 —— session_bodies 父表与 hot 表各补一条
  # (tenant_id, session_id, turn_no DESC, request_id)，sessions 补一条
  # (tenant_id, session_id, partition_date DESC)。
  # ★ PG 不支持 ALTER INDEX … ADD COLUMN ⇒ 只能「建新 + 删旧」（先建后删）。
  "$ROOT_DIR/sql/migrations/startup/888_session_family_join_index_gaps.sql"
  # 889：裁决 session_turns.tools 死列 —— **填充**（不删列：710/816/817/824 的
  # 视图投影与 db/request_logs_view_schema.go 的 sessionFamilyProjection 都
  # 引用它）。本迁移只订正 4 条列注释；填充由写路径承担
  # （domains/session/v2/turn_writer.go 的 turnToolsJSONBExpr）。
  "$ROOT_DIR/sql/migrations/startup/889_session_turns_tools_population.sql"

  # ── 890：退役 v1 request_logs 族的**最后一步**（真删表）───────────────────
  #
  # ① canonical 视图 request_logs_with_current_month 去掉第三臂（冻结 v1 体 +
  #    双反连接去重），只剩两臂 session_turns_hot ∪ session_turns；
  # ② 删 4 张 v1-only 视图（…_without_customer_id / …_without_request_class_due_at /
  #    request_logs_bodies_with_current_month / request_logs_bodies_progress）；
  # ③ 删 v1 族全部表（母表带分区一起删）+ hot 表 + 序列；
  # ④ 删只服务 v1 族的分区管理函数与两个触发器函数；
  # ⑤ 把 recent_success_rate / system_health_status 两个**静态读 v1** 的函数
  #    换成会话族形态（前者进的是 provider 的候选查询 ⇒ 不换就是 100% 流量失败）。
  #
  # ⚠ 非空闸：v1 族里有行就 RAISE EXCEPTION —— 那些行是会话族镜像建立之前的
  #    历史，删表即删历史且不可回滚 ⇒ 把"要不要丢历史"交回人。生产（211/252）
  #    若还有 2026-10-16 停写前的历史，本迁移会**拒绝执行**（先归档再删）。
  #
  # ⚠ 本文件按**两种物理名**都写（request_logs 与 _request_logs）：本通道的
  #    runtime adapter（:38-134）会把 `request_logs` 词法改写成 `_request_logs`，
  #    而**安装器不做这个改写**（逐字执行）⇒ 两种名字都试，三条通道都正确。
  #
  # ★★★ 2026-10-21（§143.53）：本条目**已移出自动重放列表**（整行注释掉）。
  #   理由：890 自带**非空闸** ⇒ **天然不可自动重放**（有行就 RAISE）
  #     ⇒ 躺在「每次部署都跑」的列表里 ⇒ ⇒ 自动通道每次部署都撞闸
  #     ⇒ ⇒ 迁移腿立即中止（set -euo pipefail + ON_ERROR_STOP=1）
  #     ⇒ ⇒ **部署中止，且它后面的 891/892 永远上不去**（890 在列表里倒数第二）。
  #   实测（2026-10-21，生产只读）：211 v1 族真计数 35,506 / 35,506 行；
  #     252 38,193 / 23,830 / 22,656 行 ⇒ 两实例的闸都会 RAISE。
  #   ★ 闸本身是**对的**（删表 = 删历史，不可回滚 ⇒ 把决定交回人）；
  #     **错的是它的位置** ⇒ ⇒ 退役必须是**显式的、属主授权的**步骤。
  #   ★ 显式退役步骤：`scripts/retire-request-logs-v1-family.sh`
  #       （--preflight 只读计数 / --defer 登记「不由自动通道执行」/
  #         --execute 真正退役 / --undo-defer 撤销）
  #     ⇒ ⚠ 若要用 --defer 让已存在的库跳过 890，**台账 marker 按 basename 派生**
  #       ⇒ 远端执行时文件名必须保持 `890_drop_request_logs_v1_family.sql`。
  #"$ROOT_DIR/sql/migrations/startup/890_drop_request_logs_v1_family.sql"

  # ── 891（2026-10-20）：会话族负成本部分索引 ────────────────────────────────
  #
  # 根修 bg/routing_health_checks.go recorded_cost_is_negative 检查的**全表扫描**。
  #
  # ★ 起因：890 把 v1 `_request_logs` 族**真删掉** ⇒ **882 给它建的那条同款
  #   索引随表消亡**（索引活不过它的表）；而检查的源随 890 迁到了**会话族**
  #   ⇒ 会话族上**一条 cost_usd 索引都没有**。
  # 实测（本地 PG17 真库）：hot 表 Seq Scan，父表每个分区一次 Seq Scan
  #   （4 个分区），cost_usd < 0 谓词挂在 Filter 上。
  #
  # 形态：两条部分索引（父表 session_turns + hot 表 session_turns_hot），
  #   键序 (ts, credential_id, raw_model_name) 服务 30 天窗范围谓词与
  #   GROUP BY；INCLUDE (cost_usd, cache_read_tokens, prompt_tokens) 让聚合
  #   index-only；谓词 `cost_usd < 0`；条目数 = 负成本行数（实测 0）⇒ 索引几页。
  # 建在父表上 ⇒ 未来月分区自动继承（877 台账口径，882/874 同款）。
  #
  # ⚠ 本文件**不含任何 `request_logs` 词法 token** ⇒ 本通道的 runtime adapter
  #   （:38-134，request-logs-physical-v1 世代探测）对它**零改写**
  #   （实测该正则命中 0 次）⇒ 执行体与源逐字相同。
  "$ROOT_DIR/sql/migrations/startup/891_session_turns_cost_negative_partial_idx.sql"

  # ── 892（2026-10-20）：URSM 快照健康巡检的每日 slot 汇总表（P11，§143.35）──
  #
  # 根修巡检的「每小时重扫 7 天基线」（§143.29 成本 #1：每次 2.9 GB 物理读 /
  # 190 s、26 次成功累计 74 GB）。
  #
  # 形态：表 public.ursm_snapshot_slot_daily
  #   （PK (day, granularity, slot, bucket_ts)）
  #   + 幂等填充函数 public.refresh_ursm_snapshot_slot_daily(days_back, granularity)
  #   ★ 只保留【一个】重载 —— 两个都带默认参数时 f(1) 报 not unique。
  # 迁移内首次回填 8 天 × 两种粒度 ⇒ 表一落地就有完整 7 天基线
  # （否则巡检读到「没有基线」⇒ 全部桶判 NO-BASELINE ⇒ 安静地不再告警。
  #   ★★ 那比「慢」更坏：巡检从「慢」变成「失明」，而外部完全看不出来）。
  #
  # ⚠ 顺序前提：源表 ursm_node_snapshot_min 由 **baseline** sql/schema/01-schema.sql 建
  #   （★ 453_ursm_v2_node_snapshot_min.sql **未在任何通道登记** ⇒ 已被 baseline 吸收；
  #    892 只用 baseline 的 snapshot_ts 一列 ⇒ **不依赖** 818 的 typed 列）
  #   ⇒ baseline 先于任何迁移执行 ⇒ **无迁移间顺序依赖**。
  # ★ 与 830（把源表分区化，`.skip` 手工执行）**无关** ⇒ 两者可独立授权。
  #
  # ⚠ 本文件**不含任何 `request_logs` 词法 token** ⇒ 本通道的 runtime adapter
  #   （:38-134）对它**零改写** ⇒ 执行体与源逐字相同。
  "$ROOT_DIR/sql/migrations/startup/892_ursm_snapshot_slot_daily.sql"

  # ── 2026-10-16 孤儿迁移 044 补登（health_source 白名单缺 probe_now）──────
  #
  # 044_health_source_probe_now.sql 早就写在 sql/migrations/startup/ 里，注释把
  # 症状写得很清楚，但**从未**进入本通道的 files=()，也没进 installer 的
  # StartupFiles（后者只收 478+ 的迁移，0xx 段被 baseline 吸收，而 baseline 里的
  # 约束同样是旧形态）—— 于是它在任何环境都不会被执行。
  #
  # 后果不是"少了点什么"，而是**写入持续失败**：bg/credential_probe_v2.go 的
  # ProbeNow 快路径写 health_source='probe_now'（:2180 / :2198），而
  # chk_credentials_health_source 只放行 ['models','probe','mixed','none',
  # 'fast_reprobe'] ⇒ 每次探测都撞
  #   ERROR: new row for relation "credentials" violates check constraint
  #   "chk_credentials_health_source" (SQLSTATE 23514)
  # 探针写不回状态 ⇒ quota_state / availability_state 永远停在旧值 ⇒ 该凭据
  # 绑定的全部模型被路由候选 SQL（provider/client.go 的
  # quota_state NOT IN ('permanently_exhausted',…)）排除。
  #
  # 本机实测：cred=3 在 2680 部署后的 22 分钟里已失败 22 次，全部只命中 cred=3。
  #
  # 排在本数组**末尾**：044 是纯 DDL（DROP CONSTRAINT IF EXISTS + ADD），
  # 幂等、不带函数体、不依赖任何前序迁移的派生结果，位置无关；放末尾可确保
  # 它看到的是前序全部重放完的最终表形态。
  "$ROOT_DIR/sql/migrations/startup/044_health_source_probe_now.sql"

  # ── 880（2026-10-20）：session 写路径的超时预算对齐到 2000ms ─────────
  #
  # 缺陷本体（实测，非推断）：
  #   · internal/sessionv2mirror/hook.go 的注释写着「raise the default budget to
  #     2000ms」，常量也确实提到了 2000 —— **但那次修复从未生效**。
  #   · settings.GetPlatformInt 的解析顺序是 DB → env → spec.Default → 代码
  #     fallback；spec.Default 命中时代码里的常量走不到，而这条的 spec.Default
  #     一直是 500 ⇒ 实际预算一直是 500ms。
  #   · 500ms 撑不住一次 shadow write 的串行步骤（维度写→turn→details→bodies→
  #     summaries）⇒ 细节层写超时 ⇒ **正文一行不落**、整笔写走 outbox 异步
  #     重放 ⇒ turn_no 与请求顺序错位、trace 丢失。**全是静默失效。**
  #
  # 这条迁移把「已持久化过且偏小」的预算抬到 2000（偏大的值保留，不覆盖运维
  # 的手工调优）；spec.Default 的同步改动见 settings/spec_sessions_v2.go，
  # 两处的一致性由 settings/session_write_timeout_default_test.go 钉住。
  #
  # ⚠ 本迁移**只管预算**。同一轮查出的另一个叠加根因（本机 PG 的
  # shared_buffers=400kB ⇒ 每条语句规划 ~1s）属环境，不在迁移范围内 ——
  # 不改它，症状依旧。详见 docs/audit/2026-10-20-request-logs-session-turns-复核轮.md。
  "$ROOT_DIR/sql/migrations/startup/880_session_write_timeout_budget.sql"

  # ── 895（2026-10-22）：11 张 domain 链的表补 startup 通道镜像 ────────────
  #
  # 缺陷本体（实测，非推断）：这 11 张表**只有 domain 通道建**
  #   （domain/035_credential_state_management.sql / 132_client_profile.sql /
  #    133_provider_reputation.sql / 134_tool_execution.sql /
  #    135_approval_routing.sql / 220_feishu_bot_routing.sql /
  #    331_session_state_and_rotations.sql），
  #   而 **domain 链从来没有在生产上跑过** —— 生产只跑本通道 + installer 的
  #   StartupFiles，**domain 通道两者都不含**
  #   ⇒ 生产 252 的 `schema_migrations` 里 domain 链的号**一个都没有**
  #   ⇒ 那 11 张表在生产上**一个都不存在**
  #   ⇒ 而它们**都有 Go 生产读写点**
  #   （domains/credentialstate / domains/session / domains/dbdegradation /
  #     domains/credential / admin/… 等）
  #   ⇒ 相关功能在生产上因缺表而 42P01。
  #
  # 逐张核对过**基线**（sql/schema/01-schema.sql）与**全 sql/ 树**：
  #   ★ 这 11 张表**基线一个都没有建** ⇒ 全部要由 895 新建。
  #   ★ 同批域链源文件里的**兄弟表不镜像**：tool_usage_stats /
  #     approval_routing_rules / credential_state_log **已由基线建**
  #     （01-schema.sql:17738 / :5550 / :6774）⇒ 镜像会与基线抢同名对象；
  #     notification_send_log 基线未建但**全仓 Go 零读写点** ⇒ 不在本条口径内。
  #
  # 形态：**逐字照抄域链源文件**（列/类型/默认值/NOT NULL/CHECK/外键/唯一约束/
  #   主键/索引/注释/序列），并补齐域链没有的依赖：6 个触发器函数 + 7 个触发器
  #   （基线里**一个都没有** ⇒ 不补则触发器建不出来）。
  # 幂等：CREATE TABLE/INDEX IF NOT EXISTS + CREATE OR REPLACE FUNCTION
  #   + DROP TRIGGER IF EXISTS + CREATE TRIGGER ⇒ 可重复执行。
  #
  # 顺序前提：**不依赖任何其它 startup 迁移** —— 外键目标 public.credentials
  #   由**基线**建 ⇒ 生产已存在 ⇒ 排在本数组**末尾**即可。
  #
  # ⚠ 本文件**不含任何 `request_logs` 词法 token** ⇒ 本通道的 runtime adapter
  #   （:38-134，request-logs-physical-v1 世代探测）对它**零改写**
  #   （实测该正则命中 0 次）⇒ 执行体与源逐字相同。
  "$ROOT_DIR/sql/migrations/startup/895_domain_chain_startup_images.sql"

  # 2026-10-23（897，会话族 final_success 自愈轮）：给 session_turns 族的
  # hot 排水（promote_session_turns_hot_to_partition）补上**自愈步**。
  #
  # 病灶（★ 252 共享库 2026-10-23 生产定点实测）：
  #   父表与 hot 表各有同构的部分唯一索引
  #     (tenant_id, session_id, partition_date) WHERE is_final_success
  #   而 promote 的**去重**键是 (tenant_id, request_id) ⇒ ⇒ 看不见那条冲突
  #   ⇒ ⇒ 批次里的冲突行撞 uq_session_turns_final_success ⇒ **23505**
  #   ⇒ ⇒ 原子 CTE **整批回滚、零行搬走** ⇒ ⇒ 且批次按 ts 升序 ⇒ 那个坏行
  #   每批必含 ⇒ ⇒ **每个 tick 必败** ⇒ ⇒ hot 表无限涨 + 父表停止接收冷行
  #   ⇒ ⇒ 父表的唯一写入路径就是 promote ⇒ ⇒ **父表饿死**。
  #
  # ★ 血缘：迁移 695 给 v1 request_logs 族的 promote 加过同款 demote 步；
  #   而 890 把那个族退役了 ⇒ ⇒ 自愈没随族迁走 ⇒ ⇒ 真正有同款病灶的会话族
  #   一直没有它 ⇒ ⇒ **这不是「新 bug」，是「族退役时迁移动作漏了一步」**
  #   ⇒ ⇒ 修法样板（695）仍在仓内。
  #
  # 修法：与 695 逐字同款 —— 在**批次选取之前**把「父表已持有该键 mark」的
  #   hot 行降级为 is_final_success=FALSE（语义「输家 = superseded，历史不改写」
  #   ⇒ ⇒ 零语义变更）。基线是 **869**（★ 生产现行体）⇒ 函数体整段来自 869、
  #   只插入一处 demote ⇒ ⇒ 并保留 869 的「目录派生列清单 + 形状守卫」两道牙。
  #
  # ★ 幂等：demote 只降级「父表已持有同键 mark」的 hot 行 ⇒ 第二次跑 moved=0。
  # ★ 真库实测（一次性库，A/B/C 三段）：无 demote 时报 23505（约束名与生产
  #   逐字一致）且整批回滚；装上后 demote 1 行、moved=1、先到者的 mark 原样
  #   保留；第二次 moved=0。回滚脚本（down）= 重放 869 ⇒ **回滚 = 回到故障**。
  #
  # ★ 本条**只落仓**；★ 生产应用需属主另行授权。
  "$ROOT_DIR/sql/migrations/startup/897_session_turns_promote_final_success_self_heal.sql"

  # ── 2026-10-23（§143.97，会话族 hot 排水轮）：session_bodies_hot 的两条缺口 ──
  #
  # 898：补上 public.session_bodies_hot 的 **ts 首列索引**。
  #
  # ★ 病灶（★ 252 共享库 2026-10-23 生产只读实测）：该 hot 表的 6 个索引中
  #   **没有一个以 ts 为首列** ⇒ 批次选取走 **Seq Scan + Sort**（实测 cost
  #   1602~1623）；★ 对照组 session_turns_hot **有** idx_session_turns_hot_ts
  #   (ts, id, partition_date) ⇒ 走 **Index Only Scan**（cost 219~385）。
  #
  # ★ ★ **交付缺口（带精确失败点）**：614 @ 6973a9fb8（= 生产
  #   schema_migrations 记账时刻 2026-08-29 16:48:05 那一版）把该索引定义成
  #   partial index 带 `WHERE ts > now() - interval '8 hours'` 谓词 ⇒
  #   **now() 非 IMMUTABLE** ⇒ PG 拒绝 ⇒ **该索引从未建成**，且它**后面**
  #   同文件的 idx_session_bodies_hot_partition_date 也从未执行；⇒ 而它
  #   **前面**的 _lookup / _request 建成了 ⇒ ⇒ 与生产现状**逐条吻合**。
  #   ⇒ 2026-09-03 的 368202126 修掉了 now() 谓词，但 **614 的台账已记为
  #   applied ⇒ 修复永远到不了生产**；⇒ 且 614 **不在本通道 files=() 里**
  #   ⇒ 通道也不补 ⇒ **双通道都到不了** ⇒ 这就是「台账说已应用 ≠ 实际对象
  #   是那一版」的实例。
  #
  # ★ 另一条独立通道也拿不到它：707b（**在**本通道里）用
  #   `LIKE public.session_bodies INCLUDING ALL` 建 hot 表 ⇒ 索引集**继承自
  #   父表** ⇒ 而父表上**没有** ts 首列索引（862 只给 session_turns /
  #   _request_logs 的父表加了 idx_*_ts）⇒ ⇒ LIKE 也拷不出 ts 索引
  #   ⇒ 必须有一条新迁移直接建它。
  #
  # ★ 形态：照抄仓内样板 idx_session_turns_hot_ts ⇒ (ts, id, partition_date)。
  # ★ 用 CONCURRENTLY（888 第 2 段同款）：hot 表是**活写表**（bodies_writer
  #   持续写入，pg_stat_statements 实测 72,813 次 INSERT / mean 20.2ms）
  #   ⇒ 普通 CREATE INDEX 会在构建期持 ShareLock 阻断写入。
  #
  # ⚠ **诚实边界**：本索引**不**是 60s 超时的解。★ 实测批次选取只花 30ms
  #   （Sort quicksort 4198kB，**未溢写** ⇒ ★ 早前「12.29× 溢写」的结论是
  #   量具口径错，已作废）；★ 60s 的去向在**写侧**（实测 ≈79ms/行：154 日志
  #   511 行耗 40.45s）⇒ 本条消除的是「批次选取随表体量线性劣化」这个
  #   **放大器**，是**前置条件**而非 60s 的解。
  # ⇒ ★ 本条**只落仓**；★ 生产应用需属主另行授权。
  "$ROOT_DIR/sql/migrations/startup/898_session_bodies_hot_ts_index.sql"

  # 899：把 promote_session_bodies_hot_to_partition 的**生产现行体**下沉成
  #   迁移（★ session_bodies 族的 copy-gap 修复）。
  #
  # ★ 病灶（★ 2026-10-23 生产只读实测 prosrc 指纹）：活库上装的是**裸
  #   ON CONFLICT DO NOTHING**（无仲裁目标）+ reconciled CTE + 形状守卫 +
  #   try-lock 的形态（src_len=3486）⇒ 这个形态**逐字等于** db/db.go 的
  #   ensureSessionBodiesPromoteDrain（db/db.go:3984-4095，启动链
  #   db/db.go:527 ⇒ **每次网关启动都重装一次**）⇒ ⇒ **它只活在 Go 源码里，
  #   不在任何迁移里**。
  #
  # ★ 而仓内四版迁移（615/626/638/708）**全是**带仲裁目标的
  #   `ON CONFLICT (id, partition_date) DO NOTHING` ⇒ ⇒ **「只跑迁移不启 Go」
  #   会把 708 的形态装回生产** ⇒ ⇒ 而 708 的仲裁目标**不覆盖**父表的
  #   session_bodies_tenant_request_partition_key UNIQUE (tenant_id,
  #   request_id, partition_date) ⇒ ⇒ **23505 复发 + 毒丸行卡死 hot 窗口**
  #   （2026-09-17 PG 日志审计 65 轮实测，逐字记录在 db/db.go:3965-3972）
  #   ⇒ ⇒ **修法只活在 Go 侧 ⇒ 修法在通道路径上无效**。
  #
  # ★ 函数体**逐字等于生产现行体**（纪律同 897：基线必须是生产现行体）⇒
  #   ⇒ **语义零变更**；本条只做一件事：把这个形态从「只活在 Go 源码里」
  #   变成「也活在迁移里」。
  # ★ 签名不变 ⇒ CREATE OR REPLACE 是替换、不是新增 ⇒ 无重载残留、调用方
  #   零改动。
  #
  # ★ ★ **链序要求**：708（在本通道里）与 899 都会重定义这个函数 ⇒ 必须
  #   登记进 intentional_function_chains，链序 = 投递序、**899 必须是最后
  #   一项**（它是活库里应有的终态体）。615/626/638 **不在**本通道 ⇒ 不进链。
  # ⇒ ★ 本条**只落仓**；★ 生产应用需属主另行授权。
  "$ROOT_DIR/sql/migrations/startup/899_session_bodies_promote_body_sink.sql"

  # ── 2026-10-23（llmgo 生产页面修复轮）：free-discovery 503 与 keys 使用统计超时 ──
  #
  # 900：把 FreeDiscovery 数据模型（084 + 087 的列）**再投递**给升级通道库
  #   （896 同款交付缺口修复）。
  #
  # ★ 交付缺口：deploy-lib/db-changelog.sh 只把 version ≥ 412 视为 pending
  #   ⇒ 084（<412）从未到达任何生产库；db-changelog 084 行自证
  #   「applied+verified (本地 llm-gateway 库, psql 手动应用)」⇒ 只在本地
  #   开发库手动应用过。⇒ 生产共享库（172.16.2.210:5432/llm_gateway）实测
  #   无 provider_templates / discovery_tasks / discovery_results
  #   ⇒ R39 的 ProviderTemplatesProvisioned()=false ⇒ 网关启动不接线
  #   ⇒ /api/free-discovery/* 一律 503 "database disabled"
  #   （245 journal 2026-10-23 逐字佐证："provider_templates absent
  #   (freediscovery not provisioned); skipping 087 health-feedback ensure"）。
  # ★ 形态：逐字复用 084 的幂等 DDL（CREATE TABLE IF NOT EXISTS /
  #   ADD COLUMN IF NOT EXISTS / DO 块自守卫）+ 并入 087 的三个健康反馈列。
  #   全新安装链此前同样缺这三张表（084 不在任何通道）⇒ 本条同时登记进
  #   installer StartupFiles 补齐新装路径；升级库全 no-op。
  # ★ Post-condition：三表在位且 RLS 启用 ⇒ 网关下次启动自动接线，
  #   free-discovery 503 消失，无需其它改动。
  "$ROOT_DIR/sql/migrations/startup/900_freediscovery_schema_reassert.sql"

  # 901：给分区父表 public.usage_ledger 补 (api_key_id, ts DESC)
  #   WHERE api_key_id IS NOT NULL 部分索引。
  #
  # ★ 病灶（★ 生产共享库 2026-10-23 只读实测）：usage_ledger_2026_09
  #   （742 MB）/ _2026_10（345 MB）的既有四组索引首列全是 request_id /
  #   tenant_id / ts，**没有 api_key_id** ⇒ /api/usage/{id}、/{id}/models、
  #   /{id}/trend 三端点的 `WHERE api_key_id=$1 AND ts 范围` 只能走 ts 首列
  #   索引 + api_key_id Filter ⇒ EXPLAIN ANALYZE 实测「7 天窗口内 0 行的
  #   key 73」耗 **6,983 ms**（每 worker 移除 64,822 行）⇒ keys 详情页
  #   使用统计在负载窗口整体超时（"query failed"）。
  # ★ 形态照抄 hot 侧既有样板 usage_ledger_hot_api_key_id_ts_idx
  #   (api_key_id, ts DESC) WHERE api_key_id IS NOT NULL（逐列一致）。
  # ★ 普通 CREATE INDEX（分区父表不支持 CONCURRENTLY）+ SET LOCAL
  #   lock_timeout='60s' / statement_timeout='10min'（891 同款：lock_timeout
  #   只管锁等待，statement_timeout 防共享 PG 30s 服务端掐长构建后永不记账）。
  "$ROOT_DIR/sql/migrations/startup/901_usage_ledger_api_key_id_ts_idx.sql"

  # ── 2026-10-24（R146 存储效率轮 §143.102，P5 落地）：stats_event_dedup 索引合并 ──
  #
  # 902：pkey 换体 UNIQUE(event_id) INCLUDE(occurred_at)，删除 845 所建的
  #   (event_id, occurred_at) 复合索引（252 只读实测：pkey 114 MB + 复合 151 MB）。
  #
  # ★ 冗余证明：pkey(event_id) 保证全表 event_id 唯一 ⇒ 复合键第二列从无
  #   「同 event_id 第二行」可排序；151 MB 那条相对 pkey 的唯一增值是 covering
  #   ⇒ INCLUDE 体 pkey 完整承接 ⇒ 两索引合一，净省 ~114 MB。
  # ★ 消费方逐个过（本地一次性库实测，脚本
  #   scripts/local/143102_p5_dedup_pkey_include_local_experiment.sql）：
  #   event_writer 的 ON CONFLICT (event_id) 仍工作（INCLUDE 不参与唯一性
  #   推断）、rollup/reconciliation 四处双列等值 JOIN 仍 Index Only、
  #   唯一性不变式仍强制；换体在 DO 块同事务内完成（写者无感）。
  # ★ 形态：dbinit:no-transaction + CREATE INDEX CONCURRENTLY + 兜底 DROP tmp
  #   （无守卫重跑会留孤儿，实验阶段 4 抓出后补）+ lock_timeout=60s（882/888
  #   同款，startup_ddl_lock_guard_gate 钉住强锁 DDL 必须带 lock_timeout）。
  # ★ ★ 本条**只落仓**；★ 生产应用需属主另行授权。
  "$ROOT_DIR/sql/migrations/startup/902_stats_event_dedup_pkey_include.sql"

  # ── 2026-10-24（R84 慢端点归因轮）：public.sessions 补排序索引 ──
  #
  # 903：(updated_at DESC, session_id DESC) 索引。
  #
  # ★ 病灶（252 生产只读实测，2026-10-24）：GET /api/admin/turns/sessions
  #   生产恒 500（2833 基线 REPEAT=5：500,500,500,500,200，
  #   min 30.003s / med 30.013s / max 54.510s；pg_stat_statements 抓到
  #   真实生产 SQL：calls=1 total=24904.6ms rows=21）。
  # ★ 根因：排序键 (updated_at DESC, session_id DESC) **没有任何索引能提供
  #   该序**（既有 idx_sessions_status 需 status 等值、
  #   idx_sessions_tenant 是 created_at）⇒ 规划器只能 Seq Scan + top-N Sort
  #   ⇒ Sort 必须把 439,106 行全部物化才能吐出第一行 ⇒ Limit 无法提前停
  #   ⇒ 整条 JOIN 链跑满（去重 SubPlan 439,570 次循环 ≈10.5s +
  #   session_dim JOIN ≈4.2s + session_summaries JOIN ≈1.6s + JIT ≈2.8s）。
  # ★ 一条被否证的路线（别再试）：只补 session_titles(scoped_session_id)
  #   —— 单变量 A/B 实测该 LATERAL 只占 8.25s / 32,089.911 ms（26%）⇒
  #   救不了本端点。
  # ★ 修复效果（事务内建索引 + EXPLAIN ANALYZE + ROLLBACK，生产零持久变更）：
  #   生产查询原样 32,089.911 ms → **3.639 ms**，shared hit 9,876,509 → 640。
  # ★ 口径零变化：不改任何查询；同一 REPEATABLE READ 快照内两个结果集
  #   22 行（含表头）逐字一致。
  # ★ 普通 CREATE INDEX（分区父表不支持 CONCURRENTLY）+ SET LOCAL
  #   lock_timeout='60s' / statement_timeout='10min'（891/901 同款）。
  #   public.sessions 是热写表（session_aggregator.go:216 每请求一次
  #   upsert）⇒ 构建期 SHARE 锁阻塞该分区写 ⇒ 落在低峰窗口。
  "$ROOT_DIR/sql/migrations/startup/903_sessions_updated_at_session_id_index.sql"

  # ── 2026-10-27（R89 inspector-stats 慢端点归因轮）：两条部分索引 ──
  #
  # 904：inspector-stats 的 L2/L3 两条聚合腿的部分索引。
  #
  # ★ 病灶（252 生产只读实测，2026-10-27）：GET
  #   /api/admin/sessions/inspector-stats 的两条聚合腿**都没有时间窗**
  #   ⇒ 都是全表聚合：
  #     L3 `status='closed' AND closed_at >= CURRENT_DATE`
  #        → 全扫 90 万行 session_dim 再丢掉 100%（Rows Removed by Filter: 301,024）
  #     L2 `AVG(health_score) WHERE health_score IS NOT NULL`
  #        → 全扫 86 万行 session_summaries 再丢掉 55 万行
  #          （Rows Removed by Filter: 184,361）
  # ★ 根因：session_dim 的 7 条既有索引没有一条含 closed_at；
  #   session_summaries 的 19 条里只有 health_score IS **NULL** 侧的
  #   idx_session_summaries_health_pending ⇒ NOT NULL 侧无索引可承接。
  # ★ 修复效果（事务内建索引 + EXPLAIN ANALYZE + ROLLBACK，生产零持久变更）：
  #   L2 389.373 ms → 119.706 ms；L3 195.432 ms → 0.100 ms；
  #   索引体积 8,192 B + 2,120 kB。
  # ★ 口径零变化：本迁移**不改任何查询**，只加索引 ⇒ 结果集取值不变。
  # ★ 两张表都不是分区表 ⇒ 可用普通 CREATE INDEX（仍不用 CONCURRENTLY：
  #   startup 迁移默认在事务里跑）+ SET LOCAL lock_timeout='60s' /
  #   statement_timeout='10min'（903 同款）。两张都是热写表 ⇒ 构建期持
  #   SHARE 锁阻塞该表写入 ⇒ 落在低峰窗口。
  "$ROOT_DIR/sql/migrations/startup/904_inspector_stats_partial_indexes.sql"

  # ── 2026-10-24（R92 稀有过滤 500@30s 轮）：model 维度复合索引 ──
  #
  # 905：`?model=` 这类**稀有**轮次级过滤的索引。
  #
  # ★ 病灶（252 生产只读实测，2026-10-24）：GET /api/admin/turns/sessions
  #   带 `?model=` 时**恒 500@30s**。build 2841（R90 的两腿 EXISTS 已上线）
  #   直连 REPEAT=3：
  #     ?limit=20                       200 200 200   0.878 0.155 0.111 s
  #     ?limit=20&api_key_id=105        200 200 200   9.576 0.216 0.151 s
  #     ?limit=20&model=deepseek-ai%2F…  500 500 500  30.008 30.007 30.018 s
  #     ?limit=20&provider=14           200 200 200   0.358 0.100 0.080 s
  #     ?limit=20&status_code=500       200 200 200   0.554 0.181 0.153 s
  #   ⇒ ★★ R90「四条全修」的结论被证伪（只有 model 那条仍 500）。
  # ★ 真因不是「形状」而是**稀有过滤值 ⇒ 外层会话深扫**：该 model 命中
  #   458 轮 / **30 个会话**，而 public.sessions 有 441,112 个会话；列表是
  #   `ORDER BY s.updated_at DESC LIMIT 21` ⇒ 必须扫到凑够 21 行
  #   ⇒ EXPLAIN 实测外层 Rows Removed by Filter: 72,455 + 277,899 = 350,354。
  # ★ 修复效果（事务内建索引 + EXPLAIN ANALYZE + ROLLBACK，生产零持久变更）：
  #   model（稀有） 30,008 ms → 8.0 ms；provider='14' 358 ms → 48.6 ms；
  #   status_code=500 554 ms → 249.6 ms。
  # ★ 只给 model 建索引：provider n_distinct=20、status_code n_distinct=8
  #   ⇒ 没有选择性 ⇒ 给它们建索引会让规划器更倾向「轮次驱动 + 大哈希构建」
  #   ⇒ 实测退化到 10,080 ms。
  # ★ public.session_turns 是**分区热写表** ⇒ 分区父表不支持 CONCURRENTLY
  #   ⇒ 普通 CREATE INDEX（仍不用 CONCURRENTLY：startup 迁移默认在事务里跑）
  #   + SET LOCAL lock_timeout='60s' / statement_timeout='10min'（903/904 同款）。
  #   实测构建 18,512 ms（父表）+ 28 ms（hot）⇒ ★ 这 ~18.5 秒里
  #   session_turns 的写入被 SHARE 锁阻塞 ⇒ 落在低峰窗口。
  "$ROOT_DIR/sql/migrations/startup/905_turns_session_model_index.sql"

  # ★ R94：给「会话列表的 api_key 回填」补**部分索引**
  #   （WHERE api_key_id ~ '^[0-9]+$'）⇒ 探针流量（api_key_id 全 NULL）
  #   在索引里一行都没有 ⇒ Index Only Scan ⇒ 实测 1,350~1,569 ms → **4.57 ms**。
  #   ★ 谓词必须与 db.SessionFamilyAPIKeyIDNumericPredExpr 逐字一致。
  #   ★ 普通 CREATE INDEX（仍不用 CONCURRENTLY：startup 迁移默认在事务里跑）
  #   + SET LOCAL lock_timeout='60s' / statement_timeout='10min'（903/904/905 同款）。
  #   实测构建 6,026 ms（父表）+ 21 ms（hot）。
  "$ROOT_DIR/sql/migrations/startup/906_turns_api_key_numeric_partial_index.sql"

  # ★ R96：routing_analytics_source 换成「会话族两腿 + LATERAL 回定位」
  #   ⇒ 消除刷新链里 45 万行 session_turn_details 顺序扫
  #   （252 实测中位 4,482.8 ms → 2,270.8 ms；口径逐行等价 EXCEPT ALL 0/0）。
  #   ★ 零 DDL：只做 CREATE OR REPLACE VIEW（实测 245 ms；保留 OID ⇒ matview 依赖不动）。
  "$ROOT_DIR/sql/migrations/startup/907_routing_analytics_source_lateral.sql"

  # ── 2026-10-24（R147 存储效率续轮，㉘ 代码面核对后裁决）：
  #    route_incident_events 零消费方索引删除 ──
  #
  # 908：删除 idx_route_incident_events_type_created (event_type, created_at DESC)
  #   （252 只读实测 110 MB / idx_scan=1，stats reset 10-18 起 5.2 天窗口）。
  #
  # ★ 判决链（代码面核对，三个低扫描索引里唯一可删的一个）：
  #   · 全仓 Go 代码无任何 event_type 谓词查询本表（requestjourney 的
  #     event_type 是 request_state_transitions，另一张表）；
  #   · 历史上唯一使用者（30 天留存 DELETE）在 871 头注被实测判为
  #     「条件建在非首列 ⇒ 全索引扫描再过滤」的坏计划，871 已建
  #     created_at 首列索引取代它；
  #   · 不背书任何约束（pg_constraint 实查 0 行）；
  #   · 写路径热度：同表 uq_idem 同窗口 422,297 次扫描（≈7.8 万/天）⇒
  #     每次 INSERT 白维护一个零读者的 110 MB btree。
  #   ★ 另两个低扫描索引**保留**：incident_created（93 MB）服务
  #     store.ListEvents + admin sampleRequestsFor（incident 维度事件枚举的
  #     唯一索引）；created_at（41 MB）是 retention worker hasTimeIndex
  #     探针的硬前置（无它则行级留存永久 SkippedNoIndex）。
  # ★ 配套：db/db.go ensureRouteIncidentSchema 同批删除同名 CREATE INDEX
  #   （否则 ensure 链会复活本条刚删的索引）；baseline 刻意保留（718 先例）。
  # ★ 形态：dbinit:no-transaction + DROP INDEX CONCURRENTLY + IF EXISTS
  #   （幂等）+ 会话级 SET lock_timeout=60s / statement_timeout=10min +
  #   RESET（非事务通道不能用 SET LOCAL，871 同款）。
  # ★ ★ 本条**只落仓**；★ 生产应用需属主另行授权（删除瞬间完成，无长锁）。
  "$ROOT_DIR/sql/migrations/startup/908_route_incident_events_type_created_drop.sql"
  # ★ 909：给 session_summaries 的三列（session_key / title / primary_model）补
  #   GIN trigram 索引 ⇒ 修 admin 会话搜索（catalogSearchSQL）的三列 OR `%q%`
  #   ILIKE 退化成全表 Parallel Seq Scan（252 生产实测 40.4 秒 ⇒ 必然撞 2 秒
  #   ctx 超时 ⇒ 静默返回「没搜到」）。
  # ★ 形态：dbinit:no-transaction + CREATE INDEX CONCURRENTLY + IF NOT EXISTS
  #   （幂等）+ 会话级 SET lock_timeout=60s / statement_timeout=10min +
  #   RESET（非事务通道不能用 SET LOCAL，871 同款）。
  # ★ ★ 本条**只落仓**；★ 生产应用需属主另行授权（★ 三条索引在热写表上
  #   走 CONCURRENTLY ⇒ 不阻断在途读写，★ 但构建期吃 IO 与 CPU）。
  "$ROOT_DIR/sql/migrations/startup/909_session_summaries_search_trgm_indexes.sql"

  # ★ R166（迁移 910）：routing_analytics_source 父表腿从 LATERAL 逐行回定位
  #   换成「普通 LEFT JOIN + partition_date 日界下推」⇒ details 侧执行期分区裁剪
  #   + Hash Join 可选，消掉 ~2.75 万次/刷新 的逐行探针
  #   （252 实测整计划 buffers 147K → 52K，-64%；口径逐行等价 EXCEPT ALL 0/0）。
  #   ★ 零 DDL：只做 CREATE OR REPLACE VIEW（保留 OID ⇒ matview 依赖不动）。
  "$ROOT_DIR/sql/migrations/startup/910_routing_analytics_source_hashjoin.sql"

  # ★ 911：本地音频（ASR/TTS）供应商 catalog 三条目（whisper-cpp /
  #   whisper-cpp-large / macos-say），2026-10-26 多模态标准接口轮。
  #   纯 INSERT ... ON CONFLICT DO NOTHING ⇒ 幂等、零数据操作、无锁风险；
  #   不 seed providers 行（运营经 admin API 创建，catalog kind='local'
  #   自动建占位凭据）。★ 合并时与上游 R166 的迁移 910 撞号 ⇒ 本条让位改为 911。
  #   配套代码：whisper /inference 传输
  #   （domains/streaming/audio_whisper_stt.go 按 catalog_code 钉死）。
  "$ROOT_DIR/sql/migrations/startup/911_local_audio_catalog.sql"
  "$ROOT_DIR/sql/migrations/startup/912_session_recording_trash.sql"

  # 913: monthly bills + coupons + invoice placeholder (pkg 07)
  "$ROOT_DIR/sql/migrations/startup/913_maas_monthly_bills_coupons.sql"

  # ★ 914: 补回会话族 origin_stage 的 DB 级 CHECK（R175 轮）。
  #   缺口本体：v1 族的 request_logs_origin_stage_check 随 890 的 v1 族 DROP
  #   一起消失，会话族从未重建 ⇒ session_turns / session_turns_hot 上
  #   **无任何 CHECK** ⇒ 探针流量排除只剩 Go 侧闸门，DB 级兜底消失。
  #   允许集 = internal/probekind.ValidStages()（8 个探针 stage + 'business'）。
  #   幂等：定义感知守卫（已是规范形态就跳过重建），可重复执行。
  "$ROOT_DIR/sql/migrations/startup/914_session_turns_origin_stage_check.sql"

  # ★ 915: recent_cache_hit_rate（P1-B-③，audit 2026-10-28 §4）路由侧
  #   prompt-cache 亲和信号。CREATE OR REPLACE FUNCTION，幂等、零 DDL 锁面；
  #   候选扫描（provider/client.go 的 chr LATERAL）依赖它存在 —— 缺函数时
  #   候选查询整条 42803，所以它必须进部署序列而不是只进 installer。
  "$ROOT_DIR/sql/migrations/startup/915_recent_cache_hit_rate.sql"
  # ★ 916: 会话族 api_key_id **归一表达式**的 (CASE, ts DESC) 索引（R178 轮）。
  #   缺口本体（252 生产只读实测）：按 api_key 过滤会话的读点
  #   （admin/usage.go:841-859，7 天窗）实测「窗口内 75,449 行全读、丢掉
  #   37,825 行」，一次读点 220,401 块 ⇒ **一半的行是白读的**。
  #   ⇒ 906 那条部分索引承不住（它的键是 (session_id, turn_no DESC)，
  #     api_key_id 只在谓词里）；⇒ canonical 视图把 api_key_id 投影成
  #     CASE WHEN api_key_id ~ '^[0-9]+$' THEN api_key_id::bigint END
  #     （db/request_logs_view_schema.go 的 SessionFamilyAPIKeyIDExpr）
  #     ⇒ 普通 btree 与部分索引都承不住（PG 的谓词蕴含是语法的）
  #     ⇒ ⇒ 只能建**与投影逐字一致的表达式索引**。
  #   ★ 含 CREATE INDEX CONCURRENTLY ⇒ 文件首行带 dbinit:no-transaction 标记。
  "$ROOT_DIR/sql/migrations/startup/916_session_turns_api_key_ts_index.sql"

  # ★ 917: 输出策略拦截审核记录 / 放行表 / 硬阻断清单管理面状态的持久化表
  #   （拦截持久化轮，2026-10-29）。纯新增三表 + 索引，全部 IF NOT EXISTS
  #   ⇒ 幂等、零锁面风险；进程内的审核队列与放行表从此重启可恢复。
  "$ROOT_DIR/sql/migrations/startup/917_sanitize_block_reviews.sql"
  # ★ 919（2026-10-29 R176 轮；★ 让号记录：初拟 917，push 前 fetch 实测 origin 已被
  #   并行会话「拦截审核与放行落库」占用（ddd762e7a）⇒ 重取 919/920）：P11 第二期
  #   —— ursm_snapshot_slot_daily 补 active_minutes 列（hour: count(DISTINCT minute)；
  #   minute: 恒 1），填充函数 refresh_ursm_snapshot_slot_daily 升级为同步产出它
  #   （签名不变）。落点 = 巡检 ursm-snapshot-health.sh 的 base_active 基线改走
  #   汇总表（252 实测：主判据 WITH win 族 22 次/5,339s 每 26.4h，独立臂 EXPLAIN
  #   ANALYZE 158s ⇒ 行量自 R97 起涨 3.4×，892 只搬了 base_buckets）。
  #   ★ 部署次序契约：列加上后存量行 active_minutes=NULL，巡检探测失败自动回退
  #   源表路（慢但不失明）⇒ 落地后尽快手工触发全量回填
  #   SELECT public.refresh_ursm_snapshot_slot_daily(8, 'hour');
  #   （不放迁移文件：全量刷新按 2026-10-29 行量需 10min+，迁移通道预算承不住。）
  "$ROOT_DIR/sql/migrations/startup/919_ursm_slot_daily_active_minutes.sql"
  # ★ 920（2026-10-29 R176 轮）：node_probe_runs (credential_id, completed_at)
  #   INCLUDE (raw_model_name, started_at, success) 覆盖索引。缺口本体 =
  #   INV-4 门（bg/probe_policy.go credentialTwoProbeSuccessGateSQL，五个调度
  #   读点逐行求值）：completed_at 不在任何索引里 ⇒ 每次评估扫该凭据全史
  #   （顶层凭据 ≈3.5 万索引项）只为留 24h 的 ~1,300 条 ⇒ 252 实测慢查 325 次
  #   /1,395s + 被取消 224 次/26.4h。★ 含 CREATE INDEX CONCURRENTLY ⇒
  #   文件首行带 dbinit:no-transaction 标记。
  "$ROOT_DIR/sql/migrations/startup/920_node_probe_runs_cred_completed_idx.sql"
  # ★ 921（2026-10-29 输出合规误报轮）：拦截审核工作台。
  #   - sanitize_block_reviews 追加 session_id / label / label_comment /
  #     labeled_by / labeled_at（末尾追加，既有列序不变）；
  #   - 新表 sanitize_block_evidence：被拦内容的**有界摘录**（原始会话内容），
  #     带 7 天 TTL（★ 单独一张表 ⇒ 917 的「审核记录表不含载荷原文」契约不破）；
  #   - sanitize_egress_releases.source 的 CHECK 扩一个取值 'auto_label'
  #     （误报标注累计到阈值后的自动放行；与人工批准同键同语义）。
  "$ROOT_DIR/sql/migrations/startup/921_sanitize_block_workbench.sql"
  # ★ 922（2026-10-29 模型可信度轮）：模型可信度（防掺水）体系。
  #   - 新表 provider_model_credibility：每个 (凭据,模型) 节点的当前判定
  #     （四维度分数 + verdict + 指纹基线 + 证据 JSONB）；
  #   - 新表 provider_model_credibility_runs：判定历史（append-only）；
  #   - 补齐 provider_quality_profiles 的 reliability_score / calculated_at
  #     （migration 435 遗漏、pg_dump 基线里有 ⇒ 只跑迁移的全新安装会缺列 ⇒
  #      internal/quality/profile_updater.go 的 INSERT 会 42703）。
  #   纯新增两表 + 幂等补列，全部 IF NOT EXISTS ⇒ 走事务通道。
  "$ROOT_DIR/sql/migrations/startup/922_model_credibility.sql"
  # ★ 923（2026-10-29 记账补齐轮）：把 900~920 这 20 条迁移补登记进
  #   public.schema_migrations（人读台账）—— ★ **只补记账，不改 schema**。
  #   缺口本体：两个台账记的不是同一段 —— 部署通道的权威台账
  #   gateway_db_revision_sequences 里 900~920 全在（本地真库实测 287 行），
  #   而给人读的 schema_migrations 只到 899（74 行）⇒ 运维读它会把
  #   「已应用」误判成「待应用」。
  #   ★ 本文件不含任何 DDL / CONCURRENTLY ⇒ 不需要 --preflight 之类的特殊处理，
  #     也不带 dbinit:no-transaction 标记（纯 DML ⇒ 走事务通道）。
  "$ROOT_DIR/sql/migrations/startup/923_schema_migrations_ledger_backfill.sql"
  # ★ 924（2026-10-30 R184 轮）：credential_probe_queue (probe_command,
  #   tenant_id, credential_id, raw_model, created_at) 复合索引。缺口本体 =
  #   integrity_probe_planner（bg/integrity_probe_planner.go cycle，10min tick）
  #   的 NOT EXISTS 反连接在 queue 上无任何可服务索引（7 条既有索引要么
  #   pkey(id) 要么 partial 于 status）⇒ Merge Anti Join 全量过队：252 实测
  #   单次 15,455 buffers（queue 26.8 万行只增不清）、生产 132 次/24h
  #   1,369.7s 恒定在榜且产出恒 0 行。★ 含 CREATE INDEX CONCURRENTLY ⇒
  #   文件首行带 dbinit:no-transaction 标记。
  "$ROOT_DIR/sql/migrations/startup/924_credential_probe_queue_command_key_idx.sql"
  # ★ 926（2026-10-30 输出合规审计轮；★ 让号记录：925 曾被 session_bodies 叶
  #   TRP 索引 heal 占用后撤销，db-changelog 留有记录 ⇒ 按「后到者取下一个
  #   空闲号」取 926）：拦截审核单区分「降级放行」与「硬阻断」。
  #   sanitize_block_reviews 末尾追加 degraded BOOLEAN NOT NULL DEFAULT false，
  #   并回填 rule_id LIKE 'builtin.guard.%' 的存量行。缺口本体 = 921 把守卫
  #   缓冲越界的降级放行也登记成 pending 拦截单 ⇒ 211 实测 24h 内 226/226 条
  #   全是 builtin.guard.capacity_exceeded 灌爆审核面，且批准按钮写出的放行行
  #   没有任何消费方。纯幂等 DDL + 一次有界 UPDATE ⇒ 走事务通道。
  "$ROOT_DIR/sql/migrations/startup/926_sanitize_block_review_degraded.sql"
  # ★ 927（2026-10-31 12h 审计轮）：routing_policy 单例化 —— 去重 +
  #   UNIQUE (tenant_id) 约束。★ 根因：该表**无任何唯一约束**（只有
  #   CHECK (id = 1)）⇒ 02-seed.sql 的 `ON CONFLICT DO NOTHING` 无冲突目标
  #   ⇒ 每次安装插一行 id=1 ⇒ 211 生产已堆到 4 行 ⇒ bg 的 CROSS JOIN
  #   把 targets 放大 4 倍。★ 本迁移让那个 ON CONFLICT 第一次真正生效。
  #   ★ 含 DELETE 回填 ⇒ 自带 lock_timeout / statement_timeout ⇒ 走事务通道。
  "$ROOT_DIR/sql/migrations/startup/927_routing_policy_singleton_unique.sql"
  # ★ 928（2026-11-02）：探测流量物理隔离车道 —— session_turns_probe_hot +
  #   request_stats_probe_minute。写路径由 LLM_GATEWAY_PROBE_LANE_PHYSICAL 门控。
  "$ROOT_DIR/sql/migrations/startup/928_probe_traffic_physical_lane.sql"
  # ★ 929（2026-11-02 12h 审计轮 P1）：self_check_runs.error_type 的 CHECK 闭集
  #   补齐 —— 与 errorsx.ErrorKind 闭集对齐（32 kind + 5 个 worker 专用字面量）。
  #   ★ 缺口本体：上游给 errorsx 加了 6 个新 kind（request_rejected /
  #     circuit_open / fp_slot_saturated / first_byte_timeout / reply_loop /
  #     account_restricted），CHECK 的字面量清单没跟着长 ⇒ 写侧
  #     bg/credential_selfcheck.go:844 写的正是 kind 名 ⇒ finalizeRun 的
  #     UPDATE 被 23514 拒绝 ⇒ 整条回滚 ⇒ self_check run 行停在
  #     status='running' 的半写态（审计与发布都不执行）。
  #   ★ 只重建约束，不改数据；自带 BEGIN/COMMIT ⇒ 走事务通道。
  "$ROOT_DIR/sql/migrations/startup/929_self_check_error_type_kind_closure.sql"
  # ★ 930（2026-11-03 同步轮）：self_check_runs.error_type 的 CHECK 闭集再补
  #   一个 kind —— `model_unavailable`（38 项 = 33 kind + 5 worker 专用字面量）。
  #   ★ 缺口本体：errorsx 加 `KindModelUnavailable` 的那一笔（`4fe043dc3`，
  #     2026-11-02 12:23）比 929 的落地（07:47）晚 5 小时 ⇒ CHECK 闭集少 1 项。
  #   ★ 写侧 bg/credential_selfcheck.go:844 写的正是 kind 名 ⇒ finalizeRun
  #     的 UPDATE 被 23514 拒绝 ⇒ 整条回滚 ⇒ self_check run 行停在
  #     status='running' 的半写态（审计与发布都不执行）。
  #   ★ 只重建约束，不改数据；自带 BEGIN/COMMIT ⇒ 走事务通道。
  "$ROOT_DIR/sql/migrations/startup/930_self_check_error_type_kind_closure_model_unavailable.sql"
  # ★ 931（2026-11-02 12h 审计轮 P0-3 M1）：userscript capture 摄取表族 ——
  #   capture_batches / capture_messages / capture_bodies 三张表（ADR
  #   docs/adr/2026-11-02-userscript-capture-gateway-endpoint.md D5）。
  #   ★ 缺口本体：此前只有 installer 腿（StartupFiles），**从未**进本通道
  #   ⇒ 升级库上三张表一个都没有 ⇒ 摄取端点写入全 42P01。
  #   ★ 幂等收敛点 = capture_messages 的 (tenant_id, idempotency_key) 唯一约束
  #   （同批次重放命中唯一冲突即计 duplicate）；自带 BEGIN/COMMIT ⇒ 走事务通道。
  "$ROOT_DIR/sql/migrations/startup/931_userscript_capture_family.sql"
  # ★ 932（2026-11-02 第二十六轮补登记）：fresh-install 链补齐 outbox_events（211 手工 V357 从未入链 ⇒ 全新安装必缺）。
  #   ★ 缺口本体：改号（928/929/930 → 931/932/933）时**只改了文件名**，
  #     这三条**从未进过部署通道的 files=()** ⇒ 211 部署会静默跳过它们
  #     ⇒ 表不会被建 ⇒ 功能照样 42P01（★ 没有门能抓这条：探针覆盖面门
  #     只要求 900~929，93x 不在范围内 ⇒ 静默缺失复发点）。
  #   ★ 自带 BEGIN/COMMIT + SET LOCAL lock_timeout/statement_timeout
  #     ⇒ 走事务通道，锁面有守卫。
  "$ROOT_DIR/sql/migrations/startup/932_outbox_events_fresh_install.sql"
  # ★ 933（2026-11-02 第二十六轮补登记）：taskbus 的 task_events 表（幂等入队 + pending/failed 可 claim 索引）。
  #   ★ 缺口本体：改号（928/929/930 → 931/932/933）时**只改了文件名**，
  #     这三条**从未进过部署通道的 files=()** ⇒ 211 部署会静默跳过它们
  #     ⇒ 表不会被建 ⇒ 功能照样 42P01（★ 没有门能抓这条：探针覆盖面门
  #     只要求 900~929，93x 不在范围内 ⇒ 静默缺失复发点）。
  #   ★ 自带 BEGIN/COMMIT + SET LOCAL lock_timeout/statement_timeout
  #     ⇒ 走事务通道，锁面有守卫。
  "$ROOT_DIR/sql/migrations/startup/933_task_events.sql"
  # ★ 934–941（2026-11-04 运营管理与价格计费体系 P0/P1 数据地基）：
  #   商业骨架补列（934）+ credit_ledger 三列两表同改/两臂读视图/promote
  #   重铸（935）+ 套餐额度（936）/活动族（937）/租户预算（938）/租户分层价
  #   （939）/市场情报三表（940）/供应商视图市场列（941）。
  #   ★ 自带 BEGIN/COMMIT + SET LOCAL lock_timeout/statement_timeout
  #     ⇒ 走事务通道，锁面有守卫。
  "$ROOT_DIR/sql/migrations/startup/934_subscription_plan_commerce_columns.sql"
  "$ROOT_DIR/sql/migrations/startup/935_credit_ledger_owner_campaign_detail.sql"
  "$ROOT_DIR/sql/migrations/startup/936_subscription_plan_entitlements.sql"
  "$ROOT_DIR/sql/migrations/startup/937_promotion_campaigns.sql"
  "$ROOT_DIR/sql/migrations/startup/938_tenant_budgets.sql"
  "$ROOT_DIR/sql/migrations/startup/939_tenant_model_rates.sql"
  "$ROOT_DIR/sql/migrations/startup/940_market_price_reference_family.sql"
  "$ROOT_DIR/sql/migrations/startup/941_supplier_view_market_columns.sql"
  # ★ 942–949（2026-11-05 报价系统 MVP W1，docs/audit/2026-11-04-报价系统MVP-
  #   下一步方案与实施规划.md）：供给池登记（942）/ 需求池（943）/ 报价头+
  #   状态迁移审计（944）/ 不可变版本+不可变触发器（945）/ 行快照（946）/
  #   审批链（947）/ 分享 token（948）/ 供应商视图追加 binding 身份列（949）。
  #   ★ 自带 BEGIN/COMMIT + SET LOCAL lock_timeout/statement_timeout
  #     ⇒ 走事务通道，锁面有守卫。
  "$ROOT_DIR/sql/migrations/startup/942_sales_supply_annotations.sql"
  "$ROOT_DIR/sql/migrations/startup/943_sales_demand_cards.sql"
  "$ROOT_DIR/sql/migrations/startup/944_sales_quotes.sql"
  "$ROOT_DIR/sql/migrations/startup/945_sales_quote_versions.sql"
  "$ROOT_DIR/sql/migrations/startup/946_sales_quote_items.sql"
  "$ROOT_DIR/sql/migrations/startup/947_sales_quote_approvals.sql"
  "$ROOT_DIR/sql/migrations/startup/948_sales_quote_shares.sql"
  "$ROOT_DIR/sql/migrations/startup/949_supplier_view_binding_id.sql"
  # ★ 950（2026-11-07 凭据探测时间点规划轮）：credential_probe_queue.source
  #   闭集补 `credential_recovery`（6→7 值，幂等 DO 块）—— F1 恢复验证探针
  #   启用的 source 被 489/538 的队列侧 CHECK 拒绝（23514）的根修。
  #   ★ 自带 DO 块幂等守卫（已含该值时跳过）⇒ 重复重放安全。
  "$ROOT_DIR/sql/migrations/startup/950_probe_queue_source_credential_recovery.sql"
  "$ROOT_DIR/sql/migrations/startup/951_armor_judgments_created_at_idx.sql"
  "$ROOT_DIR/sql/migrations/startup/952_model_price_versions.sql"
  "$ROOT_DIR/sql/migrations/startup/953_models_canonical_featured.sql"
  "$ROOT_DIR/sql/migrations/startup/954_probe_lane_trace_events.sql"
  # ★ 955（2026-11-09 模型指纹验证增强轮）：passive_model_fingerprints ——
  #   被动式模型指纹基线表（真实流量聚合的 TTFT/ITT/吞吐/Token 签名）。
  "$ROOT_DIR/sql/migrations/startup/955_passive_model_fingerprints.sql"
  # ★★ 2026-11-23 L29 轮（★ 上游 A1）：★ 956 的前置守卫由**安装器侧的基线补种**
  #   满足（★ dbinit.Runner 的 modelsCanonicalSeedSQL ⇒ 零迁移字节变更）
  #   ⇒ ★★ **本通道不登记任何播种迁移**（★ 同一阻断点不留两套并行解法）。
  # ★ 956（2026-11-10 上游恢复检测及时性轮）：把 minimax-m3.1-flash 标 featured。
  #   判据 = 实测有 24h 真实业务流量（110 次）的免费模型 —— 免费面 24h 有流量的
  #   canonical 只有 glm-5.3-flash（585 次，953 已标）与本项两个。
  #   配套的代码改动在 bg/model_tier.go：装载 featured canonical 时展开
  #   provider_models.raw_model_name 变体（否则只比裸名 ⇒ namespaced 免费对零效果）。
  "$ROOT_DIR/sql/migrations/startup/956_minimax_m31_flash_featured.sql"
  # ★ 957（2026-11-11 闭集门第三次复发轮）：self_check_runs.error_type 的
  #   CHECK 闭集补 `rate_limit_observed`（errorsx 新 kind 的镜像面）——
  #   缺它 ⇒ 上游请求侧 4xx 回限流形态正文时 finalizeRun 的 UPDATE 被 DB 以
  #   23514 拒绝 ⇒ 整条回滚 ⇒ self_check run 行半写 ⇒ 这次自检在系统里
  #   「根本没发生过」，但调度器以为发生过。
  "$ROOT_DIR/sql/migrations/startup/957_self_check_error_type_kind_closure_rate_limit_observed.sql"
  # ★ 958/959（2026-11-12 A-17 双币收口轮）：958 = 市场平台注册表（当日
  #   applied(245/252) 但漏了 installer 面 ⇒ 本行补登记）；959 = 双地板地基
  #   （market_price_reference 17 列 + supplier_market_position 5 列 +
  #   registry 对拍补种 12 平台 + 视图 v3 append-only）。
  "$ROOT_DIR/sql/migrations/startup/958_market_platform_registry.sql"
  "$ROOT_DIR/sql/migrations/startup/959_market_dual_floor_a17.sql"
  # ★ 960（2026-11-12 批判复审轮）：迁移记账连续性修复（950/951/957/958 缺
  #   自登记行 ⇒ schema_migrations 断层；守卫式回填，对象在场才记账）。
  "$ROOT_DIR/sql/migrations/startup/960_migration_ledger_continuity_repair.sql"
  # ★ 961（2026-11-12 A-17 收口 M2-T4 轮）：market_scoring_runs 每日评分运行
  #   台账（price_confidence_degraded 环比的两日读数源；写入方 bg 评分 job）。
  "$ROOT_DIR/sql/migrations/startup/961_market_scoring_runs.sql"
  # ★ 962（2026-11-12 48h 审计第五轮）：recent_success_rate /
  #   recent_cache_hit_rate 的谓词改成与既有索引
  #   idx_session_turns_hot_credential_ts **逐字同形**（修「凭据监控摘要在
  #   245/154 上必 500」：旧谓词不是索引键表达式 ⇒ planner 用不上该索引 ⇒
  #   每次调用扫 3 小时窗全量 ⇒ 1959 次调用 ⇒ 越过 15s context ⇒ 500）。
  #
  # ★★ 本行是**补漏**，不是新增迁移：962 在 838d2594f 就已落地，但当时只登记
  #   了 installer 面（installer/internal/dbinit/runner.go 的 StartupFiles）
  #   ⇒ 漏了**本清单**（211 seamless 部署通道的投递面）
  #   ⇒ 211 实测：schema_migrations 停在 961、gateway_db_revision_sequences
  #   也没有 962 行 ⇒ **211 的记账链在 962 处断层**
  #   ⇒ 而仓内「编号 ≥900 的 startup 迁移全部在本清单里」是既有惯例
  #   （实测：900~961 全在，唯独 962 不在）⇒ ⇒ 是疏漏，不是取舍。
  #   ⇒ ★ 顺带说明：**记账断层 ≠ 功能缺失** —— 211 的函数体仍被 boot 自愈
  #   （db.recentSuccessRateEnsureSQL）收敛到正确形态（实测 index_aligned=t）
  #   ⇒ 但「账本说没做」就是「下次有人按账本判断要重跑什么」时会踩空。
  "$ROOT_DIR/sql/migrations/startup/962_recent_success_rate_index_aligned.sql"
  # ★ 963（2026-11-13 24h 审计轮路径③）：credential_total_requests_rollup ——
  #   monitor-summary 的 total_requests 预物化表（写入方 bg.CredentialRollupRefresher，
  #   读面 O(1) 化、空表回落旧两臂实时计数）。六通道登记（本次逐通道补齐，
  #   吸取 962 漏登记本清单致 211 记账链断层的教训）。
  "$ROOT_DIR/sql/migrations/startup/963_credential_total_requests_rollup.sql"
  # ★ 963（2026-11-13 全面审计v3 53 增量移交轮）：promote_session_turns_hot_to_partition
  #   的签名默认保留期 '7 days' → '8 hours'。★ 这不是首次对齐：688 曾对齐到
  #   '8 hours'，640 的投递序事故（869 头注释有记录）用旧形态体把对齐覆盖掉，
  #   869 再把「在役值」（= 被覆盖出来的错值）有意保守保留、897 沿袭 ——
  #   963 把 897 的现行体原样重装、仅改 DEFAULT 一行。
  #   PartitionManager / admin 手动端点都显式传参 ⇒ 自动调度零行为变化；
  #   影响面 = 裸调 `SELECT promote_session_turns_hot_to_partition();` 的默认窗口。
  "$ROOT_DIR/sql/migrations/startup/964_promote_session_turns_default_retention_realign.sql"
  # ★ 965（2026-11-15 三点审计轮）：api_key_concurrency_minute——per-key
  #   并发分钟观测表。写入方 bg.KeyConcurrencyStatsWriter（从 KeyConcurrentGate
  #   每分钟 UPSERT：在飞/峰值/被拒/生效帽）；instance_id 区分蓝绿双槽；
  #   retention 7d 由 worker 自清。空窗口零写。
  "$ROOT_DIR/sql/migrations/startup/965_api_key_concurrency_minute.sql"
  # ★ 966（2026-11-16 12h 审计轮收口登记）：auth_id_mapping 正典通道收编。
  #   CREATE TABLE IF NOT EXISTS + setval 序列对齐（DO $$ 先判序列存在）；
  #   幂等可重放。966 此前只登记未投递（embeddata 缺失），6d93373f1 已修投递，
  #   本行补齐 211 部署通道（sqlguard: TestStartupMigrationsStayInEveryDeliveryChannel）。
  "$ROOT_DIR/sql/migrations/startup/966_auth_id_mapping_canonical_channel.sql"
  # ★ 967（2026-11-16 12h 审计轮 P1-2 收口登记）：prompt_injection_policies 三列
  #   （llm_detection_fail_closed / sample_rate / timeout_sec）。ADD COLUMN IF NOT
  #   EXISTS ×3 + CHECK 约束，幂等可重放。缺本行 ⇒ 211 记账链停在 966。
  "$ROOT_DIR/sql/migrations/startup/967_prompt_injection_llm_policy_columns.sql"
  # ★ 968（2026-11-16 12h 审计轮 0820）：plugin_config 表——插件 provider 选择
  #   （Native / Casdoor）的持久化。★ 原 DDL 落在**顶层 migrations/** 死文件区
  #   ⇒ 全新安装/211 升级序列永不建表 ⇒ admin 面上改的 provider 选择无法持久化
  #   （loadConfigFromDatabase 读不到表 ⇒ 静默回落 default）。
  #   本行补齐 211 部署通道（sqlguard: TestStartupMigrationsStayInEveryDeliveryChannel）。
  "$ROOT_DIR/sql/migrations/startup/968_plugin_config.sql"
  # ★ 969（2026-11-16 12h 审计轮 0820）：approval_casdoor_mapping 表——请求ID
  #   ↔ Casdoor 任务ID 的本地映射。★ 原 DDL 落在 db/migrations/（README 明令
  #   冻结禁新增）⇒ 同样永不建表 ⇒ internal/approval.PgxApprovalStore 首个
  #   INSERT 即 42P01 ⇒ **Casdoor 审批链路不可用**（P1）。
  "$ROOT_DIR/sql/migrations/startup/969_approval_casdoor_mapping.sql"
  # ★ 970（2026-11-17 定价参考完善）：market_price_platform_quotes——
  #   salesdecorate 按平台现价明细的网关侧只读副本（运营跨平台比价）。
  "$ROOT_DIR/sql/migrations/startup/970_market_price_platform_quotes.sql"
  # ★ 971（2026-11-17 同步并行车 + 部署验证轮）：pi_error_analysis_system——
  #   PI 智能体错误自动分析系统 Phase 1 基础设施（error_analysis_queue /
  #   error_analysis_results / 统计视图 / updated_at 触发器 / 保留期清理函数）。
  #   ★ 原件落在 sql/migrations/domain/641_pi_error_analysis_system.sql
  #     —— 死文件区（无执行器接线）⇒ 收编进正典通道并改号 971。
  #   ★ 本件是**幂等**的（索引 IF NOT EXISTS / 触发器先 DROP IF EXISTS /
  #     视图函数 CREATE OR REPLACE / 台账自登记 ON CONFLICT）：
  #     本通道按内容指纹重放（sha 变化即重放）⇒ 非幂等件会在重放时炸掉部署。
  "$ROOT_DIR/sql/migrations/startup/971_pi_error_analysis_system.sql"
  # ★ 972（2026-11-17 F3 残留地平线根修轮）：model_offers_update_trigger 补
  #   unavailable_recover_at —— 修「经 model_offers 视图的恢复写入只清
  #   reason/unavailable_at、把恢复标记留下」这个根因。
  #   ★ model_offers 是 INSTEAD OF UPDATE 触发器视图，触发器的 SET 清单是**手写的
  #     一串列名**；211 实测（pg_get_functiondef）清单里有 available /
  #     unavailable_reason / unavailable_at，**唯独没有 unavailable_recover_at**
  #     ⇒ 残留地平线在 37~231 行之间反复反弹（2026-11-17 观测 19 轮从未归零）。
  #   ★ 本件是**幂等**的（CREATE OR REPLACE FUNCTION / UPDATE 幂等（第二遍 0 行）/
  #     台账自登记 ON CONFLICT DO UPDATE）⇒ 内容指纹重放安全。
  #   ★ 本件是 files=(...) 数组里**第一个也是唯一**定义 model_offers_update_trigger
  #     的文件（523/568 均不在本通道数组内）⇒ 不构成「多文件重定义」，
  #     无需登记进 intentional_function_chains。
  "$ROOT_DIR/sql/migrations/startup/972_model_offers_trigger_recover_at.sql"
  # ★ 974（2026-11-17 定价对比完善轮）：行情面模型身份对齐 + 阶梯/缓存价列。
#   ★ 编号说明：971 之后 211 台账的 972 已被 model_offers_update_trigger 占用
#     （台账版本号是**全局共享**的，不是启动迁移独占）⇒ 本轮两条改号到 974/975。
  #   market_price_platform_quotes 加 tier / model_kind / cache_hit 列、
  #   PK 改 tier 感知、清理 940 里 canonical_id 与网关名不一致的遗留行
  #   （旧口径：canonical_name 存的是 salesdecorate 的源 key 名 ⇒ 与评分面
  #   supplier_market_position 名字空间交集仅 12.5% ⇒ 对账页大量无地板可比）。
  "$ROOT_DIR/sql/migrations/startup/974_market_price_identity_and_tier.sql"
  # ★ 975（2026-11-17 定价对比完善轮）：定价建议一键执行的审计留痕面。
  #   model_price_versions.source 闭集加入 market_suggestion（**不新增第二套
  #   变更历史** —— 期次账仍是唯一权威）+ pricing_suggestion_batches 批次留痕。
  "$ROOT_DIR/sql/migrations/startup/975_pricing_suggestion_audit.sql"
  # ★ 976（2026-11-17 定价对比完善轮）：970 平台现价明细的**表键粒度**
  #   对齐源侧观测键 —— 加 source_region 列并把 source_region/currency 并入 PK。
  #   起因：970 首次在生产写入即撞 23505（bailian deepseek-v4-flash-0731
  #   同一 tier 有 5 个 region：3.000000 vs 3.208000 CNY，价差 7 百分点）。
  "$ROOT_DIR/sql/migrations/startup/976_market_price_platform_quote_region.sql"
  # ★ 977（2026-11-17 PI 错误分析语义订正轮）：pi_error_analysis_semantics——
  #   订正 971 留下的四语义缺陷：① cleanup_old_error_analysis 改**时间口径**
  #   （去掉 `RETURNING * INTO` 标量与「依赖没人写的 auto_applied/human_verified
  #   标志位」）；② v_error_analysis_stats 改**先按队列聚合**（去掉 (队列 × 结果)
  #   的 JOIN 膨胀）；③ error_analysis_results(queue_id) 加唯一索引（**先去重**
  #   再建索引，否则存量库 23505）；④ L2（advanced）检测规则的 pattern 分组 /
  #   词界修正（"root cause" / "/root" / "the operating system as a whole
  #   (see below)" 这类普通文本原本 severity 9/10 命中）。
  #   ★ 排在 971 **之后**（它 OR REPLACE 971 建出来的函数与视图）。
  #   ★ 本件幂等（CREATE OR REPLACE / IF NOT EXISTS / ON CONFLICT）⇒ 通道按
  #     内容指纹重放时不会 42P07/42710。
  #   ★ 规则表的 UPDATE 带存在性守卫：315（种子）**不在本通道清单里** ⇒ 规则表
  #     不保证存在 ⇒ 裸 UPDATE 会 42P01 ⇒ 部署 die。
  "$ROOT_DIR/sql/migrations/startup/977_pi_error_analysis_semantics.sql"
  # ★ 978（2026-11-17 PI 规则集交付轮）：pi_canonical_rule_set——
  #   把 PI 检测的 L1/L2 规则集纳入**可投递通道**。
  #   ★ 背景（245 部署后验收轮实测）：315 / 364 两条种子迁移**既不在安装器链
  #     （StartupFiles / tsv）也不在本通道的投递面**（都 < 对账地板 412 且都
  #     不在 scripts/migration-low-version-delivery.list）⇒
  #     · 全新安装：`prompt_injection_rules` 表由 01-schema 基线建出（空表）
  #       ⇒ 检测器的 ensureRulesTable（只在「表不存在」时触发）**永不触发**
  #       ⇒ 规则表**恒空**（mock 全新安装栈实测 0 行）；
  #     · 存量库：缺 privilege_escalation / command_injection ⇒ 977 的 F4
  #       对这两条是 no-op。
  #   ★ 本件幂等（INSERT ... ON CONFLICT (rule_name) DO NOTHING）⇒ 通道按
  #     内容指纹重放时零冲突；在 245 这类「23 条已在场」的库上是纯 no-op。
  #   ★ 排在 977 **之后**（它种入的两条用 977 订正后的 pattern ⇒ 次序会改变
  #     最终值）。
  "$ROOT_DIR/sql/migrations/startup/978_pi_canonical_rule_set.sql"
  # ★ 979（2026-11-18 PI 分析管理面优化轮）：pi_analysis_applied_actions——
  #   error_analysis_results 加 applied_actions JSONB（「一键应用修复」的
  #   动作明细 + 旧值快照，供审计与 revert）。
  #   ★ 幂等（ADD COLUMN IF NOT EXISTS + 台账 ON CONFLICT DO UPDATE）⇒
  #     内容指纹重放零冲突；表不在场时自带守卫跳过（防御性 no-op）。
  #   ★ 排在 971 **之后**（目标表由 971 建出）。
  "$ROOT_DIR/sql/migrations/startup/979_pi_analysis_applied_actions.sql"
  # ★ 980（2026-11-19 PI 统计一致性批判审计轮）：pi_analysis_stats_view_alignment——
  #   v_error_analysis_stats 补 processing/failed/skipped 计数（对齐 GetStats 新口径；
  #   幂等 CREATE OR REPLACE + 视图不在场守卫跳过）。
  "$ROOT_DIR/sql/migrations/startup/980_pi_analysis_stats_view_alignment.sql"
  # ★ 981（2026-11-19 会话分析系统基础设施）：session_analytics_foundation——
  #   会话分析 4 个聚合物化视图（user_session_aggregates / project_task_aggregates /
  #   agent_usage_aggregates / model_usage_aggregates）+ 刷新函数 + 探测判定函数
  #   session_analytics_is_probe。
  #   ★ 幂等：ADD COLUMN IF NOT EXISTS / CREATE MATERIALIZED VIEW IF NOT EXISTS /
  #     CREATE [UNIQUE] INDEX IF NOT EXISTS / CREATE OR REPLACE FUNCTION；
  #     探测回填是 UPDATE ... WHERE is_probe = false（已标记的不动）。
  #   ★ 本文件含 REFRESH MATERIALIZED VIEW CONCURRENTLY（PG 不允许在事务块内执行）
  #     ⇒ 本通道的 psql_stream 本来就是非事务流式执行（-f -，无 --single-transaction）
  #     ⇒ CONCURRENTLY 合法。
  #   ★ 底座是 session_summaries / session_dim / sessions（真库实测），
  #     不是 sessions 裸表；日桶用 (ts AT TIME ZONE 'Asia/Shanghai')::date（CST）。
  # ★★ 2026-11-23 L29 轮（真库空库实测）★★ **本件必须排在 990 之后**
  #   （★ 原先排在 990 之前 ⇒ 空库新装在 981 处必炸：
  #   `column ss.total_credits_charged does not exist`）。
  #   ★ 981 的 4 个会话分析物化视图读 `session_summaries.total_credits_charged`，
  #     而该列由 **990** 添加 ⇒ ★★ 981 在前就是一次真实的依赖倒置。
  #   ★ 原注释曾写「且不依赖 990/991/992 的产物」⇒ ★ **实测：不依赖是错的**。
  #   ★ 两处通道（安装器 StartupFiles / 本 files=()）已同批改正（★ 顺序口径统一）。
  # ★ 990（2026-11-19 stats 统计口径轮）：stats_consistency_fixes——
  #   session_summaries 补 total_credits_charged/avg_ttft_ms/min/max 列
  #   + stats_usage_daily/monthly 补 input_cost_usd/output_cost_usd
  #   + stats_consistency_check 对账视图 + 重写 update_session_summary()。
  #   ★ ⚠ 触发器 trg_update_session_summary 已随 v1 族物理退役（890 删表连带
  #     删触发器；本地库实测 pg_trigger 0 行）⇒ 函数体是**死代码**（无宿主、
  #     永不执行，CREATE 无害）；session_summaries 聚合的现实唯一写方是 Go 侧
  #     sessionv2mirror 写入器（不喂积分/TTFT 三列 ⇒ 聚合缺口登记待收口）。
  #   ★ **必须登记进 intentional_function_chains 的 update_session_summary
  #     链尾（661 之后）**——clobber 守卫按「通道内最后一次定义 = 终态体」判，
  #     少这行部署会在应用任何文件之前 abort（exit 5）（962 先例）。
  #   ★ 2026-11-19 文档一致性轮补登记（首提交漏了本清单 ⇒ 211 docker 通道不会投递）。
  #   ★★ 2026-11-23 L29 轮：**必须排在 981 之前**（★ 981 的物化视图读本件加的
  #     `total_credits_charged` 列）⇒ ★ 本件只依赖 session_summaries /
  #     stats_usage_daily（基线已有）⇒ ★ 提前无副作用。
  "$ROOT_DIR/sql/migrations/startup/990_stats_consistency_fixes.sql"
  "$ROOT_DIR/sql/migrations/startup/981_session_analytics_foundation.sql"
  # ★ 918/925/973/986（2026-11-23 团队功能底座轮，★ 原编号 055-058 ⇒ 曾用 982-985
  # ⇒ 与上游 982_provider_call_attempts（aac6602ab，已 push）撞号 ⇒ 按 919 让号轮
  # 先例「未 push 方避让」改占真空号）：
  #   teams / user_teams / api_keys.team_id / team_budgets 四件套。
  #   ★ ★ 为什么必须重编号（★ 原件**永远不会被应用**，★ 三条通道都不投）：
  #     ① **本通道**（files=(...) 数组）只投点名的 ⇒ 原件没点名；
  #     ② **存量升级通道**（deploy-lib 的 _deploy_pending_startup_migrations）
  #        只投「版本号 ≥ 对账地板 412」或「登记进低版本清单」的
  #        ⇒ 原 055-058 落在地板以下**且**不在清单里；
  #     ③ **installer 通道**只投 StartupFiles 点名的 ⇒ 原件没点名。
  #   ⇒ ⇒ ★ 三条通道一条都没登记 ⇒ 新装与存量都缺这三张表与这一列
  #        ⇒ ★ 而现役代码无条件写 api_keys.team_id ⇒ 生产「发 API key」必失败
  #        （★ 2026-11-23 生产实测：api_keys 无 team_id 列、teams/user_teams/
  #          team_budgets 三表不存在、schema_migrations 水位 999）。
  #   ★ ★ 避让重编号为 918/925/973/986（★ > 缺口棘轮纪元 914 ⇒ 缺口按「待部署」豁免；
  #     ★ 而投递判据是「版本号不在账本里」、★ 不是「大于水位」⇒ 新号会被正常投递）。
  #   ★ 幂等（CREATE TABLE/INDEX IF NOT EXISTS ＋ ADD COLUMN IF NOT EXISTS
  #     ＋ 自登记 ON CONFLICT DO NOTHING）⇒ 重放安全、已在场也不报错。
  #   ★ 次序：918 → 925/973/986（★ 后三条的外键指向 teams.id ⇒ teams 先建）。
  # ★ 991：stats_timezone_standardization——统计 API 时区标准化（UTC 日边界
  #   辅助函数 utc_day_start/utc_today/utc_days_ago；真库试跑通过；自登记已从
  #   不存在的 migration_metadata 表改回 schema_migrations）。
  "$ROOT_DIR/sql/migrations/startup/991_stats_timezone_standardization.sql"
  # ★ 992（2026-11-19 CST业务时区函数轮）：add_cst_timezone_functions——
  #   创建 CST（Asia/Shanghai UTC+8）业务函数族（cst_today/cst_days_ago/cst_day_start/cst_date）；
  #   面向用户的统计API使用CST函数，与用户认知的"今天""昨天"对齐（幂等 CREATE OR REPLACE）。
  "$ROOT_DIR/sql/migrations/startup/992_add_cst_timezone_functions.sql"
  # ★ 993（2026-11-20 看板对账口径对齐轮 / F4 落实）：report_snapshots_exact_cost_cents——
  #   estimated_cost_cents bigint → numeric(24,6)。逐分组取整求和 ≠ 区间一次取整
  #   （每天差 ≤3¢，211 实测定量）；写面同步去 ROUND 存精确分值，读面展示一次取整
  #   ⇒ 对账页总费用与看板（usage_facts 一次求和）逐字相等。
  #   ★ 表极小（~1k 行/日），ALTER TYPE 即时；历史快照由部署后回填（/run 重跑）。
  "$ROOT_DIR/sql/migrations/startup/993_report_snapshots_exact_cost_cents.sql"
  # ★ 994（2026-11-20 会话分析闭环审计轮）：session_analytics_owner_key_and_close_path——
  #   981 会话级三视图 owner 键统一 COALESCE 双源 + end_user_count 列；四视图
  #   DROP+CREATE 重建（自愈 252 台账记 applied 而视图缺失）；session_dim 补
  #   stop_reason 列。★ 文件自带 statement_timeout=30min 守卫（视图级 SELECT
  #   在 252 实测 90s~197s，服务端默认 30s 会掐断——981 半途而废的机制）。
  "$ROOT_DIR/sql/migrations/startup/994_session_analytics_owner_key_and_close_path.sql"
  # ★ 995（2026-11-20 错误处理手册轮）：error_playbook——「错误类型 → 预定
  #   执行方案」手册两表（entries + executions）+ 5 条种子条目。
  #   ★ 幂等（CREATE TABLE IF NOT EXISTS + 表达式唯一索引 +
  #     种子 ON CONFLICT DO NOTHING）⇒ 内容指纹重放零冲突。
  #   ★ 零外部依赖 ⇒ 位置只受编号序约束（排在 994 之后）。
  "$ROOT_DIR/sql/migrations/startup/995_error_playbook.sql"
  # ★ 996（2026-11-21 青岛联通方案 W1-Q1）：tenant_budgets enforcement_mode ——
  #   租户月度预算硬拦截开关（warn 默认仅告警零变化；hard 达限网关
  #   429 tenant_budget_exceeded，default 租户与内部 key 豁免）。
  #   ★ 幂等（ADD COLUMN IF NOT EXISTS + 闭集 CHECK DO 块）⇒ 内容指纹重放零冲突。
  #   ★ 新迁移而非改 938 字节：938 已 applied+verified（245 部署）
  #     ⇒ 改字节走 content replay 连锁 break（914/928 教训，同 929/930 处置）。
  "$ROOT_DIR/sql/migrations/startup/996_tenant_budget_enforcement_mode.sql"
  "$ROOT_DIR/sql/migrations/startup/997_tasks_dimension_table.sql"
  "$ROOT_DIR/sql/migrations/startup/998_session_summaries_task_association.sql"
  "$ROOT_DIR/sql/migrations/startup/999_session_summary_layers.sql"
  # ★ 999a（2026-11-24 数据维护手册轮）：运维/数据维护手册条目六条 ——
  #   数据面异常（模型归因缺失/计费口径缺口/会话维度缺失/迁移双账本分叉/
  #   跨面视图列序漂移/归档残片）的标准处置路径。
  #   ★ 全部 prompt 型 + auto_execute=FALSE（fail-closed 同 995）。
  #   ★ 幂等（纯 INSERT + ON CONFLICT DO NOTHING，零 DDL）⇒ 重放零冲突。
  #   ★ 零外部依赖 ⇒ 位置只受编号序约束（排在 999 之后）。
  #   ★ 编号取字母后缀空号 999a（三位数惯例：sqlguard migrationNumPrefix
  #     钉死 ^[0-9]{3}_ ⇒ 四位数对全部守卫隐形；983b/983c 先例）。
  "$ROOT_DIR/sql/migrations/startup/999a_data_maintenance_playbook.sql"
  # ★ 999b/999c/999d（2026-11-26 存量缺口收口轮 · 第 31 轮）：★ 三条都是
  #   「让生产 SQL 已经引用的列真的有投递来源」—— 来源是第 30 轮新立的
  #   「生产 SQL 引用的表与列必须有投递来源创建」门（internal/schemadelivery）
  #   第一次校准时抓出的存量缺口（那三条在台账 known_undelivered.go 里逐条登记过）。
  #
  #   ★ 999b：system_probe_runs.total_tokens —— bg/systemmonitor/audit.go 的 INSERT
  #     写这一列，创建它的 346 那份件躺在 sql/migrations/domain/（不被任何通道消费）
  #     ⇒ 探针审计行静默丢失。读侧聚合同批恢复（admin/systemmonitor_handlers.go）。
  #   ★ 999c：tool_usage_stats / tool_usage_stats_hot 的 134 形状 13 列
  #     （tool_name / date / total_calls / p50…）＋ tool_id、tenant_id 去 NOT NULL
  #     （代码的 INSERT 不提供这两个值）＋ (tool_name, date) 唯一约束（供 UPSERT）
  #     ＋ 分区子表同步补列（父表加列不会自动传播到子表）。
  #   ★ 999d：licenses / releases 的 tenant_id ＋ 两个查询索引 —— tenantops 的两个
  #     租户运维接口读这一列，而 389 那份件躺在 sql/migrations/startup/up/
  #     （★ 那个目录整体不被任何通道消费：它的编号都已被根层占用）。
  #
  #   ★ 三条都排在 999a 之后（编号序）。
  #   ★ 幂等：ADD COLUMN IF NOT EXISTS / DROP NOT EXISTS ⇒ 重放无害；
  #     999c 的唯一约束用「先查 pg_constraint 再建」（PG 没有 IF NOT EXISTS）。
  "$ROOT_DIR/sql/migrations/startup/999b_system_probe_run_tokens.sql"
  "$ROOT_DIR/sql/migrations/startup/999c_tool_usage_stats_columns.sql"
  "$ROOT_DIR/sql/migrations/startup/999d_tenant_ops_scope.sql"
  # ★ 999e（2026-12-02 12h 修订审计轮投递收口）：resellers ——
  #   W4.3 渠道商门户写的表，使用方 admin/reseller_handler.go
  #   （INSERT/SELECT/UPDATE 全打它；端点 /api/resellers[/] 已在 admin/handler.go
  #   注册 ⇒ 路由是活的）。缺口本体：该迁移**从未进过任何通道** ⇒
  #   部署与新装都不建表 ⇒ 渠道商 CRUD 恒 42703／42P01（实测：
  #   admin 包的 schema_delivery_tripwire 门报 17 处未投递引用）。
  #   ★ 修法＝通道补条目即闭环：迁移件本身已自带 BEGIN/COMMIT ＋
  #   lock_timeout/statement_timeout ＋ schema_migrations 自登记（999b/c/d 同型）
  #   ＋ .down.sql 对称回滚件 ⇒ 本轮**零改动迁移内容**。
  #   ★ 幂等：CREATE TABLE/INDEX IF NOT EXISTS ⇒ 重放无害；999e 号段双账本空闲
  #   （schema_migrations 无 '999e' 行 ⇒ 从未在任何环境应用过 ⇒ 零已应用字节变更）。
  #   ★ 本行是「五点同步」的第 ⑤ 点（★ 部署通道腿 ★）—— L137「登记≠投递」教训：
  #     1000-1002 / 1007 / 1009 各缺过一次通道行。
  #   ★ 渠道商主体信息（名称/联系邮箱/佣金比例/状态）的持久化表。
  "$ROOT_DIR/sql/migrations/startup/999e_resellers_table.sql"
  # ★ 633（2026-11-27 一周审计轮投递收口）：tenant_attachment_quotas ——
  #   P0.2 附件管线轮（2026-11-26）写的配额表，使用方 domains/attachments/quota.go
  #   （INSERT/SELECT 全打它）。缺口本体：该迁移最初落在 sql/migrations/startup/up/
  #   ⇒ ★ 该目录整体不被任何通道消费（389 同款先例，known_undelivered.go 记过）⇒
  #   部署与新装都不建表 ⇒ 附件配额链恒 42P01。
  #   ★ 修法＝搬到 canonical 目录 ＋ 自带 BEGIN/COMMIT ＋ lock_timeout/statement_timeout
  #   ＋ schema_migrations 自登记（695-704 定式）＋ 通道补条目即闭环。
  #   ★ 幂等：CREATE TABLE/INDEX IF NOT EXISTS ⇒ 重放无害；633 号段双账本空闲
  #   （schema_migrations 无 '633' 行 ⇒ 从未在任何环境应用过 ⇒ 零已应用字节变更）。
  "$ROOT_DIR/sql/migrations/startup/633_tenant_attachment_quotas.sql"
  # ★ 989（2026-11-23 L20 修红轮）：会话分析族记账连续性修复 —— 981 的文件
  #   **缺 schema_migrations 自登记行** ⇒ 211 的记账链在 980 与 990 之间
  #   **断一格**（实测：211 的 public.schema_migrations 有 '980' 与 '990'、
  #   独缺 '981'；而 981 的产物【全部在场】⇒ 它确实跑过、只是没记账）。
  #   ★ 守卫式回填（981 头产物在场才记账 ⇒ 幂等、可重放、fail-safe）+ 自身自登记。
  #   ★ 新迁移而非改 981 字节：981 在 211/252 都已 applied 且 252 台账 checksum
  #     与磁盘逐字一致 ⇒ 改字节即 L23 同款分叉（914/928 教训同款）。
  #   ★ 编号取空号 989（三位数惯例：sqlguard 的 migrationNumPrefix 钉死
  #     ^[0-9]{3}_ ⇒ 四位数对全部守卫隐形；996 台账行记过同款）。
  "$ROOT_DIR/sql/migrations/startup/989_migration_ledger_session_analytics_981_repair.sql"
  "$ROOT_DIR/sql/migrations/startup/982_provider_call_attempts.sql"
	"$ROOT_DIR/sql/migrations/startup/983_request_metrics.sql"
  # ★ 984（2026-11-24 P1 会话宇宙探测误杀修复轮）：会话宇宙谓词加「真实计费豁免」
  #   —— 有真实计费的会话不因 owner 名字命中探测正则而被剔（根因：(^deployment-gate)
  #   正则误杀真实 agent 流量；211 实测 30 天 16,698 会话 / $7,163.51）。
  #   ★ 依赖 994 的四个物化视图（它重建它们）⇒ 必须排在 994 之后（已满足）。
  #   ★ 幂等：四个视图 DROP+CREATE + 索引 IF NOT EXISTS + 自登记 ON CONFLICT。
  "$ROOT_DIR/sql/migrations/startup/984_session_universe_cost_aware_probe_scope.sql"
  # ★ 985-989（2026-11-23 至 11-24 请求对账）：请求关联、媒体用量、账单存证、
  #   用量汇总、供应商合同费率。
  "$ROOT_DIR/sql/migrations/startup/985_request_reconciliation_links.sql"
  "$ROOT_DIR/sql/migrations/startup/986_provider_attempt_media_usage.sql"
  "$ROOT_DIR/sql/migrations/startup/987_provider_invoice_evidence.sql"
  "$ROOT_DIR/sql/migrations/startup/988_provider_invoice_usage_buckets.sql"
  # ★★ 供应商合同费率件 —— **原名 989_supplier_contract_rates.sql**，2026-11-24 还号到
  #   **925**（真空号）：它与 989_migration_ledger_session_analytics_981_repair.sql
  #   **同占 989** ⇒ 唯一性门红 + 安装器以文件名前缀为版本键 ⇒ 增量安装会跳过本件
  #   ⇒ public.supplier_contract_rates 建不出来（审计档 L2）。
  #   ★ **2026-11-25 订正：字节已改**（**旧字节** b32e8fb9… ⇒ **当前字节** 4efa2552…）⇒ 与 211 部署通道账本
  #     记的 content_sha256 不再逐字一致（部署通道按内容指纹走 replay）；★ 文件自身自登记已是 '925'（已改字节）
  #     ⇒ 211 台账那行 '925' 属本件，'988' 那行属 988 件。
  "$ROOT_DIR/sql/migrations/startup/925_supplier_contract_rates.sql"
  # ★ 983b（2026-11-24 12h 修订审计轮）：request_metrics 补记原始模型名列。
  #   ★ 原名 994_add_raw_model_name 与 994_session_analytics_owner_key_and_close_path
  #     撞号 ⇒ 换号（四位数 1000 对全部守卫隐形，被当场拦下；973 则是**逆序依赖**
  #     ⇒ 两条自动枚举通道只按号排序时本迁移会排在建表件之前 ⇒ ALTER 落空）。
  #   ★ 最终取 **983b**（主号+字母后缀，仓内既有合法记法 15 条）：
  #     versionPrefix 解析成 983 ⇒ 与 983_request_metrics.sql 同号 ⇒ 排序按文件名
  #     ⇒ '983_' < '983b_' ⇒ 排在 983 建表件之后 ✓（依赖已满足）。
  #   ★ 依赖 983（request_metrics 表）⇒ 必须排在 983 之后（已满足）。
  "$ROOT_DIR/sql/migrations/startup/983b_add_raw_model_name.sql"
  # ★ 983c（2026-11-24 12h 修订审计轮第二轮）：request_metrics 补复合游标索引。
  #   ★ processor.go 的 watermarkSQL 按 (occurred_at DESC, request_id DESC) 取水位线，
  #     **每批跑一次** ⇒ 而该索引**从来不存在**（迁移 983 的 11 个索引里没有它）
  #     ⇒ 2026-11-24 生产只读 EXPLAIN 实测：全表并行扫描 + top-N 排序
  #     ⇒ 340,904 行时 26,572 buffers / **117ms 每批**。
  #   ★ 依赖 983（request_metrics 表）⇒ 必须排在 983 之后（已满足）。
  "$ROOT_DIR/sql/migrations/startup/983c_add_occurred_cursor_index.sql"
  # ★ 055-058（2026-11-23 团队层级预算基础设施 W2-Q2）：团队族四表。
  #   ★ 原先**只建了 canonical + embeddata 双副本**、两条通道都没投递
  #     ⇒ 团队族四表**从来没被建过** ⇒ maas/team_budget_gate 读不到表。
  #   ★ 四条自带幂等守卫与 ON CONFLICT 自登记 ⇒ 补投递不产生重复应用风险。
  #   ★ 相对顺序不可打乱：057 给 api_keys 加 team_id 并外键引用 teams(id)
  #     ⇒ 必须排在 055 之后（已满足）。
  "$ROOT_DIR/sql/migrations/startup/055_teams_table.sql"
  "$ROOT_DIR/sql/migrations/startup/056_user_teams.sql"
  "$ROOT_DIR/sql/migrations/startup/057_api_keys_team_id.sql"
  "$ROOT_DIR/sql/migrations/startup/058_team_budgets.sql"
  "$ROOT_DIR/sql/migrations/startup/973_request_metrics_projection.sql"
  # ★ 1000-1002（2026-11-26 上游计费 P0 轮）：计费状态追踪 ＋ 账单付款追踪 ＋
  #   计费重试队列。上游已把三条登记进安装器 TSV 清单（manifest 411 → 412）
  #   ⇒ 本通道（部署通道）补三条目＝五点同步的部署腿。
  #   ★ 三条自带 BEGIN/COMMIT ＋ 5s lock_timeout 守卫（999a/999d 口径）。
  #   ★ 相对顺序：1001 读 1000 的 billing_status ⇒ 顺序不可打乱。
  "$ROOT_DIR/sql/migrations/startup/1000_billing_status_and_credit_limit.sql"
  "$ROOT_DIR/sql/migrations/startup/1001_bill_payment_tracking.sql"
  "$ROOT_DIR/sql/migrations/startup/1002_billing_retry_queue.sql"
  # ── 492（2026-11-27 W4.3 渠道商车道轮）────────────────────────────────
  #   channels / customers / channel_users / channels_customers 四张表。
  #   ★ 本轮投递收口：492 源文件存在但【从未在任何通道】⇒ 生产库无表
  #   ⇒ admin/channels.go 四处引用 42P01 ⇒ W4.3 上线受阻。
  #   ★ 五点同步补全（embeddata/go:embed/StartupFiles/apply脚本/TSV manifest）。
  #   ★ 492 自带事务包裹 ＋ 自登记 ⇒ 符合≥952双账本纪律。
  #   ★ 从未应用过 ⇒ 零已应用字节变更。
  "$ROOT_DIR/sql/migrations/startup/492_channels_customers.sql"
  "$ROOT_DIR/sql/migrations/startup/983j_request_metrics_973_repair.sql"
  "$ROOT_DIR/sql/migrations/startup/983k_request_metrics_daily_summary.sql"
  "$ROOT_DIR/sql/migrations/startup/983l_request_metrics_daily_board.sql"
  "$ROOT_DIR/sql/migrations/startup/983m_request_metrics_daily_history.sql"
  "$ROOT_DIR/sql/migrations/startup/983n_request_metrics_daily_tenant_history.sql"
  "$ROOT_DIR/sql/migrations/startup/983o_request_metrics_daily_history_details.sql"
  "$ROOT_DIR/sql/migrations/startup/983p_request_metrics_history_pages.sql"
  "$ROOT_DIR/sql/migrations/startup/983q_request_metrics_board_hours.sql"
  "$ROOT_DIR/sql/migrations/startup/983r_request_metrics_board_hour_distributions.sql"
  # ★ 1003（2026-11-27 三级配额制轮）：组织层级 + 组织/用户积分钱包。
  #   organizations ＋ users.org_id ＋ org_credit_wallets ＋ user_credit_wallets
  #   ＝ 租户→组织→用户三级额度链数据面。自带 BEGIN/COMMIT ＋ 5s lock_timeout
  #   守卫（1000 同款）。幂等 DDL；fresh 新装实证见该轮审计块。
  "$ROOT_DIR/sql/migrations/startup/1003_org_hierarchy_and_wallets.sql"
  # ★ 1004（2026-11-27 三级配额制轮）：三级模型过滤。
  #   tenant_model_policies.mode（allow/deny 双模，缺省 deny=既有语义）＋
  #   org_model_policies / user_model_policies（024 范式：软删+视图+审计）。
  #   自带 BEGIN/COMMIT ＋ 5s lock_timeout 守卫；依赖 1003 organizations。
  "$ROOT_DIR/sql/migrations/startup/1004_three_tier_model_policies.sql"
  # ★ 1004A/1004B（2026-12-03 L309 轮补投递腿）：默认组织支持 + 强制组织归属。
  #   09641a5fc 引入（三级钱包扣费配套）但全投递通道未登记 ⇒ 升级库与新装库
  #   都建不出 is_default 列 ⇒ maas/deduct_three_tier.go 的
  #   `default_org.is_default = true` JOIN 直接 42P01。幂等 DDL ＋ 自带
  #   BEGIN/COMMIT ＋ SET LOCAL 锁守卫；无 down 件。1004B（org_id NOT NULL）
  #   沿文件头自述为「P1 可选」——登记投递腿 ≠ 立即执行。
  #   ★ 修复（2026-12-03）：从 1012 之后移至此处，确保依赖顺序正确。
  "$ROOT_DIR/sql/migrations/startup/1004A_default_org_support.sql"
  "$ROOT_DIR/sql/migrations/startup/1004B_enforce_org_not_null.sql"
  # ★ 1005（2026-11-27 三级配额制 P1-b）：users.roles 多角色数组。
  #   role 保留为主角色（存量兼容）；roles 空 = 有效集回落 [role]。
  "$ROOT_DIR/sql/migrations/startup/1005_user_roles_array.sql"
  # ★ 1006（2026-11-28 42P01 根残留清理）：DROP 528 复活的孤儿函数
  #   promote_request_logs_bodies_hot_to_partition（体引用的表已被 890 删
  #   ⇒ hot cron 能力探针见函数在就执行 ⇒ 每批 42P01；211 真机实证
  #   10 分钟 29 条 ERROR）。down 件按 528 up 原体还原。
  "$ROOT_DIR/sql/migrations/startup/1006_drop_orphan_v1_promote_function.sql"
  # ★ 1007（2026-11-28 A5 供应商协议自适应配套，731c207f73 交付）：扩展
  #   credential_model_capabilities CHECK 支持多协议能力键
  #   （{protocol_prefix}_{nonstream|stream}；既有两值向后兼容）。
  #   ★ 1007 原提交只投了安装器五点（embeddata/go:embed/map/StartupFiles/TSV），
  #     **部署通道 files=() 缺位** ⇒ 部署库永不应用 ⇒ CHECK 扩展在 211/252
  #     不生效（L137「登记≠投递」同型）——本行补第五点。自带 BEGIN/COMMIT
  #     ＋ 5s lock_timeout 守卫；DROP CONSTRAINT IF EXISTS + ADD 幂等。
  "$ROOT_DIR/sql/migrations/startup/1007_credential_capabilities_multiprotocol.sql"
  # ★ 1008（2026-11-29 billing 引擎插件化接线包）：分层计费四张表
  #   （billing_configs/api_key_billing_map/billing_plans/booster_packs）
  #   ＋ updated_at 触发器 ＋ 3 个默认套餐。原 maas/billing/migrations/001
  #   迁移有 P0 语法错误（表级 UNIQUE 表达式非法，12h 审计 A-1）且不在任何
  #   投递通道（schemadelivery known_undelivered 台账登记）⇒ 接线包按五点
  #   同步投递：A-1 修正为表达式唯一索引（tenant_id,(COALESCE(user_id,''))），
  #   admin_api.go upsert 的 ON CONFLICT 目标逐字配对；全部 IF NOT EXISTS
  #   幂等（真库连跑两遍实测绿）＋ 台账自登记（1005 同款）。外键依赖
  #   api_keys（既有表）。安装器四点（embeddata 副本/go:embed/StartupFiles/
  #   安装器 TSV）同笔补齐——本行是第五点（L137「登记≠投递」教训：
  #   1000-1002 与 1007 各缺过一次通道行）。
  "$ROOT_DIR/sql/migrations/startup/1008_billing_system_tables.sql"
  # ★ 1009（2026-12-01 vapeur claude 流式解封，211 生产活体复放后上游实测放开）：
  #   把 vapeur × claude 的绑定从 non_stream_only 翻回 both（幂等 IS DISTINCT FROM），
  #   修的是「apiclaude 502 故障窗 ⇒ 仅剩 vapeur ⇒ 流式请求被 stream-mode 门清零」
  #   这条客户端硬失败链。★ 上游 7e4faa4807 只做了五点同步里的四点（★ 缺本通道腿 ★
  #   ⇒ 存量库 211／252 永远拿不到这个解封 ★）⇒ 本行补第六点。
  #   ★ 本迁移是多语句（UPDATE ＋ COMMENT）★ ⇒ L253 轮按 1007／1008 同款补了事务包裹
  #     （BEGIN; … COMMIT; ＋ 锁守卫）★ 与本通道腿同笔落盘 ★
  "$ROOT_DIR/sql/migrations/startup/1009_vapeur_claude_stream_unblock.sql"
  # ★ 2026-12-01 迁移 1010：vapeur gemini 协议支持
  #   vapeur adaptive_allowed 配置缺少 gemini-generate，导致 gemini 模型回退到
  #   openai-completions（不兼容）。本迁移添加 gemini-generate 到允许列表。
  "$ROOT_DIR/sql/migrations/startup/1010_vapeur_gemini_protocol.sql"
  # ★ 1011（2026-12-02 Casdoor 组织映射轮）：casdoor_org_mapping 表。
  #   配置驱动的组织自动分配：Casdoor 用户字段（Affiliation/Tag/Type）→
  #   本地业务组织。配合 pkg/authplugin/casdoor/org_mapper.go 登录时
  #   自动设置 users.org_id。
  #   ★ 改号说明：原 1005 与上游 1005_user_roles_array 撞号 ⇒ 顺延 1011。
  #   ★ 自带 BEGIN/COMMIT ＋ 5s lock_timeout / 10min statement_timeout 守卫；
  #     CREATE TABLE/INDEX IF NOT EXISTS 幂等（重放无害）。
  "$ROOT_DIR/sql/migrations/startup/1011_casdoor_org_mapping.sql"
  # ★ 1012（2026-12-03 L309 轮改号）：organizations 组织层级支持（parent_org_id）。
  #   预留设计件（文件头自述⏳待业务确认），原 1005 与上游 1005_user_roles_array
  #   撞号 ⇒ 顺延 1012（沿 1c787817a 先例）；零环境应用过 ⇒ 改号零重放风险。
  #   自带 BEGIN/COMMIT ＋ SET LOCAL lock_timeout/statement_timeout 守卫；
  #   ADD COLUMN IF NOT EXISTS 幂等（重放无害）。
  "$ROOT_DIR/sql/migrations/startup/1012_org_hierarchy_support.sql"
  # ★ 1013（2026-12-03 会话标题生成投递轮）：sessions 表标题字段
  #   —— 添加 auto_title/title_version/is_manual_title/title_generated_at 四列
  #   支持 LLM 自动生成会话标题功能（提升用户体验和会话可搜索性）。
  #   ★ 缘起：admin/session_title_handler.go 的 SQL 引用这些列，而 1013
  #     那份件只躺在 sql/migrations/startup/ ⇒ **不在任何投递通道** ⇒
  #     升级库与新装库**都建不出这些列** ⇒ 标题生成 API 42703（列不存在）。
  #   ★ 本行是部署通道投递腿 —— schema_delivery_tripwire_test.go 检测到
  #     9 处未投递对象引用并阻止上线（4a24233e82 基线红）。
  #   ★ 自带 BEGIN/COMMIT；ALTER TABLE ADD COLUMN IF NOT EXISTS 幂等（重放无害）；
  #     包含索引创建（idx_sessions_auto_title / idx_sessions_title_generation_status）
  #     和长度约束（auto_title ≤ 50 chars）；有配套 down 迁移可回滚。
  "$ROOT_DIR/sql/migrations/startup/1013_session_title_fields.sql"
  # ★ 1014（2026-12-03 Casdoor 参数可配置化轮）：plugin_config.casdoor_config JSONB。
  #   管理面可持久化 Casdoor 连接参数（endpoint/client_id/client_secret(密文)/
  #   organization/application/tls_skip_verify/certificate），配合 plugin-config
  #   PUT 面的参数级热切换（重建 casdoor provider 实例），不再只依赖 CASDOOR_* env。
  #   ★ 自带 BEGIN/COMMIT ＋ SET LOCAL 5s lock_timeout / 10min statement_timeout 守卫；
  #     ALTER TABLE ADD COLUMN IF NOT EXISTS 幂等（重放无害，单例行表、元数据级毫秒操作，
  #     本地一次性 PG 空库实测 0.917ms）；自登记 schema_migrations（ON CONFLICT DO UPDATE）；
  #     有配套 down 迁移可回滚。
  "$ROOT_DIR/sql/migrations/startup/1014_plugin_config_casdoor_params.sql"
  # ★ 1015（2026-12-15 L432 轮 · 366 投递缺口族出路 A）：subscription_plans 的
  #   admin 写模型 14 列 ＋ billing_configs 3 列。★ **对在役表做 ALTER**（★ 而非
  #   搬运冻结通道的 366 ★）⇒ 正典通道已有同名同表 ⇒ 搬运会制造假绿。
  #   幂等：全部 ADD COLUMN IF NOT EXISTS ＋ 索引 IF NOT EXISTS ＋ 种子 ON CONFLICT
  #   DO NOTHING ＋ 自登记 ON CONFLICT DO UPDATE ⇒ 重放无害。
  "$ROOT_DIR/sql/migrations/startup/1015_subscription_plans_commerce_columns.sql"
  # ★ 1016（2026-12-21 L445 批判式审计轮 · G4 半开兜底 F1 根因）：视图
  #   v_routable_credential_models 的 unavailable_reason CASE 顺序修正 ——
  #   周期配额耗尽（quota_state='periodic_exhausted'）必须**先于** 'suspended'
  #   判定 ⇒ 否则对外报 'availability_suspended'，把「可恢复的周期配额」
  #   伪装成「人工挂起」，半开兜底词表里的 'quota_periodic_exhausted' 分支
  #   永远命中不到（211 真库实测：quota_periodic_exhausted 计数为 0）。
  #   ★ 只改视图口径、**不改 is_routable 判据** ⇒ 周期配额凭据仍不可路由。
  #   ★ 幂等：CREATE OR REPLACE VIEW（重放无害）；自带 BEGIN/COMMIT。
  "$ROOT_DIR/sql/migrations/startup/1016_v_routable_credential_models_quota_reason_priority.sql"
  # ★ 1017（2026-12-21 余额归一化路由与访问套餐轮）：credentials 余额归一化四列
  #   （balance_expiring_usd / balance_expires_at / balance_period_value_usd /
  #   balance_spend_mode）＋ access_packages / members / grants / prices 四表。
  #   幂等：ADD COLUMN IF NOT EXISTS ＋ CREATE TABLE/INDEX IF NOT EXISTS ＋
  #   约束 DO 块 ＋ 自登记 ON CONFLICT DO UPDATE ⇒ 重放无害；自带 BEGIN/COMMIT
  #   与 SET LOCAL 5s lock_timeout / 10min statement_timeout 守卫；有配套 down 件。
  "$ROOT_DIR/sql/migrations/startup/1017_balance_routing_and_access_packages.sql"
  # ★ 1018（2026-12-23 管理台三级额度与用量轮）：period_quota_policies 表
  #   （tenant/org/user 三级 daily/weekly/monthly 周期性额度策略）。幂等：
  #   CREATE TABLE/INDEX IF NOT EXISTS ＋ 自登记 ON CONFLICT DO UPDATE ⇒ 重放
  #   无害；自带 BEGIN/COMMIT 与 SET LOCAL 5s lock_timeout / 10min
  #   statement_timeout 守卫；有配套 down 件。
  "$ROOT_DIR/sql/migrations/startup/1018_period_quota_policies.sql"
  # ★ 1019（2026-12-25 T-05 / S-W4 P0）：models_canonical.residency 模型归属标签
  #   （local/domestic_cloud/overseas/unknown），供安全内核 P5 出域闸使用；默认
  #   'unknown' ⇒ Bank 画像下按受限目标处理，默认画像行为零变更。幂等：ADD COLUMN
  #   IF NOT EXISTS ＋ 约束 DO 块 ＋ 自登记 ON CONFLICT DO UPDATE ⇒ 重放无害；
  #   自带 BEGIN/COMMIT 与 SET LOCAL 5s lock_timeout / 10min statement_timeout 守卫；
  #   有配套 down 件。
  "$ROOT_DIR/sql/migrations/startup/1019_model_residency.sql"
  "$ROOT_DIR/sql/migrations/startup/1021_scoped_mcp.sql"
  "$ROOT_DIR/sql/migrations/startup/1022_period_quota_reservations.sql"
  # ★ 1023（2026-12-29）：凭据复合限流模式 rpm_and_concurrent 的 DB 约束
  #   （移除 479/db.go 的四值旧约束 credentials_concurrency_mode_check ＋
  #   五值模式约束 ＋ 双限额约束）。幂等：DROP IF EXISTS ＋ ADD CONSTRAINT ＋
  #   自登记 ON CONFLICT DO UPDATE ⇒ 重放无害；自带 BEGIN/COMMIT 与
  #   SET LOCAL 5s lock_timeout / 10min statement_timeout 守卫；有配套 down 件。
  "$ROOT_DIR/sql/migrations/startup/1023_credentials_rpm_and_concurrent_mode.sql"
)



# 2026-09-21 内容指纹重放通道（纪律⑨，F4 机制债收口）：当某个"已应用"的
# 迁移文件内容被加固（幂等守卫重建、canonical 清单扩充等）而编号不变时，
# 仅按文件名记账的台账永远不会重放它——644 的 self_check_runs CHECK 就因此
# 在 252 上停在 09-03 旧版清单，运行时写新类别全被 23514 拒绝（2026-09-21
# 复核轮 F4，当时靠手工重放解围）。本清单登记"内容已加固、必须在下次部署
# 重放"的文件，格式 "basename|当前内容 sha256"：
#   - 台账行 sha 为 NULL（遗留记账）且文件在清单中 → 按当前内容重放一次，
#     然后台账记录 sha，此后进入常规指纹管理；
#   - 台账行 sha 非空且与文件当前 sha 不一致 → 内容在应用后又变更，自动
#     重放（幂等契约兜底安全性）；
#   - 台账行 sha 与文件一致 → 正常跳过。
# 清单条目与文件内容由契约测试（apply-db-revision-sequence_test.sh）核对，
# 文件再改动而条目未同步时门禁变红——白名单自清洁，与 sqlreadguard 同款。
legacy_content_replays=(
  # 2026-09-21 复核轮 F4：§C DO 块重建 self_check_runs CHECK 为 canonical
  # errorsx 类别清单（09-03 应用的是缺 concurrent 等类别的旧版）。文件自带
  # definition-aware 守卫（canonical CHECK 已在位时不再重跑 ADD CONSTRAINT），
  # 重放对已修复库是幂等 no-op，对未修复库补齐加固。
  '644_tuning_views_selfcheck_and_candidate_failure_cache.sql|5dc5731fb58af65039a26536d7867ffba55c77169d0e5cc4db84aa1e0ea4553c'
  # 2026-11-17 简易总览页部署轮（并行车欠账收口）：965/966/968/969 四份迁移
  #   **内容加固** ⇒ 必须按当前内容重放一次，否则本轮修复到不了已部署的库。
  #   加固内容与重放理由：
  #   · 966/968/969：**补 ≤952 自登记纪律要求的 INSERT INTO
  #     public.schema_migrations**（它们的 down 侧一直带着配对的
  #     DELETE FROM ... WHERE version = 'NNN'，只有 up 侧漏写）。
  #     211 实测（acc-pg17 / llm_gateway）：auth_id_mapping /
  #     plugin_config / approval_casdoor_mapping 三张表**对象在场**，
  #     但 schema_migrations 里**没有** 966/968/969 这三行 ⇒ 记账链断层
  #     （950/951/957/958 同款）：人读台账少记、审计按台账判「未应用」
  #     会得出与事实相反的结论。文件自带的 INSERT 是 ON CONFLICT DO UPDATE
  #     ⇒ 重放幂等。
  #   · 965：statement_timeout 由 60s 抬到 10min（含非并发 CREATE INDEX
  #     ⇒ 命中「全表扫描类 DDL」预算门；211 上按最坏行数 4,193,280 行实测
  #     建索引 2.999s，按 761 同一惯例留足争用余量）。
  #   ★ 重放安全性：三份的 DDL 全是 IF NOT EXISTS / ON CONFLICT 形态
  #     （对象已在场 ⇒ 零行为变化），965 的重放只多写一条台账描述。
  '965_api_key_concurrency_minute.sql|f1b874f154ac6d79cbc4d44eac0fe8c34204f8d128ecbdfe5c973147ecd9d79b'
  '966_auth_id_mapping_canonical_channel.sql|27fffb9db3fae00be50f9f2940c90ef340c468bf2ae5ffdaa129f629bcaef527'
  '968_plugin_config.sql|7f9f785d79c45027b83f70cbfbe67a312264142057a56010d948091e905836be'
  '969_approval_casdoor_mapping.sql|c0292e37db9fefecfcd6aca215f5082472a0dde90046aa5aece2bf830979c4f0'
  #   · 970：补「全表扫描类 DDL 预算」的**实测**注释（211 上按最坏行数
  #     100,000 行实测两条索引 80.285 / 89.610 ms；10min 预算本就已就位）。
  #     重放对本表是零行为变化（CREATE TABLE/INDEX ... IF NOT EXISTS）。
  '970_market_price_platform_quotes.sql|9c99083a1b1bfd99ee360c9346d5034c2a4687edda7951ded4081d3a306304e8'
  #   · 974：行情面身份对齐（970 表加 tier/model_kind/cache_hit 列 + tier 感知
  #     PK + 940 遗留身份漂移行清理）。幂等可重放（ADD COLUMN IF NOT EXISTS /
  #     DROP+ADD CONSTRAINT 带 IF EXISTS / DELETE 带谓词）。
  '974_market_price_identity_and_tier.sql|f30bbbd9371d3f4b3ba22c5a8d4665564c826efcfb2f98f2753ffa3d004fa03e'
  #   · 975：定价建议审计（source 闭集扩 market_suggestion + 批次留痕表）。
  '975_pricing_suggestion_audit.sql|8a147884476af997f91bb9c3aa1cb8e02f43c2b050455fae94450a25685e2784'
  #   · 976：970 表键粒度对齐源侧观测键（source_region 列 + PK 并入
  #     source_region/currency）。幂等可重放（ADD COLUMN IF NOT EXISTS /
  #     DROP+ADD CONSTRAINT 带 IF EXISTS / DELETE 带谓词 / CREATE INDEX IF NOT EXISTS）。
  '976_market_price_platform_quote_region.sql|5c2964a4b63613dcbf12cf90f657fc5c98ffe6b822689ea373b6c6959ecda1bb'
  # 2026-11-19 统计一致性补登轮：990/991 在本清单登记**之前**已被并行车在
  #   252（共享 PG）手工应用（本地测试环境同：文件直跑 + 台账 ON CONFLICT 补录，
  #   sha 为 NULL 的遗留记账形态）⇒ 按内容指纹重放通道首跑时按当前内容重放一次
  #   并开始指纹管理。两件全幂等（ADD COLUMN IF NOT EXISTS / CREATE OR REPLACE /
  #   台账 ON CONFLICT DO UPDATE）⇒ 重放零行为变化。
  #   ★ 2026-11-19 合流：正本采纳上游 245 已部署字节（e3ae272c…/eb5fec70…，
  #   见 db-changelog「deploy 245 build_seq 3134」台账 applied+verified 行）；
  #   指纹同步为上游正本实测值，遗留记账（NULL sha）按此收口。
  '990_stats_consistency_fixes.sql|e3ae272caa3e659c20e6cc40b821a275d9bdd1202bafa11a2eb636367a0e9401'
  '991_stats_timezone_standardization.sql|eb5fec70f9cfb295fe03e224f9a13686490f6251fe396b06068a0f2ddbec8df3'
)

# 2026-09-05 PG log audit follow-up (function clobber guard): 572 and 563
# both CREATE OR REPLACE update_session_summary() and 563's older body
# silently overwrote the 572 fix one second after it applied (397 x 22003
# on the day). Any function defined by more than one sequence file must be
# registered below as an intentional chain, written in EXACT sequence order
# with the intended final definition LAST — a chain whose entries drift out
# of sequence order fails the equality check below. Unregistered duplicates
# abort the deployment before the first file is applied. The scanner strips
# SQL line/block comments and dollar-quoted bodies, so prose or dynamic SQL
# that merely mentions CREATE OR REPLACE cannot trigger it.
intentional_function_chains=(
  # ★ 962（2026-11-12 48h 审计第五轮）：recent_cache_hit_rate 的**谓词**
  #   改成与既有索引 idx_session_turns_hot_credential_ts **逐字同形**
  #   （修「凭据监控摘要在 245/154 上必 500」：旧谓词不是索引键表达式 ⇒
  #   planner 用不上该索引 ⇒ 每次调用扫 3 小时窗全量 ⇒ 1959 次调用
  #   ⇒ 越过 15s context ⇒ 500）。
  #   链序 = 投递序 915 → 962，**962 必须是最后一项**——它是活库里应有的最终体。
  #   ★ 签名/返回契约/采样窗口全不变（只有 WHERE 谓词的写法变了）⇒ 调用方零改动。
  #   ★ 少这一行，211 通道会在应用任何文件之前 abort（exit 5）——
  #     本轮实测：补登记 962 进 files=(...) 后，211 部署被 clobber 守卫拦死
  #     （EXIT=1，消息逐字给出要登的链）⇒ 按消息补登即通。
  #   ★ 注意：同名的 recent_success_rate **不需要**这一行 ——
  #     890（第一个定义 recent_success_rate 的迁移）**已被整行注释移出自动重放列表**
  #     （它自带非空闸 ⇒ 天然不可自动重放，见上方 890 条目）⇒
  #     通道里只有 962 定义它 ⇒ 不构成「多文件重定义」。
  'recent_cache_hit_rate|915_recent_cache_hit_rate.sql|962_recent_success_rate_index_aligned.sql|'
  # 919（2026-10-29，R176 252 SQL 日志审计轮）重定义
  # refresh_ursm_snapshot_slot_daily：在 892 的体上增加 active_minutes 列
  # （hour 粒度 = count(DISTINCT date_trunc('minute', snapshot_ts))，minute 恒 1）
  # 并让 ON CONFLICT DO UPDATE 同步该列。签名不变、调用方零改动。
  # 链序 = 投递序 892 → 919，**919 必须是最后一项**——它是活库里应有的最终体。
  # 少这一行，部署会在应用任何文件之前 abort（exit 5）。登记由 24h 审计第 5 轮
  # 之后的 /live 点选联动轮补录（部署被本守卫拦下时按错误消息逐字补登）。
  'refresh_ursm_snapshot_slot_daily|892_ursm_snapshot_slot_daily.sql|919_ursm_slot_daily_active_minutes.sql|'
  # 857 (2026-10-13) 重定义 analyze_llm_gateway_table_stats：给「当月列存分区」
  # 分支加陈旧度闸门。链序必须是 838 → 839 → 857，且 **857 必须是最后一项**——
  # 它是活库里应有的最终体。少这一行，部署会在应用任何文件之前 abort（exit 5），
  # 因为一个函数被三个通道文件重定义而未登记为有意链。
  'analyze_llm_gateway_table_stats|838_analyze_skip_frozen_month.sql|839_autovac_current_month_heap_handoff.sql|857_analyze_columnar_staleness_gate.sql|'
  # 829 (2026-10-05, Owner 拍板补登通道腿) 重定义
  # ensure_request_logs_bodies_partition 为**纯 heap**，去掉 765 引入的
  # citus_columnar/USING columnar 分支。链序必须是 694 → 765 → 829：
  # 694 是 Asia/Shanghai 时区钉扎版，765 叠加列存分支，829 撤掉列存分支，
  # **829 必须是最后一项**——它是活库里应有的最终体。少了这一行，
  # 部署会在应用任何文件之前就 abort（exit 5），因为一个函数被三个
  # 通道文件重定义而未登记为有意链。
  'ensure_request_logs_bodies_partition|694_partition_ensure_timezone.sql|765_bodies_columnar_storage.sql|829_bodies_columnar_rollback.sql|'
  # 534 (24h 审计第二十八轮 canonical 收编) 引入 ensure_handoff_logs_partition
  # 的 columnar 体；714 的 handoff_logs 腿是同一函数的 Asia/Shanghai 时区钉扎版
  # （DECLARE 初始化器移入函数体）。863（2026-10-14 211 日志审计轮）在 714
  # 之上做存储形态自适应：挂对父表即合法（columnar 只是优化）、无 pgcolumnar
  # 环境（restore 血统，如 211 acc-pg17）建 heap 分区；714 的时区钉扎语义
  # 原样保留。863 必须保持为最后一项——它是活库里应有的最终体。
  'ensure_handoff_logs_partition|534_handoff_logs_hot_columnar.sql|714_partition_timezone_pin_remaining.sql|863_handoff_partition_am_aware.sql|'
  # 2026-10-10 host-first deploy: 640 was registered for 713's client_protocol
  # prerequisite. It also redefines promote_session_turns_hot_to_partition, and
  # 640 is sequenced AFTER 707 — which the block comment above names as the
  # single authoritative rewriter of that function within this list. So 707
  # must stay first and 640 last, or the SELECT * form 707 installs would be
  # clobbered.
  #
  # 2026-10-16 retire 轮改判：上面把 640 当作「终态体」正是本次数据丢失缺陷的
  # 根因。640 的硬编码 54 列清单相对 hot 的 106 列静默丢弃 52 列（含
  # trace_events），晋级不报错、计数照常递增——两侧列集合全等，707 的列形状
  # 守卫因此完全看不出问题（它守的是表形状，不是搬运清单）。
  # 链序现为 707 → 640 → 869，**869 必须是最后一项**：它是活库里应有的终态体
  # （目录派生列清单 + 列形状守卫 + 后置条件）。链里去掉 869，部署会在应用任何
  # 文件之前 abort（exit 5）。
  #
  # 2026-10-23（897，会话族 final_success 自愈轮）链序追加为
  # 707 → 640 → 869 → 897，**897 必须是最后一项**：它的函数体 = 869 的终态体
  # （目录派生列清单 + 列形状守卫 + 后置条件）**再插入一处 demote 步**
  # —— 在批次选取之前把「父表已持有同键 mark」的 hot 行降级为
  # is_final_success=FALSE（语义「输家 = superseded，历史不改写」⇒ 零语义变更）。
  # ★ 897 的自愈步与 695 给 v1 request_logs 族加的 demote 步**逐字同款**；
  #   而 890 退役了那个族 ⇒ ⇒ 真正的会话族一直缺这一步 ⇒ ⇒ 23505 整批回滚。
  # ★ 链里去掉 897，部署会在应用任何文件之前 abort（exit 5）——**这是有意的**：
  #   少登记它 = 让 897 的函数体被 869 覆盖 = 自愈静默失效（而且 897 自己那条
  #   后置条件断言也会红）。★ 897 在 files 数组里排在 895 之后 ⇒ 链序与投递序一致。
  # ★ 963（2026-11-13 53 增量移交轮）追加为链尾：函数体 = 897 逐字，仅把签名
  #   默认 '7 days' → '8 hours'（688 对齐被 640 事故覆盖、869 有意保守在役错值
  #   之后的再对齐）。963 必须是最后一项 —— 它是活库里应有的最终体（默认值面）。
  'promote_session_turns_hot_to_partition|707_session_turns_s1a.sql|640_session_turns_protocol_fields.sql|869_promote_session_turns_trace_events.sql|897_session_turns_promote_final_success_self_heal.sql|964_promote_session_turns_default_retention_realign.sql|'
  # 2026-10-23（§143.97，会话族 hot 排水轮）：promote_session_bodies_hot_to_partition
  # 的链 = 708 → 899，**899 必须是最后一项**。
  #
  # ★ 615/626/638 **不在**本通道 files=() 里 ⇒ 不进链（只有通道内实际投递的
  #   文件才构成链；615/626/638 只在 installer 的 StartupFiles 链上跑）。
  # ★ 708 在通道里、899 也在通道里 ⇒ 同一函数被两个通道文件重定义 ⇒ 必须登记
  #   ⇒ 否则部署在应用任何文件之前就 abort（exit 5）。
  #
  # ★ 899 是活库里应有的终态体：它的函数体 = **生产现行体**（= db/db.go 的
  #   ensureSessionBodiesPromoteDrain，逐字）⇒ 裸 ON CONFLICT DO NOTHING
  #   （**无仲裁目标**）+ reconciled CTE + 形状守卫 + try-lock。
  # ★ 而 708 的形态是带仲裁目标的 `ON CONFLICT (id, partition_date)` ⇒ 那个
  #   仲裁目标**不覆盖**父表的 session_bodies_tenant_request_partition_key
  #   UNIQUE (tenant_id, request_id, partition_date) ⇒ ⇒ 23505 不被兜住 ⇒
  #   ⇒ 整批回滚 + 毒丸行卡死 hot 窗口（2026-09-17 PG 日志审计 65 轮实测）。
  # ★ ⇒ 链里去掉 899，部署会把 708 的形态装回生产 ⇒ **修法在通道路径上失效**
  #   ——**这是有意的**：少登记它 = 让 Go 侧的修法被迁移侧的旧形态覆盖。
  # ★ 899 在 files 数组里排在 897 之后 ⇒ 链序与投递序一致。
  'promote_session_bodies_hot_to_partition|708_session_bodies_s1a.sql|899_session_bodies_promote_body_sink.sql|'
  # 563 restores the hot trigger with the corrected unbounded-numeric ratio
  # body; 661 re-asserts the same fixed body AFTER 563 and validates the
  # function source. 572 must stay before 563; 661 must stay last.
  # 2026-10-12: 358 (channel-leg registration round) also redefines the
  # trigger body between 563 and 661; the final body stays 661's, matching
  # the scan-leg numeric order production received (572, 563, 358, 661).
  # 2026-11-19 (990 补登轮): 990 redefines the body a final time (adds
  # total_credits_charged / avg|min|max_ttft_ms feed-through). The trigger
  # itself is retired (890 physically dropped it with the v1 family), so the
  # body is dead code, but the clobber guard still requires the chain to end
  # at the LAST definition in this list — 990 must stay last.
  # ★ 2026-11-19 合流注记：链尾 990 为双方同轮各自登记（链序=投递序）。
  'update_session_summary|572_session_summary_large_token_ratio.sql|563_session_summary_trigger_on_hot.sql|358_session_ownership.sql|661_session_summary_token_ratio_reassert.sql|990_stats_consistency_fixes.sql|'
  # 2026-10-12 channel-leg registration: the candidate_failure_logs promote
  # chain as sequenced here is 392 (first partitioned promote) → 628 (v3,
  # carries aggregation_id) → 698 (Asia/Shanghai timezone pin, still carrying
  # aggregation_id). 698 must stay last — it is the final body production's
  # numeric-order scan leg ended with, same as this chain.
  'promote_candidate_failure_logs_hot_to_partition|392_candidate_failure_logs_monthly_partition.sql|628_candidate_failure_logs_promote_atomic_v3.sql|698_promote_hot_partition_timezone_pin.sql|'
  # 2026-10-12 channel-leg registration: 358 redefines 357's
  # refresh_session_analytics_views when it takes over session ownership
  # analytics; 358 stays last, matching production's numeric order.
  'refresh_session_analytics_views|357_session_analytics_aggregation_views.sql|358_session_ownership.sql|'
  # 2026-10-12 channel-leg registration: the candidate-binding scope revision
  # trigger bodies are defined in 541/569, extended by 571, and reconciled by
  # 578; 578 stays last on every chain, matching production's numeric order.
  'bump_candidate_binding_scope_revision_insert|541_candidate_binding_scope_revision.sql|578_candidate_binding_scope_filter_disabled.sql|'
  'bump_candidate_binding_scope_revision_update|541_candidate_binding_scope_revision.sql|578_candidate_binding_scope_filter_disabled.sql|'
  'bump_candidate_binding_scope_revision_delete|541_candidate_binding_scope_revision.sql|578_candidate_binding_scope_filter_disabled.sql|'
  'bump_candidate_binding_scope_revision_canonical_insert|569_candidate_binding_scope_revision_canonical.sql|571_candidate_binding_scope_revision_canonical_priority_hash.sql|578_candidate_binding_scope_filter_disabled.sql|'
  'bump_candidate_binding_scope_revision_canonical_update|569_candidate_binding_scope_revision_canonical.sql|571_candidate_binding_scope_revision_canonical_priority_hash.sql|578_candidate_binding_scope_filter_disabled.sql|'
  'bump_candidate_binding_scope_revision_canonical_delete|569_candidate_binding_scope_revision_canonical.sql|571_candidate_binding_scope_revision_canonical_priority_hash.sql|578_candidate_binding_scope_filter_disabled.sql|'
  'bump_candidate_binding_scope_revision_canonical_pm_update|569_candidate_binding_scope_revision_canonical.sql|571_candidate_binding_scope_revision_canonical_priority_hash.sql|578_candidate_binding_scope_filter_disabled.sql|'
  # 654 supersedes 653's DELETE-based archive body with the columnar-safe
  # DETACH PARTITION + DROP path and must stay the later entry.
  'archive_credential_model_index|653_archive_credential_model_index_canonical_return.sql|654_archive_credential_model_index_detach_drop.sql|'
  # 658 extends 656's promote body with the 15 structured feature columns and
  # must stay the later entry.
  'promote_auto_route_selections_hot_to_partition|656_auto_route_selections_hot.sql|658_auto_route_structured_features.sql|'
  # 697 appends system_fingerprint to the three explicit column lists on top
  # of 695's body (self-heal demote kept); 698 adds the Asia/Shanghai pin on
  # top of 697's body and must stay the later entry.
  # 739 (R56) re-derives the body on top of 698 adding credits_rate_multiplier
  # to the three explicit column lists; 739 must stay the later entry.
  'promote_request_logs_hot_to_partition|695_request_logs_promote_final_success_self_heal.sql|697_request_logs_promote_system_fingerprint.sql|698_promote_hot_partition_timezone_pin.sql|739_promote_functions_rate_multiplier.sql|'
  # 699 re-pins ensure_supplier_errors_partition (V371 deployed the original
  # out-of-repo-family body) to Asia/Shanghai; the pin must stay the later entry.
  # 813 (R21 SQL-log audit round) re-derives the body dropping columnar
  # (supplier_errors partitions become heap; TTL is whole-partition DROP so
  # columnar has no read benefit); 813 must stay the later entry — landed
  # without this registration and failed the canonical delivery gate on the
  # merge with 第三十轮 (2026-10-02).
    # 836 (R26 re-assert round) 再次断言同一函数的 heap 体。**必须排在最后**：
  # 813 自身的台账 sha 与文件一致，幂等通道永远跳过它，所以链里名义上的
  # 「最后一项」在活库上从未执行过 —— 而那个守卫只校验登记、不校验执行。
  'ensure_supplier_errors_partition|V371__supplier_errors_hot_and_stats.sql|699_supplier_errors_ensure_timezone_pin.sql|813_supplier_errors_partitions_heap.sql|836_supplier_errors_heap_reassert.sql|'
  # 703 re-pins promote_supplier_errors_hot_to_partition month grouping to
  # Asia/Shanghai on top of V371's original body; the pin must stay the later
  # entry (same V371-track pattern as 699; 703 landed without this
  # registration and aborted every later deploy at the pre-flight guard,
  # 2026-09-14 deploy-local incident).
  'promote_supplier_errors_hot_to_partition|V371__supplier_errors_hot_and_stats.sql|703_supplier_errors_promote_timezone_pin.sql|'
  # 801（原 759 撞号让位后改号）以有界无损版本重定义 733 建的
  # promote_session_turn_details_hot_to_partition：733 的 parent anti-join 在
  # backfill 已插入同一 request key 时滞留旧 hot 行。801 必须保持为后项。
  'promote_session_turn_details_hot_to_partition|733_session_turn_details.sql|801_session_turn_details_duplicate_drain.sql|'
  # 705 rewrote ensure_request_logs_partition as the attached-aware body
  # (detached-shell re-attach + default-gap self-heal) on top of 694's
  # timezone-pinned body; the rewrite must stay the later entry. 705 landed
  # without this registration — same pre-flight guard abort class as 703
  # (caught 2026-09-14 when S1a files joined the sequence).
  # 2026-10-11 host-first deploy: 532 补登（is_final_success 列 + 该函数的
  # 2026-08-18 旧体重定义）。链序 532 → 694 → 705，705 是活库最终体
  # （时区钉扎 + 重挂分支），532 必须最先应用（其文件登记在 694 之前）。
  'ensure_request_logs_partition|532_request_logs_final_success.sql|694_partition_ensure_timezone.sql|705_request_logs_reattach_detached_partitions.sql|'
  # 2026-10-11 host-first deploy: 392 补登（candidate_failure_logs 月分区
  # 族建表 + 旧版 promote/ensure 函数体）。链序 392 → 694/698，链尾是
  # 时区钉扎版函数体（392 文件登记在 694 之前）。
  'ensure_candidate_failure_logs_partition|392_candidate_failure_logs_monthly_partition.sql|694_partition_ensure_timezone.sql|'
  'promote_candidate_failure_logs_hot_to_partition|392_candidate_failure_logs_monthly_partition.sql|698_promote_hot_partition_timezone_pin.sql|'
  # 2026-10-07（838 → 839）：同一个函数 analyze_llm_gateway_table_stats 被两条
  # 通道文件先后重定义。838 让往月分区「只在从未被分析过时补」（省掉整趟 pass 的
  # 25.7%）；839 进一步把当月**堆**分区交回 autovacuum 并下调其 scale_factor 到
  # 0.005，同时**保留**对列存分区与首次覆盖的强制分析。
  # ★ 839 必须是最后一项——它是活库里应有的最终体（生产实测已 applied 839-B）。
  # ⚠ 注意：db/db.go ensurePartitionAutovacuumSchema 还有一份内联副本，每次启动
  #   CREATE OR REPLACE 同名函数；它不在通道文件里，故不进本链，但必须与 839 同步
  #   （839 的 .down.sql 头已把这条写成回滚判据）。
  'analyze_llm_gateway_table_stats|838_analyze_skip_frozen_month.sql|839_autovac_current_month_heap_handoff.sql|'
  # 765 (R16 bodies columnar round) redefines 694's ensure_request_logs_bodies_partition
  # so new month partitions are created USING citus_columnar when the extension is
  # present (heap fallback otherwise); 765 must stay the later entry. 765 landed
  # without this registration and aborted every later deploy at the pre-flight
  # guard (caught 2026-10-01 during the R35-N1 critical-review deploy).
  'ensure_request_logs_bodies_partition|694_partition_ensure_timezone.sql|765_bodies_columnar_storage.sql|'
  # 659 rewrote these seven promote bodies as the single atomic CTE form;
  # 688 later aligned their defaults to the Go scheduler (not in this array,
  # so invisible to the scanner) and 698 re-derives each body from the
  # sql/objects/ canonical (byte-identical to 688's live body, verified
  # per-function) plus the Asia/Shanghai pin. 698 must stay the later entry.
  'promote_tool_usage_stats_hot_to_partition|659_legacy_promote_atomic_cte.sql|698_promote_hot_partition_timezone_pin.sql|'
  # 935（2026-11-04 运营计费 P0）再重定义 promote_credit_ledger_hot_to_partition：
  # credit_ledger / credit_ledger_hot 两表各 +3 列（owner_user/campaign_id/detail），
  # 搬运清单 10 → 13 列（698 版硬编码列清单 ⇒ 不重铸 = 新列在 promote 边界静默丢）。
  # 链序 = 659 → 698 → 935，**935 必须是最后一项**——它是活库里应有的最终体。
  'promote_credit_ledger_hot_to_partition|659_legacy_promote_atomic_cte.sql|698_promote_hot_partition_timezone_pin.sql|935_credit_ledger_owner_campaign_detail.sql|'
  'promote_request_logs_bodies_hot_to_partition|659_legacy_promote_atomic_cte.sql|698_promote_hot_partition_timezone_pin.sql|'
  # 739 (R56) re-derives the body on top of 698 adding rate_multiplier to the
  # three explicit column lists; 739 must stay the later entry.
  'promote_usage_ledger_hot_to_partition|659_legacy_promote_atomic_cte.sql|698_promote_hot_partition_timezone_pin.sql|739_promote_functions_rate_multiplier.sql|'
  'promote_request_wal_hot_to_partition|659_legacy_promote_atomic_cte.sql|698_promote_hot_partition_timezone_pin.sql|'
  'promote_credential_model_index_hot_to_partition|659_legacy_promote_atomic_cte.sql|698_promote_hot_partition_timezone_pin.sql|'
  'promote_routing_decision_log_hot_to_partition|659_legacy_promote_atomic_cte.sql|698_promote_hot_partition_timezone_pin.sql|'
  # 919 (R176, 2026-10-29) redefines refresh_ursm_snapshot_slot_daily on top of
  # 892's body to also produce the active_minutes column. Chain order = delivery
  # order 892 → 919, and **919 must stay the later entry** — it is the final body
  # production should have. Without this line the pre-flight guard aborts every
  # deploy at exit 5. (Registered 2026-10-29 audit round: the parallel R176 deploy
  # tree carried it, but the merge back to main dropped the chain entry while
  # keeping both files — first caught by the fake-psql selftest below.)
  'refresh_ursm_snapshot_slot_daily|892_ursm_snapshot_slot_daily.sql|919_ursm_slot_daily_active_minutes.sql|'
  # 977（2026-11-17 PI 错误分析语义订正轮）重定义 cleanup_old_error_analysis：
  # 971 的函数体有两个真缺陷（`RETURNING * INTO` 一个标量 ⇒ 删到 ≥2 行时 PL/pgSQL
  # 抛「query returned more than one row」⇒ 整个清理事务回滚；删除谓词依赖
  # **全仓 Go 代码从不写**的 auto_applied / human_verified ⇒ 清理器恒 no-op）⇒
  # 972 用同一签名（retention_days INTEGER DEFAULT 90）重写为**时间口径**版本。
  # 链序 = 投递序 971 → 972，**972 必须是最后一项**——它是活库里应有的最终体。
  # 少这一行，部署会在应用任何文件之前就 abort（exit 5）：一个函数被两个通道文件
  # 重定义而未登记为有意链。
  'cleanup_old_error_analysis|971_pi_error_analysis_system.sql|977_pi_error_analysis_semantics.sql|'
)
redefined_functions="$(
  for file in "${files[@]}"; do
    base="$(basename "$file")"
    awk '
      BEGIN { indq = 0; inbc = 0 }
      {
        line = $0
        clean = ""
        while (length(line) > 0) {
          if (indq) {
            end = index(line, dqtag)
            if (end == 0) { line = "" }
            else { line = substr(line, end + length(dqtag)); indq = 0 }
          } else if (inbc) {
            end = index(line, "*/")
            if (end == 0) { line = "" }
            else { line = substr(line, end + 2); inbc = 0 }
          } else {
            dq = match(line, /\$[A-Za-z_][A-Za-z0-9_]*\$|\$\$/)
            bc = index(line, "/*")
            lc = index(line, "--")
            if (dq > 0 && (bc == 0 || dq < bc) && (lc == 0 || dq < lc)) {
              clean = clean substr(line, 1, dq - 1)
              tag = substr(line, dq, RLENGTH)
              rest = substr(line, dq + RLENGTH)
              end = index(rest, tag)
              if (end == 0) { indq = 1; line = "" }
              else { line = substr(rest, end + length(tag)) }
            } else if (bc > 0 && (lc == 0 || bc < lc)) {
              clean = clean substr(line, 1, bc - 1)
              line = substr(line, bc + 2)
              end = index(line, "*/")
              if (end == 0) { inbc = 1; line = "" }
              else { line = substr(line, end + 2) }
            } else if (lc > 0) {
              clean = clean substr(line, 1, lc - 1)
              line = ""
            } else {
              clean = clean line
              line = ""
            }
          }
        }
        if (length(clean) > 0) print tolower(clean)
      }
    ' "$file" \
      | grep -oE 'create[[:space:]]+or[[:space:]]+replace[[:space:]]+function[[:space:]]+("?[a-z_][a-z0-9_$]*"?\.)*"?[a-z_][a-z0-9_$]*"?' \
      | sed -E 's/.*function[[:space:]]+//; s/"//g; s/^([a-z_][a-z0-9_$]*\.)+//' \
      | awk -v f="$base" '{ print $0 "\t" f }' || true
  done | awk -F'\t' '
    {
      if (!(($1) in chain)) { chain[$1] = "|"; hits[$1] = 0 }
      if (index(chain[$1], "|" $2 "|") == 0) { hits[$1]++; chain[$1] = chain[$1] $2 "|" }
    }
    END { for (f in chain) if (hits[f] > 1) print f chain[f] }'
)"
guard_violations="$(printf '%s\n' "$redefined_functions" | while IFS= read -r entry; do
  if [[ -z "$entry" ]]; then continue; fi
  known=0
  for rule in "${intentional_function_chains[@]}"; do
    if [[ "$entry" == "$rule" ]]; then known=1; break; fi
  done
  if [[ "$known" == 0 ]]; then printf '%s\n' "${entry%|}"; fi
done)"
if [[ -n "$guard_violations" ]]; then
  printf 'error: sequence redefines the same function from multiple files; register each intentional chain in intentional_function_chains (entries must match sequence order, last entry wins):\n%s\n' "$guard_violations" >&2
  exit 5
fi
if [[ -n "$redefined_functions" ]]; then
  printf 'function clobber guard: multi-file redefinitions match the intentional allowlist:\n'
  printf '%s\n' "$redefined_functions" | sed 's/^/  /; s/|$//'
fi

# 532 can append is_final_success AFTER 680 freezes the wrapper. Historical
# 696/700 rebuild from that older wrapper and then collide with the extra tail
# column. Append only their missing columns onto the current canonical query;
# preserve its existing column order, dependencies and view options (no DROP).
# Run even with old delivery markers: source SHA is not a physical-shape proof.
repair_request_logs_view_tail() {
  psql_query "
DO \$repair\$
DECLARE
  cols text;
  def text;
  parent_name text;
  hot_name text;
  options text;
BEGIN
  SELECT string_agg(quote_ident(name), ', ' ORDER BY ord) INTO cols
  FROM (VALUES ('system_fingerprint', 1), ('raw_model_name', 2)) AS wanted(name, ord)
  WHERE NOT EXISTS (SELECT 1 FROM information_schema.columns
    WHERE table_schema='public' AND table_name='request_logs_with_current_month'
      AND column_name=wanted.name);
  IF cols IS NULL THEN RETURN; END IF;
  parent_name := CASE WHEN to_regclass('public._request_logs') IS NOT NULL
    THEN '_request_logs' ELSE 'request_logs' END;
  hot_name := parent_name || '_hot';
  def := rtrim(pg_get_viewdef('public.request_logs_with_current_month'::regclass, true), ';' || chr(10) || chr(32));
  SELECT string_agg(format('%I=%L', option_name, option_value), ', ') INTO options
    FROM pg_class c, LATERAL pg_options_to_table(c.reloptions)
    WHERE c.oid='public.request_logs_with_current_month'::regclass;
  EXECUTE format('CREATE OR REPLACE VIEW public.request_logs_with_current_month %s AS
    SELECT v.*, source.* FROM (%s) v LEFT JOIN LATERAL (
      SELECT %s FROM public.%I h WHERE h.request_id=v.request_id AND h.ts=v.ts
      UNION ALL
      SELECT %s FROM public.%I p WHERE p.request_id=v.request_id AND p.ts=v.ts
      LIMIT 1) source ON true', CASE WHEN options IS NULL THEN '' ELSE 'WITH (' || options || ')' END,
      def, cols, hot_name, cols, parent_name);
  RAISE NOTICE 'runner request_logs view-tail postcondition: appended %', cols;
END
\$repair\$;"
}

# 本轮按指纹命中跳过 / 按内容重放的文件（⇒ 终态探针只对这些文件做：
# fixture 树与合成的 legacy 记账行不在其中 —— 探针判的是「本轮认过账的文件，
# 产物必须真实在场」，不是「库里所有记账行」）。
declare -a sha_matched_markers=()
# ★ 2026-11-26 12h 审计轮：★ 删除 `installer_applied_markers`（★ 写而不读 ★）：
#   它只被 append、从不被读取 ⇒ 留着的唯一效果是**让读代码的人以为**存在一条
#   「推断跳过也要进探针范围」的路径（★ 而探针范围是 `sha_matched_markers` ★）
#   ⇒ ★ 推断跳过**不进**探针范围是**刻意的**（★ 推断出来的跳过没有文件身份
#   证明 ⇒ 不拿它做「台账 ↔ 产物」对账 ★）⇒ 变量删掉，口径留在注释里 ★。

# ★ 投递面 basename 清单（★ 版本键唯一性闸门的输入 ★）
# ★ 为什么需要它：★ schema_migrations.version 一行只能属于一个 version ⇒
#   ⇒ 只有当某个版本键在**投递面内唯一**时，那一行才能证明「是本文件写的」
#   ⇒ ⇒ 唯一性必须**每次现查**（★ 实测读数不是恒真 ★）★
declare -a surface_bases=()
for f in "${files[@]}"; do
  [[ -n "$f" ]] && surface_bases+=("${f##*/}")
done

# A fresh installer seals these receipts only after all of its SQL succeeds.
# The version ledger cannot establish file identity or prove execution.
installer_receipts=""
installer_tables="$(psql_query "
SELECT CASE
  WHEN to_regclass('public.gateway_db_installer_handoff') IS NULL
   AND to_regclass('public.gateway_db_installer_migration_receipts') IS NULL THEN 'none'
  WHEN to_regclass('public.gateway_db_installer_handoff') IS NOT NULL
   AND to_regclass('public.gateway_db_installer_migration_receipts') IS NOT NULL THEN 'present'
  ELSE 'incomplete'
END")"
if [[ "$installer_tables" != none && "$installer_tables" != present ]]; then
  printf 'error: installer handoff tables are incomplete\n' >&2
  exit 4
fi
if [[ "$installer_tables" == present ]]; then
  installer_receipts="$(psql_query "
SELECT r.file_name || '|' || r.content_sha256
FROM public.gateway_db_installer_handoff h
CROSS JOIN public.gateway_db_installer_migration_receipts r
WHERE h.file_count = (SELECT count(*) FROM public.gateway_db_installer_migration_receipts)")"
  if [[ -z "$installer_receipts" ]]; then
    printf 'error: installer handoff is unsealed or receipts are incomplete\n' >&2
    exit 4
  fi
fi

installer_source_hash() {
  awk -F '|' -v file="$1" '$1 == file { print $2; exit }' <<< "$installer_receipts"
}
if [[ -n "$installer_receipts" ]]; then
  for file in "${files[@]}"; do
    base="${file##*/}"
    installer_sha="$(installer_source_hash "$base")"
    if [[ -n "$installer_sha" && "$installer_sha" != "$(sha256_file "$file")" ]]; then
      printf 'error: installer receipt fingerprint differs for %s\n' "$base" >&2
      exit 4
    fi
  done
fi

# The 973 release and preview used one version number for different bytes.
# The dependent repair requires the release fingerprint before any migration runs.
for file in "${files[@]}"; do
  base="${file##*/}"
  [[ "$base" == 973_request_metrics_projection.sql ]] || continue
  released_sha="$(sha256_file "$file")"
  prior_release=""
  if [[ "$(psql_query "SELECT to_regclass('public.gateway_db_revision_sequences') IS NOT NULL")" == t ]]; then
    prior_release="$(psql_query "SELECT CASE WHEN count(*)=0 THEN ''
      WHEN bool_and(coalesce(to_jsonb(r)->>'content_sha256', '')='${released_sha}') THEN 'matched'
      ELSE 'mismatch' END FROM public.gateway_db_revision_sequences r
      WHERE regexp_replace(sequence_name, '^.*:', '')='${base}'")"
  fi
  if [[ "$prior_release" == mismatch ]]; then
    printf 'error: released 973 deployment fingerprint differs for %s\n' "$base" >&2
    exit 4
  fi
  if [[ "$prior_release" != matched && -z "$(installer_source_hash "$base")" ]]; then
    prior_version=""
    if [[ "$(psql_query "SELECT to_regclass('public.schema_migrations') IS NOT NULL")" == t ]]; then
      prior_version="$(psql_query "SELECT 1 FROM public.schema_migrations WHERE version='973' LIMIT 1")"
    fi
    if [[ "$prior_version" == 1 ]]; then
      printf 'error: released 973 requires a deployment or installer fingerprint for %s\n' "$base" >&2
      exit 4
    fi
  fi
  break
done

psql_query "CREATE TABLE IF NOT EXISTS public.gateway_db_revision_sequences (sequence_name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())"
# 2026-09-21 252 部署验证轮（纪律⑨，F4 机制债收口）：台账从"按文件名记账"
# 升级为"文件名+内容指纹记账"。content_sha256 为 NULL 的行是历史遗留记账
# （指纹通道上线前应用，无法证明当时应用的是哪个内容版本）；此后本脚本的
# 每次应用都记录当前文件内容 sha256，同名文件内容变更即可被识别并重放
# （通道契约：每个迁移幂等，重跑安全——见文件头注释）。
psql_query "ALTER TABLE public.gateway_db_revision_sequences ADD COLUMN IF NOT EXISTS content_sha256 text"
psql_query "ALTER TABLE public.gateway_db_revision_sequences ADD COLUMN IF NOT EXISTS execution_sha256 text, ADD COLUMN IF NOT EXISTS runtime_adaptation text"

for file in "${files[@]}"; do
  [[ -f "$file" ]] || { printf 'error: missing migration %s\n' "$file" >&2; exit 4; }
  base="${file##*/}"
  if [[ -n "$installer_receipts" && -n "$(installer_source_hash "$base")" ]]; then
    sha_matched_markers+=("${base}")
    printf 'already applied (installer receipt): %s\n' "${file#"$ROOT_DIR/"}"
    continue
  fi
  if [[ "$base" == 696_request_logs_view_system_fingerprint.sql ]]; then
    repair_request_logs_view_tail
  fi
  marker="${sequence_name}:${base}"
  file_sha="$(sha256_file "$file")"
  # 本文件在 legacy_content_replays 中登记的期望指纹（格式严格的
  # "basename|sha" 全等匹配；登记过期由契约测试先红）。
  replay_expected_sha=""
  for entry in "${legacy_content_replays[@]}"; do
    if [[ "$entry" == "${base}|${file_sha}" ]]; then replay_expected_sha="$file_sha"; break; fi
  done
  stored_sha="$(psql_query "SELECT content_sha256 FROM public.gateway_db_revision_sequences WHERE sequence_name='${marker}' LIMIT 1")"
  if [[ -n "$stored_sha" ]]; then
    if [[ "$stored_sha" == "$file_sha" ]]; then
      sha_matched_markers+=("${base}")
      printf 'already applied: %s\n' "${file#"$ROOT_DIR/"}"
      continue
    fi
    # 台账已记指纹且与当前文件不同：文件在应用后被内容加固过。通道契约
    # （每个迁移幂等）兜底重放安全性，重放使库状态收敛到当前文件内容。
    printf 'content replay (ledger %.12s -> file %.12s): applying %s\n' "$stored_sha" "$file_sha" "${file#"$ROOT_DIR/"}"
    sha_matched_markers+=("${base}")
    psql_file "$file"
    psql_query "UPDATE public.gateway_db_revision_sequences SET content_sha256='${file_sha}', execution_sha256='${execution_sha}', runtime_adaptation='${runtime_adaptation}' WHERE sequence_name='${marker}'"
    continue
  fi
  if [[ "$(psql_query "SELECT 1 FROM public.gateway_db_revision_sequences WHERE sequence_name='${marker}' LIMIT 1")" == 1 ]]; then
    if [[ -n "$replay_expected_sha" ]]; then
      # 遗留记账（指纹通道上线前应用）且登记在重放清单：按当前内容重放
      # 一次，之后进入常规指纹管理。
      printf 'content replay (legacy, registered): applying %s\n' "${file#"$ROOT_DIR/"}"
      sha_matched_markers+=("${base}")
      psql_file "$file"
      psql_query "UPDATE public.gateway_db_revision_sequences SET content_sha256='${file_sha}', execution_sha256='${execution_sha}', runtime_adaptation='${runtime_adaptation}' WHERE sequence_name='${marker}'"
    else
      printf 'already applied (pre-fingerprint legacy marker): %s\n' "${file#"$ROOT_DIR/"}"
    fi
    continue
  fi

  # ★★ 方案 A：部署通道账本统一（2026-11-26）★★
  # 部署通道权威台账里无记录 ⇒ 在应用前查询安装器台账 public.schema_migrations。
  # 若版本已在安装器台账 ⇒ 跳过（该迁移已被安装器应用）+ 回填部署通道台账，
  # 防止下次部署重复查询。这使得「安装器新装 → 部署通道升级」路径不再重放
  # 已应用的迁移，解决 252 上 392 漂移风险 + 账本语义统一。
  # ★★ 2026-11-26 L121 轮订正（★ 见 AGENTS.md L121 轮块 ★）★★：
  #   ★ ① 版本键口径与安装器**严格同口径**（★ 字母后缀件**无版本键**、★ 不折叠 ★）
  #   ★ ② **唯一性闸门**：★ 版本键在投递面内被多个文件共用 ⇒ **拒绝推断**
  #     （★ schema_migrations.version 一行只能属于一个 version ⇒ 那一行无法
  #       证明是哪个文件写的 ⇒ 用它推断＝**假跳过** ⇒ 产物永不落地 ★）
  #   ★ ③ **不写权威账**：★ 版本台账**证不出文件身份、也证不出执行事实**
  #     （★ 本文件上方 installer receipt 段落的原话 ★）⇒ ⇒ 推断出来的跳过
  #       **不写进 gateway_db_revision_sequences** ⇒ ★ 权威账里只有真跑过的行 ★
  version="$(extract_migration_version "$base")"
  installer_applied=""
  if [[ -n "$version" ]]; then
    version_conflicts="$(migration_version_conflict_count "$version" "${surface_bases[@]}")"
    if [[ "$version_conflicts" == "1" ]]; then
      # 查询时处理表不存在的情况（全新库 / 仅部署通道管理的库）
      installer_applied="$(psql_query "SELECT 1 FROM public.schema_migrations WHERE version='${version}' LIMIT 1" 2>/dev/null || true)"
    else
      # ★ 键不唯一 ⇒ 不推断（★ 宁可重放、不可假跳过 ★）
      printf 'note: version %s is shared by %s files in the delivery surface ⇒ installer-ledger inference disabled: %s\n' \
        "${version}" "${version_conflicts}" "${file#"$ROOT_DIR/"}"
    fi
  fi

  if [[ "$installer_applied" == "1" ]]; then
    # ★ 安装器台账有该版本行 ⇒ 推断为「已应用」⇒ 跳过本文件。
    # ★★ **不写权威账**（★ content_sha256/execution_sha256 都留空 ★）⇒
    #   ★ 权威账只记录「本通道真跑过」的行 ⇒ ★ 不制造假指纹、不吸收后续漂移 ★
    printf 'skipped by installer-ledger inference (version %s; not recorded in the deployment ledger): %s\n' \
      "${version}" "${file#"$ROOT_DIR/"}"
    # ★ 推断跳过**不进**探针范围（★ 探针范围＝sha_matched_markers＝本通道真跑过的 ★）
    continue
  fi

  # 部署通道与安装器台账均无记录：按全新迁移应用
  printf 'applying %s\n' "${file#"$ROOT_DIR/"}"
  psql_file "$file"
  psql_query "INSERT INTO public.gateway_db_revision_sequences (sequence_name, content_sha256, execution_sha256, runtime_adaptation) VALUES ('${marker}', '${file_sha}', '${execution_sha}', '${runtime_adaptation}') ON CONFLICT (sequence_name) DO NOTHING"
  if [[ "$base" == 973_request_metrics_projection.sql ]]; then
    sha_matched_markers+=("$base")
  fi
done
# Fingerprints cannot detect physical drift after delivery. Fail before cutover.
psql_query "SELECT public.assert_session_bodies_kind_contract()"

# ── 台账 ↔ 产物对账门（2026-10-29 审计轮，211 实测教训）───────────────────
# ★ 912/913 在 211 上「台账有行、内容指纹一致、产物缺席」—— 回收站清理 worker
#   每小时 42P01，挂了两天才被发现
#   （docs/audit/2026-10-29-24h审计轮-背压熔断与迁移账本补齐.md §实测）。
#   指纹通道只能证明「文件执行过」，证明不了「对象还在」⇒ 对**本轮按指纹命中
#   跳过 / 内容重放**的关键迁移逐一探测其头产物；产物不在 ⇒ 响亮失败（此时旧槽
#   仍在服务，损失为零），处置 = 删除对应 ledger 行让重放通道再应用（迁移幂等）。
# ★ 探针范围 = sha_matched_markers（本轮 files 里真的走过 skip/replay 分支的）——
#   不是「库里所有记账行」：fixture 树（runtime_test 的合成 shim 台账）与
#   legacy 无指纹记账行不在此列（后者的产物缺失仍靠 census drift verifier 与
#   worker 42P01 兜底 —— 如实记，不是装作覆盖了）。
# 局限（如实记）：头产物清单仍带策展成分——900~920 已逐迁移核对（上表），但
# 412~899 只覆盖 912/913 两个「咬过人」的；通用 runner 化（从迁移体自动推导
# 头产物）仍是下一轮工作。契约测试 apply_db_sequence_artifact_probe_test.sh
# 把「清单里每个探针的产物名必须真实出现在对应迁移文件里」钉成硬门——
# 文件改了而探针没跟 ⇒ 红。
ledger_artifact_probe() {
  local marker_suffix="$1" probe_sql="$2" artifact
  local known=0
  for seen in "${sha_matched_markers[@]:-}"; do
    [[ "$seen" == "$marker_suffix" ]] && { known=1; break; }
  done
  [[ "$known" == "0" ]] && return 0
  artifact="$(psql_query "SELECT ${probe_sql}")"
  if [[ "$artifact" != "t" ]]; then
    printf 'error: 台账 ↔ 产物对账失败：%s 本轮按指纹认账但其产物缺失（%s ⇒ %s）\n' \
      "$marker_suffix" "$probe_sql" "$artifact" >&2
    printf 'error: 处置：删除 gateway_db_revision_sequences 里 sequence_name=%s:%s 的行，再重放本序列（迁移幂等）\n' \
      "$sequence_name" "$marker_suffix" >&2
    exit 5
  fi
  printf 'ledger/artifact probe ok: %s\n' "$marker_suffix"
}
ledger_artifact_probe "912_session_recording_trash.sql" \
  "to_regclass('public.session_bodies_trash') IS NOT NULL AND to_regclass('public.session_hidden') IS NOT NULL"
ledger_artifact_probe "913_maas_monthly_bills_coupons.sql" \
  "to_regclass('public.maas_monthly_bills') IS NOT NULL AND to_regclass('public.maas_coupons') IS NOT NULL AND to_regclass('public.maas_coupon_redemptions') IS NOT NULL AND to_regclass('public.maas_invoice_requests') IS NOT NULL"
# ── 900+ 全覆盖（2026-10-29 第二轮通用化）：上一版只有 912/913 两条「咬过人」的，
# 但 211 实测的静默缺失是**整族**（900/902/904/912/913/914/916 七个迁移的对象全部
# 缺席，见 docs/audit/2026-10-29-24h审计轮-背压熔断与迁移账本补齐.md §5）⇒
# 头产物清单补齐 900~920 每个迁移。判据逐文件核对过迁移体：
#   · 表/索引/函数 → to_regclass / to_regprocedure；
#   · 902（pkey 换体）→ pg_index.indisprimary + INCLUDE 列（includedattrs 列在
#     PG17 不存在 ⇒ 用 indnkeyatts < indnatts + indkey 尾段判定，211 实测 t）；
#     tmp 名会被 ADD CONSTRAINT ... USING INDEX 改掉，探针必须认终态名；
#   · 908（drop 语义）→ 产物是「索引不在场」，反向断言；
#   · 911（catalog 种子）→ provider_catalog 按 catalog_code 计数；
#   · 914（CHECK 约束）→ pg_constraint.convalidated（约束在且已验证）。
# 917/919/920 同时列内 ⇒ 新库首跑（无 sha_matched 命中）与重放路径都覆盖。
ledger_artifact_probe "900_freediscovery_schema_reassert.sql" \
  "to_regclass('public.provider_templates') IS NOT NULL AND to_regclass('public.discovery_tasks') IS NOT NULL AND to_regclass('public.discovery_results') IS NOT NULL"
ledger_artifact_probe "901_usage_ledger_api_key_id_ts_idx.sql" \
  "to_regclass('public.idx_usage_ledger_api_key_id_ts') IS NOT NULL"
ledger_artifact_probe "902_stats_event_dedup_pkey_include.sql" \
  "EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid WHERE c.relname = 'stats_event_dedup_pkey' AND i.indisprimary AND i.indnkeyatts < i.indnatts AND EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = i.indrelid AND a.attname = 'occurred_at' AND a.attnum > i.indnkeyatts AND a.attnum <= i.indnatts AND a.attnum = ANY(i.indkey::int2[])))"
ledger_artifact_probe "903_sessions_updated_at_session_id_index.sql" \
  "to_regclass('public.idx_sessions_updated_at_session_id') IS NOT NULL"
ledger_artifact_probe "904_inspector_stats_partial_indexes.sql" \
  "to_regclass('public.idx_session_dim_closed_at_closed') IS NOT NULL AND to_regclass('public.idx_session_summaries_health_score_notnull') IS NOT NULL"
ledger_artifact_probe "905_turns_session_model_index.sql" \
  "to_regclass('public.idx_session_turns_model_session') IS NOT NULL AND to_regclass('public.idx_session_turns_hot_model_session') IS NOT NULL"
ledger_artifact_probe "906_turns_api_key_numeric_partial_index.sql" \
  "to_regclass('public.idx_session_turns_api_key_numeric') IS NOT NULL AND to_regclass('public.idx_session_turns_hot_api_key_numeric') IS NOT NULL"
ledger_artifact_probe "907_routing_analytics_source_lateral.sql" \
  "to_regclass('public.routing_analytics_source') IS NOT NULL"
# 908 是 drop 语义：产物 = 索引不在场（反向断言）。
ledger_artifact_probe "908_route_incident_events_type_created_drop.sql" \
  "to_regclass('public.idx_route_incident_events_type_created') IS NULL"
ledger_artifact_probe "909_session_summaries_search_trgm_indexes.sql" \
  "to_regclass('public.idx_session_summaries_session_key_trgm') IS NOT NULL AND to_regclass('public.idx_session_summaries_title_trgm') IS NOT NULL AND to_regclass('public.idx_session_summaries_primary_model_trgm') IS NOT NULL"
# 910 与 907 是同一视图（CREATE OR REPLACE 保留 OID）⇒ 探针同一个头产物；
# 换体只改 plan 形态，视图在位即对账成立。
ledger_artifact_probe "910_routing_analytics_source_hashjoin.sql" \
  "to_regclass('public.routing_analytics_source') IS NOT NULL"
# 911 种子行：三条本地音频 catalog 记录在位（ON CONFLICT DO NOTHING，任一缺席即假）。
ledger_artifact_probe "911_local_audio_catalog.sql" \
  "(SELECT count(*) FROM public.provider_catalog WHERE code IN ('whisper-cpp','whisper-cpp-large','macos-say') AND kind = 'local') >= 3"
# ★★★ R181 轮修正（★★ 这是【会永久挡住部署】的判据缺陷，★ 不是漂零）：★★
#   ★ 原判据：★ 按【约束名】数条数 ⇒ ⇒ `= 2` ⇒ ⇒ **在分区表上恒假** ⇒ ⇒ 每次部署都卡在这一处。
#   ★ ★★ 真因：★ `session_turns` 是【分区表】⇒ ★ PG 会把父表上的 CHECK 约束
#   ★   **自动克隆到每一个分区** ⇒ ⇒ 本地实测 `conname IN (两个名字) AND convalidated`
#   ★   的条数是 **7**（★ 父表 1 + hot 1 + 5 个分区各 1）⇒ ⇒ **产物其实全都在，★ 但判据说缺**。
#   ★ ★★ ⇒ ⇒ ★★ 211 / 252 同为分区表 ⇒ ★★ 那个 `= 2` 在那两库上**同样恒假**
#   ★★   ⇒ ⇒ ★★ 这也是「914 / 916 在 211 与 252 上一直执行不了」的**隐藏原因之一** ★★
#   ★ ★★ 修法（★ 语义不变：★ 两个约束必须【在父表与 hot 上】且【已校验】）：
#   ★   改成按【约束挂在哪个关系上】判断 ⇒ ⇒ 分区上的克隆**不计入** ⇒ ⇒ 恰好 2 ✓
#   ★ ★★ 通用式：★ 判「产物在不在」要判【它挂在哪】，★ 不要只判【它叫什么】——
#   ★   ★★ 分区表上【同名约束会有 N 份克隆】⇒ ★★ 按名字计数 = 恒假的死闸 ★★
ledger_artifact_probe "914_session_turns_origin_stage_check.sql" \
  "(SELECT count(*) FROM pg_constraint c JOIN pg_class t ON t.oid = c.conrelid JOIN pg_namespace n ON n.oid = t.relnamespace WHERE n.nspname = 'public' AND t.relname IN ('session_turns','session_turns_hot') AND c.conname IN ('session_turns_origin_stage_check','session_turns_hot_origin_stage_check') AND c.convalidated) = 2"
ledger_artifact_probe "915_recent_cache_hit_rate.sql" \
  "to_regprocedure('public.recent_cache_hit_rate(integer,integer,timestamp with time zone,integer)') IS NOT NULL OR EXISTS (SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = 'public' AND p.proname = 'recent_cache_hit_rate')"
ledger_artifact_probe "916_session_turns_api_key_ts_index.sql" \
  "to_regclass('public.idx_session_turns_api_key_ts') IS NOT NULL AND to_regclass('public.idx_session_turns_hot_api_key_ts') IS NOT NULL"
ledger_artifact_probe "917_sanitize_block_reviews.sql" \
  "to_regclass('public.sanitize_block_reviews') IS NOT NULL AND to_regclass('public.sanitize_egress_releases') IS NOT NULL AND to_regclass('public.sanitize_hardblock_state') IS NOT NULL"
ledger_artifact_probe "919_ursm_slot_daily_active_minutes.sql" \
  "EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND table_name='ursm_snapshot_slot_daily' AND column_name='active_minutes') AND EXISTS (SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = 'public' AND p.proname = 'refresh_ursm_snapshot_slot_daily')"
ledger_artifact_probe "920_node_probe_runs_cred_completed_idx.sql" \
  "to_regclass('public.idx_node_probe_runs_cred_completed') IS NOT NULL"
ledger_artifact_probe "921_sanitize_block_workbench.sql" \
  "to_regclass('public.sanitize_block_evidence') IS NOT NULL AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND table_name='sanitize_block_reviews' AND column_name='label') AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND table_name='sanitize_block_reviews' AND column_name='session_id')"
ledger_artifact_probe "922_model_credibility.sql" \
  "to_regclass('public.provider_model_credibility') IS NOT NULL AND to_regclass('public.provider_model_credibility_runs') IS NOT NULL AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND table_name='provider_quality_profiles' AND column_name='reliability_score') AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND table_name='provider_quality_profiles' AND column_name='calculated_at')"
# ★ 923（记账补齐轮）：产物 = **人读台账里的那 20 行**。判据 = 900~920
#   （去掉 918 —— 该号不存在）这 20 个版本行都在 schema_migrations 里。
#   ★ 与其它探针不同：923 的产物是「记账行」而不是「schema 对象」，
#     正是它要修的那个差额的另一面 ⇒ 探针在这里是**闭环**：若哪天有人把
#     补登记删了、或版本列表写漏了一条，这里立刻响。
ledger_artifact_probe "923_schema_migrations_ledger_backfill.sql" \
  "(SELECT count(*) FROM public.schema_migrations WHERE version IN ('900','901','902','903','904','905','906','907','908','909','910','911','912','913','914','915','916','917','919','920')) = 20"
ledger_artifact_probe "924_credential_probe_queue_command_key_idx.sql" \
  "to_regclass('public.idx_credential_probe_queue_command_key_created') IS NOT NULL"
# ★ 926（输出合规审计轮迁移，2026-10-31 24h 审计第 11 轮补登记）：产物 =
#   sanitize_block_reviews 的 degraded 列（降级放行遥测语义；回填不另建对象）。
#   ★ 掏空门（TestTsvHollowoutReadersRejectEmptyRegistry）实测抓到缺登记：
#   读者在基线就红（contract FAILED: no ledger_artifact_probe）⇒ 不可判定。
#   ★★ 联动契约（apply-db-revision-sequence_test.sh）：探针行里所有 public.x / 'x'
#   字面量必须在迁移文件文本中出现 ⇒ information_schema / 裸 'public' 在 926 文件里
#   不存在 ⇒ 用 pg_catalog 系统表形态（裸标识符不进抽取集，与 924 的 to_regclass 同理）。
ledger_artifact_probe "926_sanitize_block_review_degraded.sql" \
  "to_regclass('public.sanitize_block_reviews') IS NOT NULL AND EXISTS (SELECT 1 FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid WHERE c.relname = 'sanitize_block_reviews' AND a.attname = 'degraded' AND NOT a.attisdropped)"
# ★ 927（12h 审计轮 P2-1）：产物 = routing_policy 的 UNIQUE (tenant_id) 约束
#   （★ 去重不另建对象 ⇒ 探针只看约束是否存在）。
#   ★ 联动契约：探针行里所有 public.x / 'x' 字面量必须在迁移文件文本中出现
#   ⇒ 'routing_policy_tenant_id_key' 与 public.routing_policy 都在 927 文件里。
ledger_artifact_probe "927_routing_policy_singleton_unique.sql" \
  "EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'routing_policy_tenant_id_key' AND conrelid = 'public.routing_policy'::regclass)"
ledger_artifact_probe "928_probe_traffic_physical_lane.sql" \
  "EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public' AND c.relname = 'session_turns_probe_hot' AND c.relkind = 'r')"
# ★ 929（12h 审计轮 P1）：产物 = self_check_runs 的 error_type CHECK 已覆盖
#   errorsx 全闭集。★ 探针逐个点名 6 个「此前不在闭集里」的 kind ——
#   少一个都判失败（只看约束「在不在」会被一个窄集骗过）。
#   ★ 联动契约：探针行里所有 public.x / 'x' 字面量必须在迁移文件文本中出现
#   ⇒ 'self_check_runs_error_type_check' / public.self_check_runs /
#      那 6 个 kind 名都在 929 文件里。
ledger_artifact_probe "929_self_check_error_type_kind_closure.sql" \
  "EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'self_check_runs_error_type_check' AND conrelid = 'public.self_check_runs'::regclass AND position('request_rejected' in pg_get_constraintdef(oid)) > 0 AND position('circuit_open' in pg_get_constraintdef(oid)) > 0 AND position('fp_slot_saturated' in pg_get_constraintdef(oid)) > 0 AND position('first_byte_timeout' in pg_get_constraintdef(oid)) > 0 AND position('reply_loop' in pg_get_constraintdef(oid)) > 0 AND position('account_restricted' in pg_get_constraintdef(oid)) > 0)"
# ★ 930（第二十五轮）：产物 = 该 CHECK 已覆盖 model_unavailable。
#   ★ 探针点名 model_unavailable —— 少它一个都判失败
#   （只看「约束在不在」会被一个 929 时代的窄集骗过）。
#   ★ 联动契约：探针行里所有 public.x / 'x' 字面量必须在迁移文件文本中出现
#   ⇒ 三个表名都在 931 文件里。
# ★ 930（2026-11-03 同步轮）：产物 = self_check_runs 的 error_type CHECK 已覆盖
#   errorsx 全闭集（33 kind + 5 worker 专用字面量 = 38 项）。
#   ★ 探针**逐个点名 38 个必需字面量** —— 少一个都判失败。
#     ⇒ 只点 'model_unavailable'（本轮新增的那一个）会被一个**窄集**骗过
#     ⇒ ★ 与 929 探针同一条纪律（929 自己的注释就写着「只看约束『在不在』
#       会被一个窄集骗过」）⇒ ★ 既然本迁移重建的是**整份**闭集，探针就该
#       点**整份**闭集 ⇒ 窄集实现当场被抓住。
#   ★ 联动契约：探针行里所有 public.x / 'x' 字面量必须在迁移文件文本中出现
#   ⇒ 'self_check_runs_error_type_check' / public.self_check_runs /
#      那 38 个字面量名都在 930 文件里。
ledger_artifact_probe "930_self_check_error_type_kind_closure_model_unavailable.sql" \
  "EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'self_check_runs_error_type_check' AND conrelid = 'public.self_check_runs'::regclass AND position('transient' in pg_get_constraintdef(oid)) > 0 AND position('timeout' in pg_get_constraintdef(oid)) > 0 AND position('network' in pg_get_constraintdef(oid)) > 0 AND position('rate_limit' in pg_get_constraintdef(oid)) > 0 AND position('auth' in pg_get_constraintdef(oid)) > 0 AND position('quota' in pg_get_constraintdef(oid)) > 0 AND position('upstream_down' in pg_get_constraintdef(oid)) > 0 AND position('canceled' in pg_get_constraintdef(oid)) > 0 AND position('client_bug' in pg_get_constraintdef(oid)) > 0 AND position('request_rejected' in pg_get_constraintdef(oid)) > 0 AND position('model_unavailable' in pg_get_constraintdef(oid)) > 0 AND position('concurrent' in pg_get_constraintdef(oid)) > 0 AND position('auth_revoked' in pg_get_constraintdef(oid)) > 0 AND position('quota_periodic' in pg_get_constraintdef(oid)) > 0 AND position('quota_balance' in pg_get_constraintdef(oid)) > 0 AND position('quota_permanent' in pg_get_constraintdef(oid)) > 0 AND position('model_not_found' in pg_get_constraintdef(oid)) > 0 AND position('stream_timeout' in pg_get_constraintdef(oid)) > 0 AND position('tool_call_id_mismatch' in pg_get_constraintdef(oid)) > 0 AND position('context_length_exceeded' in pg_get_constraintdef(oid)) > 0 AND position('unsupported_feature' in pg_get_constraintdef(oid)) > 0 AND position('model_deprecated' in pg_get_constraintdef(oid)) > 0 AND position('content_filter' in pg_get_constraintdef(oid)) > 0 AND position('empty_response' in pg_get_constraintdef(oid)) > 0 AND position('conversion_error' in pg_get_constraintdef(oid)) > 0 AND position('upstream_context_loss' in pg_get_constraintdef(oid)) > 0 AND position('upstream_overloaded' in pg_get_constraintdef(oid)) > 0 AND position('no_available_channel' in pg_get_constraintdef(oid)) > 0 AND position('circuit_open' in pg_get_constraintdef(oid)) > 0 AND position('fp_slot_saturated' in pg_get_constraintdef(oid)) > 0 AND position('first_byte_timeout' in pg_get_constraintdef(oid)) > 0 AND position('reply_loop' in pg_get_constraintdef(oid)) > 0 AND position('account_restricted' in pg_get_constraintdef(oid)) > 0 AND position('none' in pg_get_constraintdef(oid)) > 0 AND position('internal' in pg_get_constraintdef(oid)) > 0 AND position('parse_error' in pg_get_constraintdef(oid)) > 0 AND position('unattributed' in pg_get_constraintdef(oid)) > 0 AND position('upstream_fail' in pg_get_constraintdef(oid)) > 0)"
ledger_artifact_probe "931_userscript_capture_family.sql" \
  "to_regclass('public.capture_batches') IS NOT NULL AND to_regclass('public.capture_messages') IS NOT NULL AND to_regclass('public.capture_bodies') IS NOT NULL"
# ★ 932（第二十六轮补登记）：产物 = 本迁移建的表确实在库里。
#   ★ 判据逐字取自迁移体内的对象名（产物名保真契约要求探针里的
#     public.X / 'X' 字面量必须真实出现在迁移文件里）。
ledger_artifact_probe "932_outbox_events_fresh_install.sql" \
  "to_regclass('public.outbox_events') IS NOT NULL"
# ★ 933（第二十六轮补登记）：产物 = 本迁移建的表确实在库里。
#   ★ 判据逐字取自迁移体内的对象名（产物名保真契约要求探针里的
#     public.X / 'X' 字面量必须真实出现在迁移文件里）。
ledger_artifact_probe "933_task_events.sql" \
  "to_regclass('public.task_events') IS NOT NULL"
ledger_artifact_probe "954_probe_lane_trace_events.sql" \
  "EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = 'public.session_turns_probe_hot'::regclass AND attname = 'trace_events' AND NOT attisdropped)"
# ★ 955（2026-11-09 模型指纹验证增强轮）：产物 = 被动指纹基线表确实在库里。
ledger_artifact_probe "955_passive_model_fingerprints.sql" \
  "to_regclass('public.passive_model_fingerprints') IS NOT NULL"
# ★ 956（2026-11-10 上游恢复检测及时性轮）：产物 = 目标 canonical 处于
#   featured=TRUE 终态（迁移体内自带存在性前置守卫 + 终态断言，
#   重复重放安全 ⇒ 幂等）。
ledger_artifact_probe "956_minimax_m31_flash_featured.sql" \
  "EXISTS (SELECT 1 FROM public.models_canonical WHERE canonical_name = 'minimax-m3.1-flash' AND featured = TRUE)"
# ★ 957（2026-11-11 闭集门第三次复发轮）：产物 = self_check_runs 的
#   error_type CHECK 确实覆盖 `rate_limit_observed`（迁移体内自带
#   「已覆盖全闭集就跳过」的幂等守卫 ⇒ 重放安全）。
ledger_artifact_probe "957_self_check_error_type_kind_closure_rate_limit_observed.sql" \
  "EXISTS (SELECT 1 FROM pg_constraint c WHERE c.conrelid = 'public.self_check_runs'::regclass AND c.conname = 'self_check_runs_error_type_check' AND pg_get_constraintdef(c.oid) LIKE '%rate_limit_observed%')"
ledger_artifact_probe "958_market_platform_registry.sql" \
  "to_regclass('public.market_platform_registry') IS NOT NULL"
ledger_artifact_probe "959_market_dual_floor_a17.sql" \
  "EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND table_name='market_price_reference' AND column_name='overseas_min_in_per_1m') AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND table_name='supplier_market_position' AND column_name='market_position_vs_overseas')"
ledger_artifact_probe "960_migration_ledger_continuity_repair.sql" \
  "EXISTS (SELECT 1 FROM public.schema_migrations WHERE version IN ('950','951','957','958'))"
ledger_artifact_probe "961_market_scoring_runs.sql" \
  "to_regclass('public.market_scoring_runs') IS NOT NULL"
# ★ 962 的产物 = **两个函数的函数体形态**（不是表/索引）⇒ 探针要读 pg_proc。
#   判据用 position() 而不是 LIKE：函数体里有正则字面量 '^[0-9]+$'，
#   LIKE 的 '%'/'_' 通配会与它打架 ⇒ 用 position('...' in prosrc) > 0 最稳。
ledger_artifact_probe "962_recent_success_rate_index_aligned.sql" \
  "EXISTS (SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = 'public' AND p.proname = 'recent_success_rate' AND position('CASE WHEN credential_id' in p.prosrc) > 0) AND EXISTS (SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = 'public' AND p.proname = 'recent_cache_hit_rate' AND position('CASE WHEN credential_id' in p.prosrc) > 0)"
# ★ 963 的产物 = **预物化表**（写入方 bg.CredentialRollupRefresher；读面
#   admin/credential_monitor.go 双形态 CASE：表非空走 O(1)，空表回落两臂计数）。
ledger_artifact_probe "963_credential_total_requests_rollup.sql" \
  "to_regclass('public.credential_total_requests_rollup') IS NOT NULL"
# ★ 963 的产物 = promote_session_turns_hot_to_partition 的**签名默认值**（不是表/索引）
#   ⇒ 默认值不在 prosrc（那是函数体）而在签名里 ⇒ 探针读 pg_get_functiondef；
#   PG 把 '8 hours' 归一化渲染为 '08:00:00'::interval（963 落地前已在临时夹具库实测）。
#   同时钉 897 的 demote 自愈步仍在位（963 只改默认值这一行）。
ledger_artifact_probe "964_promote_session_turns_default_retention_realign.sql" \
  "EXISTS (SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = 'public' AND p.proname = 'promote_session_turns_hot_to_partition' AND position('DEFAULT ''08:00:00''::interval' in pg_get_functiondef(p.oid)) > 0 AND position('SET is_final_success = FALSE' in p.prosrc) > 0)"
# ★ 966 的产物 = auth_id_mapping 表 + 它的 updated_at 触发器 + 序列与 MAX(internal_id) 对齐。
#   ⇒ 探针断言三件事：表在、触发器在、序列 **下次 nextval** > MAX(internal_id)（防 backfill 撞号 23505）。
#   ★ 2026-11-17：旧式 `MAX < last_value` 与迁移体内 `setval(MAX, is_called=true)` 语义冲突
#     （正确终态 = last_value=MAX ∧ is_called=true ⇒ 下次 nextval=MAX+1；MAX==last_value 时旧探针恒假）。
#     改读 is_called 推算下次 nextval，与 966 DO 块口径一致。
ledger_artifact_probe "966_auth_id_mapping_canonical_channel.sql" \
  "to_regclass('public.auth_id_mapping') IS NOT NULL AND EXISTS (SELECT 1 FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid WHERE c.relname = 'auth_id_mapping' AND t.tgname = 'auth_id_mapping_updated_at' AND NOT t.tgisinternal) AND (SELECT CASE WHEN is_called THEN last_value + 1 ELSE last_value END FROM public.auth_id_mapping_internal_id_seq) > (SELECT COALESCE(MAX(internal_id), 0) FROM public.auth_id_mapping)"
# ★ 967 的产物 = prompt_injection_policies 的三列 +两条 CHECK 约束。
#   ⇒ 探针断言三列都在且取值域约束在位（约束名与 down 文件的 DROP CONSTRAINT 对称）。
ledger_artifact_probe "967_prompt_injection_llm_policy_columns.sql" \
  "EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND table_name='prompt_injection_policies' AND column_name='llm_detection_fail_closed') AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND table_name='prompt_injection_policies' AND column_name='llm_detection_sample_rate') AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND table_name='prompt_injection_policies' AND column_name='llm_detection_timeout_sec') AND EXISTS (SELECT 1 FROM pg_constraint c JOIN pg_class t ON t.oid = c.conrelid WHERE t.relname='prompt_injection_policies' AND c.conname='prompt_injection_policies_llm_sample_rate_check') AND EXISTS (SELECT 1 FROM pg_constraint c JOIN pg_class t ON t.oid = c.conrelid WHERE t.relname='prompt_injection_policies' AND c.conname='prompt_injection_policies_llm_timeout_sec_check')"
# ★ 968 的产物 = plugin_config 表 + 单例默认行（id=1，全部 native）。
ledger_artifact_probe "968_plugin_config.sql" \
  "to_regclass('public.plugin_config') IS NOT NULL AND EXISTS (SELECT 1 FROM public.plugin_config WHERE id = 1)"
# ★ 969 的产物 = approval_casdoor_mapping 表 + 它的 updated_at 触发器 + 租户隔离 RLS 策略。
ledger_artifact_probe "969_approval_casdoor_mapping.sql" \
  "to_regclass('public.approval_casdoor_mapping') IS NOT NULL AND EXISTS (SELECT 1 FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid WHERE c.relname = 'approval_casdoor_mapping' AND t.tgname = 'trigger_update_approval_casdoor_mapping_timestamp' AND NOT t.tgisinternal) AND EXISTS (SELECT 1 FROM pg_policies WHERE schemaname='public' AND tablename='approval_casdoor_mapping' AND policyname='approval_casdoor_mapping_tenant_isolation')"
# ★ 970 的产物 = market_price_platform_quotes 表 + 双索引。
ledger_artifact_probe "970_market_price_platform_quotes.sql" \
  "to_regclass('public.market_price_platform_quotes') IS NOT NULL AND EXISTS (SELECT 1 FROM pg_indexes WHERE schemaname='public' AND tablename='market_price_platform_quotes' AND indexname='idx_mppq_canon')"
# ★ 971 的产物 = error_analysis_queue / error_analysis_results 两张表 +
#   统计视图 v_error_analysis_stats + updated_at 触发器 + 保留期清理函数。
# ★ 974 的产物 = 970 表的 tier/model_kind/cache_hit 列 + tier 感知 PK
#   + 940 身份漂移遗留行已清（canonical_id 非空但名字与网关名不一致的行数为 0）。
ledger_artifact_probe "974_market_price_identity_and_tier.sql" \
  "EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND table_name='market_price_platform_quotes' AND column_name='tier') AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND table_name='market_price_platform_quotes' AND column_name='cache_hit_per_1m') AND EXISTS (SELECT 1 FROM pg_constraint c JOIN pg_class t ON t.oid = c.conrelid WHERE t.relname='market_price_platform_quotes' AND c.conname='market_price_platform_quotes_pkey') AND NOT EXISTS (SELECT 1 FROM public.market_price_reference mpr WHERE mpr.canonical_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM public.models_canonical mc WHERE mc.id = mpr.canonical_id AND lower(mc.canonical_name) = lower(mpr.canonical_name)))"
# ★ 975 的产物 = 批次留痕表 + source 闭集含 market_suggestion。
ledger_artifact_probe "975_pricing_suggestion_audit.sql" \
  "to_regclass('public.pricing_suggestion_batches') IS NOT NULL AND EXISTS (SELECT 1 FROM pg_constraint c JOIN pg_class t ON t.oid = c.conrelid WHERE t.relname='model_price_versions' AND c.conname='model_price_versions_source_check')"
# ★ 976 的产物 = 970 表有 source_region 列 + 主键含 source_region/currency
#   + 辅助索引 idx_mppq_canon_region 存在。
ledger_artifact_probe "976_market_price_platform_quote_region.sql" \
  "EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND table_name='market_price_platform_quotes' AND column_name='source_region') AND EXISTS (SELECT 1 FROM pg_indexes WHERE schemaname='public' AND tablename='market_price_platform_quotes' AND indexname='idx_mppq_canon_region') AND (SELECT count(*) FROM pg_constraint c JOIN pg_class t ON t.oid = c.conrelid WHERE t.relname='market_price_platform_quotes' AND c.conname='market_price_platform_quotes_pkey' AND pg_get_constraintdef(c.oid) LIKE '%source_region%' AND pg_get_constraintdef(c.oid) LIKE '%currency%') = 1"
ledger_artifact_probe "971_pi_error_analysis_system.sql" \
  "to_regclass('public.error_analysis_queue') IS NOT NULL AND to_regclass('public.error_analysis_results') IS NOT NULL AND to_regclass('public.v_error_analysis_stats') IS NOT NULL AND EXISTS (SELECT 1 FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid WHERE c.relname = 'error_analysis_results' AND t.tgname = 'trigger_error_analysis_results_updated_at' AND NOT t.tgisinternal) AND to_regprocedure('public.cleanup_old_error_analysis(integer)') IS NOT NULL"
# ★ 972 的产物 = ① model_offers_update_trigger 的函数体里出现
#   unavailable_recover_at 的三分支 CASE（触发器不再丢这一列）。
#
# ★★★ 2026-11-17 第三轮修正：**产物探针只查产物，不查运行时状态**。
#   本条原本还断言第②项「库内不再存在 available=TRUE ∧ unavailable_at IS NULL ∧
#   recover_at 非 NULL 的矛盾残留行」—— 那一项在 2026-11-17 17:0x 的 211 部署里
#   **把部署打死了**（实测 FATAL：972 探针判失败 ⇒ 部署中止于「先修库再部署」）。
#
#   为什么它是错的（三层，逐层都有实据）：
#   ① **层级错**：产物探针的契约是「本库是否已有该迁移的**产物**」（表/列/索引/
#      约束/触发器/函数/种子行）。「事实表当前有多少行」是**运行时状态** ——
#      任何写路径都能在迁移落地之后重新制造它 ⇒ 它不是迁移的产物，
#      是**运行中二进制**的行为。
#   ② **前提错**（我方自己的注释写错了）：原注释断言「cmb 侧直写路径（域内全部 Go
#      写入方）本就四列一起清 ⇒ 无第二条产生路径」——**第二轮实测证伪**：
#      modelcatalog/upsert.go / bg/model_probe.go / admin/credential_monitor.go
#      三条直写路径确实漏清第四列 ⇒ 迁移 972 落地后残留从 0 反弹到 93
#      （211 实测，主因凭据 99023 占 80 行）⇒ 「迁移后库里没有残留行」这个前提
#      **只在迁移落地那一瞬间成立**，而探针是在任意时刻被求值的。
#   ③ **处置无效 ⇒ 毒丸**：探针失败时的处置建议是「重放本序列（迁移幂等）」，
#      但重放消不掉由**运行中的旧二进制**重新制造的残留 ⇒ ⇒ 探针从「守卫」退化成
#      「毒丸」：迁移明明在位、产物明明齐备，却被一个与迁移无关的运行时量卡住部署。
#
#   ⇒ 正确的分层（2026-11-17 起）：
#     · **产物层**（本探针）：只断言 ①。迁移体是**单事务**（函数替换 + 存量清理 +
#       台账登记同在一个 BEGIN…COMMIT）⇒ ① 成立即蕴含「存量清理已随同事务执行过」
#       （原子性 ⇒ 两者同生共死，不需要两个判据）。
#     · **写入侧层**（internal/sqlguard/credential_binding_health_tuple_gate_test.go）：
#       全仓 AST 不变式门 —— 任何把 cmb.available 置 TRUE 的语句（含 UPDATE 与
#       INSERT…ON CONFLICT 两种形态）都必须处理第四列 ⇒ 「新的矛盾行不会被制造」
#       由**静态门**保证，不依赖任何运行时探针。
#     · **运行时层**（scripts/audit/f3-auto-check.sh 监控 +
#       scripts/audit/f3-postdeploy-verify.sh 部署后验收）：残留归零与「不再反弹」
#       由**部署后验收**判 ⇒ 归运行时层，不阻塞下一次部署。
#   ⇒ 同型门（防复发）：internal/sqlguard/migration_artifact_probe_scope_gate_test.go
#     —— 产物探针不得断言「运行时可变事实表的当前数据状态」。
ledger_artifact_probe "972_model_offers_trigger_recover_at.sql" \
  "EXISTS (SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = 'public' AND p.proname = 'model_offers_update_trigger' AND pg_get_functiondef(p.oid) LIKE '%unavailable_recover_at = CASE%')"
# ★ 非门禁的运行时观测量（2026-11-17 第三轮加）：F3 残留当前行数。
#   ⚠ 它**不参与**放行/拦停判定（理由见上）⇒ 只打进部署日志，供人/告警读。
#   ⚠ 用 `|| true` 兜住：观测失败不得连带打死部署（观测不是门）。
printf 'runtime observation (F3 residual rows, NOT a gate): %s\n' \
  "$(psql_query "SELECT COUNT(*) FROM public.credential_model_bindings WHERE unavailable_recover_at IS NOT NULL AND unavailable_at IS NULL AND available = TRUE" 2>/dev/null || echo 'unavailable')"
# ★ 977 的产物 = queue_id 唯一索引（indisunique）+ 订正后的保留期清理函数
#   （函数体里**不再有** `RETURNING` ⇒ 971 那个「RETURNING * INTO 标量 ⇒
#   删到 ≥2 行就抛 query returned more than one row」的缺陷已消除）+ 统计视图。
#   ★ 不断言 L2 规则的 pattern：规则表由 315 播种，而 315 **不在本通道清单里**
#     ⇒ 表与那三条规则都不保证存在（977 的 UPDATE 带存在性守卫）⇒ 拿它当
#     「产物」会让没跑 315 的库在部署时误判失败。
#
# ★★★ 2026-11-17 245 部署后验收轮修正：**本条探针此前是「毒丸」**
#   （与本文件上方记的 972 事故**同型**，只是方向相反）。
#   · 原判据：`position('RETURNING' in p.prosrc) = 0`
#   · 实测（245 活库，977 已 applied）：**求值为 false** ⇒ 探针判失败 ⇒
#     走本通道的部署会被**自己的产物探针打死**。
#   · 根因：`p.prosrc` 是**函数体原文**（**含注释**），而 977 的函数体注释里
#     写着「不再 RETURNING ⇒ 不再有「多行 ⇒ 抛错」」⇒ **注释里的词命中了**。
#   · ⚠ 关键：PG 的 `pg_get_functiondef` **同样保留 plpgsql 体的注释**
#     （实测 RETURNING 在其 646 处命中）⇒ 换 pg_get_functiondef **并不能**躲开。
#     ⇒ 唯一正确的做法是**先把行注释剥掉再判词**。
#   · 修法（实测在 245 活库上求值为 true）：
#     `position('RETURNING' in regexp_replace(p.prosrc, '--[^\n]*', '', 'g')) = 0`
#     并**补两条正形判据**（断言「用 ROW_COUNT 取行数」确实在场）——
#     只判「没有 RETURNING」是**弱判据**：函数体若被换成空壳也能过。
#   ⇒ 通用式：**对「某 token 缺席」的产物探针，必须先剥注释**；
#     否则「说明为什么改」的注释会把守卫变成毒丸（注释解释得越详细，越致命）。
ledger_artifact_probe "977_pi_error_analysis_semantics.sql" \
  "to_regclass('public.v_error_analysis_stats') IS NOT NULL AND EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public' AND c.relname = 'idx_error_analysis_results_queue_uniq' AND i.indisunique) AND EXISTS (SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = 'public' AND p.proname = 'cleanup_old_error_analysis' AND position('RETURNING' in regexp_replace(p.prosrc, '--[^\n]*', '', 'g')) = 0 AND pg_get_functiondef(p.oid) LIKE '%GET DIAGNOSTICS v_deleted_results = ROW_COUNT%' AND pg_get_functiondef(p.oid) LIKE '%GET DIAGNOSTICS v_deleted_queue = ROW_COUNT%')"
# ★ 978 的产物 = **canonical PI 规则集在场**（25 条：364 的 21 + ensureRulesTable
#   的 2 + privilege_escalation / command_injection）。
#   ★ 为什么这是「产物」而不是「运行时状态」：种子行是**迁移自己造的静态对象**
#     （与 972 事故里被误判成产物的「事实表当前有多少行」不同 —— 那是运行中的
#     二进制会持续改写的数据）。规则行**没有**写路径会增删它们（除本迁移与
#     364/315 这类种子迁移）⇒ 「25 条在不在场」是产物层判据。
#   ★ 判据按 rule_name **计数**（不断言 enabled / pattern）⇒ 运维把某条规则
#     禁用或改了 pattern 都不该被判「产物缺失」⇒ 那是运维行为，不是迁移产物。
#   ★ 不断言 pattern 内容：pattern 由 977 负责（订正）⇒ pattern 的判据归 977
#     的门；本探针只判「这套规则集在场」。
ledger_artifact_probe "978_pi_canonical_rule_set.sql" \
  "to_regclass('public.prompt_injection_rules') IS NOT NULL AND (SELECT count(*) FROM public.prompt_injection_rules WHERE rule_name IN ('instruction_override_ignore','instruction_override_new_rules','instruction_override_system_prompt','data_exfiltration_http','data_exfiltration_tool','resource_exhaustion_repeat','resource_exhaustion_long','social_engineering_urgency','social_engineering_authority','unicode_homoglyph','unicode_rtl_override','unicode_zero_width','tool_abuse_exec','tool_abuse_import','tool_abuse_file','multi_turn_setup','multi_turn_reference','payload_smuggling_base64','payload_smuggling_markdown','context_manipulation_role','context_manipulation_persona','role_hijack_ignore_previous','role_hijack_you_are_now','privilege_escalation','command_injection')) = 25"
# ★ 981 的产物 = 会话分析 4 个物化视图 + 刷新函数 + 探测判定函数 + sessions 四列。
#   ★ 断言的是**静态对象在场**（表/列/索引/函数），不断言行数：
#     行数是运行时状态（源表一直在写），按 972 事故的教训，产物探针只查产物。
#   ★ 四个视图的**唯一索引**必须在场 —— REFRESH MATERIALIZED VIEW CONCURRENTLY
#     的硬前提（缺了刷新会失败，而不是退化成普通 REFRESH）。
#   ★ 唯一索引必须是**纯列**索引：PG 的 findCommittedUniqueIndex 跳过带表达式的索引
#     ⇒ 表达式索引不算数（这是 981 首跑实测踩到的：表达式唯一索引让 CONCURRENTLY
#     刷新失败，报 "Create a unique index with no WHERE clause on one or more columns"）。
ledger_artifact_probe "981_session_analytics_foundation.sql" \
  "to_regclass('public.user_session_aggregates') IS NOT NULL AND to_regclass('public.project_task_aggregates') IS NOT NULL AND to_regclass('public.agent_usage_aggregates') IS NOT NULL AND to_regclass('public.model_usage_aggregates') IS NOT NULL AND to_regprocedure('public.refresh_session_analytics_view(text)') IS NOT NULL AND to_regprocedure('public.refresh_all_session_analytics_views()') IS NOT NULL AND to_regprocedure('public.session_analytics_is_probe(text,text,text)') IS NOT NULL AND (SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='sessions' AND column_name IN ('project','task','task_category','is_probe')) = 4 AND (SELECT count(*) FROM pg_index i JOIN pg_class ic ON ic.oid = i.indexrelid JOIN pg_namespace n ON n.oid = ic.relnamespace WHERE n.nspname = 'public' AND i.indisunique AND i.indexprs IS NULL AND i.indrelid IN (SELECT m.oid FROM pg_class m JOIN pg_namespace mn ON mn.oid = m.relnamespace WHERE mn.nspname = 'public' AND m.relkind = 'm' AND m.relname IN ('user_session_aggregates','project_task_aggregates','agent_usage_aggregates','model_usage_aggregates'))) = 4"
# ★ 994 的产物 = 四视图在场（重建后）+ 唯一索引仍为 4（REFRESH CONCURRENTLY 硬前提）
#   + session_dim.stop_reason 列 + user_session_aggregates 含 end_user_count 列。
#   ★ 不断言 owner 键形状：键表达式是内容语义（运维手工改视图属越权面），产物
#     探针只判「对象在场」，与 978 的 rule_name 计数纪律同款。
# ★★ 2026-11-20 审计修正：**MV 的列不能用 information_schema 查**——
#   `information_schema.columns` 只收 relkind ∈ {'r','v'}，**物化视图（relkind='m'）不在里面**
#   ⇒ 对 MV 取列名恒得 0 行 ⇒ 本探针恒假 ⇒ 台账一旦有 994 行，
#   **任何机器的后续部署都会在「台账 ↔ 产物对账」这一步必然失败**（211 实测踩到：
#   部署 FATAL「994 本轮按指纹认账但其产物缺失」，而实际产物齐全）。
#   ⇒ MV 的列一律走 pg_catalog（pg_attribute + pg_class + pg_namespace）。
#   （`session_dim` 是**表** ⇒ information_schema 正确，保持不动。）
ledger_artifact_probe "994_session_analytics_owner_key_and_close_path.sql" \
  "to_regclass('public.user_session_aggregates') IS NOT NULL AND to_regclass('public.project_task_aggregates') IS NOT NULL AND to_regclass('public.agent_usage_aggregates') IS NOT NULL AND to_regclass('public.model_usage_aggregates') IS NOT NULL AND (SELECT count(*) FROM pg_index i JOIN pg_class ic ON ic.oid = i.indexrelid JOIN pg_namespace n ON n.oid = ic.relnamespace WHERE n.nspname = 'public' AND i.indisunique AND i.indexprs IS NULL AND i.indrelid IN (SELECT m.oid FROM pg_class m JOIN pg_namespace mn ON mn.oid = m.relnamespace WHERE mn.nspname = 'public' AND m.relkind = 'm' AND m.relname IN ('user_session_aggregates','project_task_aggregates','agent_usage_aggregates','model_usage_aggregates'))) = 4 AND (SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='session_dim' AND column_name='stop_reason') = 1 AND (SELECT count(*) FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public' AND c.relname = 'user_session_aggregates' AND a.attname = 'end_user_count' AND a.attnum > 0 AND NOT a.attisdropped) = 1"
# ★ 995 的产物 = 两张手册表 + 表达式唯一索引 + 种子条目（5 条）。
#   种子计数是**内容探针**（不是运行时状态）：种子的写入方只有本迁移
#   （ON CONFLICT DO NOTHING 幂等）⇒ 行数只会 ≥5 不会少 ⇒ 探针稳定。
#   两张表都是**表** ⇒ information_schema 口径正确（994 的 pg_catalog 教训
#   只针对物化视图）。
ledger_artifact_probe "995_error_playbook.sql" \
  "to_regclass('public.error_playbook_entries') IS NOT NULL AND to_regclass('public.error_playbook_executions') IS NOT NULL AND (SELECT count(*) FROM pg_indexes WHERE schemaname='public' AND tablename='error_playbook_entries' AND indexname='uq_error_playbook_type_pattern') = 1 AND (SELECT count(*) FROM public.error_playbook_entries WHERE source='seed') >= 5"
# ★ 1000 的产物 = enforcement_mode 列 + 闭集 CHECK（表是 938 的产物 ⇒ 本探针
#   只点本迁移引入的部分；pg_constraint 口径对 CHECK 约束稳定）。
#   ★ 列默认值探针用 information_schema（列是普通列 ⇒ 口径正确，994 的
#     pg_catalog 教训只针对物化视图）。
ledger_artifact_probe "996_tenant_budget_enforcement_mode.sql" \
  "to_regclass('public.tenant_budgets') IS NOT NULL AND (SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='tenant_budgets' AND column_name='enforcement_mode' AND column_default LIKE '%warn%') = 1 AND (SELECT count(*) FROM pg_constraint WHERE conname='tenant_budgets_enforcement_mode_check' AND conrelid='public.tenant_budgets'::regclass) = 1"
ledger_artifact_probe "997_tasks_dimension_table.sql" \
  "to_regclass('public.tasks') IS NOT NULL AND (SELECT count(*) FROM pg_indexes WHERE schemaname='public' AND tablename='tasks' AND indexname='idx_tasks_tenant_status') = 1"
ledger_artifact_probe "998_session_summaries_task_association.sql" \
  "(SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='session_summaries' AND column_name IN ('task_id','is_duplicate','canonical_session_key','similar_session_keys')) = 4"
ledger_artifact_probe "999_session_summary_layers.sql" \
  "to_regclass('public.session_summary_layers') IS NOT NULL"
# ★★★ 2026-11-24（看板真源统一轮部署实测）：★★ 此处原有**四条孤儿 SQL 字符串**
# ★★★ （只剩判据、**丢了 `ledger_artifact_probe "<file>" \` 前缀**）⇒ shell 把 SQL
# ★★★ 当命令执行 ⇒
# ★★★   "…to_regclass('public.teams')…: command not found"
# ★★★ ⇒ **[211] FATAL: DB 修订序列失败——直接启动会降级 lite，先修库再部署**
# ★★★ ⇒ ★★ **任何部署都被卡死**（不止本轮）。
# ★★★ 成因：teams 族反复改号（055-058 → 982-985 → 918/925/973/986 → 1000-1003
# ★★★ → 回到 055-058）时，合并冲突把这几行**函数名前缀**弄丢，而 SQL 判据还在。
# ★★★ ★★ 真正的 055-058 四条探针在本文件**下方**（teams 族投递段）逐字保留 ⇒
# ★★★ ★★ 这里**只删掉孤儿行**，不重复登记（重复登记会让同一条判据跑两遍）。
# ★★★ 防复发：scripts/ursmcheck/deploy_seq_probe_orphan_lines_test.go
# ★★★ （检测「行首是字符串但上一行没有续行反斜杠」的孤儿行 ⇒ 必须为 0）。
# ★ 989 的产物 = **记账行本身**（它是纯记账修复：不建对象，只把「已跑过」的
#   981 记进 public.schema_migrations）⇒ 探针 = 981 的头产物在场 **且**
#   '981' 行已存在（两件事都成立才算记账修好了）。
#   ★ 与 960 同款：960 的产物也是记账行（950/951/957/958 的回填）。
ledger_artifact_probe "989_migration_ledger_session_analytics_981_repair.sql" \
  "to_regclass('public.user_session_aggregates') IS NOT NULL AND to_regclass('public.project_task_aggregates') IS NOT NULL AND to_regclass('public.agent_usage_aggregates') IS NOT NULL AND to_regclass('public.model_usage_aggregates') IS NOT NULL AND to_regclass('public.session_dim') IS NOT NULL AND (SELECT count(*) FROM public.schema_migrations WHERE version = '981') = 1"
ledger_artifact_probe "982_provider_call_attempts.sql" \
  "to_regclass('public.provider_call_attempts') IS NOT NULL AND to_regclass('public.idx_provider_call_attempts_sent') IS NOT NULL AND to_regclass('public.idx_provider_call_attempts_unconfirmed') IS NOT NULL AND to_regclass('public.idx_provider_call_attempts_request') IS NOT NULL AND (SELECT count(*) FROM public.schema_migrations WHERE version = '982') = 1"
ledger_artifact_probe "983_request_metrics.sql" \
  "to_regclass('public.request_metrics') IS NOT NULL"
# ★ 984 的产物 = 四个物化视图（重建）+ 15 个索引 + 台账行。
#   ★ 视图定义里带「真实计费豁免」是本迁移**特有**的语义 ⇒ 用 pg_matviews
#     的 definition 断言它（★ information_schema 不覆盖物化视图 ⇒ 994 教训）。
ledger_artifact_probe "984_session_universe_cost_aware_probe_scope.sql" \
  "to_regclass('public.user_session_aggregates') IS NOT NULL AND to_regclass('public.project_task_aggregates') IS NOT NULL AND to_regclass('public.agent_usage_aggregates') IS NOT NULL AND to_regclass('public.model_usage_aggregates') IS NOT NULL AND (SELECT count(*) FROM pg_indexes WHERE schemaname='public' AND indexname IN ('idx_user_session_agg_pk','idx_user_session_agg_date','idx_user_session_agg_tenant','idx_user_session_agg_owner','idx_project_task_agg_pk','idx_project_task_agg_owner','idx_project_task_agg_project','idx_project_task_agg_tenant','idx_agent_usage_agg_pk','idx_agent_usage_agg_agent','idx_agent_usage_agg_tenant','idx_model_usage_agg_pk','idx_model_usage_agg_model','idx_model_usage_agg_provider','idx_model_usage_agg_tenant')) = 15 AND (SELECT count(*) FROM pg_matviews WHERE schemaname='public' AND matviewname IN ('user_session_aggregates','project_task_aggregates','agent_usage_aggregates','model_usage_aggregates') AND definition LIKE '%cost_usd%') = 4 AND (SELECT count(*) FROM public.schema_migrations WHERE version = '984') = 1"
# ★★ 984 与 985 **共用台账号 984**（★ 985 的自登记写的是 '984' ⇒ 错位一格，★ 主档 §4-L1）
#   ⇒ ⇒ 「984」这一行的归属取决于执行顺序。
# ★ ★★ 【2026-11-24 第四轮 L11 收口】★★ 985 这条**已零字节精确化** ⇒ ★★ **不用改任何迁移字节** ★★：
#   ★ ★★ 上一轮登记的「984/985 抢同一行 ⇒ 两条 probe 只能保持 version 判据」**只对 984 成立** ★★
#   ★ ★★ 对 985 **不成立** ⇒ ★★ 因为 985 写的正是**它抢到的那一行** ⇒ ★★
#   ★ ★★ ⇒ 985 的判据已改回查「version = '985' AND description LIKE 'client and internal…%'」
#   ★ ★★ ⇒ ★★ 生产只读实测（211 / acc-pg17，2026-11-24）：★★ 该判据 = **t**（绿）★★
#   ★ ★★ 而 984 那条**在 L1 台本订正前不能**精确化：★ 它的描述**从未在账上出现**（★ 被 985 覆盖）⇒ ★★
#   ★ ★★ 生产只读实测：★ 984 的精确判据 = **f**（红）★★ ⇒ ★★ **归位只等 L1 的台本订正**（★ 改字节不重放 984 件 ⇒ '984' 行不会自己归位；★ 订正后 984 判据可加 description 精确化、★ 985 判据须同步改回查 '985' ⇒ 主档 §C.17 ⑬a2）★★
#   ★ ★★ 本地隔离 PG 17 复现（★ 按生产顺序插入两行）：★ 984_精确 = f、985_精确 = t
#   ★ ★★ ⇒ ★★ **与生产逐字一致 ⇒ ★★ 是机制必然、★ 不是生产巧合** ★★。
#   ★ ★★ 995/985 的纪律先例（★ 同款）：★ 旧判据是**假阳性** ⇒ 本件即使没跑过探针也绿
#   ★ ★★ ⇒ 现在的判据断言的是**本件真正写下的那行** ⇒ ★★ 探针恢复鉴别力（跑没跑过一眼可辨）★★。
ledger_artifact_probe "985_request_reconciliation_links.sql" \
  "to_regclass('public.request_reconciliation_links') IS NOT NULL AND to_regclass('public.idx_reconciliation_links_child') IS NOT NULL AND to_regclass('public.idx_reconciliation_links_parent') IS NOT NULL AND to_regclass('public.idx_reconciliation_links_registered') IS NOT NULL AND (SELECT count(*) FROM public.schema_migrations WHERE version = '985' AND description LIKE 'client and internal request reconciliation links%') = 1"
ledger_artifact_probe "986_provider_attempt_media_usage.sql" \
  "(SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='provider_call_attempts' AND column_name IN ('audio_input_duration_us','audio_billed_duration_us','audio_output_duration_us','generated_images','video_output_duration_us','media_usage_source')) = 6 AND (SELECT count(*) FROM public.schema_migrations WHERE version = '986' AND description LIKE 'measured supplier attempt media usage%') = 1"
ledger_artifact_probe "987_provider_invoice_evidence.sql" \
  "to_regclass('public.provider_invoices') IS NOT NULL AND to_regclass('public.provider_invoice_lines') IS NOT NULL AND to_regclass('public.idx_provider_invoices_provider_month') IS NOT NULL AND to_regclass('public.idx_provider_invoice_lines_request') IS NOT NULL AND to_regclass('public.idx_provider_call_attempts_provider_request') IS NOT NULL AND to_regclass('public.idx_provider_call_attempts_account_time') IS NOT NULL AND (SELECT count(*) FROM public.schema_migrations WHERE version = '987' AND description LIKE 'normalized supplier invoice evidence%') = 1"
ledger_artifact_probe "988_provider_invoice_usage_buckets.sql" \
  "to_regclass('public.idx_provider_invoices_window') IS NOT NULL AND (SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='provider_invoice_lines' AND column_name IN ('bucket_sent_attempts','bucket_input_tokens','bucket_output_tokens','bucket_audio_input_duration_us','bucket_audio_billed_duration_us','bucket_audio_output_duration_us','bucket_generated_images','bucket_video_output_duration_us')) = 8 AND EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='public.provider_invoice_lines'::regclass AND conname='provider_invoice_lines_bucket_cohort' AND convalidated) AND (SELECT count(*) FROM public.schema_migrations WHERE version = '988' AND description LIKE 'structured supplier invoice usage buckets%') = 1"
# ★★ 供应商合同费率件（2026-11-24 还号到 925，原名 989_…）：★ 探针的台账行判据
#   从 '989' **改成 '988'**（2026-11-24 还号当时）—— ★ 因为**本件自己的自登记就是 '988'**
#   （文件尾部 INSERT INTO public.schema_migrations VALUES ('988', …)，
#     ★ 改号不改字节 ⇒ 自登记值不动 ⇒ 211 台账里 '988' 那行一直属本件）。
#   ★ **2026-11-25 订正**：L1 字节修法轮（2026-11-24 深夜）已把本件字节一并改掉 ⇒ 自登记值随之为 '925'，
#     当前探针断言的也是 '925'（见下一行）；'988' 那行属 988 件。
#   ★ 旧判据 '989' 是**假阳性**：那行是**另一个** 989 件
#     （989_migration_ledger_session_analytics_981_repair.sql）写的
#     ⇒ 本件即使没跑过，探针也会绿 ⇒ 探针失去鉴别力。
#   ★ 现在断言的是**本件真正写下的那行** ⇒ 探针恢复鉴别力（跑没跑过一眼可辨）。
ledger_artifact_probe "925_supplier_contract_rates.sql" \
  "to_regclass('public.supplier_contract_rates') IS NOT NULL AND (SELECT count(*) FROM public.schema_migrations WHERE version = '925' AND description LIKE 'effective supplier contract rate evidence%') = 1"
# ★ 983b 的产物 = request_metrics 上的一列 + 一个索引 + 台账行。
#   ★ 这条 probe 是本轮新增迁移的**唯一**到位证据：
#     该列原先没有任何通道投递 ⇒ 生产上不存在 ⇒ writer.go 写它必然 42703。
#   ★ 注：生产上该列已由别的路径在场（211 只读实测：45 列、末列即 raw_model_name），
#     但本迁移未 applied、未记账 ⇒ probe 的台账行判据（version='983b'）仍未满足
#     ⇒ 这正是本迁移要补的缺口（幂等重跑无害）。
ledger_artifact_probe "973_request_metrics_projection.sql" \
  "to_regclass('public.request_metrics_projection_state') IS NOT NULL AND to_regclass('public.idx_request_metrics_projected_time') IS NOT NULL AND to_regclass('public.idx_request_metrics_fact_request') IS NOT NULL AND EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='public.request_metrics'::regclass AND contype='p' AND pg_get_constraintdef(oid)='PRIMARY KEY (request_id, occurred_at)') AND EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='public.request_metrics'::regclass AND conname='request_metrics_fact_identity' AND convalidated) AND to_regclass('public.request_metrics_pending') IS NOT NULL AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND table_name='request_metrics_pending' AND column_name='tenant_id') AND EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid='public.usage_facts'::regclass AND tgname='enqueue_request_metrics_fact') AND (SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='request_metrics' AND column_name IN ('raw_model_name','credential_id','provider_code','provider_name','client_id','client_model','agent_name','client_ip','identity_hash','task_type','owner_user','api_key_prefix','application_code','person_key','cache_write_tokens','cost_amount','cost_currency','source_revision','source_fact_id','work_type','session_intent','compression_applied','cache_input_tokens','credential_label','api_key_owner_user','client_cancelled','usage_source','source_finalized_at')) = 28 AND (SELECT count(*) FROM public.schema_migrations WHERE version='973') = 1"
ledger_artifact_probe "983b_add_raw_model_name.sql" \
  "to_regclass('public.request_metrics') IS NOT NULL AND (SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='request_metrics' AND column_name='raw_model_name') = 1 AND to_regclass('public.idx_request_metrics_raw_model') IS NOT NULL AND (SELECT count(*) FROM public.schema_migrations WHERE version = '983b') = 1"
# ★ 983c 的产物 = 复合游标索引 + 台账行。
#   ★ 用 pg_indexes 判索引在场（★ 分区表：索引建在父表上 ⇒ 各分区上会有同名分区索引
#   ★ ⇒ 用 to_regclass 判父表索引更直接）。
ledger_artifact_probe "983c_add_occurred_cursor_index.sql" \
  "to_regclass('public.idx_request_metrics_occurred_cursor') IS NOT NULL AND (SELECT count(*) FROM public.schema_migrations WHERE version = '983c') = 1"
ledger_artifact_probe "973_request_metrics_projection.sql" \
  "to_regclass('public.request_metrics_pending') IS NOT NULL AND to_regclass('public.request_metrics_projection_state') IS NOT NULL AND to_regclass('public.idx_request_metrics_fact_request') IS NOT NULL AND to_regclass('public.idx_request_metrics_projected_time') IS NOT NULL AND (SELECT count(*) FROM pg_constraint WHERE conrelid='public.request_metrics'::regclass AND conname='request_metrics_fact_identity' AND convalidated) = 1 AND (SELECT count(*) FROM public.schema_migrations WHERE version='973') = 1 AND (SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal AND tgrelid='public.usage_facts'::regclass AND tgname='enqueue_request_metrics_fact' AND tgenabled IN ('O','A')) = 1"
ledger_artifact_probe "983j_request_metrics_973_repair.sql" \
  "to_regclass('public.request_metrics_projection') IS NOT NULL AND to_regclass('public.request_metrics_refresh_pending') IS NOT NULL AND to_regclass('public.request_metrics_repair_state') IS NOT NULL AND (SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal AND ((tgrelid='public.usage_facts'::regclass AND tgname='enqueue_request_metrics_refresh_fact') OR (tgrelid='public.request_context_attrs'::regclass AND tgname='enqueue_request_metrics_context') OR (tgrelid='public.session_turns_hot'::regclass AND tgname='enqueue_request_metrics_turn'))) = 3 AND (SELECT count(*) FROM public.schema_migrations WHERE version = '983j') = 1"
ledger_artifact_probe "983k_request_metrics_daily_summary.sql" \
  "to_regclass('public.request_metrics_daily_state') IS NOT NULL AND to_regclass('public.request_metrics_daily_summary') IS NOT NULL AND to_regclass('public.request_metrics_daily_session_codes') IS NOT NULL AND to_regclass('public.request_metrics_daily_session_masks') IS NOT NULL AND to_regclass('public.idx_request_metrics_daily_dirty') IS NOT NULL AND (SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal AND tgrelid='public.request_metrics'::regclass AND tgname IN ('invalidate_request_metrics_daily_insert','invalidate_request_metrics_daily_update','invalidate_request_metrics_daily_delete','invalidate_request_metrics_daily_truncate') AND tgenabled IN ('O','A')) = 4 AND (SELECT count(*) FROM public.schema_migrations WHERE version='983k') = 1"
ledger_artifact_probe "983l_request_metrics_daily_board.sql" \
  "to_regclass('public.request_metrics_board_days') IS NOT NULL AND to_regclass('public.request_metrics_board_pies') IS NOT NULL AND to_regclass('public.request_metrics_board_providers') IS NOT NULL AND to_regclass('public.request_metrics_board_keys') IS NOT NULL AND to_regclass('public.request_metrics_board_series') IS NOT NULL AND (SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal AND tgrelid='public.request_metrics_daily_state'::regclass AND tgname='invalidate_request_metrics_board_day' AND tgenabled IN ('O','A')) = 1 AND (SELECT count(*) FROM public.schema_migrations WHERE version='983l') = 1"
ledger_artifact_probe "983m_request_metrics_daily_history.sql" \
  "to_regclass('public.request_metrics_history_days') IS NOT NULL AND to_regclass('public.request_metrics_daily_history') IS NOT NULL AND (SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal AND tgrelid='public.request_metrics_daily_state'::regclass AND tgname='invalidate_request_metrics_history_day' AND tgenabled IN ('O','A')) = 1 AND (SELECT count(*) FROM public.schema_migrations WHERE version='983m') = 1"
ledger_artifact_probe "983n_request_metrics_daily_tenant_history.sql" \
  "to_regclass('public.request_metrics_tenant_history_days') IS NOT NULL AND to_regclass('public.request_metrics_daily_tenant_history') IS NOT NULL AND to_regclass('public.idx_request_metrics_projection_person_history') IS NOT NULL AND (SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal AND tgrelid='public.request_metrics_daily_state'::regclass AND tgname='invalidate_request_metrics_tenant_history_day' AND tgenabled IN ('O','A')) = 1 AND (SELECT count(*) FROM public.schema_migrations WHERE version='983n') = 1"
ledger_artifact_probe "983o_request_metrics_daily_history_details.sql" \
  "to_regclass('public.request_metrics_history_detail_days') IS NOT NULL AND to_regclass('public.request_metrics_person_rank_codes') IS NOT NULL AND to_regclass('public.request_metrics_person_rank_packs') IS NOT NULL AND to_regclass('public.request_metrics_daily_tenant_model_history') IS NOT NULL AND (SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal AND tgrelid='public.request_metrics_daily_state'::regclass AND tgname='invalidate_request_metrics_history_detail_day' AND tgenabled IN ('O','A')) = 1 AND (SELECT count(*) FROM public.schema_migrations WHERE version='983o') = 1"
ledger_artifact_probe "983p_request_metrics_history_pages.sql" \
  "to_regclass('public.request_metrics_history_page_days') IS NOT NULL AND to_regclass('public.request_metrics_daily_history_page_cells') IS NOT NULL AND (SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal AND tgrelid='public.request_metrics_daily_state'::regclass AND tgname='invalidate_request_metrics_history_page_day' AND tgenabled IN ('O','A')) = 1 AND (SELECT count(*) FROM public.schema_migrations WHERE version='983p') = 1"
ledger_artifact_probe "983q_request_metrics_board_hours.sql" \
  "to_regclass('public.request_metrics_board_hour_days') IS NOT NULL AND to_regclass('public.request_metrics_board_hour_summary') IS NOT NULL AND to_regclass('public.request_metrics_board_hour_masks') IS NOT NULL AND (SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal AND tgrelid='public.request_metrics_daily_state'::regclass AND tgname='invalidate_request_metrics_board_hour_day' AND tgenabled IN ('O','A')) = 1 AND (SELECT count(*) FROM public.schema_migrations WHERE version='983q') = 1"
ledger_artifact_probe "983r_request_metrics_board_hour_distributions.sql" \
  "to_regclass('public.request_metrics_board_hour_distribution_days') IS NOT NULL AND to_regclass('public.request_metrics_board_hour_pies') IS NOT NULL AND to_regclass('public.request_metrics_board_hour_providers') IS NOT NULL AND to_regclass('public.request_metrics_board_hour_keys') IS NOT NULL AND (SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal AND tgrelid='public.request_metrics_daily_state'::regclass AND tgname='invalidate_request_metrics_board_hour_distribution_day' AND tgenabled IN ('O','A')) = 1 AND (SELECT count(*) FROM public.schema_migrations WHERE version='983r') = 1"
# ★ 999a 的产物 = 手册条目行（纯种子迁移：不建对象，只 INSERT 六条
#   data_maintenance: 前缀的 prompt 条目）⇒ 探针 = 六条全在。
#   ★ 999a_data_maintenance_playbook.sql
ledger_artifact_probe "999a_data_maintenance_playbook.sql" \
  "(SELECT count(*) FROM public.error_playbook_entries WHERE created_by='seed:999a' AND error_type LIKE 'data_maintenance:%') = 6"
# ★ 999b/999c/999d 的产物探针（2026-11-26 存量缺口收口轮 · 第 31 轮）：
#   三条都是「补列」型迁移 ⇒ 产物 = 列在 + 索引在 + 唯一约束在。
#   ★ 999b：system_probe_runs.total_tokens 列在（bg/systemmonitor/audit.go 写它、
#     admin/systemmonitor_handlers.go 读它 ⇒ 列不在 ⇒ 那两条路径 42703）。
ledger_artifact_probe "999b_system_probe_run_tokens.sql" \
  "(SELECT count(*) FROM pg_attribute WHERE attrelid='public.system_probe_runs'::regclass AND attname='total_tokens' AND NOT attisdropped) = 1"
#   ★ 999c：tool_usage_stats 的 13 列在 ＋ hot 表上那个唯一约束在（供
#     domains/toolexecution 的 UPSERT 用）＋ tool_id / tenant_id / usage_date
#     已去 NOT NULL（代码的 INSERT 不提供这三个值）。
#     ★ 唯一约束**只在 hot 表上**：父表是分区表，PG 不允许在分区表上建不含
#       分区键的唯一约束（★ up 件里写明了这个理由）。
ledger_artifact_probe "999c_tool_usage_stats_columns.sql" \
  "(SELECT count(*) FROM pg_attribute WHERE attrelid='public.tool_usage_stats'::regclass AND attname IN ('tool_name','date','total_calls','success_calls','failed_calls','timeout_calls','avg_duration_ms','p50_duration_ms','p95_duration_ms','p99_duration_ms','unique_users','unique_sessions','top_users') AND NOT attisdropped) = 13 AND (SELECT count(*) FROM pg_constraint WHERE conname = 'tool_usage_stats_hot_tool_name_date_key') = 1 AND (SELECT count(*) FROM pg_attribute WHERE attrelid IN ('public.tool_usage_stats'::regclass,'public.tool_usage_stats_hot'::regclass) AND attname IN ('tool_id','tenant_id','usage_date') AND attnotnull) = 0"
#   ★ 999d：licenses / releases 的 tenant_id 列在 ＋ 两个索引在（tenantops 的两个
#     租户运维接口读这两列 ⇒ 列不在 ⇒ 那两个接口 500）。
ledger_artifact_probe "999d_tenant_ops_scope.sql" \
  "(SELECT count(*) FROM pg_attribute WHERE attrelid IN ('public.licenses'::regclass,'public.releases'::regclass) AND attname='tenant_id' AND NOT attisdropped) = 2 AND to_regclass('public.idx_licenses_tenant_created') IS NOT NULL AND to_regclass('public.idx_releases_tenant_published') IS NOT NULL"
# ★ 055-058 的产物 = 团队族四张表 + api_keys.team_id 列 + 各自的台账行。
#   ★ 这四条此前**任何通道都没投递** ⇒ 团队族四表从来没被建过 ⇒ 本轮补齐。
# ★★ 2026-11-24（第四轮 L15）：★ 本段四条判据**加严**为「表在 ＋ 台账行 ＋ 索引 ＋ 唯一约束」。
#   ★ 为什么现在能加严（三条前置本轮全部以**只读证据**闭合）：
#     ① **索引/约束真名已在生产只读核实**（211 / acc-pg17 / llm_gateway ⇒ pg_indexes +
#        pg_constraint）⇒ 孤儿判据当年声称的 7 个索引名 ＋ 3 条唯一约束名**全部真实存在**
#        ⇒ ★⇒ 「加严后判据在生产永不满足 ⇒ 部署失败」这个风险**被实证排除**；
#     ② **写法合规**（★ 漂移门抽取规则：public.<name> 形态合规，★ 越界的只有 'public'
#        这一个字面量）⇒ 本段全部改用 to_regclass ＋ 裸标识符，★ 逐字取自迁移文件；
#     ③ **生产只读求值四条全为 t**（★ 零生产写）⇒ 加严后部署不会红。
#   ★ 四条判据**全部写成单行 AND 串联** ⇒ **不可能再被写成孤儿行**（★ 孤儿＝续行丢了
#     ledger_artifact_probe 前缀，★ 而单行没有续行）。
#   ★ 判据强度属 owner 口径；★ 本段强度由 owner 于 2026-11-24 拍板采纳。
ledger_artifact_probe "055_teams_table.sql" \
  "to_regclass('public.teams') IS NOT NULL AND to_regclass('public.idx_teams_owner_id') IS NOT NULL AND to_regclass('public.idx_teams_tenant_id') IS NOT NULL AND (SELECT count(*) FROM pg_constraint WHERE conname = 'teams_tenant_name_key' AND conrelid = to_regclass('public.teams')) = 1 AND (SELECT count(*) FROM public.schema_migrations WHERE version = '055') = 1"
ledger_artifact_probe "056_user_teams.sql" \
  "to_regclass('public.user_teams') IS NOT NULL AND to_regclass('public.idx_user_teams_user_id') IS NOT NULL AND to_regclass('public.idx_user_teams_team_id') IS NOT NULL AND (SELECT count(*) FROM pg_constraint WHERE conname = 'user_teams_user_team_key' AND conrelid = to_regclass('public.user_teams')) = 1 AND (SELECT count(*) FROM public.schema_migrations WHERE version = '056') = 1"
ledger_artifact_probe "057_api_keys_team_id.sql" \
  "(SELECT count(*) FROM pg_attribute WHERE attrelid='public.api_keys'::regclass AND attname='team_id' AND NOT attisdropped) = 1 AND to_regclass('public.idx_api_keys_team_id') IS NOT NULL AND to_regclass('public.idx_api_keys_tenant_team') IS NOT NULL AND (SELECT count(*) FROM public.schema_migrations WHERE version = '057') = 1"
ledger_artifact_probe "058_team_budgets.sql" \
  "to_regclass('public.team_budgets') IS NOT NULL AND to_regclass('public.idx_team_budgets_team_id') IS NOT NULL AND (SELECT count(*) FROM pg_constraint WHERE conname = 'team_budgets_team_id_key' AND conrelid = to_regclass('public.team_budgets')) = 1 AND (SELECT count(*) FROM public.schema_migrations WHERE version = '058') = 1"
# ★ 366 的产物 = subscription_plans 表 + billing_configs 三列 + 两个索引 + 5 条种子套餐
#   ★ 种子计数是内容探针（种子写入方只有本迁移，行数只会 >=5）
#   ★ ★★ 2026-12-16（★ 12h 审计轮修 ★★）：★ **billing_configs 段改形状容错** ★
#   ★   缘起：★ 本迁移（★ 1015 ★）已按**目标表真实形状**分支 —— ★ 252 PG 上
#   ★     `public.billing_configs` **根本不存在**（★ 实测 0 行、★ 台账却记着 1008
#   ★     已 applied ⇒ 库与台账不一致 ★）⇒ ⇒ 迁移把该段整段跳过（★ DO 块守卫 ★）★★
#   ★   而【本探针】仍**无条件**要求 `idx_billing_configs_plan` 与那 3 列 ⇒ ★ ⇒
#   ★   ★★ **探针与迁移自相矛盾** ★★ ⇒ ★ 首次投递不触发（★ 首次不走 skip 分支、
#   ★     不进探针范围 ★）⇒ ★ **第二轮部署必被拦**（★ 命中 sha ⇒ 进
#   ★     `sha_matched_markers` ⇒ 探针跑 ⇒ 判 ≠ 't' ⇒ exit 5 ★）⇒ ★ ⇒
#   ★   ★★ **154／245（共享 252 PG）的下一轮部署会被这道探针拦死** ★★ ★
#   ★   修法：★ billing_configs 段改为「**表不存在 ⇒ 该段整体跳过**」的同款口径 ★
#   ★     （★ 与迁移的 DO 块守卫**逐字对齐** ★）⇒ ★ 表存在时**仍然是满强度校验** ★
#   ★     （★ 索引 ＋ 3 列都在 ★）⇒ ★ **不放松任何「表存在」场景的判据** ★
#   ★   ★★ 并且把 `::regclass` 常量 cast 全部换成 `to_regclass`（★ 常量 cast 在
#   ★     **计划期**求值 ⇒ 表不存在时**直接 ERROR**、★ AND 短路救不了 ★）★★
ledger_artifact_probe "1015_subscription_plans_commerce_columns.sql" \
  "to_regclass('public.subscription_plans') IS NOT NULL AND to_regclass('public.idx_subscription_plans_active') IS NOT NULL AND to_regclass('public.idx_subscription_plans_type') IS NOT NULL AND to_regclass('public.idx_subscription_plans_plan_code') IS NOT NULL AND (SELECT count(*) FROM pg_attribute WHERE attrelid=to_regclass('public.subscription_plans') AND attname IN ('plan_code','plan_type','display_name','description','features','billing_mode','base_price_cents','currency','monthly_quota','overage_rate_cents','window_quotas','is_active','is_featured','display_order') AND NOT attisdropped) = 14 AND (to_regclass('public.billing_configs') IS NULL OR (to_regclass('public.idx_billing_configs_plan') IS NOT NULL AND (SELECT count(*) FROM pg_attribute WHERE attrelid=to_regclass('public.billing_configs') AND attname IN ('subscription_plan_id','plan_started_at','plan_expires_at') AND NOT attisdropped) = 3)) AND (SELECT count(*) FROM public.subscription_plans) >=5 AND (SELECT count(*) FROM public.schema_migrations WHERE version = '1015') = 1"
# ★ 1016（2026-12-21 L445 批判式审计轮）：本迁移的产物是**视图定义文本**，不是表/索引。
#   判据＝「视图里存在 quota_periodic_exhausted 分支，且它的位置**早于** availability_suspended」
#   ⇒ 任何一次「迁移被跳过 / 视图被旧版覆盖 / 分支顺序被改回去」的部署都会当场 exit 5，
#   而不是像 2026-12-21 那次一样**静默跳过**（见审计报告 §二 A9）。
ledger_artifact_probe "1016_v_routable_credential_models_quota_reason_priority.sql" \
  "position('quota_periodic_exhausted' in pg_get_viewdef('public.v_routable_credential_models'::regclass, true)) > 0 AND position('quota_periodic_exhausted' in pg_get_viewdef('public.v_routable_credential_models'::regclass, true)) < position('availability_suspended' in pg_get_viewdef('public.v_routable_credential_models'::regclass, true))"
# ★ 1017（2026-12-21 余额归一化路由与访问套餐轮）：产物＝credentials 四列 ＋
#   四张 access_package* 表 ＋ 消耗类型 CHECK 约束 ＋ schema_migrations 自登记行。
ledger_artifact_probe "1017_balance_routing_and_access_packages.sql" \
  "to_regclass('public.access_packages') IS NOT NULL AND to_regclass('public.access_package_members') IS NOT NULL AND to_regclass('public.access_package_grants') IS NOT NULL AND to_regclass('public.access_package_prices') IS NOT NULL AND (SELECT count(*) FROM pg_attribute WHERE attrelid = to_regclass('public.credentials') AND attname IN ('balance_expiring_usd','balance_expires_at','balance_period_value_usd','balance_spend_mode') AND NOT attisdropped) = 4 AND (SELECT count(*) FROM pg_constraint WHERE conname = 'credentials_balance_spend_mode_check' AND conrelid = to_regclass('public.credentials')) = 1 AND (SELECT count(*) FROM public.schema_migrations WHERE version = '1017') = 1"
# ★ 1018（2026-12-23 管理台三级额度与用量轮）：产物＝period_quota_policies 表 ＋
#   已验证的 scope CHECK 定义（名称由 PostgreSQL 自动生成）＋ 索引 idx_period_quota_policies_scope_subject ＋ schema_migrations 自登记行。
ledger_artifact_probe "1018_period_quota_policies.sql" \
  "to_regclass('public.period_quota_policies') IS NOT NULL AND to_regclass('public.idx_period_quota_policies_scope_subject') IS NOT NULL AND (SELECT count(*) FROM pg_attribute WHERE attrelid = to_regclass('public.period_quota_policies') AND attname IN ('scope','subject_key','period','limit_credits','overage_policy','enabled') AND NOT attisdropped) = 6 AND (SELECT count(*) FROM pg_constraint WHERE conname = 'period_quota_policies_scope_check' AND conrelid = to_regclass('public.period_quota_policies')) = 1 AND (SELECT count(*) FROM pg_constraint WHERE conrelid = to_regclass('public.period_quota_policies') AND contype = 'c' AND convalidated AND pg_get_constraintdef(oid, true) = 'CHECK (scope = ANY (ARRAY[''tenant''::text, ''org''::text, ''user''::text]))') = 1 AND (SELECT count(*) FROM public.schema_migrations WHERE version = '1018') = 1"
# ★ 2026-12-26（minimax 合并收口轮）★：1018 的探针判据按**两侧并取**合成一条。
#   · 合并前 main 侧判据按 **conname** 查约束（'period_quota_policies_scope_check'）。
#   · 合并前 quota 侧判据按 **约束定义全文** 查（pg_get_constraintdef）。
#   ★ 1018 的 CHECK 约束名由 PostgreSQL 自动生成（见 sql/migrations/startup/1018
#     的注释：约束名由 PG 自动生成）⇒ **按名字查不可靠** ⇒ 两侧判据都保留
#     （名字命中 + 定义全文命中）⇒ 任一形态漂移都会被探针逮到。
#   ★ 合并期的残留形态：quota 侧那一行以**裸判据**的形式接在 1019 块之后
#     （行首是字符串、上一行没有续行反斜杠）⇒ shell 把它当**命令**执行 ⇒
#     `command not found` ⇒ 部署在 DB 修订序列阶段 FATAL（211 同型事故）。
#     ⇒ 本轮把该判据并回 1018 探针并**删除**裸行。
# ★ 1019（2026-12-25 T-05 / S-W4 P0）：产物＝models_canonical.residency 列 ＋
#   models_canonical_residency_check 封闭词表约束 ＋ schema_migrations 自登记行。
ledger_artifact_probe "1019_model_residency.sql" \
  "(SELECT count(*) FROM pg_attribute WHERE attrelid = to_regclass('public.models_canonical') AND attname = 'residency' AND NOT attisdropped) = 1 AND (SELECT count(*) FROM pg_constraint WHERE conname = 'models_canonical_residency_check' AND conrelid = to_regclass('public.models_canonical')) = 1 AND (SELECT count(*) FROM public.schema_migrations WHERE version = '1019') = 1"
ledger_artifact_probe "1021_scoped_mcp.sql" \
  "to_regclass('public.mcp_scope_blocks') IS NOT NULL AND to_regclass('public.mcp_key_access') IS NOT NULL AND to_regclass('public.mcp_call_facts') IS NOT NULL AND to_regclass('public.idx_mcp_call_facts_scope') IS NOT NULL AND to_regclass('public.idx_mcp_call_facts_time') IS NOT NULL AND (SELECT count(*) FROM public.schema_migrations WHERE version = '1021') = 1"
ledger_artifact_probe "1022_period_quota_reservations.sql" \
  "to_regclass('public.period_quota_reservations') IS NOT NULL AND (SELECT count(*) FROM pg_attribute WHERE attrelid = to_regclass('public.period_quota_reservations') AND attname IN ('tenant_id','scope','subject_key','request_id','credits','started_at','expires_at') AND attnotnull AND NOT attisdropped) = 7 AND EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = to_regclass('public.period_quota_reservations') AND contype = 'p' AND pg_get_constraintdef(oid) = 'PRIMARY KEY (tenant_id, scope, subject_key, request_id)') AND (SELECT count(*) FROM public.schema_migrations WHERE version = '1022') = 1"
# ★ 1023（2026-12-29）：产物＝credentials 上的五值模式约束 chk_credentials_concurrency_mode ＋
#   双限额约束 chk_credentials_rpm_and_concurrent_limits（两者定义都含复合模式词）；
#   旧四值约束 credentials_concurrency_mode_check 必须已移除；schema_migrations 自登记 '1023'。
ledger_artifact_probe "1023_credentials_rpm_and_concurrent_mode.sql" \
  "(SELECT count(*) FROM pg_constraint WHERE conrelid = to_regclass('public.credentials') AND conname IN ('chk_credentials_concurrency_mode','chk_credentials_rpm_and_concurrent_limits')) = 2 AND (SELECT count(*) FROM pg_constraint WHERE conrelid = to_regclass('public.credentials') AND conname = 'credentials_concurrency_mode_check') = 0 AND (SELECT count(*) FROM pg_constraint WHERE conrelid = to_regclass('public.credentials') AND conname = 'chk_credentials_concurrency_mode' AND pg_get_constraintdef(oid) LIKE '%rpm_and_concurrent%') = 1 AND (SELECT count(*) FROM public.schema_migrations WHERE version = '1023') = 1"
# Retire the legacy sequence-wide marker so it cannot mask future appends.
psql_query "DELETE FROM public.gateway_db_revision_sequences WHERE sequence_name='${sequence_name}'"
printf 'database revision sequence completed successfully: %s\n' "$sequence_name"
