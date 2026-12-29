-- 1023 down: remove the composite rpm_and_concurrent mode constraints.
--
-- Rows that still carry concurrency_mode='rpm_and_concurrent' are not rewritten;
-- the dispatch governor treats an unknown mode as the default 'concurrency'
-- (in-flight cap only). Convert such rows explicitly before restoring any
-- four-value constraint:
--
--   UPDATE public.credentials
--      SET concurrency_mode = 'concurrency', rpm_limit = NULL
--    WHERE concurrency_mode = 'rpm_and_concurrent';
--
-- ★ 2026-12-29（12h 修订审计轮）★：**回滚时恢复旧四值白名单**。
--
--	问题：1023 的 up 把旧约束 credentials_concurrency_mode_check（★ 四值
--	白名单 ★，★ 由 479_concurrency_mode.sql 建立 ★）**删掉**了；而本 down
--	原先只删新约束、**不恢复旧约束** ⇒ 回滚后表上**一个白名单都不剩**
--	⇒ 任意 concurrency_mode 值都可写入（★ 比回滚前更宽松 ★）⇒ 回滚本
--	该回到的严格度、却回得更松。
--
--	修法：与 479 同款（★ 同名、同谓词 ★）在 down 里**条件恢复**：
--	★ 没有任何行带 'rpm_and_concurrent' 时直接恢复（★ 常见情形 ★）
--	★ 有这种行时**跳过**（★ 恢复会因存量行违反而失败 ★）⇒ 并在注释里
--	保留「先转行、再手工恢复」的指引（★ 上面的 UPDATE 语句 ★）。
BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10min';
ALTER TABLE public.credentials
    DROP CONSTRAINT IF EXISTS chk_credentials_rpm_and_concurrent_limits;
ALTER TABLE public.credentials
    DROP CONSTRAINT IF EXISTS chk_credentials_concurrency_mode;
-- ★ 条件恢复旧四值白名单（★ 与 479 的定义逐字一致 ★）
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM public.credentials
        WHERE concurrency_mode = 'rpm_and_concurrent'
    ) THEN
        IF NOT EXISTS (
            SELECT 1 FROM pg_constraint
            WHERE conname = 'credentials_concurrency_mode_check'
              AND conrelid = 'public.credentials'::regclass
        ) THEN
            ALTER TABLE public.credentials
                ADD CONSTRAINT credentials_concurrency_mode_check
                CHECK (concurrency_mode IN ('concurrency','rpm','tpm','disabled'));
        END IF;
    END IF;
END $$;
DELETE FROM public.schema_migrations WHERE version = '1023';
COMMIT;
