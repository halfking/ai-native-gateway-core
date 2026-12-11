# C-06 Provider Pool Plugin - Operations Manual

## Daily Operations

### Health Checks

**Manual Verification**:
```bash
# Check plugin status
curl http://localhost:8080/admin/plugins/c06-provider/status

# Expected: {"name": "c06-provider-pool", "enabled": true, "upstreams": 2}
```

**Automated Monitoring** (cron every 5 minutes):
```bash
#!/bin/bash
METRICS=$(curl -s http://localhost:8080/admin/metrics/c06-provider)
SUCCESS_RATE=$(echo $METRICS | jq -r '.success_rate')

if (( $(echo "$SUCCESS_RATE < 0.95" | bc -l) )); then
  echo "ALERT: Success rate below 95%: $SUCCESS_RATE"
fi
```

### Configuration Changes

**Adding New Upstream**:
1. Test upstream: `curl -v https://api.new.com/health`
2. Add to config with low weight (1)
3. Reload: `curl -X POST .../reload -d @config.json`
4. Monitor for 1 hour
5. Gradually increase weight

**Removing Upstream**:
1. Set weight to 0 (gradual drain)
2. Wait 10 minutes for active requests
3. Remove from config and reload

**Changing Strategy**:
```bash
# Update strategy in config.json
# Reload immediately (no downtime)
curl -X POST http://localhost:8080/admin/plugins/c06-provider/reload -d @config.json
```

### Troubleshooting

**Problem: Upstream Marked Unhealthy**

Investigation:
```bash
# 1. Check upstream
curl -v https://api.provider.com/health

# 2. Check network
ping api.provider.com

# 3. Check SSL
openssl s_client -connect api.provider.com:443
```

Resolution:
- If down: Wait or remove from pool
- If network issue: Fix routing/firewall
- If SSL issue: Update certificates

**Problem: High Error Rate**

Investigation:
```bash
# Check which upstream failing
curl http://localhost:8080/admin/metrics/c06-provider | jq '.upstream_health'

# Check gateway logs
journalctl -u llm-gateway -n 100 | grep c06
```

Resolution:
- One upstream failing: Remove temporarily
- All failing: Check API keys, rate limits
- Intermittent: Adjust health check thresholds

**Problem: Unbalanced Load**

For round-robin, check if one upstream receives significantly more traffic.

Investigation:
```bash
# Verify strategy
curl http://localhost:8080/admin/metrics/c06-provider | jq '.balancer_strategy'
```

Resolution:
- Verify correct strategy in config
- For least-conn: Ensure ReleaseConnection() is called
- Consider switching strategies

### Emergency Procedures

**All Upstreams Down**:
```bash
# 1. Temporarily disable plugin
curl -X POST http://localhost:8080/admin/plugins/c06-provider/disable

# 2. Investigate root cause
# 3. Fix and re-enable
curl -X POST http://localhost:8080/admin/plugins/c06-provider/enable
```

**Runaway Errors**:
```bash
# Emergency config with only healthy upstream
cat > emergency.json <<EOF
{
  "strategy": "round-robin",
  "upstreams": [{"name": "good", "url": "https://api.good.com"}],
  "health_check": {"enabled": true, "interval_sec": 10}
}
EOF

curl -X POST http://localhost:8080/admin/plugins/c06-provider/reload -d @emergency.json
```

### Maintenance Checklist

**Daily**:
- [ ] Check success_rate > 0.99
- [ ] Verify all upstreams healthy
- [ ] Review error logs

**Weekly**:
- [ ] Analyze metrics trends
- [ ] Review and rotate logs
- [ ] Test config reload

**Monthly**:
- [ ] Review upstream performance
- [ ] Load test with traffic simulation
- [ ] Security audit

**Quarterly**:
- [ ] Update to latest version
- [ ] Review health check settings
- [ ] Test disaster recovery

### Metric Collection

**Export for Analysis**:
```bash
# Log metrics every minute
while true; do
  curl -s http://localhost:8080/admin/metrics/c06-provider \
    | jq -c '. + {timestamp: now}' \
    >> /var/log/llm-gateway/c06-metrics.jsonl
  sleep 60
done
```

**KPIs**:
- Success Rate: `jq '.success_rate'` (target > 0.99)
- Error Count: `jq '.total_errors'` (< 1% of requests)
- Upstream Health: `jq '.upstream_health'` (all true)

## Runbooks

**Gradual Provider Migration**:
- Week 1: Add new provider, weight 1
- Week 2: Increase to weight 5 if stable
- Week 3: Increase to weight 10
- Week 4: Decrease old provider to 5
- Week 5: Decrease to 1
- Week 6: Remove old provider

## Contact

- On-call: ops-team@example.com
- Escalation: engineering-lead@example.com
