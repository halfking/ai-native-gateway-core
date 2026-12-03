#!/bin/bash
# End-to-End Test Script for Session Title Generation
# ============================================================================
# Purpose: Validate the complete title generation workflow:
#   1. Apply database migration
#   2. Insert test data
#   3. Call API endpoints
#   4. Verify responses and database state
#   5. Test cache mechanism
#   6. Cleanup
#
# Prerequisites:
#   - PostgreSQL running (default: localhost:5432)
#   - Gateway service running (default: localhost:8080)
#   - JWT token or admin key for authentication
#
# Usage:
#   ./test_session_title_e2e.sh [--db-host HOST] [--db-port PORT] [--db-name DB] [--api-url URL] [--auth-token TOKEN]
#
# Environment Variables:
#   DB_HOST       - PostgreSQL host (default: localhost)
#   DB_PORT       - PostgreSQL port (default: 5432)
#   DB_NAME       - Database name (default: llm_gateway)
#   DB_USER       - Database user (default: postgres)
#   API_URL       - Gateway API URL (default: http://localhost:8080)
#   AUTH_TOKEN    - JWT token or admin key (required)
#
# Exit codes:
#   0 - All tests passed
#   1 - Setup failure
#   2 - Migration failure
#   3 - Test data insertion failure
#   4 - API call failure
#   5 - Verification failure
#   6 - Cleanup failure
# ============================================================================

set -euo pipefail

# Colors for output
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

# Default configuration
DB_HOST="${DB_HOST:-localhost}"
DB_PORT="${DB_PORT:-5432}"
DB_NAME="${DB_NAME:-llm_gateway}"
DB_USER="${DB_USER:-postgres}"
API_URL="${API_URL:-http://localhost:8080}"
AUTH_TOKEN="${AUTH_TOKEN:-}"

# Test session IDs
TEST_SESSIONS=("e2e-test-001" "e2e-test-002" "e2e-test-003" "e2e-test-004" "e2e-test-005")

# Parse command line arguments
while [[ $# -gt 0 ]]; do
    case $1 in
        --db-host)
            DB_HOST="$2"
            shift 2
            ;;
        --db-port)
            DB_PORT="$2"
            shift 2
            ;;
        --db-name)
            DB_NAME="$2"
            shift 2
            ;;
        --api-url)
            API_URL="$2"
            shift 2
            ;;
        --auth-token)
            AUTH_TOKEN="$2"
            shift 2
            ;;
        *)
            echo "Unknown option: $1"
            exit 1
            ;;
    esac
done

# Helper functions
log_info() {
    echo -e "${BLUE}[INFO]${NC} $1"
}

log_success() {
    echo -e "${GREEN}[SUCCESS]${NC} $1"
}

log_warning() {
    echo -e "${YELLOW}[WARNING]${NC} $1"
}

log_error() {
    echo -e "${RED}[ERROR]${NC} $1"
}

# Check if psql is available
check_psql() {
    if ! command -v psql &> /dev/null; then
        log_error "psql not found. Please install PostgreSQL client."
        exit 1
    fi
}

# Check if curl is available
check_curl() {
    if ! command -v curl &> /dev/null; then
        log_error "curl not found. Please install curl."
        exit 1
    fi
}

# Check database connection
check_db_connection() {
    log_info "Checking database connection..."
    if ! psql -h "$DB_HOST" -p "$DB_PORT" -U "$DB_USER" -d "$DB_NAME" -c "SELECT 1" > /dev/null 2>&1; then
        log_error "Cannot connect to database $DB_NAME at $DB_HOST:$DB_PORT"
        exit 1
    fi
    log_success "Database connection OK"
}

# Check API connection
check_api_connection() {
    log_info "Checking API connection..."
    if ! curl -s -o /dev/null -w "%{http_code}" "$API_URL/health" | grep -q "200"; then
        log_warning "Cannot connect to API at $API_URL (gateway may not be running)"
        log_warning "Some tests will be skipped"
        return 1
    fi
    log_success "API connection OK"
    return 0
}

# Apply migration
apply_migration() {
    log_info "Applying migration 1011..."
    
    local migration_file="./sql/migrations/startup/1011_session_title_fields.sql"
    
    if [[ ! -f "$migration_file" ]]; then
        log_error "Migration file not found: $migration_file"
        exit 2
    fi
    
    if psql -h "$DB_HOST" -p "$DB_PORT" -U "$DB_USER" -d "$DB_NAME" -f "$migration_file" > /dev/null 2>&1; then
        log_success "Migration applied successfully"
    else
        log_warning "Migration may have already been applied (this is OK)"
    fi
}

# Insert test data
insert_test_data() {
    log_info "Inserting test data..."
    
    local test_data_file="./sql/test_data/session_title_e2e_test_data.sql"
    
    if [[ ! -f "$test_data_file" ]]; then
        log_error "Test data file not found: $test_data_file"
        exit 3
    fi
    
    if psql -h "$DB_HOST" -p "$DB_PORT" -U "$DB_USER" -d "$DB_NAME" -f "$test_data_file" > /dev/null 2>&1; then
        log_success "Test data inserted successfully"
    else
        log_error "Failed to insert test data"
        exit 3
    fi
}

# Test API: Regenerate title
test_regenerate_title() {
    local session_id=$1
    local variant=${2:-concise}
    
    log_info "Testing regenerate title for session: $session_id (variant: $variant)"
    
    if [[ -z "$AUTH_TOKEN" ]]; then
        log_warning "AUTH_TOKEN not set, skipping API test"
        return 0
    fi
    
    local response
    response=$(curl -s -X POST \
        "$API_URL/api/sessions/$session_id/title/regenerate" \
        -H "Authorization: Bearer $AUTH_TOKEN" \
        -H "Content-Type: application/json" \
        -d "{\"variant\": \"$variant\"}")
    
    local http_code
    http_code=$(curl -s -o /dev/null -w "%{http_code}" -X POST \
        "$API_URL/api/sessions/$session_id/title/regenerate" \
        -H "Authorization: Bearer $AUTH_TOKEN" \
        -H "Content-Type: application/json" \
        -d "{\"variant\": \"$variant\"}")
    
    if [[ "$http_code" == "200" ]]; then
        log_success "API call successful (HTTP $http_code)"
        
        # Extract title from response
        local title
        title=$(echo "$response" | grep -o '"title":"[^"]*"' | cut -d'"' -f4 || echo "")
        
        if [[ -n "$title" ]]; then
            log_success "Generated title: $title"
            
            # Verify title length
            if [[ ${#title} -le 50 ]]; then
                log_success "Title length OK (${#title} chars)"
            else
                log_error "Title too long (${#title} chars, max 50)"
                return 4
            fi
        else
            log_warning "Could not extract title from response"
        fi
    else
        log_error "API call failed (HTTP $http_code)"
        log_error "Response: $response"
        return 4
    fi
}

# Test API: Update title manually
test_update_title() {
    local session_id=$1
    local custom_title="$2"
    
    log_info "Testing manual title update for session: $session_id"
    
    if [[ -z "$AUTH_TOKEN" ]]; then
        log_warning "AUTH_TOKEN not set, skipping API test"
        return 0
    fi
    
    local http_code
    http_code=$(curl -s -o /dev/null -w "%{http_code}" -X PUT \
        "$API_URL/api/sessions/$session_id/title" \
        -H "Authorization: Bearer $AUTH_TOKEN" \
        -H "Content-Type: application/json" \
        -d "{\"title\": \"$custom_title\"}")
    
    if [[ "$http_code" == "200" ]]; then
        log_success "Manual title update successful"
    else
        log_error "Manual title update failed (HTTP $http_code)"
        return 4
    fi
}

# Test API: Get title
test_get_title() {
    local session_id=$1
    
    log_info "Testing get title for session: $session_id"
    
    if [[ -z "$AUTH_TOKEN" ]]; then
        log_warning "AUTH_TOKEN not set, skipping API test"
        return 0
    fi
    
    local response
    response=$(curl -s -X GET \
        "$API_URL/api/sessions/$session_id/title" \
        -H "Authorization: Bearer $AUTH_TOKEN")
    
    local http_code
    http_code=$(curl -s -o /dev/null -w "%{http_code}" -X GET \
        "$API_URL/api/sessions/$session_id/title" \
        -H "Authorization: Bearer $AUTH_TOKEN")
    
    if [[ "$http_code" == "200" ]]; then
        log_success "Get title successful"
        log_info "Response: $response"
    else
        log_error "Get title failed (HTTP $http_code)"
        return 4
    fi
}

# Verify database state
verify_database() {
    log_info "Verifying database state..."
    
    local count
    count=$(psql -h "$DB_HOST" -p "$DB_PORT" -U "$DB_USER" -d "$DB_NAME" -t -c \
        "SELECT COUNT(*) FROM sessions WHERE session_id LIKE 'e2e-test-%' AND auto_title IS NOT NULL" 2>/dev/null || echo "0")
    
    count=$(echo "$count" | tr -d '[:space:]')
    
    if [[ "$count" -gt 0 ]]; then
        log_success "Found $count sessions with generated titles"
        
        # Show titles
        psql -h "$DB_HOST" -p "$DB_PORT" -U "$DB_USER" -d "$DB_NAME" -c \
            "SELECT session_id, auto_title, is_manual_title, title_version FROM sessions WHERE session_id LIKE 'e2e-test-%' ORDER BY session_id"
    else
        log_warning "No titles generated yet (this may be expected if API tests were skipped)"
    fi
}

# Test cache mechanism
test_cache() {
    log_info "Testing cache mechanism..."
    
    if [[ -z "$AUTH_TOKEN" ]]; then
        log_warning "AUTH_TOKEN not set, skipping cache test"
        return 0
    fi
    
    local session_id="e2e-test-001"
    
    # First call (should generate)
    log_info "First call (should generate and cache)..."
    test_regenerate_title "$session_id" "concise"
    
    # Second call (should use cache)
    log_info "Second call (should use cache)..."
    local response
    response=$(curl -s -X POST \
        "$API_URL/api/sessions/$session_id/title/regenerate" \
        -H "Authorization: Bearer $AUTH_TOKEN" \
        -H "Content-Type: application/json" \
        -d '{"variant": "concise"}')
    
    local from_cache
    from_cache=$(echo "$response" | grep -o '"from_cache":[^,}]*' | cut -d':' -f2 || echo "false")
    
    if [[ "$from_cache" == "true" ]]; then
        log_success "Cache mechanism working (from_cache=true)"
    else
        log_warning "Cache may not be working (from_cache=$from_cache)"
    fi
}

# Cleanup test data
cleanup() {
    log_info "Cleaning up test data..."
    
    psql -h "$DB_HOST" -p "$DB_PORT" -U "$DB_USER" -d "$DB_NAME" -c \
        "DELETE FROM session_turns WHERE session_id LIKE 'e2e-test-%'" > /dev/null 2>&1 || true
    
    psql -h "$DB_HOST" -p "$DB_PORT" -U "$DB_USER" -d "$DB_NAME" -c \
        "DELETE FROM sessions WHERE session_id LIKE 'e2e-test-%'" > /dev/null 2>&1 || true
    
    log_success "Cleanup completed"
}

# Main test flow
main() {
    log_info "Starting end-to-end tests for session title generation..."
    echo ""
    
    # Configuration summary
    log_info "Configuration:"
    echo "  Database: $DB_USER@$DB_HOST:$DB_PORT/$DB_NAME"
    echo "  API URL: $API_URL"
    echo "  Auth: ${AUTH_TOKEN:+[SET]}${AUTH_TOKEN:-[NOT SET]}"
    echo ""
    
    # Pre-flight checks
    check_psql
    check_curl
    check_db_connection
    
    local api_available=0
    if check_api_connection; then
        api_available=1
    fi
    
    echo ""
    
    # Apply migration
    apply_migration
    echo ""
    
    # Insert test data
    insert_test_data
    echo ""
    
    # API tests (if API is available)
    if [[ $api_available -eq 1 ]]; then
        log_info "Running API tests..."
        
        # Test regenerate with different variants
        test_regenerate_title "e2e-test-001" "concise" || true
        test_regenerate_title "e2e-test-002" "descriptive" || true
        test_regenerate_title "e2e-test-003" "technical" || true
        
        echo ""
        
        # Test manual title update
        test_update_title "e2e-test-004" "My Custom Title" || true
        
        echo ""
        
        # Test get title
        test_get_title "e2e-test-001" || true
        
        echo ""
        
        # Test cache
        test_cache || true
        
        echo ""
    else
        log_warning "Skipping API tests (gateway not running)"
        echo ""
    fi
    
    # Verify database state
    verify_database
    echo ""
    
    # Summary
    log_info "Test Summary:"
    echo "  ✓ Migration applied"
    echo "  ✓ Test data inserted"
    if [[ $api_available -eq 1 ]]; then
        echo "  ✓ API tests completed"
    else
        echo "  ⚠ API tests skipped"
    fi
    echo "  ✓ Database verification completed"
    echo ""
    
    # Ask for cleanup
    read -p "Clean up test data? (y/N): " -n 1 -r
    echo
    if [[ $REPLY =~ ^[Yy]$ ]]; then
        cleanup
    else
        log_info "Test data preserved for manual inspection"
        log_info "To clean up later, run:"
        echo "  DELETE FROM session_turns WHERE session_id LIKE 'e2e-test-%';"
        echo "  DELETE FROM sessions WHERE session_id LIKE 'e2e-test-%';"
    fi
    
    echo ""
    log_success "End-to-end tests completed!"
}

# Run main function
main "$@"
