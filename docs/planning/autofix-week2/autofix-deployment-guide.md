# Week 2 Autofix System - Deployment Guide

**Version:** 1.0  
**Date:** 2026-12-03  
**Status:** Production Ready

## 📋 Table of Contents

1. [Overview](#overview)
2. [System Requirements](#system-requirements)
3. [Pre-Deployment Checklist](#pre-deployment-checklist)
4. [Database Setup](#database-setup)
5. [Configuration](#configuration)
6. [API Endpoint Registration](#api-endpoint-registration)
7. [Dependency Initialization](#dependency-initialization)
8. [Monitoring & Alerting](#monitoring--alerting)
9. [Security Considerations](#security-considerations)
10. [Operational Procedures](#operational-procedures)
11. [Troubleshooting](#troubleshooting)
12. [Rollback Procedures](#rollback-procedures)

---

## Overview

The Week 2 Autofix System provides automated detection, proposal generation, approval workflow, and execution of fixes for production issues detected by the PI (Prompt Injection) detection system.

**Key Components:**
- **FixGenerator**: LLM-powered fix proposal generation
- **SafetyClassifier**: Safety evaluation with whitelist/blacklist
- **ApprovalWorkflow**: Priority-based approval system
- **FixExecutor**: Playbook execution engine
- **RollbackManager**: Snapshot-based rollback mechanism
- **Admin API**: HTTP endpoints for management

---

## System Requirements

### Hardware Requirements

- **Minimum:**
  - CPU: 2 cores
  - RAM: 4 GB
  - Disk: 10 GB (for logs and snapshots)

- **Recommended:**
  - CPU: 4+ cores
  - RAM: 8+ GB
  - Disk: 50 GB SSD

### Software Requirements

- **Go:** 1.21 or later
- **PostgreSQL:** 14 or later
- **LLM Access:** Claude Haiku 3.5 API key (or compatible LLM)
- **Operating System:** Linux (Ubuntu 22.04+ or similar)

### Network Requirements

- **Outbound:** Access to LLM API endpoints (api.anthropic.com)
- **Inbound:** HTTPS (443) for admin API
- **Database:** PostgreSQL connection (port 5432)

---

## Pre-Deployment Checklist

### ✅ Before Deployment

- [ ] PostgreSQL database is running and accessible
- [ ] Database migrations are tested in staging
- [ ] LLM API credentials are configured
- [ ] Admin API authentication is configured
- [ ] Monitoring infrastructure is ready
- [ ] Logging infrastructure is ready
- [ ] Backup procedures are in place
- [ ] Rollback plan is documented and tested
- [ ] Team is trained on operational procedures
- [ ] On-call rotation is established

### ✅ Configuration Items

- [ ] Database connection string
- [ ] LLM model and API key
- [ ] Prompt variant (conservative/balanced/aggressive)
- [ ] Cache TTL (default: 30 minutes)
- [ ] Approval timeout (default: 24 hours)
- [ ] Execution timeout (default: 5 minutes)
- [ ] Snapshot retention (default: 7 days)

---

## Database Setup

### Step 1: Run Migration

Execute the migration script to create the `autofix_approvals` table:

```bash
# Navigate to migrations directory
cd sql/migrations/startup

# Run migration (using your migration tool)
psql -h $DB_HOST -U $DB_USER -d $DB_NAME -f 1014_autofix_approval.sql
```

### Step 2: Verify Migration

```sql
-- Verify table exists
SELECT table_name, column_name, data_type 
FROM information_schema.columns 
WHERE table_name = 'autofix_approvals'
ORDER BY ordinal_position;

-- Check indexes
SELECT indexname, indexdef 
FROM pg_indexes 
WHERE tablename = 'autofix_approvals';

-- Verify constraints
SELECT constraint_name, constraint_type 
FROM information_schema.table_constraints 
WHERE table_name = 'autofix_approvals';
```

### Step 3: Set Up Read-Only User (Optional)

For monitoring and reporting:

```sql
CREATE USER autofix_readonly WITH PASSWORD 'secure_password';
GRANT SELECT ON autofix_approvals TO autofix_readonly;
```

---

## Configuration

### Environment Variables

```bash
# Database Configuration
export LLMGatewayDBHost="localhost"
export LLMGatewayDBPort="5432"
export LLMGatewayDBName="llm_gateway"
export LLMGatewayDBUser="autofix_user"
export LLMGatewayDBPassword="secure_password"

# LLM Configuration
export LLMGatewayLLMProvider="anthropic"
export LLMGatewayLLMModel="claude-haiku-3-5"
export LLMGatewayLLMAPIKey="sk-ant-..."

# Autofix Configuration
export LLMGatewayAutofixEnabled="true"
export LLMGatewayAutofixVariant="balanced"  # conservative/balanced/aggressive
export LLMGatewayAutofixCacheTTL="30m"
export LLMGatewayAutofixApprovalTimeout="24h"
export LLMGatewayAutofixExecutionTimeout="5m"
export LLMGatewayAutofixSnapshotRetention="168h"  # 7 days
export LLMGatewayAutofixStrictMode="false"

# Monitoring
export LLMGatewayAutofixMetricsEnabled="true"
export LLMGatewayAutofixLogLevel="info"  # debug/info/warn/error
```

### Configuration File (Optional)

Create `config/autofix.yaml`:

```yaml
autofix:
  enabled: true
  variant: balanced  # conservative/balanced/aggressive
  
  generator:
    cache_ttl: 30m
    max_retries: 2
    cost_budget_per_day: 50.0  # USD
  
  safety:
    strict_mode: false
    whitelist:
      - refresh-credential-cache
      - clear-error-queue
      - retry-failed-tasks
      # ... (see full list in safety_classifier.go)
    
    blacklist:
      - delete-production-data
      - drop-database
      # ... (see full list in safety_classifier.go)
  
  approval:
    default_timeout: 24h
    priority_mapping:
      critical: 1h
      high: 4h
      normal: 24h
      low: 72h
  
  executor:
    default_timeout: 5m
    max_concurrent: 5
    enable_dry_run: false
  
  rollback:
    snapshot_retention: 168h  # 7 days
    auto_expire: true
```

---

## API Endpoint Registration

### Step 1: Register Routes

In your main HTTP router setup (e.g., `cmd/gateway/main.go`):

```go
// Initialize autofix dependencies
autofixDeps := initializeAutofixDependencies(pool, llmClient)
admin.SetAutofixDependencies(autofixDeps)

// Register autofix endpoints
mux.HandleFunc("/api/autofix/generate", handler.HandleAutofixGenerate)
mux.HandleFunc("/api/autofix/approvals/pending", handler.HandleAutofixPendingApprovals)
mux.HandleFunc("/api/autofix/approvals/", handler.HandleAutofixApprovalAction)  // approve/reject
mux.HandleFunc("/api/autofix/executions/", handler.HandleAutofixExecutionAction)  // status/rollback
```

### Step 2: Endpoint Documentation

Document API endpoints in your API documentation system:

| Method | Endpoint | Description | Auth Required |
|--------|----------|-------------|---------------|
| POST | `/api/autofix/generate` | Generate fix proposal | Yes (admin/operator) |
| GET | `/api/autofix/approvals/pending` | List pending approvals | Yes (admin/operator) |
| POST | `/api/autofix/approvals/{id}/approve` | Approve proposal | Yes (admin) |
| POST | `/api/autofix/approvals/{id}/reject` | Reject proposal | Yes (admin) |
| GET | `/api/autofix/executions/{id}/status` | Get execution status | Yes (admin/operator) |
| POST | `/api/autofix/executions/{id}/rollback` | Rollback execution | Yes (admin) |

---

## Dependency Initialization

### In Application Startup

```go
package main

import (
    "github.com/kaixuan/llm-gateway-go/admin"
    "github.com/kaixuan/llm-gateway-go/domains/autofix"
    "github.com/kaixuan/llm-gateway-go/domains/promptinjection"
)

func initializeAutofixDependencies(pool *pgxpool.Pool, llmClient promptinjection.LLMClient) *admin.AutofixDependencies {
    // 1. Create SafetyClassifier
    strictMode := getEnvBool("LLMGatewayAutofixStrictMode", false)
    safetyClassifier := autofix.NewDefaultSafetyClassifier(strictMode)
    
    // 2. Create FixGenerator
    model := getEnv("LLMGatewayLLMModel", "claude-haiku-3-5")
    variant := getEnv("LLMGatewayAutofixVariant", "balanced")
    fixGenerator := autofix.NewFixGenerator(llmClient, model, variant, nil, safetyClassifier)
    
    // 3. Create ApprovalWorkflow
    approvalWorkflow := autofix.NewDefaultApprovalWorkflow(pool, nil)
    timeout := getEnvDuration("LLMGatewayAutofixApprovalTimeout", 24*time.Hour)
    approvalWorkflow.SetTimeout(timeout)
    
    // 4. Create FixExecutor
    executor := autofix.NewDefaultFixExecutor()
    executor.RegisterBuiltinPlaybooks()
    // Register custom playbooks here
    
    // 5. Create RollbackManager
    rollbackManager := autofix.NewDefaultRollbackManager(executor)
    retention := getEnvDuration("LLMGatewayAutofixSnapshotRetention", 7*24*time.Hour)
    rollbackManager.SetRetentionPeriod(retention)
    
    return &admin.AutofixDependencies{
        FixGenerator:     fixGenerator,
        SafetyClassifier: safetyClassifier,
        ApprovalWorkflow: approvalWorkflow,
        FixExecutor:      executor,
        RollbackManager:  rollbackManager,
        LLMClient:        llmClient,
    }
}
```

---

## Monitoring & Alerting

### Key Metrics to Track

#### Generation Metrics
- `autofix_proposals_generated_total` (counter)
- `autofix_proposals_automatic_total` (counter)
- `autofix_proposals_review_total` (counter)
- `autofix_proposals_deny_total` (counter)
- `autofix_generation_duration_seconds` (histogram)
- `autofix_generation_cost_usd` (gauge)
- `autofix_cache_hit_rate` (gauge)

#### Approval Metrics
- `autofix_approvals_pending` (gauge)
- `autofix_approvals_approved_total` (counter)
- `autofix_approvals_rejected_total` (counter)
- `autofix_approvals_expired_total` (counter)
- `autofix_approval_duration_seconds` (histogram)

#### Execution Metrics
- `autofix_executions_total` (counter)
- `autofix_executions_success_total` (counter)
- `autofix_executions_failed_total` (counter)
- `autofix_execution_duration_seconds` (histogram)
- `autofix_rollbacks_total` (counter)

#### System Metrics
- `autofix_database_connections` (gauge)
- `autofix_llm_api_calls_total` (counter)
- `autofix_llm_api_errors_total` (counter)

### Prometheus Example

```yaml
# prometheus.yml
scrape_configs:
  - job_name: 'llm-gateway-autofix'
    static_configs:
      - targets: ['localhost:9090']
    metrics_path: '/metrics'
    scrape_interval: 15s
```

### Alert Rules

```yaml
# alerts/autofix.yml
groups:
  - name: autofix
    interval: 30s
    rules:
      # High failure rate
      - alert: AutofixHighFailureRate
        expr: rate(autofix_executions_failed_total[5m]) / rate(autofix_executions_total[5m]) > 0.1
        for: 10m
        labels:
          severity: warning
        annotations:
          summary: "Autofix execution failure rate > 10%"
          description: "{{ $value | humanizePercentage }} of autofix executions are failing"
      
      # Pending approvals accumulating
      - alert: AutofixPendingApprovalsHigh
        expr: autofix_approvals_pending > 50
        for: 1h
        labels:
          severity: warning
        annotations:
          summary: "High number of pending autofix approvals"
          description: "{{ $value }} pending approvals need attention"
      
      # Cost budget exceeded
      - alert: AutofixCostBudgetExceeded
        expr: sum(increase(autofix_generation_cost_usd[24h])) > 50
        labels:
          severity: warning
        annotations:
          summary: "Daily autofix cost budget exceeded"
          description: "Cost: ${{ $value }} (budget: $50)"
      
      # LLM API errors
      - alert: AutofixLLMAPIErrors
        expr: rate(autofix_llm_api_errors_total[5m]) > 0.1
        for: 5m
        labels:
          severity: critical
        annotations:
          summary: "High rate of LLM API errors"
          description: "LLM API error rate: {{ $value }}/s"
```

---

## Security Considerations

### Authentication & Authorization

1. **API Endpoints:** Require valid JWT tokens
2. **Role-Based Access:**
   - `super_admin`: Full access
   - `tenant_admin`: Tenant-scoped access
   - `operator`: Read-only + approve/reject
3. **API Key Rotation:** Rotate LLM API keys quarterly

### Data Protection

1. **Sensitive Data:**
   - Do not log proposal parameters containing secrets
   - Mask credentials in audit logs
   - Encrypt snapshots containing sensitive state

2. **Network Security:**
   - Use TLS for all API communications
   - Restrict database access to application subnet
   - Use VPN for admin access

### Audit Logging

Log all critical operations:
- Fix proposal generation
- Approval decisions (approve/reject)
- Execution starts/completions
- Rollback operations
- Configuration changes

Example log format:
```json
{
  "timestamp": "2026-12-03T10:00:00Z",
  "event": "autofix.approval.approved",
  "approval_id": "uuid",
  "proposal_id": "uuid",
  "playbook": "refresh-credential-cache",
  "approved_by": "user@example.com",
  "user_agent": "Mozilla/5.0...",
  "ip_address": "10.0.1.5"
}
```

---

## Operational Procedures

### Daily Operations

1. **Morning Check (9:00 AM):**
   - Review pending approvals
   - Check overnight execution results
   - Review any failed executions

2. **Approval Processing:**
   - Prioritize by urgency (critical → high → normal → low)
   - Review risk factors before approving
   - Document approval reasoning in comments

3. **Monitoring:**
   - Check dashboard for anomalies
   - Verify cache hit rate is > 20%
   - Monitor cost (should be < $2/day for typical load)

### Weekly Operations

1. **Approval Backlog Review:**
   - Expire stale approvals (> 1 week old)
   - Analyze rejection patterns
   - Update whitelist/blacklist as needed

2. **Performance Review:**
   - Review generation latency trends
   - Check execution success rate
   - Analyze cost trends

3. **Security Review:**
   - Review audit logs for suspicious activity
   - Check for failed authentication attempts
   - Verify API key rotation schedule

### Monthly Operations

1. **Playbook Review:**
   - Analyze most-used playbooks
   - Identify candidates for new playbooks
   - Review and update playbook parameters

2. **Capacity Planning:**
   - Review resource utilization
   - Forecast growth trends
   - Plan infrastructure scaling

3. **Documentation Update:**
   - Update runbooks based on lessons learned
   - Document new troubleshooting procedures
   - Update team training materials

---

## Troubleshooting

### Common Issues

#### Issue 1: Fix Proposals Not Generating

**Symptoms:**
- API returns 500 error
- Logs show "failed to generate fix proposal"

**Diagnosis:**
```bash
# Check LLM API connectivity
curl -H "x-api-key: $API_KEY" https://api.anthropic.com/v1/messages

# Check database connectivity
psql -h $DB_HOST -U $DB_USER -d $DB_NAME -c "SELECT 1"

# Check logs
tail -f /var/log/llm-gateway/autofix.log | grep "generation"
```

**Resolution:**
1. Verify LLM API key is valid
2. Check LLM API rate limits
3. Verify database connection
4. Check PI analysis input is valid

---

#### Issue 2: Approvals Not Being Processed

**Symptoms:**
- Pending approvals count increasing
- Approval actions return errors

**Diagnosis:**
```sql
-- Check pending approvals
SELECT approval_id, proposal_id, priority, requested_at, expires_at
FROM autofix_approvals
WHERE status = 'pending'
ORDER BY priority, requested_at;

-- Check for stale approvals
SELECT COUNT(*) 
FROM autofix_approvals
WHERE status = 'pending' AND expires_at < NOW();
```

**Resolution:**
1. Run expiration job manually: `ExpireOldRequests()`
2. Check database connection pool
3. Verify approval workflow initialization

---

#### Issue 3: Execution Timeouts

**Symptoms:**
- Executions frequently timeout
- Status shows "failed" with timeout error

**Diagnosis:**
```bash
# Check execution logs
tail -f /var/log/llm-gateway/autofix.log | grep "execution"

# Monitor system resources
top
iostat 1 10
```

**Resolution:**
1. Increase execution timeout in config
2. Optimize slow playbooks
3. Check system resources (CPU, memory, I/O)
4. Consider moving long-running tasks to async processing

---

#### Issue 4: High LLM API Costs

**Symptoms:**
- Daily cost exceeding budget
- Alert: "AutofixCostBudgetExceeded"

**Diagnosis:**
```bash
# Check generation statistics
curl -H "Authorization: Bearer $TOKEN" \
  http://localhost:8080/api/autofix/stats

# Check cache hit rate
# Should be > 20% for typical workload
```

**Resolution:**
1. Increase cache TTL
2. Switch to "conservative" variant (shorter prompts)
3. Implement request throttling
4. Review prompt engineering for efficiency

---

## Rollback Procedures

### Scenario 1: Rollback Application Deployment

If the autofix system needs to be disabled:

```bash
# 1. Stop accepting new requests
export LLMGatewayAutofixEnabled="false"

# 2. Wait for in-flight executions to complete
# Check: SELECT COUNT(*) FROM autofix_executions WHERE status='running'

# 3. Restart application
systemctl restart llm-gateway

# 4. Verify system is healthy without autofix
curl http://localhost:8080/health
```

### Scenario 2: Rollback Database Migration

If migration 1012 needs to be rolled back:

```bash
# Run down migration
psql -h $DB_HOST -U $DB_USER -d $DB_NAME \
  -f sql/migrations/startup/1014_autofix_approval.down.sql

# Verify table is dropped
psql -h $DB_HOST -U $DB_USER -d $DB_NAME \
  -c "SELECT table_name FROM information_schema.tables WHERE table_name='autofix_approvals';"
```

### Scenario 3: Rollback Individual Execution

If a specific execution needs to be rolled back:

```bash
# Via API
curl -X POST \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"reason": "Unexpected side effects detected"}' \
  http://localhost:8080/api/autofix/executions/{execution_id}/rollback

# Verify rollback
curl -H "Authorization: Bearer $TOKEN" \
  http://localhost:8080/api/autofix/executions/{execution_id}/status
```

---

## Production Readiness Checklist

See [autofix-production-checklist.md](./autofix-production-checklist.md) for the complete checklist.

---

## Support & Escalation

### L1 Support (Operators)
- Monitor dashboards
- Process routine approvals
- Execute standard troubleshooting procedures
- Escalate to L2 if unresolved within 30 minutes

### L2 Support (Engineers)
- Investigate complex issues
- Perform database queries for diagnosis
- Adjust configuration parameters
- Escalate to L3 for system changes

### L3 Support (Core Team)
- Code changes and bug fixes
- Architecture decisions
- Security incidents
- Capacity planning

### Escalation Path

1. **P0 (Critical):** Immediate escalation to on-call engineer
   - System completely down
   - Security breach
   - Data loss

2. **P1 (High):** Escalate within 1 hour
   - Degraded performance affecting users
   - High error rates
   - Cost budget exceeded significantly

3. **P2 (Medium):** Escalate within 4 hours
   - Non-critical functionality impaired
   - Moderate error rates

4. **P3 (Low):** Escalate within 1 business day
   - Minor issues
   - Feature requests
   - Documentation updates

---

## References

- [Week 2 Autofix Detailed Plan](../docs/week2-autofix-detailed-plan.md)
- [Fix Prompt Variants](../domains/autofix/fix_prompt_variants.md)
- [Production Checklist](./autofix-production-checklist.md)
- [API Documentation](./api-docs.md)

---

**Document Maintained By:** AI Engineering Team  
**Last Updated:** 2026-12-03  
**Next Review:** 2027-01-03
