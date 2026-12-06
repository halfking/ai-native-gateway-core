#!/bin/bash
# =====================================================================
# mock-only PostgreSQL init — runs once on a fresh volume, inside the
# postgres container, before the gateway ever starts.
# =====================================================================
# Sequence (deliberately mirrors scripts/local-r112-migrate.sh, the
# proven bring-up recipe, with one deliberate difference: migration
# failures do NOT abort the stack — they are tallied and printed so a
# failed migration in a non-routing area cannot silently fake-green, but
# also cannot block the bring-up. The real gate is the stack script's
# post-boot verification + the load test itself, and the ledger below
# lands in the run report.)
# =====================================================================
set -uo pipefail

SQL_ROOT="/sql"
SEED_FILE="/seed/mock-only-seed.sql"
FAIL_LOG="/tmp/mock-only-migration-failures.txt"
: > "$FAIL_LOG"

say() { echo "[mock-only-init] $*"; }

# ── 1. extensions (explicit, tolerant — no citus dependency) ────────
say "extensions..."
for ext in btree_gist pg_trgm pgcrypto plpgsql pg_stat_statements pgstattuple vector citus citus_columnar pgcolumnar; do
  psql -U "${POSTGRES_USER:-mocktest}" -d "${POSTGRES_DB:-llm_gateway_mock}" -v ON_ERROR_STOP=0 -qc "CREATE EXTENSION IF NOT EXISTS ${ext};" >/dev/null 2>&1 || true
done
# columnar access-method alias when only pgcolumnar is present (same
# fallback shape as 00-prereqs.sql, inlined so no patching is needed).
psql -U "${POSTGRES_USER:-mocktest}" -d "${POSTGRES_DB:-llm_gateway_mock}" -v ON_ERROR_STOP=1 <<'EOSQL' >/dev/null 2>&1 || true
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_am WHERE amname = 'columnar') THEN
    EXECUTE 'CREATE ACCESS METHOD columnar TYPE TABLE HANDLER pgcolumnar.columnar_handler';
  END IF;
END $$;
EOSQL

# ── 2. baseline schema (columnar → heap, same sed as local-deploy) ──
say "schema 01-schema.sql (columnar→heap)..."
sed 's/SET default_table_access_method = columnar;/SET default_table_access_method = heap;/g' \
  "$SQL_ROOT/schema/01-schema.sql" | psql -U "${POSTGRES_USER:-mocktest}" -d "${POSTGRES_DB:-llm_gateway_mock}" -v ON_ERROR_STOP=1 -q >/dev/null \
  || { say "FATAL: base schema failed"; exit 1; }

# ── 3. base seed (skip __REDACTED_ rows, same awk as local-r112) ────
say "seed 02-seed.sql..."
awk '!/__REDACTED_/' "$SQL_ROOT/schema/02-seed.sql" | psql -U "${POSTGRES_USER:-mocktest}" -d "${POSTGRES_DB:-llm_gateway_mock}" -v ON_ERROR_STOP=1 -q >/dev/null \
  || { say "FATAL: base seed failed"; exit 1; }

# ── 4. hot-table prerequisites (belt-and-suspenders; dump has them) ──
psql -U "${POSTGRES_USER:-mocktest}" -d "${POSTGRES_DB:-llm_gateway_mock}" -v ON_ERROR_STOP=1 -qc "
  CREATE TABLE IF NOT EXISTS _request_logs_hot (LIKE _request_logs INCLUDING ALL);
  CREATE TABLE IF NOT EXISTS usage_ledger_hot  (LIKE usage_ledger  INCLUDING ALL);
  CREATE TABLE IF NOT EXISTS request_wal_hot   (LIKE request_wal   INCLUDING ALL);
" >/dev/null 2>&1 || true

# ── 5. startup migrations (skip list from local-r112-migrate.sh + the
#       pg_cron operator-gated 755; failures tallied, not fatal) ──────
SKIP_MIGRATIONS="002_work_types.sql 004_tuning_signals.sql 005_tuning_proposals.sql 021_tool_registry_and_metatools.sql 029_seed_tool_registry.sql 031_provider_settings.sql 033_credential_model_call_history.sql 036_fp_slot_limit.sql 302_unified_probe_scheduler.sql 304_model_health_dashboard.sql 308_probe_dashboard_state_alignment.sql 310_session_summaries.sql 313_probe_dashboard_followup.sql 315_prompt_injection_detection.sql 316_output_compliance_monitoring.sql 317_partition_credential_model_index.sql 321_cleanup_stale_in_progress.sql 340_create_partition_query_views.sql 342_create_other_table_views.sql 341_hot_table_independence.fix.sql 343_fix_routing_decision_log_columnar.sql 344_usage_ledger_hot_independence.sql 345_request_wal_hot_independence.sql 346_routing_decision_log_hot_independence.sql 347_credential_model_index_hot_independence.sql 348_tool_usage_stats_hot_independence.sql 349_credit_ledger_hot_independence.sql 350_session_analytics_fix.sql 351_session_analytics_tables.sql 353_request_logs_bodies_hot_independence.sql 354_credential_model_index_hot_independence.sql 355_session_analytics_indexes.sql 356_session_health_columns.sql 357_session_analytics_aggregation_views.sql 358_session_ownership.sql 364_prompt_injection_enhanced.sql 365_output_compliance_policy_enhance.sql 755_drop_dead_cleanup_expired_session_turn_logs.sql"

applied=0; skipped=0; failed=0
: > /tmp/mock-only-pending.txt
for mig in $(find "$SQL_ROOT/migrations/startup" -maxdepth 1 -name '*.sql' ! -name '*.down.sql' -type f | sort); do
  echo "$mig" >> /tmp/mock-only-pending.txt
done

# ★ 2026-12-07（Maestro 全量轮实测修复）：「这个文件其实已经应用过」只看 **ERROR 行**，不看整份输出。
#   原写法是在 psql 的整份输出里 grep 'already exists'。可是成功的空操作也会往输出里写
#   `NOTICE: relation "…" already exists, skipping`（CREATE TABLE/INDEX IF NOT EXISTS 的例行提示）
#   ⇒ 一个迁移只要【前半截有空操作、后半截因别的原因失败】，就被判成「已应用、跳过」：
#     既不进下一遍重试、也不进失败台账 ⇒ 静默丢迁移，而汇总行里的 skipped 看上去完全正常。
#   实测受害者：407_request_context_attrs（ADD COLUMN session_dim.project_id）——第一遍因
#   session_dim 尚不存在而失败，被判 skipped 后再没跑过 ⇒ 所有 mock 库都缺这一列，
#   会话分析一族接口 500（column d.project_id does not exist），Maestro 的会话类 flow 整族红。
#   ON_ERROR_STOP=1 下 psql 遇到第一个错误就停 ⇒ 输出里恰好只有一条 ERROR 行，判它即可。
idempotent_noop() {  # <psql 输出文件>：唯一的 ERROR 是「本来就存在」这一类 ⇒ 退出 0
  grep -E '^psql:.*ERROR: ' "$1" \
    | grep -qE 'already exists|duplicate key value violates unique constraint|multiple primary keys'
}
error_line() {  # <psql 输出文件>：唯一的那条 ERROR（去掉前缀），没有则给空串
  grep -E '^psql:.*ERROR: ' "$1" | head -1 | sed -E 's/^psql:[^:]*:[0-9]+: ERROR:  //'
}
# 逐迁移的归类流水（pass / 归类 / 文件 / ERROR 行）。失败台账只记「三遍后仍失败」的，
# 看不出「谁在第几遍被判 skipped」——上面那个缺陷正因为如此才藏了这么久。
OUTCOMES="/tmp/mock-only-migration-outcomes.tsv"
: > "$OUTCOMES"

# ★ 2026-12-07（同一轮实测修复）：**基线转储已经含有其终态**的迁移不跑。
#   有些迁移的文件体**不是事务**：先 DROP 掉规范视图、再做 ALTER。对着「已经更晚」的基线
#   转储重放时，ALTER 会因转储里更晚的视图依赖这一列而中止 ⇒ 视图被删掉却没人重建 ⇒
#   排在它后面的每一个迁移都红在「规范视图不存在」。实测：713_session_turns_cost_precision
#   —— 转储里 session_turns(_hot).cost_usd 本来就是 numeric(14,8)（两条 ALTER 是空操作），
#   但文件先把 request_logs_with_current_month / session_turns_with_current_month 两个规范视图
#   DROP 掉再中止 ⇒ 716/734/738/740/757/815/981/984/994 整条会话分析地基连锁失败。
#   跳过它 ⇒ 两个视图保持原样（转储自带的 ＋ 640 建的，视图体与 713 的逐字同款）。
precheck_skip() {  # <文件名>：该迁移必须跳过 ⇒ 打印理由并返回 0
  case "$1" in
    713_session_turns_cost_precision.sql)
      local n
      n="$(psql -U "${POSTGRES_USER:-mocktest}" -d "${POSTGRES_DB:-llm_gateway_mock}" -Atqc "
        SELECT count(*) FROM information_schema.columns
        WHERE table_schema='public' AND table_name IN ('session_turns','session_turns_hot')
          AND column_name='cost_usd' AND data_type='numeric'
          AND numeric_precision=14 AND numeric_scale=8" 2>/dev/null || echo 0)"
      if [ "$n" = "2" ]; then
        printf 'baseline dump already has cost_usd numeric(14,8) on session_turns + session_turns_hot'
        return 0
      fi
      ;;
  esac
  return 1
}

# ── convergence loop: order-dependent migrations can fail against a
#    raw dump on pass 1 but replay cleanly once their neighbours landed
#    (verified live: 640_session_turns_protocol_fields). Re-run failures
#    until a pass makes no progress (max 3 passes); only what STILL fails
#    on the final pass lands in the ledger.
for pass in 1 2 3; do
  : > /tmp/mock-only-next.txt
  pass_failed=0
  while IFS= read -r mig; do
    name="$(basename "$mig")"
    case " $SKIP_MIGRATIONS " in *" $name "*) skipped=$((skipped+1)); continue ;; esac
    reason="$(precheck_skip "$name")" || reason=""
    if [ -n "$reason" ]; then
      skipped=$((skipped+1))
      printf 'pass=%s\tprecheck-skipped\t%s\t%s\n' "$pass" "$name" "$reason" >> "$OUTCOMES"
      continue
    fi
    logtmp=$(mktemp)
    if psql -U "${POSTGRES_USER:-mocktest}" -d "${POSTGRES_DB:-llm_gateway_mock}" -v ON_ERROR_STOP=1 -q -f - < "$mig" >"$logtmp" 2>&1; then
      applied=$((applied+1))
      printf 'pass=%s\tapplied\t%s\t\n' "$pass" "$name" >> "$OUTCOMES"
    elif idempotent_noop "$logtmp"; then
      skipped=$((skipped+1))
      printf 'pass=%s\tskipped\t%s\t%s\n' "$pass" "$name" "$(error_line "$logtmp")" >> "$OUTCOMES"
    else
      pass_failed=$((pass_failed+1))
      printf 'pass=%s\tfailed\t%s\t%s\n' "$pass" "$name" "$(error_line "$logtmp")" >> "$OUTCOMES"
      echo "$mig" >> /tmp/mock-only-next.txt
      if [ "$pass" = "3" ]; then
        { echo "=== $name ==="; tail -5 "$logtmp"; } >> "$FAIL_LOG"
      fi
    fi
    rm -f "$logtmp"
  done < /tmp/mock-only-pending.txt
  say "migration pass $pass: still_failing=$pass_failed"
  mv /tmp/mock-only-next.txt /tmp/mock-only-pending.txt
  [ "$pass_failed" -eq 0 ] && break
done
failed=$(grep -c '^=== ' "$FAIL_LOG" 2>/dev/null || true); failed=${failed:-0}
say "migrations: applied=$applied skipped=$skipped still_failed=$failed"
say "migration outcomes (pass / class / file / error): $OUTCOMES"
if [ "$failed" -gt 0 ]; then
  say "FAILED MIGRATIONS LEDGER (also copied to the run report):"
  cat "$FAIL_LOG"
fi

# ── 6. mock-only seed + non-mock scrub ──────────────────────────────
say "mock-only seed + scrub..."
psql -U "${POSTGRES_USER:-mocktest}" -d "${POSTGRES_DB:-llm_gateway_mock}" -v ON_ERROR_STOP=1 -q -f "$SEED_FILE" \
  || { say "FATAL: mock-only seed failed"; exit 1; }

say "done."
