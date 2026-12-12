-- V023: Supplier Billing Aggregates - TokenPlan Quota Routing (Phase 1-3)
--
-- Purpose: Track quota status for each tenant-supplier pair to enable quota-aware routing.
--          Supports the three-tier priority system:
--          1. Tokenplan with remaining quota (highest priority)
--          2. Tokenplan over quota (medium priority, overage charges)
--          3. PAYG (lowest priority, full rate charges)
--
-- Created: 2024-12-11
-- Target: llm-gateway v4.x
--
-- Related:
--   - internal/routing/quota/interfaces.go (SupplierQuotaStatus)
--   - internal/routing/quota/aggregator.go (SupplierQuotaAggregator)

-- ============================================================================
-- UP: Create supplier_billing_aggregates table
-- ============================================================================

CREATE TABLE IF NOT EXISTS supplier_billing_aggregates (
    tenant_id TEXT NOT NULL,
    supplier_id TEXT NOT NULL,
    billing_mode TEXT NOT NULL CHECK (billing_mode IN ('tokenplan', 'payg')),

    -- Quota fields (0 for PAYG suppliers)
    monthly_quota BIGINT NOT NULL DEFAULT 0 CHECK (monthly_quota >= 0),
    used_quota BIGINT NOT NULL DEFAULT 0 CHECK (used_quota >= 0),

    -- Overage rate multiplier (e.g., 1.5 means 150% of base rate)
    -- 0 for PAYG suppliers (no overage concept)
    overage_rate NUMERIC(5,2) NOT NULL DEFAULT 0 CHECK (overage_rate >= 0),

    -- Timestamps
    last_updated TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    PRIMARY KEY (tenant_id, supplier_id)
);

-- Index for efficient tenant-based queries (GetQuotaStatuses uses this)
CREATE INDEX IF NOT EXISTS idx_supplier_billing_tenant
    ON supplier_billing_aggregates(tenant_id);

-- Index for monitoring queries (find over-quota suppliers)
CREATE INDEX IF NOT EXISTS idx_supplier_billing_overquota
    ON supplier_billing_aggregates(tenant_id, billing_mode)
    WHERE used_quota > monthly_quota AND billing_mode = 'tokenplan';

-- Index for time-based cleanup/maintenance queries
CREATE INDEX IF NOT EXISTS idx_supplier_billing_updated
    ON supplier_billing_aggregates(last_updated);

COMMENT ON TABLE supplier_billing_aggregates IS
    'Aggregated billing and quota status per tenant-supplier pair for quota-aware routing';

COMMENT ON COLUMN supplier_billing_aggregates.billing_mode IS
    'tokenplan: monthly quota with overage charges; payg: pay-as-you-go with no quota';

COMMENT ON COLUMN supplier_billing_aggregates.monthly_quota IS
    'Monthly token quota (0 for PAYG suppliers)';

COMMENT ON COLUMN supplier_billing_aggregates.used_quota IS
    'Tokens used in current billing period (0 for PAYG suppliers)';

COMMENT ON COLUMN supplier_billing_aggregates.overage_rate IS
    'Overage rate multiplier for tokenplan (0 for PAYG). E.g., 1.5 = 150% of base rate';

-- ============================================================================
-- DOWN: Drop supplier_billing_aggregates table (rollback)
-- ============================================================================

-- Uncomment below for rollback:
-- DROP TABLE IF EXISTS supplier_billing_aggregates CASCADE;
