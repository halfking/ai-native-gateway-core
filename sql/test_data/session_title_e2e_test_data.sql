-- End-to-End Test Data for Session Title Generation
-- ============================================================================
-- Purpose: Create test sessions and turns for validating the title generation
--          API endpoints.
--
-- Usage:
--   1. Apply migration 1011 first
--   2. Run this script to insert test data
--   3. Use the test script to call API endpoints
--   4. Verify results
--
-- Cleanup:
--   DELETE FROM session_turns WHERE session_id LIKE 'e2e-test-%';
--   DELETE FROM sessions WHERE session_id LIKE 'e2e-test-%';
-- ============================================================================

BEGIN;

-- Set test tenant
SET LOCAL app.current_tenant = 'test-tenant';

-- Insert test sessions
INSERT INTO sessions (
    session_id,
    tenant_id,
    created_at,
    updated_at,
    status,
    total_turns,
    partition_date
) VALUES
    ('e2e-test-001', 'test-tenant', NOW(), NOW(), 'active', 1, CURRENT_DATE),
    ('e2e-test-002', 'test-tenant', NOW(), NOW(), 'active', 1, CURRENT_DATE),
    ('e2e-test-003', 'test-tenant', NOW(), NOW(), 'active', 1, CURRENT_DATE),
    ('e2e-test-004', 'test-tenant', NOW(), NOW(), 'active', 1, CURRENT_DATE),
    ('e2e-test-005', 'test-tenant', NOW(), NOW(), 'active', 1, CURRENT_DATE)
ON CONFLICT (tenant_id, session_id) DO NOTHING;

-- Insert test session turns (first turn for each session)

-- Test 1: Python async/await question
INSERT INTO session_turns (
    tenant_id,
    session_id,
    turn_no,
    timestamp,
    request_summary,
    response_summary,
    partition_date
) VALUES (
    'test-tenant',
    'e2e-test-001',
    1,
    NOW(),
    '{"messages": [{"role": "user", "content": "How do I use async/await in Python?"}]}'::jsonb,
    '{"content": "In Python, async/await is used for asynchronous programming. The async def syntax defines a coroutine function..."}'::jsonb,
    CURRENT_DATE
) ON CONFLICT (tenant_id, session_id, turn_no) DO NOTHING;

-- Test 2: React hooks question
INSERT INTO session_turns (
    tenant_id,
    session_id,
    turn_no,
    timestamp,
    request_summary,
    response_summary,
    partition_date
) VALUES (
    'test-tenant',
    'e2e-test-002',
    1,
    NOW(),
    '{"messages": [{"role": "user", "content": "Can you explain the difference between React hooks and class components?"}]}'::jsonb,
    '{"content": "React hooks were introduced in version 16.8 to allow functional components to have state and lifecycle methods..."}'::jsonb,
    CURRENT_DATE
) ON CONFLICT (tenant_id, session_id, turn_no) DO NOTHING;

-- Test 3: PostgreSQL error
INSERT INTO session_turns (
    tenant_id,
    session_id,
    turn_no,
    timestamp,
    request_summary,
    response_summary,
    partition_date
) VALUES (
    'test-tenant',
    'e2e-test-003',
    1,
    NOW(),
    '{"messages": [{"role": "user", "content": "I am getting a connection refused error when trying to connect to my PostgreSQL database"}]}'::jsonb,
    '{"content": "The connection refused error typically means the PostgreSQL server is not running or not accepting connections..."}'::jsonb,
    CURRENT_DATE
) ON CONFLICT (tenant_id, session_id, turn_no) DO NOTHING;

-- Test 4: Docker networking
INSERT INTO session_turns (
    tenant_id,
    session_id,
    turn_no,
    timestamp,
    request_summary,
    response_summary,
    partition_date
) VALUES (
    'test-tenant',
    'e2e-test-004',
    1,
    NOW(),
    '{"messages": [{"role": "user", "content": "How does Docker container networking work?"}]}'::jsonb,
    '{"content": "Docker networking allows containers to communicate with each other and the outside world..."}'::jsonb,
    CURRENT_DATE
) ON CONFLICT (tenant_id, session_id, turn_no) DO NOTHING;

-- Test 5: JWT authentication
INSERT INTO session_turns (
    tenant_id,
    session_id,
    turn_no,
    timestamp,
    request_summary,
    response_summary,
    partition_date
) VALUES (
    'test-tenant',
    'e2e-test-005',
    1,
    NOW(),
    '{"messages": [{"role": "user", "content": "What is JWT and how does it work for authentication?"}]}'::jsonb,
    '{"content": "JWT (JSON Web Token) is a compact, URL-safe means of representing claims to be transferred between two parties..."}'::jsonb,
    CURRENT_DATE
) ON CONFLICT (tenant_id, session_id, turn_no) DO NOTHING;

COMMIT;

-- Verify test data
SELECT 
    s.session_id,
    s.auto_title,
    s.is_manual_title,
    s.title_version,
    LEFT(st.request_summary->>'messages', 50) as request_preview,
    s.created_at
FROM sessions s
JOIN session_turns st ON s.tenant_id = st.tenant_id AND s.session_id = st.session_id AND st.turn_no = 1
WHERE s.session_id LIKE 'e2e-test-%'
ORDER BY s.session_id;

-- Expected output: 5 rows with auto_title = NULL (not yet generated)
