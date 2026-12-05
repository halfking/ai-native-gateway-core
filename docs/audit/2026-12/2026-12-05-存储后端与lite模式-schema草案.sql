-- =============================================================================
-- schema-draft.sql —— L346 轮 W4：存储后端 + lite 会话内容落文件 的 DDL 草案
-- =============================================================================
--
-- ⚠⚠⚠ 【本文件是草案，从未在任何数据库执行过】⚠⚠⚧
--   本轮对生产 211（容器 acc-pg17 / 库 llm_gateway / 用户 acc_super）**只做只读探查**：
--   仅执行了 SELECT / EXPLAIN（不带 ANALYZE）/ pg_stat_* 读取。
--   未执行任何 CREATE / ALTER / INSERT / UPDATE / DELETE / ANALYZE / VACUUM。
--   本文件**不作为迁移脚本**，不得直接灌进任何库；执行前必须：
--     ① 走评审 ② 在非生产同构库演练 ③ 申请生产窗口 ④ 逐条确认 CONCURRENTLY 语义。
--
-- 编号对应 storage-backend-lite-design.md 的 §2.3（落地步骤）与 §3.3（性能旁证）。
-- =============================================================================


-- =============================================================================
-- 级别 B —— 统计信息刷新（§3.3 B1 / B2）
-- ⚠ 【需生产窗口】ANALYZE 会与在线查询争 I/O 与 CPU（6 GB 表通常数十秒～数分钟）。
--   用 ANALYZE 而非 VACUUM ANALYZE ⇒ 不取排他锁，可在低峰直接跑。
-- =============================================================================

-- B1：为「从未被统计」的月分区补一次统计。
--     实测（211，pg_stat_user_tables）：session_turns_2026_11 与
--     session_bodies_2026_11 的 last_analyze / last_autoanalyze **均为 NULL**，
--     而 hot 表每 ~20 分钟被 autoanalyze 一次。
--     目录 pg_stat_database.stats_reset = 2026-12-01 19:23:36+08。
--
-- ANALYZE public.session_turns_2026_11;
-- ANALYZE public.session_bodies_2026_11;

-- B2：让月分区也能被 autovacuum 及时统计（当前月分区实测从未被 analyze）。
--     ⚠ 变更 PG 参数属「需生产窗口 + 需改启动参数并重启」类操作，本轮不动。
--     ⚠ 先确认 autovacuum 对「分区子表」的调度策略后再改阈值（不要盲目套 hot 表的值）。
--
-- ALTER TABLE public.session_turns_2026_11 SET (
--     autovacuum_analyze_scale_factor  = 0.01,
--     autovacuum_analyze_threshold      = 1000
-- );
-- ALTER TABLE public.session_bodies_2026_11 SET (
--     autovacuum_analyze_scale_factor  = 0.01,
--     autovacuum_analyze_threshold      = 1000
-- );


-- =============================================================================
-- 级别 C —— 覆盖索引（§3.3 C）
-- ⚠ 【需生产窗口】且 **必要性存疑**：
--     实测连接键 (tenant_id, request_id) 在每个分区上**已有索引**
--     （session_turns_2026_11_tenant_id_request_id_partition_date_key 等），
--     640–685ms 的真正成因是**查询形状**（视图 JOIN + 相关反连接 ⇒ 整族物化 +
--     Join Filter），不是缺索引。
--     ⇒ 正确顺序是：先做 §3.3 级别 A（改两腿形态，零 DDL），复测后再决定是否需要 C。
--
-- 【CONCURRENTLY 的硬约束】
--   ① 不能在事务块内执行（PG 直接报错）；
--   ② 失败会留下 INVALID 索引（不被查询使用，但占空间）⇒ 必须配套
--      DROP INDEX CONCURRENTLY <name> 后重建；
--   ③ 每个分区一条 ⇒ 6～7 条 × 单次耗时；
--      session_bodies_2026_11 实测 8,541 MB / session_turns_2026_11 实测 6,240 MB
--      ⇒ **单条可能数分钟**；
--   ④ 必须在业务低峰；
--   ⑤ 父表分区索引是 ON ONLY 形态（实测父表索引定义均为 ON ONLY public.<parent>）
--      ⇒ 新分区**不会自动继承** ⇒ 需配套「建新分区时带索引」的机制，
--         权威目录是 sql/migrations/startup/（sql/objects/tables/ 只是快照）。
-- =============================================================================

-- C1：正文侧 —— 支撑 `ORDER BY b.ts ASC LIMIT 20` 的覆盖索引
--     （让会话装配查询的腿①走 index-only scan，避免回表取 request_delta）。
--     INCLUDE 了 request_delta / response_delta / outbound_body ⇒ **索引会很宽**，
--     8.5 GB 的表上要按实际选择性评估，必要时改成 INCLUDE (request_id) 先验证。
--
-- CREATE INDEX CONCURRENTLY IF NOT EXISTS session_bodies_2026_11_ts_cover_idx
--     ON public.session_bodies_2026_11 (tenant_id, session_id, ts ASC)
--     INCLUDE (request_id);
--
--     （若确认 index-only 的收益成立，再考虑加正文列：）
-- -- CREATE INDEX CONCURRENTLY IF NOT EXISTS session_bodies_2026_11_ts_cover_full_idx
-- --     ON public.session_bodies_2026_11 (tenant_id, session_id, ts ASC)
-- --     INCLUDE (request_id, request_delta, response_delta, outbound_body);

-- C2：轮次侧 —— 把 (tenant_id, request_id) 探针做成 index-only
--     （会话装配查询的腿②只取 model 与 origin_actor）。
--
-- CREATE INDEX CONCURRENTLY IF NOT EXISTS session_turns_2026_11_tenant_request_idx
--     ON public.session_turns_2026_11 (tenant_id, request_id)
--     INCLUDE (model, origin_actor);

-- C3：其余分区同形（逐分区执行，一条一条来；不要一次全上）。
--     实测存在的分区：2026_07 / 2026_08 / 2026_10 / 2026_11 / 2026_12 / 2027_01 / default
--     ⚠ default 分区与「无 default」的设计惯例冲突 —— 先查清 default 分区的成因再动。
--
-- CREATE INDEX CONCURRENTLY IF NOT EXISTS session_turns_2026_12_tenant_request_idx
--     ON public.session_turns_2026_12 (tenant_id, request_id)
--     INCLUDE (model, origin_actor);
-- CREATE INDEX CONCURRENTLY IF NOT EXISTS session_bodies_2026_12_ts_cover_idx
--     ON public.session_bodies_2026_12 (tenant_id, session_id, ts ASC)
--     INCLUDE (request_id);
-- …（其余分区同形）

-- C4：新分区创建时带索引（治本，避免每季手工补）。
--     ⚠ 需要改「建新分区」的迁移脚本（sql/migrations/startup/ 是权威目录），
--       属代码变更 + 迁移号分配，**本轮不动**，仅登记。


-- =============================================================================
-- 级别 D —— lite 侧可选 schema 变更（§2.3 步骤 5，可选）
-- ⚠ 【默认不做】推荐先用「无 turn 行 ⇒ 会话无内容」这个既有不变量表达，
--   避免 SQLite schema 变更（lite 的 SchemaSQL 是幂等 CREATE TABLE IF NOT EXISTS，
--   加列需要另写 ALTER，且要处理老库）。
--   仅当 owner 拍板「需要显式 content_state」时才启用下面这段。
-- =============================================================================

-- ALTER TABLE sessions ADD COLUMN content_state TEXT NOT NULL DEFAULT 'pending';
--   -- 取值：pending（正文未落盘）| ok（有正文且已提交 meta）| partial（部分轮次失败）
--   -- 配套：cmd/gateway/lite_telemetry_sink.go 的 ensureSession 写 pending/ok；
--   --       bg/lite_retention_worker.go 的会话级删除不受影响（多一列不影响谓词）。
--   -- ⚠ SQLite 的 ALTER TABLE ADD COLUMN 不支持带非常量默认值 —— 上面写法可用，
--   --   但「回填既有行」需要单独一条 UPDATE（幂等）。


-- =============================================================================
-- 级别 A —— 查询形状修复（§3.3 A1 / A2）：**零 DDL、零生产窗口**
--   不在本文件；在 domains/sessionsummary/message_source_v2.go 与
--   admin/session_detail_v2.go / admin/session_turns_unified.go 里改 SQL 字符串。
--   参考形态（两腿）：
--
--     -- 腿①：正文侧，按 (session_id, tenant_id) 取 N 行
--     SELECT request_id, ts, request_delta
--       FROM public.session_bodies_unified
--      WHERE session_id = $1 AND tenant_id = $2
--      ORDER BY ts ASC LIMIT 20
--
--     -- 腿②：轮次侧，用 unnest 半连接取 model
--     --       ⚠ 必须用 unnest，禁止 = ANY($1::text[])
--     --       （admin/session_bodies_batch.go 已实测：= ANY 让规划器放弃主键探针，
--     --         改 unnest 后同批 200 个真实 id 从 15.85–17.43s 降到 1.77–2.20s）
--     SELECT k.request_id, t.model
--       FROM unnest($1::text[]) AS k(request_id)
--       JOIN public.session_turns t
--         ON t.tenant_id = $3 AND t.request_id = k.request_id
--      WHERE COALESCE(t.origin_actor, '') NOT LIKE 'goal-%'
--
--   ⚠ 等价性前提（必须写进门）：
--     ① session_bodies 的 (tenant_id, request_id) 唯一
--        （生产实测有 UNIQUE 索引 session_bodies_2026_11_tenant_id_request_id_partition_date_key）；
--     ② 影子轮排除条件 origin_actor NOT LIKE 'goal-%' 必须保留在腿②。
-- =============================================================================


-- =============================================================================
-- 附：拟新增的 lite 配置项（**不是 SQL**，登记在此便于一并评审）
--   config.LiteStorageConfig：
--     bodies_max_size_gb   int  `yaml:"bodies_max_size_gb"`
--       —— 正文目录的容量上限（现状只有保留期维度，无容量上限）；
--          ApplyLiteDefaults 给默认值（建议 10，与 cache_max_size_gb=10 同量级）。
--     retention.session_bodies_days  现状默认 30，不改。
--   settings/spec_storage.go：
--     storage.lite_bodies_retention_days   （CategoryStorage，可 HotReload）
--     storage.lite_bodies_max_size_gb      （CategoryStorage，可 HotReload）
-- =============================================================================
