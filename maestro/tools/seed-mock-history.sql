-- maestro/tools/seed-mock-history.sql —— 给 **mock-only 栈**补「历史日」流量（幂等、按日重新落锚）。
--
-- 为什么需要它（2026-12-07 Maestro 全量轮实测）：
--   mock 栈的流量全部是「栈活着的时候」打出来的 ⇒ 一个当天建的栈，库里只有今天的数据。
--   而 time-range 预设类 flow 要求**昨天 / 上月**这些档位也有数据：
--     · 19-request-logs-time-ranges：八个档位逐个切换，每个档位都要「有数据」⇒ 昨天、上月为空就红；
--     · 19-closed-day-session-attribution：对着一个「已结束的日」断言会话归属金额。
--   真实环境（211）天然有这些历史 ⇒ 红的原因是「没数据」，与被测页面无关。
--
-- 造什么（照两条读路径来，不多造）：
--   ① closed_day —— 昨天，按 19-closed-day-session-attribution 头注要求的对照夹具：
--        会话 A（窗口内开启，3 笔）＋ 会话 B（窗口前开启、窗口内 1 笔；前一天 23:50 另有 1 笔）
--        ＋ 1 笔**无会话**业务请求，恰好 $0.0500 ＋ 1 笔付费探测，恰好 $0.0600。
--      ⇒ 统计页（usage_facts → request_metrics 投影）在「昨天」应读出：
--        无会话关联 $0.0500 / 窗口前开启的会话 / 含探测后最高成本会话 $0.0600。
--      ⇒ 昨天**只放这一组**数据（金额是对整站求和的，再放别的流量金额就不对了）。
--   ② prev_month —— 上个自然月：把真实流量克隆到 3 个日子（5 / 15 / 25 号），只写请求日志两层
--      （session_turns_hot ＋ session_turn_details_hot）⇒ 请求日志页「上月」档位有数据。
--      不写 usage_facts（不进统计投影）⇒ 不影响任何金额类断言。
--
-- 怎么造：
--   · 模板取栈里**一条真实请求**（jsonb_populate_record 整行复制、按键覆盖）⇒ 列再多也不漂；
--   · 所有行都记账在 public._maestro_history_fixture（request_ids / sessions / anchor_date）⇒ 可以整体删除；
--   · 重新落锚：昨天 / 上月变了（隔天、跨月再跑）⇒ 先整体删掉旧锚点的行，再按新锚点重造；
--   · usage_facts 的 INSERT 触发器会把新行排进投影队列 ⇒ 网关的投影 worker 自动落到 request_metrics
--     （是否落定由调用方 maestro/tools/seed-mock-fixtures.mjs 轮询确认）。
--
-- 用法（由 seed-mock-fixtures.mjs 调用；也可以手跑）：
--   docker exec -i <mock-pg 容器> psql -U mocktest -d llm_gateway_mock -v ON_ERROR_STOP=1 -f - < maestro/tools/seed-mock-history.sql
--
-- ★ 只对 mock 栈用：它会往库里写带记账的合成流量。生产 / 共享业务库上不要跑。
--
-- 重新造的触发条件（任一成立 ⇒ 先整体删掉旧锚点组的行、再重造）：
--   · 锚点变了：过了零点（昨天变成前天）、跨了月（上月变成上上月）；
--   · 造法版本变了：下面 MAESTRO_HISTORY_SPEC_VERSION 比库里记账的大。
--     ★ 改了本文件的造法（金额、会话、日子…）必须把版本号 +1，否则已落库的旧版本会一直被当成「已就位」。

\set ON_ERROR_STOP on
\set MAESTRO_HISTORY_SPEC_VERSION 2
\set MAESTRO_HISTORY_OWNER demo

BEGIN;

CREATE TABLE IF NOT EXISTS public._maestro_history_fixture (
    tag          text        PRIMARY KEY,
    anchor_date  date        NOT NULL,
    spec_version integer     NOT NULL DEFAULT 1,
    request_ids  text[]      NOT NULL DEFAULT '{}'::text[],
    sessions     text[]      NOT NULL DEFAULT '{}'::text[],
    seeded_at    timestamptz NOT NULL DEFAULT now()
);

-- psql 变量进不了 $$ 引用的 PL/pgSQL 块 ⇒ 经一张会话级临时表带进去。
CREATE TEMP TABLE _maestro_history_ctl (spec_version integer NOT NULL, owner text NOT NULL) ON COMMIT DROP;
INSERT INTO _maestro_history_ctl VALUES (:'MAESTRO_HISTORY_SPEC_VERSION', :'MAESTRO_HISTORY_OWNER');

-- 整体删除某个锚点组的行（重新落锚用）。顺序：先摘投影队列与投影行，再删事实与日志两层。
CREATE OR REPLACE FUNCTION pg_temp._maestro_history_purge(p_tag text) RETURNS void
LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM public.request_metrics_refresh_pending q USING public._maestro_history_fixture m
      WHERE m.tag = p_tag AND q.request_id = ANY(m.request_ids);
    DELETE FROM public.request_metrics r USING public._maestro_history_fixture m
      WHERE m.tag = p_tag AND r.fact_request_id = ANY(m.request_ids);
    DELETE FROM public.session_turn_details_hot d USING public._maestro_history_fixture m
      WHERE m.tag = p_tag AND d.request_id = ANY(m.request_ids);
    DELETE FROM public.session_turn_details d USING public._maestro_history_fixture m
      WHERE m.tag = p_tag AND d.request_id = ANY(m.request_ids);
    DELETE FROM public.session_turns_hot t USING public._maestro_history_fixture m
      WHERE m.tag = p_tag AND t.request_id = ANY(m.request_ids);
    DELETE FROM public.session_turns t USING public._maestro_history_fixture m
      WHERE m.tag = p_tag AND t.request_id = ANY(m.request_ids);
    DELETE FROM public.session_dim s USING public._maestro_history_fixture m
      WHERE m.tag = p_tag AND s.gw_session_id = ANY(m.sessions);
    DELETE FROM public.usage_facts f USING public._maestro_history_fixture m
      WHERE m.tag = p_tag AND f.request_id = ANY(m.request_ids);
    DELETE FROM public._maestro_history_fixture WHERE tag = p_tag;
END $$;

-- ── ① closed_day：昨天 ────────────────────────────────────────────────────
DO $closed$
DECLARE
    v_base    timestamptz := ((now() AT TIME ZONE 'Asia/Shanghai')::date - 1)::timestamp AT TIME ZONE 'Asia/Shanghai';
    v_ver     integer := (SELECT spec_version FROM _maestro_history_ctl);
    v_owner   text := (SELECT owner FROM _maestro_history_ctl);
    v_tpl     text;
    v_tpl_pd  date;
    v_sess    text;
    v_fact    bigint;
BEGIN
    IF EXISTS (SELECT 1 FROM public._maestro_history_fixture
               WHERE tag = 'closed_day' AND anchor_date = (v_base AT TIME ZONE 'Asia/Shanghai')::date AND spec_version = v_ver) THEN
        RAISE NOTICE '[mock-history] closed_day 已就位（锚点 %），跳过', (v_base AT TIME ZONE 'Asia/Shanghai')::date;
        RETURN;
    END IF;
    PERFORM pg_temp._maestro_history_purge('closed_day');

    -- 模板：最近一条「成功、带用户会话、不是本夹具自己造的」真实请求（日志两层齐全）。
    SELECT t.request_id, t.partition_date, t.session_id INTO v_tpl, v_tpl_pd, v_sess
    FROM public.session_turns_hot t
    JOIN public.session_turn_details_hot d USING (tenant_id, request_id, partition_date)
    WHERE t.success AND t.session_id LIKE 'gw\_%' AND t.session_id NOT LIKE 'gw\_mzhist-%'
    ORDER BY t.ts DESC LIMIT 1;
    IF v_tpl IS NULL THEN
        RAISE NOTICE '[mock-history] 栈里还没有可克隆的真实请求 ⇒ closed_day 未造（先打一笔流量再重跑）';
        RETURN;
    END IF;
    SELECT fact_id INTO v_fact FROM public.usage_facts WHERE request_id = v_tpl ORDER BY revision DESC, fact_id DESC LIMIT 1;
    v_fact := coalesce(v_fact, (SELECT fact_id FROM public.usage_facts ORDER BY fact_id DESC LIMIT 1));
    IF v_fact IS NULL THEN
        RAISE NOTICE '[mock-history] 栈里还没有 usage_facts ⇒ closed_day 未造（投影链还没产出过事实）';
        RETURN;
    END IF;

    -- final 列：每个（租户、会话、分区日）至多一行 is_final_success（唯一索引）⇒ 一个会话同一天只有最后一笔为 true。
    CREATE TEMP TABLE _mz_closed_spec ON COMMIT DROP AS
    SELECT * FROM (VALUES
        ('a1', 'gw_mzhist-closed-a',    1, v_base + interval '10 hours',        false, 0.0100::numeric, 'business'),
        ('a2', 'gw_mzhist-closed-a',    2, v_base + interval '10 hours 5 min',  false, 0.0100, 'business'),
        ('a3', 'gw_mzhist-closed-a',    3, v_base + interval '10 hours 10 min', true,  0.0100, 'business'),
        ('b1', 'gw_mzhist-closed-b',    1, v_base - interval '10 min',          true,  0.0200, 'business'),
        ('b2', 'gw_mzhist-closed-b',    2, v_base + interval '8 hours',         true,  0.0200, 'business'),
        -- sys: 前缀的会话在规范视图里映射成「无会话」（request_logs_with_current_month）
        ('u1', 'sys:anon:mzhist-closed', 1, v_base + interval '11 hours',       true,  0.0500, 'business'),
        ('p1', 'gw_mzhist-closed-p',    1, v_base + interval '14 hours',        true,  0.0600, 'probe')
    ) AS s(name, sess, turn_no, ts, final, usd, traffic_class);

    -- 会话维表（统计页按 first_request_at 判「窗口前开启」；缺行会落到 missing_session_record）。
    -- ★ 必须带 owner_user：后端的归类顺序是 无会话 → 缺会话记录 → **缺归属用户** → 开始时间未知 → 窗口前开启
    --   ⇒ 没有归属用户的会话先被归到 missing_session_owner，永远轮不到 opened_before_window。
    INSERT INTO public.session_dim
    SELECT (jsonb_populate_record(NULL::public.session_dim, to_jsonb(d) || jsonb_build_object(
        'gw_session_id', x.sess, 'session_key', x.sess,
        'first_request_at', x.first_ts, 'last_active_at', x.last_ts, 'created_at', x.first_ts,
        'closed_at', NULL, 'status', 'active', 'owner_user', v_owner, 'api_key_owner_user', v_owner))).*
    FROM public.session_dim d
    CROSS JOIN (VALUES
        ('gw_mzhist-closed-a', v_base + interval '10 hours',        v_base + interval '10 hours 10 min'),
        ('gw_mzhist-closed-b', v_base - interval '10 min',          v_base + interval '8 hours'),
        ('gw_mzhist-closed-p', v_base + interval '14 hours',        v_base + interval '14 hours')
    ) AS x(sess, first_ts, last_ts)
    WHERE d.gw_session_id = v_sess;

    -- 请求日志第一层
    INSERT INTO public.session_turns_hot
    SELECT (jsonb_populate_record(NULL::public.session_turns_hot, to_jsonb(t) || jsonb_build_object(
        'id', nextval('session_turns_id_seq'),
        'session_id', x.sess, 'turn_no', x.turn_no, 'request_id', md5('mzhist:closed:' || x.name),
        'ts', x.ts, 'partition_date', (x.ts AT TIME ZONE 'UTC')::date,
        'is_final_success', x.final, 'parent_request_id', '',
        'title', 'maestro history fixture ' || x.name,
        'summary', '[mock history fixture] closed-day comparison fixture',
        'origin_stage', CASE WHEN x.traffic_class = 'probe' THEN 'model_probe' ELSE 'business' END,
        'origin_actor', CASE WHEN x.traffic_class = 'probe' THEN 'probe' ELSE NULL END,
        'cost_usd', x.usd, 'cost_display', x.usd, 'cost_currency', 'USD', 'credits_charged', 0, 'usage_source', 'llm',
        'aggregate_applied_at', x.ts + interval '1 second',
        't0_arrived_at', x.ts - interval '1 second', 't1_total_enqueued_at', x.ts - interval '900 milliseconds',
        't2_total_dequeued_at', x.ts - interval '800 milliseconds', 't3_model_enqueued_at', x.ts - interval '700 milliseconds',
        't4_model_dequeued_at', x.ts - interval '600 milliseconds', 't5_cred_enqueued_at', x.ts - interval '500 milliseconds',
        't6_cred_dequeued_at', x.ts - interval '400 milliseconds', 't7_forward_start_at', x.ts - interval '300 milliseconds',
        't8_response_start_at', x.ts + interval '200 milliseconds', 't9_response_end_at', x.ts + interval '900 milliseconds'
    ))).*
    FROM public.session_turns_hot t CROSS JOIN _mz_closed_spec x
    WHERE t.request_id = v_tpl AND t.partition_date = v_tpl_pd;

    -- 请求日志第二层
    INSERT INTO public.session_turn_details_hot
    SELECT (jsonb_populate_record(NULL::public.session_turn_details_hot, to_jsonb(d) || jsonb_build_object(
        'id', nextval('session_turn_details_id_seq'),
        'session_id', x.sess, 'turn_no', x.turn_no, 'request_id', md5('mzhist:closed:' || x.name),
        'ts', x.ts, 'partition_date', (x.ts AT TIME ZONE 'UTC')::date, 'due_at', NULL
    ))).*
    FROM public.session_turn_details_hot d CROSS JOIN _mz_closed_spec x
    WHERE d.request_id = v_tpl AND d.partition_date = v_tpl_pd;

    -- 事实层（统计页的唯一数据源；INSERT 触发器排队 ⇒ 投影 worker 落到 request_metrics）
    INSERT INTO public.usage_facts
    SELECT (jsonb_populate_record(NULL::public.usage_facts, to_jsonb(f) || jsonb_build_object(
        'fact_id', nextval('usage_facts_fact_id_seq'),
        'request_id', md5('mzhist:closed:' || x.name), 'event_id', md5('mzhist:closed:' || x.name) || ':request_terminal:0',
        'revision', 1, 'occurred_at', x.ts + interval '2 seconds', 'finalized_at', x.ts + interval '3 seconds', 'created_at', now(),
        'cost_amount', x.usd, 'cost_currency', 'USD', 'credits_charged', 0,
        'traffic_class', x.traffic_class, 'status', 'success'
    ))).*
    FROM public.usage_facts f CROSS JOIN _mz_closed_spec x
    WHERE f.fact_id = v_fact;

    INSERT INTO public._maestro_history_fixture (tag, anchor_date, spec_version, request_ids, sessions)
    SELECT 'closed_day', (v_base AT TIME ZONE 'Asia/Shanghai')::date, v_ver,
           array_agg(DISTINCT md5('mzhist:closed:' || name)),
           array_agg(DISTINCT sess) FILTER (WHERE sess LIKE 'gw\_%')
    FROM _mz_closed_spec;

    RAISE NOTICE '[mock-history] closed_day 已造：锚点 %、% 笔请求', (v_base AT TIME ZONE 'Asia/Shanghai')::date, (SELECT count(*) FROM _mz_closed_spec);
END $closed$;

-- ── ② prev_month：上个自然月 ───────────────────────────────────────────────
DO $prev$
DECLARE
    v_month date := date_trunc('month', (now() AT TIME ZONE 'Asia/Shanghai')::date - interval '1 month')::date;
    v_ver   integer := (SELECT spec_version FROM _maestro_history_ctl);
    v_days  constant int[] := ARRAY[5, 15, 25];
    v_per_day constant int := 40;
BEGIN
    IF EXISTS (SELECT 1 FROM public._maestro_history_fixture WHERE tag = 'prev_month' AND anchor_date = v_month AND spec_version = v_ver) THEN
        RAISE NOTICE '[mock-history] prev_month 已就位（锚点 %），跳过', v_month;
        RETURN;
    END IF;
    PERFORM pg_temp._maestro_history_purge('prev_month');

    IF NOT EXISTS (SELECT 1 FROM public.session_turns_hot t
                   JOIN public.session_turn_details_hot d USING (tenant_id, request_id, partition_date)
                   WHERE t.success AND t.session_id LIKE 'gw\_%' AND t.session_id NOT LIKE 'gw\_mzhist-%') THEN
        RAISE NOTICE '[mock-history] 栈里还没有可克隆的真实请求 ⇒ prev_month 未造';
        RETURN;
    END IF;

    -- 目标行：每个日子 v_per_day 笔，时间落在当地 09:00 起、每笔顺延 1 分钟。
    CREATE TEMP TABLE _mz_pm ON COMMIT DROP AS
    SELECT md5('mzhist:pm:' || x.nd::text || ':' || t.rn::text)                    AS rid,
           'gw_mzhist-pm-' || to_char(v_month + (x.nd - 1), 'MMDD') || '-' || t.rn::text AS sess,
           ((v_month + (x.nd - 1))::timestamp + interval '9 hours' + t.rn * interval '1 minute')
               AT TIME ZONE 'Asia/Shanghai'                                         AS ts,
           t.request_id                                                           AS tpl_rid,
           t.partition_date                                                       AS tpl_pd
    FROM unnest(v_days) AS x(nd)
    CROSS JOIN (
        SELECT t.request_id, t.partition_date, row_number() OVER (ORDER BY t.ts DESC) AS rn
        FROM public.session_turns_hot t
        JOIN public.session_turn_details_hot d USING (tenant_id, request_id, partition_date)
        WHERE t.success AND t.session_id LIKE 'gw\_%' AND t.session_id NOT LIKE 'gw\_mzhist-%'
        ORDER BY t.ts DESC LIMIT v_per_day
    ) t;

    INSERT INTO public.session_turns_hot
    SELECT (jsonb_populate_record(NULL::public.session_turns_hot, to_jsonb(t) || jsonb_build_object(
        'id', nextval('session_turns_id_seq'),
        'session_id', x.sess, 'turn_no', 1, 'request_id', x.rid,
        'ts', x.ts, 'partition_date', (x.ts AT TIME ZONE 'UTC')::date,
        'is_final_success', true, 'parent_request_id', '',
        'title', 'maestro history fixture ' || x.sess,
        'summary', '[mock history fixture] previous-month clone of real traffic',
        'cost_usd', NULL, 'cost_display', NULL, 'cost_currency', NULL, 'credits_charged', NULL,
        'aggregate_applied_at', x.ts + interval '1 second',
        't0_arrived_at', x.ts - interval '1 second', 't1_total_enqueued_at', x.ts - interval '900 milliseconds',
        't2_total_dequeued_at', x.ts - interval '800 milliseconds', 't3_model_enqueued_at', x.ts - interval '700 milliseconds',
        't4_model_dequeued_at', x.ts - interval '600 milliseconds', 't5_cred_enqueued_at', x.ts - interval '500 milliseconds',
        't6_cred_dequeued_at', x.ts - interval '400 milliseconds', 't7_forward_start_at', x.ts - interval '300 milliseconds',
        't8_response_start_at', x.ts + interval '200 milliseconds', 't9_response_end_at', x.ts + interval '900 milliseconds'
    ))).*
    FROM _mz_pm x
    JOIN public.session_turns_hot t ON t.request_id = x.tpl_rid AND t.partition_date = x.tpl_pd;

    INSERT INTO public.session_turn_details_hot
    SELECT (jsonb_populate_record(NULL::public.session_turn_details_hot, to_jsonb(d) || jsonb_build_object(
        'id', nextval('session_turn_details_id_seq'),
        'session_id', x.sess, 'turn_no', 1, 'request_id', x.rid,
        'ts', x.ts, 'partition_date', (x.ts AT TIME ZONE 'UTC')::date, 'due_at', NULL
    ))).*
    FROM _mz_pm x
    JOIN public.session_turn_details_hot d ON d.request_id = x.tpl_rid AND d.partition_date = x.tpl_pd;

    INSERT INTO public._maestro_history_fixture (tag, anchor_date, spec_version, request_ids, sessions)
    SELECT 'prev_month', v_month, v_ver, array_agg(rid), array_agg(sess) FROM _mz_pm;

    RAISE NOTICE '[mock-history] prev_month 已造：锚点 %、% 笔请求', v_month, (SELECT count(*) FROM _mz_pm);
END $prev$;

COMMIT;

-- 落库读数（投影是否落定由调用方轮询，这里只报日志两层的行数）。
SELECT 'mock-history rows: ' || tag || ' anchor=' || anchor_date || ' spec=' || spec_version
       || ' turns(hot+cold)=' || (SELECT count(*) FROM public.session_turns t WHERE t.request_id = ANY(f.request_ids))
                               + (SELECT count(*) FROM public.session_turns_hot t WHERE t.request_id = ANY(f.request_ids))
       || ' facts=' || (SELECT count(*) FROM public.usage_facts u WHERE u.request_id = ANY(f.request_ids))
       || ' metrics=' || (SELECT count(*) FROM public.request_metrics r WHERE r.fact_request_id = ANY(f.request_ids))
FROM public._maestro_history_fixture f ORDER BY tag;
