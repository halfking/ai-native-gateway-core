-- V372: Create settings_kv and settings_audit tables for system configuration persistence
-- Author: System Settings Feature
-- Date: 2026-12-04

-- ============================================================================
-- settings_kv: Key-value store for persistent system configuration
-- ============================================================================
CREATE TABLE IF NOT EXISTS settings_kv (
    key VARCHAR(255) PRIMARY KEY,
    value TEXT NOT NULL,
    description TEXT,
    type VARCHAR(50) DEFAULT 'string',  -- string, int, bool, path, enum
    required BOOLEAN DEFAULT false,
    restart_needed BOOLEAN DEFAULT false,
    created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP
);

-- Index for faster lookups by type
CREATE INDEX IF NOT EXISTS idx_settings_kv_type ON settings_kv(type);

-- Index for required settings queries
CREATE INDEX IF NOT EXISTS idx_settings_kv_required ON settings_kv(required) WHERE required = true;

COMMENT ON TABLE settings_kv IS 'Persistent key-value storage for system configuration settings';
COMMENT ON COLUMN settings_kv.key IS 'Unique configuration key identifier';
COMMENT ON COLUMN settings_kv.value IS 'Configuration value as text (supports all types via serialization)';
COMMENT ON COLUMN settings_kv.description IS 'Human-readable description of the setting';
COMMENT ON COLUMN settings_kv.type IS 'Data type: string, int, bool, path, enum';
COMMENT ON COLUMN settings_kv.required IS 'Whether this setting is required for system operation';
COMMENT ON COLUMN settings_kv.restart_needed IS 'Whether changing this setting requires service restart';

-- ============================================================================
-- settings_audit: Audit log for all configuration changes
-- ============================================================================
CREATE TABLE IF NOT EXISTS settings_audit (
    id SERIAL PRIMARY KEY,
    setting_key VARCHAR(255) NOT NULL,
    action VARCHAR(50) NOT NULL,  -- create, update, delete
    old_value TEXT,
    new_value TEXT,
    operator_user VARCHAR(255),
    operator_ip VARCHAR(45),  -- IPv4 or IPv6
    user_agent TEXT,
    created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP
);

-- Index for audit queries by setting key
CREATE INDEX IF NOT EXISTS idx_settings_audit_key ON settings_audit(setting_key);

-- Index for time-based audit queries
CREATE INDEX IF NOT EXISTS idx_settings_audit_created_at ON settings_audit(created_at DESC);

-- Index for operator-based audit queries
CREATE INDEX IF NOT EXISTS idx_settings_audit_operator ON settings_audit(operator_user);

-- Index for action-based audit queries
CREATE INDEX IF NOT EXISTS idx_settings_audit_action ON settings_audit(action);

-- Composite index for key + time range queries
CREATE INDEX IF NOT EXISTS idx_settings_audit_key_time ON settings_audit(setting_key, created_at DESC);

COMMENT ON TABLE settings_audit IS 'Audit trail for all system configuration changes';
COMMENT ON COLUMN settings_audit.setting_key IS 'Configuration key that was modified';
COMMENT ON COLUMN settings_audit.action IS 'Type of operation: create, update, delete';
COMMENT ON COLUMN settings_audit.old_value IS 'Previous value before change (NULL for create)';
COMMENT ON COLUMN settings_audit.new_value IS 'New value after change (NULL for delete)';
COMMENT ON COLUMN settings_audit.operator_user IS 'Username of the operator who made the change';
COMMENT ON COLUMN settings_audit.operator_ip IS 'IP address of the operator';
COMMENT ON COLUMN settings_audit.user_agent IS 'User agent string of the request';

-- ============================================================================
-- Initial seed data for settings_kv
-- ============================================================================
-- Insert default configuration values that are commonly persisted
INSERT INTO settings_kv (key, value, description, type, required, restart_needed)
VALUES 
    ('system.maintenance_mode', 'false', 'Enable maintenance mode to restrict access', 'bool', false, false),
    ('system.max_concurrent_requests', '1000', 'Maximum number of concurrent API requests', 'int', false, true),
    ('system.request_timeout_seconds', '300', 'Default timeout for API requests in seconds', 'int', false, true)
ON CONFLICT (key) DO NOTHING;

-- ============================================================================
-- Function: Automatic updated_at timestamp
-- ============================================================================
CREATE OR REPLACE FUNCTION update_settings_kv_updated_at()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = CURRENT_TIMESTAMP;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- Trigger to automatically update updated_at on settings_kv changes
DROP TRIGGER IF EXISTS trigger_settings_kv_updated_at ON settings_kv;
CREATE TRIGGER trigger_settings_kv_updated_at
    BEFORE UPDATE ON settings_kv
    FOR EACH ROW
    EXECUTE FUNCTION update_settings_kv_updated_at();

-- ============================================================================
-- Verification queries (commented out, for manual execution)
-- ============================================================================
-- SELECT COUNT(*) FROM settings_kv;  -- Should show at least 3 rows (seed data)
-- SELECT COUNT(*) FROM settings_audit;  -- Should show 0 rows initially
-- SELECT * FROM settings_kv ORDER BY key;  -- View all settings
