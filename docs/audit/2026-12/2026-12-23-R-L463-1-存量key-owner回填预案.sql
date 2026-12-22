-- ============================================================================
-- R-L463-1 存量 key owner 回填预案（只读诊断 ＋ 人工批准的模板）
-- 2026-12-23（L467／第 336 轮）
--
-- ⚠ 本文件是「预案」，尚未执行；未经 owner 明确授权不得对生产执行任何 UPDATE。
-- ⚠ 本文件不是 schema 迁移（无 DDL）；只涉及 api_keys.owner_user 数据回填。
--
-- 背景（211 只读，2026-12-23 02:2x）：
--   活跃 key（status='active' AND enabled）189 把；owner 在本租户 users 可解析 72 把，
--   不可解析 117 把（61.9%）：
--     default 112 = 非空 79（self-check-worker 45 / e2e 8 / huangxt 6 /
--                   deployment-gate 2 / 其余 18 个单例；其中 49 把 is_system=true）
--                   + 空（NULL）33
--     acme 1（NULL） / chenb 1（NULL） / hansi 3（NULL）
--
-- 三种处置选项（需 owner 拍板一项；未拍板前维持「暂不动」）：
--   A. 全量回填：把 117 把映射到各自租户已存在的 enabled 用户
--      （default 可选 admin id=41；acme=acmeuser1；chenb=chenb 或 testadmin；
--       hansi=hansiuser），使三层扣减能解析出组织层与用户层。
--      代价：这些 key 的消耗会计入所选 owner 的用户钱包（需确认钱包已建）。
--   B. 只补非空 owner（79 把），33+5 把空 owner 保持 NULL；空 owner 扩围后仍
--      resolve_failed ⇒ 记 degraded（租户单层，不阻断请求），可先观察。
--   C. 暂不回填：仅靠白名单先避开含不可解析 key 的租户；扩围前用
--      degradation_total{reason="resolve_failed"} 清点（当前裁决）。
--
-- 执行要求（A/B 任一被批准时）：
--   1) 只读跑 §1 诊断并留存输出；
--   2) 先跑 §2 备份表（保留在库内供回滚）；
--   3) 在 BEGIN 事务里跑 §3 模板，核对 bad_map_rows=0 与 RETURNING 行数等于
--      批准清单；
--   4) 跑 §3.4 事务内验证（remaining_unresolvable 与批准口径一致）后再 COMMIT；
--      任何不一致立即 ROLLBACK。
-- ============================================================================

-- ---------------------------------------------------------------------------
-- §1 只读诊断（可直接执行，无副作用）
-- ---------------------------------------------------------------------------

-- §1.1 按租户汇总可解析/不可解析分布
SELECT k.tenant_id,
       count(*) AS active_keys,
       count(*) FILTER (WHERE k.owner_user IS NOT NULL AND k.owner_user <> '' AND EXISTS (
           SELECT 1 FROM users u WHERE u.tenant_id = k.tenant_id AND u.username = k.owner_user)) AS resolvable,
       count(*) FILTER (WHERE k.owner_user IS NULL OR k.owner_user = '') AS empty_owner,
       count(*) FILTER (WHERE k.owner_user IS NOT NULL AND k.owner_user <> '' AND NOT EXISTS (
           SELECT 1 FROM users u WHERE u.tenant_id = k.tenant_id AND u.username = k.owner_user)) AS missing_owner
FROM api_keys k
WHERE k.status = 'active' AND k.enabled
GROUP BY k.tenant_id
ORDER BY active_keys DESC;

-- §1.2 逐 owner 明细（含 is_system 标记；用于确定 §3 映射名单）
SELECT k.tenant_id, COALESCE(k.owner_user, '<NULL>') AS owner_user,
       count(*) AS n, count(*) FILTER (WHERE k.is_system) AS system_keys
FROM api_keys k
WHERE k.status = 'active' AND k.enabled
  AND (k.owner_user IS NULL OR k.owner_user = '' OR NOT EXISTS (
       SELECT 1 FROM users u WHERE u.tenant_id = k.tenant_id AND u.username = k.owner_user))
GROUP BY k.tenant_id, k.owner_user
ORDER BY k.tenant_id, n DESC;

-- §1.3 受影响租户的候选用户（enabled 用户，供选映射目标；勿选 enabled=false）
SELECT tenant_id, id, username, role, enabled
FROM users
WHERE tenant_id IN ('default','acme','chenb','hansi')
  AND enabled
ORDER BY tenant_id, role DESC, id;

-- ---------------------------------------------------------------------------
-- §2 备份（A/B 被批准后先跑；备份表供回滚，确认稳定后再另行清理）
-- ---------------------------------------------------------------------------
-- CREATE TABLE api_keys_owner_backfill_bak_20261223 AS
-- SELECT k.id, k.tenant_id, k.owner_user, k.is_system, now() AS backed_up_at
-- FROM api_keys k
-- WHERE k.status = 'active' AND k.enabled
--   AND (k.owner_user IS NULL OR k.owner_user = '' OR NOT EXISTS (
--        SELECT 1 FROM users u WHERE u.tenant_id = k.tenant_id AND u.username = k.owner_user));

-- ---------------------------------------------------------------------------
-- §3 回填模板（未解锁；把 <...> 换成 owner 批准后的映射后，在 BEGIN 内执行）
-- ---------------------------------------------------------------------------
-- BEGIN;
--
-- -- 3.1 显式映射表：api_key_id -> 本租户已存在的 enabled username。
-- --     可用按 owner 值批量构造（示例，需按批准名单调整）：
-- CREATE TEMP TABLE _owner_backfill_map (
--     api_key_id bigint PRIMARY KEY,
--     new_owner  text   NOT NULL
-- ) ON COMMIT DROP;
--
-- INSERT INTO _owner_backfill_map (api_key_id, new_owner)
-- SELECT k.id, '<TARGET_USERNAME>'
-- FROM api_keys k
-- WHERE k.status = 'active' AND k.enabled
--   AND k.tenant_id = '<TENANT>'
--   AND (k.owner_user IS NULL OR k.owner_user = ''
--        OR k.owner_user IN ('<OWNER_1>', '<OWNER_2>'));
--
-- -- 3.2 前置校验：映射目标必须存在、enabled 且属同租户；bad_map_rows 必须为 0，
-- --     否则整个事务 ROLLBACK（fail-closed，不静默写不可解析值）。
-- SELECT count(*) AS bad_map_rows
-- FROM _owner_backfill_map m
-- JOIN api_keys k ON k.id = m.api_key_id
-- WHERE NOT EXISTS (
--     SELECT 1 FROM users u
--     WHERE u.tenant_id = k.tenant_id AND u.username = m.new_owner AND u.enabled
-- );
--
-- -- 3.3 执行回填（只动 active 且 enabled 的 key；RETURNING 供逐行核对）
-- UPDATE api_keys k
-- SET owner_user = m.new_owner
-- FROM _owner_backfill_map m
-- WHERE k.id = m.api_key_id
--   AND k.status = 'active' AND k.enabled
--   AND k.owner_user IS DISTINCT FROM m.new_owner
-- RETURNING k.id, k.tenant_id, k.owner_user;
--
-- -- 3.4 事务内验证：remaining_unresolvable 应与批准口径一致（A=0；B=5+33=38）
-- SELECT count(*) AS remaining_unresolvable
-- FROM api_keys k
-- WHERE k.status = 'active' AND k.enabled
--   AND (k.owner_user IS NULL OR k.owner_user = '' OR NOT EXISTS (
--        SELECT 1 FROM users u WHERE u.tenant_id = k.tenant_id AND u.username = k.owner_user));
--
-- COMMIT;   -- 仅在核对通过后执行；不确定时改为 ROLLBACK;

-- ---------------------------------------------------------------------------
-- §4 回滚模板（仅当 A/B 执行后需恢复旧值；从 §2 备份表恢复）
-- ---------------------------------------------------------------------------
-- BEGIN;
-- UPDATE api_keys k
-- SET owner_user = b.owner_user
-- FROM api_keys_owner_backfill_bak_20261223 b
-- WHERE k.id = b.id;
-- -- 核对后再 COMMIT
-- ROLLBACK;
