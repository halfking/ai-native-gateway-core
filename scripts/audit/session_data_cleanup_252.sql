-- ═══════════════════════════════════════════════════════════════════════════
-- session_data_cleanup_252.sql — 252 llm_gateway 会话内容数据清理
--
-- 生成：2026-12-17（Goal: 检查并清理 252 上的网关数据库中的会话内容数据）
-- 状态：★ 待 owner 批准后执行 ★（ask_user 60s 超时自动选中不算拍板）
--
-- 审计事实（全部只读实测，2026-12-17 03:1x–03:5x +08）：
--   · db_size = 64 GB；会话内容族 ≈ 31.5 GB
--   · 252 是生产库：154 网关（38 连接）+ 245（20 连接）在写
--   · 历史月分区全部 heap；代码读点走父表/视图（分区裁剪），无直连分区名
--   · session_turns_hot 排水卡死 9 天：promote 批选取 NOT EXISTS 按
--     (tenant_id, request_id) 去重，而唯一索引是
--     (tenant_id, session_id, turn_no, partition_date)
--     ⇒ hot id=1084401（request_id=bc53a3ac…66db, ts 12-08 06:28:53）与
--       分区 id=1084257（request_id=186546be…6220, ts 12-08 06:29:06）
--       同键不同 request ⇒ INSERT 撞唯一索引 ⇒ 整批回滚死循环
--   · session_turns_probe_hot 151,585 行全是 11-26~28 数据（TTL 7 天早已过期）
--
-- 执行顺序与口径（每段独立事务，段间无依赖）：
--   S1 修排水：DELETE hot 表那 1 行冲突行（分区侧已有同键行，属重复冗余）
--   S2 probe_hot 老数据：全表 DELETE（数据全是 11-26~28，全部超 TTL）
--   S3 summaries 老行：DELETE last_request_at < now()-30d（约 22.9 万行）
--   S4 历史分区 DROP（不可逆）：10 月族 + 11 月族，含空壳 07/08
--   S5 收尾：VACUUM + 复核库大小
--
-- 回滚性声明：S1/S2/S3 是行级 DELETE（S3 可按 last_request_at 窗口口径重灌说明；
--   行数据删后不可恢复）；S4 DROP 分区不可逆。执行前必须 owner 明确批准。
--
-- 用法（经隧道或直接 ssh 252 容器内）：
--   PGPASSWORD=... psql -h 127.0.0.1 -p 15433 -U llm_gateway -d llm_gateway \
--     -v ON_ERROR_STOP=1 -f scripts/audit/session_data_cleanup_252.sql
-- ═══════════════════════════════════════════════════════════════════════════

\set ON_ERROR_STOP on
SET statement_timeout = '900s';

\echo '=== S0: 基线 ==='
SELECT pg_size_pretty(pg_database_size('llm_gateway')) AS db_before;

\echo '=== S1: 修 promote 排水卡死（删 hot 表 1 行冲突行；分区侧已有同键行）==='
DELETE FROM session_turns_hot
WHERE id = 1084401
  AND request_id = 'bc53a3ac22771282564003b9b45d66db'
  AND tenant_id = 'default'
  AND session_id = 'sys:anon:gw:20261208'
  AND turn_no = 31995
  AND partition_date = '2026-12-07';

\echo '=== S1 验证：promote 应恢复排水 ==='
SELECT promote_session_turns_hot_to_partition(interval '8 hours', 5000);
SELECT promote_session_turns_hot_to_partition(interval '8 hours', 50000);
SELECT promote_session_turns_hot_to_partition(interval '8 hours', 50000);
SELECT count(*) AS hot_remaining, min(ts) AS hot_oldest FROM session_turns_hot;

\echo '=== S2: probe_hot 过期探测数据全清（151,585 行，全部 11-26~28）==='
DELETE FROM session_turns_probe_hot
WHERE created_at < now() - interval '7 days';

\echo '=== S3: summaries 30 天前老行（约 22.9 万行）==='
DELETE FROM session_summaries
WHERE last_request_at < now() - interval '30 days';

\echo '=== S4: 历史分区 DROP（不可逆！10 月族 + 11 月族 + 空壳 07/08）==='
ALTER TABLE session_bodies       DETACH PARTITION session_bodies_2026_10;
ALTER TABLE session_turns        DETACH PARTITION session_turns_2026_10;
ALTER TABLE session_turn_details DETACH PARTITION session_turn_details_2026_10;
ALTER TABLE session_censors      DETACH PARTITION session_censors_2026_10;
ALTER TABLE sessions             DETACH PARTITION sessions_2026_10;
ALTER TABLE session_memora       DETACH PARTITION session_memora_2026_10;

ALTER TABLE session_bodies       DETACH PARTITION session_bodies_2026_11;
ALTER TABLE session_turns        DETACH PARTITION session_turns_2026_11;
ALTER TABLE session_turn_details DETACH PARTITION session_turn_details_2026_11;
ALTER TABLE session_censors      DETACH PARTITION session_censors_2026_11;
ALTER TABLE sessions             DETACH PARTITION sessions_2026_11;
ALTER TABLE session_memora       DETACH PARTITION session_memora_2026_11;

DROP TABLE session_bodies_2026_10;
DROP TABLE session_turns_2026_10;
DROP TABLE session_turn_details_2026_10;
DROP TABLE session_censors_2026_10;
DROP TABLE sessions_2026_10;

DROP TABLE session_bodies_2026_11;
DROP TABLE session_turns_2026_11;
DROP TABLE session_turn_details_2026_11;
DROP TABLE session_censors_2026_11;
DROP TABLE sessions_2026_11;

-- 空壳（07/08 行数 0）
DROP TABLE IF EXISTS session_bodies_2026_07;
DROP TABLE IF EXISTS session_bodies_2026_08;
DROP TABLE IF EXISTS session_turns_2026_07;
DROP TABLE IF EXISTS session_turns_2026_08;

-- memora 同族历史分区（10/11 月，约 211 MB；数据侧审计 2026-12-17 04:0x）
DROP TABLE IF EXISTS session_memora_2026_10;
DROP TABLE IF EXISTS session_memora_2026_11;

\echo '=== S5: 收尾 ==='
VACUUM (ANALYZE) session_summaries;
VACUUM (ANALYZE) session_turns_hot;
VACUUM (ANALYZE) session_turns_probe_hot;
VACUUM (ANALYZE) session_bodies_hot;

SELECT pg_size_pretty(pg_database_size('llm_gateway')) AS db_after;
SELECT count(*) AS hot_rows, min(ts) AS hot_oldest FROM session_turns_hot;
SELECT count(*) AS probe_rows FROM session_turns_probe_hot;
