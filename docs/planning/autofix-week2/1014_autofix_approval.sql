-- Migration: 1014_autofix_approval
-- Purpose: Week 2 自动修正系统 —— autofix_approvals 表（审批工作流）
-- Phase: Week 2 P0-2 自动修正闭环（2026-12-03）
-- Author: AI Assistant (implementing Week 2 autofix system)
-- Date: 2026-12-03
--
-- ★ 背景：Week 2 自动修正系统需要审批工作流来管理需要人工审批的修正方案。
--   当 FixGenerator 生成的方案 SafetyLevel=Review 时，需要提交审批请求。
--   审批人可以批准/拒绝，超时（默认 24h）自动标记为 expired。
--
-- ★ 表结构设计：
--   - approval_id: UUID 主键（审批请求唯一标识）
--   - proposal_id: UUID（关联的修正方案 ID）
--   - proposal_json: JSONB（存储完整的 FixProposal 对象）
--   - requested_at: 请求时间
--   - requested_by: 请求者（如 "llm:claude-haiku-3-5" 或用户名）
--   - expires_at: 过期时间（默认请求时间 + 24h）
--   - priority: 优先级（low/normal/high/critical）
--   - status: 审批状态（pending/approved/rejected/expired）
--   - approved_by/approved_at: 批准人和批准时间（nullable）
--   - rejected_by/rejected_at: 拒绝人和拒绝时间（nullable）
--   - reason: 拒绝原因（nullable）
--   - comments: 审批备注（nullable）
--
-- ★ 索引策略：
--   - 主键索引（approval_id）自动创建
--   - status 索引：支持快速查询待审批列表
--   - proposal_id 索引：支持查询某个方案的审批历史
--   - expires_at 索引：支持自动过期任务扫描
--   - 复合索引 (status, priority, requested_at)：优化 GetPendingApprovals 查询
--
-- ★ 锁守卫：本件含 CREATE TABLE + CREATE INDEX × 4 ⇒ 声明 5s lock_timeout / 
--   10min statement_timeout（同项目规范）。

\set ON_ERROR_STOP on

SET lock_timeout = '5s';
SET statement_timeout = '10min';

-- ============================================================================
-- 表：autofix_approvals - 自动修正审批工作流
-- ============================================================================

CREATE TABLE IF NOT EXISTS autofix_approvals (
    -- 主键
    approval_id TEXT PRIMARY KEY,
    
    -- 关联的修正方案
    proposal_id TEXT NOT NULL,
    proposal_json JSONB NOT NULL,
    
    -- 请求信息
    requested_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    requested_by TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    
    -- 优先级和状态
    priority TEXT NOT NULL DEFAULT 'normal',
    status TEXT NOT NULL DEFAULT 'pending',
    
    -- 批准信息（nullable）
    approved_by TEXT,
    approved_at TIMESTAMPTZ,
    
    -- 拒绝信息（nullable）
    rejected_by TEXT,
    rejected_at TIMESTAMPTZ,
    reason TEXT,
    
    -- 通用备注
    comments TEXT,
    
    -- 约束：优先级枚举
    CONSTRAINT autofix_approvals_priority_check 
        CHECK (priority IN ('low', 'normal', 'high', 'critical')),
    
    -- 约束：状态枚举
    CONSTRAINT autofix_approvals_status_check 
        CHECK (status IN ('pending', 'approved', 'rejected', 'expired')),
    
    -- 约束：批准信息一致性
    CONSTRAINT autofix_approvals_approved_consistency_check
        CHECK (
            (status = 'approved' AND approved_by IS NOT NULL AND approved_at IS NOT NULL)
            OR (status != 'approved' AND approved_by IS NULL AND approved_at IS NULL)
        ),
    
    -- 约束：拒绝信息一致性
    CONSTRAINT autofix_approvals_rejected_consistency_check
        CHECK (
            (status = 'rejected' AND rejected_by IS NOT NULL AND rejected_at IS NOT NULL)
            OR (status != 'rejected' AND rejected_by IS NULL AND rejected_at IS NULL)
        )
);

-- ============================================================================
-- 索引：优化查询性能
-- ============================================================================

-- 索引 1：按状态过滤（查询待审批列表）
CREATE INDEX IF NOT EXISTS idx_autofix_approvals_status 
    ON autofix_approvals(status);

-- 索引 2：按 proposal_id 查询（审批历史）
CREATE INDEX IF NOT EXISTS idx_autofix_approvals_proposal_id 
    ON autofix_approvals(proposal_id);

-- 索引 3：按过期时间扫描（自动过期任务）
CREATE INDEX IF NOT EXISTS idx_autofix_approvals_expires_at 
    ON autofix_approvals(expires_at) 
    WHERE status = 'pending';

-- 索引 4：复合索引优化待审批列表查询（按优先级排序）
-- 支持查询：SELECT ... WHERE status='pending' ORDER BY priority, requested_at
CREATE INDEX IF NOT EXISTS idx_autofix_approvals_pending_queue 
    ON autofix_approvals(status, priority, requested_at) 
    WHERE status = 'pending' AND expires_at > NOW();

-- ============================================================================
-- 注释：表和列的说明
-- ============================================================================

COMMENT ON TABLE autofix_approvals IS 
    'Week 2 自动修正审批工作流 - 管理需要人工审批的修正方案';

COMMENT ON COLUMN autofix_approvals.approval_id IS 
    '审批请求唯一标识（UUID）';

COMMENT ON COLUMN autofix_approvals.proposal_id IS 
    '关联的修正方案 ID（来自 FixProposal.ProposalID）';

COMMENT ON COLUMN autofix_approvals.proposal_json IS 
    '完整的 FixProposal 对象（JSONB 格式）';

COMMENT ON COLUMN autofix_approvals.priority IS 
    '优先级：low/normal/high/critical';

COMMENT ON COLUMN autofix_approvals.status IS 
    '审批状态：pending（待审批）/approved（已批准）/rejected（已拒绝）/expired（已过期）';

COMMENT ON COLUMN autofix_approvals.expires_at IS 
    '过期时间（默认 requested_at + 24h），过期后自动标记为 expired';

COMMENT ON COLUMN autofix_approvals.reason IS 
    '拒绝原因（仅当 status=rejected 时有值）';

COMMENT ON COLUMN autofix_approvals.comments IS 
    '审批备注（批准或拒绝时的额外说明）';

-- ============================================================================
-- 完成
-- ============================================================================

-- 验证表已创建
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM information_schema.tables 
        WHERE table_name = 'autofix_approvals'
    ) THEN
        RAISE EXCEPTION 'Migration failed: autofix_approvals table not created';
    END IF;
END $$;
