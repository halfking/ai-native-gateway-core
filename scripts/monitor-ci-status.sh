#!/usr/bin/env bash
# CI Status Monitor and Reporter
#
# Purpose: Monitor GitHub Actions workflow status and generate execution report
# Usage: bash scripts/monitor-ci-status.sh [--workflow=<name>] [--wait]

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

# Configuration
WORKFLOW_NAME="full-test-suite.yml"
WAIT_FOR_COMPLETION=false
OUTPUT_DIR="${PROJECT_ROOT}/ci-reports"
POLL_INTERVAL=30  # seconds

# Parse arguments
while [[ $# -gt 0 ]]; do
  case $1 in
    --workflow=*)
      WORKFLOW_NAME="${1#*=}"
      shift
      ;;
    --wait)
      WAIT_FOR_COMPLETION=true
      shift
      ;;
    --help)
      echo "Usage: $0 [--workflow=<name>] [--wait]"
      echo ""
      echo "Options:"
      echo "  --workflow=<name>  Workflow file name (default: full-test-suite.yml)"
      echo "  --wait             Wait for workflow completion"
      echo "  --help             Show this help message"
      exit 0
      ;;
    *)
      echo "Unknown option: $1"
      exit 1
      ;;
  esac
done

# Colors
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m'

log_info() {
    echo -e "${GREEN}[INFO]${NC} $*"
}

log_warn() {
    echo -e "${YELLOW}[WARN]${NC} $*"
}

log_error() {
    echo -e "${RED}[ERROR]${NC} $*"
}

log_step() {
    echo -e "${BLUE}[STEP]${NC} $*"
}

# Check if gh CLI is available and authenticated
check_gh_cli() {
    if ! command -v gh &> /dev/null; then
        log_error "GitHub CLI (gh) is not installed"
        log_info "Install: brew install gh  # macOS"
        log_info "         sudo apt install gh  # Ubuntu/Debian"
        return 1
    fi
    
    if ! gh auth status &> /dev/null; then
        log_error "GitHub CLI is not authenticated"
        log_info "Run: gh auth login"
        return 1
    fi
    
    return 0
}

# Get latest workflow run
get_latest_run() {
    gh run list --workflow="${WORKFLOW_NAME}" --limit=1 --json databaseId,status,conclusion,createdAt,updatedAt,headBranch,event,displayTitle
}

# Get workflow run details
get_run_details() {
    local run_id=$1
    gh run view "${run_id}" --json jobs,conclusion,status,createdAt,updatedAt,startedAt,url,headBranch,event,displayTitle
}

# Download artifacts
download_artifacts() {
    local run_id=$1
    local output_dir=$2
    
    log_step "Downloading artifacts from run ${run_id}..."
    
    mkdir -p "${output_dir}/artifacts"
    cd "${output_dir}/artifacts"
    
    gh run download "${run_id}" 2>&1 || log_warn "Some artifacts may not be available yet"
    
    cd "${PROJECT_ROOT}"
}

# Wait for workflow completion
wait_for_completion() {
    local run_id=$1
    
    log_info "Waiting for workflow completion (polling every ${POLL_INTERVAL}s)..."
    log_info "Press Ctrl+C to stop waiting"
    
    while true; do
        local status=$(gh run view "${run_id}" --json status -q .status)
        local conclusion=$(gh run view "${run_id}" --json conclusion -q .conclusion)
        
        log_info "Status: ${status}"
        
        if [[ "${status}" == "completed" ]]; then
            log_info "Workflow completed with conclusion: ${conclusion}"
            return 0
        fi
        
        sleep ${POLL_INTERVAL}
    done
}

# Generate execution report
generate_report() {
    local run_data=$1
    local report_file=$2
    
    local run_id=$(echo "${run_data}" | jq -r '.databaseId')
    local status=$(echo "${run_data}" | jq -r '.status')
    local conclusion=$(echo "${run_data}" | jq -r '.conclusion // "in_progress"')
    local created_at=$(echo "${run_data}" | jq -r '.createdAt')
    local updated_at=$(echo "${run_data}" | jq -r '.updatedAt')
    local branch=$(echo "${run_data}" | jq -r '.headBranch')
    local event=$(echo "${run_data}" | jq -r '.event')
    local title=$(echo "${run_data}" | jq -r '.displayTitle')
    
    # Get detailed run information
    local run_details=$(get_run_details "${run_id}")
    
    cat > "${report_file}" << EOF
# CI Execution Report

**Generated:** $(date -u +"%Y-%m-%d %H:%M:%S UTC")  
**Workflow:** ${WORKFLOW_NAME}  
**Run ID:** ${run_id}

---

## Summary

| Metric | Value |
|--------|-------|
| Status | ${status} |
| Conclusion | ${conclusion} |
| Branch | ${branch} |
| Trigger | ${event} |
| Title | ${title} |
| Started | ${created_at} |
| Updated | ${updated_at} |

## Workflow URL

\`\`\`
$(echo "${run_details}" | jq -r '.url')
\`\`\`

## Jobs Status

EOF

    # Parse jobs
    echo "${run_details}" | jq -r '.jobs[] | "### \(.name)\n\n- **Status**: \(.status)\n- **Conclusion**: \(.conclusion // "in_progress")\n- **Started**: \(.startedAt)\n- **Completed**: \(.completedAt // "N/A")\n"' >> "${report_file}"
    
    cat >> "${report_file}" << 'EOF'

## Artifacts

Download artifacts using:
```bash
gh run download <run-id>
```

Available artifacts:
- go-coverage.zip
- frontend-coverage.zip
- security-test-results.zip
- combined-coverage-report.md

## Next Steps

EOF

    if [[ "${status}" == "completed" ]]; then
        if [[ "${conclusion}" == "success" ]]; then
            cat >> "${report_file}" << 'EOF'
✅ **All tests passed!**

1. Download and review coverage reports
2. Check for any warnings in job logs
3. Merge PR if applicable

EOF
        else
            cat >> "${report_file}" << 'EOF'
❌ **Tests failed!**

1. Review failed jobs in GitHub Actions
2. Check job logs for error details
3. Fix issues and push again

EOF
        fi
    else
        cat >> "${report_file}" << 'EOF'
⏳ **Workflow in progress...**

1. Monitor progress in GitHub Actions
2. Wait for completion
3. Review results when available

EOF
    fi
    
    cat >> "${report_file}" << 'EOF'
---

**Report generated by**: scripts/monitor-ci-status.sh
EOF

    log_info "Report saved to: ${report_file}"
}

# Main execution
main() {
    log_info "======================================================"
    log_info "CI Status Monitor"
    log_info "Workflow: ${WORKFLOW_NAME}"
    log_info "======================================================"
    
    # Check prerequisites
    if ! check_gh_cli; then
        log_error "Cannot proceed without GitHub CLI"
        exit 1
    fi
    
    # Get latest run
    log_step "Fetching latest workflow run..."
    local run_data=$(get_latest_run)
    
    if [[ -z "${run_data}" ]] || [[ "${run_data}" == "[]" ]]; then
        log_error "No workflow runs found for ${WORKFLOW_NAME}"
        log_info "Trigger a run by pushing to main or creating a PR"
        exit 1
    fi
    
    local run_id=$(echo "${run_data}" | jq -r '.[0].databaseId')
    local status=$(echo "${run_data}" | jq -r '.[0].status')
    local conclusion=$(echo "${run_data}" | jq -r '.[0].conclusion // "in_progress"')
    
    log_info "Found run ID: ${run_id}"
    log_info "Status: ${status}"
    log_info "Conclusion: ${conclusion}"
    
    # Wait for completion if requested
    if [[ "${WAIT_FOR_COMPLETION}" == "true" ]] && [[ "${status}" != "completed" ]]; then
        wait_for_completion "${run_id}"
        # Refresh run data
        run_data=$(get_latest_run)
    fi
    
    # Create output directory
    mkdir -p "${OUTPUT_DIR}"
    
    # Generate report
    local timestamp=$(date +%Y%m%d-%H%M%S)
    local report_file="${OUTPUT_DIR}/ci-report-${timestamp}.md"
    
    log_step "Generating execution report..."
    generate_report "$(echo "${run_data}" | jq '.[0]')" "${report_file}"
    
    # Download artifacts if workflow completed
    if [[ "${status}" == "completed" ]]; then
        log_step "Downloading artifacts..."
        download_artifacts "${run_id}" "${OUTPUT_DIR}"
    else
        log_warn "Artifacts not available yet (workflow still running)"
    fi
    
    log_info "======================================================"
    log_info "Monitoring complete"
    log_info "Report: ${report_file}"
    if [[ "${status}" == "completed" ]]; then
        log_info "Artifacts: ${OUTPUT_DIR}/artifacts/"
    fi
    log_info "======================================================"
}

# Run main
main "$@"
