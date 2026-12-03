-- V372 Rollback: Drop settings_kv and settings_audit tables
-- Author: System Settings Feature
-- Date: 2026-12-04

-- Drop trigger first
DROP TRIGGER IF EXISTS trigger_settings_kv_updated_at ON settings_kv;

-- Drop function
DROP FUNCTION IF EXISTS update_settings_kv_updated_at();

-- Drop tables (CASCADE to handle any dependencies)
DROP TABLE IF EXISTS settings_audit CASCADE;
DROP TABLE IF EXISTS settings_kv CASCADE;
